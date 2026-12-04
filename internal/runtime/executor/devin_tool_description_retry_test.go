package executor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
	"google.golang.org/protobuf/encoding/protowire"
)

// devinToolDescriptions returns the description of every tool in the framed
// protobuf request (field 10 = tool, field 2 = description).
func devinToolDescriptions(t *testing.T, body []byte) []string {
	t.Helper()
	_, payload, errFrame := readConnectFrame(bytes.NewReader(body))
	if errFrame != nil {
		t.Fatalf("read connect frame: %v", errFrame)
	}
	fields := decodeDevinFields(t, payload)
	var out []string
	for _, tool := range fields[10] {
		toolFields := decodeDevinFields(t, tool)
		if len(toolFields[2]) == 0 {
			out = append(out, "")
			continue
		}
		out = append(out, string(toolFields[2][0]))
	}
	return out
}

// devinRefusalFrame is the end-stream frame the upstream sends when it will not
// accept the request as written.
func devinRefusalFrame(code, message string) []byte {
	return wrapConnectEnvelopeWithFlagForTest(
		connectFlagEndStream,
		[]byte(`{"error":{"code":"`+code+`","message":"`+message+`"}}`),
	)
}

func devinTextFrame(t *testing.T, text string) []byte {
	t.Helper()
	var frame []byte
	frame = protowire.AppendTag(frame, 3, protowire.BytesType)
	frame = protowire.AppendString(frame, text)
	frame = protowire.AppendTag(frame, 5, protowire.VarintType)
	frame = protowire.AppendVarint(frame, 2)
	return frame
}

// devinRequestWithTool is an OpenAI-shaped request whose translated Gemini body
// carries one function declaration with prose, the catalog shape Devin refuses.
func devinRequestWithTool(stream bool) cliproxyexecutor.Request {
	streaming := ""
	if stream {
		streaming = `"stream":true,`
	}
	return cliproxyexecutor.Request{
		Model: "swe-2",
		Payload: []byte(`{"model":"swe-2",` + streaming + `"messages":[{"role":"user","content":"ping"}],"tools":[` +
			`{"type":"function","function":{"name":"exec_command",` +
			`"description":"Runs a command in a PTY, returning output or a session ID for ongoing interaction.",` +
			`"parameters":{"type":"object","properties":{"cmd":{"type":"string"}},"required":["cmd"]}}}]}`),
	}
}

// resetDevinRefusedDescriptions clears the package-level refusal cache so tests
// do not inherit what an earlier case taught the executor.
func resetDevinRefusedDescriptions(t *testing.T) {
	t.Helper()
	devinRefusedDescriptionsMu.Lock()
	devinRefusedDescriptions = map[string]struct{}{}
	devinRefusesDescriptions = false
	devinRefusedDescriptionsMu.Unlock()
	t.Cleanup(func() {
		devinRefusedDescriptionsMu.Lock()
		devinRefusedDescriptions = map[string]struct{}{}
		devinRefusesDescriptions = false
		devinRefusedDescriptionsMu.Unlock()
	})
}

func TestDevinBodyWithoutToolDescriptions(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	body := []byte(`{"tools":[{"functionDeclarations":[{"name":"a","description":"prose","parameters":{"type":"object"}},{"name":"b","parameters":{"type":"object"}}]}]}`)
	stripped, ok := devinBodyWithoutToolDescriptions(body)
	if !ok {
		t.Fatal("expected the body to change")
	}
	if !gjson.ValidBytes(stripped) {
		t.Fatalf("stripped body is not JSON: %s", stripped)
	}
	if strings.Contains(string(stripped), "prose") {
		t.Fatalf("description survived: %s", stripped)
	}
	if !strings.Contains(string(stripped), `"name":"b"`) {
		t.Fatalf("declaration without prose was dropped: %s", stripped)
	}

	if _, ok := devinBodyWithoutToolDescriptions([]byte(`{"tools":[{"functionDeclarations":[{"name":"b"}]}]}`)); ok {
		t.Fatal("a body with no descriptions must report no change")
	}
	if _, ok := devinBodyWithoutToolDescriptions([]byte(`not json`)); ok {
		t.Fatal("invalid JSON must report no change")
	}
}

