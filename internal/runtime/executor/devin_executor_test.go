package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
	"google.golang.org/protobuf/encoding/protowire"
)

// decodeDevinFields splits a protobuf message into field number -> raw values.
func decodeDevinFields(t *testing.T, payload []byte) map[protowire.Number][][]byte {
	t.Helper()
	out := make(map[protowire.Number][][]byte)
	pos := 0
	for pos < len(payload) {
		num, typ, n := protowire.ConsumeTag(payload[pos:])
		if n <= 0 {
			t.Fatalf("consume tag: %v", protowire.ParseError(n))
		}
		pos += n
		switch typ {
		case protowire.VarintType:
			_, vn := protowire.ConsumeVarint(payload[pos:])
			if vn <= 0 {
				t.Fatalf("consume varint: %v", protowire.ParseError(vn))
			}
			pos += vn
			out[num] = append(out[num], nil)
		case protowire.BytesType:
			value, bn := protowire.ConsumeBytes(payload[pos:])
			if bn <= 0 {
				t.Fatalf("consume bytes: %v", protowire.ParseError(bn))
			}
			pos += bn
			out[num] = append(out[num], append([]byte(nil), value...))
		default:
			skip := protowire.ConsumeFieldValue(num, typ, payload[pos:])
			if skip <= 0 {
				t.Fatalf("consume field: %v", protowire.ParseError(skip))
			}
			pos += skip
			out[num] = append(out[num], nil)
		}
	}
	return out
}

func TestDevinWireRequestCarriesPromptToolsAndModel(t *testing.T) {
	payload := buildDevinGetChatMessage(devinRequestParams{
		SessionToken:  "devin-session-token$abc",
		DeviceSeed:    "user-1",
		ClientVersion: "",
		ModelUID:      "swe-2-high",
		SystemPrompt:  "be useful",
		Prompts: []devinPrompt{
			{Source: 1, Content: "hello", Images: []devinImage{{Base64Data: "QUJD", MimeType: "image/png"}}},
			{Source: 2, Content: "hi", ToolCalls: []devinToolCall{{ID: "call-1", Name: "lookup", Arguments: `{"q":"x"}`}}},
			{Source: 4, Content: `{"ok":true}`, ToolCallID: "call-1"},
		},
		Tools:     []devinTool{{Name: "lookup", Description: "find", Parameters: []byte(`{"type":"object"}`)}},
		MaxTokens: 4096,
		SessionID: "11111111-1111-4111-8111-111111111111",
	})

	fields := decodeDevinFields(t, payload)

	metadata := decodeDevinFields(t, fields[1][0])
	if got := string(metadata[3][0]); got != "devin-session-token$abc" {
		t.Errorf("client metadata token = %q", got)
	}
	if got := len(metadata[31][0]); got != devinFingerprintHexLen {
		t.Errorf("device fingerprint length = %d, want %d", got, devinFingerprintHexLen)
	}
	if got := string(fields[2][0]); got != "be useful" {
		t.Errorf("system prompt = %q", got)
	}
	if got := len(fields[3]); got != 3 {
		t.Fatalf("prompt count = %d, want 3", got)
	}
	first := decodeDevinFields(t, fields[3][0])
	if got := string(first[3][0]); got != "hello" {
		t.Errorf("first prompt content = %q", got)
	}
	if got := len(first[10]); got != 1 {
		t.Errorf("first prompt images = %d, want 1", len(first[10]))
	}
	second := decodeDevinFields(t, fields[3][1])
	if got := len(second[6]); got != 1 {
		t.Errorf("second prompt tool calls = %d, want 1", len(second[6]))
	}
	third := decodeDevinFields(t, fields[3][2])
	if got := string(third[7][0]); got != "call-1" {
		t.Errorf("tool result call id = %q", got)
	}
	if got := len(fields[10]); got != 1 {
		t.Errorf("tools = %d, want 1", len(fields[10]))
	}
	thread := decodeDevinFields(t, fields[15][0])
	if got := string(thread[1][0]); got != "11111111-1111-4111-8111-111111111111" {
		t.Errorf("session id = %q", got)
	}
	if got := string(fields[21][0]); got != "swe-2-high" {
		t.Errorf("model uid = %q", got)
	}
}

