package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	MetaDefaultAPIBaseURL           = "https://api.meta.ai/v1"
	MetaAuthHost                    = "https://auth.meta.com"
	MetaDeviceAuthorizationEndpoint = MetaAuthHost + "/oidc/device/authorization/"
	MetaTokenEndpoint               = MetaAuthHost + "/oidc/device/token/"
	MetaDefaultMintEndpoint         = "https://api.meta.ai/muse-code/key"
	MetaClientID                    = "1031625952748946"
	metaDeviceCodeGrantType         = "urn:ietf:params:oauth:grant-type:device_code"
)

type DeviceFlowStartResult struct {
	AuthURL         string
	State           string
	UserCode        string
	VerificationURI string
	ExpiresIn       int
}

type OAuthFlowCallbacks struct {
	Register         func(state, provider string)
	SetError         func(state, message string)
	Complete         func(state string)
	CompleteProvider func(provider string) int
}

type MetaDeviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
	TokenEndpoint           string `json:"-"`
}

type MetaMintedKeyResponse struct {
	APIKey       string `json:"api_key"`
	BaseURL      string `json:"base_url"`
	UserEmail    string `json:"user_email"`
	UserFullName string `json:"user_full_name"`
}

type MetaTokenStorage struct {
	Type         string         `json:"type"`
	AuthKind     string         `json:"auth_kind"`
	AccessToken  string         `json:"access_token"`
	DCAToken     string         `json:"dca_token,omitempty"`
	APIKey       string         `json:"api_key,omitempty"`
	TokenType    string         `json:"token_type,omitempty"`
	ExpiresIn    int            `json:"expires_in,omitempty"`
	Expired      string         `json:"expired,omitempty"`
	DCAExpired   string         `json:"dca_expired,omitempty"`
	DCAExpiresAt int64          `json:"dca_expires_at,omitempty"`
	LastRefresh  string         `json:"last_refresh,omitempty"`
	BaseURL      string         `json:"base_url,omitempty"`
	Email        string         `json:"email,omitempty"`
	Name         string         `json:"name,omitempty"`
	Metadata     map[string]any `json:"-"`
}

func (ts *MetaTokenStorage) SetMetadata(meta map[string]any) { ts.Metadata = meta }

func (ts *MetaTokenStorage) SaveTokenToFile(authFilePath string) error {
	if err := os.MkdirAll(filepath.Dir(authFilePath), 0o700); err != nil {
		return err
	}
	data := map[string]any{
		"type":         "meta",
		"auth_kind":    "oauth",
		"access_token": ts.AccessToken,
	}
	if ts.DCAToken != "" {
		data["dca_token"] = ts.DCAToken
	}
	if ts.APIKey != "" {
		data["api_key"] = ts.APIKey
	}
	if ts.TokenType != "" {
		data["token_type"] = ts.TokenType
	}
	if ts.ExpiresIn > 0 {
		data["expires_in"] = ts.ExpiresIn
	}
	if ts.Expired != "" {
		data["expired"] = ts.Expired
	}
	if ts.DCAExpired != "" {
		data["dca_expired"] = ts.DCAExpired
	}
	if ts.DCAExpiresAt > 0 {
		data["dca_expires_at"] = ts.DCAExpiresAt
	}
	if ts.LastRefresh != "" {
		data["last_refresh"] = ts.LastRefresh
	}
	if ts.BaseURL != "" {
		data["base_url"] = ts.BaseURL
	}
	if ts.Email != "" {
		data["email"] = ts.Email
	}
	if ts.Name != "" {
		data["name"] = ts.Name
	}
	for k, v := range ts.Metadata {
		if _, exists := data[k]; !exists {
			data[k] = v
		}
	}
	return atomicWriteJSONFile(authFilePath, data)
}

func atomicWriteJSONFile(authFilePath string, data map[string]any) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(authFilePath), ".oauth-token-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), authFilePath)
}