func TestDevinIsRequestLevelRefusal(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	if !devinIsRequestLevelRefusal(statusErr{code: http.StatusBadRequest, msg: "refused"}) {
		t.Fatal("a 400 must be retryable")
	}
	if devinIsRequestLevelRefusal(statusErr{code: http.StatusUnauthorized, msg: "bad token"}) {
		t.Fatal("a 401 must not be retried: it is a credential verdict")
	}
	if devinIsRequestLevelRefusal(errors.New("boom")) {
		t.Fatal("an untyped error must not be retried")
	}
}

func TestDevinStreamRetriesWithoutToolDescriptions(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	var secondDescriptions []string
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if attempts == 1 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				Body:       io.NopCloser(bytes.NewReader(devinRefusalFrame("permission_denied", "Unable to process request due to an MCP configuration issue."))),
			}, nil
		}
		secondDescriptions = devinToolDescriptions(t, body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinTextFrame(t, "po")),
		}, nil
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), devinRequestWithTool(true), opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var content strings.Builder
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		content.WriteString(gjson.GetBytes(chunk.Payload, "choices.0.delta.content").String())
	}
	if attempts != 2 {
		t.Fatalf("upstream attempts = %d, want 2", attempts)
	}
	if len(secondDescriptions) != 1 || secondDescriptions[0] != "" {
		t.Fatalf("retry still carried descriptions: %#v", secondDescriptions)
	}
	if got := content.String(); got != "po" {
		t.Fatalf("streamed content = %q", got)
	}
}

func TestDevinStreamKeepsCredentialRefusal(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       io.NopCloser(bytes.NewReader(devinRefusalFrame("unauthenticated", "invalid session token"))),
		}, nil
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	_, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), devinRequestWithTool(true), opts)
	if err == nil {
		t.Fatal("expected the credential refusal to surface")
	}
	var status statusErr
	if !errors.As(err, &status) || status.code != http.StatusUnauthorized {
		t.Fatalf("error = %v, want 401", err)
	}
	if attempts != 1 {
		t.Fatalf("upstream attempts = %d, want 1: a credential verdict must not be retried", attempts)
	}
}

func TestDevinExecuteRetriesWithoutToolDescriptions(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	var secondDescriptions []string
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if attempts == 1 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				Body:       io.NopCloser(bytes.NewReader(devinRefusalFrame("permission_denied", "Unable to process request due to an MCP configuration issue."))),
			}, nil
		}
		secondDescriptions = devinToolDescriptions(t, body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinTextFrame(t, "pong")),
		}, nil
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	resp, err := NewDevinExecutor(&config.Config{}).Execute(ctx, devinTestAuth("https://upstream.test"), devinRequestWithTool(false), opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("upstream attempts = %d, want 2", attempts)
	}
	if len(secondDescriptions) != 1 || secondDescriptions[0] != "" {
		t.Fatalf("retry still carried descriptions: %#v", secondDescriptions)
	}
	if got := gjson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "pong" {
		t.Fatalf("content = %q", got)
	}
}