func TestDevinWireSessionTurnCounterAdvances(t *testing.T) {
	const session = "22222222-2222-4222-8222-222222222222"
	resetDevinSessionTurn(session)

	if got := nextDevinSessionTurn(session); got != 0 {
		t.Fatalf("first turn = %d, want 0", got)
	}
	if got := nextDevinSessionTurn(session); got != 1 {
		t.Fatalf("second turn = %d, want 1", got)
	}
	resetDevinSessionTurn(session)
	if got := nextDevinSessionTurn(session); got != 0 {
		t.Fatalf("turn after reset = %d, want 0", got)
	}
}

func TestParseDevinFrameExtractsContentThinkingToolCallsAndUsage(t *testing.T) {
	var frame []byte
	frame = protowire.AppendTag(frame, 3, protowire.BytesType)
	frame = protowire.AppendString(frame, "hello ")
	frame = protowire.AppendTag(frame, 3, protowire.BytesType)
	frame = protowire.AppendString(frame, "world")
	frame = protowire.AppendTag(frame, 9, protowire.BytesType)
	frame = protowire.AppendString(frame, "thinking…")
	frame = protowire.AppendTag(frame, 5, protowire.VarintType)
	frame = protowire.AppendVarint(frame, 2)

	var toolCall []byte
	toolCall = protowire.AppendTag(toolCall, 1, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, "call-1")
	toolCall = protowire.AppendTag(toolCall, 2, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, "lookup")
	toolCall = protowire.AppendTag(toolCall, 3, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, `{"q":"x"}`)
	frame = protowire.AppendTag(frame, 6, protowire.BytesType)
	frame = protowire.AppendBytes(frame, toolCall)

	var usage []byte
	usage = protowire.AppendTag(usage, 2, protowire.VarintType)
	usage = protowire.AppendVarint(usage, 11)
	usage = protowire.AppendTag(usage, 3, protowire.VarintType)
	usage = protowire.AppendVarint(usage, 7)
	usage = protowire.AppendTag(usage, 9, protowire.BytesType)
	usage = protowire.AppendString(usage, "swe-2-high")
	frame = protowire.AppendTag(frame, 7, protowire.BytesType)
	frame = protowire.AppendBytes(frame, usage)

	parsed, err := parseDevinFrame(frame)
	if err != nil {
		t.Fatalf("parseDevinFrame: %v", err)
	}
	if parsed.ContentText != "hello world" {
		t.Errorf("content = %q", parsed.ContentText)
	}
	if parsed.ThinkingText != "thinking…" {
		t.Errorf("thinking = %q", parsed.ThinkingText)
	}
	if parsed.StopReason != 2 {
		t.Errorf("stop reason = %d", parsed.StopReason)
	}
	if len(parsed.ToolCallDeltas) != 1 || parsed.ToolCallDeltas[0].Name != "lookup" {
		t.Errorf("tool calls = %+v", parsed.ToolCallDeltas)
	}
	if parsed.Usage == nil || parsed.Usage.PromptTokens != 11 || parsed.Usage.CompletionTokens != 7 {
		t.Errorf("usage = %+v", parsed.Usage)
	}
	if parsed.Usage.ModelName != "swe-2-high" {
		t.Errorf("usage model = %q", parsed.Usage.ModelName)
	}
}

func TestConnectFramingRoundTrips(t *testing.T) {
	payload := []byte{0x08, 0x02}
	framed := wrapConnectEnvelope(payload)
	if len(framed) != len(payload)+5 {
		t.Fatalf("framed length = %d", len(framed))
	}
	flag, decoded, err := readConnectFrame(bytes.NewReader(framed))
	if err != nil {
		t.Fatalf("readConnectFrame: %v", err)
	}
	if flag != connectFlagData || !bytes.Equal(decoded, payload) {
		t.Fatalf("flag=%d payload=%x", flag, decoded)
	}
}

