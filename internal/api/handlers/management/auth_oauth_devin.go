package management

// Devin / Cognition sign-in for the panel.
//
// Devin's CLI login is a PKCE authorization-code flow against app.devin.ai that
// ends with a permanent session token. Three entry points cover the ways an
// operator gets one:
//
//	GET  /devin-auth-url        start the browser flow, return the URL to open
//	GET  /devin-oauth-callback  where app.devin.ai redirects back (public)
//	POST /devin-oauth-import    paste an existing devin-session-token$… value
//
// The PKCE verifier never leaves the server: it is parked per state until the
// browser comes back, then used once.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	devinauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/devin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/misc"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	devinCallbackPath   = "/devin-oauth-callback"
	devinPendingTTL     = 10 * time.Minute
	devinPendingMaxSize = 512
)

type devinPendingFlow struct {
	verifier  string
	createdAt time.Time
}

var devinPendingFlows = struct {
	sync.Mutex
	flows map[string]devinPendingFlow
}{flows: make(map[string]devinPendingFlow)}

// parkDevinFlow stores a PKCE verifier for one state.
func parkDevinFlow(state, verifier string, now time.Time) {
	if state == "" {
		return
	}
	devinPendingFlows.Lock()
	defer devinPendingFlows.Unlock()
	if len(devinPendingFlows.flows) >= devinPendingMaxSize {
		for key, flow := range devinPendingFlows.flows {
			if now.Sub(flow.createdAt) > devinPendingTTL {
				delete(devinPendingFlows.flows, key)
			}
		}
	}
	devinPendingFlows.flows[state] = devinPendingFlow{verifier: verifier, createdAt: now}
}

// takeDevinFlow reads and removes the verifier for a state.
func takeDevinFlow(state string, now time.Time) (string, bool) {
	if state == "" {
		return "", false
	}
	devinPendingFlows.Lock()
	defer devinPendingFlows.Unlock()
	flow, ok := devinPendingFlows.flows[state]
	if !ok {
		return "", false
	}
	delete(devinPendingFlows.flows, state)
	if now.Sub(flow.createdAt) > devinPendingTTL {
		return "", false
	}
	return flow.verifier, true
}

// devinService builds the auth service with the request's proxy settings applied.
func (h *Handler) devinService(ctx context.Context) *devinauth.DevinAuthService {
	client := &http.Client{Timeout: 30 * time.Second}
	if h != nil && h.cfg != nil {
		client = util.SetProxy(&h.cfg.SDKConfig, client)
	}
	_ = ctx
	return devinauth.NewDevinAuthService(client)
}

// RequestDevinToken starts the browser flow and returns the URL to open.
func (h *Handler) RequestDevinToken(c *gin.Context) {
	ctx := detachedAuthContext(c)
	state, errState := misc.GenerateRandomState()
	if errState != nil {
		writeError(c, http.StatusInternalServerError, "state_generation_failed", "生成 Devin 登录状态标识失败，请稍后重试")
		return
	}
	pkce, errPKCE := devinauth.GeneratePKCECodes()
	if errPKCE != nil {
		writeError(c, http.StatusInternalServerError, "pkce_generation_failed", "生成 Devin OAuth 安全校验参数（PKCE）失败，请稍后重试")
		return
	}
	redirectURI, errCallback := h.managementCallbackURL(devinCallbackPath)
	if errCallback != nil {
		writeError(c, http.StatusInternalServerError, "callback_server_unavailable", "无法确定 Devin 登录回调地址，请检查服务监听端口配置")
		return
	}

	parkDevinFlow(state, pkce.CodeVerifier, time.Now())
	authURL := h.devinService(ctx).BuildAuthorizationURL(redirectURI, pkce.CodeChallenge, state)

	c.JSON(http.StatusOK, gin.H{
		"status":       "ok",
		"url":          authURL,
		"state":        state,
		"redirect_uri": redirectURI,
	})
}

