package executor

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	oauthsession "github.com/router-for-me/CLIProxyAPI/v6/internal/management/oauth/session"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

const (
	metaProviderName  = "meta"
	metaClientVersion = "1.4.14"
	metaClientBuild   = "dec7d7497fecdad135ec5835a8161dbc92e55b58"
	metaClientSurface = "tbh:exec"
)

func metaUserAgent() string {
	goos := runtime.GOOS
	if goos == "darwin" {
		goos = "macos"
	}
	arch := runtime.GOARCH
	switch arch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	return fmt.Sprintf("muse-build/%s (non-interactive; %s-%s; build %s)", metaClientVersion, goos, arch, metaClientBuild)
}

// MetaExecutor executes requests against Meta Muse (https://api.meta.ai/v1).
type MetaExecutor struct {
	cfg *config.Config
}

func NewMetaExecutor(cfg *config.Config) *MetaExecutor {
	return &MetaExecutor{cfg: cfg}
}

func (e *MetaExecutor) Identifier() string { return metaProviderName }

func metaResolveCreds(auth *cliproxyauth.Auth) (baseURL, token, dcaToken string) {
	baseURL = oauthsession.MetaDefaultAPIBaseURL
	if auth == nil {
		return baseURL, "", ""
	}
	if auth.Attributes != nil {
		if u := strings.TrimSpace(auth.Attributes["base_url"]); u != "" {
			baseURL = u
		}
		if k := strings.TrimSpace(auth.Attributes["api_key"]); k != "" {
			token = k
		}
	}
	if auth.Metadata != nil {
		if u, ok := auth.Metadata["base_url"].(string); ok && strings.TrimSpace(u) != "" {
			baseURL = strings.TrimSpace(u)
		}
		if k, ok := auth.Metadata["api_key"].(string); ok && strings.TrimSpace(k) != "" && token == "" {
			token = strings.TrimSpace(k)
		}
		if at, ok := auth.Metadata["access_token"].(string); ok && strings.TrimSpace(at) != "" && token == "" {
			token = strings.TrimSpace(at)
		}
		if dt, ok := auth.Metadata["dca_token"].(string); ok && strings.TrimSpace(dt) != "" {
			dcaToken = strings.TrimSpace(dt)
		}
	}
	return strings.TrimRight(baseURL, "/"), token, dcaToken
}

func prepareMetaCompatAuth(auth *cliproxyauth.Auth) *cliproxyauth.Auth {
	baseURL, token, _ := metaResolveCreds(auth)
	cloned := &cliproxyauth.Auth{Provider: metaProviderName}
	if auth != nil {
		cloned = auth.Clone()
	}
	if cloned.Attributes == nil {
		cloned.Attributes = make(map[string]string)
	}
	cloned.Attributes["base_url"] = baseURL
	if token != "" {
		cloned.Attributes["api_key"] = token
	}
	if _, ok := cloned.Attributes["header:User-Agent"]; !ok {
		cloned.Attributes["header:User-Agent"] = metaUserAgent()
	}
	if _, ok := cloned.Attributes["header:X-Muse-Surface"]; !ok {
		cloned.Attributes["header:X-Muse-Surface"] = metaClientSurface
	}
	return cloned
}

func (e *MetaExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	_, token, _ := metaResolveCreds(auth)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("User-Agent", metaUserAgent())
	req.Header.Set("X-Muse-Surface", metaClientSurface)
	if auth != nil {
		util.ApplyCustomHeadersFromAttrs(req, auth.Attributes)
	}
	return nil
}

func (e *MetaExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("meta executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	httpReq := req.WithContext(ctx)
	if err := e.PrepareRequest(httpReq, auth); err != nil {
		return nil, err
	}
	return newProxyAwareHTTPClient(ctx, e.cfg, auth, 0).Do(httpReq)
}

func (e *MetaExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return NewOpenAICompatExecutor(metaProviderName, e.cfg).Execute(ctx, prepareMetaCompatAuth(auth), req, opts)
}

func (e *MetaExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return NewOpenAICompatExecutor(metaProviderName, e.cfg).ExecuteStream(ctx, prepareMetaCompatAuth(auth), req, opts)
}

func (e *MetaExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return NewOpenAICompatExecutor(metaProviderName, e.cfg).CountTokens(ctx, prepareMetaCompatAuth(auth), req, opts)
}

func (e *MetaExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	if auth == nil {
		return nil, nil
	}
	baseURL, _, dcaToken := metaResolveCreds(auth)
	if dcaToken == "" {
		return auth, nil
	}
	client := newProxyAwareHTTPClient(ctx, e.cfg, auth, 30*time.Second)
	minted, err := oauthsession.MintMetaAPIKey(ctx, client, dcaToken, "")
	if err != nil || minted == nil || strings.TrimSpace(minted.APIKey) == "" {
		return auth, err
	}
	updated := auth.Clone()
	if updated.Metadata == nil {
		updated.Metadata = make(map[string]any)
	}
	if updated.Attributes == nil {
		updated.Attributes = make(map[string]string)
	}
	newKey := strings.TrimSpace(minted.APIKey)
	if u := strings.TrimSpace(minted.BaseURL); u != "" {
		baseURL = u
	}
	now := time.Now().UTC().Format(time.RFC3339)
	updated.Metadata["api_key"] = newKey
	updated.Metadata["access_token"] = newKey
	updated.Metadata["base_url"] = baseURL
	updated.Metadata["last_refresh"] = now
	updated.Attributes["base_url"] = baseURL
	if ts, ok := updated.Storage.(*oauthsession.MetaTokenStorage); ok && ts != nil {
		ts.APIKey = newKey
		ts.AccessToken = newKey
		ts.BaseURL = baseURL
		ts.LastRefresh = now
	}
	return updated, nil
}