func TestDevinModelUIDResolution(t *testing.T) {
	cases := map[string]string{
		"swe-2":            "swe-2-medium",
		"swe-2-high":       "swe-2-high",
		"devin/swe-2-high": "swe-2-high",
		"swe-2-1:max":      "swe-2-1-max",
		"claude-haiku-4-5": "MODEL_PRIVATE_11",
		"gpt-4-1":          "MODEL_CHAT_GPT_4_1_2025_04_14",
		"gemini-3-flash":   "gemini-3-8-flash-medium",
		"swe-1-6":          "swe-1-6",
	}
	for model, want := range cases {
		if got := devinModelUID(model, "", ""); got != want {
			t.Errorf("devinModelUID(%q) = %q, want %q", model, got, want)
		}
	}
}

func TestBuildDevinPromptRequestReadsGeminiBody(t *testing.T) {
	body := []byte(`{
		"systemInstruction":{"parts":[{"text":"one"},{"text":"two"}]},
		"contents":[
			{"role":"user","parts":[{"text":"hi"},{"inlineData":{"mimeType":"image/png","data":"QUJD"}}]},
			{"role":"model","parts":[{"text":"calling"},{"functionCall":{"name":"lookup","args":{"q":"x"}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"lookup","response":{"ok":true}}}]}
		],
		"tools":[{"functionDeclarations":[{"name":"lookup","description":"find","parameters":{"type":"object"}}]}],
		"generationConfig":{"maxOutputTokens":2048,"temperature":0.3}
	}`)

	parsed := buildDevinPromptRequest(body)
	if parsed.SystemPrompt != "one\n\ntwo" {
		t.Errorf("system prompt = %q", parsed.SystemPrompt)
	}
	if len(parsed.Prompts) != 3 {
		t.Fatalf("prompts = %d, want 3", len(parsed.Prompts))
	}
	if parsed.Prompts[0].Source != 1 || parsed.Prompts[0].Content != "hi" || len(parsed.Prompts[0].Images) != 1 {
		t.Errorf("user prompt = %+v", parsed.Prompts[0])
	}
	if parsed.Prompts[1].Source != 2 || len(parsed.Prompts[1].ToolCalls) != 1 || parsed.Prompts[1].ToolCalls[0].Arguments != `{"q":"x"}` {
		t.Errorf("model prompt = %+v", parsed.Prompts[1])
	}
	if parsed.Prompts[2].Source != 4 || parsed.Prompts[2].Content != `{"ok":true}` {
		t.Errorf("tool prompt = %+v", parsed.Prompts[2])
	}
	if len(parsed.Tools) != 1 || parsed.Tools[0].Name != "lookup" {
		t.Errorf("tools = %+v", parsed.Tools)
	}
	if parsed.MaxTokens != 2048 {
		t.Errorf("max tokens = %d", parsed.MaxTokens)
	}
	if parsed.Temperature == nil || *parsed.Temperature != 0.3 {
		t.Errorf("temperature = %v", parsed.Temperature)
	}
}

func TestBuildDevinPromptRequestReadsResponsesToolSchema(t *testing.T) {
	body := []byte(`{
		"contents":[{"role":"user","parts":[{"text":"run it"}]}],
		"tools":[{"functionDeclarations":[{
			"name":"exec_command",
			"description":"Runs a command in a PTY",
			"parametersJsonSchema":{"type":"OBJECT","properties":{"cmd":{"type":"STRING"}},"required":["cmd"]}
		}]}]
	}`)

	parsed := buildDevinPromptRequest(body)
	if len(parsed.Tools) != 1 {
		t.Fatalf("tools = %d, want 1", len(parsed.Tools))
	}
	if got := string(parsed.Tools[0].Parameters); !strings.Contains(got, `"cmd"`) {
		t.Fatalf("tool parameters = %s, want the responsesJsonSchema properties", got)
	}
}

