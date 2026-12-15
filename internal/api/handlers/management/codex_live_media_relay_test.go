package management

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

func TestGetAndPutCodexLiveMediaRelayHotReloadAndValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("port: 8317\n"), 0o600); err != nil {
		t.Fatalf("write temp config.yaml: %v", err)
	}

	cfg := &config.Config{Port: 8317}
	cfg.Codex.LiveMediaRelay.ClientSecretHMACKey = "keep-this-hmac-secret"

	var reloaded *config.Config
	h := &Handler{
		cfg:            cfg,
		configFilePath: cfgPath,
		onConfigMutated: func(updated *config.Config) {
			reloaded = updated
		},
	}
	h.SetCodexLiveStatusProvider(func() any {
		return map[string]any{
			"enabled":         h.cfg.Codex.LiveMediaRelay.Enabled,
			"active":          h.cfg.Codex.LiveMediaRelay.Enabled,
			"active_sessions": 2,
			"max_sessions":    h.cfg.Codex.LiveMediaRelay.EffectiveMaxSessions(),
		}
	})

	router := gin.New()
	router.GET("/codex-live-media-relay", h.GetCodexLiveMediaRelay)
	router.PUT("/codex-live-media-relay", h.PutCodexLiveMediaRelay)

	// 1. Invalid UDP port range (< max-sessions * 2) must return 422.
	badBody := `{"live-media-relay":{"enabled":true,"max-sessions":16,"udp-port-min":40000,"udp-port-max":40010}}`
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, httptest.NewRequest(http.MethodPut, "/codex-live-media-relay", bytes.NewBufferString(badBody)))
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid PUT status = %d, want 422; body = %s", badRec.Code, badRec.Body.String())
	}

	// 2. Valid configuration persists to config.yaml, preserves HMAC key, and triggers hot-reload hook.
	goodBody := `{"live-media-relay":{"enabled":true,"max-sessions":16,"public-ip":"203.0.113.10","udp-port-min":40000,"udp-port-max":40063,"disable-private-remote-ips":true,"ice-servers":[{"urls":["stun:stun.cloudflare.com:3478"]}]}}`
	goodRec := httptest.NewRecorder()
	router.ServeHTTP(goodRec, httptest.NewRequest(http.MethodPut, "/codex-live-media-relay", bytes.NewBufferString(goodBody)))
	if goodRec.Code != http.StatusOK {
		t.Fatalf("valid PUT status = %d, want 200; body = %s", goodRec.Code, goodRec.Body.String())
	}
	if reloaded == nil || !reloaded.Codex.LiveMediaRelay.Enabled || reloaded.Codex.LiveMediaRelay.MaxSessions != 16 {
		t.Fatalf("expected hot-reload callback with updated config, got %+v", reloaded)
	}
	if cfg.Codex.LiveMediaRelay.ClientSecretHMACKey != "keep-this-hmac-secret" {
		t.Fatalf("HMAC key lost across PUT: %q", cfg.Codex.LiveMediaRelay.ClientSecretHMACKey)
	}

	var resp codexLiveMediaRelayResponse
	if err := json.Unmarshal(goodRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Persistent || !resp.LiveMediaRelay.Enabled || resp.LiveMediaRelay.PublicIP != "203.0.113.10" {
		t.Fatalf("unexpected response payload: %+v", resp)
	}

	reloadedFromDisk, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig from persisted file: %v", err)
	}
	if !reloadedFromDisk.Codex.LiveMediaRelay.Enabled || reloadedFromDisk.Codex.LiveMediaRelay.UDPPortMax != 40063 {
		t.Fatalf("persisted config mismatch: %+v", reloadedFromDisk.Codex.LiveMediaRelay)
	}
}
