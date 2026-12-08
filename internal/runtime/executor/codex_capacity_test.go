package executor

import (
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

const codexCapacityBody = `{"error":{"message":"Selected model is at capacity. Please try a different model."}}`

func TestCodexCapacityErrorsAreRetryableRateLimits(t *testing.T) {
	err := newCodexStatusErr(http.StatusBadRequest, []byte(codexCapacityBody))
	if got := err.StatusCode(); got != http.StatusTooManyRequests {
		t.Fatalf("status code = %d, want %d", got, http.StatusTooManyRequests)
	}

	terminal := codexResponsesFailedStatusErr([]byte(`{"type":"error","error":{"message":"Selected model is at capacity. Please try a different model."}}`))
	if got := terminal.StatusCode(); got != http.StatusTooManyRequests {
		t.Fatalf("stream status code = %d, want %d", got, http.StatusTooManyRequests)
	}
	if !isCodexCapacityStatusErr(terminal) {
		t.Fatalf("a capacity rejection must be recognisable as one")
	}

	// A generic rate limit keeps its existing handling.
	generic := codexResponsesFailedStatusErr([]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"Rate limit reached for requests"}}`))
	if isCodexCapacityStatusErr(generic) {
		t.Fatalf("a generic rate limit must not be treated as capacity")
	}
}

// bootstrapBufferedConfig enables the Codex executor options used by the stream
// tests; the handshake buffering itself now lives in the stream forwarder.
func bootstrapBufferedConfig() *config.Config {
	on := true
	return &config.Config{SDKConfig: config.SDKConfig{Codex: config.CodexExecutorOptions{StreamBootstrapBuffering: &on}}}
}
