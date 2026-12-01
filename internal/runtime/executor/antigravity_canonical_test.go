package executor

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/tidwall/gjson"
)

func TestCanonicalizeAntigravityGenerationConfig(t *testing.T) {
	payload := []byte(`{"request":{"generation_config":{"max_output_tokens":1200,"thinking_config":{"thinking_budget":2048,"include_thoughts":true}},"generationConfig":{"temperature":0.2}}}`)

	got := canonicalizeAntigravityGenerationConfig(payload)

	if gjson.GetBytes(got, "request.generation_config").Exists() {
		t.Fatalf("snake_case generation_config survived: %s", got)
	}
	if v := gjson.GetBytes(got, "request.generationConfig.maxOutputTokens").Int(); v != 1200 {
		t.Fatalf("maxOutputTokens = %d, want 1200: %s", v, got)
	}
	if v := gjson.GetBytes(got, "request.generationConfig.thinkingConfig.thinkingBudget").Int(); v != 2048 {
		t.Fatalf("thinkingBudget = %d, want 2048: %s", v, got)
	}
	if !gjson.GetBytes(got, "request.generationConfig.thinkingConfig.includeThoughts").Bool() {
		t.Fatalf("includeThoughts was lost: %s", got)
	}
	if v := gjson.GetBytes(got, "request.generationConfig.temperature").Float(); v != 0.2 {
		t.Fatalf("existing generationConfig field was lost: %s", got)
	}
}

func TestCanonicalizeAntigravityGenerationConfigCamelFieldWins(t *testing.T) {
	payload := []byte(`{"request":{"generation_config":{"max_output_tokens":999},"generationConfig":{"maxOutputTokens":1200}}}`)

	got := canonicalizeAntigravityGenerationConfig(payload)
	if v := gjson.GetBytes(got, "request.generationConfig.maxOutputTokens").Int(); v != 1200 {
		t.Fatalf("maxOutputTokens = %d, want the existing camelCase 1200", v)
	}
	if gjson.GetBytes(got, "request.generationConfig.max_output_tokens").Exists() {
		t.Fatalf("snake_case alias survived: %s", got)
	}
}

func TestCanonicalizeAntigravityToolConfig(t *testing.T) {
	payload := []byte(`{"request":{"tool_config":{"function_calling_config":{"mode":"AUTO","allowed_function_names":["lookup"]}}}}`)

	got := canonicalizeAntigravityToolConfig(payload)

	if gjson.GetBytes(got, "request.tool_config").Exists() {
		t.Fatalf("snake_case tool_config survived: %s", got)
	}
	if mode := gjson.GetBytes(got, "request.toolConfig.functionCallingConfig.mode").String(); mode != "AUTO" {
		t.Fatalf("mode = %q: %s", mode, got)
	}
	if names := gjson.GetBytes(got, "request.toolConfig.functionCallingConfig.allowedFunctionNames").Array(); len(names) != 1 || names[0].String() != "lookup" {
		t.Fatalf("allowedFunctionNames = %v: %s", names, got)
	}
}

func TestClampAntigravityOutputTokensHandlesSnakeCaseAlias(t *testing.T) {
	payload := `{"request":{"generation_config":{"max_output_tokens":70000,"thinking_config":{"thinking_budget":65000}}}}`

	got := clampAntigravityOutputTokens(payload, "claude-opus-4-6-thinking")

	if v := gjson.Get(got, "request.generationConfig.maxOutputTokens").Int(); v != antigravityClaudeMaxOutputTokens {
		t.Fatalf("maxOutputTokens = %d, want %d: %s", v, antigravityClaudeMaxOutputTokens, got)
	}
	if gjson.Get(got, "request.generation_config").Exists() {
		t.Fatalf("snake_case generation_config survived: %s", got)
	}
	budget := gjson.Get(got, "request.generationConfig.thinkingConfig.thinkingBudget").Int()
	if budget >= antigravityClaudeMaxOutputTokens {
		t.Fatalf("thinkingBudget %d must stay below the output cap: %s", budget, got)
	}
}

