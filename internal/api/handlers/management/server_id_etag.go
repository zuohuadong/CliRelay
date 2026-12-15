package management

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const serverIDFileName = ".cpa-server-id"

// trimManagementPrefix strips either /v0/management or /v8/management from path.
func trimManagementPrefix(path string) string {
	if rest, ok := strings.CutPrefix(path, "/v0/management"); ok {
		return rest
	}
	if rest, ok := strings.CutPrefix(path, "/v8/management"); ok {
		return rest
	}
	return path
}

// isV8TenantScopedPath returns true for v8 management routes that map onto
// tenant-scoped resources (credentials, OAuth, model definitions, api-call).
func isV8TenantScopedPath(relative string) bool {
	switch {
	case relative == "/credentials",
		strings.HasPrefix(relative, "/credentials/"),
		strings.HasPrefix(relative, "/oauth/"),
		relative == "/requests/api-call",
		relative == "/routing/cooldown/reset",
		relative == "/routing/session-affinity",
		strings.HasPrefix(relative, "/routing/model-definitions/"):
		return true
	default:
		return false
	}
}

// serverID returns a stable hyphenated UUIDv4 identifying this deployment.
// When AuthDir or configFilePath is configured and writable, it persists in
// .cpa-server-id so restarts keep the same identity; otherwise it stays stable
// in memory for the lifetime of the Handler.
func (h *Handler) serverID() string {
	if h == nil {
		return ""
	}
	h.serverIDMu.Lock()
	defer h.serverIDMu.Unlock()
	if h.serverIDValue != "" {
		return h.serverIDValue
	}

	var candidatePath string
	if h.cfg != nil && strings.TrimSpace(h.cfg.AuthDir) != "" && h.configFilePath != "" {
		candidatePath = filepath.Join(strings.TrimSpace(h.cfg.AuthDir), serverIDFileName)
	} else if h.configFilePath != "" {
		candidatePath = filepath.Join(filepath.Dir(h.configFilePath), serverIDFileName)
	}

	if candidatePath != "" {
		if raw, err := os.ReadFile(candidatePath); err == nil {
			if parsed, errParse := uuid.Parse(strings.TrimSpace(string(raw))); errParse == nil && parsed != uuid.Nil {
				h.serverIDValue = strings.ToLower(parsed.String())
				return h.serverIDValue
			}
		}
	}

	generated := strings.ToLower(uuid.NewString())
	if candidatePath != "" {
		_ = os.WriteFile(candidatePath, []byte(generated+"\n"), 0o600)
	}
	h.serverIDValue = generated
	return h.serverIDValue
}

// GetServerID serves GET /v0/management/server-id and GET /v8/management/server/server-id.
func (h *Handler) GetServerID(c *gin.Context) {
	id := h.serverID()
	c.JSON(http.StatusOK, gin.H{
		"server-id": id,
		"server_id": id,
	})
}

func computeStrongETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func parseETagList(header string) []string {
	parts := strings.Split(header, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func strongETagMatches(candidate, current string) bool {
	if candidate == "*" {
		return current != ""
	}
	// RFC 9110 strong comparison: weak tags (W/"...") never match strong comparison.
	if strings.HasPrefix(candidate, "W/") || strings.HasPrefix(candidate, "w/") {
		return false
	}
	return candidate == current
}

func weakOrStrongETagMatches(candidate, current string) bool {
	if candidate == "*" {
		return current != ""
	}
	clean := strings.TrimPrefix(strings.TrimPrefix(candidate, "W/"), "w/")
	return clean == current
}

// writeBytesETagAndCheckNotModified sets a strong ETag header for raw bytes and
// writes 304 Not Modified when If-None-Match matches.
func writeBytesETagAndCheckNotModified(c *gin.Context, data []byte) bool {
	etag := computeStrongETag(data)
	c.Header("ETag", etag)
	if inm := strings.TrimSpace(c.GetHeader("If-None-Match")); inm != "" {
		for _, candidate := range parseETagList(inm) {
			if weakOrStrongETagMatches(candidate, etag) {
				c.Status(http.StatusNotModified)
				c.Writer.WriteHeaderNow()
				return true
			}
		}
	}
	return false
}

// writeJSONPayloadWithETag serializes payload, attaches a strong ETag, supports
// If-None-Match 304, and writes the JSON response.
func writeJSONPayloadWithETag(c *gin.Context, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		c.JSON(http.StatusOK, payload)
		return
	}
	if writeBytesETagAndCheckNotModified(c, encoded) {
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", encoded)
}

// checkConfigFileIfMatch enforces optional If-Match strong ETag preconditions
// on PutConfigYAML. When If-Match is omitted, writes remain backwards-compatible.
func checkConfigFileIfMatch(c *gin.Context, configFilePath string) bool {
	ifMatch := strings.TrimSpace(c.GetHeader("If-Match"))
	if ifMatch == "" {
		return true
	}
	currentBytes, err := os.ReadFile(configFilePath)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "read_failed",
			"code":    "read_failed",
			"message": fmt.Sprintf("读取当前配置文件校验 ETag 失败: %v", err),
		})
		return false
	}
	currentETag := ""
	if exists {
		currentETag = computeStrongETag(currentBytes)
		c.Header("ETag", currentETag)
	}
	for _, candidate := range parseETagList(ifMatch) {
		if candidate == "*" && exists {
			return true
		}
		if exists && strongETagMatches(candidate, currentETag) {
			return true
		}
	}
	c.JSON(http.StatusPreconditionFailed, gin.H{
		"error":        "precondition_failed",
		"code":         "etag_mismatch",
		"message":      "配置文件已被其他会话修改（If-Match ETag 不匹配），请刷新最新配置后重试",
		"current_etag": currentETag,
	})
	return false
}

func setConfigFileETagHeader(c *gin.Context, configFilePath string) {
	if strings.TrimSpace(configFilePath) == "" {
		return
	}
	if data, err := os.ReadFile(configFilePath); err == nil {
		c.Header("ETag", computeStrongETag(data))
	}
}

// RequestOAuthURLV8 adapts GET/POST /v8/management/oauth/auth-url?provider=<id>
// to the built-in OAuth flow handlers.
func (h *Handler) RequestOAuthURLV8(c *gin.Context) {
	provider := strings.ToLower(strings.TrimSpace(c.Query("provider")))
	switch provider {
	case "claude", "anthropic":
		h.RequestAnthropicToken(c)
	case "codex", "openai":
		h.RequestCodexToken(c)
	case "gemini", "gemini-cli":
		h.RequestGeminiCLIToken(c)
	case "antigravity":
		h.RequestAntigravityToken(c)
	case "qwen":
		h.RequestQwenToken(c)
	case "kimi", "kimi-ai":
		h.RequestKimiToken(c)
	case "xai":
		h.RequestXAIToken(c)
	case "devin":
		h.RequestDevinToken(c)
	case "iflow":
		if c.Request != nil && c.Request.Method == http.MethodPost {
			h.RequestIFlowCookieToken(c)
			return
		}
		h.RequestIFlowToken(c)
	case "meta", "meta-ai", "muse":
		h.RequestMetaToken(c)
	case "copilot", "github-copilot":
		h.RequestCopilotToken(c)
	case "google-ultra", "google-ai-ultra":
		h.RequestGoogleUltraToken(c)
	default:
		writeInvalidFieldError(c, "provider", "不支持的 OAuth provider，可选值：claude、codex、gemini-cli、antigravity、qwen、kimi、xai、devin、iflow、meta、copilot、google-ultra")
	}
}

// ImportOAuthV8 adapts POST /v8/management/oauth/import?provider=vertex.
func (h *Handler) ImportOAuthV8(c *gin.Context) {
	provider := strings.ToLower(strings.TrimSpace(c.Query("provider")))
	if provider == "" || provider == "vertex" {
		h.ImportVertexCredential(c)
		return
	}
	writeInvalidFieldError(c, "provider", "当前仅支持 provider=vertex 服务账号导入")
}
