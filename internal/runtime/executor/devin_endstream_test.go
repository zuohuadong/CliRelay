package executor

import (
	"errors"
	"net/http"
	"testing"
)

func TestDevinEndStreamError(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    bool
	}{
		{"plan refusal", `{"error":{"code":"not_found","message":"This model is no longer available for your account."}}`, true},
		{"empty", ``, false},
		{"binary", "\x0a\x04test", false},
	}
	for _, tc := range cases {
		err := devinEndStreamError([]byte(tc.payload))
		if (err != nil) != tc.want {
			t.Fatalf("%s: got %v", tc.name, err)
		}
	}
}

// TestDevinEndStreamErrorStatus pins which refusals park the credential.
//
// A 401 makes conductor_cooldown_service.go hold every model of the account for
// 30 minutes, so only a message that reads as a credential verdict may report
// one. Codeium sends request-level refusals such as an MCP configuration
// complaint under the same codes ("unauthenticated", "permission_denied").
func TestDevinEndStreamErrorStatus(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    int
	}{
		{
			name:    "mcp configuration complaint is about the request",
			payload: `{"error":{"code":"permission_denied","message":"Unable to process request due to an MCP configuration issue."}}`,
			want:    http.StatusBadRequest,
		},
		{
			name:    "failed precondition is about the request",
			payload: `{"error":{"code":"unauthenticated","message":"FailedPrecondition: model requires a tool schema"}}`,
			want:    http.StatusBadRequest,
		},
		{
			name:    "session token rejection stays a credential verdict",
			payload: `{"error":{"code":"unauthenticated","message":"invalid session token"}}`,
			want:    http.StatusUnauthorized,
		},
		{
			name:    "permission denial without a request hint stays a credential verdict",
			payload: `{"error":{"code":"permission_denied","message":"You do not have access to this model"}}`,
			want:    http.StatusUnauthorized,
		},
		{
			name:    "plan refusal",
			payload: `{"error":{"code":"not_found","message":"This model is no longer available for your account."}}`,
			want:    http.StatusNotFound,
		},
		{
			name:    "quota",
			payload: `{"error":{"code":"resource_exhausted","message":"weekly quota exhausted"}}`,
			want:    http.StatusTooManyRequests,
		},
		{
			name:    "unknown code",
			payload: `{"error":{"code":"internal","message":"boom"}}`,
			want:    http.StatusBadGateway,
		},
	}
	for _, tc := range cases {
		err := devinEndStreamError([]byte(tc.payload))
		if err == nil {
			t.Fatalf("%s: expected an error", tc.name)
		}
		var status statusErr
		if !errors.As(err, &status) {
			t.Fatalf("%s: expected statusErr, got %T", tc.name, err)
		}
		if status.code != tc.want {
			t.Fatalf("%s: status %d, want %d", tc.name, status.code, tc.want)
		}
	}
}

func TestDevinRequestLevelRefusal(t *testing.T) {
	yes := []string{
		"Unable to process request due to an MCP configuration issue.",
		"invalid_argument: bad tools",
		"FAILED_PRECONDITION: unsupported tool schema",
	}
	for _, message := range yes {
		if !devinRequestLevelRefusal(message) {
			t.Fatalf("%q should read as a request-level refusal", message)
		}
	}
	no := []string{
		"",
		"invalid session token",
		"Your account has been deactivated",
		"weekly quota exhausted",
	}
	for _, message := range no {
		if devinRequestLevelRefusal(message) {
			t.Fatalf("%q should not read as a request-level refusal", message)
		}
	}
}
