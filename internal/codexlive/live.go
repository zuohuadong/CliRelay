// Package codexlive forwards Codex Live & OpenAI Realtime WebRTC / WebSocket sessions
// with optional in-process Pion WebRTC media relay, stateless HMAC ephemeral client secrets,
// and non-blocking multi-tenant token billing and word-policy moderation.
package codexlive

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	internalrouting "github.com/router-for-me/CLIProxyAPI/v6/internal/routing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdkusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
)

const (
	defaultUpstreamCallURL = "https://chatgpt.com/backend-api/codex/realtime/calls?intent=quicksilver&architecture=avas"
	defaultLiveModel       = "gpt-live-1-codex"
	maxBodySize            = 16 << 20
)

var (
	errBodyTooLarge           = errors.New("Codex live request body too large")
	errMediaCapacityExhausted = errors.New("Codex live media relay capacity exhausted")
)

var liveProtocolHeaders = []string{
	"OpenAI-Alpha",
	"X-Session-Id",
	"Session-Id",
	"Thread-Id",
	"Originator",
	"OpenAI-Safety-Identifier",
	"OpenAI-Organization",
	"OpenAI-Project",
	"X-Oai-Attestation",
}

type mediaRelaySession interface {
	AcceptUpstreamAnswer(context.Context, string) (string, error)
	SetEventInspector(eventInspector)
	SetCallID(string)
	SetCloseHandler(func(string))
	Close() error
	CloseWithReason(string) error
}

type mediaRelayFactory interface {
	NewSession(context.Context, string, mediaSessionRoute) (mediaRelaySession, string, error)
}

type mediaSessionRoute struct {
	proxyURL   string
	credential string
	authIndex  string
}

type mediaSessionLimiter struct {
	mu     sync.Mutex
	limit  int
	active int
}

// MediaRelayRuntimeStatus describes the live operational state of the Pion WebRTC media relay on this node.
type MediaRelayRuntimeStatus struct {
	Enabled                 bool                              `json:"enabled"`
	Active                  bool                              `json:"active"`
	ActiveSessions          int                               `json:"active_sessions"`
	MaxSessions             int                               `json:"max_sessions"`
	PublicIP                string                            `json:"public_ip,omitempty"`
	UDPPortMin              uint16                            `json:"udp_port_min,omitempty"`
	UDPPortMax              uint16                            `json:"udp_port_max,omitempty"`
	DisablePrivateRemoteIPs bool                              `json:"disable_private_remote_ips"`
	ICEServers              []config.CodexLiveICEServerConfig `json:"ice_servers,omitempty"`
	LastError               string                            `json:"last_error,omitempty"`
}

// HandlerOption configures optional dependencies on Handler.
type HandlerOption func(*Handler)

// WithTokenUsageRecorder wires the per-key/end-user TPM tracker callback.
func WithTokenUsageRecorder(recorder TokenUsageRecorder) HandlerOption {
	return func(h *Handler) {
		h.tokenUsageRecorder = recorder
	}
}

// WithUsageManager overrides the usage manager (primarily for isolated tests).
func WithUsageManager(mgr *sdkusage.Manager) HandlerOption {
	return func(h *Handler) {
		h.usageManager = mgr
	}
}

// WithUpstreamURLs overrides upstream HTTP call and WebSocket sideband base URLs (for tests).
func WithUpstreamURLs(callURL, sidebandBaseURL string) HandlerOption {
	return func(h *Handler) {
		if strings.TrimSpace(callURL) != "" {
			h.upstreamCallURL = strings.TrimSpace(callURL)
		}
		if strings.TrimSpace(sidebandBaseURL) != "" {
			h.sidebandAPIBaseURL = strings.TrimSpace(sidebandBaseURL)
		}
	}
}

// WithTextPolicyEvaluator overrides the word-policy moderation callback (for tests).
func WithTextPolicyEvaluator(fn func(ctx context.Context, tenantID, apiKeyID, endUserID, text string) (bool, string)) HandlerOption {
	return func(h *Handler) {
		h.evaluateTextPolicy = fn
	}
}

