package executor

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	oauthsession "github.com/router-for-me/CLIProxyAPI/v6/internal/management/oauth/session"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/sjson"
)

const googleUltraPerUserQuotaSuffix = ":createPerUserQuota"

var (
	googleUltraRefreshesInPattern  = regexp.MustCompile(`(?i)refreshes in ((?:\d+\s+(?:days?|hours?|minutes?|seconds?)(?:,\s*|\s+and\s+)?)+)`)
	googleUltraDurationUnitPattern = regexp.MustCompile(`(?i)(\d+)\s+(days?|hours?|minutes?|seconds?)`)
)

// GoogleUltraExecutor executes per-user quota Interactions requests for Google AI Ultra OAuth credentials.
type GoogleUltraExecutor struct {
	cfg *config.Config
}

func NewGoogleUltraExecutor(cfg *config.Config) *GoogleUltraExecutor {
	return &GoogleUltraExecutor{cfg: cfg}
}

func (e *GoogleUltraExecutor) Identifier() string { return oauthsession.GoogleUltraProvider }

func googleUltraResolveCreds(auth *cliproxyauth.Auth) (baseURL, accessToken, refreshToken string, expiresAt time.Time) {
	baseURL = oauthsession.GoogleUltraDefaultBaseURL
	if auth == nil {
		return baseURL, "", "", time.Time{}
	}
	if auth.Attributes != nil {
		if u := strings.TrimSpace(auth.Attributes["base_url"]); u != "" {
			baseURL = strings.TrimRight(u, "/")
		}
	}
	if auth.Metadata != nil {
		if u, ok := auth.Metadata["base_url"].(string); ok && strings.TrimSpace(u) != "" {
			baseURL = strings.TrimRight(strings.TrimSpace(u), "/")
		}
		if at, ok := auth.Metadata["access_token"].(string); ok && strings.TrimSpace(at) != "" {
			accessToken = strings.TrimSpace(at)
		}
		if rt, ok := auth.Metadata["refresh_token"].(string); ok && strings.TrimSpace(rt) != "" {
			refreshToken = strings.TrimSpace(rt)
		}
		if expRaw, ok := auth.Metadata["expired"].(string); ok && strings.TrimSpace(expRaw) != "" {
			if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(expRaw)); err == nil {
				expiresAt = parsed
			}
		}
	}
	return baseURL, accessToken, refreshToken, expiresAt
}

func (e *GoogleUltraExecutor) ensureFreshAuth(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	_, accessToken, refreshToken, expiresAt := googleUltraResolveCreds(auth)
	needsRefresh := accessToken == "" || (!expiresAt.IsZero() && time.Until(expiresAt) < 2*time.Minute)
	if !needsRefresh || refreshToken == "" {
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

func resolveGoogleUltraInteractionsEndpoint(auth *cliproxyauth.Auth) string {
	baseURL, _, _, _ := googleUltraResolveCreds(auth)
	base := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(strings.ToLower(base), "/"+glAPIVersion) {
		return base + "/interactions" + googleUltraPerUserQuotaSuffix
	}
	return fmt.Sprintf("%s/%s/interactions%s", base, glAPIVersion, googleUltraPerUserQuotaSuffix)
}

func applyGoogleUltraHeaders(req *http.Request, auth *cliproxyauth.Auth, accessToken, clientVersion string, stream bool) {
	if req == nil {
		return
	}
	if auth != nil {
		util.ApplyCustomHeadersFromAttrs(req, auth.Attributes)
	}
	// Strip forbidden/conflicting auth & DPoP headers per v8.1.27 Google AI Ultra wire spec.
	req.Header.Del("x-goog-api-key")
	req.Header.Del("x-goog-user-project")
	req.Header.Del("DPoP")

	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Api-Revision", GeminiInteractionsAPIRevision)
	if ver := strings.TrimSpace(clientVersion); ver != "" {
		req.Header.Set("X-Goog-Api-Client", ver)
		req.Header.Set("User-Agent", ver)
	}
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
}

func parseGoogleUltraRefreshesIn(text string) time.Duration {
	match := googleUltraRefreshesInPattern.FindStringSubmatch(text)
	if len(match) < 2 {
		return 0
	}
	units := googleUltraDurationUnitPattern.FindAllStringSubmatch(match[1], -1)
	var total time.Duration
	for _, u := range units {
		if len(u) < 3 {
			continue
		}
		n, err := strconv.ParseInt(u[1], 10, 64)
		if err != nil || n <= 0 {
			continue
		}
		switch strings.ToLower(u[2]) {
		case "day", "days":
			total += time.Duration(n) * 24 * time.Hour
		case "hour", "hours":
			total += time.Duration(n) * time.Hour
		case "minute", "minutes":
			total += time.Duration(n) * time.Minute
		case "second", "seconds":
			total += time.Duration(n) * time.Second
		}
	}
	return total
}

func googleUltraStatusError(code int, header http.Header, body []byte) error {
	hdr := failureHeaders(header)
	if code == http.StatusTooManyRequests {
		if wait := parseGoogleUltraRefreshesIn(string(body)); wait > 0 {
			if hdr == nil {
				hdr = make(http.Header)
			}
			if strings.TrimSpace(hdr.Get("Retry-After")) == "" {
				secs := int64(wait.Seconds())
				if secs < 1 {
					secs = 1
				}
				hdr.Set("Retry-After", strconv.FormatInt(secs, 10))
			}
		}
	}
	return statusErr{code: code, msg: string(body), headers: hdr}
}

func buildGoogleUltraInteractionsBody(modelName string, geminiBody []byte, stream bool) ([]byte, error) {
	body, err := convertGeminiRequestToInteractions(modelName, geminiBody, stream)
	if err != nil {
		return nil, err
	}
	body, _ = sjson.SetBytes(body, "store", false)
	body, _ = sjson.DeleteBytes(body, "service_tier")
	return body, nil
}

func (e *GoogleUltraExecutor) clientVersion() string {
	if e != nil && e.cfg != nil {
		_, _, ver := e.cfg.GoogleUltraClientSettings()
		return strings.TrimSpace(ver)
	}
	return ""
}

func (e *GoogleUltraExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	_, accessToken, _, _ := googleUltraResolveCreds(auth)
	applyGoogleUltraHeaders(req, auth, accessToken, e.clientVersion(), false)
	return nil
}

func (e *GoogleUltraExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("google-ultra executor: request is nil")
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

func (e *GoogleUltraExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	if opts.Alt == "responses/compact" {
		return resp, statusErr{code: http.StatusNotImplemented, msg: "/responses/compact not supported"}
	}
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return resp, err
	}
	_, accessToken, _, _ := googleUltraResolveCreds(fresh)
	if accessToken == "" {
		return resp, statusErr{code: http.StatusUnauthorized, msg: "google-ultra: missing access token"}
	}

	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, fresh, req, opts, ExecutionOptions{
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

	body, err := buildGoogleUltraInteractionsBody(execCtx.BaseModel, geminiBody, false)
	if err != nil {
		return resp, err
	}

	endpoint := resolveGoogleUltraInteractionsEndpoint(fresh)
	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return resp, err
	}
	applyGoogleUltraHeaders(httpReq, fresh, accessToken, e.clientVersion(), false)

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
			log.Errorf("google-ultra executor: close response body error: %v", errClose)
		}
	}()
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		recorder.AppendResponseChunk(b)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), string(b))
		err = googleUltraStatusError(httpResp.StatusCode, httpResp.Header, b)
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

