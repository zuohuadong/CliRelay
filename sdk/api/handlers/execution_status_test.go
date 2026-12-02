package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"syscall"
	"testing"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// Every credential that serves the model is cooling down or saturated. Nothing
// was sent upstream, the selector answers in a millisecond, and the client has
// to see a retryable status: a 500 made the Codex client treat its own busy
// pool as a broken relay and give up after five attempts.
func TestSelectionFailureIsRetryableGatewayNotServerError(t *testing.T) {
	for _, err := range []error{
		&cliproxyauth.Error{Code: "auth_not_found", Message: "no auth available"},
		&cliproxyauth.Error{Code: "auth_unavailable", Message: "no auth available"},
		&cliproxyauth.Error{Code: "auth_not_found", Message: "selector returned no auth"},
	} {
		if got := executionError(err).StatusCode; got != http.StatusServiceUnavailable {
			t.Fatalf("%v answered with %d, want 503", err, got)
		}
		if got := streamErrorMessageFromErr(err).StatusCode; got != http.StatusServiceUnavailable {
			t.Fatalf("%v on a stream answered with %d, want 503", err, got)
		}
	}
}

// A turn cut by the upstream connection (HTTP/2 RST_STREAM, truncated body,
// reset) is a gateway fault, not this server's.
func TestUpstreamTransportFailureIsBadGateway(t *testing.T) {
	cases := []error{
		errors.New("stream error: stream ID 601; INTERNAL_ERROR; received from peer"),
		fmt.Errorf("reading response: %w", io.ErrUnexpectedEOF),
	}
	for _, err := range cases {
		if got := executionError(err).StatusCode; got != http.StatusBadGateway {
			t.Fatalf("%v answered with %d, want 502", err, got)
		}
	}
	if got := executionError(syscall.ECONNRESET).StatusCode; got != http.StatusBadGateway {
		t.Fatalf("a reset upstream connection is answered with %d, want 502", got)
	}
	if got := streamErrorMessageFromErr(fmt.Errorf("read: %w", io.EOF)).StatusCode; got != http.StatusBadGateway {
		t.Fatalf("a truncated upstream stream is answered with %d, want 502", got)
	}
}
