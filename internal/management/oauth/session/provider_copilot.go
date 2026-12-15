package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

const (
	CopilotProvider   = "copilot"
	copilotGitHubURL  = "https://github.com"
	copilotGitHubAPI  = "https://api.github.com"
	CopilotClientID   = "Iv1.b507a08c87ecfe98"
	CopilotDefaultAPI = "https://api.individual.githubcopilot.com"
	copilotCLIVersion = "1.0.117"
	CopilotCLIEditor  = "copilot-cli/" + copilotCLIVersion
)

var CopilotCLIUserAgent = func() string {
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	return "copilot/" + copilotCLIVersion + " (" + platform + " v24.22.3) term/unknown"
}()

type CopilotDeviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

type CopilotExchangeToken struct {
	Value     string `json:"token"`
	ExpiresAt int64  `json:"expires_at"`
	Endpoints struct {
		API string `json:"api"`
	} `json:"endpoints"`
}

func TrustedCopilotAPI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host != u.Hostname() || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	switch u.Host {
	case "api.githubcopilot.com", "api.individual.githubcopilot.com", "api.business.githubcopilot.com", "api.enterprise.githubcopilot.com":
		return true
	}
	return false
}

func (t CopilotExchangeToken) ResolvedAPI() string {
	if api := strings.TrimSpace(t.Endpoints.API); api != "" && TrustedCopilotAPI(api) {
		return strings.TrimRight(api, "/")
	}
	for _, part := range strings.Split(t.Value, ";") {
		if host, ok := strings.CutPrefix(strings.TrimSpace(part), "proxy-ep=proxy."); ok {
			candidate := "https://api." + host
			if TrustedCopilotAPI(candidate) {
				return candidate
			}
		}
	}
	return CopilotDefaultAPI
}

type CopilotTokenStorage struct {
	Type        string         `json:"type"`
	AuthKind    string         `json:"auth_kind"`
	GitHubToken string         `json:"github_token"`
	AccessToken string         `json:"access_token"`
	Expired     string         `json:"expired,omitempty"`
	BaseURL     string         `json:"base_url,omitempty"`
	Login       string         `json:"login,omitempty"`
	AccountID   string         `json:"account_id,omitempty"`
	LastRefresh string         `json:"last_refresh,omitempty"`
	Metadata    map[string]any `json:"-"`
}

func (ts *CopilotTokenStorage) SetMetadata(meta map[string]any) { ts.Metadata = meta }

