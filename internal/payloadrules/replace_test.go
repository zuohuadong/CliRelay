package payloadrules

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/tidwall/gjson"
)

func TestPayloadReplaceRulesRolePositionsRegexAndPaths(t *testing.T) {
	rules := config.PayloadConfig{
		Replace: []config.PayloadReplaceRule{
			{
				Models: []config.PayloadModelRule{{Name: "gpt-*"}},
				Target: config.PayloadReplaceTarget{
					Role:      "user",
					Positions: []int{2},
				},
				Replacements: []config.PayloadReplacement{
					{"foo": "bar"},
					{"pattern": `num=(\d+)`, "replacement": "id=$1"},
				},
			},
			{
				Models: []config.PayloadModelRule{{Name: "gpt-*"}},
				Target: config.PayloadReplaceTarget{
					Paths: []string{"instructions"},
				},
				Replacements: []config.PayloadReplacement{
					{"draft": "production"},
				},
			},
		},
	}

	body := []byte(`{
		"model": "gpt-5.4",
		"instructions": "mode: draft",
		"input": [
			{"role": "user", "content": "first foo num=11"},
			{"role": "user", "content": [{"type": "input_text", "text": "second foo num=42"}]}
		]
	}`)

	explained := Explain(rules, Request{
		Model:    "gpt-5.4",
		Protocol: "codex",
		Body:     body,
	})

	if got := gjson.GetBytes(explained.Body, "input.0.content").String(); got != "first foo num=11" {
		t.Fatalf("position 1 should stay untouched, got %q", got)
	}
	if got := gjson.GetBytes(explained.Body, "input.1.content.0.text").String(); got != "second bar id=42" {
		t.Fatalf("position 2 replacement mismatch: got %q", got)
	}
	if got := gjson.GetBytes(explained.Body, "instructions").String(); got != "mode: production" {
		t.Fatalf("paths replacement mismatch: got %q", got)
	}
	if len(explained.Rules) != 2 || !explained.Rules[0].Matched || !explained.Rules[1].Matched {
		t.Fatalf("expected 2 matched replace rules in dry-run explain, got %+v", explained.Rules)
	}
}
