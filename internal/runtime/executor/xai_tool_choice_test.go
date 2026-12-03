package executor

import (
	"testing"

	"github.com/tidwall/gjson"
)

// xAI rejects tool_choice without tools, while OpenAI-compatible clients send
// exactly that. Dropping the field keeps the request routable.
func TestDropToolChoiceWithoutTools(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantChoice bool
		wantPar    bool
	}{
		{
			name: "choice without tools",
			body: `{"model":"grok-4.7","input":"hi","tool_choice":"auto","parallel_tool_calls":true}`,
		},
		{
			name: "choice with an empty tool list",
			body: `{"model":"grok-4.7","input":"hi","tools":[],"tool_choice":"required"}`,
		},
		{
			name: "choice with a null tool list",
			body: `{"model":"grok-4.7","input":"hi","tools":null,"tool_choice":{"type":"function","name":"run"}}`,
		},
		{
			name:       "choice with a real tool stays",
			body:       `{"model":"grok-4.7","tools":[{"type":"function","name":"run"}],"tool_choice":"auto"}`,
			wantChoice: true,
		},
		{
			name: "no choice is untouched",
			body: `{"model":"grok-4.7","input":"hi"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := dropToolChoiceWithoutTools([]byte(tc.body))
			if got := gjson.GetBytes(out, "tool_choice").Exists(); got != tc.wantChoice {
				t.Fatalf("tool_choice exists = %v, want %v (body=%s)", got, tc.wantChoice, out)
			}
			if !tc.wantChoice {
				// parallel_tool_calls says nothing without a tool either.
				if gjson.GetBytes(out, "parallel_tool_calls").Exists() {
					t.Fatalf("parallel_tool_calls survived: %s", out)
				}
				// The rest of the request must be preserved.
				if gjson.GetBytes(out, "model").String() != "grok-4.7" {
					t.Fatalf("model lost: %s", out)
				}
			}
		})
	}
}
