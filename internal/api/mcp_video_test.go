package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func callMCP(t *testing.T, s *Server, body string) gjson.Result {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/mcp/video", s.mcpVideoHandler())
	req := httptest.NewRequest(http.MethodPost, "/mcp/video", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	raw := strings.TrimSpace(rec.Body.String())
	raw = strings.TrimPrefix(raw, "event: message\n")
	raw = strings.TrimPrefix(raw, "data: ")
	return gjson.Parse(raw)
}

func TestMCPVideoListsGenerationTools(t *testing.T) {
	s := &Server{}
	result := callMCP(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	names := make([]string, 0, 2)
	for _, tool := range result.Get("result.tools").Array() {
		names = append(names, tool.Get("name").String())
	}
	if strings.Join(names, ",") != "generate_video,video_status" {
		t.Fatalf("tools = %v, want generate_video and video_status", names)
	}
	schema := result.Get("result.tools.0.inputSchema.properties")
	for _, field := range []string{"prompt", "model", "duration", "aspect_ratio", "resolution", "image_url"} {
		if !schema.Get(field).Exists() {
			t.Fatalf("generate_video is missing %q: %s", field, schema.Raw)
		}
	}
}

func TestMCPVideoInitialize(t *testing.T) {
	s := &Server{}
	result := callMCP(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if got := result.Get("result.serverInfo.name").String(); got != "clirelay-video" {
		t.Fatalf("serverInfo.name = %q", got)
	}
}

func TestMCPVideoRejectsBadToolCalls(t *testing.T) {
	s := &Server{}
	cases := []struct{ body, want string }{
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","arguments":{}}}`, "unknown tool"},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"generate_video","arguments":{}}}`, "prompt is required"},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"generate_video","arguments":{"prompt":"x","duration":-1}}}`, "duration must be a positive number"},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"video_status","arguments":{}}}`, "request_id is required"},
		{`{"jsonrpc":"2.0","id":1,"method":"nope"}`, "is not supported"},
	}
	for _, tc := range cases {
		result := callMCP(t, s, tc.body)
		text := result.Get("result.content.0.text").String()
		if text == "" {
			text = result.Get("error.message").String()
		}
		if !strings.Contains(text, tc.want) {
			t.Fatalf("body %s answered %q, want it to mention %q", tc.body, text, tc.want)
		}
	}
}
