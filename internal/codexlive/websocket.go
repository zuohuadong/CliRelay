package codexlive

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const defaultStandardRealtimeModel = "gpt-realtime"

// HandleRealtimeWebsocket dispatches a standard Realtime WebSocket or an existing call sideband.
func (h *Handler) HandleRealtimeWebsocket(c *gin.Context) {
	if strings.TrimSpace(c.Query("call_id")) != "" {
		h.HandleSideband(c)
		return
	}
	h.HandleDirectWebsocket(c)
}

// HandleDirectWebsocket relays a standard Realtime WebSocket through Codex OAuth with usage billing and moderation.
func (h *Handler) HandleDirectWebsocket(c *gin.Context) {
	authManager, runtimeConfig, _, _ := h.currentRuntime()
	if h == nil || authManager == nil {
		writeRealtimeError(c, http.StatusServiceUnavailable, "Codex auth manager unavailable", "server_error", "codex_auth_unavailable")
		return
	}
	if !websocket.IsWebSocketUpgrade(c.Request) {
		c.Header("Upgrade", "websocket")
		writeRealtimeError(c, http.StatusUpgradeRequired, "WebSocket upgrade required", "invalid_request_error", "websocket_upgrade_required")
		return
	}

	requestedModel := strings.TrimSpace(c.Query("model"))
	if requestedModel == "" {
		requestedModel = defaultStandardRealtimeModel
	}
	selectionModel := codexRealtimeModel(requestedModel)
	tokenSession := clientSecretSession(c)
	if len(tokenSession) > 0 {
		tokenModel := codexRealtimeModel(modelFromJSON(tokenSession))
		if selectionModel != tokenModel {
			writeRealtimeError(c, http.StatusForbidden, "Realtime client secret is not valid for the requested model", "invalid_request_error", "realtime_client_secret_scope_mismatch")
			return
		}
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
		writeRealtimeError(c, http.StatusServiceUnavailable, "Codex auth unavailable", "server_error", "codex_auth_unavailable")
		return
	}
	defer func() {
		if releaseSlot != nil {
			releaseSlot()
		}
	}()

	upstreamURL := h.directRealtimeURL(requestedModel)
	dialUpstream := func(current *auth.Auth) (*websocket.Conn, *http.Response, error) {
		request, errRequest := http.NewRequestWithContext(ctx, http.MethodGet, websocketHTTPURL(upstreamURL), nil)
		if errRequest != nil {
			return nil, nil, errRequest
		}
		request.Header = directRealtimeHeaders(c.Request.Header)
		setAccountHeader(request.Header, current)
		if errPrepare := prepareCodexOAuthRequest(ctx, authManager, current, request); errPrepare != nil {
			return nil, nil, errPrepare
		}
		dialer := newProxyAwareSidebandDialer(authManager, runtimeConfig, current)
		dialer.Subprotocols = filteredDownstreamSubprotocols(c.Request)
		return dialer.DialContext(ctx, upstreamURL, request.Header)
	}

	upstream, handshakeResponse, errDial := dialUpstream(selected)
	if errDial != nil {
		status := http.StatusBadGateway
		var responseBody []byte
		var respHeaders http.Header
		if handshakeResponse != nil && handshakeResponse.StatusCode > 0 {
			status = handshakeResponse.StatusCode
			respHeaders = handshakeResponse.Header
			copyRealtimeHandshakeHeaders(c.Writer.Header(), handshakeResponse.Header)
			if handshakeResponse.Body != nil {
				responseBody, _ = readLimitedBody(handshakeResponse.Body)
			}
		}
		closeHandshakeBody(handshakeResponse, "direct websocket rejected")
		authManager.ReportRealtimeAuthStatus(ctx, selected, selectionModel, status, respHeaders, string(responseBody))
		if handshakeResponse != nil && handshakeResponse.StatusCode == http.StatusUnauthorized {
			if contentType := handshakeResponse.Header.Get("Content-Type"); contentType != "" {
				c.Header("Content-Type", contentType)
			}
			c.Status(handshakeResponse.StatusCode)
			if len(responseBody) > 0 {
				_, _ = c.Writer.Write(responseBody)
			}
			return
		}
		helpDetails := "Codex Realtime WebSocket upstream unavailable"
		helpType := "api_error"
		if status == http.StatusNotFound || status == http.StatusNotImplemented {
			helpDetails = "Direct Realtime WebSocket is not supported by the Codex OAuth upstream"
			helpType = "not_supported_error"
			status = http.StatusNotImplemented
		}
		helpCode := "realtime_websocket_upstream_unavailable"
		if helpType == "not_supported_error" {
			helpCode = "realtime_capability_not_supported"
		} else if status == http.StatusUnauthorized {
			helpType = "authentication_error"
			helpCode = "realtime_upstream_unauthorized"
		}
		writeRealtimeError(c, status, helpDetails, helpType, helpCode)
		return
	}
	authManager.ReportRealtimeAuthStatus(ctx, selected, selectionModel, http.StatusSwitchingProtocols, nil, "")
	closeHandshakeBody(handshakeResponse, "direct websocket handshake")
	closeUpstream := websocketCloseFunc("upstream", upstream)
	defer func() { _ = closeUpstream() }()

	if len(tokenSession) > 0 {
		updateSession, errSession := realtimeSessionUpdate(tokenSession)
		if errSession != nil {
			_ = closeUpstream()
			writeRealtimeError(c, http.StatusInternalServerError, "Failed to apply Realtime client secret session", "server_error", "realtime_session_failed")
			return
		}
		update, errMarshal := json.Marshal(struct {
			Type    string          `json:"type"`
			Session json.RawMessage `json:"session"`
		}{Type: "session.update", Session: updateSession})
		if errMarshal != nil {
			_ = closeUpstream()
			writeRealtimeError(c, http.StatusInternalServerError, "Failed to apply Realtime client secret session", "server_error", "realtime_session_failed")
			return
		}
		if errWrite := upstream.WriteMessage(websocket.TextMessage, update); errWrite != nil {
			_ = closeUpstream()
			writeRealtimeError(c, http.StatusBadGateway, "Failed to apply Realtime client secret session", "api_error", "realtime_upstream_unavailable")
			return
		}
	}

	upgradeHeaders := make(http.Header)
	if subprotocol := upstream.Subprotocol(); subprotocol != "" {
		upgradeHeaders.Set("Sec-WebSocket-Protocol", subprotocol)
	} else if hasRealtimeSubprotocol(c.Request) {
		upgradeHeaders.Set("Sec-WebSocket-Protocol", "realtime")
	}
	downstream, errUpgrade := sidebandUpgrader.Upgrade(c.Writer, c.Request, upgradeHeaders)
	if errUpgrade != nil {
		_ = closeUpstream()
		return
	}
	closeDownstream := websocketCloseFunc("downstream", downstream)
	defer func() { _ = closeDownstream() }()

	inspector := h.newEventInspector(
		caller,
		requestedModel,
		selectionModel,
		selected,
		"GET /v1/realtime",
		func(reason string) {
			payload := websocket.FormatCloseMessage(websocket.ClosePolicyViolation, reason)
			_ = downstream.WriteControl(websocket.CloseMessage, payload, noDeadline())
			_ = upstream.WriteControl(websocket.CloseMessage, payload, noDeadline())
			_ = closeDownstream()
			_ = closeUpstream()
		},
	)

	if errRelay := relayWebsocketsWithInspector(downstream, upstream, inspector); errRelay != nil && !isNormalWebsocketClose(errRelay) {
		log.WithError(errRelay).Debug("codex realtime direct websocket relay closed")
	}
}

