package apitools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/api/bodyutil"
	kimiauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/kimi"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

func (s *Service) refreshKimiOAuthAccessToken(ctx context.Context, auth *coreauth.Auth) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if auth == nil {
		return "", nil
	}

	metadata := auth.Metadata
	if len(metadata) == 0 {
		return "", fmt.Errorf("kimi oauth metadata missing")
	}

	current := strings.TrimSpace(TokenValueFromMetadata(metadata))
	if current != "" && !kimiTokenNeedsRefresh(metadata) {
		return current, nil
	}

	refreshToken := stringValue(metadata, "refresh_token")
	if refreshToken == "" {
		return "", fmt.Errorf("kimi refresh token missing")
	}

	deviceID := stringValue(metadata, "device_id")

	form := url.Values{}
	clientID := s.deps.KimiOAuthClientID
	if strings.TrimSpace(clientID) == "" {
		clientID = "17e5f671-d194-4dfb-9706-5516cb48c098"
	}
	form.Set("client_id", clientID)
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)

	kimiDomain := kimiauth.ResolveKimiDomainFromAuth(auth)
	tokenURL := strings.TrimSpace(s.deps.KimiOAuthTokenURL)
	if tokenURL == "" || (tokenURL == "https://auth.kimi.com/api/oauth/token" && kimiauth.IsKimiAIDomain(kimiDomain)) {
		tokenURL = kimiauth.ResolveKimiOAuthHost(kimiDomain) + "/api/oauth/token"
	}
	req, errReq := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if errReq != nil {
		return "", errReq
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Msh-Platform", "cli-proxy-api")
	if deviceID != "" {
		req.Header.Set("X-Msh-Device-Id", deviceID)
	}

	httpClient := util.NewHTTPClient(30 * time.Second)
	httpClient.Transport = s.APICallTransport(auth)
	resp, errDo := httpClient.Do(req)
	if errDo != nil {
		return "", errDo
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("response body close error: %v", errClose)
		}
	}()

	bodyBytes, errRead := bodyutil.ReadAll(resp.Body, s.oauthTokenResponseLimit())
	if errRead != nil {
		if bodyutil.IsTooLarge(errRead) {
			return "", fmt.Errorf("kimi oauth token refresh response too large")
		}
		return "", errRead
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("kimi oauth token refresh failed: status %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var tokenResp struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		ExpiresIn    float64 `json:"expires_in"`
		TokenType    string  `json:"token_type"`
	}
	if errUnmarshal := json.Unmarshal(bodyBytes, &tokenResp); errUnmarshal != nil {
		return "", errUnmarshal
	}

	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return "", fmt.Errorf("kimi oauth token refresh returned empty access_token")
	}

	if auth.Metadata == nil {
		auth.Metadata = make(map[string]any)
	}
	now := time.Now()
	auth.Metadata["access_token"] = strings.TrimSpace(tokenResp.AccessToken)
	if strings.TrimSpace(tokenResp.RefreshToken) != "" {
		auth.Metadata["refresh_token"] = strings.TrimSpace(tokenResp.RefreshToken)
	}
	if kimiauth.IsKimiAIDomain(kimiDomain) {
		auth.Metadata["type"] = "kimi-ai"
		auth.Metadata["domain"] = kimiauth.KimiAIDomain
	} else {
		auth.Metadata["type"] = "kimi"
	}
	if deviceID != "" {
		auth.Metadata["device_id"] = deviceID
	}
	if tokenResp.ExpiresIn > 0 {
		auth.Metadata["expires_in"] = int64(tokenResp.ExpiresIn)
		auth.Metadata["timestamp"] = now.UnixMilli()
		auth.Metadata["expired"] = now.Add(time.Duration(tokenResp.ExpiresIn) * time.Second).Format(time.RFC3339)
	}

	if s != nil && s.authManager != nil {
		auth.LastRefreshedAt = now
		auth.UpdatedAt = now
		s.persistRefreshedAuth(ctx, auth)
	}

	return strings.TrimSpace(tokenResp.AccessToken), nil
}