func newOAuthHTTPClient(cfg *config.Config, proxyURL string) *http.Client {
	effectiveProxy := strings.TrimSpace(proxyURL)
	var sdkCfg config.SDKConfig
	if cfg != nil {
		sdkCfg = cfg.SDKConfig
		if effectiveProxy == "" {
			effectiveProxy = strings.TrimSpace(cfg.ProxyURL)
		}
	}
	sdkCfg.ProxyURL = effectiveProxy
	return util.SetProxy(&sdkCfg, &http.Client{Timeout: 30 * time.Second})
}

func MintMetaAPIKey(ctx context.Context, client *http.Client, dcaToken, mintURL string) (*MetaMintedKeyResponse, error) {
	dcaToken = strings.TrimSpace(dcaToken)
	if dcaToken == "" {
		return nil, fmt.Errorf("meta auth: missing dca token")
	}
	if strings.TrimSpace(mintURL) == "" {
		mintURL = MetaDefaultMintEndpoint
	}
	bodyBytes, _ := json.Marshal(map[string]string{"dca_token": dcaToken})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mintURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+dcaToken)
	req.Header.Set("User-Agent", "muse-code/1.0.2")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("meta mint failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var minted MetaMintedKeyResponse
	if err := json.Unmarshal(raw, &minted); err != nil {
		return nil, err
	}
	if strings.TrimSpace(minted.APIKey) == "" {
		return nil, fmt.Errorf("meta mint response missing api_key")
	}
	return &minted, nil
}