// devinTestAuth returns a credential the executor can read without any store.
func devinTestAuth(baseURL string) *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		ID:       "devin-user",
		Provider: "devin",
		Status:   cliproxyauth.StatusActive,
		Attributes: map[string]string{
			"session_token": "devin-session-token$abc",
			"base_url":      baseURL,
			"user_id":       "user-1",
		},
	}
}

// devinFrameReader serves the framed protobuf response the upstream would send.
func devinFrameReader(frames ...[]byte) io.ReadCloser {
	var buf bytes.Buffer
	for _, frame := range frames {
		buf.Write(wrapConnectEnvelope(frame))
	}
	buf.Write(wrapConnectEnvelopeWithFlagForTest(connectFlagEndStream, nil))
	return io.NopCloser(bytes.NewReader(buf.Bytes()))
}

func wrapConnectEnvelopeWithFlagForTest(flag byte, payload []byte) []byte {
	header := make([]byte, 5, 5+len(payload))
	header[0] = flag
	header[1] = byte(len(payload) >> 24)
	header[2] = byte(len(payload) >> 16)
	header[3] = byte(len(payload) >> 8)
	header[4] = byte(len(payload))
	return append(header, payload...)
}

func TestDevinExecutorTranslatesNonStreamAnswer(t *testing.T) {
	var textFrame []byte
	textFrame = protowire.AppendTag(textFrame, 3, protowire.BytesType)
	textFrame = protowire.AppendString(textFrame, "pong")
	textFrame = protowire.AppendTag(textFrame, 5, protowire.VarintType)
	textFrame = protowire.AppendVarint(textFrame, 2)

	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Path, devinChatPath) {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/connect+proto" {
			t.Errorf("content type = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Basic devin-session-token$abc-devin-session-token$abc" {
			t.Errorf("authorization = %q", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		_, payload, errFrame := readConnectFrame(bytes.NewReader(body))
		if errFrame != nil {
			return nil, errFrame
		}
		fields := decodeDevinFields(t, payload)
		if got := string(fields[21][0]); got != "swe-2-medium" {
			t.Errorf("model uid = %q", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(textFrame),
		}, nil
	}))

	req := cliproxyexecutor.Request{
		Model:   "swe-2",
		Payload: []byte(`{"model":"swe-2","messages":[{"role":"user","content":"ping"}]}`),
	}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	resp, err := NewDevinExecutor(&config.Config{}).Execute(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := gjson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "pong" {
		t.Fatalf("content = %q (payload %s)", got, resp.Payload)
	}
}

func TestDevinExecutorStreamsTextAndToolCalls(t *testing.T) {
	var textFrame []byte
	textFrame = protowire.AppendTag(textFrame, 3, protowire.BytesType)
	textFrame = protowire.AppendString(textFrame, "po")

	var callFrame []byte
	var toolCall []byte
	toolCall = protowire.AppendTag(toolCall, 1, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, "call-1")
	toolCall = protowire.AppendTag(toolCall, 2, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, "lookup")
	toolCall = protowire.AppendTag(toolCall, 3, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, `{"q":"x"}`)
	callFrame = protowire.AppendTag(callFrame, 6, protowire.BytesType)
	callFrame = protowire.AppendBytes(callFrame, toolCall)
	callFrame = protowire.AppendTag(callFrame, 5, protowire.VarintType)
	callFrame = protowire.AppendVarint(callFrame, 10)

	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(textFrame, callFrame),
		}, nil
	}))

	req := cliproxyexecutor.Request{
		Model:   "swe-2",
		Payload: []byte(`{"model":"swe-2","stream":true,"messages":[{"role":"user","content":"ping"}]}`),
	}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var content strings.Builder
	var sawTool bool
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream chunk error: %v", chunk.Err)
		}
		payload := strings.TrimSpace(string(chunk.Payload))
		if payload == "" || payload == "[DONE]" || !strings.HasPrefix(payload, "{") {
			continue
		}
		var envelope map[string]any
		if err := json.Unmarshal([]byte(payload), &envelope); err != nil {
			continue
		}
		if delta := gjson.Get(payload, "choices.0.delta.content").String(); delta != "" {
			content.WriteString(delta)
		}
		if gjson.Get(payload, "choices.0.delta.tool_calls.0.function.name").String() == "lookup" {
			sawTool = true
		}
	}
	if got := content.String(); got != "po" {
		t.Fatalf("streamed content = %q", got)
	}
	if !sawTool {
		t.Fatal("streamed tool call was not translated")
	}
}

