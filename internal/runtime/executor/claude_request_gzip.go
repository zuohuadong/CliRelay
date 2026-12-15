package executor

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

const claudeMinGzipRequestBytes = 4096

var claudeGzipWriterPool = sync.Pool{
	New: func() any {
		return gzip.NewWriter(io.Discard)
	},
}

func isClaudeUpstreamCompressionEnabled(cfg *config.Config, auth *cliproxyauth.Auth, reqURL *url.URL) bool {
	if reqURL == nil || !strings.EqualFold(reqURL.Scheme, "https") || !strings.EqualFold(reqURL.Hostname(), "api.anthropic.com") {
		return false
	}
	if auth != nil {
		if auth.Metadata != nil {
			if b, ok := auth.Metadata["upstream_request_compression"].(bool); ok {
				return b
			}
			if s, ok := auth.Metadata["upstream_request_compression"].(string); ok && strings.TrimSpace(s) != "" {
				if parsed, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
					return parsed
				}
			}
		}
		if auth.Attributes != nil {
			if raw := strings.TrimSpace(auth.Attributes["upstream_request_compression"]); raw != "" {
				if parsed, err := strconv.ParseBool(raw); err == nil {
					return parsed
				}
			}
		}
		if cfg != nil {
			apiKey, baseURL := claudeCreds(auth)
			if apiKey != "" {
				for i := range cfg.ClaudeKey {
					entry := &cfg.ClaudeKey[i]
					if strings.EqualFold(strings.TrimSpace(entry.APIKey), apiKey) {
						if baseURL != "" && strings.TrimSpace(entry.BaseURL) != "" && !strings.EqualFold(strings.TrimSpace(entry.BaseURL), baseURL) {
							continue
						}
						if entry.UpstreamRequestCompression != nil {
							return *entry.UpstreamRequestCompression
						}
					}
				}
			}
		}
	}
	return cfg != nil && cfg.ClaudeUpstreamRequestCompression
}

func compressClaudePayloadGzip(plain []byte) ([]byte, bool) {
	if len(plain) < claudeMinGzipRequestBytes {
		return nil, false
	}
	var buf bytes.Buffer
	buf.Grow(len(plain) / 2)
	gw := claudeGzipWriterPool.Get().(*gzip.Writer)
	gw.Reset(&buf)
	_, errWrite := gw.Write(plain)
	errClose := gw.Close()
	gw.Reset(io.Discard)
	claudeGzipWriterPool.Put(gw)
	if errWrite != nil || errClose != nil || buf.Len() >= len(plain) {
		return nil, false
	}
	return buf.Bytes(), true
}

func isClaudeEncodingRejection(statusCode int, errBody []byte) bool {
	if statusCode == http.StatusUnsupportedMediaType {
		return true
	}
	if statusCode != http.StatusBadRequest {
		return false
	}
	lower := strings.ToLower(string(errBody))
	for _, needle := range []string{
		"content-encoding",
		"gzip",
		"decompress",
		"compressed",
		"unsupported encoding",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// doClaudeUpstreamRequest sends plainBody over client, applying opt-in gzip
// compression when enabled and payload >= 4096 bytes. On HTTP 415 or an
// encoding-rejection HTTP 400, it transparently retries once uncompressed.
func doClaudeUpstreamRequest(
	client *http.Client,
	tmpl *http.Request,
	plainBody []byte,
	enableCompression bool,
	provider string,
) (resp *http.Response, preReadErrBody []byte, err error) {
	sendOnce := func(payload []byte, gzipped bool) (*http.Response, error) {
		req := tmpl.Clone(tmpl.Context())
		if gzipped {
			req.Header.Set("Content-Encoding", "gzip")
		} else {
			req.Header.Del("Content-Encoding")
		}
		req.Body = io.NopCloser(bytes.NewReader(payload))
		req.ContentLength = int64(len(payload))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(payload)), nil
		}
		return client.Do(req)
	}

	if enableCompression {
		if compressed, ok := compressClaudePayloadGzip(plainBody); ok {
			resp, err = sendOnce(compressed, true)
			if err != nil {
				return nil, nil, err
			}
			if resp.StatusCode == http.StatusUnsupportedMediaType {
				_ = resp.Body.Close()
				return sendUncompressedClaudeAttempt(sendOnce, plainBody)
			}
			if resp.StatusCode == http.StatusBadRequest {
				errBytes := readDecodedUpstreamErrorBody(provider, resp.Header, resp.Body)
				_ = resp.Body.Close()
				if isClaudeEncodingRejection(resp.StatusCode, errBytes) {
					return sendUncompressedClaudeAttempt(sendOnce, plainBody)
				}
				resp.Body = io.NopCloser(bytes.NewReader(errBytes))
				return resp, errBytes, nil
			}
			return resp, nil, nil
		}
	}
	return sendUncompressedClaudeAttempt(sendOnce, plainBody)
}

func sendUncompressedClaudeAttempt(
	sendOnce func(payload []byte, gzipped bool) (*http.Response, error),
	plainBody []byte,
) (*http.Response, []byte, error) {
	resp, err := sendOnce(plainBody, false)
	return resp, nil, err
}
