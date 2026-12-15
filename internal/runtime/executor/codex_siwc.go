package executor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	codexauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/codex"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

// isCodexCredentialHTTPToWSEnabled reports whether per-credential HTTP-to-WebSocket
// transport conversion is opted in on a specific Codex credential.
func isCodexCredentialHTTPToWSEnabled(auth *cliproxyauth.Auth) bool {
	if auth == nil {
		return false
	}
	for _, key := range []string{"codex_http_to_ws", "codex-http-to-ws", "http_to_ws", "http-to-ws"} {
		if auth.Attributes != nil {
			switch strings.ToLower(strings.TrimSpace(auth.Attributes[key])) {
			case "true", "1", "yes", "on":
				return true
			case "false", "0", "no", "off":
				return false
			}
		}
		if auth.Metadata != nil {
			switch v := auth.Metadata[key].(type) {
			case bool:
				return v
			case string:
				switch strings.ToLower(strings.TrimSpace(v)) {
				case "true", "1", "yes", "on":
					return true
				case "false", "0", "no", "off":
					return false
				}
			}
		}
	}
	return false
}

// isNativeCodexClientRequest reports whether the inbound request originates from
// a native Codex CLI / Desktop client, which must keep using the outer ChatGPT
// OAuth credential rather than the nested SIWC direct-API credential.
func isNativeCodexClientRequest(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	ginCtx, ok := ctx.Value(util.ContextKeyGin).(*gin.Context)
	if !ok || ginCtx == nil || ginCtx.Request == nil {
		return false
	}
	h := ginCtx.Request.Header
	ua := strings.ToLower(strings.TrimSpace(h.Get("User-Agent")))
	orig := strings.ToLower(strings.TrimSpace(h.Get("Originator")))
	return strings.Contains(ua, "codex_cli_rs") ||
		strings.Contains(ua, "codex-cli") ||
		strings.Contains(orig, "codex") ||
		strings.TrimSpace(h.Get("X-Codex-Beta-Features")) != "" ||
		strings.TrimSpace(h.Get("X-Codex-Turn-Metadata")) != ""
}

// codexCredsForContext resolves the effective bearer token and base URL for a
// Codex request, honoring nested SIWC credentials for non-Codex-client traffic
// when use_siwc is enabled and valid.
func codexCredsForContext(ctx context.Context, auth *cliproxyauth.Auth) (apiKey, baseURL string, usingSIWC bool) {
	apiKey, baseURL = codexCreds(auth)
	if auth == nil || len(auth.Metadata) == 0 {
		return apiKey, baseURL, false
	}
	if auth.Attributes != nil && strings.TrimSpace(auth.Attributes["api_key"]) != "" {
		return apiKey, baseURL, false
	}
	if isNativeCodexClientRequest(ctx) {
		return apiKey, baseURL, false
	}
	siwcData, useSIWC := codexauth.ExtractSIWCFromMetadata(auth.Metadata)
	if !useSIWC || siwcData == nil || siwcData.Invalid || strings.TrimSpace(siwcData.AccessToken) == "" {
		return apiKey, baseURL, false
	}
	siwcBase := strings.TrimSpace(baseURL)
	if siwcBase == "" || isCodexChatGPTBackendBaseURL(auth, siwcBase) {
		siwcBase = codexauth.SIWCResource
	}
	return strings.TrimSpace(siwcData.AccessToken), siwcBase, true
}

func (e *CodexExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	if opts.Alt == "alpha/search" {
		return cliproxyexecutor.Response{}, statusErr{code: http.StatusBadRequest, msg: "token counting is not supported for Alpha Search"}
	}
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat: sdktranslator.FromString("codex"),
	})
	to := execCtx.Execution.TargetFormat
	body, _ := execCtx.TranslateRequestPair(req.Payload)

	body, err := thinking.ApplyThinking(body, req.Model, execCtx.SourceFormat.String(), to.String(), e.Identifier())
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}

	body = ensureTranslatedCodexModel(body, execCtx.BaseModel)
	body = sanitizeCodexResponsesRequest(body)
	sets := map[string][]byte{"stream": util.JSONBool(false)}
	if !gjson.GetBytes(body, "instructions").Exists() {
		sets["instructions"] = util.JSONString(extractSystemMessagesAsInstructions(execCtx.Request.Payload))
	}
	body = util.MutateTopLevelObject(body, sets, []string{
		"previous_response_id",
		"prompt_cache_retention",
		"safety_identifier",
	})

	enc, err := tokenizerForCodexModel(execCtx.BaseModel)
	if err != nil {
		return cliproxyexecutor.Response{}, fmt.Errorf("codex executor: tokenizer init failed: %w", err)
	}

	count, err := countCodexInputTokens(enc, body)
	if err != nil {
		return cliproxyexecutor.Response{}, fmt.Errorf("codex executor: token counting failed: %w", err)
	}

	usageJSON := fmt.Sprintf(`{"response":{"usage":{"input_tokens":%d,"output_tokens":0,"total_tokens":%d}}}`, count, count)
	translated := sdktranslator.TranslateTokenCount(execCtx.Context, to, execCtx.SourceFormat, count, []byte(usageJSON))
	return cliproxyexecutor.Response{Payload: []byte(translated)}, nil
}