func (e *GoogleUltraExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, err error) {
	if opts.Alt == "responses/compact" {
		return nil, statusErr{code: http.StatusNotImplemented, msg: "/responses/compact not supported"}
	}
	fresh, err := e.ensureFreshAuth(ctx, auth)
	if err != nil {
		return nil, err
	}
	_, accessToken, _, _ := googleUltraResolveCreds(fresh)
	if accessToken == "" {
		return nil, statusErr{code: http.StatusUnauthorized, msg: "google-ultra: missing access token"}
	}

	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, fresh, req, opts, ExecutionOptions{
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

	body, err := buildGoogleUltraInteractionsBody(execCtx.BaseModel, geminiBody, true)
	if err != nil {
		return nil, err
	}

	endpoint := resolveGoogleUltraInteractionsEndpoint(fresh)
	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	applyGoogleUltraHeaders(httpReq, fresh, accessToken, e.clientVersion(), true)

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
		err = googleUltraStatusError(httpResp.StatusCode, httpResp.Header, b)
		return nil, err
	}

	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("google-ultra executor: close stream body error: %v", errClose)
			}
		}()
		streamInteractionsSSEToClient(execCtx, req, opts, geminiBody, httpResp.Body, recorder, reporter, out)
	}()
	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

func (e *GoogleUltraExecutor) CountTokens(_ context.Context, _ *cliproxyauth.Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, statusErr{code: http.StatusNotImplemented, msg: "countTokens is not supported for google-ultra"}
}

func (e *GoogleUltraExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	if auth == nil {
		return nil, nil
	}
	_, _, refreshToken, _ := googleUltraResolveCreds(auth)
	if refreshToken == "" {
		return auth, nil
	}
	var clientID, clientSecret string
	if e.cfg != nil {
		clientID, clientSecret, _ = e.cfg.GoogleUltraClientSettings()
	}
	if clientID == "" || clientSecret == "" {
		return auth, oauthsession.ErrGoogleUltraNotConfigured
	}
	client := newProxyAwareHTTPClient(ctx, e.cfg, auth, 30*time.Second)
	tok, err := oauthsession.RefreshGoogleUltraToken(ctx, client, oauthsession.GoogleUltraTokenURL, clientID, clientSecret, refreshToken)
	if err != nil {
		return nil, err
	}
	updated := auth.Clone()
	if updated.Metadata == nil {
		updated.Metadata = make(map[string]any)
	}
	now := time.Now()
	expired := ""
	if tok.ExpiresIn > 0 {
		expired = now.Add(time.Duration(tok.ExpiresIn) * time.Second).UTC().Format(time.RFC3339)
	}
	updated.Metadata["access_token"] = tok.AccessToken
	if strings.TrimSpace(tok.RefreshToken) != "" {
		updated.Metadata["refresh_token"] = strings.TrimSpace(tok.RefreshToken)
	}
	if expired != "" {
		updated.Metadata["expired"] = expired
	}
	updated.Metadata["last_refresh"] = now.UTC().Format(time.RFC3339)
	if ts, ok := updated.Storage.(*oauthsession.GoogleUltraTokenStorage); ok && ts != nil {
		ts.AccessToken = tok.AccessToken
		if strings.TrimSpace(tok.RefreshToken) != "" {
			ts.RefreshToken = strings.TrimSpace(tok.RefreshToken)
		}
		ts.Expired = expired
		ts.LastRefresh = now.UTC().Format(time.RFC3339)
	}
	return updated, nil
}