func TestDevinExecutorStreamsUsageBeforeStop(t *testing.T) {
	var textFrame []byte
	textFrame = protowire.AppendTag(textFrame, 3, protowire.BytesType)
	textFrame = protowire.AppendString(textFrame, "po")

	var usage []byte
	usage = protowire.AppendTag(usage, 2, protowire.VarintType)
	usage = protowire.AppendVarint(usage, 11)
	usage = protowire.AppendTag(usage, 3, protowire.VarintType)
	usage = protowire.AppendVarint(usage, 7)
	var usageFrame []byte
	usageFrame = protowire.AppendTag(usageFrame, 7, protowire.BytesType)
	usageFrame = protowire.AppendBytes(usageFrame, usage)

	var stopFrame []byte
	stopFrame = protowire.AppendTag(stopFrame, 5, protowire.VarintType)
	stopFrame = protowire.AppendVarint(stopFrame, 2)
	var zeroUsageFrame []byte
	zeroUsageFrame = protowire.AppendTag(zeroUsageFrame, 7, protowire.BytesType)
	zeroUsageFrame = protowire.AppendBytes(zeroUsageFrame, []byte{})

	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(textFrame, zeroUsageFrame, stopFrame, usageFrame),
		}, nil
	}))

	req := cliproxyexecutor.Request{
		Model:   "swe-2",
		Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`),
	}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var completed string
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream chunk error: %v", chunk.Err)
		}
		if payload := string(chunk.Payload); strings.Contains(payload, `"type":"response.completed"`) {
			completed = payload
		}
	}
	if completed == "" {
		t.Fatal("response.completed was not emitted")
	}
	parts := strings.SplitN(completed, "data:", 2)
	if len(parts) != 2 {
		t.Fatalf("response.completed has no data block: %q", completed)
	}
	data := strings.TrimSpace(parts[1])
	if got := gjson.Get(data, "response.usage.input_tokens").Int(); got != 11 {
		t.Fatalf("input_tokens = %d, want 11 (payload %s)", got, data)
	}
	if got := gjson.Get(data, "response.usage.output_tokens").Int(); got != 7 {
		t.Fatalf("output_tokens = %d, want 7 (payload %s)", got, data)
	}
}

// TestDevinUsageCountsCachedTokensAsInput pins the OpenAI semantics Codex's
// auto-compaction depends on: Devin reports uncached prompt tokens, cache reads
// and cache writes as separate fields, while input_tokens has to hold the whole
// prompt and cached_tokens only the part served from cache. Reporting the raw
// prompt count made a 330k prompt look like 1.2k, so Codex never compacted.
func TestDevinUsageCountsCachedTokensAsInput(t *testing.T) {
	var textFrame []byte
	textFrame = protowire.AppendTag(textFrame, 3, protowire.BytesType)
	textFrame = protowire.AppendString(textFrame, "po")

	var usage []byte
	usage = protowire.AppendTag(usage, 2, protowire.VarintType)
	usage = protowire.AppendVarint(usage, 11)
	usage = protowire.AppendTag(usage, 3, protowire.VarintType)
	usage = protowire.AppendVarint(usage, 7)
	usage = protowire.AppendTag(usage, 4, protowire.VarintType)
	usage = protowire.AppendVarint(usage, 50)
	usage = protowire.AppendTag(usage, 5, protowire.VarintType)
	usage = protowire.AppendVarint(usage, 400)
	var usageFrame []byte
	usageFrame = protowire.AppendTag(usageFrame, 7, protowire.BytesType)
	usageFrame = protowire.AppendBytes(usageFrame, usage)

	var stopFrame []byte
	stopFrame = protowire.AppendTag(stopFrame, 5, protowire.VarintType)
	stopFrame = protowire.AppendVarint(stopFrame, 2)

	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(textFrame, stopFrame, usageFrame),
		}, nil
	}))

	req := cliproxyexecutor.Request{
		Model:   "swe-2",
		Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`),
	}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var completed string
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream chunk error: %v", chunk.Err)
		}
		if payload := string(chunk.Payload); strings.Contains(payload, `"type":"response.completed"`) {
			completed = payload
		}
	}
	if completed == "" {
		t.Fatal("response.completed was not emitted")
	}
	parts := strings.SplitN(completed, "data:", 2)
	if len(parts) != 2 {
		t.Fatalf("response.completed has no data block: %q", completed)
	}
	data := strings.TrimSpace(parts[1])
	if got := gjson.Get(data, "response.usage.input_tokens").Int(); got != 461 {
		t.Fatalf("input_tokens = %d, want 461 (11 prompt + 400 cached + 50 cache write; payload %s)", got, data)
	}
	if got := gjson.Get(data, "response.usage.input_tokens_details.cached_tokens").Int(); got != 400 {
		t.Fatalf("cached_tokens = %d, want 400 (payload %s)", got, data)
	}
	if got := gjson.Get(data, "response.usage.total_tokens").Int(); got != 468 {
		t.Fatalf("total_tokens = %d, want 468 (payload %s)", got, data)
	}

	detail := usageDetailFromDevin(&devinUsage{PromptTokens: 11, CompletionTokens: 7, CachedTokens: 400, CacheWriteTokens: 50})
	if detail.InputTokens != 411 || detail.TotalTokens != 468 || !detail.CacheReadIncludedInInput {
		t.Fatalf("usage detail = %+v, want input=411 total=468 cache reads inside input", detail)
	}
}

