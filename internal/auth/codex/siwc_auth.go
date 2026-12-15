package codex

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/auth/refreshguard"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
)

// OAuth configuration constants for OpenAI Sign in with ChatGPT (SIWC).
const (
	SIWCDynamicClientID  = "dynamic_agent_client"
	SIWCAgentNameHint    = "CLIProxyAPI"
	SIWCAuthorizeURL     = "https://auth.openai.com/api/accounts/authorize"
	SIWCTokenURL         = "https://auth.openai.com/api/accounts/oauth/token"
	SIWCResource         = "https://api.openai.com/v1"
	SIWCCallbackHost     = "127.0.0.1"
	SIWCCallbackPort     = 1455
	SIWCCallbackPath     = "/auth/callback"
	SIWCRedirectURI      = "http://127.0.0.1:1455/auth/callback"
	SIWCDirectTokenScope = "chatgpt.tokens.use.direct"
	SIWCScope            = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
	SIWCExpiryMargin     = 3 * time.Minute
	SIWCRefreshLead      = 5 * time.Minute
)

var (
	siwcUUIDPattern      = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	siwcTokenEndpointURL = SIWCTokenURL
)

// CodexSIWCTokenData stores the nested Sign in with ChatGPT partition of a Codex OAuth credential.
type CodexSIWCTokenData struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token,omitempty"`
	ClientID     string `json:"client_id"`
	DeviceID     string `json:"device_id"`
	Scope        string `json:"scope,omitempty"`
	Expire       string `json:"expired,omitempty"`
	LastRefresh  string `json:"last_refresh,omitempty"`
	Invalid      bool   `json:"invalid,omitempty"`
	LastError    string `json:"last_error,omitempty"`
}

// IsValidUUID reports whether raw is a canonical 36-char UUID string.
func IsValidUUID(raw string) bool {
	return siwcUUIDPattern.MatchString(strings.TrimSpace(raw))
}

// GenerateRandomBase64URL generates a 32-byte cryptographically random base64url string.
func GenerateRandomBase64URL() (string, error) {
	buf := make([]byte, 32)
	if _, errRead := rand.Read(buf); errRead != nil {
		return "", fmt.Errorf("failed to generate random bytes: %w", errRead)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// GenerateSIWCAuthURL constructs the OpenAI Sign in with ChatGPT authorization URL.
func (o *CodexAuth) GenerateSIWCAuthURL(state, nonce, deviceID, redirectURI string, pkceCodes *PKCECodes) (string, error) {
	if pkceCodes == nil {
		return "", fmt.Errorf("PKCE codes are required")
	}
	deviceID = strings.TrimSpace(deviceID)
	if !IsValidUUID(deviceID) {
		return "", fmt.Errorf("Sign in with ChatGPT requires a valid device UUID")
	}
	if strings.TrimSpace(state) == "" {
		return "", fmt.Errorf("state is required")
	}
	if strings.TrimSpace(nonce) == "" {
		return "", fmt.Errorf("nonce is required")
	}
	if strings.TrimSpace(redirectURI) == "" {
		redirectURI = SIWCRedirectURI
	}

	params := url.Values{
		"client_id":             {SIWCDynamicClientID},
		"agent_name_hint":       {SIWCAgentNameHint},
		"ext_agent_host_id":     {"urn:uuid:" + strings.ToLower(deviceID)},
		"response_type":         {"code"},
		"redirect_uri":          {strings.TrimSpace(redirectURI)},
		"resource":              {SIWCResource},
		"scope":                 {SIWCScope},
		"state":                 {strings.TrimSpace(state)},
		"code_challenge":        {pkceCodes.CodeChallenge},
		"code_challenge_method": {"S256"},
		"nonce":                 {strings.TrimSpace(nonce)},
	}
	return fmt.Sprintf("%s?%s", SIWCAuthorizeURL, params.Encode()), nil
}

type siwcRawTokenResponse struct {
	AccessToken  string          `json:"access_token"`
	RefreshToken string          `json:"refresh_token"`
	IDToken      string          `json:"id_token"`
	Scope        string          `json:"scope"`
	ExpiresInRaw json.RawMessage `json:"expires_in"`
}

func parseSIWCExpiresIn(raw json.RawMessage) (int, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, fmt.Errorf("missing expires_in")
	}
	var asInt int
	if err := json.Unmarshal(raw, &asInt); err == nil {
		return asInt, nil
	}
	var asFloat float64
	if err := json.Unmarshal(raw, &asFloat); err == nil {
		return int(asFloat), nil
	}
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		if parsed, errAtoi := strconv.Atoi(strings.TrimSpace(asStr)); errAtoi == nil {
			return parsed, nil
		}
	}
	return 0, fmt.Errorf("invalid expires_in")
}

