package executor

import (
	"net/http"
	"testing"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// ChatGPT's fleet-overload refusal, captured from this deployment's own logs
// (2026-12-01, gpt-6.1-sol).
const capturedCodexOverloadBody = `{"error":{"message":"Our servers are currently overloaded. Please try again later.","type":"service_unavailable_error","code":"server_is_overloaded","headers":{"retry-after":"326"}}}`

// A fleet-wide overload is the same class as "model is at capacity": nothing
// reached the client and the next attempt usually succeeds, so the attempt must
// stay retryable instead of failing the turn.
func TestCodexOverloadCountsAsRetryableCapacity(t *testing.T) {
	if !isCodexTransientOverloadError([]byte(capturedCodexOverloadBody)) {
		t.Fatal("captured overload body was not recognised")
	}
	if !isCodexCapacityStatusErr(statusErr{code: http.StatusServiceUnavailable, msg: capturedCodexOverloadBody}) {
		t.Fatal("503 overload must be retryable")
	}
	if !isCodexCapacityStatusErr(statusErr{code: http.StatusBadGateway, msg: capturedCodexOverloadBody}) {
		t.Fatal("502 overload must be retryable")
	}
	if !isCodexCapacityStatusErr(&cliproxyauth.Error{HTTPStatus: http.StatusServiceUnavailable, Message: capturedCodexOverloadBody}) {
		t.Fatal("typed 503 overload must be retryable")
	}
}

// The retryable set stays narrow: a real request fault or a plain 400 must not
// be retried, and an unrelated 503 must keep its existing handling.
func TestCodexNonOverloadRefusalsStayUnretryable(t *testing.T) {
	cases := []error{
		statusErr{code: http.StatusBadRequest, msg: `{"error":{"message":"Invalid value for 'reasoning'"}}`},
		statusErr{code: http.StatusServiceUnavailable, msg: `{"error":{"message":"upstream unavailable"}}`},
		statusErr{code: http.StatusUnauthorized, msg: capturedCodexOverloadBody},
	}
	for _, err := range cases {
		if isCodexCapacityStatusErr(err) {
			t.Fatalf("%v must not be retryable", err)
		}
	}
}
