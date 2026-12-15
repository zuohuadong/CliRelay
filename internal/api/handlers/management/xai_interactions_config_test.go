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

func TestXAIAndInteractionsProviderKeysCRUD(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("port: 8315\n"), 0o600); err != nil {
		t.Fatalf("write initial config.yaml: %v", err)
	}
	cfg := &config.Config{AuthDir: filepath.Join(tmpDir, "auth")}
	h := NewHandler(cfg, cfgPath, nil)
	keys := h.ProviderKeys()

	// 1. PUT /v0/management/xai-api-key ( verifies AlphaSearch cleared & default BaseURL populated )
	putXAI := `[{"api-key":"xai-test-key-123456","name":"Grok Team","alpha-search":true,"models":[{"name":"grok-4.7","alias":"grok-latest"}]}]`
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/v0/management/xai-api-key", bytes.NewBufferString(putXAI))
	keys.PutXAIKeys(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("PutXAIKeys status = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v0/management/xai-api-key", nil)
	keys.GetXAIKeys(c)
	var xaiResp struct {
		Items []config.XAIKey `json:"xai-api-key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &xaiResp); err != nil {
		t.Fatalf("decode GetXAIKeys: %v", err)
	}
	if len(xaiResp.Items) != 1 || xaiResp.Items[0].BaseURL != config.DefaultXAIBaseURL || xaiResp.Items[0].AlphaSearch {
		t.Fatalf("unexpected XAIKey state: %+v", xaiResp.Items)
	}

	// 2. PUT & PATCH & DELETE /v0/management/interactions-api-key
	putInteractions := `[{"api-key":"AIzaSyInteractionsKey001","name":"Google Interactions","models":[{"name":"gemini-3-pro","alias":"g3-interactions"}]}]`
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/v0/management/interactions-api-key", bytes.NewBufferString(putInteractions))
	keys.PutInteractionsKeys(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("PutInteractionsKeys status = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPatch, "/v0/management/interactions-api-key", bytes.NewBufferString(`{"index":0,"value":{"prefix":"inter"}}`))
	c.Request.Header.Set("Content-Type", "application/json")
	keys.PatchInteractionsKey(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("PatchInteractionsKey status = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v0/management/interactions-api-key", nil)
	keys.GetInteractionsKeys(c)
	var interResp struct {
		Items []config.GeminiKey `json:"interactions-api-key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &interResp); err != nil {
		t.Fatalf("decode GetInteractionsKeys: %v", err)
	}
	if len(interResp.Items) != 1 || interResp.Items[0].Prefix != "inter" {
		t.Fatalf("unexpected InteractionsKey state: %+v", interResp.Items)
	}

	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodDelete, "/v0/management/interactions-api-key?name=Google+Interactions", nil)
	keys.DeleteInteractionsKey(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("DeleteInteractionsKey status = %d, body = %s", rec.Code, rec.Body.String())
	}
}