// TestDevinStripsRememberedDescriptionsUpFront pins the point of the cache: the
// second turn of a Codex session must not spend a refused upstream call to
// relearn what the first turn already learned.
func TestDevinStripsRememberedDescriptionsUpFront(t *testing.T) {
	resetDevinRefusedDescriptions(t)

	var firstAttemptStripped []string
	attempts := 0
	refuse := true
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		descriptions := devinToolDescriptions(t, body)
		if refuse && attempts == 1 {
			firstAttemptStripped = descriptions
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				Body:       io.NopCloser(bytes.NewReader(devinRefusalFrame("permission_denied", "Unable to process request due to an MCP configuration issue."))),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinTextFrame(t, "pong")),
		}, nil
	}))

	executor := NewDevinExecutor(&config.Config{})
	auth := devinTestAuth("https://upstream.test")
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}

	// First turn: whole catalog, refused, retried without prose.
	if _, err := executor.Execute(ctx, auth, devinRequestWithTool(false), opts); err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("first turn attempts = %d, want 2", attempts)
	}
	if len(firstAttemptStripped) != 1 || firstAttemptStripped[0] == "" {
		t.Fatalf("first turn did not send the catalog whole: %#v", firstAttemptStripped)
	}

	// Second turn: same catalog, already known to be refused, sent stripped once.
	refuse = false
	attempts = 0
	if _, err := executor.Execute(ctx, auth, devinRequestWithTool(false), opts); err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if attempts != 1 {
		t.Fatalf("second turn attempts = %d, want 1: the remembered refusal must skip the probe", attempts)
	}
}

// TestDevinStreamRetriesEmptyFirstAttempt pins what the upstream does when the
// plan drops a request: HTTP 200 and then an immediately closed stream. That is
// not an answer, so the executor re-asks once instead of forwarding a reply that
// never completes (which the client reports as response_stream_incomplete).
func TestDevinStreamRetriesEmptyFirstAttempt(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				Body:       io.NopCloser(bytes.NewReader(nil)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinTextFrame(t, "po")),
		}, nil
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), devinRequestWithTool(true), opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var content strings.Builder
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		content.WriteString(gjson.GetBytes(chunk.Payload, "choices.0.delta.content").String())
	}
	if attempts != 2 {
		t.Fatalf("upstream attempts = %d, want 2", attempts)
	}
	if got := content.String(); got != "po" {
		t.Fatalf("streamed content = %q", got)
	}
}

// TestDevinStreamEmptyStreamSurfacesAnError pins the other half: when the retry
// is empty too, the client must be told the upstream dropped the request instead
// of receiving a reply that silently never completes.
func TestDevinStreamEmptyStreamSurfacesAnError(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       io.NopCloser(bytes.NewReader(nil)),
		}, nil
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), devinRequestWithTool(true), opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var streamErr error
	payloads := 0
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			streamErr = chunk.Err
			continue
		}
		payloads++
	}
	if streamErr == nil {
		t.Fatalf("empty stream produced no error (payloads = %d)", payloads)
	}
	var status statusErr
	if !errors.As(streamErr, &status) || status.code != http.StatusBadGateway {
		t.Fatalf("stream error = %v, want a 502 upstream error", streamErr)
	}
	if payloads != 0 {
		t.Fatalf("payloads = %d, want none: an empty stream has nothing to say", payloads)
	}
	// One send, the peek-time retries, then the mid-flight reopen: only after
	// all of them is the client told the upstream produced nothing.
	if want := devinEmptyStreamRetries + devinEmptyStreamReopens + 1; attempts != want {
		t.Fatalf("upstream attempts = %d, want %d (one send plus the retry budgets)", attempts, want)
	}
}

// devinEmptyBody is the response the upstream sends when it drops the request:
// HTTP 200 with an empty body, which the frame reader reports as EOF.
func devinEmptyBody() io.ReadCloser { return io.NopCloser(bytes.NewReader(nil)) }

// TestDevinRetriesEmptyStreamAfterARefusalRetry covers the case the two budgets
// exist for: the catalog was refused, the retried stream then died before a
// frame, and the empty stream still has to be resent. Sharing one counter made
// the second failure final.
func TestDevinRetriesEmptyStreamAfterARefusalRetry(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		switch attempts {
		case 1:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				Body:       io.NopCloser(bytes.NewReader(devinRefusalFrame("permission_denied", "Unable to process request due to an MCP configuration issue."))),
			}, nil
		case 2:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				Body:       devinEmptyBody(),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				Body:       devinFrameReader(devinTextFrame(t, "po")),
			}, nil
		}
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), devinRequestWithTool(true), opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var content strings.Builder
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		content.WriteString(gjson.GetBytes(chunk.Payload, "choices.0.delta.content").String())
	}
	if attempts != 3 {
		t.Fatalf("upstream attempts = %d, want 3", attempts)
	}
	if got := content.String(); got != "po" {
		t.Fatalf("streamed content = %q", got)
	}
}