// Handler forwards Codex Live & OpenAI Realtime WebRTC and WebSocket sessions.
type Handler struct {
	authManager          *auth.Manager
	cfg                  *config.Config
	sessions             *sessionStore
	clientSecrets        *clientSecretSigner
	upstreamCallURL      string
	sidebandAPIBaseURL   string
	mediaRelayMu         sync.RWMutex
	mediaRelay           mediaRelayFactory
	mediaRelayErr        error
	mediaRelayConfig     config.CodexLiveMediaRelayConfig
	mediaRelayConfigured bool
	mediaLimiter         *mediaSessionLimiter

	usageManager       *sdkusage.Manager
	tokenUsageRecorder TokenUsageRecorder
	evaluateTextPolicy func(ctx context.Context, tenantID, apiKeyID, endUserID, text string) (bool, string)
}

// NewHandler constructs a Codex Live & Realtime handler.
func NewHandler(authManager *auth.Manager, cfg *config.Config, opts ...HandlerOption) *Handler {
	handler := &Handler{
		authManager:        authManager,
		cfg:                cfg,
		sessions:           newSessionStore(),
		clientSecrets:      newClientSecretSigner(),
		upstreamCallURL:    defaultUpstreamCallURL,
		sidebandAPIBaseURL: defaultSidebandAPIBaseURL,
		mediaLimiter:       &mediaSessionLimiter{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(handler)
		}
	}
	if errUpdate := handler.UpdateConfig(cfg); errUpdate != nil {
		log.WithError(errUpdate).Error("failed to configure Codex Live Pion WebRTC media relay")
	}
	return handler
}

// SetAuthManager updates the credential manager reference on reload.
func (h *Handler) SetAuthManager(authManager *auth.Manager) {
	if h == nil {
		return
	}
	h.mediaRelayMu.Lock()
	h.authManager = authManager
	h.mediaRelayMu.Unlock()
}

// UpdateConfig hot-reloads the Pion WebRTC media relay factory and HMAC signing secret.
func (h *Handler) UpdateConfig(cfg *config.Config) error {
	if h == nil {
		return nil
	}
	var relayCfg config.CodexLiveMediaRelayConfig
	var mgmtSecret string
	if cfg != nil {
		relayCfg = config.CleanCodexLiveMediaRelay(cfg.Codex.LiveMediaRelay)
		mgmtSecret = cfg.RemoteManagement.SecretKey
	}
	if h.clientSecrets != nil {
		h.clientSecrets.updateSecret(relayCfg.ClientSecretHMACKey, mgmtSecret)
	}

	h.mediaRelayMu.Lock()
	defer h.mediaRelayMu.Unlock()
	h.cfg = cfg

	if h.mediaRelayConfigured && reflect.DeepEqual(h.mediaRelayConfig, relayCfg) {
		return h.mediaRelayErr
	}
	h.mediaRelayConfig = relayCfg
	h.mediaRelayConfigured = true

	if !relayCfg.Enabled {
		h.mediaRelay = nil
		h.mediaRelayErr = nil
		if h.mediaLimiter != nil {
			h.mediaLimiter.setLimit(relayCfg.EffectiveMaxSessions())
		}
		return nil
	}
	if h.mediaLimiter == nil {
		h.mediaLimiter = &mediaSessionLimiter{}
	}
	factory, errRelay := newMediaRelay(relayCfg, h.mediaLimiter)
	if errRelay != nil {
		h.mediaRelay = nil
		h.mediaRelayErr = errRelay
		return errRelay
	}
	h.mediaRelay = factory
	h.mediaRelayErr = nil
	return nil
}

