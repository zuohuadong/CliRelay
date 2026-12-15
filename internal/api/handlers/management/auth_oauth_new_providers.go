package management

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	kimiauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/kimi"
	xaiprovider "github.com/router-for-me/CLIProxyAPI/v6/internal/management/oauth/providers/xai"
	oauthsession "github.com/router-for-me/CLIProxyAPI/v6/internal/management/oauth/session"
	log "github.com/sirupsen/logrus"
)

func (h *Handler) RequestKimiAIToken(c *gin.Context) {
	h.requestKimiTokenWithDomain(c, kimiauth.KimiAIDomain)
}

func (h *Handler) RequestXAIDeviceToken(c *gin.Context) {
	ctx := detachedAuthContext(c)
	proxyURL, errProxy := h.resolveOAuthProxyStrict(c)
	if errProxy != nil {
		respondOAuthProxyUnavailable(c, errProxy)
		return
	}
	_, saveRecord, registerSession, completeProvider := h.tenantOAuthBindings(c)

	result, err := xaiprovider.StartDeviceLogin(ctx, xaiprovider.DeviceLoginOptions{
		Config:     h.cfg,
		ProxyURL:   proxyURL,
		UsingAPI:   queryBool(c, "using_api"),
		SaveRecord: saveRecord,
		Sessions: xaiprovider.SessionCallbacks{
			Register:         registerSession,
			SetError:         SetOAuthSessionError,
			Complete:         CompleteOAuthSession,
			CompleteProvider: completeProvider,
		},
	})
	if err != nil {
		log.WithError(err).Error("failed to start xai device oauth flow")
		c.JSON(http.StatusInternalServerError, oauthStartFailure("failed to start xai device authorization", err))
		return
	}
	c.JSON(http.StatusOK, oauthStartPayload(
		oauthFlowDevice,
		result.AuthURL,
		result.State,
		deviceLoginExpiry(time.Now(), result.ExpiresIn),
		deviceLoginExtra(result.UserCode, result.VerificationURI, result.ExpiresIn),
	))
}

func (h *Handler) RequestMetaToken(c *gin.Context) {
	ctx := detachedAuthContext(c)
	proxyURL, errProxy := h.resolveOAuthProxyStrict(c)
	if errProxy != nil {
		respondOAuthProxyUnavailable(c, errProxy)
		return
	}
	_, saveRecord, registerSession, completeProvider := h.tenantOAuthBindings(c)

	result, err := oauthsession.StartMetaDeviceLogin(ctx, h.cfg, proxyURL, saveRecord, oauthsession.OAuthFlowCallbacks{
		Register:         registerSession,
		SetError:         SetOAuthSessionError,
		Complete:         CompleteOAuthSession,
		CompleteProvider: completeProvider,
	})
	if err != nil {
		log.WithError(err).Error("failed to start meta device oauth flow")
		c.JSON(http.StatusInternalServerError, oauthStartFailure("failed to start meta device authorization", err))
		return
	}
	c.JSON(http.StatusOK, oauthStartPayload(
		oauthFlowDevice,
		result.AuthURL,
		result.State,
		deviceLoginExpiry(time.Now(), result.ExpiresIn),
		deviceLoginExtra(result.UserCode, result.VerificationURI, result.ExpiresIn),
	))
}

func (h *Handler) RequestCopilotToken(c *gin.Context) {
	ctx := detachedAuthContext(c)
	proxyURL, errProxy := h.resolveOAuthProxyStrict(c)
	if errProxy != nil {
		respondOAuthProxyUnavailable(c, errProxy)
		return
	}
	_, saveRecord, registerSession, completeProvider := h.tenantOAuthBindings(c)

	result, err := oauthsession.StartCopilotDeviceLogin(ctx, h.cfg, proxyURL, saveRecord, oauthsession.OAuthFlowCallbacks{
		Register:         registerSession,
		SetError:         SetOAuthSessionError,
		Complete:         CompleteOAuthSession,
		CompleteProvider: completeProvider,
	})
	if err != nil {
		log.WithError(err).Error("failed to start copilot device oauth flow")
		c.JSON(http.StatusInternalServerError, oauthStartFailure("failed to start copilot device authorization", err))
		return
	}
	c.JSON(http.StatusOK, oauthStartPayload(
		oauthFlowDevice,
		result.AuthURL,
		result.State,
		deviceLoginExpiry(time.Now(), result.ExpiresIn),
		deviceLoginExtra(result.UserCode, result.VerificationURI, result.ExpiresIn),
	))
}

func (h *Handler) RequestGoogleUltraToken(c *gin.Context) {
	ctx := detachedAuthContext(c)
	proxyURL, errProxy := h.resolveOAuthProxyStrict(c)
	if errProxy != nil {
		respondOAuthProxyUnavailable(c, errProxy)
		return
	}
	authDir, saveRecord, registerSession, completeProvider := h.tenantOAuthBindings(c)

	result, err := oauthsession.StartGoogleUltraOAuthLogin(ctx, oauthsession.GoogleUltraLoginOptions{
		AuthDir:             authDir,
		Config:              h.cfg,
		ProxyURL:            proxyURL,
		WaitCallback:        WaitOAuthCallbackFile,
		CallbackWaitTimeout: oauthCallbackWaitTimeout,
		SaveRecord:          saveRecord,
		Callbacks: oauthsession.OAuthFlowCallbacks{
			Register:         registerSession,
			SetError:         SetOAuthSessionError,
			Complete:         CompleteOAuthSession,
			CompleteProvider: completeProvider,
		},
	})
	if err != nil {
		if errors.Is(err, oauthsession.ErrGoogleUltraNotConfigured) {
			writeError(c, http.StatusBadRequest, "google_ultra_oauth_not_configured", "尚未配置 Google AI Ultra OAuth 客户端参数，请先在 config.yaml 的 oauth-clients.google-ultra 中配置 client-id 与 client-secret")
			return
		}
		log.WithError(err).Error("failed to start google-ultra oauth flow")
		c.JSON(http.StatusInternalServerError, oauthStartFailure("failed to start google-ultra oauth flow", err))
		return
	}
	c.JSON(http.StatusOK, oauthStartPayload(oauthFlowRedirect, result.AuthURL, result.State, oauthSessionExpiry(time.Now()), nil))
}
