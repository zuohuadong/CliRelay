package codexlive

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	defaultSidebandAPIBaseURL = "wss://api.openai.com/v1"
	sessionLifetime           = time.Hour
)

var (
	callIDPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	sidebandUpgrader = websocket.Upgrader{
		ReadBufferSize:  16 << 10,
		WriteBufferSize: 16 << 10,
		CheckOrigin:     util.WebsocketOriginAllowed,
	}
)

type sidebandStyle int

const (
	sidebandFrameless sidebandStyle = iota
	sidebandRealtimeCalls
	sidebandRealtimeQuery
)

type sessionClaim int

const (
	sessionClaimMissing sessionClaim = iota
	sessionClaimBusy
	sessionClaimAcquired
)

type liveSessionResources struct {
	mu      sync.Mutex
	closed  bool
	closers []func() error
}

func (r *liveSessionResources) add(closers ...func() error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		for _, closer := range closers {
			if closer != nil {
				_ = closer()
			}
		}
		return
	}
	r.closers = append(r.closers, closers...)
	r.mu.Unlock()
}

func (r *liveSessionResources) close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	closers := r.closers
	r.closers = nil
	r.mu.Unlock()
	for _, closer := range closers {
		if closer != nil {
			_ = closer()
		}
	}
}

type liveSession struct {
	callID                string
	token                 uint64
	authID                string
	model                 string
	requestedModel        string
	ownerPrincipal        string
	ownerProvider         string
	clientSecretPrincipal string
	caller                callerScope
	media                 mediaRelaySession
	resources             *liveSessionResources
	releaseSlot           func()
}

type storedSession struct {
	session liveSession
	claimed bool
	timer   *time.Timer
}

type sessionStore struct {
	mu       sync.Mutex
	sessions map[string]*storedSession
	next     uint64
	lifetime time.Duration
}

func newSessionStore() *sessionStore {
	return &sessionStore{
		sessions: make(map[string]*storedSession),
		lifetime: sessionLifetime,
	}
}

func (s *sessionStore) put(callID string, session liveSession) liveSession {
	if s == nil || !callIDPattern.MatchString(callID) {
		return liveSession{}
	}
	if session.resources == nil {
		session.resources = &liveSessionResources{}
	}
	s.mu.Lock()
	s.next++
	session.callID = callID
	session.token = s.next
	previous := s.sessions[callID]
	entry := &storedSession{session: session}
	entry.timer = time.AfterFunc(s.expiryDuration(), func() {
		s.expire(callID, session.token)
	})
	s.sessions[callID] = entry
	s.mu.Unlock()

	if previous != nil {
		if previous.timer != nil {
			previous.timer.Stop()
		}
		if previous.session.resources != nil && previous.session.resources != session.resources {
			previous.session.resources.close()
		}
		if previous.session.media != nil && previous.session.media != session.media {
			_ = previous.session.media.CloseWithReason("session_replaced")
		}
		if previous.session.releaseSlot != nil {
			previous.session.releaseSlot()
		}
	}
	return session
}