// MediaRelayStatus snapshots the current runtime state of the Pion WebRTC media relay.
func (h *Handler) MediaRelayStatus() MediaRelayRuntimeStatus {
	if h == nil {
		return MediaRelayRuntimeStatus{MaxSessions: config.DefaultCodexLiveMediaMaxSessions}
	}
	h.mediaRelayMu.RLock()
	cfg := h.mediaRelayConfig
	relay := h.mediaRelay
	relayErr := h.mediaRelayErr
	limiter := h.mediaLimiter
	h.mediaRelayMu.RUnlock()

	activeSessions, maxSessions := 0, cfg.EffectiveMaxSessions()
	if limiter != nil {
		act, lim := limiter.snapshot()
		activeSessions = act
		if lim > 0 {
			maxSessions = lim
		}
	}
	status := MediaRelayRuntimeStatus{
		Enabled:                 cfg.Enabled,
		Active:                  cfg.Enabled && relay != nil && relayErr == nil,
		ActiveSessions:          activeSessions,
		MaxSessions:             maxSessions,
		PublicIP:                cfg.PublicIP,
		UDPPortMin:              cfg.UDPPortMin,
		UDPPortMax:              cfg.UDPPortMax,
		DisablePrivateRemoteIPs: cfg.DisablePrivateRemoteIPs,
		ICEServers:              append([]config.CodexLiveICEServerConfig(nil), cfg.ICEServers...),
	}
	if relayErr != nil {
		status.LastError = relayErr.Error()
	}
	return status
}

func (h *Handler) currentRuntime() (*auth.Manager, *config.Config, mediaRelayFactory, error) {
	if h == nil {
		return nil, nil, nil, nil
	}
	h.mediaRelayMu.RLock()
	mgr := h.authManager
	cfg := h.cfg
	relay := h.mediaRelay
	relayErr := h.mediaRelayErr
	h.mediaRelayMu.RUnlock()
	return mgr, cfg, relay, relayErr
}

// Close releases all active Codex Live WebRTC & Sideband sessions.
func (h *Handler) Close() {
	if h == nil {
		return
	}
	if h.sessions != nil {
		h.sessions.closeAll("server_stopped")
	}
}