// ExchangeSIWCCodeForTokens exchanges a SIWC authorization code and issued client_id for tokens.
func (o *CodexAuth) ExchangeSIWCCodeForTokens(ctx context.Context, code, clientID, redirectURI, deviceID string, pkceCodes *PKCECodes) (*CodexSIWCTokenData, error) {
	if pkceCodes == nil || strings.TrimSpace(pkceCodes.CodeVerifier) == "" {
		return nil, fmt.Errorf("PKCE verifier is required")
	}
	code = strings.TrimSpace(code)
	clientID = strings.TrimSpace(clientID)
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	if code == "" || clientID == "" || clientID == SIWCDynamicClientID {
		return nil, fmt.Errorf("valid code and issued client_id are required")
	}
	if !IsValidUUID(deviceID) {
		return nil, fmt.Errorf("valid device UUID is required")
	}
	if strings.TrimSpace(redirectURI) == "" {
		redirectURI = SIWCRedirectURI
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {strings.TrimSpace(redirectURI)},
		"code_verifier": {pkceCodes.CodeVerifier},
		"resource":      {SIWCResource},
	}
	return o.requestSIWCToken(ctx, form, clientID, deviceID, false)
}

// RefreshSIWCTokens refreshes a nested SIWC refresh token through refreshguard so concurrent callers coalesce.
func (o *CodexAuth) RefreshSIWCTokens(ctx context.Context, refreshToken, clientID, deviceID string) (*CodexSIWCTokenData, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	clientID = strings.TrimSpace(clientID)
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	if refreshToken == "" || clientID == "" {
		return nil, fmt.Errorf("SIWC refresh_token and client_id are required")
	}
	return refreshguard.Exchange(ctx, "codex-siwc", clientID+":"+refreshToken, func(guardCtx context.Context) (*CodexSIWCTokenData, error) {
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"client_id":     {clientID},
			"refresh_token": {refreshToken},
			"resource":      {SIWCResource},
		}
		return o.requestSIWCToken(guardCtx, form, clientID, deviceID, false)
	})
}