// HandleDevinOAuthCallback completes the flow the browser was sent into.
func (h *Handler) HandleDevinOAuthCallback(c *gin.Context) {
	ctx := detachedAuthContext(c)
	state := strings.TrimSpace(c.Query("state"))
	code := strings.TrimSpace(c.Query("code"))
	errQuery := strings.TrimSpace(c.Query("error"))

	if errQuery != "" {
		message := errQuery
		if desc := strings.TrimSpace(c.Query("error_description")); desc != "" {
			message += ": " + desc
		}
		h.renderDevinCallback(c, false, message)
		return
	}
	if code == "" {
		h.renderDevinCallback(c, false, "缺少授权码")
		return
	}

	verifier, ok := takeDevinFlow(state, time.Now())
	if !ok {
		h.renderDevinCallback(c, false, "登录会话已过期或 state 不匹配，请重新发起登录")
		return
	}

	service := h.devinService(ctx)
	token, errExchange := service.ExchangeCodeForToken(ctx, code, verifier)
	if errExchange != nil {
		log.WithError(errExchange).Warn("devin: authorization code exchange failed")
		h.renderDevinCallback(c, false, "授权码换取会话令牌失败")
		return
	}

	record, errRecord := service.CreateAuthRecord(ctx, devinauth.FormatSessionToken(token))
	if errRecord != nil {
		log.WithError(errRecord).Warn("devin: failed to build the credential record")
		h.renderDevinCallback(c, false, "创建 Devin 凭证失败")
		return
	}
	if _, errSave := h.saveTokenRecord(ctx, record); errSave != nil {
		log.WithError(errSave).Warn("devin: failed to save the credential")
		h.renderDevinCallback(c, false, "保存 Devin 凭证失败")
		return
	}

	log.Infof("devin: signed in %s", record.Label)
	h.renderDevinCallback(c, true, "")
}

// ImportDevinSessionToken stores a session token the operator already holds,
// which covers machines where the browser flow cannot reach this server.
func (h *Handler) ImportDevinSessionToken(c *gin.Context) {
	ctx := detachedAuthContext(c)
	var body struct {
		SessionToken string `json:"session_token"`
	}
	if errBind := c.ShouldBindJSON(&body); errBind != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请求体不是合法 JSON")
		return
	}
	token := devinauth.FormatSessionToken(body.SessionToken)
	if token == "" {
		writeError(c, http.StatusBadRequest, "session_token_required", "需要提供 Devin 会话令牌")
		return
	}

	service := h.devinService(ctx)
	record, errRecord := service.CreateAuthRecord(ctx, token)
	if errRecord != nil {
		log.WithError(errRecord).Warn("devin: failed to build the credential record")
		writeError(c, http.StatusBadRequest, "invalid_session_token", "该会话令牌不可用")
		return
	}
	savedPath, errSave := h.saveTokenRecord(ctx, record)
	if errSave != nil {
		log.WithError(errSave).Warn("devin: failed to save the credential")
		writeError(c, http.StatusInternalServerError, "save_failed", "保存 Devin 凭证失败")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"status":   "ok",
		"id":       record.ID,
		"label":    record.Label,
		"saved_as": savedPath,
	})
}

// renderDevinCallback answers the browser tab the flow ends in.
func (h *Handler) renderDevinCallback(c *gin.Context, ok bool, message string) {
	status := http.StatusOK
	title := "Authentication Complete"
	detail := "You have successfully signed in to Devin. You may close this window."
	if !ok {
		status = http.StatusBadRequest
		title = "Authentication Failed"
		detail = message
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Status(status)
	_, _ = c.Writer.WriteString(fmt.Sprintf(`<!DOCTYPE html>
<html lang="en"><head><meta charset="UTF-8"><title>%s - Devin</title>
<style>body{font-family:-apple-system,Segoe UI,Roboto,sans-serif;display:flex;justify-content:center;align-items:center;height:100vh;margin:0;background:#0f172a;color:#f8fafc}
.card{background:#1e293b;padding:2.5rem;border-radius:12px;max-width:420px;text-align:center}h2{margin-top:0;color:%s}p{color:#94a3b8;font-size:15px}</style>
</head><body><div class="card"><h2>%s</h2><p>%s</p></div></body></html>`,
		title, map[bool]string{true: "#38bdf8", false: "#f87171"}[ok], title, messageOr(detail, "")))
}

func messageOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// ensure the credential type is referenced so an import trimmed in a future edit
// cannot leave the import unused.
var _ = coreauth.Auth{}
