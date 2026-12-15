package executor

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	oauthsession "github.com/router-for-me/CLIProxyAPI/v6/internal/management/oauth/session"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
)

// CopilotExecutor executes requests against GitHub Copilot inference endpoints.
type CopilotExecutor struct {
	cfg *config.Config
}

func NewCopilotExecutor(cfg *config.Config) *CopilotExecutor {
	return &CopilotExecutor{cfg: cfg}
}

func (e *CopilotExecutor) Identifier() string { return oauthsession.CopilotProvider }

func copilotResolveCreds(auth *cliproxyauth.Auth) (baseURL, accessToken, githubToken string, expiresAt time.Time) {
	baseURL = oauthsession.CopilotDefaultAPI
	if auth == nil {
		return baseURL, "", "", time.Time{}
	}
	if auth.Attributes != nil {
		if u := strings.TrimSpace(auth.Attributes["base_url"]); u != "" && oauthsession.TrustedCopilotAPI(u) {
			baseURL = strings.TrimRight(u, "/")
		}
		if k := strings.TrimSpace(auth.Attributes["api_key"]); k != "" {
			accessToken = k
		}
	}
	if auth.Metadata != nil {
		if u, ok := auth.Metadata["base_url"].(string); ok && strings.TrimSpace(u) != "" && oauthsession.TrustedCopilotAPI(strings.TrimSpace(u)) {
			baseURL = strings.TrimRight(strings.TrimSpace(u), "/")
		}
		if at, ok := auth.Metadata["access_token"].(string); ok && strings.TrimSpace(at) != "" {
			accessToken = strings.TrimSpace(at)
		}
		if gt, ok := auth.Metadata["github_token"].(string); ok && strings.TrimSpace(gt) != "" {
			githubToken = strings.TrimSpace(gt)
		}
		if expRaw, ok := auth.Metadata["expired"].(string); ok && strings.TrimSpace(expRaw) != "" {
			if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(expRaw)); err == nil {
				expiresAt = parsed
			}
		}
	}
	return baseURL, accessToken, githubToken, expiresAt
}

func (e *CopilotExecutor) ensureFreshAuth(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	_, accessToken, githubToken, expiresAt := copilotResolveCreds(auth)
	needsRefresh := accessToken == "" || (!expiresAt.IsZero() && time.Until(expiresAt) < 2*time.Minute)
	if !needsRefresh || githubToken == "" {
		return auth, nil
	}
	refreshed, err := e.Refresh(ctx, auth)
	if err != nil {
		if accessToken != "" {
			return auth, nil
		}
		return nil, err
	}
	return refreshed, nil
}

func prepareCopilotCompatAuth(auth *cliproxyauth.Auth, payload []byte) *cliproxyauth.Auth {
	baseURL, token, _, _ := copilotResolveCreds(auth)
	cloned := &cliproxyauth.Auth{Provider: oauthsession.CopilotProvider}
	if auth != nil {
		cloned = auth.Clone()
	}
	if cloned.Attributes == nil {
		cloned.Attributes = make(map[string]string)
	}
	cloned.Attributes["base_url"] = baseURL
	if token != "" {
		cloned.Attributes["api_key"] = token
	}
	cloned.Attributes["header:User-Agent"] = oauthsession.CopilotCLIUserAgent
	cloned.Attributes["header:Editor-Version"] = oauthsession.CopilotCLIEditor
	cloned.Attributes["header:Copilot-Integration-Id"] = "copilot-sdk"
	cloned.Attributes["header:X-GitHub-Api-Version"] = "2026-09-21"
	cloned.Attributes["header:Openai-Intent"] = "conversation-edits"
	cloned.Attributes["header:X-Initiator"] = DetectCopilotInitiator(payload)
	if DetectCopilotVision(payload) {
		cloned.Attributes["header:Copilot-Vision-Request"] = "true"
	} else {
		delete(cloned.Attributes, "header:Copilot-Vision-Request")
	}
	return cloned
}

func applyCopilotWireHeaders(req *http.Request, auth *cliproxyauth.Auth, payload []byte, stream bool) {
	if req == nil {
		return
	}
	_, token, _, _ := copilotResolveCreds(auth)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", oauthsession.CopilotCLIUserAgent)
	req.Header.Set("Editor-Version", oauthsession.CopilotCLIEditor)
	req.Header.Set("Copilot-Integration-Id", "copilot-sdk")
	req.Header.Set("X-GitHub-Api-Version", "2026-09-21")
	req.Header.Set("Openai-Intent", "conversation-edits")
	req.Header.Set("X-Initiator", DetectCopilotInitiator(payload))
	if DetectCopilotVision(payload) {
		req.Header.Set("Copilot-Vision-Request", "true")
	}
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if auth != nil {
		util.ApplyCustomHeadersFromAttrs(req, auth.Attributes)
	}
}

func (e *CopilotExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	applyCopilotWireHeaders(req, auth, nil, false)
	return nil
}

func (e *CopilotExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("copilot executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return nil, err
	}
	httpReq := req.WithContext(ctx)
	if err := e.PrepareRequest(httpReq, fresh); err != nil {
		return nil, err
	}
	return newProxyAwareHTTPClient(ctx, e.cfg, fresh, 0).Do(httpReq)
}

func copilotShouldUseDirectResponses(req cliproxyexecutor.Request, opts cliproxyexecutor.Options) bool {
	return opts.SourceFormat == sdktranslator.FormatOpenAIResponse && LookupCopilotCompatRule(req.Model).Endpoint == "/responses"
}

