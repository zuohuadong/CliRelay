package executor

import (
	"net/http"
	"testing"
)

func TestAntigravityTOSViolation(t *testing.T) {
	body := []byte(`{"error":{"code":403,"message":"This service has been disabled in this account for violation of Terms of Service.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"TOS_VIOLATION","domain":"cloudcode-pa.googleapis.com","metadata":{"appeal_url":"https://forms.gle/example"}}]}}`)

	appeal, ok := antigravityTOSViolation(http.StatusForbidden, body)
	if !ok {
		t.Fatal("TOS_VIOLATION 403 was not recognised")
	}
	if appeal != "https://forms.gle/example" {
		t.Fatalf("appeal URL = %q", appeal)
	}

	cases := []struct {
		name   string
		status int
		body   []byte
	}{
		{"other 403", http.StatusForbidden, []byte(`{"error":{"code":403,"message":"region not allowed","status":"PERMISSION_DENIED"}}`)},
		{"429 quota", http.StatusTooManyRequests, body},
		{"empty", http.StatusForbidden, nil},
	}
	for _, testCase := range cases {
		if _, ok := antigravityTOSViolation(testCase.status, testCase.body); ok {
			t.Fatalf("%s must not count as a TOS violation", testCase.name)
		}
	}
}

func TestAntigravityStatusErrKeepsTOSBodyAndRetryHint(t *testing.T) {
	body := []byte(`{"error":{"code":503,"message":"capacity","status":"UNAVAILABLE"}}`)
	err := antigravityStatusErr(http.StatusServiceUnavailable, http.Header{"Retry-After": []string{"7"}}, body)
	if err.code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", err.code)
	}
	if err.retryAfter == nil || err.retryAfter.Seconds() != 7 {
		t.Fatalf("retryAfter = %v, want 7s", err.retryAfter)
	}
	if err.msg != string(body) {
		t.Fatalf("body was not preserved: %q", err.msg)
	}
}