// TestDevinEmptyStreamRetriesAreBounded keeps a permanently dropping upstream
// from being resent forever.
func TestDevinEmptyStreamRetriesAreBounded(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinEmptyBody(),
		}, nil
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), devinRequestWithTool(true), opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var streamErr error
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			streamErr = chunk.Err
		}
	}
	if streamErr == nil {
		t.Fatal("expected the empty stream to surface once the retries are spent")
	}
	if want := devinEmptyStreamRetries + devinEmptyStreamReopens + 1; attempts != want {
		t.Fatalf("upstream attempts = %d, want %d", attempts, want)
	}
}

// TestDevinStreamSecondTurnSkipsTheRefusal pins the cache on the streaming path:
// once a catalog has been refused, the next turn must go out stripped on the
// first attempt instead of paying the refusal again.
func TestDevinStreamSecondTurnSkipsTheRefusal(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	refusals := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		for _, description := range devinToolDescriptions(t, body) {
			if description != "" && attempts <= 2 {
				refusals++
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/connect+proto"}},
					Body:       io.NopCloser(bytes.NewReader(devinRefusalFrame("permission_denied", "Unable to process request due to an MCP configuration issue."))),
				}, nil
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinTextFrame(t, "pong")),
		}, nil
	}))

	executor := NewDevinExecutor(&config.Config{})
	auth := devinTestAuth("https://upstream.test")
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}

	drain := func(stream *cliproxyexecutor.StreamResult) {
		t.Helper()
		for chunk := range stream.Chunks {
			if chunk.Err != nil {
				t.Fatalf("stream error: %v", chunk.Err)
			}
		}
	}
	first, err := executor.ExecuteStream(ctx, auth, devinRequestWithTool(true), opts)
	if err != nil {
		t.Fatalf("first ExecuteStream: %v", err)
	}
	drain(first)
	if attempts != 2 || refusals != 1 {
		t.Fatalf("first turn attempts=%d refusals=%d, want 2/1", attempts, refusals)
	}

	attempts, refusals = 0, 0
	second, err := executor.ExecuteStream(ctx, auth, devinRequestWithTool(true), opts)
	if err != nil {
		t.Fatalf("second ExecuteStream: %v", err)
	}
	drain(second)
	if attempts != 1 || refusals != 0 {
		t.Fatalf("second turn attempts=%d refusals=%d, want 1/0: the cache must skip the refused round trip", attempts, refusals)
	}
}

// TestDevinStripsNewProseAfterAnyRefusal pins what a changing catalog taught us:
// Codex's tool set grows and shrinks as MCP servers come and go, so remembering
// only the refused sentences made every new tool's prose pay the refusal again.
// Once the upstream has refused any prose, none is sent.
func TestDevinStripsNewProseAfterAnyRefusal(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	devinRememberRefusedDescriptions([]byte(`{"tools":[{"functionDeclarations":[{"name":"exec_command","description":"Runs a command in a PTY."}]}]}`))

	body := []byte(`{"tools":[{"functionDeclarations":[{"name":"exec_command","description":"Runs a command in a PTY."},{"name":"write_stdin","description":"Writes to an open session."}]}]}`)
	stripped, ok := devinFormatBody(body)
	if !ok {
		t.Fatal("expected the fresh prose to be stripped once prose is refused")
	}
	if strings.Contains(string(stripped), "open session") || strings.Contains(string(stripped), "PTY") {
		t.Fatalf("prose survived: %s", stripped)
	}
	if !strings.Contains(string(stripped), "write_stdin") {
		t.Fatalf("the new tool was dropped instead of its prose: %s", stripped)
	}
}

