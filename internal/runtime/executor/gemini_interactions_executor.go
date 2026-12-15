package executor

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
)

// GeminiInteractionsExecutor executes requests against Google's native
// /v1beta/interactions endpoint using interactions-api-key credentials.
type GeminiInteractionsExecutor struct {
	cfg *config.Config
}

func NewGeminiInteractionsExecutor(cfg *config.Config) *GeminiInteractionsExecutor {
	return &GeminiInteractionsExecutor{cfg: cfg}
}

func (e *GeminiInteractionsExecutor) Identifier() string { return "gemini-interactions" }

func (e *GeminiInteractionsExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	apiKey, _ := geminiCreds(auth)
	if apiKey != "" {
		req.Header.Set("x-goog-api-key", apiKey)
		req.Header.Del("Authorization")
	} else {
		req.Header.Del("x-goog-api-key")
		req.Header.Del("Authorization")
	}
	applyGeminiHeaders(req, auth)
	req.Header.Set("Api-Revision", GeminiInteractionsAPIRevision)
	return nil
}

func (e *GeminiInteractionsExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("gemini-interactions executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	httpReq := req.WithContext(ctx)
	if err := e.PrepareRequest(httpReq, auth); err != nil {
		return nil, err
	}
	return newProxyAwareHTTPClient(ctx, e.cfg, auth, 0).Do(httpReq)
}

func (e *GeminiInteractionsExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	if opts.Alt == "responses/compact" {
		return resp, statusErr{code: http.StatusNotImplemented, msg: "/responses/compact not supported"}
	}
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat:      sdktranslator.FormatGemini,
		TranslateAsStream: false,
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	geminiBody, originalTranslated := execCtx.TranslateRequestPair(req.Payload)
	geminiBody, err = thinking.ApplyThinking(geminiBody, req.Model, execCtx.SourceFormat.String(), sdktranslator.FormatGemini.String(), "gemini")
	if err != nil {
		return resp, err
	}
	geminiBody = execCtx.ApplyPayloadConfig(geminiBody, originalTranslated)

	body, err := convertGeminiRequestToInteractions(execCtx.BaseModel, geminiBody, false)
	if err != nil {
		return resp, err
	}

	endpoint := resolveGeminiInteractionsEndpoint(auth, "")
	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return resp, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	_ = e.PrepareRequest(httpReq, auth)

	recorder := execCtx.Recorder()
	recorder.RecordRequest(endpoint, http.MethodPost, httpReq.Header.Clone(), body)

	httpResp, err := execCtx.HTTPClient(0).Do(httpReq)
	if err != nil {
		recorder.RecordResponseError(err)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), err.Error())
		return resp, err
	}
	defer func() {
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("gemini-interactions executor: close response body error: %v", errClose)
		}
	}()
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		recorder.AppendResponseChunk(b)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), string(b))
		err = statusErr{code: httpResp.StatusCode, msg: string(b), headers: failureHeaders(httpResp.Header)}
		return resp, err
	}
	data, err := readUpstreamResponseBody(e.Identifier(), httpResp.Body)
	if err != nil {
		recorder.RecordResponseError(err)
		return resp, err
	}
	recorder.AppendResponseChunk(data)

	geminiResp := convertInteractionsNonStreamToGemini(execCtx.BaseModel, data)
	reporter.publish(execCtx.Context, parseGeminiUsage(geminiResp))
	var param any
	out := sdktranslator.TranslateNonStream(execCtx.Context, sdktranslator.FormatGemini, execCtx.SourceFormat, req.Model, opts.OriginalRequest, geminiBody, geminiResp, &param)
	return cliproxyexecutor.Response{Payload: []byte(out), Headers: httpResp.Header.Clone()}, nil
}

