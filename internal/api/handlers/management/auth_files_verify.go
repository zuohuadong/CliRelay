package management

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	managementauthfiles "github.com/router-for-me/CLIProxyAPI/v6/internal/management/authfiles"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
)

const (
	authFileVerifyTimeout      = 45 * time.Second
	authFileVerifySystemAPIKey = "POST /auth-files/verify"
)

// PostAuthFileVerify runs an operator-triggered, account-pinned 1-token isolated
// inference verification against a single credential without failing over to peers.
func (h *Handler) PostAuthFileVerify(c *gin.Context) {
	if h == nil || h.authManager == nil {
		writeServiceUnavailableError(c, "核心凭据管理服务")
		return
	}

	var req struct {
		Name      string `json:"name"`
		AuthID    string `json:"auth_id"`
		AuthIndex string `json:"auth_index"`
		Model     string `json:"model"`
	}
	if c.Request != nil && c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			writeInvalidBodyError(c, err)
			return
		}
	}
	name := firstNonEmptyMgmt(req.Name, req.AuthID, c.Query("name"), c.Query("auth_id"))
	authIndex := firstNonEmptyMgmt(req.AuthIndex, c.Query("auth_index"))
	model := strings.TrimSpace(firstNonEmptyMgmt(req.Model, c.Query("model")))
	if name == "" && authIndex == "" {
		writeMissingFieldError(c, "name", "请通过 name、auth_id 或 auth_index 指定要验证的凭据")
		return
	}

	tenantID := effectiveTenantID(c)
	target := h.lookupTenantAuthForSIWC(tenantID, name, authIndex)
	if target == nil {
		writeNotFoundError(c, "凭据文件", firstNonEmptyMgmt(name, authIndex))
		return
	}

	if model == "" {
		model = h.resolveDefaultVerifyModel(tenantID, target)
	}
	if model == "" {
		writeError(c, http.StatusBadRequest, "verify_model_unavailable", "未能自动推断该凭据支持的验证模型，请在请求中指定 model 参数")
		return
	}

	probeBody, errMarshal := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "OK"}},
		"max_tokens": 1,
		"stream":     false,
	})
	if errMarshal != nil {
		writeInternalError(c, "构造 1-token 验证请求", errMarshal)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), authFileVerifyTimeout)
	defer cancel()
	ctx = context.WithValue(ctx, util.ContextKeyTrustedTenantID, tenantID)
	ctx = context.WithValue(ctx, util.ContextKeyAPIKey, authFileVerifySystemAPIKey)

	meta := probeMetadata(tenantID)
	meta[coreexecutor.PinnedAuthMetadataKey] = target.ID
	meta[coreexecutor.SessionStickyMetadataKey] = "verify:" + uuid.NewString()

	provider := strings.TrimSpace(target.Provider)
	startedAt := time.Now()
	resp, execErr := h.authManager.Execute(ctx, []string{provider}, coreexecutor.Request{
		Model:   model,
		Payload: probeBody,
		Format:  sdktranslator.FromString("openai"),
	}, coreexecutor.Options{
		OriginalRequest: probeBody,
		SourceFormat:    sdktranslator.FromString("openai"),
		Metadata:        meta,
	})
	latencyMs := time.Since(startedAt).Milliseconds()

	fileName := managementauthfiles.PublicFileName(target)
	if execErr != nil {
		sanitized := errclassify.SanitizeText(execErr.Error())
		c.JSON(http.StatusOK, gin.H{
			"status":      "error",
			"ok":          false,
			"verified":    false,
			"auth_id":     target.ID,
			"name":        fileName,
			"provider":    provider,
			"model":       model,
			"duration_ms": latencyMs,
			"error":       sanitized,
		})
		return
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	if latest, exists := h.authManager.GetByID(target.ID); exists && latest != nil {
		cloned := latest.Clone()
		if cloned == nil {
			cloned = latest
		}
		if cloned.Metadata == nil {
			cloned.Metadata = make(map[string]any)
		}
		cloned.Metadata["inference_verified"] = true
		cloned.Metadata["verified_at"] = nowStr
		cloned.Metadata["verified_model"] = model
		cloned.Metadata["requires_sign_in"] = false
		cloned.Metadata["recovery_stage"] = "inference_verified"
		delete(cloned.Metadata, "next_action")
		delete(cloned.Metadata, "recovery_hint")
		cloned.UpdatedAt = time.Now()
		if !managementauthfiles.IsRuntimeOnly(cloned) {
			if _, errSave := h.authFileRepository().Save(ctx, cloned); errSave != nil {
				log.WithError(errSave).Warnf("failed to persist inference_verified metadata for %s", cloned.ID)
			}
		}
		_, _ = h.authManager.Update(coreauth.WithSkipPersist(ctx), cloned)
	}

	c.JSON(http.StatusOK, gin.H{
		"status":      "ok",
		"ok":          true,
		"verified":    true,
		"auth_id":     target.ID,
		"name":        fileName,
		"provider":    provider,
		"model":       model,
		"verified_at": nowStr,
		"duration_ms": latencyMs,
		"reply":       strings.TrimSpace(modelTestContent(resp.Payload)),
	})
}

func (h *Handler) resolveDefaultVerifyModel(tenantID string, target *coreauth.Auth) string {
	if target == nil {
		return ""
	}
	reg := registry.GetGlobalRegistry()
	models, _ := managementauthfiles.ListModelEntriesLiveForTenant(
		context.Background(),
		h.authManager,
		reg,
		reg,
		h.cfg,
		tenantID,
		managementauthfiles.PublicFileName(target),
		false,
	)
	for _, m := range models {
		id, _ := m["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" || strings.Contains(strings.ToLower(id), "image") || strings.Contains(strings.ToLower(id), "video") {
			continue
		}
		return id
	}
	switch strings.ToLower(strings.TrimSpace(target.Provider)) {
	case "codex":
		return "gpt-6.1-sol"
	case "claude":
		return "claude-sonnet-5-5"
	case "gemini", "gemini-interactions", "gemini-cli", "antigravity", "vertex":
		return "gemini-3.8-flash"
	case "xai":
		return "grok-4.7"
	case "kimi", "kimi-ai":
		return "kimi-k3"
	case "devin":
		return "swe-2-flash"
	default:
		return ""
	}
}