// TestDevinReopensAStreamThatProducedNothing covers the drops that the peek-time
// retry cannot see: the upstream sends a frame the executor cannot turn into
// output, then closes. The client has an open response with no events in it, so
// reopening is invisible to it.
func TestDevinReopensAStreamThatProducedNothing(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			// An undecodable frame, then a clean end without any text: frames
			// arrived, so the peek-time retry stays out of it.
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				Body:       devinFrameReader([]byte{0xff, 0xff, 0xff}),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinTextFrame(t, "po")),
		}, nil
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), devinRequestWithTool(true), opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var content strings.Builder
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		content.WriteString(gjson.GetBytes(chunk.Payload, "choices.0.delta.content").String())
	}
	if attempts != 2 {
		t.Fatalf("upstream attempts = %d, want 2", attempts)
	}
	if got := content.String(); got != "po" {
		t.Fatalf("streamed content = %q", got)
	}
}

// TestDevinReopensAStreamThatDiedAfterLifecycleEvents covers the drop that made
// it to the client as "response_stream_incomplete": the stream opened, the
// translator emitted response.created, and the upstream closed before any text,
// reasoning or tool call. Only lifecycle events reached the client, so reopening
// costs it nothing.
func TestDevinReopensAStreamThatDiedAfterLifecycleEvents(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			// A frame with neither text nor a stop reason: the upstream started
			// the turn and dropped the connection.
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/connect+proto"}},
				// One empty data frame, then the end-stream frame: the upstream
				// started a turn that says nothing.
				Body: devinFrameReader([]byte{}),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinTextFrame(t, "po")),
		}, nil
	}))

	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}
	req := cliproxyexecutor.Request{
		Model: "swe-2",
		Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping","tools":[` +
			`{"type":"function","name":"exec_command",` +
			`"description":"Runs a command in a PTY, returning output or a session ID for ongoing interaction.",` +
			`"parameters":{"type":"object","properties":{"cmd":{"type":"string"}},"required":["cmd"]}}]}`),
	}
	result, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var content strings.Builder
	created := 0
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		payload := string(chunk.Payload)
		if strings.Contains(payload, "response.created") {
			created++
		}
		content.WriteString(payload)
	}
	if attempts < 2 {
		t.Fatalf("upstream attempts = %d, want the stream reopened", attempts)
	}
	if !strings.Contains(content.String(), "response.completed") {
		t.Fatalf("stream did not complete: %s", content.String())
	}
}

// TestDevinReportsATurnThatProducedNothing pins the end of the retry chain: an
// upstream that keeps answering with a stop frame and no content reaches the
// client as a retryable bad gateway, not as a stream that silently never
// completes (which the Responses tracker reports as a truncated reply and the
// client answers with five identical retries).
func TestDevinReportsATurnThatProducedNothing(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	attempts := 0
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       io.NopCloser(bytes.NewReader(wrapConnectEnvelopeWithFlagForTest(connectFlagEndStream, nil))),
		}, nil
	}))
	req := cliproxyexecutor.Request{Model: "swe-2", Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}
	res, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var streamErr error
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			streamErr = chunk.Err
		}
	}
	if streamErr == nil {
		t.Fatal("an empty turn must report itself instead of ending the stream quietly")
	}
	var status statusErr
	if !errors.As(streamErr, &status) || status.code != http.StatusBadGateway {
		t.Fatalf("stream error = %v, want a retryable 502", streamErr)
	}
	if want := devinEmptyStreamReopens + 1; attempts < want {
		t.Fatalf("upstream attempts = %d, want at least %d", attempts, want)
	}
}