func TestDevinQuotaPeriodDetection(t *testing.T) {
	cases := map[string]string{
		"Daily usage quota exhausted":   "daily",
		"weekly usage quota exhausted.": "weekly",
		"quota exhausted":               "",
		"rate limited":                  "",
	}
	for message, want := range cases {
		if got := devinQuotaPeriod(message); got != want {
			t.Errorf("devinQuotaPeriod(%q) = %q, want %q", message, got, want)
		}
	}
}

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The upstream pins a session's tool catalog: continuing a session whose tools
// changed is refused with "Unable to process request due to an MCP configuration
// issue." Two conversations that open with the same words but carry different
// tools are therefore different sessions, not continuation and not a retry.
func TestDevinSessionIDSeparatesToolCatalogs(t *testing.T) {
	base := func(tools string) []byte {
		return []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]` + tools + `}`)
	}
	toolA := `,"tools":[{"functionDeclarations":[{"name":"exec_command","description":"Runs a command in a PTY, returning output or a session ID for ongoing interactions."}]}]`
	toolB := `,"tools":[{"functionDeclarations":[{"name":"exec_command","description":"Runs a command"}]}]`

	idA := devinSessionID("auth-1", base(toolA))
	idARepeat := devinSessionID("auth-1", base(toolA))
	idB := devinSessionID("auth-1", base(toolB))
	idNone := devinSessionID("auth-1", base(""))

	if idA != idARepeat {
		t.Fatalf("same conversation and tools must keep one session: %q vs %q", idA, idARepeat)
	}
	for name, other := range map[string]string{"different tools": idB, "no tools": idNone} {
		if other == idA {
			t.Fatalf("%s must not reuse the session id %q", name, idA)
		}
	}
}
