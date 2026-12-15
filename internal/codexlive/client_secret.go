package codexlive

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	ClientSecretSessionContextKey   = "codexLiveClientSecretSession"
	ClientSecretPrincipalContextKey = "codexLiveClientSecretPrincipal"
	ClientSecretAuthContextKey      = "codexLiveClientSecretAuth"
	clientSecretPrefix              = "ek_"
	clientSecretDefaultLifetime     = 10 * time.Minute
	clientSecretMinimumLifetime     = 10 * time.Second
	clientSecretMaximumLifetime     = 2 * time.Hour
	clientSecretMaxBodySize         = 64 << 10
)

var (
	errInvalidClientSecret    = errors.New("Realtime client secret is invalid or expired")
	errUnsupportedSessionType = errors.New("Realtime session type is not supported")
)

// ClientSecretAuthorization contains the tenant-scoped session configuration bound to an ephemeral key.
type ClientSecretAuthorization struct {
	Principal       string          `json:"sid"`
	IssuerPrincipal string          `json:"prn,omitempty"`
	IssuerProvider  string          `json:"prv,omitempty"`
	APIKeyID        string          `json:"kid,omitempty"`
	APIKeyName      string          `json:"knm,omitempty"`
	TenantID        string          `json:"tid,omitempty"`
	EndUserID       string          `json:"euid,omitempty"`
	IssuedAt        int64           `json:"iat"`
	ExpiresAt       int64           `json:"exp"`
	Session         json.RawMessage `json:"ses"`
}

type clientSecretSigner struct {
	mu          sync.RWMutex
	secretKey   []byte
	fallbackKey []byte
	now         func() time.Time
}

type clientSecretCreateRequest struct {
	Session      json.RawMessage `json:"session"`
	ExpiresAfter *struct {
		Anchor  string `json:"anchor"`
		Seconds int64  `json:"seconds"`
	} `json:"expires_after,omitempty"`
}

type clientSecretCreateResponse struct {
	Value     string          `json:"value"`
	ExpiresAt int64           `json:"expires_at"`
	Session   json.RawMessage `json:"session"`
}

func newClientSecretSigner() *clientSecretSigner {
	fallback := make([]byte, 32)
	_, _ = rand.Read(fallback)
	return &clientSecretSigner{
		fallbackKey: fallback,
		now:         time.Now,
	}
}

func (s *clientSecretSigner) updateSecret(explicitHMACKey, managementSecret string) {
	if s == nil {
		return
	}
	var derived []byte
	switch {
	case strings.TrimSpace(explicitHMACKey) != "":
		mac := hmac.New(sha256.New, []byte("clirelay-realtime-hmac-v1"))
		_, _ = mac.Write([]byte(strings.TrimSpace(explicitHMACKey)))
		derived = mac.Sum(nil)
	case strings.TrimSpace(managementSecret) != "":
		mac := hmac.New(sha256.New, []byte("clirelay-realtime-mgmt-derived-v1"))
		_, _ = mac.Write([]byte(strings.TrimSpace(managementSecret)))
		derived = mac.Sum(nil)
	}
	s.mu.Lock()
	s.secretKey = derived
	s.mu.Unlock()
}

func (s *clientSecretSigner) activeKey() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.secretKey) > 0 {
		return s.secretKey
	}
	return s.fallbackKey
}

func (s *clientSecretSigner) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *clientSecretSigner) create(
	session json.RawMessage,
	lifetime time.Duration,
	issuer callerScope,
) (string, ClientSecretAuthorization, time.Time, error) {
	if s == nil {
		return "", ClientSecretAuthorization{}, time.Time{}, errors.New("Realtime client secret signer unavailable")
	}
	sessionID, errSessionID := randomRealtimeID("sess_", 18)
	if errSessionID != nil {
		return "", ClientSecretAuthorization{}, time.Time{}, errSessionID
	}
	now := s.currentTime()
	expiresAt := now.Add(lifetime)
	authorization := ClientSecretAuthorization{
		Principal:       sessionID,
		IssuerPrincipal: strings.TrimSpace(issuer.APIKey),
		IssuerProvider:  strings.TrimSpace(issuer.AccessProvider),
		APIKeyID:        strings.TrimSpace(issuer.APIKeyID),
		APIKeyName:      strings.TrimSpace(issuer.APIKeyName),
		TenantID:        strings.TrimSpace(issuer.TenantID),
		EndUserID:       strings.TrimSpace(issuer.EndUserID),
		IssuedAt:        now.Unix(),
		ExpiresAt:       expiresAt.Unix(),
		Session:         append(json.RawMessage(nil), session...),
	}
	payloadBytes, errMarshal := json.Marshal(authorization)
	if errMarshal != nil {
		return "", ClientSecretAuthorization{}, time.Time{}, fmt.Errorf("encode Realtime client secret payload: %w", errMarshal)
	}
	mac := hmac.New(sha256.New, s.activeKey())
	_, _ = mac.Write(payloadBytes)
	sig := mac.Sum(nil)

	token := clientSecretPrefix +
		base64.RawURLEncoding.EncodeToString(payloadBytes) +
		"." +
		base64.RawURLEncoding.EncodeToString(sig)
	return token, authorization, expiresAt, nil
}

