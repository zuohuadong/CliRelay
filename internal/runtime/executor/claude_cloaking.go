package executor

import (
	"context"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	claudeCloakMaxPrefixFileBytes = 1 << 20 // 1 MiB
	claudeCodeCLIIdentityText     = "You are Claude Code, Anthropic's official CLI for Claude."
	claudeCodeSDKIdentityText     = "You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK."
)

func getClientUserAgent(ctx context.Context) string {
	if ginCtx, ok := ctx.Value(util.ContextKeyGin).(*gin.Context); ok && ginCtx != nil && ginCtx.Request != nil {
		return ginCtx.GetHeader("User-Agent")
	}
	return ""
}

func getCloakConfigFromAuth(auth *cliproxyauth.Auth) (string, bool, []string, bool) {
	if auth == nil || auth.Attributes == nil {
		return "auto", false, nil, false
	}
	cloakMode := auth.Attributes["cloak_mode"]
	if cloakMode == "" {
		cloakMode = "auto"
	}
	strictMode := strings.ToLower(auth.Attributes["cloak_strict_mode"]) == "true"
	var sensitiveWords []string
	if wordsStr := auth.Attributes["cloak_sensitive_words"]; wordsStr != "" {
		sensitiveWords = strings.Split(wordsStr, ",")
		for i := range sensitiveWords {
			sensitiveWords[i] = strings.TrimSpace(sensitiveWords[i])
		}
	}
	cacheUserID := strings.EqualFold(strings.TrimSpace(auth.Attributes["cloak_cache_user_id"]), "true")
	return cloakMode, strictMode, sensitiveWords, cacheUserID
}

func resolveClaudeKeyCloakConfig(cfg *config.Config, auth *cliproxyauth.Auth) *config.CloakConfig {
	if cfg == nil || auth == nil {
		return nil
	}
	apiKey, baseURL := claudeCreds(auth)
	if apiKey == "" {
		return nil
	}
	for i := range cfg.ClaudeKey {
		entry := &cfg.ClaudeKey[i]
		cfgKey := strings.TrimSpace(entry.APIKey)
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if strings.EqualFold(cfgKey, apiKey) {
			if baseURL != "" && cfgBase != "" && !strings.EqualFold(cfgBase, baseURL) {
				continue
			}
			return entry.Cloak
		}
	}
	return nil
}

func resolveCloakIdentityText(entrypoint string) string {
	if strings.EqualFold(strings.TrimSpace(entrypoint), "sdk-cli") {
		return claudeCodeSDKIdentityText
	}
	return claudeCodeCLIIdentityText
}

func loadCloakSystemPromptPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "\n") {
		if info, err := os.Stat(trimmed); err == nil && info.Mode().IsRegular() && info.Size() <= claudeCloakMaxPrefixFileBytes {
			if data, errRead := os.ReadFile(trimmed); errRead == nil {
				return strings.TrimSpace(string(data))
			}
		}
	}
	return trimmed
}

func injectFakeUserID(payload []byte, apiKey string, useCache bool) []byte {
	generateID := func() string {
		if useCache {
			return cachedUserID(apiKey)
		}
		return generateFakeUserID()
	}
	metadata := gjson.GetBytes(payload, "metadata")
	if !metadata.Exists() {
		payload, _ = sjson.SetBytes(payload, "metadata.user_id", generateID())
		return payload
	}
	existingUserID := gjson.GetBytes(payload, "metadata.user_id").String()
	if existingUserID == "" || !isValidUserID(existingUserID) {
		payload, _ = sjson.SetBytes(payload, "metadata.user_id", generateID())
	}
	return payload
}

func checkSystemInstructionsWithMode(payload []byte, strictMode bool) []byte {
	return applyCloakSystemInstructions(payload, strictMode, "cli", "", false)
}

func applyCloakSystemInstructions(payload []byte, strictMode bool, entrypoint, rawPrefix string, callerAsReminder bool) []byte {
	identityText := resolveCloakIdentityText(entrypoint)
	prefixText := loadCloakSystemPromptPrefix(rawPrefix)

	baseSystem := `[]`
	identityBlock, _ := sjson.Set(`{"type":"text","text":""}`, "text", identityText)
	baseSystem, _ = sjson.SetRaw(baseSystem, "-1", identityBlock)
	if prefixText != "" {
		prefixBlock, _ := sjson.Set(`{"type":"text","text":""}`, "text", prefixText)
		baseSystem, _ = sjson.SetRaw(baseSystem, "-1", prefixBlock)
	}

	if strictMode {
		payload, _ = sjson.SetRawBytes(payload, "system", []byte(baseSystem))
		return payload
	}

	system := gjson.GetBytes(payload, "system")
	var callerTexts []string
	if system.IsArray() {
		firstText := gjson.GetBytes(payload, "system.0.text").String()
		if firstText == claudeCodeCLIIdentityText || firstText == claudeCodeSDKIdentityText {
			return payload
		}
		system.ForEach(func(_, part gjson.Result) bool {
			if part.Get("type").String() == "text" {
				if callerAsReminder {
					if t := strings.TrimSpace(part.Get("text").String()); t != "" {
						callerTexts = append(callerTexts, t)
					}
				} else {
					baseSystem, _ = sjson.SetRaw(baseSystem, "-1", part.Raw)
				}
			}
			return true
		})
	} else if system.Type == gjson.String {
		if t := strings.TrimSpace(system.String()); t != "" {
			if callerAsReminder {
				callerTexts = append(callerTexts, t)
			} else {
				blk, _ := sjson.Set(`{"type":"text","text":""}`, "text", t)
				baseSystem, _ = sjson.SetRaw(baseSystem, "-1", blk)
			}
		}
	}

	payload, _ = sjson.SetRawBytes(payload, "system", []byte(baseSystem))
	if callerAsReminder && len(callerTexts) > 0 {
		payload = relocateCallerSystemToFirstUserReminder(payload, callerTexts)
	}
	return payload
}