// Handle forwards a WebRTC SDP bootstrap request to the Codex realtime calls endpoint.
func (h *Handler) Handle(c *gin.Context) {
	authManager, runtimeConfig, mediaRelay, mediaRelayErr := h.currentRuntime()
	if h == nil || authManager == nil {
		writeLiveError(c, http.StatusServiceUnavailable, "Codex auth manager unavailable")
		return
	}

	body, errRead := readBody(c.Request.Body)
	if errRead != nil {
		status := http.StatusBadRequest
		if errors.Is(errRead, errBodyTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeLiveError(c, status, errRead.Error())
		return
	}
	upstreamBody, upstreamContentType, requestedModel, errPayload := prepareCallRequest(body, c.GetHeader("Content-Type"))
	if errPayload == nil {
		upstreamBody, upstreamContentType, requestedModel, errPayload = applyClientSecretCallSession(upstreamBody, upstreamContentType, requestedModel, clientSecretSession(c))
	}
	upstreamModel := requestedModel
	if errPayload == nil {
		upstreamBody, upstreamModel, errPayload = rewriteCallRequestModel(upstreamBody, upstreamContentType, requestedModel)
	}
	if errPayload != nil {
		writeLiveError(c, http.StatusBadRequest, errPayload.Error())
		return
	}
	if mediaRelayErr != nil {
		writeLiveError(c, http.StatusServiceUnavailable, mediaRelayErr.Error())
		return
	}

	caller := callerScopeFromGin(c)
	ctx := context.WithValue(c.Request.Context(), util.ContextKeyGin, c)
	selected, releaseSlot, errSelect := h.selectCodexOAuth(ctx, c, caller, "")
	if errSelect != nil {
		writeSelectionError(c, errSelect)
		return
	}
	if selected == nil {
		if releaseSlot != nil {
			releaseSlot()
		}
		writeLiveError(c, http.StatusServiceUnavailable, "Codex OAuth credential unavailable")
		return
	}
	slotRetained := false
	defer func() {
		if !slotRetained && releaseSlot != nil {
			releaseSlot()
		}
	}()

	selectedIndex := selected.EnsureIndex()
	var mediaSession mediaRelaySession
	mediaRetained := false

	if mediaRelay != nil {
		clientOffer, errSDP := callRequestSDP(upstreamBody, upstreamContentType)
		if errSDP != nil {
			writeLiveError(c, http.StatusBadRequest, errSDP.Error())
			return
		}
		var upstreamOffer string
		mediaSession, upstreamOffer, errSDP = mediaRelay.NewSession(ctx, clientOffer, mediaSessionRoute{
			proxyURL:   proxyURLForAuth(authManager, runtimeConfig, selected),
			credential: mediaCredentialName(selected, selectedIndex),
			authIndex:  selectedIndex,
		})
		if errSDP != nil {
			status := http.StatusBadGateway
			if errors.Is(errSDP, errMediaCapacityExhausted) {
				status = http.StatusTooManyRequests
			}
			writeLiveError(c, status, errSDP.Error())
			return
		}
		defer func() {
			if !mediaRetained {
				if errClose := mediaSession.CloseWithReason("request_not_retained"); errClose != nil {
					log.WithError(errClose).Debug("codex live media: close unretained session")
				}
			}
		}()
		apiIdent := "POST /v1/realtime/calls"
		if c.Request != nil && strings.Contains(c.Request.URL.Path, "/live") {
			apiIdent = "POST /v1/live"
		}
		mediaSession.SetEventInspector(h.newEventInspector(
			caller,
			requestedModel,
			upstreamModel,
			selected,
			apiIdent,
			func(reason string) {
				_ = mediaSession.CloseWithReason(reason)
			},
		))
		upstreamBody, upstreamContentType, errSDP = replaceCallRequestSDP(upstreamBody, upstreamContentType, upstreamOffer)
		if errSDP != nil {
			writeLiveError(c, http.StatusBadRequest, errSDP.Error())
			return
		}
	}

	baseHeaders := protocolHeaders(c.Request.Header)
	baseHeaders.Set("Content-Type", upstreamContentType)
	headers := baseHeaders.Clone()
	setAccountHeader(headers, selected)
	resp, errRequest := executeCodexOAuthHTTPRequest(ctx, authManager, runtimeConfig, selected, http.MethodPost, h.upstreamCallURL, upstreamBody, headers)
	if errRequest != nil {
		authManager.ReportRealtimeAuthStatus(ctx, selected, upstreamModel, http.StatusBadGateway, nil, errRequest.Error())
		writeLiveError(c, http.StatusBadGateway, errRequest.Error())
		return
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("codex live: close response body error: %v", errClose)
		}
	}()

	responseHeaders := callResponseHeaders(resp.Header)
	responseBody, errResponse := readLimitedBody(resp.Body)
	if errResponse != nil {
		message := "Failed to read Codex live response"
		if errors.Is(errResponse, errBodyTooLarge) {
			message = "Codex live response body too large"
		}
		writeLiveError(c, http.StatusBadGateway, message)
		return
	}
	authManager.ReportRealtimeAuthStatus(ctx, selected, upstreamModel, resp.StatusCode, resp.Header, string(responseBody))
	if resp.StatusCode == http.StatusUnauthorized {
		log.WithField("status", resp.StatusCode).Warn("codex live upstream request returned 401 unauthorized")
	}

	responseBodyToWrite := responseBody
	success := resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices
	callID := ""
	if success {
		callID = callIDFromLocation(resp.Header.Get("Location"))
		if callID == "" && mediaSession != nil {
			writeLiveError(c, http.StatusBadGateway, "Codex live response is missing a valid call ID")
			return
		}
		if mediaSession != nil {
			mediaSession.SetCallID(callID)
		}
		if callID != "" && strings.Contains(c.Request.URL.Path, "/realtime") {
			responseHeaders.Set("Location", "/v1/realtime/calls/"+callID)
		}
	}
	if success && mediaSession != nil {
		upstreamAnswer, errSDP := callResponseSDP(responseBody, resp.Header.Get("Content-Type"))
		if errSDP != nil {
			writeLiveError(c, http.StatusBadGateway, errSDP.Error())
			return
		}
		downstreamAnswer, errAnswer := mediaSession.AcceptUpstreamAnswer(ctx, upstreamAnswer)
		if errAnswer != nil {
			writeLiveError(c, http.StatusBadGateway, errAnswer.Error())
			return
		}
		responseBodyToWrite = []byte(downstreamAnswer)
		responseHeaders.Set("Content-Type", "application/sdp")
	}

	var storedSession liveSession
	sessionStored := false
	if success && h.sessions != nil && callID != "" {
		session := liveSession{
			authID:         selected.ID,
			model:          upstreamModel,
			requestedModel: requestedModel,
			media:          mediaSession,
			caller:         caller,
			releaseSlot:    releaseSlot,
		}
		session.ownerPrincipal, session.ownerProvider = requestOwner(c)
		if principal, ok := c.Get(ClientSecretPrincipalContextKey); ok {
			session.clientSecretPrincipal, _ = principal.(string)
		}
		storedSession = h.sessions.put(callID, session)
		sessionStored = storedSession.callID != ""
		slotRetained = sessionStored
		if mediaSession != nil {
			mediaSession.SetCloseHandler(func(reason string) {
				h.sessions.complete(storedSession, reason)
			})
			mediaRetained = true
		}
	}

	writeResponseHeaders(c.Writer.Header(), responseHeaders)
	c.Status(resp.StatusCode)
	if _, errWrite := c.Writer.Write(responseBodyToWrite); errWrite != nil {
		if sessionStored {
			h.sessions.complete(storedSession, "response_write_failed")
		}
		log.WithError(errWrite).Warn("codex live: write response body failed")
	}
}

