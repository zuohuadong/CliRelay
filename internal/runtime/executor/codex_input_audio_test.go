package executor

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestNormalizeCodexInputAudio(t *testing.T) {
	raw := []byte(`{
		"model":"gpt-6.1-sol",
		"input":[
			{
				"role":"user",
				"content":[
					{"type":"input_text","text":"transcribe this"},
					{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"wav"}},
					{"type":"input_image","image_url":"https://example.com/a.png"},
					{"type":"input_audio","data":"SUQz","format":"mp3"}
				]
			}
		]
	}`)
	got := normalizeCodexInputAudio(raw)
	if gjson.GetBytes(got, "input.0.content.0.text").String() != "transcribe this" {
		t.Fatalf("text part altered: %s", string(got))
	}
	if u := gjson.GetBytes(got, "input.0.content.1.audio_url").String(); u != "data:audio/wav;base64,UklGRg==" {
		t.Fatalf("part 1 audio_url = %q", u)
	}
	if gjson.GetBytes(got, "input.0.content.1.input_audio").Exists() {
		t.Fatalf("expected nested input_audio removed: %s", string(got))
	}
	if gjson.GetBytes(got, "input.0.content.2.image_url").String() != "https://example.com/a.png" {
		t.Fatalf("image part order altered: %s", string(got))
	}
	if u := gjson.GetBytes(got, "input.0.content.3.audio_url").String(); u != "data:audio/mpeg;base64,SUQz" {
		t.Fatalf("part 3 audio_url = %q", u)
	}
}