func (s *sessionStore) claim(callID string) (liveSession, sessionClaim) {
	if s == nil || !callIDPattern.MatchString(callID) {
		return liveSession{}, sessionClaimMissing
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.sessions[callID]
	if entry == nil {
		return liveSession{}, sessionClaimMissing
	}
	if entry.claimed {
		return liveSession{}, sessionClaimBusy
	}
	entry.claimed = true
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	return entry.session, sessionClaimAcquired
}

func (s *sessionStore) release(session liveSession) {
	if s == nil || session.callID == "" {
		return
	}
	s.mu.Lock()
	entry := s.sessions[session.callID]
	if entry == nil || entry.session.token != session.token || !entry.claimed {
		s.mu.Unlock()
		return
	}
	entry.claimed = false
	entry.timer = time.AfterFunc(s.expiryDuration(), func() {
		s.expire(session.callID, session.token)
	})
	s.mu.Unlock()
}

func (s *sessionStore) complete(session liveSession, reason string) {
	if s == nil || session.callID == "" {
		endLiveSession(session, reason)
		return
	}
	s.mu.Lock()
	entry := s.sessions[session.callID]
	if entry == nil || entry.session.token != session.token {
		s.mu.Unlock()
		return
	}
	delete(s.sessions, session.callID)
	if entry.timer != nil {
		entry.timer.Stop()
	}
	s.mu.Unlock()
	endLiveSession(entry.session, reason)
}

func (s *sessionStore) closeAll(reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	entries := make([]*storedSession, 0, len(s.sessions))
	for callID, entry := range s.sessions {
		delete(s.sessions, callID)
		if entry.timer != nil {
			entry.timer.Stop()
		}
		entries = append(entries, entry)
	}
	s.mu.Unlock()
	for _, entry := range entries {
		endLiveSession(entry.session, reason)
	}
}

func (s *sessionStore) expiryDuration() time.Duration {
	if s.lifetime > 0 {
		return s.lifetime
	}
	return sessionLifetime
}

func (s *sessionStore) expire(callID string, token uint64) {
	s.mu.Lock()
	entry := s.sessions[callID]
	if entry == nil || entry.session.token != token || entry.claimed {
		s.mu.Unlock()
		return
	}
	delete(s.sessions, callID)
	s.mu.Unlock()
	endLiveSession(entry.session, "session_expired")
}

func (s *sessionStore) peek(callID string) (liveSession, bool) {
	if s == nil {
		return liveSession{}, false
	}
	s.mu.Lock()
	entry := s.sessions[callID]
	s.mu.Unlock()
	if entry == nil {
		return liveSession{}, false
	}
	return entry.session, true
}

func endLiveSession(session liveSession, reason string) {
	if session.resources != nil {
		session.resources.close()
	}
	if session.media != nil {
		if errClose := session.media.CloseWithReason(reason); errClose != nil {
			log.WithError(errClose).Debug("codex live media: close completed session")
		}
	}
	if session.releaseSlot != nil {
		session.releaseSlot()
	}
}

// HandleSideband bridges an established WebRTC call's sideband WebSocket to the pinned Codex OAuth credential.
func (h *Handler) HandleSideband(c *gin.Context) {
	authManager, runtimeConfig, _, _ := h.currentRuntime()
	if h == nil || authManager == nil || h.sessions == nil {
		writeLiveError(c, http.StatusServiceUnavailable, "Codex live session service unavailable")
		return
	}
	if !websocket.IsWebSocketUpgrade(c.Request) {
		c.Header("Upgrade", "websocket")
		writeLiveError(c, http.StatusUpgradeRequired, "WebSocket upgrade required")
		return
	}
	style, callID, valid := sidebandTarget(c)
	if !valid {
		writeLiveError(c, http.StatusBadRequest, "Invalid Realtime call ID")
		return
	}

	session, claim := h.sessions.claim(callID)
	switch claim {
	case sessionClaimMissing:
		writeLiveError(c, http.StatusNotFound, "Realtime call not found")
		return
	case sessionClaimBusy:
		writeLiveError(c, http.StatusConflict, "Realtime call sideband is already connected")
		return
	}

	consumeSession := false
	defer func() {
		if consumeSession {
			h.sessions.complete(session, "session_closed")
			return
		}
		h.sessions.release(session)
	}()

	if ownerPrincipal, ownerProvider := requestOwner(c); session.ownerPrincipal != "" && (ownerPrincipal != session.ownerPrincipal || ownerProvider != session.ownerProvider) {
		writeLiveError(c, http.StatusForbidden, "Realtime call belongs to another API principal")
		return
	}

	caller := callerScopeFromGin(c)
	if caller.TenantID == "" {
		caller = session.caller
	}
	ctx := context.WithValue(c.Request.Context(), util.ContextKeyGin, c)
	selected, releaseTempSlot, errSelect := h.selectCodexOAuth(ctx, c, caller, session.authID)
	if errSelect != nil {
		writeSelectionError(c, errSelect)
		return
	}
	if releaseTempSlot != nil {
		defer releaseTempSlot()
	}
	if selected == nil {
		writeLiveError(c, http.StatusServiceUnavailable, "Codex auth unavailable")
		return
	}

	upstreamURL := buildSidebandURL(h.sidebandAPIBaseURL, style, callID)
	upstreamHTTPURL := websocketHTTPURL(upstreamURL)
	dialUpstream := func(current *auth.Auth) (*websocket.Conn, *http.Response, error) {
		req, errRequest := http.NewRequestWithContext(ctx, http.MethodGet, upstreamHTTPURL, nil)
		if errRequest != nil {
			return nil, nil, errRequest
		}
		req.Header = protocolHeaders(c.Request.Header)
		setAccountHeader(req.Header, current)
		if errPrepare := prepareCodexOAuthRequest(ctx, authManager, current, req); errPrepare != nil {
			return nil, nil, errPrepare
		}
		dialer := newProxyAwareSidebandDialer(authManager, runtimeConfig, current)
		dialer.Subprotocols = filteredDownstreamSubprotocols(c.Request)
		return dialer.DialContext(ctx, upstreamURL, req.Header)
	}

	upstream, handshakeResponse, errDial := dialUpstream(selected)
	if errDial != nil {
		status := http.StatusBadGateway
		var respHeaders http.Header
		if handshakeResponse != nil && handshakeResponse.StatusCode > 0 {
			status = handshakeResponse.StatusCode
			respHeaders = handshakeResponse.Header
		}
		body := handleSidebandDialError(c, handshakeResponse, errDial)
		authManager.ReportRealtimeAuthStatus(ctx, selected, session.model, status, respHeaders, string(body))
		return
	}
	if handshakeResponse != nil && handshakeResponse.Body != nil {
		_ = handshakeResponse.Body.Close()
	}
	authManager.ReportRealtimeAuthStatus(ctx, selected, session.model, http.StatusSwitchingProtocols, nil, "")

	closeUpstream := websocketCloseFunc("upstream", upstream)
	defer func() { _ = closeUpstream() }()

	upgradeHeaders := make(http.Header)
	if subprotocol := upstream.Subprotocol(); subprotocol != "" {
		upgradeHeaders.Set("Sec-WebSocket-Protocol", subprotocol)
	}
	downstream, errUpgrade := sidebandUpgrader.Upgrade(c.Writer, c.Request, upgradeHeaders)
	if errUpgrade != nil {
		_ = closeUpstream()
		return
	}
	closeDownstream := websocketCloseFunc("downstream", downstream)
	defer func() { _ = closeDownstream() }()

	if session.resources != nil {
		session.resources.add(closeUpstream, closeDownstream)
	}
	consumeSession = true

	inspector := h.newEventInspector(
		caller,
		session.requestedModel,
		session.model,
		selected,
		"GET /v1/realtime/calls/:call_id",
		func(reason string) {
			payload := websocket.FormatCloseMessage(websocket.ClosePolicyViolation, reason)
			_ = downstream.WriteControl(websocket.CloseMessage, payload, noDeadline())
			_ = upstream.WriteControl(websocket.CloseMessage, payload, noDeadline())
			_ = closeDownstream()
			_ = closeUpstream()
			h.sessions.complete(session, reason)
		},
	)

	if errRelay := relayWebsocketsWithInspector(downstream, upstream, inspector); errRelay != nil && !isNormalWebsocketClose(errRelay) {
		log.WithError(errRelay).Debug("codex live sideband relay closed")
	}
}

func sidebandTarget(c *gin.Context) (sidebandStyle, string, bool) {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return sidebandFrameless, "", false
	}
	if callID := strings.TrimSpace(c.Param("call_id")); callID != "" {
		style := sidebandFrameless
		if strings.Contains(c.Request.URL.Path, "/realtime/calls/") {
			style = sidebandRealtimeCalls
		}
		return style, callID, callIDPattern.MatchString(callID)
	}
	callID := strings.TrimSpace(c.Query("call_id"))
	return sidebandRealtimeQuery, callID, callIDPattern.MatchString(callID)
}