func (s *clientSecretSigner) authenticate(token string) (ClientSecretAuthorization, error) {
	if s == nil || !strings.HasPrefix(token, clientSecretPrefix) {
		return ClientSecretAuthorization{}, errInvalidClientSecret
	}
	trimmed := strings.TrimPrefix(token, clientSecretPrefix)
	dot := strings.IndexByte(trimmed, '.')
	if dot <= 0 || dot >= len(trimmed)-1 {
		return ClientSecretAuthorization{}, errInvalidClientSecret
	}
	payloadBytes, errPayload := base64.RawURLEncoding.DecodeString(trimmed[:dot])
	if errPayload != nil || len(payloadBytes) == 0 || len(payloadBytes) > clientSecretMaxBodySize {
		return ClientSecretAuthorization{}, errInvalidClientSecret
	}
	providedSig, errSig := base64.RawURLEncoding.DecodeString(trimmed[dot+1:])
	if errSig != nil || len(providedSig) != sha256.Size {
		return ClientSecretAuthorization{}, errInvalidClientSecret
	}

	mac := hmac.New(sha256.New, s.activeKey())
	_, _ = mac.Write(payloadBytes)
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(providedSig, expectedSig) {
		return ClientSecretAuthorization{}, errInvalidClientSecret
	}

	var authorization ClientSecretAuthorization
	if errUnmarshal := json.Unmarshal(payloadBytes, &authorization); errUnmarshal != nil {
		return ClientSecretAuthorization{}, errInvalidClientSecret
	}
	now := s.currentTime().Unix()
	if authorization.Principal == "" || authorization.ExpiresAt <= now {
		return ClientSecretAuthorization{}, errInvalidClientSecret
	}
	authorization.Session = append(json.RawMessage(nil), authorization.Session...)
	return authorization, nil
}

func readClientSecretBody(body io.Reader) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	payload, errRead := io.ReadAll(io.LimitReader(body, clientSecretMaxBodySize+1))
	if errRead != nil {
		return nil, fmt.Errorf("failed to read Realtime client secret request: %w", errRead)
	}
	if len(payload) > clientSecretMaxBodySize {
		return nil, errBodyTooLarge
	}
	return payload, nil
}

