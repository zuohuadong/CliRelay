package executor

import (
	"bytes"
	"io"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	"github.com/tidwall/gjson"
)

// isCodexServiceTierRefusal reports whether an upstream error body refuses the
// service_tier we sent ("{"detail":"Unsupported service_tier: flex"}"). The tier
// is written by this gateway's tier policy, so the refusal is about our own
// body edit and a resend without the field is worth one attempt.
func isCodexServiceTierRefusal(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	return bytes.Contains(bytes.ToLower(body), []byte("unsupported service_tier"))
}

// codexInvalidCiphertextCode is the error code the upstream answers with when a
// replayed reasoning item cannot be decrypted. It is matched as a substring of
// the error body so any envelope the backend wraps it in is recognised.
var codexInvalidCiphertextCode = []byte("invalid_encrypted_content")

// codexCiphertextRefusalPieces are the message fragments the same refusal
// carries when the backend omits the code entirely, which it does for some
// replies ("The encrypted content could not be verified. Reason: Encrypted
// content could not be decrypted or parsed."). Any of them, together with
// "encrypted content", is the refusal; matching the code alone left those
// answers failing a turn that a retry would have saved.
var codexCiphertextRefusalPieces = [][]byte{
	[]byte("could not be decrypted"),
	[]byte("could not be verified"),
	[]byte("decrypted or parsed"),
	[]byte("could not be decoded"),
}

// isCodexCiphertextRefusal reports whether an upstream error body is the
// refusal to read replayed reasoning ciphertext.
func isCodexCiphertextRefusal(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if bytes.Contains(body, codexInvalidCiphertextCode) {
		return true
	}
	lower := bytes.ToLower(body)
	if !bytes.Contains(lower, []byte("encrypted content")) && !bytes.Contains(lower, []byte("encrypted function output content")) {
		return false
	}
	for _, piece := range codexCiphertextRefusalPieces {
		if bytes.Contains(lower, piece) {
			return true
		}
	}
	return false
}

// codexErrorPeekBytes bounds how much of a 400 body is read to look for the code.
// The code sits at the start of the error object.
const codexErrorPeekBytes = 64 << 10

// doCodexResponses sends one prepared POST to the Codex upstream.
//
// It owns four things that must agree about what was actually sent:
//
//   - compression: the body leaves as zstd when the ChatGPT backend expects it
//     (codex_request_zstd.go), while the request log keeps the plain JSON;
//   - the log entry itself, written here so it carries the final headers
//     (Content-Encoding included) and the body exactly as built, including the
//     prompt_cache_key the request helper added;
//   - the one retry after `invalid_encrypted_content`: when the upstream refuses
//     replayed reasoning it cannot read, the request is sent again without that
//     reasoning instead of failing a turn the model could have answered;
//   - the shape of a request refused with a 400 that names no error code, which
//     is kept for diagnosis because the body itself is not (codex_request_shape.go).
//
// fallbackBody is logged when the request body cannot be read back.
//
// Whatever comes back, the quota windows it reports are passed on to the
// scheduler (codex_rate_limits.go). That is done here, once, for every kind of
// Responses call, and only for the answer the caller actually receives.
func (e *CodexExecutor) doCodexResponses(execCtx *ExecutionContext, recorder UpstreamRecorder, httpReq *http.Request, fallbackBody []byte) (*http.Response, error) {
	resp, err := e.sendCodexResponses(execCtx, recorder, httpReq, fallbackBody)
	if err == nil {
		observeCodexRateLimits(execCtx.Context, execCtx.Auth, httpReq.URL, resp)
	}
	return resp, err
}

