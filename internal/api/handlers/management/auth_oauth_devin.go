package management

// Devin / Cognition sign-in for the panel.
//
// Devin's CLI login is a PKCE authorization-code flow against app.devin.ai that
// ends with a permanent session token. Three entry points cover the ways an
// operator gets one:
//
//	GET  /devin-auth-url        start the flow, return the URL to open
//	GET  /devin-oauth-callback  redirect target for a same-host install (public)
//	POST /devin-oauth-import    paste an existing devin-session-token$… value
//
// The panel's generic POST /oauth-callback also works: both callback routes hand
// the code to the pending OAuth session, which is what the started flow is
// waiting on, and the verifier never leaves the server.

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	devinauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/devin"
	devinprovider "github.com/router-for-me/CLIProxyAPI/v6/internal/management/oauth/providers/devin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	log "github.com/sirupsen/logrus"
)

// devinService builds the auth service with the operator's proxy settings applied.
func (h *Handler) devinService() *devinauth.DevinAuthService {
	client := util.SetProxy(&h.cfg.SDKConfig, &http.Client{Timeout: 30 * time.Second})
	return devinauth.NewDevinAuthService(client)
}

// RequestDevinToken starts the flow and returns the URL to open.
func (h *Handler) RequestDevinToken(c *gin.Context) {
	ctx := detachedAuthContext(c)
	authDir, saveRecord, registerSession, completeProvider := h.tenantOAuthBindings(c)

	result, err := devinprovider.StartOAuthLogin(ctx, devinprovider.OAuthLoginOptions{
		Config:              h.cfg,
		AuthDir:             authDir,
		ProxyURL:            h.resolveOAuthProxyURL(c),
		CallbackWaitTimeout: oauthCallbackWaitTimeout,
		// Devin only accepts http://127.0.0.1:<port>/callback and nothing else,
		// so the flow answers it with a loopback forwarder that proxies to the
		// public route below.
		WebUI:          isWebUIRequest(c),
		CallbackTarget: h.managementCallbackURL,
		WaitCallback:   WaitOAuthCallbackFile,
		SaveRecord:     saveRecord,
		Sessions: devinprovider.SessionCallbacks{
			Register:         registerSession,
			SetError:         SetOAuthSessionError,
			Complete:         CompleteOAuthSession,
			CompleteProvider: completeProvider,
		},
	})
	if err != nil {
		log.WithError(err).Warn("devin: failed to start the oauth flow")
		switch {
		case isError(err, devinprovider.ErrPKCEGeneration):
			writeError(c, http.StatusInternalServerError, "pkce_generation_failed", "生成 Devin OAuth 安全校验参数（PKCE）失败，请稍后重试")
		case isError(err, devinprovider.ErrStateGeneration):
			writeError(c, http.StatusInternalServerError, "state_generation_failed", "生成 Devin 登录状态标识（state）失败，请稍后重试")
		case isError(err, devinprovider.ErrCallbackStart):
			writeError(c, http.StatusInternalServerError, "callback_server_unavailable", "无法启动 Devin 登录的本地回调监听，请稍后重试")
		case isError(err, devinprovider.ErrAuthURL):
			writeError(c, http.StatusInternalServerError, "callback_server_unavailable", "无法确定 Devin 登录回调地址，请检查服务监听端口配置")
		default:
			writeError(c, http.StatusInternalServerError, "oauth_start_failed", "发起 Devin 登录失败")
		}
		return
	}

	c.JSON(http.StatusOK, oauthStartPayload(oauthFlowRedirect, result.AuthURL, result.State, oauthSessionExpiry(time.Now()), nil))
}

// HandleDevinOAuthCallback receives the browser redirect and hands the code to
// the pending session, the same handoff POST /oauth-callback performs.
func (h *Handler) HandleDevinOAuthCallback(c *gin.Context) {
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
	if state == "" || code == "" {
		h.renderDevinCallback(c, false, "回调地址缺少 code 或 state")
		return
	}
	if _, errState := NormalizeOAuthProvider("devin"); errState != nil {
		h.renderDevinCallback(c, false, "服务端未启用 Devin 登录")
		return
	}
	if _, errWrite := WriteOAuthCallbackFileForPendingSession(h.cfg.AuthDir, "devin", state, code, ""); errWrite != nil {
		log.WithError(errWrite).Warn("devin: callback handoff failed")
		h.renderDevinCallback(c, false, "登录会话已过期，请重新发起 Devin 登录")
		return
	}
	h.renderDevinCallback(c, true, "")
}

// ImportDevinSessionToken stores a session token the operator already holds,
// which covers machines where the browser cannot reach this server.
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

	service := h.devinService()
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
	accent := "#38bdf8"
	if !ok {
		status = http.StatusBadRequest
		title = "Authentication Failed"
		detail = message
		accent = "#f87171"
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Status(status)
	_, _ = c.Writer.WriteString(fmt.Sprintf(`<!DOCTYPE html>
<html lang="en"><head><meta charset="UTF-8"><title>%s - Devin</title>
<style>body{font-family:-apple-system,Segoe UI,Roboto,sans-serif;display:flex;justify-content:center;align-items:center;height:100vh;margin:0;background:#0f172a;color:#f8fafc}
.card{background:#1e293b;padding:2.5rem;border-radius:12px;max-width:420px;text-align:center}h2{margin-top:0;color:%s}p{color:#94a3b8;font-size:15px}</style>
</head><body><div class="card"><h2>%s</h2><p>%s</p></div></body></html>`,
		title, accent, title, detail))
}

// isError reports whether err wraps target.
func isError(err, target error) bool {
	if err == nil || target == nil {
		return false
	}
	return err == target || strings.Contains(err.Error(), target.Error())
}