func StartMetaDeviceLogin(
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
	form := url.Values{"client_id": {MetaClientID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, MetaDeviceAuthorizationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return DeviceFlowStartResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "muse-code/1.0.2")

	resp, err := client.Do(req)
	if err != nil {
		return DeviceFlowStartResult{}, fmt.Errorf("meta device flow failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return DeviceFlowStartResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return DeviceFlowStartResult{}, fmt.Errorf("meta device flow HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var dcr MetaDeviceCodeResponse
	if err := json.Unmarshal(raw, &dcr); err != nil {
		return DeviceFlowStartResult{}, err
	}
	if strings.TrimSpace(dcr.DeviceCode) == "" || strings.TrimSpace(dcr.UserCode) == "" {
		return DeviceFlowStartResult{}, fmt.Errorf("meta device flow missing device_code or user_code")
	}
	now := time.Now()
	state := fmt.Sprintf("meta-%d", now.UnixNano())
	authURL := strings.TrimSpace(dcr.VerificationURIComplete)
	if authURL == "" {
		authURL = strings.TrimSpace(dcr.VerificationURI)
	}
	if callbacks.Register != nil {
		callbacks.Register(state, "meta")
	}

	go pollMetaDeviceLogin(ctx, client, dcr, state, saveRecord, callbacks)

	return DeviceFlowStartResult{
		AuthURL:         authURL,
		State:           state,
		UserCode:        dcr.UserCode,
		VerificationURI: dcr.VerificationURI,
		ExpiresIn:       dcr.ExpiresIn,
	}, nil
}

func pollMetaDeviceLogin(
	ctx context.Context,
	client *http.Client,
	dcr MetaDeviceCodeResponse,
	state string,
	saveRecord func(context.Context, *coreauth.Auth) (string, error),
	callbacks OAuthFlowCallbacks,
) {
	interval := time.Duration(dcr.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	maxWait := 15 * time.Minute
	if dcr.ExpiresIn > 0 {
		if d := time.Duration(dcr.ExpiresIn) * time.Second; d < maxWait {
			maxWait = d
		}
	}
	pollCtx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-pollCtx.Done():
			if callbacks.SetError != nil {
				callbacks.SetError(state, "Meta device authorization timed out")
			}
			return
		case <-ticker.C:
			form := url.Values{
				"grant_type":  {metaDeviceCodeGrantType},
				"device_code": {dcr.DeviceCode},
				"client_id":   {MetaClientID},
			}
			req, err := http.NewRequestWithContext(pollCtx, http.MethodPost, MetaTokenEndpoint, strings.NewReader(form.Encode()))
			if err != nil {
				continue
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Accept", "application/json")
			req.Header.Set("User-Agent", "muse-code/1.0.2")

			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			body, errRead := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if errRead != nil {
				continue
			}
			var tokenResp struct {
				AccessToken      string `json:"access_token"`
				TokenType        string `json:"token_type"`
				ExpiresIn        int    `json:"expires_in"`
				Error            string `json:"error"`
				ErrorDescription string `json:"error_description"`
			}
			_ = json.Unmarshal(body, &tokenResp)
			if resp.StatusCode == http.StatusOK && strings.TrimSpace(tokenResp.AccessToken) != "" {
				now := time.Now()
				dcaExpired := ""
				var dcaExpiresAt int64
				if tokenResp.ExpiresIn > 0 {
					exp := now.Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
					dcaExpiresAt = exp.Unix()
					dcaExpired = exp.UTC().Format(time.RFC3339)
				}
				baseURL := MetaDefaultAPIBaseURL
				apiKey, email, name := "", "", ""
				if minted, errMint := MintMetaAPIKey(pollCtx, client, tokenResp.AccessToken, ""); errMint == nil && minted != nil {
					apiKey = strings.TrimSpace(minted.APIKey)
					if u := strings.TrimSpace(minted.BaseURL); u != "" {
						baseURL = u
					}
					email = strings.TrimSpace(minted.UserEmail)
					name = strings.TrimSpace(minted.UserFullName)
				} else if errMint != nil {
					log.WithError(errMint).Warn("meta oauth: could not mint api_key from dca_token")
				}
				accessToken := tokenResp.AccessToken
				expired := dcaExpired
				if apiKey != "" {
					accessToken = apiKey
					expired = ""
				}
				storage := &MetaTokenStorage{
					Type:         "meta",
					AuthKind:     "oauth",
					AccessToken:  accessToken,
					DCAToken:     tokenResp.AccessToken,
					APIKey:       apiKey,
					TokenType:    tokenResp.TokenType,
					ExpiresIn:    tokenResp.ExpiresIn,
					Expired:      expired,
					DCAExpired:   dcaExpired,
					DCAExpiresAt: dcaExpiresAt,
					LastRefresh:  now.UTC().Format(time.RFC3339),
					BaseURL:      baseURL,
					Email:        email,
					Name:         name,
				}
				fileName := fmt.Sprintf("meta-%d.json", now.UnixMilli())
				label := email
				if label == "" {
					label = name
				}
				if label == "" {
					label = "Meta Muse User"
				}
				metaMap := map[string]any{
					"type":         "meta",
					"auth_kind":    "oauth",
					"access_token": accessToken,
					"dca_token":    tokenResp.AccessToken,
					"base_url":     baseURL,
					"timestamp":    now.UnixMilli(),
				}
				if apiKey != "" {
					metaMap["api_key"] = apiKey
				}
				if expired != "" {
					metaMap["expired"] = expired
				}
				if email != "" {
					metaMap["email"] = email
				}
				attrs := map[string]string{"auth_kind": "oauth", "base_url": baseURL}
				if email != "" {
					attrs["email"] = email
				}
				record := &coreauth.Auth{
					ID:         fileName,
					Provider:   "meta",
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
					callbacks.CompleteProvider("meta")
				}
				return
			}
			switch tokenResp.Error {
			case "authorization_pending":
				continue
			case "slow_down":
				interval += 5 * time.Second
				ticker.Reset(interval)
			case "access_denied", "expired_token":
				if callbacks.SetError != nil {
					callbacks.SetError(state, "Meta device authorization "+tokenResp.Error)
				}
				return
			default:
				if tokenResp.Error != "" {
					if callbacks.SetError != nil {
						callbacks.SetError(state, tokenResp.Error+": "+tokenResp.ErrorDescription)
					}
					return
				}
			}
		}
	}
}
