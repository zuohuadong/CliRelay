package executor

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type claudeGzipMockTransport func(*http.Request) (*http.Response, error)

func (f claudeGzipMockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestClaudeRequestGzipAndFallback(t *testing.T) {
	bigPayload := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"` + strings.Repeat("hello anthropic ", 400) + `"}]}`)
	var calls atomic.Int32
	client := &http.Client{
		Transport: claudeGzipMockTransport(func(r *http.Request) (*http.Response, error) {
			n := calls.Add(1)
			if n == 1 {
				if r.Header.Get("Content-Encoding") != "gzip" {
					t.Errorf("attempt 1 expected Content-Encoding: gzip, got %q", r.Header.Get("Content-Encoding"))
				}
				gr, err := gzip.NewReader(r.Body)
				if err != nil {
					t.Errorf("gzip reader failed: %v", err)
				} else {
					decoded, _ := io.ReadAll(gr)
					_ = gr.Close()
					if string(decoded) != string(bigPayload) {
						t.Errorf("decoded payload mismatch")
					}
				}
				return &http.Response{
					StatusCode: http.StatusUnsupportedMediaType,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"unsupported media type"}}`)),
				}, nil
			}
			if r.Header.Get("Content-Encoding") != "" {
				t.Errorf("attempt 2 expected uncompressed retry, got %q", r.Header.Get("Content-Encoding"))
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1"}`)),
			}, nil
		}),
	}

	req, _ := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
	resp, _, err := doClaudeUpstreamRequest(client, req, bigPayload, true, "claude")
	if err != nil {
		t.Fatalf("doClaudeUpstreamRequest failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("expected 2 attempts ending in 200, got status=%d calls=%d", resp.StatusCode, calls.Load())
	}
}