func (h *Handler) selectCodexOAuth(ctx context.Context, c *gin.Context, caller callerScope, pinnedAuthID string) (*auth.Auth, func(), error) {
	authManager, _, _, _ := h.currentRuntime()
	if authManager == nil {
		return nil, nil, errors.New("Codex auth manager unavailable")
	}
	meta := make(map[string]any, 4)
	if caller.TenantID != "" {
		meta[coreexecutor.TenantMetadataKey] = caller.TenantID
	}
	if pinnedAuthID != "" {
		meta[coreexecutor.PinnedAuthMetadataKey] = pinnedAuthID
	}
	if c != nil {
		if accMeta, exists := c.Get("accessMetadata"); exists {
			m, _ := accMeta.(map[string]string)
			coreexecutor.CopyAccessSelectionScope(m, meta)
		}
		if routeVal, exists := c.Get(internalrouting.GinPathRouteContextKey); exists {
			if route, ok := routeVal.(*internalrouting.PathRouteContext); ok && route != nil {
				if group := strings.TrimSpace(route.Group); group != "" {
					meta[coreexecutor.RouteGroupMetadataKey] = group
				}
				if fallback := strings.TrimSpace(route.Fallback); fallback != "" {
					meta[coreexecutor.RouteFallbackMetadataKey] = fallback
				}
			}
		}
	}
	opts := coreexecutor.Options{
		Headers:  liveSelectionHeaders(c),
		Metadata: meta,
	}
	return authManager.SelectCodexOAuth(ctx, opts)
}

func mediaCredentialName(selected *auth.Auth, authIndex string) string {
	if selected == nil {
		return strings.TrimSpace(authIndex)
	}
	if label := strings.TrimSpace(selected.Label); label != "" {
		return label
	}
	if fileName := strings.TrimSpace(selected.FileName); fileName != "" {
		if baseName := strings.TrimSpace(filepath.Base(fileName)); baseName != "" && baseName != "." {
			return baseName
		}
	}
	return strings.TrimSpace(authIndex)
}
