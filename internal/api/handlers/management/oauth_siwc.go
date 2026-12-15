package management

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	codexauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/codex"
	managementauthfiles "github.com/router-for-me/CLIProxyAPI/v6/internal/management/authfiles"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const siwcBindSessionTTL = 5 * time.Minute

type siwcPendingSession struct {
	mu         sync.Mutex
	owner      *Handler
	tenantID   string
	authID     string
	fileName   string
	deviceID   string
	redirect   string
	proxyURL   string
	userAgent  string
	originator string
	pkce       *codexauth.PKCECodes
	expiresAt  time.Time
	exchanging bool
	cancelled  bool
	committed  bool
}

var (
	siwcSessionsMu sync.Mutex
	siwcSessions   = make(map[string]*siwcPendingSession)
)

func putSIWCSession(state string, sess *siwcPendingSession) {
	now := time.Now()
	siwcSessionsMu.Lock()
	for k, v := range siwcSessions {
		if v == nil || now.After(v.expiresAt) {
			delete(siwcSessions, k)
		}
	}
	siwcSessions[state] = sess
	siwcSessionsMu.Unlock()
}

func getSIWCSession(state string) (*siwcPendingSession, bool) {
	siwcSessionsMu.Lock()
	defer siwcSessionsMu.Unlock()
	sess, ok := siwcSessions[state]
	if !ok || sess == nil {
		return nil, false
	}
	if time.Now().After(sess.expiresAt) {
		delete(siwcSessions, state)
		return nil, false
	}
	return sess, true
}

func hasPendingSIWCForAuth(tenantID, authID string) bool {
	now := time.Now()
	siwcSessionsMu.Lock()
	defer siwcSessionsMu.Unlock()
	for k, v := range siwcSessions {
		if v == nil || now.After(v.expiresAt) {
			delete(siwcSessions, k)
			continue
		}
		if !v.cancelled && !v.committed && v.tenantID == tenantID && v.authID == authID {
			return true
		}
	}
	return false
}

func (h *Handler) lookupTenantAuthForSIWC(tenantID, name, authIndex string) *coreauth.Auth {
	if h == nil || h.authManager == nil {
		return nil
	}
	name = strings.TrimSpace(name)
	authIndex = strings.TrimSpace(authIndex)
	if name != "" {
		if found := h.findTenantAuthByFileName(tenantID, name); found != nil {
			return found
		}
	}
	for _, candidate := range h.authManager.ListForTenant(tenantID) {
		if candidate == nil {
			continue
		}
		if authIndex != "" && strings.TrimSpace(candidate.EnsureIndex()) == authIndex {
			return candidate
		}
		if name != "" && (strings.EqualFold(strings.TrimSpace(candidate.ID), name) || strings.EqualFold(strings.TrimSpace(candidate.FileName), name)) {
			return candidate
		}
	}
	return nil
}