func (e *GeminiInteractionsExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, err error) {
	if opts.Alt == "responses/compact" {
		return nil, statusErr{code: http.StatusNotImplemented, msg: "/responses/compact not supported"}
	}
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat:      sdktranslator.FormatGemini,
		TranslateAsStream: true,
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	geminiBody, originalTranslated := execCtx.TranslateRequestPair(req.Payload)
	geminiBody, err = thinking.ApplyThinking(geminiBody, req.Model, execCtx.SourceFormat.String(), sdktranslator.FormatGemini.String(), "gemini")
	if err != nil {
		return nil, err
	}
	geminiBody = execCtx.ApplyPayloadConfig(geminiBody, originalTranslated)

	body, err := convertGeminiRequestToInteractions(execCtx.BaseModel, geminiBody, true)
	if err != nil {
		return nil, err
	}

	endpoint := resolveGeminiInteractionsEndpoint(auth, "")
	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	_ = e.PrepareRequest(httpReq, auth)

	recorder := execCtx.Recorder()
	recorder.RecordRequest(endpoint, http.MethodPost, httpReq.Header.Clone(), body)

	//nolint:bodyclose // closed in streaming goroutine
	httpResp, err := execCtx.HTTPClient(0).Do(httpReq)
	if err != nil {
		recorder.RecordResponseError(err)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), err.Error())
		return nil, err
	}
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		_ = httpResp.Body.Close()
		recorder.AppendResponseChunk(b)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), string(b))
		err = statusErr{code: httpResp.StatusCode, msg: string(b), headers: failureHeaders(httpResp.Header)}
		return nil, err
	}

	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("gemini-interactions executor: close stream body error: %v", errClose)
			}
		}()
		streamInteractionsSSEToClient(execCtx, req, opts, geminiBody, httpResp.Body, recorder, reporter, out)
	}()
	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

func (e *GeminiInteractionsExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return NewGeminiExecutor(e.cfg).CountTokens(ctx, auth, req, opts)
}

func (e *GeminiInteractionsExecutor) Refresh(_ context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	return auth, nil
}

func resolveGeminiInteractionsEndpoint(auth *cliproxyauth.Auth, suffix string) string {
	base := strings.TrimRight(resolveGeminiBaseURL(auth), "/")
	if strings.HasSuffix(strings.ToLower(base), "/"+glAPIVersion) {
		return base + "/interactions" + suffix
	}
	return fmt.Sprintf("%s/%s/interactions%s", base, glAPIVersion, suffix)
}

func streamInteractionsSSEToClient(
	execCtx *ExecutionContext,
	req cliproxyexecutor.Request,
	opts cliproxyexecutor.Options,
	geminiBody []byte,
	bodyReader io.Reader,
	recorder UpstreamRecorder,
	reporter *usageReporter,
	out chan<- cliproxyexecutor.StreamChunk,
) {
	scanner := bufio.NewScanner(bodyReader)
	scanner.Buffer(nil, streamScannerBuffer)
	translator := newInteractionsStreamTranslator(execCtx.BaseModel)
	var param any
	sawTerminal := false

	for scanner.Scan() {
		line := scanner.Bytes()
		recorder.AppendResponseChunk(line)
		trimmed := bytes.TrimSpace(line)
		if !bytes.HasPrefix(trimmed, dataTag) {
			continue
		}
		rawEvent := bytes.TrimSpace(trimmed[len(dataTag):])
		geminiChunk, usageDetail, terminal, streamErr := translator.pushSSEPayload(rawEvent)
		if streamErr != nil {
			recorder.RecordResponseError(streamErr)
			reporter.publishFailure(execCtx.Context)
			out <- cliproxyexecutor.StreamChunk{Err: streamErr}
			return
		}
		if usageDetail != nil {
			reporter.publish(execCtx.Context, *usageDetail)
		}
		if len(geminiChunk) > 0 {
			lines := sdktranslator.TranslateStream(execCtx.Context, sdktranslator.FormatGemini, execCtx.SourceFormat, req.Model, opts.OriginalRequest, geminiBody, geminiChunk, &param)
			for i := range lines {
				out <- cliproxyexecutor.StreamChunk{Payload: []byte(lines[i])}
			}
		}
		if terminal {
			sawTerminal = true
		}
	}

	if errScan := scanner.Err(); errScan != nil {
		recorder.RecordResponseError(errScan)
		reporter.publishFailure(execCtx.Context)
		out <- cliproxyexecutor.StreamChunk{Err: errScan}
		return
	}
	if !sawTerminal && execCtx.Context.Err() == nil {
		truncErr := statusErr{code: http.StatusBadGateway, msg: "Google Interactions stream ended before a terminal event"}
		recorder.RecordResponseError(truncErr)
		reporter.publishFailure(execCtx.Context)
		out <- cliproxyexecutor.StreamChunk{Err: truncErr}
		return
	}
	doneLines := sdktranslator.TranslateStream(execCtx.Context, sdktranslator.FormatGemini, execCtx.SourceFormat, req.Model, opts.OriginalRequest, geminiBody, []byte("[DONE]"), &param)
	for i := range doneLines {
		out <- cliproxyexecutor.StreamChunk{Payload: []byte(doneLines[i])}
	}
}