func relocateCallerSystemToFirstUserReminder(payload []byte, callerTexts []string) []byte {
	messages := gjson.GetBytes(payload, "messages")
	if !messages.IsArray() {
		return payload
	}
	firstUserIdx := -1
	idx := 0
	messages.ForEach(func(_, msg gjson.Result) bool {
		if msg.Get("role").String() == "user" {
			firstUserIdx = idx
			return false
		}
		idx++
		return true
	})
	if firstUserIdx < 0 {
		return payload
	}
	reminderText := "<system-reminder>\n" + strings.Join(callerTexts, "\n\n") + "\n</system-reminder>"
	reminderPart, _ := sjson.Set(`{"type":"text","text":""}`, "text", reminderText)

	contentPath := "messages." + strconvItoa(firstUserIdx) + ".content"
	existing := gjson.GetBytes(payload, contentPath)
	newContent := `[]`
	newContent, _ = sjson.SetRaw(newContent, "-1", reminderPart)
	if existing.IsArray() {
		existing.ForEach(func(_, item gjson.Result) bool {
			newContent, _ = sjson.SetRaw(newContent, "-1", item.Raw)
			return true
		})
	} else if existing.Type == gjson.String && existing.String() != "" {
		userPart, _ := sjson.Set(`{"type":"text","text":""}`, "text", existing.String())
		newContent, _ = sjson.SetRaw(newContent, "-1", userPart)
	}
	payload, _ = sjson.SetRawBytes(payload, contentPath, []byte(newContent))
	return payload
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

func applyCloaking(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth, payload []byte, model string, apiKey string) []byte {
	clientUserAgent := getClientUserAgent(ctx)
	cloakCfg := resolveClaudeKeyCloakConfig(cfg, auth)

	var (
		cloakMode        string
		strictMode       bool
		sensitiveWords   []string
		cacheUserID      bool
		entrypoint       string
		systemPrefix     string
		callerAsReminder bool
	)

	if cloakCfg != nil {
		cloakMode = cloakCfg.Mode
		strictMode = cloakCfg.StrictMode
		sensitiveWords = cloakCfg.SensitiveWords
		entrypoint = cloakCfg.Entrypoint
		systemPrefix = cloakCfg.SystemPromptPrefix
		callerAsReminder = cloakCfg.CallerSystemAsReminder
		if cloakCfg.CacheUserID != nil {
			cacheUserID = *cloakCfg.CacheUserID
		}
	}
	if auth != nil && auth.Attributes != nil {
		if entrypoint == "" {
			entrypoint = strings.TrimSpace(auth.Attributes["cloak_entrypoint"])
		}
		if systemPrefix == "" {
			systemPrefix = strings.TrimSpace(auth.Attributes["cloak_system_prompt_prefix"])
		}
		if !callerAsReminder && strings.EqualFold(strings.TrimSpace(auth.Attributes["cloak_caller_system_as_reminder"]), "true") {
			callerAsReminder = true
		}
	}

	if cloakMode == "" {
		attrMode, attrStrict, attrWords, attrCache := getCloakConfigFromAuth(auth)
		cloakMode = attrMode
		if !strictMode {
			strictMode = attrStrict
		}
		if len(sensitiveWords) == 0 {
			sensitiveWords = attrWords
		}
		if cloakCfg == nil || cloakCfg.CacheUserID == nil {
			cacheUserID = attrCache
		}
	} else if cloakCfg == nil || cloakCfg.CacheUserID == nil {
		_, _, _, attrCache := getCloakConfigFromAuth(auth)
		cacheUserID = attrCache
	}

	if !shouldCloak(cloakMode, clientUserAgent) {
		return payload
	}

	if !strings.HasPrefix(model, "claude-3-5-haiku") {
		payload = applyCloakSystemInstructions(payload, strictMode, entrypoint, systemPrefix, callerAsReminder)
	}

	payload = injectFakeUserID(payload, apiKey, cacheUserID)

	if len(sensitiveWords) > 0 {
		matcher := buildSensitiveWordMatcher(sensitiveWords)
		payload = obfuscateSensitiveWords(payload, matcher)
	}

	return payload
}