func (ts *CopilotTokenStorage) SaveTokenToFile(authFilePath string) error {
	if err := os.MkdirAll(filepath.Dir(authFilePath), 0o700); err != nil {
		return err
	}
	data := map[string]any{
		"type":         CopilotProvider,
		"auth_kind":    "oauth",
		"github_token": ts.GitHubToken,
		"access_token": ts.AccessToken,
	}
	if ts.Expired != "" {
		data["expired"] = ts.Expired
	}
	if ts.BaseURL != "" {
		data["base_url"] = ts.BaseURL
	}
	if ts.Login != "" {
		data["login"] = ts.Login
		data["email"] = ts.Login
	}
	if ts.AccountID != "" {
		data["account_id"] = ts.AccountID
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

func copilotRequestJSON(ctx context.Context, client *http.Client, endpoint, bearer string, form url.Values, out any) error {
	method := http.MethodGet
	var body io.Reader
	if form != nil {
		method = http.MethodPost
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", CopilotCLIUserAgent)
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("copilot HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return json.Unmarshal(raw, out)
}

func ExchangeCopilotToken(ctx context.Context, client *http.Client, githubToken string) (CopilotExchangeToken, error) {
	return ExchangeCopilotTokenWithBase(ctx, client, copilotGitHubAPI, githubToken)
}

func ExchangeCopilotTokenWithBase(ctx context.Context, client *http.Client, apiBase, githubToken string) (CopilotExchangeToken, error) {
	var tok CopilotExchangeToken
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if apiBase == "" {
		apiBase = copilotGitHubAPI
	}
	err := copilotRequestJSON(ctx, client, apiBase+"/copilot_internal/v2/token", strings.TrimSpace(githubToken), nil, &tok)
	if err != nil {
		return CopilotExchangeToken{}, err
	}
	if strings.TrimSpace(tok.Value) == "" || tok.ExpiresAt <= time.Now().Unix() {
		return CopilotExchangeToken{}, fmt.Errorf("copilot: invalid inference token response")
	}
	return tok, nil
}

func StartCopilotDeviceLogin(
	ctx context.Context,
	cfg *config.Config,
	proxyURL string,
	saveRecord func(context.Context, *coreauth.Auth) (string, error),
	callbacks OAuthFlowCallbacks,
) (DeviceFlowStartResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	client := newOAuthHTTPClient(cfg, proxyURL)
	var code CopilotDeviceCode
	err := copilotRequestJSON(ctx, client, copilotGitHubURL+"/login/device/code", "", url.Values{
		"client_id": {CopilotClientID},
		"scope":     {"read:user"},
	}, &code)
	if err != nil {
		return DeviceFlowStartResult{}, err
	}
	if strings.TrimSpace(code.DeviceCode) == "" || strings.TrimSpace(code.UserCode) == "" || code.ExpiresIn <= 0 {
		return DeviceFlowStartResult{}, fmt.Errorf("copilot: invalid device code response")
	}
	state := fmt.Sprintf("cpl-%d", time.Now().UnixNano())
	if callbacks.Register != nil {
		callbacks.Register(state, CopilotProvider)
	}

	go pollCopilotDeviceLogin(ctx, client, code, state, saveRecord, callbacks)

	return DeviceFlowStartResult{
		AuthURL:         code.VerificationURI,
		State:           state,
		UserCode:        code.UserCode,
		VerificationURI: code.VerificationURI,
		ExpiresIn:       code.ExpiresIn,
	}, nil
}

func pollCopilotDeviceLogin(
	ctx context.Context,
	client *http.Client,
	code CopilotDeviceCode,
	state string,
	saveRecord func(context.Context, *coreauth.Auth) (string, error),
	callbacks OAuthFlowCallbacks,
) {
	pollCtx, cancel := context.WithTimeout(ctx, time.Duration(code.ExpiresIn)*time.Second)
	defer cancel()
	interval := time.Duration(code.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	form := url.Values{
		"client_id":   {CopilotClientID},
		"device_code": {code.DeviceCode},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
	}

	for {
		select {
		case <-pollCtx.Done():
			if callbacks.SetError != nil {
				callbacks.SetError(state, "GitHub Copilot device authorization timed out")
			}
			return
		case <-timer.C:
		}
		var pollResp struct {
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
		}
		if err := copilotRequestJSON(pollCtx, client, copilotGitHubURL+"/login/oauth/access_token", "", form, &pollResp); err != nil {
			if callbacks.SetError != nil {
				callbacks.SetError(state, err.Error())
			}
			return
		}
		if strings.TrimSpace(pollResp.AccessToken) != "" {
			githubToken := strings.TrimSpace(pollResp.AccessToken)
			var account struct {
				ID    int64  `json:"id"`
				Login string `json:"login"`
			}
			_ = copilotRequestJSON(pollCtx, client, copilotGitHubAPI+"/user", githubToken, nil, &account)
			exchanged, errEx := ExchangeCopilotToken(pollCtx, client, githubToken)
			if errEx != nil {
				if callbacks.SetError != nil {
					callbacks.SetError(state, errEx.Error())
				}
				return
			}
			now := time.Now()
			baseURL := exchanged.ResolvedAPI()
			expired := time.Unix(exchanged.ExpiresAt, 0).UTC().Format(time.RFC3339)
			accountID := ""
			if account.ID > 0 {
				accountID = fmt.Sprintf("%d", account.ID)
			}
			login := strings.TrimSpace(account.Login)
			label := login
			if label == "" {
				label = "GitHub Copilot"
			}
			fileName := fmt.Sprintf("copilot-%d.json", now.UnixMilli())
			if login != "" {
				fileName = fmt.Sprintf("copilot-%s.json", sanitizeFileToken(login))
			}
			storage := &CopilotTokenStorage{
				Type:        CopilotProvider,
				AuthKind:    "oauth",
				GitHubToken: githubToken,
				AccessToken: exchanged.Value,
				Expired:     expired,
				BaseURL:     baseURL,
				Login:       login,
				AccountID:   accountID,
				LastRefresh: now.UTC().Format(time.RFC3339),
			}
			metaMap := map[string]any{
				"type":         CopilotProvider,
				"auth_kind":    "oauth",
				"github_token": githubToken,
				"access_token": exchanged.Value,
				"expired":      expired,
				"base_url":     baseURL,
				"timestamp":    now.UnixMilli(),
			}
			if login != "" {
				metaMap["login"] = login
				metaMap["email"] = login
			}
			if accountID != "" {
				metaMap["account_id"] = accountID
			}
			attrs := map[string]string{
				"auth_kind": "oauth",
				"base_url":  baseURL,
			}
			if login != "" {
				attrs["email"] = login
			}
			if accountID != "" {
				attrs["account_id"] = accountID
			}
			record := &coreauth.Auth{
				ID:         fileName,
				Provider:   CopilotProvider,
				FileName:   fileName,
				Label:      label,
				Status:     coreauth.StatusActive,
				Storage:    storage,
				Metadata:   metaMap,
				Attributes: attrs,
				CreatedAt:  now,
				UpdatedAt:  now,
			}
			if saveRecord == nil {
				if callbacks.SetError != nil {
					callbacks.SetError(state, "saveRecord unavailable")
				}
				return
			}
			if _, errSave := saveRecord(pollCtx, record); errSave != nil {
				if callbacks.SetError != nil {
					callbacks.SetError(state, errSave.Error())
				}
				return
			}
			if callbacks.Complete != nil {
				callbacks.Complete(state)
			}
			if callbacks.CompleteProvider != nil {
				callbacks.CompleteProvider(CopilotProvider)
			}
			return
		}
		switch pollResp.Error {
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		case "access_denied":
			if callbacks.SetError != nil {
				callbacks.SetError(state, "GitHub device authorization denied")
			}
			return
		default:
			if callbacks.SetError != nil {
				callbacks.SetError(state, "GitHub device authorization failed or expired")
			}
			return
		}
		timer.Reset(interval)
	}
}

func sanitizeFileToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "user"
	}
	return b.String()
}
