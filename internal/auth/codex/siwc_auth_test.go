package codex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGenerateSIWCAuthURLAndExchangeAndRefresh(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		grantType := r.Form.Get("grant_type")
		switch grantType {
		case "authorization_code":
			if got := r.Form.Get("client_id"); got != "client_issued_123" {
				t.Fatalf("client_id = %q, want client_issued_123", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "siwc_access_1",
				"refresh_token": "siwc_refresh_1",
				"id_token":      "siwc_id_1",
				"scope":         SIWCScope,
				"expires_in":    "3600",
			})
		case "refresh_token":
			if got := r.Form.Get("refresh_token"); got != "siwc_refresh_1" {
				t.Fatalf("refresh_token = %q, want siwc_refresh_1", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "siwc_access_2",
				"refresh_token": "siwc_refresh_2",
				"scope":         SIWCScope,
				"expires_in":    3600,
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	prevEndpoint := siwcTokenEndpointURL
	siwcTokenEndpointURL = server.URL
	defer func() { siwcTokenEndpointURL = prevEndpoint }()

	svc := NewCodexAuth(nil)
	pkce := &PKCECodes{CodeVerifier: "verifier_abc", CodeChallenge: "challenge_xyz"}
	deviceID := "20fb88e4-73ab-44db-b5b5-4e7120ba3368"

	authURL, err := svc.GenerateSIWCAuthURL("state_1", "nonce_1", deviceID, "", pkce)
	if err != nil {
		t.Fatalf("GenerateSIWCAuthURL() error = %v", err)
	}
	if !strings.Contains(authURL, "client_id=dynamic_agent_client") || !strings.Contains(authURL, "urn%3Auuid%3A"+deviceID) {
		t.Fatalf("unexpected SIWC auth URL: %s", authURL)
	}

	tokenData, err := svc.ExchangeSIWCCodeForTokens(context.Background(), "code_1", "client_issued_123", "", deviceID, pkce)
	if err != nil {
		t.Fatalf("ExchangeSIWCCodeForTokens() error = %v", err)
	}
	if tokenData.AccessToken != "siwc_access_1" || tokenData.RefreshToken != "siwc_refresh_1" {
		t.Fatalf("unexpected exchanged SIWC tokens: %+v", tokenData)
	}

	meta := ApplySIWCToMetadata(nil, tokenData, true)
	status, bound, useSIWC, _ := LocalSIWCStatus(meta)
	if status != "valid" || !bound || !useSIWC {
		t.Fatalf("LocalSIWCStatus() = (%q, %v, %v), want (valid, true, true)", status, bound, useSIWC)
	}

	refreshed, err := svc.RefreshSIWCTokens(context.Background(), tokenData.RefreshToken, tokenData.ClientID, deviceID)
	if err != nil {
		t.Fatalf("RefreshSIWCTokens() error = %v", err)
	}
	if refreshed.AccessToken != "siwc_access_2" || refreshed.RefreshToken != "siwc_refresh_2" {
		t.Fatalf("unexpected refreshed SIWC tokens: %+v", refreshed)
	}
}