func (e *CopilotExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	resolvedReq := req
	resolvedReq.Model = ResolveCopilotVirtualTierModel(req.Model)
	if copilotShouldUseDirectResponses(resolvedReq, opts) {
		return e.executeNativeResponses(ctx, fresh, resolvedReq, opts)
	}
	return NewOpenAICompatExecutor(oauthsession.CopilotProvider, e.cfg).Execute(ctx, prepareCopilotCompatAuth(fresh, req.Payload), resolvedReq, opts)
}

func (e *CopilotExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return nil, err
	}
	resolvedReq := req
	resolvedReq.Model = ResolveCopilotVirtualTierModel(req.Model)
	if copilotShouldUseDirectResponses(resolvedReq, opts) {
		return e.executeNativeResponsesStream(ctx, fresh, resolvedReq, opts)
	}
	return NewOpenAICompatExecutor(oauthsession.CopilotProvider, e.cfg).ExecuteStream(ctx, prepareCopilotCompatAuth(fresh, req.Payload), resolvedReq, opts)
}

func (e *CopilotExecutor) executeNativeResponses(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat:      sdktranslator.FormatOpenAIResponse,
		TranslateAsStream: false,
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	baseURL, _, _, _ := copilotResolveCreds(auth)
	endpoint := strings.TrimRight(baseURL, "/") + "/responses"
	body := NormalizeCopilotResponsesBody(execCtx.BaseModel, req.Payload, false)

	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return resp, err
	}
	applyCopilotWireHeaders(httpReq, auth, req.Payload, false)
	recorder := execCtx.Recorder()
	recorder.RecordRequest(endpoint, http.MethodPost, httpReq.Header.Clone(), body)

	httpResp, err := execCtx.HTTPClient(0).Do(httpReq)
	if err != nil {
		recorder.RecordResponseError(err)
		return resp, err
	}
	defer func() { _ = httpResp.Body.Close() }()
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		recorder.AppendResponseChunk(b)
		err = statusErr{code: httpResp.StatusCode, msg: string(b), headers: failureHeaders(httpResp.Header)}
		return resp, err
	}
	data, err := readUpstreamResponseBody(e.Identifier(), httpResp.Body)
	if err != nil {
		recorder.RecordResponseError(err)
		return resp, err
	}
	recorder.AppendResponseChunk(data)
	return cliproxyexecutor.Response{Payload: data, Headers: httpResp.Header.Clone()}, nil
}

func (e *CopilotExecutor) executeNativeResponsesStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, err error) {
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat:      sdktranslator.FormatOpenAIResponse,
		TranslateAsStream: true,
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	baseURL, _, _, _ := copilotResolveCreds(auth)
	endpoint := strings.TrimRight(baseURL, "/") + "/responses"
	body := NormalizeCopilotResponsesBody(execCtx.BaseModel, req.Payload, true)

	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	applyCopilotWireHeaders(httpReq, auth, req.Payload, true)
	recorder := execCtx.Recorder()
	recorder.RecordRequest(endpoint, http.MethodPost, httpReq.Header.Clone(), body)

	//nolint:bodyclose // closed in streaming goroutine
	httpResp, err := execCtx.HTTPClient(0).Do(httpReq)
	if err != nil {
		recorder.RecordResponseError(err)
		return nil, err
	}
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		_ = httpResp.Body.Close()
		recorder.AppendResponseChunk(b)
		err = statusErr{code: httpResp.StatusCode, msg: string(b), headers: failureHeaders(httpResp.Header)}
		return nil, err
	}

	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("copilot executor: close stream body error: %v", errClose)
			}
		}()
		scanner := bufio.NewScanner(httpResp.Body)
		scanner.Buffer(nil, streamScannerBuffer)
		for scanner.Scan() {
			line := scanner.Bytes()
			recorder.AppendResponseChunk(line)
			cloned := make([]byte, len(line)+1)
			copy(cloned, line)
			cloned[len(line)] = '\n'
			out <- cliproxyexecutor.StreamChunk{Payload: cloned}
		}
		if errScan := scanner.Err(); errScan != nil {
			recorder.RecordResponseError(errScan)
			out <- cliproxyexecutor.StreamChunk{Err: errScan}
		}
	}()
	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

func (e *CopilotExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	resolvedReq := req
	resolvedReq.Model = ResolveCopilotVirtualTierModel(req.Model)
	return NewOpenAICompatExecutor(oauthsession.CopilotProvider, e.cfg).CountTokens(ctx, prepareCopilotCompatAuth(fresh, req.Payload), resolvedReq, opts)
}

func (e *CopilotExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	if auth == nil {
		return nil, nil
	}
	_, _, githubToken, _ := copilotResolveCreds(auth)
	if githubToken == "" {
		return auth, nil
	}
	client := newProxyAwareHTTPClient(ctx, e.cfg, auth, 30*time.Second)
	exchanged, err := oauthsession.ExchangeCopilotToken(ctx, client, githubToken)
	if err != nil {
		return nil, err
	}
	updated := auth.Clone()
	if updated.Metadata == nil {
		updated.Metadata = make(map[string]any)
	}
	if updated.Attributes == nil {
		updated.Attributes = make(map[string]string)
	}
	baseURL := exchanged.ResolvedAPI()
	expired := time.Unix(exchanged.ExpiresAt, 0).UTC().Format(time.RFC3339)
	now := time.Now().UTC().Format(time.RFC3339)
	updated.Metadata["access_token"] = exchanged.Value
	updated.Metadata["expired"] = expired
	updated.Metadata["base_url"] = baseURL
	updated.Metadata["last_refresh"] = now
	updated.Attributes["base_url"] = baseURL
	if ts, ok := updated.Storage.(*oauthsession.CopilotTokenStorage); ok && ts != nil {
		ts.AccessToken = exchanged.Value
		ts.Expired = expired
		ts.BaseURL = baseURL
		ts.LastRefresh = now
	}
	return updated, nil
}
