package handlers

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// An error the executor did not classify used to reach the client as 500. Two
// families of those are not this server failing:
//
//   - Selection could not place the request: every credential that serves the
//     model is cooling down, disabled, or at its concurrency limit. The
//     selector answers "auth_not_found: no auth available" in a millisecond
//     because nothing was ever sent upstream. Measured on the production relay
//     (2026-12-02, 09:55-10:14), a burst of these appeared as hard 500s while
//     successful turns interleaved, and the Codex client counted them as fatal
//     errors instead of backing off — the "Reconnecting 5/5" loop.
//
//   - The upstream connection broke mid-turn: an HTTP/2 RST_STREAM ("stream
//     error: stream ID 601; INTERNAL_ERROR"), a truncated body, or a reset.
//     Those are gateway faults, answerable as 502 with a retry.
//
// Everything else keeps 500, so a genuine defect is still visible as one.

// selectionFailureCodes are the selector's own "no credential for this request"
// reports. They are transient by construction: the next tick of a cooldown, or
// one freed slot, makes the request servable.
var selectionFailureCodes = map[string]struct{}{
	"auth_not_found":    {},
	"auth_unavailable":  {},
	"no_auth_available": {},
}

// statusForUnclassifiedError picks the status for an error no layer classified.
func statusForUnclassifiedError(err error) int {
	if err == nil {
		return http.StatusInternalServerError
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 499 // Client Closed Request
	}
	if isSelectionFailure(err) {
		log.WithError(err).Warnf("handlers: selection failure answered %d", http.StatusServiceUnavailable)
		return http.StatusServiceUnavailable
	}
	if isUpstreamTransportFailure(err) {
		log.WithError(err).Warnf("handlers: upstream transport failure answered %d", http.StatusBadGateway)
		return http.StatusBadGateway
	}
	return http.StatusInternalServerError
}

func isSelectionFailure(err error) bool {
	var authErr *cliproxyauth.Error
	if !errors.As(err, &authErr) || authErr == nil {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(authErr.Code))
	if _, ok := selectionFailureCodes[code]; ok {
		return true
	}
	// The selector's messages name the same condition without a code.
	message := strings.ToLower(strings.TrimSpace(authErr.Message))
	return strings.Contains(message, "no auth available") ||
		strings.Contains(message, "selector returned no auth")
}

func isUpstreamTransportFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr != nil {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr != nil {
		return true
	}
	var tlsErr *tls.RecordHeaderError
	if errors.As(err, &tlsErr) && tlsErr != nil {
		return true
	}
	// The HTTP/2 errors net/http returns for a reset stream have no exported
	// type in this tree, so their text is the only signal: "stream error:
	// stream ID 601; INTERNAL_ERROR; received from peer". The same goes for the
	// transport errors x/net wraps. Anything else falls through to 500.
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "stream error:") ||
		strings.Contains(message, "http2: ") ||
		strings.Contains(message, "transport connection broken") ||
		strings.Contains(message, "connection reset by peer") ||
		strings.Contains(message, "unexpected eof")
}
