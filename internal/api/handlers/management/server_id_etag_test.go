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
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

func TestServerIDPersistenceAndEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("port: 8315\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	h1 := NewHandler(&config.Config{AuthDir: tmpDir}, cfgPath, nil)
	defer h1.Close()
	id1 := h1.serverID()
	if _, err := uuid.Parse(id1); err != nil {
		t.Fatalf("serverID %q is not a valid UUID: %v", id1, err)
	}

	h2 := NewHandler(&config.Config{AuthDir: tmpDir}, cfgPath, nil)
	defer h2.Close()
	if id2 := h2.serverID(); id2 != id1 {
		t.Fatalf("persisted serverID changed across restart: %q != %q", id2, id1)
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v8/management/server/server-id", nil)
	h1.GetServerID(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("GetServerID status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode GetServerID: %v", err)
	}
	if payload["server-id"] != id1 || payload["server_id"] != id1 {
		t.Fatalf("unexpected GetServerID payload: %+v, want %q", payload, id1)
	}
}

func TestServerIDHeaderOnlyOnAuthenticatedResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	h := NewHandler(&config.Config{AuthDir: tmpDir}, filepath.Join(tmpDir, "config.yaml"), nil)
	defer h.Close()
	h.SetLocalPassword("local-pass-123")

	engine := gin.New()
	mgmt := engine.Group("/v8/management")
	mgmt.Use(h.Middleware())
	mgmt.GET("/server/server-id", h.GetServerID)

	unauthReq := httptest.NewRequest(http.MethodGet, "/v8/management/server/server-id", nil)
	unauthReq.RemoteAddr = "127.0.0.1:54321"
	unauthRec := httptest.NewRecorder()
	engine.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthRec.Code)
	}
	if got := unauthRec.Header().Get("X-CPA-SERVER-ID"); got != "" {
		t.Fatalf("unauthenticated response leaked X-CPA-SERVER-ID = %q", got)
	}

	authReq := httptest.NewRequest(http.MethodGet, "/v8/management/server/server-id", nil)
	authReq.RemoteAddr = "127.0.0.1:54321"
	authReq.Header.Set("Authorization", "Bearer local-pass-123")
	authRec := httptest.NewRecorder()
	engine.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d body=%s", authRec.Code, authRec.Body.String())
	}
	if got := authRec.Header().Get("X-CPA-SERVER-ID"); got == "" || got != h.serverID() {
		t.Fatalf("X-CPA-SERVER-ID = %q, want %q", got, h.serverID())
	}
}

func TestConfigYAMLStrongETagAndIfMatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	initialYAML := "port: 8315\ndebug: false\n"
	if err := os.WriteFile(cfgPath, []byte(initialYAML), 0o600); err != nil {
		t.Fatalf("write initial config: %v", err)
	}

	h := NewHandler(&config.Config{Port: 8315}, cfgPath, nil)
	defer h.Close()

	getRec := httptest.NewRecorder()
	getCtx, _ := gin.CreateTestContext(getRec)
	getCtx.Request = httptest.NewRequest(http.MethodGet, "/v0/management/config.yaml", nil)
	h.GetConfigYAML(getCtx)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GetConfigYAML status = %d", getRec.Code)
	}
	etag1 := getRec.Header().Get("ETag")
	if etag1 == "" || etag1[0] != '"' {
		t.Fatalf("expected strong ETag, got %q", etag1)
	}

	notModRec := httptest.NewRecorder()
	notModCtx, _ := gin.CreateTestContext(notModRec)
	notModReq := httptest.NewRequest(http.MethodGet, "/v0/management/config.yaml", nil)
	notModReq.Header.Set("If-None-Match", etag1)
	notModCtx.Request = notModReq
	h.GetConfigYAML(notModCtx)
	if notModRec.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d, want 304", notModRec.Code)
	}

	staleRec := httptest.NewRecorder()
	staleCtx, _ := gin.CreateTestContext(staleRec)
	staleReq := httptest.NewRequest(http.MethodPut, "/v0/management/config.yaml", bytes.NewBufferString("port: 8316\n"))
	staleReq.Header.Set("If-Match", `"0000000000000000000000000000000000000000000000000000000000000000"`)
	staleCtx.Request = staleReq
	h.PutConfigYAML(staleCtx)
	if staleRec.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match status = %d body=%s, want 412", staleRec.Code, staleRec.Body.String())
	}
	if staleRec.Header().Get("ETag") != etag1 {
		t.Fatalf("412 response ETag = %q, want %q", staleRec.Header().Get("ETag"), etag1)
	}

	okRec := httptest.NewRecorder()
	okCtx, _ := gin.CreateTestContext(okRec)
	okReq := httptest.NewRequest(http.MethodPut, "/v0/management/config.yaml", bytes.NewBufferString("port: 8316\n"))
	okReq.Header.Set("If-Match", etag1)
	okCtx.Request = okReq
	h.PutConfigYAML(okCtx)
	if okRec.Code != http.StatusOK {
		t.Fatalf("matching If-Match status = %d body=%s, want 200", okRec.Code, okRec.Body.String())
	}
	etag2 := okRec.Header().Get("ETag")
	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("expected new ETag after write, got %q (prev %q)", etag2, etag1)
	}
}