func (e *CodexExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	log.Debugf("codex executor: refresh called")
	if auth == nil {
		return nil, statusErr{code: 500, msg: "codex executor: auth is nil"}
	}
	var refreshToken string
	if auth.Metadata != nil {
		if v, ok := auth.Metadata["refresh_token"].(string); ok && v != "" {
			refreshToken = v
		}
	}
	if refreshToken == "" {
		return auth, nil
	}
	proxyURL, errProxy := resolveAuthProxyURLStrict(e.cfg, auth)
	if errProxy != nil {
		return nil, errProxy
	}
	ua, originator := codexAuthClientIdentity(e.cfg, auth, ctx)
	svc := codexauth.NewCodexAuthWithProxy(e.cfg, proxyURL).
		WithClientIdentity(ua, originator).
		WithRefreshReason(codexAuthRefreshReason(auth))
	td, err := svc.RefreshTokensWithRetry(ctx, refreshToken, 3)
	if err != nil {
		recordCodexRefreshFailureMetadata(auth, err)
		return nil, err
	}
	if auth.Metadata == nil {
		auth.Metadata = make(map[string]any)
	}
	auth.Metadata["id_token"] = td.IDToken
	auth.Metadata["access_token"] = td.AccessToken
	if td.RefreshToken != "" {
		auth.Metadata["refresh_token"] = td.RefreshToken
	}
	if td.AccountID != "" {
		auth.Metadata["account_id"] = td.AccountID
	}
	auth.Metadata["email"] = td.Email
	auth.Metadata["expired"] = td.Expire
	auth.Metadata["type"] = "codex"
	now := time.Now().Format(time.RFC3339)
	auth.Metadata["last_refresh"] = now
	auth.Metadata["requires_sign_in"] = false
	auth.Metadata["renewal_verified"] = true
	auth.Metadata["renewal_state"] = "renewal_verified"
	if stage, _ := auth.Metadata["recovery_stage"].(string); stage == "" || stage == "sign_in_required" || stage == "loaded" {
		auth.Metadata["recovery_stage"] = "renewal_verified"
	}
	delete(auth.Metadata, "refresh_error")
	delete(auth.Metadata, "next_action")
	delete(auth.Metadata, "recovery_hint")

	// Also refresh nested SIWC credentials when bound.
	if siwcData, useSIWC := codexauth.ExtractSIWCFromMetadata(auth.Metadata); siwcData != nil &&
		strings.TrimSpace(siwcData.RefreshToken) != "" &&
		strings.TrimSpace(siwcData.ClientID) != "" {
		refreshedSIWC, errSIWC := svc.RefreshSIWCTokens(ctx, siwcData.RefreshToken, siwcData.ClientID, siwcData.DeviceID)
		if errSIWC != nil {
			log.WithError(errSIWC).Warnf("codex executor: nested SIWC refresh failed for %s", auth.ID)
			siwcData.Invalid = true
			siwcData.LastError = "SIWC token refresh failed; re-bind SIWC in panel"
			codexauth.ApplySIWCToMetadata(auth.Metadata, siwcData, useSIWC)
		} else if refreshedSIWC != nil {
			codexauth.ApplySIWCToMetadata(auth.Metadata, refreshedSIWC, useSIWC)
		}
	}
	return auth, nil
}

func recordCodexRefreshFailureMetadata(auth *cliproxyauth.Auth, err error) {
	if auth == nil || err == nil {
		return
	}
	if auth.Metadata == nil {
		auth.Metadata = make(map[string]any)
	}
	var permErr *cliproxyauth.PermanentAuthError
	isPermanent := errors.As(err, &permErr)
	if isPermanent {
		auth.Metadata["requires_sign_in"] = true
		auth.Metadata["renewal_state"] = "sign_in_required"
		auth.Metadata["recovery_stage"] = "sign_in_required"
		auth.Metadata["next_action"] = "sign_in"
		auth.Metadata["recovery_hint"] = "Automatic token renewal was rejected by OpenAI; use targeted re-login on this credential."
		auth.Metadata["refresh_error"] = map[string]any{
			"code":        "sign_in_required",
			"message":     "Automatic renewal failed with a terminal grant rejection",
			"http_status": http.StatusUnauthorized,
		}
		return
	}
	auth.Metadata["renewal_state"] = "retry_scheduled"
	auth.Metadata["refresh_error"] = map[string]any{
		"code":    "transient_refresh_failure",
		"message": "Automatic renewal encountered a temporary failure and will retry",
	}
}
