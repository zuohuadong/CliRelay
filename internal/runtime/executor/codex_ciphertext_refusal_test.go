package executor

import (
	"net/http"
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
