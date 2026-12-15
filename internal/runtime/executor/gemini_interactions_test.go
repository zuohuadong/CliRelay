package executor

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestGeminiInteractionsProtocolRoundTrip(t *testing.T) {
	geminiReq := []byte(`{
		"systemInstruction":{"parts":[{"text":"Be concise"}]},
		"contents":[{"role":"user","parts":[{"text":"Hello Interactions"}]}],
		"generationConfig":{"maxOutputTokens":256,"thinkingConfig":{"thinkingLevel":"HIGH","includeThoughts":true}},
		"tools":[{"functionDeclarations":[{"name":"lookup","description":"Look up item","parameters":{"type":"object"}}]}]
	}`)

	interReq, err := convertGeminiRequestToInteractions("gemini-2.5-pro", geminiReq, true)
	if err != nil {
		t.Fatalf("convertGeminiRequestToInteractions error: %v", err)
	}
	if got := gjson.GetBytes(interReq, "model").String(); got != "gemini-2.5-pro" {
		t.Fatalf("model = %q, want gemini-2.5-pro", got)
	}
	if got := gjson.GetBytes(interReq, "system_instruction").String(); got != "Be concise" {
		t.Fatalf("system_instruction = %q, want Be concise", got)
	}
	if got := gjson.GetBytes(interReq, "input.0.type").String(); got != "user_input" {
		t.Fatalf("input.0.type = %q, want user_input", got)
	}
	if got := gjson.GetBytes(interReq, "generation_config.thinking_level").String(); got != "high" {
		t.Fatalf("thinking_level = %q, want high", got)
	}
	if got := gjson.GetBytes(interReq, "tools.0.name").String(); got != "lookup" {
		t.Fatalf("tools.0.name = %q, want lookup", got)
	}

	nonStream := []byte(`{
		"id":"inter_1",
		"model":"gemini-2.5-pro",
		"status":"completed",
		"steps":[
			{"type":"thought","signature":"sig_abc","summary":[{"type":"text","text":"thinking..."}]},
			{"type":"model_output","content":[{"type":"text","text":"Answer ready"}]}
		],
		"usage":{"total_input_tokens":12,"total_output_tokens":5,"total_tokens":17,"total_thought_tokens":3}
	}`)
	geminiResp := convertInteractionsNonStreamToGemini("gemini-2.5-pro", nonStream)
	if got := gjson.GetBytes(geminiResp, "candidates.0.content.parts.0.thought").Bool(); !got {
		t.Fatalf("expected thought part first: %s", geminiResp)
	}
	if got := gjson.GetBytes(geminiResp, "candidates.0.content.parts.1.text").String(); got != "Answer ready" {
		t.Fatalf("text = %q, want Answer ready", got)
	}
	if got := gjson.GetBytes(geminiResp, "usageMetadata.promptTokenCount").Int(); got != 12 {
		t.Fatalf("promptTokenCount = %d, want 12", got)
	}

	st := newInteractionsStreamTranslator("gemini-2.5-pro")
	_, _, _, _ = st.pushSSEPayload([]byte(`{"event_type":"interaction.created","interaction":{"id":"inter_s1","model":"gemini-2.5-pro"}}`))
	chunk, _, term, err := st.pushSSEPayload([]byte(`{"event_type":"step.delta","index":0,"delta":{"text":"Streamed "}}`))
	if err != nil || term || gjson.GetBytes(chunk, "candidates.0.content.parts.0.text").String() != "Streamed " {
		t.Fatalf("unexpected delta chunk: term=%v err=%v body=%s", term, err, chunk)
	}
	_, usageDetail, term, err := st.pushSSEPayload([]byte(`{"event_type":"interaction.completed","interaction":{"id":"inter_s1","status":"completed"},"usage":{"total_input_tokens":10,"total_output_tokens":4,"total_tokens":14}}`))
	if err != nil || !term || usageDetail == nil || usageDetail.TotalTokens != 14 {
		t.Fatalf("unexpected terminal event: term=%v err=%v usage=%+v", term, err, usageDetail)
	}
}