// TestDevinStreamFramesEachEventAsAnSSEBlock guards the separator: the
// Responses translator answers with single-newline blocks, and concatenating
// them leaves a spec-following reader with one unterminated block for the whole
// stream (bytes=0 of "\n\n" in a 3KB reply).
func TestDevinStreamFramesEachEventAsAnSSEBlock(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinTextFrame(t, "po")),
		}, nil
	}))
	req := cliproxyexecutor.Request{Model: "swe-2", Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}
	res, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var all strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		all.Write(chunk.Payload)
	}
	stream := all.String()
	if !strings.Contains(stream, "\n\n") {
		t.Fatalf("no SSE block separator in the stream: %q", stream)
	}
	if strings.Contains(stream, "}}event:") || strings.Contains(stream, "}event:") {
		t.Fatalf("two events were concatenated without a blank line: %q", stream)
	}
	if !strings.Contains(stream, "response.completed") {
		t.Fatalf("stream did not complete: %q", stream)
	}
}

// TestDevinClosesOutATurnTheUpstreamCut checks the salvage path: the upstream
// sends text and then closes without a stop frame. The client keeps the text
// instead of retrying a reply that will not come again.
func TestDevinClosesOutATurnTheUpstreamCut(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		// Text, then EOF: no stop frame.
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       io.NopCloser(bytes.NewReader(wrapConnectEnvelope(devinTextFrame(t, "partial")))),
		}, nil
	}))
	req := cliproxyexecutor.Request{Model: "swe-2", Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}
	res, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var all strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		all.Write(chunk.Payload)
	}
	stream := all.String()
	if !strings.Contains(stream, "partial") {
		t.Fatalf("the text the upstream sent was lost: %q", stream)
	}
	if !strings.Contains(stream, "response.completed") {
		t.Fatalf("a cut turn must still be closed out: %q", stream)
	}
}

// TestDevinFinishesTheReplyOnAStopFrameWithoutText checks the chunk that
// finishes a Responses reply: the upstream's stop frame carries no text of its
// own, so geminiStreamChunk answers it with nothing and the reply never
// completes however much text arrived before it.
func TestDevinFinishesTheReplyOnAStopFrameWithoutText(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	var textThenStop []byte
	textThenStop = append(textThenStop, devinTextFrame(t, "answer")...)
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		// Text, then a stop frame with no parts, then the end of the stream.
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(textThenStop, devinStopOnlyFrame(t)),
		}, nil
	}))
	req := cliproxyexecutor.Request{Model: "swe-2", Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}
	res, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var all strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		all.Write(chunk.Payload)
	}
	stream := all.String()
	if !strings.Contains(stream, "answer") {
		t.Fatalf("the text was lost: %q", stream)
	}
	if !strings.Contains(stream, "response.completed") {
		t.Fatalf("the reply never completed: %q", stream)
	}
}

// devinStopOnlyFrame is a frame that carries a stop reason and no text.
func devinStopOnlyFrame(t *testing.T) []byte {
	t.Helper()
	var frame []byte
	frame = protowire.AppendTag(frame, 5, protowire.VarintType)
	frame = protowire.AppendVarint(frame, 2)
	return frame
}

// TestDevinFinishesAReplyThatEndsOnAToolCallStop checks the reason-10 stream: a
// turn that ends with the tool-call stop reason and then EOF still has to
// finish its Responses reply, or a 290-delta answer reaches the client as a
// truncated one.
func TestDevinFinishesAReplyThatEndsOnAToolCallStop(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	var textFrame []byte
	textFrame = append(textFrame, devinTextFrame(t, "long answer")...)
	var toolStop []byte
	toolStop = protowire.AppendTag(toolStop, 5, protowire.VarintType)
	toolStop = protowire.AppendVarint(toolStop, 10)
	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(textFrame, toolStop),
		}, nil
	}))
	req := cliproxyexecutor.Request{Model: "swe-2", Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}
	res, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var all strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		all.Write(chunk.Payload)
	}
	if stream := all.String(); !strings.Contains(stream, "response.completed") {
		t.Fatalf("the reply never completed: %q", stream)
	}
}

// TestDevinFlushesToolCallsBeforeCompleting pins the ordering that keeps an
// agent turn alive: a stop frame that arrives with calls waiting must not be
// turned into a finishing chunk first, or the reply completes and the client
// ends the task without running them.

