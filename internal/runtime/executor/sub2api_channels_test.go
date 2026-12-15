package executor

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)


func jsonHTTPResponse(status int, body string, headers map[string]string) *http.Response {
	hdr := make(http.Header)
	hdr.Set("Content-Type", "application/json")
	for k, v := range headers {
		hdr.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestZhipuExecutorMultiProtocolDeveloperRoleAndLowEffortAnd429Cooldown(t *testing.T) {
	cfg := &config.Config{}
	exec := NewZhipuExecutor(cfg)

	var seenURL string
	var seenBody []byte
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seenURL = r.URL.String()
		seenBody, _ = io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/v1/messages") {
			return jsonHTTPResponse(http.StatusOK, `{"id":"msg_zhipu","type":"message","role":"assistant","model":"glm-5.4","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":4}}`, nil), nil
		}
		if strings.HasSuffix(r.URL.Path, "/responses") {
			return jsonHTTPResponse(http.StatusOK, `{"id":"resp_zhipu","object":"response","status":"completed","model":"glm-5.4","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":3,"total_tokens":13}}`, nil), nil
		}
		return jsonHTTPResponse(http.StatusOK, `{"id":"chatcmpl_zhipu","object":"chat.completion","created":1,"model":"glm-5.3-flash","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}`, nil), nil
	}))

	auth := &cliproxyauth.Auth{
		ID:       "zhipu-test-1",
		Provider: "zhipu",
		Attributes: map[string]string{
			"api_key":      "zhipu-secret",
			"base_url":     config.DefaultZhipuBaseURL,
			"api_protocol": "adaptive",
		},
	}

	// 1. OpenAI Chat Completions: developer -> system AND glm-5.3-flash low effort preserved
	_, err := exec.Execute(ctx, auth, cliproxyexecutor.Request{
		Model:   "glm-5.3-flash(low)",
		Payload: []byte(`{"model":"glm-5.3-flash","reasoning_effort":"low","messages":[{"role":"developer","content":"be terse"},{"role":"user","content":"ping"}]}`),
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatalf("zhipu chat execute: %v", err)
	}
	if seenURL != config.DefaultZhipuBaseURL+"/chat/completions" {
		t.Fatalf("zhipu chat url = %q, want %q", seenURL, config.DefaultZhipuBaseURL+"/chat/completions")
	}
	if gotRole := gjson.GetBytes(seenBody, "messages.0.role").String(); gotRole != "system" {
		t.Fatalf("zhipu developer role was not rewritten to system: %s", string(seenBody))
	}
	if gotEffort := gjson.GetBytes(seenBody, "reasoning_effort").String(); gotEffort != "low" {
		t.Fatalf("glm-5.3-flash reasoning_effort = %q, want low preserved; body=%s", gotEffort, string(seenBody))
	}

	// 2. Adaptive OpenAI Responses -> DefaultZhipuResponsesBaseURL + "/responses"
	_, err = exec.Execute(ctx, auth, cliproxyexecutor.Request{
		Model:   "glm-5.4",
		Payload: []byte(`{"model":"glm-5.4","input":"hello responses"}`),
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse})
	if err != nil {
		t.Fatalf("zhipu responses execute: %v", err)
	}
	if seenURL != config.DefaultZhipuResponsesBaseURL+"/responses" {
		t.Fatalf("zhipu responses url = %q, want %q", seenURL, config.DefaultZhipuResponsesBaseURL+"/responses")
	}

	// 3. Adaptive Anthropic Messages -> DefaultZhipuAnthropicBaseURL + "/v1/messages"
	_, err = exec.Execute(ctx, auth, cliproxyexecutor.Request{
		Model:   "glm-5.4",
		Payload: []byte(`{"model":"glm-5.4","max_tokens":64,"messages":[{"role":"user","content":"hello claude"}]}`),
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude})
	if err != nil {
		t.Fatalf("zhipu anthropic execute: %v", err)
	}
	if gotBase := strings.Split(seenURL, "?")[0]; gotBase != config.DefaultZhipuAnthropicBaseURL+"/v1/messages" {
		t.Fatalf("zhipu anthropic url = %q, want %q", gotBase, config.DefaultZhipuAnthropicBaseURL+"/v1/messages")
	}

	// 4. Zhipu HTTP 429 overload without Retry-After stamps short 3-second cooldown
	ctx429 := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusTooManyRequests, `{"error":{"code":"1302","message":"并发数过高，请稍后再试"}}`, nil), nil
	}))
	_, err = exec.Execute(ctx429, auth, cliproxyexecutor.Request{
		Model:   "glm-5.4",
		Payload: []byte(`{"model":"glm-5.4","messages":[{"role":"user","content":"hi"}]}`),
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err == nil {
		t.Fatal("expected 429 error from zhipu")
	}
	se, ok := err.(statusErr)
	if !ok || se.Headers().Get("Retry-After") != "3" {
		t.Fatalf("expected Zhipu 429 short Retry-After=3 header, got err=%T headers=%v", err, se.Headers())
	}
}

func TestDeepSeekAndOpenCodeGoDeveloperRoleAndToolReasoningContinuity(t *testing.T) {
	cfg := &config.Config{}
	dsExec := NewDeepSeekExecutor(cfg)

	var seenBody []byte
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seenBody, _ = io.ReadAll(r.Body)
		return jsonHTTPResponse(http.StatusOK, `{"id":"chatcmpl_ds","object":"chat.completion","created":1,"model":"deepseek-reasoner","choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"step-1","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":15,"completion_tokens":5,"total_tokens":20}}`, nil), nil
	}))

	auth := &cliproxyauth.Auth{
		ID:       "deepseek-1",
		Provider: "deepseek",
		Attributes: map[string]string{
			"api_key":  "ds-key",
			"base_url": config.DefaultDeepSeekBaseURL,
		},
	}

	payload := []byte(`{
		"model":"deepseek-reasoner",
		"messages":[
			{"role":"developer","content":"strict instructions"},
			{"role":"user","content":"call tool"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"ls","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"file.txt"}
		]
	}`)
	_, err := dsExec.Execute(ctx, auth, cliproxyexecutor.Request{
		Model:   "deepseek-reasoner",
		Payload: payload,
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatalf("deepseek execute: %v", err)
	}
	if got := gjson.GetBytes(seenBody, "messages.0.role").String(); got != "system" {
		t.Fatalf("deepseek developer role not rewritten to system: %s", string(seenBody))
	}
	if !gjson.GetBytes(seenBody, "messages.2.reasoning_content").Exists() {
		t.Fatalf("deepseek assistant tool_call turn missing backfilled reasoning_content: %s", string(seenBody))
	}

	// OpenCode Go serving deepseek-v4-pro must also normalize developer -> system (#8375)
	ocNormalized := normalizeStrictChatDeveloperRoles(
		[]byte(`{"model":"deepseek-v4-pro","messages":[{"role":"developer","content":"sys"},{"role":"user","content":"hi"}]}`),
		openCodeGoProvider,
		"deepseek-v4-pro",
	)
	if got := gjson.GetBytes(ocNormalized, "messages.0.role").String(); got != "system" {
		t.Fatalf("opencode-go deepseek developer role = %q, want system", got)
	}
}

