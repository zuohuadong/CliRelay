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

func TestSub2APIProviderKeysCRUD(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("port: 8315\n"), 0o600); err != nil {
		t.Fatalf("write initial config.yaml: %v", err)
	}
	cfg := &config.Config{AuthDir: filepath.Join(tmpDir, "auth")}
	h := NewHandler(cfg, cfgPath, nil)
	keys := h.ProviderKeys()

	call := func(method, target, body string, fn func(*gin.Context)) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(method, target, bytes.NewBufferString(body))
		if body != "" {
			c.Request.Header.Set("Content-Type", "application/json")
		}
		fn(c)
		return rec
	}

	// 1. Zhipu GLM
	if rec := call(http.MethodPut, "/v0/management/zhipu-api-key", `[{"api-key":"zp-key-1","name":"Zhipu Coding","api-protocol":"chat_completions"}]`, keys.PutZhipuKeys); rec.Code != http.StatusOK {
		t.Fatalf("PutZhipuKeys = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPatch, "/v0/management/zhipu-api-key", `{"index":0,"value":{"api-protocol":"anthropic","prefix":"zp"}}`, keys.PatchZhipuKey); rec.Code != http.StatusOK {
		t.Fatalf("PatchZhipuKey = %d: %s", rec.Code, rec.Body.String())
	}
	rec := call(http.MethodGet, "/v0/management/zhipu-api-key", "", keys.GetZhipuKeys)
	var zpResp struct {
		Items []config.ZhipuKey `json:"zhipu-api-key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &zpResp); err != nil || len(zpResp.Items) != 1 || zpResp.Items[0].BaseURL != config.DefaultZhipuBaseURL || zpResp.Items[0].APIProtocol != "anthropic" || zpResp.Items[0].Prefix != "zp" {
		t.Fatalf("GetZhipuKeys err=%v items=%+v", err, zpResp.Items)
	}
	if rec := call(http.MethodDelete, "/v0/management/zhipu-api-key?index=0", "", keys.DeleteZhipuKey); rec.Code != http.StatusOK {
		t.Fatalf("DeleteZhipuKey = %d: %s", rec.Code, rec.Body.String())
	}

	// 2. DeepSeek
	if rec := call(http.MethodPut, "/v0/management/deepseek-api-key", `[{"api-key":"ds-key-1","name":"DeepSeek Main"}]`, keys.PutDeepSeekKeys); rec.Code != http.StatusOK {
		t.Fatalf("PutDeepSeekKeys = %d: %s", rec.Code, rec.Body.String())
	}
	rec = call(http.MethodGet, "/v0/management/deepseek-api-key", "", keys.GetDeepSeekKeys)
	var dsResp struct {
		Items []config.DeepSeekKey `json:"deepseek-api-key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dsResp); err != nil || len(dsResp.Items) != 1 || dsResp.Items[0].BaseURL != config.DefaultDeepSeekBaseURL || dsResp.Items[0].APIProtocol != "adaptive" {
		t.Fatalf("GetDeepSeekKeys err=%v items=%+v", err, dsResp.Items)
	}
	if rec := call(http.MethodDelete, "/v0/management/deepseek-api-key?name=DeepSeek+Main", "", keys.DeleteDeepSeekKey); rec.Code != http.StatusOK {
		t.Fatalf("DeleteDeepSeekKey = %d: %s", rec.Code, rec.Body.String())
	}

	// 3. MiniMax
	if rec := call(http.MethodPut, "/v0/management/minimax-api-key", `[{"api-key":"mm-key-1","name":"MiniMax Global"}]`, keys.PutMiniMaxKeys); rec.Code != http.StatusOK {
		t.Fatalf("PutMiniMaxKeys = %d: %s", rec.Code, rec.Body.String())
	}
	rec = call(http.MethodGet, "/v0/management/minimax-api-key", "", keys.GetMiniMaxKeys)
	var mmResp struct {
		Items []config.MiniMaxKey `json:"minimax-api-key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &mmResp); err != nil || len(mmResp.Items) != 1 || mmResp.Items[0].BaseURL != config.DefaultMiniMaxBaseURL {
		t.Fatalf("GetMiniMaxKeys err=%v items=%+v", err, mmResp.Items)
	}
	if rec := call(http.MethodDelete, "/v0/management/minimax-api-key?api-key=mm-key-1", "", keys.DeleteMiniMaxKey); rec.Code != http.StatusOK {
		t.Fatalf("DeleteMiniMaxKey = %d: %s", rec.Code, rec.Body.String())
	}

	// 4. TypeSafe / Jev
	if rec := call(http.MethodPut, "/v0/management/typesafe-api-key", `[{"api-key":"ts-key-1","name":"TypeSafe Prod","models":[{"name":"jev-prod","alias":"jev-latest"}]}]`, keys.PutTypeSafeKeys); rec.Code != http.StatusOK {
		t.Fatalf("PutTypeSafeKeys = %d: %s", rec.Code, rec.Body.String())
	}
	rec = call(http.MethodGet, "/v0/management/typesafe-api-key", "", keys.GetTypeSafeKeys)
	var tsResp struct {
		Items []config.TypeSafeKey `json:"typesafe-api-key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tsResp); err != nil || len(tsResp.Items) != 1 || tsResp.Items[0].BaseURL != config.DefaultTypeSafeBaseURL || len(tsResp.Items[0].Models) != 1 {
		t.Fatalf("GetTypeSafeKeys err=%v items=%+v", err, tsResp.Items)
	}
	if rec := call(http.MethodDelete, "/v0/management/typesafe-api-key?index=0", "", keys.DeleteTypeSafeKey); rec.Code != http.StatusOK {
		t.Fatalf("DeleteTypeSafeKey = %d: %s", rec.Code, rec.Body.String())
	}
}
