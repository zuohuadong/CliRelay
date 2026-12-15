package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

const (
	GoogleUltraProvider       = "google-ultra"
	GoogleUltraAuthURL        = "https://accounts.google.com/o/oauth2/v2/auth"
	GoogleUltraTokenURL       = "https://oauth2.googleapis.com/token"
	GoogleUltraPlanScope      = "https://www.googleapis.com/auth/generative-language.peruserquota"
	GoogleUltraDefaultScope   = "openid email profile " + GoogleUltraPlanScope
	GoogleUltraCallbackPort   = 8787
	GoogleUltraCallbackPath   = "/oauth2callback"
	GoogleUltraDefaultBaseURL = "https://generativelanguage.googleapis.com"
)

var ErrGoogleUltraNotConfigured = errors.New("google-ultra oauth client is not configured (set oauth-clients.google-ultra in config.yaml)")

type GoogleUltraTokenStorage struct {
	Type         string         `json:"type"`
	AuthKind     string         `json:"auth_kind"`
	AccessToken  string         `json:"access_token"`
	RefreshToken string         `json:"refresh_token,omitempty"`
	Expired      string         `json:"expired,omitempty"`
	Email        string         `json:"email,omitempty"`
	BaseURL      string         `json:"base_url,omitempty"`
	LastRefresh  string         `json:"last_refresh,omitempty"`
	Metadata     map[string]any `json:"-"`
}

func (ts *GoogleUltraTokenStorage) SetMetadata(meta map[string]any) { ts.Metadata = meta }

func (ts *GoogleUltraTokenStorage) SaveTokenToFile(authFilePath string) error {
	if err := os.MkdirAll(filepath.Dir(authFilePath), 0o700); err != nil {
		return err
	}
	data := map[string]any{
		"type":              GoogleUltraProvider,
		"auth_kind":         "oauth",
		"subscription_type": "google-ai-ultra",
		"access_token":      ts.AccessToken,
	}
	if ts.RefreshToken != "" {
		data["refresh_token"] = ts.RefreshToken
	}
	if ts.Expired != "" {
		data["expired"] = ts.Expired
	}
	if ts.Email != "" {
		data["email"] = ts.Email
	}
	if ts.BaseURL != "" {
		data["base_url"] = ts.BaseURL
	}
	if ts.LastRefresh != "" {
		data["last_refresh"] = ts.LastRefresh
	}
	for k, v := range ts.Metadata {
		if _, exists := data[k]; !exists {
			data[k] = v
		}
	}
	return atomicWriteJSONFile(authFilePath, data)
}

type GoogleUltraLoginOptions struct {
	AuthDir             string
	Config              *config.Config
	ProxyURL            string
	WaitCallback        func(authDir, provider, state string, timeout time.Duration) (map[string]string, error)
	CallbackWaitTimeout time.Duration
	SaveRecord          func(context.Context, *coreauth.Auth) (string, error)
	Callbacks           OAuthFlowCallbacks
}

type RedirectLoginStartResult struct {
	AuthURL string
	State   string
}

func generatePKCEPair() (verifier, challenge string, err error) {
	buf := make([]byte, 32)
	if _, err = rand.Read(buf); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func generateRandomState(prefix string) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(buf), nil
}