func randomRealtimeID(prefix string, size int) (string, error) {
	payload := make([]byte, size)
	if _, errRead := rand.Read(payload); errRead != nil {
		return "", fmt.Errorf("generate Realtime identifier: %w", errRead)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(payload), nil
}

// AuthenticateClientSecret validates a stateless HMAC ephemeral key when the request carries one.
func (h *Handler) AuthenticateClientSecret(request *http.Request) (ClientSecretAuthorization, bool, error) {
	token := extractBearerOrSubprotocolToken(request)
	if !strings.HasPrefix(token, clientSecretPrefix) {
		return ClientSecretAuthorization{}, false, nil
	}
	if h == nil || h.clientSecrets == nil {
		return ClientSecretAuthorization{}, true, errInvalidClientSecret
	}
	authorization, errAuthenticate := h.clientSecrets.authenticate(token)
	return authorization, true, errAuthenticate
}

func extractBearerOrSubprotocolToken(request *http.Request) string {
	if request == nil {
		return ""
	}
	authorization := strings.TrimSpace(request.Header.Get("Authorization"))
	const bearerPrefix = "Bearer "
	if len(authorization) >= len(bearerPrefix) && strings.EqualFold(authorization[:len(bearerPrefix)], bearerPrefix) {
		return strings.TrimSpace(authorization[len(bearerPrefix):])
	}
	// Browser WebSocket Realtime clients also pass ephemeral keys via
	// Sec-WebSocket-Protocol: realtime, openai-insecure-api-key.ek_...
	for _, headerVal := range request.Header.Values("Sec-WebSocket-Protocol") {
		for _, proto := range strings.Split(headerVal, ",") {
			trimmed := strings.TrimSpace(proto)
			if after, ok := strings.CutPrefix(trimmed, "openai-insecure-api-key."); ok {
				if candidate := strings.TrimSpace(after); candidate != "" {
					return candidate
				}
			}
		}
	}
	return ""
}

// CreateClientSecret creates a stateless HMAC-signed short-lived credential scoped to the caller's tenant and API key.
func (h *Handler) CreateClientSecret(c *gin.Context) {
	if h == nil || h.clientSecrets == nil {
		writeRealtimeError(c, http.StatusServiceUnavailable, "Realtime client secret service unavailable", "server_error", "realtime_client_secret_unavailable")
		return
	}
	body, errRead := readClientSecretBody(c.Request.Body)
	if errRead != nil {
		status := http.StatusBadRequest
		if errors.Is(errRead, errBodyTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeRealtimeError(c, status, errRead.Error(), "invalid_request_error", "invalid_request")
		return
	}
	var request clientSecretCreateRequest
	if len(strings.TrimSpace(string(body))) > 0 {
		if errUnmarshal := json.Unmarshal(body, &request); errUnmarshal != nil {
			writeRealtimeError(c, http.StatusBadRequest, "Invalid Realtime client secret request", "invalid_request_error", "invalid_request")
			return
		}
	}
	h.createClientSecret(c, request.Session, request.ExpiresAfter, false)
}

// CreateLegacySession implements POST /v1/realtime/sessions compatibility.
func (h *Handler) CreateLegacySession(c *gin.Context) {
	if h == nil || h.clientSecrets == nil {
		writeRealtimeError(c, http.StatusServiceUnavailable, "Realtime client secret service unavailable", "server_error", "realtime_client_secret_unavailable")
		return
	}
	body, errRead := readClientSecretBody(c.Request.Body)
	if errRead != nil {
		status := http.StatusBadRequest
		if errors.Is(errRead, errBodyTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeRealtimeError(c, status, errRead.Error(), "invalid_request_error", "invalid_request")
		return
	}
	h.createClientSecret(c, json.RawMessage(body), nil, true)
}

func (h *Handler) createClientSecret(c *gin.Context, session json.RawMessage, expiresAfter *struct {
	Anchor  string `json:"anchor"`
	Seconds int64  `json:"seconds"`
}, legacy bool) {
	lifetime, errLifetime := clientSecretLifetime(expiresAfter)
	if errLifetime != nil {
		writeRealtimeError(c, http.StatusBadRequest, errLifetime.Error(), "invalid_request_error", "invalid_expires_after")
		return
	}
	clientSession, upstreamSession, errSession := normalizeClientSecretSession(session)
	if errSession != nil {
		if errors.Is(errSession, errUnsupportedSessionType) {
			writeRealtimeError(c, http.StatusNotImplemented, errSession.Error(), "not_supported_error", "realtime_capability_not_supported")
			return
		}
		writeRealtimeError(c, http.StatusBadRequest, errSession.Error(), "invalid_request_error", "invalid_session")
		return
	}
	scope := callerScopeFromGin(c)
	token, authorization, expiresAt, errCreate := h.clientSecrets.create(upstreamSession, lifetime, scope)
	if errCreate != nil {
		writeRealtimeError(c, http.StatusInternalServerError, "Failed to create Realtime client secret", "server_error", "realtime_client_secret_failed")
		return
	}
	responseSession, errResponse := realtimeSessionResponse(clientSession, authorization.Principal, expiresAt)
	if errResponse != nil {
		writeRealtimeError(c, http.StatusInternalServerError, "Failed to encode Realtime session", "server_error", "realtime_session_failed")
		return
	}
	c.Header("Cache-Control", "no-store")
	if legacy {
		var response map[string]any
		if errUnmarshal := json.Unmarshal(responseSession, &response); errUnmarshal != nil {
			writeRealtimeError(c, http.StatusInternalServerError, "Failed to encode Realtime session", "server_error", "realtime_session_failed")
			return
		}
		response["client_secret"] = gin.H{"value": token, "expires_at": expiresAt.Unix()}
		c.JSON(http.StatusOK, response)
		return
	}
	c.JSON(http.StatusOK, clientSecretCreateResponse{
		Value:     token,
		ExpiresAt: expiresAt.Unix(),
		Session:   responseSession,
	})
}

func clientSecretLifetime(expiresAfter *struct {
	Anchor  string `json:"anchor"`
	Seconds int64  `json:"seconds"`
}) (time.Duration, error) {
	if expiresAfter == nil {
		return clientSecretDefaultLifetime, nil
	}
	if expiresAfter.Anchor != "" && expiresAfter.Anchor != "created_at" {
		return 0, errors.New("expires_after.anchor must be created_at")
	}
	minimumSeconds := int64(clientSecretMinimumLifetime / time.Second)
	maximumSeconds := int64(clientSecretMaximumLifetime / time.Second)
	if expiresAfter.Seconds < minimumSeconds || expiresAfter.Seconds > maximumSeconds {
		return 0, fmt.Errorf("expires_after.seconds must be between %d and %d", minimumSeconds, maximumSeconds)
	}
	return time.Duration(expiresAfter.Seconds) * time.Second, nil
}

func normalizeClientSecretSession(session json.RawMessage) (json.RawMessage, json.RawMessage, error) {
	trimmedSession := strings.TrimSpace(string(session))
	if trimmedSession == "" || trimmedSession == "null" {
		session = json.RawMessage(`{"type":"realtime","model":"gpt-realtime"}`)
	}
	var clientSession map[string]any
	if errUnmarshal := json.Unmarshal(session, &clientSession); errUnmarshal != nil || clientSession == nil {
		return nil, nil, errors.New("session must be a valid JSON object")
	}
	sessionType, _ := clientSession["type"].(string)
	if strings.TrimSpace(sessionType) == "" {
		sessionType = "realtime"
		clientSession["type"] = sessionType
	}
	if sessionType != "realtime" {
		return nil, nil, fmt.Errorf("%w by the Codex OAuth upstream: %q", errUnsupportedSessionType, sessionType)
	}
	model, _ := clientSession["model"].(string)
	if strings.TrimSpace(model) == "" {
		model = "gpt-realtime"
		clientSession["model"] = model
	}
	clientEncoded, errMarshal := json.Marshal(clientSession)
	if errMarshal != nil {
		return nil, nil, fmt.Errorf("encode Realtime session: %w", errMarshal)
	}
	clientSession["model"] = codexRealtimeModel(model)
	upstreamEncoded, errMarshal := json.Marshal(clientSession)
	if errMarshal != nil {
		return nil, nil, fmt.Errorf("encode Codex Realtime session: %w", errMarshal)
	}
	return clientEncoded, upstreamEncoded, nil
}

func realtimeSessionResponse(session json.RawMessage, sessionID string, expiresAt time.Time) (json.RawMessage, error) {
	var response map[string]any
	if errUnmarshal := json.Unmarshal(session, &response); errUnmarshal != nil {
		return nil, errUnmarshal
	}
	response["id"] = sessionID
	response["object"] = "realtime.session"
	response["expires_at"] = expiresAt.Unix()
	return json.Marshal(response)
}

func codexRealtimeModel(model string) string {
	trimmed := strings.TrimSpace(model)
	lower := strings.ToLower(trimmed)
	if lower == "" || lower == "gpt-realtime" || strings.HasPrefix(lower, "gpt-realtime-") || strings.Contains(lower, "realtime-preview") {
		return defaultLiveModel
	}
	return trimmed
}

func clientSecretSession(c *gin.Context) json.RawMessage {
	if c == nil {
		return nil
	}
	value, ok := c.Get(ClientSecretSessionContextKey)
	if !ok {
		return nil
	}
	session, _ := value.(json.RawMessage)
	return append(json.RawMessage(nil), session...)
}

func writeRealtimeError(c *gin.Context, status int, message, errorType, code string) {
	c.JSON(status, gin.H{"error": gin.H{
		"message": message,
		"type":    errorType,
		"param":   nil,
		"code":    code,
	}})
}
