package executor

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	oauthsession "github.com/router-for-me/CLIProxyAPI/v6/internal/management/oauth/session"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

// GoogleUltraExecutor executes per-user quota Gemini requests for Google AI Ultra OAuth credentials.
type GoogleUltraExecutor struct {
	cfg *config.Config
}

func NewGoogleUltraExecutor(cfg *config.Config) *GoogleUltraExecutor {
	return &GoogleUltraExecutor{cfg: cfg}
}

func (e *GoogleUltraExecutor) Identifier() string { return oauthsession.GoogleUltraProvider }

func googleUltraResolveCreds(auth *cliproxyauth.Auth) (baseURL, accessToken, refreshToken string, expiresAt time.Time) {
	baseURL = oauthsession.GoogleUltraDefaultBaseURL
	if auth == nil {
		return baseURL, "", "", time.Time{}
	}
	if auth.Attributes != nil {
		if u := strings.TrimSpace(auth.Attributes["base_url"]); u != "" {
			baseURL = strings.TrimRight(u, "/")
		}
	}
	if auth.Metadata != nil {
		if u, ok := auth.Metadata["base_url"].(string); ok && strings.TrimSpace(u) != "" {
			baseURL = strings.TrimRight(strings.TrimSpace(u), "/")
		}
		if at, ok := auth.Metadata["access_token"].(string); ok && strings.TrimSpace(at) != "" {
			accessToken = strings.TrimSpace(at)
		}
		if rt, ok := auth.Metadata["refresh_token"].(string); ok && strings.TrimSpace(rt) != "" {
			refreshToken = strings.TrimSpace(rt)
		}
		if expRaw, ok := auth.Metadata["expired"].(string); ok && strings.TrimSpace(expRaw) != "" {
			if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(expRaw)); err == nil {
				expiresAt = parsed
			}
		}
	}
	return baseURL, accessToken, refreshToken, expiresAt
}

func (e *GoogleUltraExecutor) ensureFreshAuth(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	_, accessToken, refreshToken, expiresAt := googleUltraResolveCreds(auth)
	needsRefresh := accessToken == "" || (!expiresAt.IsZero() && time.Until(expiresAt) < 2*time.Minute)
	if !needsRefresh || refreshToken == "" {
		return auth, nil
	}
	refreshed, err := e.Refresh(ctx, auth)
	if err != nil {
		if accessToken != "" {
			return auth, nil
		}
		return nil, err
	}
	return refreshed, nil
}

func (e *GoogleUltraExecutor) prepareGeminiAuth(auth *cliproxyauth.Auth) *cliproxyauth.Auth {
	baseURL, accessToken, _, _ := googleUltraResolveCreds(auth)
	cloned := &cliproxyauth.Auth{Provider: oauthsession.GoogleUltraProvider}
	if auth != nil {
		cloned = auth.Clone()
	}
	if cloned.Attributes == nil {
		cloned.Attributes = make(map[string]string)
	}
	if cloned.Metadata == nil {
		cloned.Metadata = make(map[string]any)
	}
	delete(cloned.Attributes, "api_key")
	cloned.Attributes["base_url"] = baseURL
	if accessToken != "" {
		cloned.Metadata["access_token"] = accessToken
	}
	if e.cfg != nil {
		_, _, clientVersion := e.cfg.GoogleUltraClientSettings()
		if clientVersion != "" {
			cloned.Attributes["header:X-Goog-Api-Client"] = clientVersion
		}
	}
	return cloned
}

func (e *GoogleUltraExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	_, accessToken, _, _ := googleUltraResolveCreds(auth)
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	if e.cfg != nil {
		if _, _, ver := e.cfg.GoogleUltraClientSettings(); ver != "" {
			req.Header.Set("X-Goog-Api-Client", ver)
		}
	}
	if auth != nil {
		util.ApplyCustomHeadersFromAttrs(req, auth.Attributes)
	}
	return nil
}

func (e *GoogleUltraExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("google-ultra executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return nil, err
	}
	httpReq := req.WithContext(ctx)
	if err := e.PrepareRequest(httpReq, fresh); err != nil {
		return nil, err
	}
	return newProxyAwareHTTPClient(ctx, e.cfg, fresh, 0).Do(httpReq)
}

func (e *GoogleUltraExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	return NewGeminiExecutor(e.cfg).Execute(ctx, e.prepareGeminiAuth(fresh), req, opts)
}

func (e *GoogleUltraExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return nil, err
	}
	return NewGeminiExecutor(e.cfg).ExecuteStream(ctx, e.prepareGeminiAuth(fresh), req, opts)
}

func (e *GoogleUltraExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	return NewGeminiExecutor(e.cfg).CountTokens(ctx, e.prepareGeminiAuth(fresh), req, opts)
}

func (e *GoogleUltraExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	if auth == nil {
		return nil, nil
	}
	_, _, refreshToken, _ := googleUltraResolveCreds(auth)
	if refreshToken == "" {
		return auth, nil
	}
	var clientID, clientSecret string
	if e.cfg != nil {
		clientID, clientSecret, _ = e.cfg.GoogleUltraClientSettings()
	}
	if clientID == "" || clientSecret == "" {
		return auth, oauthsession.ErrGoogleUltraNotConfigured
	}
	client := newProxyAwareHTTPClient(ctx, e.cfg, auth, 30*time.Second)
	tok, err := oauthsession.RefreshGoogleUltraToken(ctx, client, oauthsession.GoogleUltraTokenURL, clientID, clientSecret, refreshToken)
	if err != nil {
		return nil, err
	}
	updated := auth.Clone()
	if updated.Metadata == nil {
		updated.Metadata = make(map[string]any)
	}
	now := time.Now()
	expired := ""
	if tok.ExpiresIn > 0 {
		expired = now.Add(time.Duration(tok.ExpiresIn) * time.Second).UTC().Format(time.RFC3339)
	}
	updated.Metadata["access_token"] = tok.AccessToken
	if strings.TrimSpace(tok.RefreshToken) != "" {
		updated.Metadata["refresh_token"] = strings.TrimSpace(tok.RefreshToken)
	}
	if expired != "" {
		updated.Metadata["expired"] = expired
	}
	updated.Metadata["last_refresh"] = now.UTC().Format(time.RFC3339)
	if ts, ok := updated.Storage.(*oauthsession.GoogleUltraTokenStorage); ok && ts != nil {
		ts.AccessToken = tok.AccessToken
		if strings.TrimSpace(tok.RefreshToken) != "" {
			ts.RefreshToken = strings.TrimSpace(tok.RefreshToken)
		}
		ts.Expired = expired
		ts.LastRefresh = now.UTC().Format(time.RFC3339)
	}
	return updated, nil
}