func (e *CodexExecutor) sendCodexResponses(execCtx *ExecutionContext, recorder UpstreamRecorder, httpReq *http.Request, fallbackBody []byte) (*http.Response, error) {
	auth := execCtx.Auth
	plain := codexRequestPlainBody(httpReq)
	if plain == nil {
		plain = fallbackBody
	}
	compressCodexRequest(e.cfg, auth, httpReq, plain)
	recorder.RecordRequest(httpReq.URL.String(), httpReq.Method, httpReq.Header.Clone(), plain)

	httpClient := execCtx.HTTPClient(0)
	resp, err := httpClient.Do(httpReq) //nolint:bodyclose // returned to the caller, who owns closing it.
	if err != nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
		return resp, err
	}

	peek, err := peekCodexErrorBody(resp)
	if err != nil || !isCodexCiphertextRefusal(peek) {
		if err == nil {
			if isCodexServiceTierRefusal(peek) {
				if retryResp, ok := e.resendCodexWithoutServiceTier(execCtx, recorder, httpReq, plain, resp, peek, httpClient); ok {
					return retryResp, nil
				}
			}
			// A 400 that names no error code explains nothing, so the shape of what
			// was sent is the only evidence there will be of why it was refused.
			recordCodexUnexplainedBadRequest(execCtx, httpReq, plain, peek, false)
		}
		return resp, nil
	}
	stripped, dropped := dropCodexReasoningItems(plain, anyCodexCiphertext)
	stripped, droppedCompaction := dropCodexCompactionItems(stripped)
	// Nothing to strip means the refusal is about something else: hand the
	// upstream's answer back instead of repeating the same request.
	if dropped == 0 && droppedCompaction == 0 {
		return resp, nil
	}
	logWithRequestID(execCtx.Context).Infof("codex executor: upstream rejected replayed ciphertext (invalid_encrypted_content); retrying once without %d encrypted item(s)/part(s) and %d compaction item(s)", dropped, droppedCompaction)
	// Keep the refused attempt in the request log with its answer, so the log
	// shows why one request went out twice.
	recorder.RecordResponseMetadata(resp.StatusCode, resp.Header.Clone())
	recorder.AppendResponseChunk(peek)
	_ = resp.Body.Close()

	retry := httpReq.Clone(httpReq.Context())
	retry.Header.Del("Content-Encoding")
	setCodexRequestBody(retry, stripped)
	compressCodexRequest(e.cfg, auth, retry, stripped)
	recorder.RecordRequest(retry.URL.String(), retry.Method, retry.Header.Clone(), stripped)
	retryResp, err := httpClient.Do(retry) //nolint:bodyclose // returned to the caller, who owns closing it.
	if err != nil || retryResp == nil || retryResp.StatusCode != http.StatusBadRequest {
		return retryResp, err
	}
	// Refused again, and this answer is the one the attempt ends with: its shape
	// is the body that went out without the reasoning, marked as such.
	if retryPeek, errPeek := peekCodexErrorBody(retryResp); errPeek == nil {
		recordCodexUnexplainedBadRequest(execCtx, retry, stripped, retryPeek, true)
	}
	return retryResp, nil
}

// peekCodexErrorBody reads the start of a 400 body and puts it back, so the
// caller still gets the body it would have had whatever is done with the prefix:
// the peeked bytes followed by whatever was not read.
func peekCodexErrorBody(resp *http.Response) ([]byte, error) {
	peek, err := io.ReadAll(io.LimitReader(resp.Body, codexErrorPeekBytes))
	resp.Body = &codexPeekedBody{Reader: io.MultiReader(bytes.NewReader(peek), resp.Body), closer: resp.Body}
	return peek, err
}

// codexPeekedBody serves a response body that has been partly read ahead.
type codexPeekedBody struct {
	io.Reader
	closer io.Closer
}

func (b *codexPeekedBody) Close() error { return b.closer.Close() }

// resendCodexWithoutServiceTier answers a service_tier refusal by sending the
// same request once more with the field removed. The tier comes from this
// gateway's policy, so the model is blamed for an edit the client never asked
// for; without the retry the account would also be parked as if it had failed.
//
// ok is false when there is nothing to strip (the refusal is about something
// else) or when the resend is itself refused, in which case the caller keeps the
// original answer.
func (e *CodexExecutor) resendCodexWithoutServiceTier(execCtx *ExecutionContext, recorder UpstreamRecorder, httpReq *http.Request, plain []byte, resp *http.Response, refusal []byte, httpClient *http.Client) (*http.Response, bool) {
	if len(plain) == 0 || !gjson.GetBytes(plain, "service_tier").Exists() {
		return nil, false
	}
	stripped := util.MutateTopLevelObject(plain, nil, []string{"service_tier"})
	if stripped == nil || bytes.Equal(stripped, plain) {
		return nil, false
	}
	logWithRequestID(execCtx.Context).Infof("codex executor: upstream refused service_tier %q; retrying once without it", gjson.GetBytes(plain, "service_tier").String())
	recorder.RecordResponseMetadata(resp.StatusCode, resp.Header.Clone())
	recorder.AppendResponseChunk(refusal)
	_ = resp.Body.Close()

	retry := httpReq.Clone(httpReq.Context())
	retry.Header.Del("Content-Encoding")
	setCodexRequestBody(retry, stripped)
	compressCodexRequest(e.cfg, execCtx.Auth, retry, stripped)
	recorder.RecordRequest(retry.URL.String(), retry.Method, retry.Header.Clone(), stripped)
	retryResp, err := httpClient.Do(retry) //nolint:bodyclose // returned to the caller, who owns closing it.
	if err != nil || retryResp == nil {
		return nil, false
	}
	if retryResp.StatusCode == http.StatusBadRequest {
		if retryPeek, errPeek := peekCodexErrorBody(retryResp); errPeek == nil {
			recordCodexUnexplainedBadRequest(execCtx, retry, stripped, retryPeek, true)
		}
	}
	return retryResp, true
}