// devinOpenTextFrame streams text without ending the turn: a real turn keeps
// going until the stop frame arrives.
func devinOpenTextFrame(t *testing.T, text string) []byte {
	t.Helper()
	var frame []byte
	frame = protowire.AppendTag(frame, 3, protowire.BytesType)
	frame = protowire.AppendString(frame, text)
	return frame
}
func TestDevinFlushesToolCallsBeforeCompleting(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	var callFrame []byte
	var toolCall []byte
	toolCall = protowire.AppendTag(toolCall, 1, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, "call-1")
	toolCall = protowire.AppendTag(toolCall, 2, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, "echo")
	toolCall = protowire.AppendTag(toolCall, 3, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, `{"text":"hi"}`)
	callFrame = protowire.AppendTag(callFrame, 6, protowire.BytesType)
	callFrame = protowire.AppendBytes(callFrame, toolCall)
	callFrame = protowire.AppendTag(callFrame, 5, protowire.VarintType)
	callFrame = protowire.AppendVarint(callFrame, 10)

	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(devinOpenTextFrame(t, "let me check"), callFrame),
		}, nil
	}))
	req := cliproxyexecutor.Request{Model: "swe-2", Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse,
		OriginalRequest: []byte(`{"model":"swe-2","stream":true,"tools":[{"type":"function","name":"echo","parameters":{"type":"object"}}]}`)}
	res, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var all strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream error: %v", chunk.Err)
		}
		all.Write(chunk.Payload)
	}
	stream := all.String()
	callAt := strings.Index(stream, `"function_call"`)
	doneAt := strings.Index(stream, "response.completed")
	if callAt < 0 {
		t.Fatalf("the tool call never reached the client: %q", stream)
	}
	if doneAt < 0 {
		t.Fatalf("the reply never completed: %q", stream)
	}
	if callAt > doneAt {
		t.Fatalf("the reply completed before the tool call was flushed: %q", stream)
	}
}

// TestDevinDeliversAToolCallOnlyTurn covers the shape that made every agent
// step look like an empty reply: the upstream answered with a tool call and
// nothing else (text=0B tools=1). The turn is not empty, so the call has to
// reach the client instead of an "upstream produced nothing" error.
func TestDevinDeliversAToolCallOnlyTurn(t *testing.T) {
	resetDevinRefusedDescriptions(t)
	var toolCall []byte
	toolCall = protowire.AppendTag(toolCall, 1, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, "call-1")
	toolCall = protowire.AppendTag(toolCall, 2, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, "echo")
	toolCall = protowire.AppendTag(toolCall, 3, protowire.BytesType)
	toolCall = protowire.AppendString(toolCall, `{"text":"hi"}`)
	callFrame := protowire.AppendTag(nil, 6, protowire.BytesType)
	callFrame = protowire.AppendBytes(callFrame, toolCall)
	callFrame = protowire.AppendTag(callFrame, 5, protowire.VarintType)
	callFrame = protowire.AppendVarint(callFrame, 10)

	ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/connect+proto"}},
			Body:       devinFrameReader(callFrame),
		}, nil
	}))
	req := cliproxyexecutor.Request{Model: "swe-2", Payload: []byte(`{"model":"swe-2","stream":true,"input":"ping"}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse,
		OriginalRequest: []byte(`{"model":"swe-2","stream":true,"tools":[{"type":"function","name":"echo","parameters":{"type":"object"}}]}`)}
	res, err := NewDevinExecutor(&config.Config{}).ExecuteStream(ctx, devinTestAuth("https://upstream.test"), req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	var all strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("a tool-call-only turn was reported as empty: %v", chunk.Err)
		}
		all.Write(chunk.Payload)
	}
	stream := all.String()
	if !strings.Contains(stream, `"function_call"`) {
		t.Fatalf("the tool call never reached the client: %q", stream)
	}
	if !strings.Contains(stream, "response.completed") {
		t.Fatalf("the reply never completed: %q", stream)
	}
}