func (o *CodexAuth) requestSIWCToken(ctx context.Context, form url.Values, clientID, deviceID string, requireIDToken bool) (*CodexSIWCTokenData, error) {
	req, errReq := http.NewRequestWithContext(ctx, http.MethodPost, siwcTokenEndpointURL, strings.NewReader(form.Encode()))
	if errReq != nil {
		return nil, fmt.Errorf("failed to create SIWC token request: %w", errReq)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	o.applyIdentityHeaders(req)

	resp, errDo := o.httpClient.Do(req)
	if errDo != nil {
		return nil, fmt.Errorf("SIWC token request failed: %w", errDo)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	body, errRead := util.ReadHTTPResponseBody("codex-siwc", resp.Body)
	if errRead != nil {
		return nil, fmt.Errorf("failed to read SIWC token response: %w", errRead)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OpenAI SIWC OAuth token request failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var tokenResp siwcRawTokenResponse
	if errUnmarshal := json.Unmarshal(body, &tokenResp); errUnmarshal != nil {
		return nil, fmt.Errorf("failed to parse SIWC token response: %w", errUnmarshal)
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return nil, fmt.Errorf("OpenAI SIWC token response has empty access_token")
	}
	if requireIDToken && strings.TrimSpace(tokenResp.IDToken) == "" {
		return nil, fmt.Errorf("OpenAI SIWC token response did not contain an ID token")
	}
	if strings.TrimSpace(tokenResp.Scope) != "" {
		scopes := strings.Fields(tokenResp.Scope)
		if !slices.Contains(scopes, SIWCDirectTokenScope) {
			return nil, fmt.Errorf("OpenAI SIWC grant did not include %s", SIWCDirectTokenScope)
		}
	}
	expiresIn, errExp := parseSIWCExpiresIn(tokenResp.ExpiresInRaw)
	if errExp != nil || expiresIn <= 0 {
		expiresIn = 3600
	}

	now := time.Now().UTC()
	ttl := time.Duration(expiresIn)*time.Second - SIWCExpiryMargin
	if ttl <= 0 {
		ttl = time.Duration(expiresIn) * time.Second
	}
	refreshOut := strings.TrimSpace(tokenResp.RefreshToken)
	if refreshOut == "" {
		refreshOut = form.Get("refresh_token")
	}
	return &CodexSIWCTokenData{
		AccessToken:  strings.TrimSpace(tokenResp.AccessToken),
		RefreshToken: refreshOut,
		IDToken:      strings.TrimSpace(tokenResp.IDToken),
		ClientID:     clientID,
		DeviceID:     deviceID,
		Scope:        strings.TrimSpace(tokenResp.Scope),
		Expire:       now.Add(ttl).Format(time.RFC3339),
		LastRefresh:  now.Format(time.RFC3339),
	}, nil
}

// ExtractSIWCFromMetadata parses the nested "siwc" map and "use_siwc" flag from credential metadata.
func ExtractSIWCFromMetadata(meta map[string]any) (data *CodexSIWCTokenData, useSIWC bool) {
	if len(meta) == 0 {
		return nil, false
	}
	switch v := meta["use_siwc"].(type) {
	case bool:
		useSIWC = v
	case string:
		useSIWC = strings.EqualFold(strings.TrimSpace(v), "true") || strings.TrimSpace(v) == "1"
	}
	raw, ok := meta["siwc"]
	if !ok || raw == nil {
		return nil, useSIWC
	}
	encoded, errMarshal := json.Marshal(raw)
	if errMarshal != nil {
		return nil, useSIWC
	}
	var parsed CodexSIWCTokenData
	if errUnmarshal := json.Unmarshal(encoded, &parsed); errUnmarshal != nil {
		return nil, useSIWC
	}
	return &parsed, useSIWC
}

// ApplySIWCToMetadata writes the nested "siwc" object and "use_siwc" boolean into credential metadata.
func ApplySIWCToMetadata(meta map[string]any, data *CodexSIWCTokenData, useSIWC bool) map[string]any {
	if meta == nil {
		meta = make(map[string]any)
	}
	meta["use_siwc"] = useSIWC
	if data == nil {
		delete(meta, "siwc")
		return meta
	}
	siwcMap := map[string]any{
		"access_token":  strings.TrimSpace(data.AccessToken),
		"refresh_token": strings.TrimSpace(data.RefreshToken),
		"client_id":     strings.TrimSpace(data.ClientID),
		"device_id":     strings.TrimSpace(data.DeviceID),
	}
	if v := strings.TrimSpace(data.IDToken); v != "" {
		siwcMap["id_token"] = v
	}
	if v := strings.TrimSpace(data.Scope); v != "" {
		siwcMap["scope"] = v
	}
	if v := strings.TrimSpace(data.Expire); v != "" {
		siwcMap["expired"] = v
	}
	if v := strings.TrimSpace(data.LastRefresh); v != "" {
		siwcMap["last_refresh"] = v
	}
	if data.Invalid {
		siwcMap["invalid"] = true
	}
	if v := strings.TrimSpace(data.LastError); v != "" {
		siwcMap["last_error"] = v
	}
	meta["siwc"] = siwcMap
	return meta
}

// LocalSIWCStatus evaluates local SIWC partition health ("off", "valid", or "invalid") without network calls.
func LocalSIWCStatus(meta map[string]any) (status string, bound bool, useSIWC bool, expiresAt string) {
	data, use := ExtractSIWCFromMetadata(meta)
	useSIWC = use
	if data == nil {
		if useSIWC {
			return "invalid", false, useSIWC, ""
		}
		return "off", false, false, ""
	}
	expiresAt = strings.TrimSpace(data.Expire)
	bound = strings.TrimSpace(data.AccessToken) != "" &&
		strings.TrimSpace(data.RefreshToken) != "" &&
		strings.TrimSpace(data.ClientID) != ""
	if data.Invalid {
		return "invalid", bound, useSIWC, expiresAt
	}
	if !bound {
		if useSIWC {
			return "invalid", false, useSIWC, expiresAt
		}
		return "off", false, false, expiresAt
	}
	if !useSIWC {
		return "off", true, false, expiresAt
	}
	return "valid", true, true, expiresAt
}