func buildSidebandURL(baseURL string, style sidebandStyle, callID string) string {
	root := strings.TrimRight(baseURL, "/")
	switch style {
	case sidebandRealtimeCalls:
		return root + "/realtime/calls/" + callID
	case sidebandRealtimeQuery:
		return root + "/realtime?intent=quicksilver&call_id=" + url.QueryEscape(callID)
	default:
		return root + "/live/" + callID
	}
}

func websocketHTTPURL(rawURL string) string {
	parsed, errParse := url.Parse(rawURL)
	if errParse != nil {
		return rawURL
	}
	switch strings.ToLower(parsed.Scheme) {
	case "ws":
		parsed.Scheme = "http"
	case "wss":
		parsed.Scheme = "https"
	}
	return parsed.String()
}

func callIDFromLocation(location string) string {
	location = strings.TrimSpace(location)
	if callIDPattern.MatchString(location) {
		return location
	}
	parsed, errParse := url.Parse(location)
	if errParse != nil {
		return ""
	}
	if callID := strings.TrimSpace(parsed.Query().Get("call_id")); callIDPattern.MatchString(callID) {
		return callID
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	callID := parts[len(parts)-1]
	previous := parts[len(parts)-2]
	if !callIDPattern.MatchString(callID) || (previous != "live" && previous != "calls") {
		return ""
	}
	return callID
}

func handleSidebandDialError(c *gin.Context, response *http.Response, _ error) []byte {
	status := http.StatusBadGateway
	var responseBody []byte
	if response != nil {
		if response.StatusCode > 0 {
			status = response.StatusCode
		}
		copyRealtimeHandshakeHeaders(c.Writer.Header(), response.Header)
		if response.Body != nil {
			responseBody, _ = readLimitedBody(response.Body)
			_ = response.Body.Close()
		}
	}
	if response != nil && response.StatusCode == http.StatusUnauthorized {
		if contentType := response.Header.Get("Content-Type"); contentType != "" {
			c.Header("Content-Type", contentType)
		}
		c.Status(response.StatusCode)
		if len(responseBody) > 0 {
			_, _ = c.Writer.Write(responseBody)
		}
		return responseBody
	}
	writeLiveError(c, status, "Codex live sideband upstream unavailable")
	return responseBody
}

func websocketCloseFunc(name string, conn *websocket.Conn) func() error {
	var once sync.Once
	var closeErr error
	return func() error {
		once.Do(func() {
			closeErr = conn.Close()
			if closeErr != nil && !isNormalWebsocketClose(closeErr) {
				log.Debugf("codex live sideband: close %s websocket error: %v", name, closeErr)
			}
		})
		return closeErr
	}
}

func noDeadline() time.Time { return time.Time{} }

func relayWebsocketsWithInspector(downstream, upstream *websocket.Conn, inspector eventInspector) error {
	results := make(chan error, 2)
	// downstream -> upstream ("downToUp")
	go func() { results <- copyWebsocketWithInspector(upstream, downstream, "downToUp", inspector) }()
	// upstream -> downstream ("upToDown")
	go func() { results <- copyWebsocketWithInspector(downstream, upstream, "upToDown", inspector) }()

	firstErr := <-results
	closeCode, closeReason := websocketCloseDetails(firstErr)
	payload := websocket.FormatCloseMessage(closeCode, closeReason)
	_ = downstream.WriteControl(websocket.CloseMessage, payload, time.Time{})
	_ = upstream.WriteControl(websocket.CloseMessage, payload, time.Time{})
	_ = downstream.Close()
	_ = upstream.Close()
	<-results
	return firstErr
}

func copyWebsocketWithInspector(destination, source *websocket.Conn, direction string, inspector eventInspector) error {
	for {
		messageType, payload, errRead := source.ReadMessage()
		if errRead != nil {
			return errRead
		}
		if inspector != nil && messageType == websocket.TextMessage {
			inspector(direction, true, payload)
		}
		if errWrite := destination.WriteMessage(messageType, payload); errWrite != nil {
			return errWrite
		}
	}
}

func websocketCloseDetails(err error) (int, string) {
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		switch closeErr.Code {
		case websocket.CloseNoStatusReceived, websocket.CloseAbnormalClosure, websocket.CloseTLSHandshake:
			return websocket.CloseNormalClosure, ""
		default:
			return closeErr.Code, closeErr.Text
		}
	}
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return websocket.CloseNormalClosure, ""
	}
	return websocket.CloseInternalServerErr, "relay closed"
}

func isNormalWebsocketClose(err error) bool {
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	return websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived)
}
