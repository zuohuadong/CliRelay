package executor

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

// A Codex thread replayed to a Grok model carries the model's earlier hosted
// web searches. Codex writes {"type":"search","query":"..."} with no url, and
// xAI's deserializer answers the whole request with
//
//	422 ... input[207]: invalid "web_search_call" item: action: missing field `url`
func TestSanitizeXAIWebSearchInputItemsDropsActionWithoutURL(t *testing.T) {
	body := []byte(`{"model":"grok-4.7","input":[` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},` +
		`{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"search","query":"golang"}},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)

	got, dropped := sanitizeXAIWebSearchInputItems(body)
	if dropped != 1 {
		t.Fatalf("dropped = %d, want 1: %s", dropped, got)
	}
	if strings.Contains(string(got), "ws_1") {
		t.Fatalf("invalid web_search_call survived: %s", got)
	}
	if gjson.GetBytes(got, "input.#").Int() != 2 {
		t.Fatalf("unrelated items were removed: %s", got)
	}
	if gjson.GetBytes(got, "input.0.content.0.text").String() != "hi" {
		t.Fatalf("unrelated item was rewritten: %s", got)
	}
	if gjson.GetBytes(got, "input.1.content.0.text").String() != "ok" {
		t.Fatalf("unrelated item was rewritten: %s", got)
	}
}

func TestSanitizeXAIWebSearchInputItemsDropsMissingOrNullAction(t *testing.T) {
	body := []byte(`{"input":[` +
		`{"type":"web_search_call","id":"ws_1","status":"completed"},` +
		`{"type":"web_search_call","id":"ws_2","status":"completed","action":null},` +
		`{"type":"web_search_call","id":"ws_3","status":"completed","action":{"type":"search"}},` +
		`{"type":"web_search_call","id":"ws_4","status":"completed","action":{"type":"search","url":""}}]}`)

	got, dropped := sanitizeXAIWebSearchInputItems(body)
	if dropped != 4 {
		t.Fatalf("dropped = %d, want 4: %s", dropped, got)
	}
	if gjson.GetBytes(got, "input.#").Int() != 0 {
		t.Fatalf("input is not empty: %s", got)
	}
}

func TestSanitizeXAIWebSearchInputItemsKeepsAddressableAction(t *testing.T) {
	item := `{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"open_page","url":"https://example.com"}}`
	body := []byte(`{"input":[` + item + `]}`)

	got, dropped := sanitizeXAIWebSearchInputItems(body)
	if dropped != 0 {
		t.Fatalf("dropped = %d, want 0: %s", dropped, got)
	}
	if gjson.GetBytes(got, "input.0").Raw != item {
		t.Fatalf("item changed: %s", got)
	}
}

func TestSanitizeXAIWebSearchInputItemsLeavesOtherItemsAlone(t *testing.T) {
	body := []byte(`{"model":"grok-4.7","input":"plain string"}`)
	got, dropped := sanitizeXAIWebSearchInputItems(body)
	if dropped != 0 || string(got) != string(body) {
		t.Fatalf("non-array input changed: %s", got)
	}
}