func filteredDownstreamSubprotocols(req *http.Request) []string {
	raw := websocket.Subprotocols(req)
	if len(raw) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(raw))
	for _, proto := range raw {
		if strings.HasPrefix(strings.TrimSpace(proto), "openai-insecure-api-key.") {
			continue
		}
		filtered = append(filtered, proto)
	}
	return filtered
}

func hasRealtimeSubprotocol(req *http.Request) bool {
	for _, proto := range websocket.Subprotocols(req) {
		if strings.TrimSpace(proto) == "realtime" {
			return true
		}
	}
	return false
}

func realtimeSessionUpdate(session json.RawMessage) (json.RawMessage, error) {
	var update map[string]json.RawMessage
	if errUnmarshal := json.Unmarshal(session, &update); errUnmarshal != nil {
		return nil, errUnmarshal
	}
	for _, field := range []string{"model", "id", "object", "expires_at", "client_secret", "type"} {
		delete(update, field)
	}
	return json.Marshal(update)
}

func (h *Handler) directRealtimeURL(model string) string {
	values := make(url.Values)
	values.Set("model", strings.TrimSpace(model))
	return strings.TrimRight(h.sidebandAPIBaseURL, "/") + "/realtime?" + values.Encode()
}

func directRealtimeHeaders(source http.Header) http.Header {
	headers := protocolHeaders(source)
	headers.Del("OpenAI-Alpha")
	if headers.Get("Originator") == "" {
		headers.Set("Originator", "Codex Desktop")
	}
	return headers
}

func copyRealtimeHandshakeHeaders(destination, source http.Header) {
	for _, name := range []string{"Retry-After", "X-Request-Id", "OpenAI-Request-Id"} {
		for _, value := range source.Values(name) {
			destination.Add(name, value)
		}
	}
}

func closeHandshakeBody(response *http.Response, label string) {
	if response == nil || response.Body == nil {
		return
	}
	if errClose := response.Body.Close(); errClose != nil {
		log.Errorf("codex realtime: close %s response body error: %v", label, errClose)
	}
}