func TestClampAntigravityOutputTokensDropsBudgetBelowMinimum(t *testing.T) {
	payload := `{"request":{"generationConfig":{"maxOutputTokens":8192,"thinkingConfig":{"thinkingBudget":64}}}}`

	got := clampAntigravityOutputTokens(payload, "claude-opus-4-6-thinking")

	if gjson.Get(got, "request.generationConfig.thinkingConfig").Exists() {
		t.Fatalf("a sub-minimum thinking budget must remove thinkingConfig: %s", got)
	}
	if v := gjson.Get(got, "request.generationConfig.maxOutputTokens").Int(); v != 8192 {
		t.Fatalf("maxOutputTokens = %d, want the caller's 8192", v)
	}
}

func TestDropAntigravityTrailingThoughtOnlyTurns(t *testing.T) {
	payload := []byte(`{"request":{"contents":[` +
		`{"role":"user","parts":[{"text":"hello"}]},` +
		`{"role":"model","parts":[{"text":"thinking","thought":true,"thoughtSignature":"` + realSignature + `"}]}` +
		`]}}`)

	got := dropAntigravityTrailingThoughtOnlyTurns(payload)
	if n := gjson.GetBytes(got, "request.contents.#").Int(); n != 1 {
		t.Fatalf("contents = %d, want the thought-only trailing turn dropped: %s", n, got)
	}
	if text := gjson.GetBytes(got, "request.contents.0.parts.0.text").String(); text != "hello" {
		t.Fatalf("the user turn was lost: %s", got)
	}
}

func TestAntigravitySessionIDScopedPerCredential(t *testing.T) {
	payload := []byte(`{"sessionId":"client-session","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)

	a := antigravitySessionIDForRequest(payload, 0, "auth-a")
	b := antigravitySessionIDForRequest(payload, 0, "auth-b")
	if a == b {
		t.Fatalf("different credentials share session id %q", a)
	}
	if again := antigravitySessionIDForRequest(payload, 0, "auth-a"); again != a {
		t.Fatalf("session id is not deterministic for one credential: %q vs %q", a, again)
	}
	for _, id := range []string{a, b} {
		parsed, err := strconv.ParseInt(id, 10, 64)
		if err != nil || strconv.FormatInt(parsed, 10) != id {
			t.Fatalf("session id %q is not canonical signed int64", id)
		}
	}
}

func TestAntigravityStableSessionIDScansAllUserParts(t *testing.T) {
	first := []byte(`{"request":{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"AAAA"}},{"text":"describe this"}]}]}}`)
	second := []byte(`{"request":{"contents":[{"role":"user","parts":[{"text":"describe this"}]}]}}`)

	if a, b := generateStableSessionIDForAuth(first, 0, "auth"), generateStableSessionIDForAuth(second, 0, "auth"); a != b {
		t.Fatalf("multimodal turn produced %q, text-only turn %q; want one stable id", a, b)
	}
}

func TestAntigravitySameAuthRetry429(t *testing.T) {
	rateLimited := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED"},{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"0.5s"}]}}`)
	wait, ok := antigravitySameAuthRetry429(http.StatusTooManyRequests, nil, rateLimited)
	if !ok || wait != 500*time.Millisecond {
		t.Fatalf("short RATE_LIMIT_EXCEEDED retry = (%v, %v), want 500ms, true", wait, ok)
	}

	quota := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED"},{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"0.5s"}]}}`)
	if _, ok := antigravitySameAuthRetry429(http.StatusTooManyRequests, nil, quota); ok {
		t.Fatal("quota exhaustion must not be retried on the same credential")
	}

	long := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED"},{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"10s"}]}}`)
	if _, ok := antigravitySameAuthRetry429(http.StatusTooManyRequests, nil, long); ok {
		t.Fatal("a long retry delay must fail over instead of waiting")
	}
}
