package executor

import (
	"net/http"
	"strings"
	"testing"
)

// The backend names the refusal in `error.code` for most answers, but some
// replies carry only the message. Matching the code alone failed those turns.
func TestIsCodexCiphertextRefusal(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{
			name: "documented code",
			body: codexInvalidCiphertextBodyJSON,
			want: true,
		},
		{
			name: "message only, as the client reports it",
			body: `{"error":{"message":"The encrypted content could not be verified. Reason: Encrypted content could not be decrypted or parsed.","type":"invalid_request_error"}}`,
			want: true,
		},
		{
			name: "message without the code, other wording",
			body: `{"error":{"message":"Encrypted content could not be decrypted.","type":"invalid_request_error"}}`,
			want: true,
		},
		{
			name: "function output refusal, message only",
			body: `{"error":{"message":"Encrypted function output content could not be decrypted or decoded.","type":"invalid_request_error"}}`,
			want: true,
		},
		{
			name: "a different 400 stays untouched",
			body: `{"error":{"message":"Invalid request content: A tool_choice was set on the request but no tools were specified.","type":"invalid_request_error"}}`,
			want: false,
		},
		{
			name: "quota refusal stays untouched",
			body: `{"error":{"message":"You exceeded your current quota.","code":"insufficient_quota"}}`,
			want: false,
		},
		{
			name: "empty body",
			body: ``,
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCodexCiphertextRefusal([]byte(tc.body)); got != tc.want {
				t.Fatalf("isCodexCiphertextRefusal = %v, want %v", got, tc.want)
			}
		})
	}
}

// The retry must also fire when the upstream omits error.code, which is what the
// user sees as "Encrypted content could not be decrypted or parsed".
func TestCodexRetriesWhenOnlyTheMessageNamesTheRefusal(t *testing.T) {
	const messageOnlyRefusal = `{"error":{"message":"The encrypted content could not be verified. Reason: Encrypted content could not be decrypted or parsed.","type":"invalid_request_error"}}`
	payload := responsesWithInput(reasoningItem(openAICipherA))
	env := newCodexExecEnv(t, codexLoggingConfig())
	env.Upstream.respond = func(n int, _ codexWireCall) *http.Response {
		if n == 0 {
			return codexErrorResponse(http.StatusBadRequest, messageOnlyRefusal)
		}
		return nil
	}
	if _, err := env.Do(t, codexCall{Auth: codexOAuthAuth(), From: "openai-response", Payload: payload}); err != nil {
		t.Fatalf("the retry should have rescued the request, got %v", err)
	}
	calls := env.Upstream.Calls()
	if len(calls) != 2 {
		t.Fatalf("upstream saw %d requests, want the original and one retry", len(calls))
	}
	if got := replayedCiphertexts(calls[1].Plain(t)); len(got) != 0 {
		t.Fatalf("retry still replays reasoning: %q", got)
	}
}

// A compaction request from Codex Desktop replays a compaction blob that is
// bound to the account that minted it. When the upstream refuses the reasoning
// and the blob is what is left, the retry has to drop the blob too, otherwise
// the turn dies with the same 400.
func TestCodexRetryDropsCompactionItems(t *testing.T) {
	compaction := `{"type":"compaction","id":"cmp_1","encrypted_content":"` + openAICipherA + `"}`
	payload := responsesWithInput(compaction, reasoningItem(openAICipherB))
	env := newCodexExecEnv(t, codexLoggingConfig())
	env.Upstream.respond = answerWithCipherRejectionThenSuccess
	if _, err := env.Do(t, codexCall{Auth: codexOAuthAuth(), From: "openai-response", Payload: payload}); err != nil {
		t.Fatalf("the retry should have rescued the turn, got %v", err)
	}
	calls := env.Upstream.Calls()
	if len(calls) != 2 {
		t.Fatalf("upstream saw %d requests, want original + one retry", len(calls))
	}
	first := calls[0].Plain(t)
	if !strings.Contains(string(first), `"type":"compaction"`) {
		t.Fatalf("first attempt should replay the compaction blob: %s", first)
	}
	second := calls[1].Plain(t)
	if strings.Contains(string(second), `"type":"compaction"`) || strings.Contains(string(second), `"encrypted_content"`) {
		t.Fatalf("retry still replays ciphertext: %s", second)
	}
	if got, want := inputTypes(second), []string{"message", "message", "message"}; !equalStrings(got, want) {
		t.Fatalf("retry input = %q, want %q", got, want)
	}
}

func TestDropCodexCompactionItems(t *testing.T) {
	body := []byte(`{"input":[{"type":"message","role":"user","content":[]},{"type":"compaction_summary","encrypted_content":"x"},{"type":"reasoning","encrypted_content":"y"}]}`)
	out, dropped := dropCodexCompactionItems(body)
	if dropped != 1 {
		t.Fatalf("dropped = %d, want 1", dropped)
	}
	if strings.Contains(string(out), "compaction") {
		t.Fatalf("compaction item survived: %s", out)
	}
	if !strings.Contains(string(out), `"type":"reasoning"`) {
		t.Fatalf("reasoning must be left to the reasoning drop: %s", out)
	}
	if _, dropped := dropCodexCompactionItems([]byte(`{"input":[]}`)); dropped != 0 {
		t.Fatal("nothing to drop, but something was")
	}
}