func StartGoogleUltraOAuthLogin(ctx context.Context, opts GoogleUltraLoginOptions) (RedirectLoginStartResult, error) {
	var clientID, clientSecret string
	if opts.Config != nil {
		clientID, clientSecret, _ = opts.Config.GoogleUltraClientSettings()
	}
	if strings.TrimSpace(clientID) == "" || strings.TrimSpace(clientSecret) == "" {
		return RedirectLoginStartResult{}, ErrGoogleUltraNotConfigured
	}
	verifier, challenge, err := generatePKCEPair()
	if err != nil {
		return RedirectLoginStartResult{}, err
	}
	state, err := generateRandomState("gultra")
	if err != nil {
		return RedirectLoginStartResult{}, err
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", GoogleUltraCallbackPort, GoogleUltraCallbackPath)
	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {GoogleUltraDefaultScope},
		"access_type":           {"offline"},
		"prompt":                {"consent"},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	authURL := GoogleUltraAuthURL + "?" + q.Encode()
	if opts.Callbacks.Register != nil {
		opts.Callbacks.Register(state, GoogleUltraProvider)
	}

	go waitGoogleUltraOAuthCallback(ctx, opts, clientID, clientSecret, redirectURI, verifier, state)

	return RedirectLoginStartResult{AuthURL: authURL, State: state}, nil
}

func waitGoogleUltraOAuthCallback(
	ctx context.Context,
	opts GoogleUltraLoginOptions,
	clientID, clientSecret, redirectURI, verifier, state string,
) {
	timeout := opts.CallbackWaitTimeout
	if timeout <= 0 {
		timeout = DefaultTTL
	}
	if opts.WaitCallback == nil {
		if opts.Callbacks.SetError != nil {
			opts.Callbacks.SetError(state, "WaitCallback unavailable")
		}
		return
	}
	cbData, errWait := opts.WaitCallback(opts.AuthDir, GoogleUltraProvider, state, timeout)
	if errWait != nil {
		if opts.Callbacks.SetError != nil {
			opts.Callbacks.SetError(state, errWait.Error())
		}
		return
	}
	if errMsg := strings.TrimSpace(cbData["error"]); errMsg != "" {
		if opts.Callbacks.SetError != nil {
			opts.Callbacks.SetError(state, errMsg)
		}
		return
	}
	code := strings.TrimSpace(cbData["code"])
	if code == "" {
		if opts.Callbacks.SetError != nil {
			opts.Callbacks.SetError(state, "missing authorization code")
		}
		return
	}
	client := newOAuthHTTPClient(opts.Config, opts.ProxyURL)
	tok, errEx := ExchangeGoogleUltraCode(ctx, client, GoogleUltraTokenURL, clientID, clientSecret, redirectURI, verifier, code)
	if errEx != nil {
		if opts.Callbacks.SetError != nil {
			opts.Callbacks.SetError(state, errEx.Error())
		}
		return
	}
	now := time.Now()
	email := extractJWTClaimString(tok.IDToken, "email")
	expired := ""
	if tok.ExpiresIn > 0 {
		expired = now.Add(time.Duration(tok.ExpiresIn) * time.Second).UTC().Format(time.RFC3339)
	}
	fileName := fmt.Sprintf("google-ultra-%d.json", now.UnixMilli())
	if email != "" {
		fileName = fmt.Sprintf("google-ultra-%s.json", sanitizeFileToken(email))
	}
	label := email
	if label == "" {
		label = "Google AI Ultra"
	}
	storage := &GoogleUltraTokenStorage{
		Type:         GoogleUltraProvider,
		AuthKind:     "oauth",
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		Expired:      expired,
		Email:        email,
		BaseURL:      GoogleUltraDefaultBaseURL,
		LastRefresh:  now.UTC().Format(time.RFC3339),
	}
	metaMap := map[string]any{
		"type":              GoogleUltraProvider,
		"auth_kind":         "oauth",
		"subscription_type": "google-ai-ultra",
		"access_token":      tok.AccessToken,
		"refresh_token":     tok.RefreshToken,
		"expired":           expired,
		"base_url":          GoogleUltraDefaultBaseURL,
		"timestamp":         now.UnixMilli(),
	}
	if email != "" {
		metaMap["email"] = email
	}
	attrs := map[string]string{
		"auth_kind":         "oauth",
		"subscription_type": "google-ai-ultra",
		"base_url":          GoogleUltraDefaultBaseURL,
	}
	if email != "" {
		attrs["email"] = email
	}
	record := &coreauth.Auth{
		ID:         fileName,
		Provider:   GoogleUltraProvider,
		FileName:   fileName,
		Label:      label,
		Status:     coreauth.StatusActive,
		Storage:    storage,
		Metadata:   metaMap,
		Attributes: attrs,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if opts.SaveRecord == nil {
		if opts.Callbacks.SetError != nil {
			opts.Callbacks.SetError(state, "SaveRecord unavailable")
		}
		return
	}
	if _, errSave := opts.SaveRecord(ctx, record); errSave != nil {
		if opts.Callbacks.SetError != nil {
			opts.Callbacks.SetError(state, errSave.Error())
		}
		return
	}
	if opts.Callbacks.Complete != nil {
		opts.Callbacks.Complete(state)
	}
	if opts.Callbacks.CompleteProvider != nil {
		opts.Callbacks.CompleteProvider(GoogleUltraProvider)
	}
}

type GoogleUltraTokenPayload struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func ExchangeGoogleUltraCode(ctx context.Context, client *http.Client, tokenURL, clientID, clientSecret, redirectURI, verifier, code string) (*GoogleUltraTokenPayload, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
		"code":          {code},
	}
	return postGoogleUltraTokenForm(ctx, client, tokenURL, form)
}

func RefreshGoogleUltraToken(ctx context.Context, client *http.Client, tokenURL, clientID, clientSecret, refreshToken string) (*GoogleUltraTokenPayload, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"refresh_token": {refreshToken},
	}
	return postGoogleUltraTokenForm(ctx, client, tokenURL, form)
}

func postGoogleUltraTokenForm(ctx context.Context, client *http.Client, tokenURL string, form url.Values) (*GoogleUltraTokenPayload, error) {
	if strings.TrimSpace(tokenURL) == "" {
		tokenURL = GoogleUltraTokenURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("google-ultra token exchange HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out GoogleUltraTokenPayload
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return nil, fmt.Errorf("google-ultra token response missing access_token")
	}
	return &out, nil
}

func extractJWTClaimString(jwtToken, claim string) string {
	parts := strings.Split(strings.TrimSpace(jwtToken), ".")
	if len(parts) < 2 {
		return ""
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var payload map[string]any
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return ""
	}
	val, _ := payload[claim].(string)
	return strings.TrimSpace(val)
}