func TestMiniMaxExecutorPreservesM4MaxEffortAndAnthropicProtocol(t *testing.T) {
	cfg := &config.Config{}
	mmExec := NewMiniMaxExecutor("minimax", cfg)

	var seenURL string
	var seenBody []byte
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seenURL = r.URL.String()
		seenBody, _ = io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/v1/messages") {
			return jsonHTTPResponse(http.StatusOK, `{"id":"msg_mm","type":"message","role":"assistant","model":"MiniMax-M4","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`, nil), nil
		}
		return jsonHTTPResponse(http.StatusOK, `{"id":"chatcmpl_mm","object":"chat.completion","created":1,"model":"MiniMax-M4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`, nil), nil
	}))

	auth := &cliproxyauth.Auth{
		ID:       "mm-1",
		Provider: "minimax",
		Attributes: map[string]string{
			"api_key":      "mm-key",
			"base_url":     config.DefaultMiniMaxBaseURL,
			"api_protocol": "adaptive",
		},
	}

	_, err := mmExec.Execute(ctx, auth, cliproxyexecutor.Request{
		Model:   "MiniMax-M4",
		Payload: []byte(`{"model":"MiniMax-M4","reasoning_effort":"max","messages":[{"role":"developer","content":"sys"},{"role":"user","content":"hi"}]}`),
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatalf("minimax chat execute: %v", err)
	}
	if got := gjson.GetBytes(seenBody, "reasoning_effort").String(); got != "max" {
		t.Fatalf("MiniMax-M4 reasoning_effort = %q, want max", got)
	}
	if got := gjson.GetBytes(seenBody, "messages.0.role").String(); got != "system" {
		t.Fatalf("MiniMax developer role = %q, want system", got)
	}

	// Adaptive Claude format routes to /anthropic/v1/messages
	_, err = mmExec.Execute(ctx, auth, cliproxyexecutor.Request{
		Model:   "MiniMax-M4",
		Payload: []byte(`{"model":"MiniMax-M4","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`),
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude})
	if err != nil {
		t.Fatalf("minimax anthropic execute: %v", err)
	}
	if gotBase := strings.Split(seenURL, "?")[0]; !strings.HasSuffix(gotBase, "/anthropic/v1/messages") {
		t.Fatalf("minimax anthropic url = %q, want */anthropic/v1/messages", seenURL)
	}
}