// StartSIWCBind initiates Sign in with ChatGPT (SIWC) partition binding on an existing Codex OAuth credential.
func (h *Handler) StartSIWCBind(c *gin.Context) {
	if h == nil || h.cfg == nil || h.authManager == nil {
		writeServiceUnavailableError(c, "SIWC 绑定服务")
		return
	}
	var req struct {
		Name      string `json:"name"`
		AuthIndex string `json:"auth_index"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if strings.TrimSpace(req.Name) == "" && strings.TrimSpace(req.AuthIndex) == "" {
		writeMissingFieldError(c, "name", "请指定要绑定 SIWC 的 Codex 凭据文件名或 auth_index")
		return
	}

	tenantID := effectiveTenantID(c)
	target := h.lookupTenantAuthForSIWC(tenantID, req.Name, req.AuthIndex)
	if target == nil {
		writeNotFoundError(c, "Codex 凭据", firstNonEmptyMgmt(req.Name, req.AuthIndex))
		return
	}
	if !strings.EqualFold(strings.TrimSpace(target.Provider), "codex") || managementauthfiles.IsRuntimeOnly(target) {
		writeError(c, http.StatusBadRequest, "ineligible_siwc_target", "仅支持对已持久化的 Codex OAuth 账号绑定 SIWC 二级凭据")
		return
	}
	accessTok := strings.TrimSpace(managementauthfiles.MetadataString(target.Metadata, "access_token"))
	refreshTok := strings.TrimSpace(managementauthfiles.MetadataString(target.Metadata, "refresh_token"))
	if accessTok == "" || refreshTok == "" {
		writeError(c, http.StatusBadRequest, "ineligible_siwc_target", "目标 Codex 凭据缺少有效的外层 OAuth 令牌，请先完成常规重登后再绑定 SIWC")
		return
	}
	if hasPendingSIWCForAuth(tenantID, target.ID) {
		writeError(c, http.StatusConflict, "siwc_bind_in_progress", "该凭据已有正在进行的 SIWC 绑定会话，请先完成或取消当前会话")
		return
	}

	proxyID := strings.TrimSpace(target.ProxyID)
	if proxyID == "" && target.Metadata != nil {
		proxyID = managementauthfiles.MetadataString(target.Metadata, "proxy_id", "proxy-id", "proxyId")
	}
	fallbackProxyURL := strings.TrimSpace(target.ProxyURL)
	if fallbackProxyURL == "" && target.Metadata != nil {
		fallbackProxyURL = managementauthfiles.MetadataString(target.Metadata, "proxy_url", "proxy-url", "proxyUrl")
	}
	proxyURL, errProxy := h.resolveTenantBoundProxyURLStrict(tenantID, proxyID, fallbackProxyURL)
	if errProxy != nil {
		respondOAuthProxyUnavailable(c, errProxy)
		return
	}

	existingSIWC, _ := codexauth.ExtractSIWCFromMetadata(target.Metadata)
	deviceID := ""
	if existingSIWC != nil && codexauth.IsValidUUID(existingSIWC.DeviceID) {
		deviceID = strings.ToLower(strings.TrimSpace(existingSIWC.DeviceID))
	} else {
		deviceID = strings.ToLower(uuid.NewString())
	}

	pkceCodes, errPKCE := codexauth.GeneratePKCECodes()
	if errPKCE != nil {
		writeInternalError(c, "生成 SIWC PKCE 参数", errPKCE)
		return
	}
	state, errState := codexauth.GenerateRandomBase64URL()
	if errState != nil {
		writeInternalError(c, "生成 SIWC state 参数", errState)
		return
	}
	nonce, errNonce := codexauth.GenerateRandomBase64URL()
	if errNonce != nil {
		writeInternalError(c, "生成 SIWC nonce 参数", errNonce)
		return
	}

	tenantCfg := h.tenantRuntimeConfig(tenantID)
	if tenantCfg == nil {
		tenantCfg = h.cfg
	}
	ua, originator := usage.ResolveCodexAccountClientIdentity(tenantCfg, target)
	svc := codexauth.NewCodexAuthWithProxy(tenantCfg, proxyURL).WithClientIdentity(ua, originator)
	authURL, errURL := svc.GenerateSIWCAuthURL(state, nonce, deviceID, codexauth.SIWCRedirectURI, pkceCodes)
	if errURL != nil {
		writeInternalError(c, "构建 SIWC 授权链接", errURL)
		return
	}

	RegisterOAuthSessionForTenant(state, "codex", tenantID)
	putSIWCSession(state, &siwcPendingSession{
		owner:      h,
		tenantID:   tenantID,
		authID:     target.ID,
		fileName:   managementauthfiles.PublicFileName(target),
		deviceID:   deviceID,
		redirect:   codexauth.SIWCRedirectURI,
		proxyURL:   proxyURL,
		userAgent:  ua,
		originator: originator,
		pkce:       pkceCodes,
		expiresAt:  time.Now().Add(siwcBindSessionTTL),
	})

	c.JSON(http.StatusOK, gin.H{
		"status":     "ok",
		"url":        authURL,
		"state":      state,
		"flow":       "siwc_bind",
		"expires_in": int(siwcBindSessionTTL.Seconds()),
	})
}

// GetSIWCStatus reads local SIWC partition health for a Codex credential without making network calls.
func (h *Handler) GetSIWCStatus(c *gin.Context) {
	if h == nil || h.authManager == nil {
		writeServiceUnavailableError(c, "核心凭据管理服务")
		return
	}
	name := strings.TrimSpace(c.Query("name"))
	authIndex := strings.TrimSpace(c.Query("auth_index"))
	if name == "" && authIndex == "" {
		writeMissingFieldError(c, "name", "请通过查询参数 name 或 auth_index 指定 Codex 凭据")
		return
	}
	target := h.lookupTenantAuthForSIWC(effectiveTenantID(c), name, authIndex)
	if target == nil {
		writeNotFoundError(c, "Codex 凭据", firstNonEmptyMgmt(name, authIndex))
		return
	}
	status, bound, useSIWC, expiresAt := codexauth.LocalSIWCStatus(target.Metadata)
	resp := gin.H{
		"status":     status,
		"use_siwc":   useSIWC,
		"siwc_bound": bound,
	}
	if expiresAt != "" {
		resp["siwc_expires_at"] = expiresAt
	}
	c.JSON(http.StatusOK, resp)
}

// CancelOAuthSession cancels a pending SIWC or standard OAuth login session.
func (h *Handler) CancelOAuthSession(c *gin.Context) {
	state := strings.TrimSpace(c.Query("state"))
	if state == "" {
		writeMissingFieldError(c, "state", "请通过查询参数 state 指定要取消的登录会话")
		return
	}
	if err := ValidateOAuthState(state); err != nil {
		writeInvalidFieldError(c, "state", "OAuth 状态参数格式无效")
		return
	}
	tenantID := effectiveTenantID(c)
	if sess, ok := getSIWCSession(state); ok {
		if sess.tenantID != "" && sess.tenantID != tenantID {
			writeNotFoundError(c, "OAuth 会话", state)
			return
		}
		sess.mu.Lock()
		if sess.committed {
			sess.mu.Unlock()
			c.JSON(http.StatusOK, gin.H{"status": "ok", "cancelled": false})
			return
		}
		sess.cancelled = true
		sess.pkce = nil
		sess.mu.Unlock()
		SetOAuthSessionError(state, "OAuth 登录会话已取消")
		c.JSON(http.StatusOK, gin.H{"status": "ok", "cancelled": true})
		return
	}
	SetOAuthSessionError(state, "OAuth 登录会话已取消")
	c.JSON(http.StatusOK, gin.H{"status": "ok", "cancelled": true})
}

// tryHandleSIWCCallback processes callbacks targeting a pending SIWC bind session.
// Returns true if state belonged to a SIWC bind session and the response was written.
func (h *Handler) tryHandleSIWCCallback(c *gin.Context, req oauthCallbackRequest) bool {
	state := strings.TrimSpace(req.State)
	var parsedRedirect *url.URL
	if rawRedirect := strings.TrimSpace(req.RedirectURL); rawRedirect != "" {
		if u, err := url.Parse(rawRedirect); err == nil {
			parsedRedirect = u
			if state == "" {
				state = strings.TrimSpace(u.Query().Get("state"))
			}
		}
	}
	if state == "" {
		return false
	}
	sess, ok := getSIWCSession(state)
	if !ok {
		return false
	}
	if sess.tenantID != "" && sess.tenantID != effectiveTenantID(c) {
		c.JSON(http.StatusForbidden, gin.H{"status": "error", "code": "oauth_tenant_mismatch", "error": "该 SIWC 绑定会话属于其他租户工作区"})
		return true
	}
	if provider := strings.TrimSpace(req.Provider); provider != "" {
		canonical, errProv := NormalizeOAuthProvider(provider)
		if errProv != nil || canonical != "codex" {
			c.JSON(http.StatusBadRequest, gin.H{"status": "error", "code": "oauth_provider_mismatch", "error": "SIWC 回调 provider 必须为 codex"})
			return true
		}
	}

	code := strings.TrimSpace(req.Code)
	clientID := strings.TrimSpace(req.ClientID)
	oauthErr := strings.TrimSpace(req.Error)
	if parsedRedirect != nil {
		expected, _ := url.Parse(sess.redirect)
		if expected != nil && (parsedRedirect.Scheme != expected.Scheme || parsedRedirect.Host != expected.Host || parsedRedirect.Path != expected.Path) {
			c.JSON(http.StatusBadRequest, gin.H{"status": "error", "code": "invalid_redirect_url", "error": "SIWC 回调地址不匹配，必须来自 http://127.0.0.1:1455/auth/callback"})
			return true
		}
		q := parsedRedirect.Query()
		if code == "" {
			code = strings.TrimSpace(q.Get("code"))
		}
		if clientID == "" {
			clientID = strings.TrimSpace(q.Get("client_id"))
		}
		if oauthErr == "" {
			oauthErr = strings.TrimSpace(q.Get("error"))
		}
	}

	if oauthErr == "" && (code == "" || clientID == "" || clientID == codexauth.SIWCDynamicClientID) {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "code": "missing_siwc_client_id", "error": "SIWC 回调必须同时携带授权码 code 与颁发的 client_id，请粘贴完整的浏览器回调地址栏 URL"})
		return true
	}

	sess.mu.Lock()
	if sess.cancelled || sess.exchanging || sess.committed {
		sess.mu.Unlock()
		c.JSON(http.StatusConflict, gin.H{"status": "error", "code": "siwc_session_conflict", "error": "该 SIWC 绑定会话已处理或已关闭"})
		return true
	}
	if oauthErr != "" {
		sess.cancelled = true
		sess.pkce = nil
		sess.mu.Unlock()
		SetOAuthSessionError(state, "SIWC 授权被拒绝或失败")
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return true
	}
	sess.exchanging = true
	pkce := sess.pkce
	sess.mu.Unlock()

	go h.completeSIWCExchange(state, sess, code, clientID, pkce)
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	return true
}

func (h *Handler) completeSIWCExchange(state string, sess *siwcPendingSession, code, clientID string, pkce *codexauth.PKCECodes) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	tenantCfg := h.tenantRuntimeConfig(sess.tenantID)
	if tenantCfg == nil {
		tenantCfg = h.cfg
	}
	svc := codexauth.NewCodexAuthWithProxy(tenantCfg, sess.proxyURL).WithClientIdentity(sess.userAgent, sess.originator)
	tokenData, errExchange := svc.ExchangeSIWCCodeForTokens(ctx, code, clientID, sess.redirect, sess.deviceID, pkce)

	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.pkce = nil
	if sess.cancelled {
		return
	}
	if errExchange != nil || tokenData == nil {
		log.WithError(errExchange).Warnf("SIWC token exchange failed for auth %s", sess.authID)
		sess.cancelled = true
		SetOAuthSessionError(state, "交换 SIWC 授权码失败，请检查绑定代理后重新发起绑定")
		return
	}

	target, exists := h.authManager.GetByID(sess.authID)
	if !exists || target == nil {
		sess.cancelled = true
		SetOAuthSessionError(state, "目标 Codex 凭据已不存在，无法保存 SIWC 绑定")
		return
	}
	cloned := target.Clone()
	if cloned == nil {
		cloned = target
	}
	cloned.Metadata = codexauth.ApplySIWCToMetadata(cloned.Metadata, tokenData, true)
	cloned.UpdatedAt = time.Now()

	if _, errSave := h.authFileRepository().Save(ctx, cloned); errSave != nil {
		log.WithError(errSave).Errorf("failed to persist SIWC binding for %s", cloned.ID)
		sess.cancelled = true
		SetOAuthSessionError(state, fmt.Sprintf("持久化 SIWC 凭据失败：%v", errSave))
		return
	}
	if _, errUpd := h.authManager.Update(coreauth.WithSkipPersist(ctx), cloned); errUpd != nil {
		log.WithError(errUpd).Warnf("failed to publish SIWC binding into authManager for %s", cloned.ID)
	}
	sess.committed = true
	CompleteOAuthSession(state)
}

func firstNonEmptyMgmt(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