func TestTypeSafeExecutorValidationModelMappingFailoverAndNonSystemOne404(t *testing.T) {
	cfg := &config.Config{
		TypeSafeKey: []config.TypeSafeKey{
			{
				ID:     "ts-id-1",
				APIKey: "ts-key-1",
				Models: []config.Sub2APIModel{{Name: "jev-enterprise-2026", Alias: "jev-latest"}},
			},
			{
				ID:     "ts-id-2",
				APIKey: "ts-key-2",
			},
		},
	}
	tsExec := NewTypeSafeExecutor(cfg)

	// 1. Non-SystemOne calls return HTTP 404
	auth1 := &cliproxyauth.Auth{
		ID:       "ts-auth-1",
		Provider: "typesafe",
		Status:   cliproxyauth.StatusActive,
		Attributes: map[string]string{
			"provider_key_id": "ts-id-1",
			"api_key":         "ts-key-1",
			"base_url":        config.DefaultTypeSafeBaseURL,
		},
	}
	for _, alt := range []string{"", "responses/compact"} {
		_, err := tsExec.Execute(context.Background(), auth1, cliproxyexecutor.Request{Model: "jev-latest"}, cliproxyexecutor.Options{Alt: alt})
		se, ok := err.(statusErr)
		if !ok || se.StatusCode() != http.StatusNotFound {
			t.Fatalf("alt=%q: expected 404 statusErr, got %v", alt, err)
		}
	}
	if _, err := tsExec.CountTokens(context.Background(), auth1, cliproxyexecutor.Request{Model: "jev-latest"}, cliproxyexecutor.Options{}); err == nil {
		t.Fatal("CountTokens on TypeSafeExecutor must return 404")
	}

	// 2. Wire validation & integer-keyed score criteria normalization
	normalized, err := ValidateAndNormalizeSystemOnePayload([]byte(`{
		"state": "applicant profile",
		"questions": {
			"q_noul": {"type": "noul", "instructions": null, "criteria": {"true": "pass", "false": ["fail"]}},
			"q_choice": {"type": "choice", "criteria": {"approve": {"score": 1}, "reject": "no"}},
			"q_score": {"type": "score", "criteria": {"2": "excellent", "0": "poor", "1": "fair"}}
		}
	}`), "jev-enterprise-2026")
	if err != nil {
		t.Fatalf("ValidateAndNormalizeSystemOnePayload valid: %v", err)
	}
	if gotModel := gjson.GetBytes(normalized, "model").String(); gotModel != "jev-enterprise-2026" {
		t.Fatalf("normalized model = %q, want jev-enterprise-2026", gotModel)
	}
	scoreArr := gjson.GetBytes(normalized, "questions.q_score.criteria").Array()
	if len(scoreArr) != 3 || scoreArr[0].String() != "poor" || scoreArr[1].String() != "fair" || scoreArr[2].String() != "excellent" {
		t.Fatalf("score criteria not normalized in integer order: %s", string(normalized))
	}

	// Invalid schemas rejected
	for _, invalid := range []string{
		`{"questions":{"q":{"type":"noul"}}}`,
		`{"state":"ok","questions":{}}`,
		`{"state":"ok","questions":{"q":{"type":"unknown"}}}`,
		`{"state":"ok","questions":{"q":{"type":"choice","criteria":{}}}}`,
		`{"state":"ok","questions":{"q":{"type":"score","criteria":{"bad":"key"}}}}`,
	} {
		if _, err := ValidateAndNormalizeSystemOnePayload([]byte(invalid), ""); err == nil {
			t.Fatalf("expected validation failure for %s", invalid)
		}
	}

	// 3. Failover policy through AuthManager:
	// - 422 does NOT retry second account and does NOT cool account 1
	// - 529 DOES fail over from account 1 to account 2
	auth2 := &cliproxyauth.Auth{
		ID:       "ts-auth-2",
		Provider: "typesafe",
		Status:   cliproxyauth.StatusActive,
		Attributes: map[string]string{
			"provider_key_id": "ts-id-2",
			"api_key":         "ts-key-2",
			"base_url":        config.DefaultTypeSafeBaseURL,
		},
	}
	mgr := cliproxyauth.NewManager(nil, &cliproxyauth.FillFirstSelector{}, nil)
	mgr.RegisterExecutor(tsExec)
	_, _ = mgr.Register(context.Background(), auth1)
	_, _ = mgr.Register(context.Background(), auth2)
	registry.GetGlobalRegistry().RegisterClient(auth1.ID, "typesafe", registry.GetTypeSafeModels())
	registry.GetGlobalRegistry().RegisterClient(auth2.ID, "typesafe", registry.GetTypeSafeModels())
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth1.ID)
		registry.GetGlobalRegistry().UnregisterClient(auth2.ID)
	})

	validReq := cliproxyexecutor.Request{
		Model:   "jev-latest",
		Payload: []byte(`{"model":"jev-latest","state":"hello","questions":{"q1":{"type":"noul"}}}`),
	}

	var calls422 atomic.Int32
	ctx422 := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls422.Add(1)
		return jsonHTTPResponse(http.StatusUnprocessableEntity, `{"detail":"unprocessable question"}`, nil), nil
	}))
	_, err = mgr.Execute(ctx422, []string{"typesafe"}, validReq, cliproxyexecutor.Options{Alt: TypeSafeSystemOneAlt})
	if err == nil || calls422.Load() != 1 {
		t.Fatalf("422 calls = %d (want 1, no failover), err = %v", calls422.Load(), err)
	}
	if stored1, ok := mgr.GetByID(auth1.ID); !ok || stored1.Unavailable || (stored1.ModelStates["jev-latest"] != nil && !stored1.ModelStates["jev-latest"].NextRetryAfter.IsZero()) {
		t.Fatalf("422 must not mark TypeSafe account unschedulable/cooling: %+v", stored1.ModelStates["jev-latest"])
	}

	var calls529 atomic.Int32
	seenByAuth := make(map[string]string, 2)
	ctxFailover := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := calls529.Add(1)
		bodyBytes, _ := io.ReadAll(r.Body)
		seenByAuth[r.Header.Get("Authorization")] = gjson.GetBytes(bodyBytes, "model").String()
		if n == 1 {
			return jsonHTTPResponse(529, `{"error":"overloaded"}`, nil), nil
		}
		return jsonHTTPResponse(http.StatusOK, `{"answers":{"q1":true},"usage":{"input_tokens":1000,"output_tokens":0}}`, nil), nil
	}))
	resp, err := mgr.Execute(ctxFailover, []string{"typesafe"}, validReq, cliproxyexecutor.Options{Alt: TypeSafeSystemOneAlt})
	if err != nil {
		t.Fatalf("529 failover failed: %v", err)
	}
	if calls529.Load() != 2 {
		t.Fatalf("529 calls = %d, want 2 (failover across both accounts)", calls529.Load())
	}
	if seenByAuth["Bearer ts-key-1"] != "jev-enterprise-2026" || seenByAuth["Bearer ts-key-2"] != "jev-latest" {
		t.Fatalf("unexpected per-account model mapping: %+v", seenByAuth)
	}
	if !gjson.GetBytes(resp.Payload, "answers.q1").Bool() {
		t.Fatalf("unexpected systemone response: %s", string(resp.Payload))
	}
}
