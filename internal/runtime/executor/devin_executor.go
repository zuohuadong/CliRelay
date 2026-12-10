package executor

// Devin / Cognition executor.
//
// The upstream is a Connect-RPC service in front of Cognition's models: the
// request is a protobuf GetChatMessage (see devin_wire.go), the response is a
// stream of protobuf frames. Neither side speaks a JSON chat protocol, so this
// executor translates in two hops:
//
//	client protocol --(existing translators)--> Gemini body
//	Gemini body --(devin_payload.go)--> Devin prompts --> protobuf frames
//	Devin frames --(here)--> Gemini chunks --(existing translators)--> client
//
// Reusing the Gemini body as the hinge is what keeps this file about the Devin
// protocol instead of re-implementing four client protocols.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	coreusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
)

// DevinExecutor serves the Devin / Cognition provider.
type DevinExecutor struct {
	cfg *config.Config
}

// NewDevinExecutor creates a Devin executor.
func NewDevinExecutor(cfg *config.Config) *DevinExecutor {
	return &DevinExecutor{cfg: cfg}
}

// Identifier returns the provider key handled by this executor.
func (e *DevinExecutor) Identifier() string { return "devin" }

// PrepareRequest decorates the request with the Connect-RPC headers the shipping
// client sends.
func (e *DevinExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	token, _, _ := devinAuthCredentials(auth)
	if token != "" {
		// The upstream authenticates the wire with "Basic <token>-<token>"; the
		// session token also travels inside the protobuf metadata (field 1.3).
		req.Header.Set("Authorization", "Basic "+token+"-"+token)
	}
	req.Header.Set("Content-Type", "application/connect+proto")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("Accept", "*/*")
	if req.Header.Get("Sentry-Trace") == "" {
		req.Header.Set("Sentry-Trace", devinSentryTrace())
	}
	// The CLI suppresses the User-Agent entirely; an empty value stops net/http
	// from injecting "Go-http-client/1.1".
	req.Header["User-Agent"] = []string{""}
	if auth != nil {
		util.ApplyCustomHeadersFromAttrs(req, auth.Attributes)
	}
	return nil
}

// HttpRequest injects credentials and executes the request.
func (e *DevinExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("devin executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	httpReq := req.WithContext(ctx)
	if err := e.PrepareRequest(httpReq, auth); err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(httpReq)
}

// Refresh is a no-op: a Devin OAuth sign-in yields a permanent session token
// with no refresh token, so there is nothing to renew.
func (e *DevinExecutor) Refresh(_ context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	return auth, nil
}

// CountTokens is not offered by the upstream.
func (e *DevinExecutor) CountTokens(context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, statusErr{code: http.StatusNotImplemented, msg: "devin: countTokens is not supported upstream"}
}

// devinAuthCredentials reads the session token, upstream base URL and device seed
// off the credential.
func devinAuthCredentials(auth *cliproxyauth.Auth) (sessionToken, baseURL, deviceSeed string) {
	baseURL = devinDefaultBaseURL
	if auth == nil {
		return "", baseURL, ""
	}
	read := func(keys ...string) string {
		for _, key := range keys {
			if auth.Attributes != nil {
				if value := strings.TrimSpace(auth.Attributes[key]); value != "" {
					return value
				}
			}
			if auth.Metadata != nil {
				if value, ok := auth.Metadata[key].(string); ok && strings.TrimSpace(value) != "" {
					return strings.TrimSpace(value)
				}
			}
		}
		return ""
	}
	sessionToken = read("session_token", "api_key")
	if custom := read("base_url"); custom != "" {
		baseURL = custom
	}
	// The device fingerprint is derived from the account, so one credential keeps
	// presenting the same device instead of a new one per request.
	deviceSeed = read("user_id", "email", "user_name")
	if deviceSeed == "" {
		deviceSeed = auth.ID
	}
	return sessionToken, baseURL, deviceSeed
}

// configDevinBaseURL returns the operator override for the reasoning endpoint.
func (e *DevinExecutor) configDevinBaseURL() string {
	if e != nil && e.cfg != nil {
		if custom := strings.TrimSpace(e.cfg.Devin.BaseURL); custom != "" {
			return custom
		}
	}
	return ""
}

// configClientVersion returns the operator override for the client version.
func (e *DevinExecutor) configClientVersion() string {
	if e != nil && e.cfg != nil {
		return strings.TrimSpace(e.cfg.Devin.ClientVersion)
	}
	return ""
}

// sensitiveWordMatcher builds the obfuscation matcher from configuration. It is
// nil unless devin.sensitive-words names something.
func (e *DevinExecutor) sensitiveWordMatcher() *SensitiveWordMatcher {
	if e == nil || e.cfg == nil {
		return nil
	}
	return buildSensitiveWordMatcher(e.cfg.Devin.SensitiveWords)
}

// buildDevinUpstreamRequest encodes the body and the plan of one chat call.
type devinUpstreamRequest struct {
	url       string
	body      []byte
	modelUID  string
	sessionID string
}

// prepareUpstream builds the framed protobuf request for a Gemini-style body.
func (e *DevinExecutor) prepareUpstream(auth *cliproxyauth.Auth, model string, body []byte) (devinUpstreamRequest, error) {
	sessionToken, baseURL, deviceSeed := devinAuthCredentials(auth)
	if sessionToken == "" {
		return devinUpstreamRequest{}, statusErr{code: http.StatusUnauthorized, msg: "devin: missing session token"}
	}
	if custom := e.configDevinBaseURL(); custom != "" {
		baseURL = custom
	}

	promptReq := buildDevinPromptRequest(body)
	if len(promptReq.Prompts) == 0 {
		return devinUpstreamRequest{}, statusErr{code: http.StatusBadRequest, msg: "devin: request carries no prompt content"}
	}
	if promptReq.MaxTokens <= 0 {
		if info := registry.GetDevinModelConfig()[strings.ToLower(model)]; info != nil && info.MaxCompletionTokens > 0 {
			promptReq.MaxTokens = info.MaxCompletionTokens
		}
	}

	sessionID := devinSessionID(authID(auth), body)
	modelUID := devinModelUID(model, "", "")

	payload := buildDevinGetChatMessage(devinRequestParams{
		SessionToken:  sessionToken,
		DeviceSeed:    deviceSeed,
		ClientVersion: e.configClientVersion(),
		ModelUID:      modelUID,
		SystemPrompt:  promptReq.SystemPrompt,
		Prompts:       promptReq.Prompts,
		Tools:         promptReq.Tools,
		Temperature:   promptReq.Temperature,
		MaxTokens:     promptReq.MaxTokens,
		SessionID:     sessionID,
		CascadeID:     sessionID,
		Matcher:       e.sensitiveWordMatcher(),
	})

	return devinUpstreamRequest{
		url:       strings.TrimRight(baseURL, "/") + devinChatPath,
		body:      wrapConnectEnvelope(payload),
		modelUID:  modelUID,
		sessionID: sessionID,
	}, nil
}

func authID(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return ""
	}
	return auth.ID
}

// devinPendingFrame carries a frame a caller already read while checking for an
// immediate refusal.
type devinPendingFrame struct {
	flag    byte
	payload []byte
}

// openDevinUpstream builds and sends one upstream call.
//
// The non-2xx branch publishes the upstream body as failure content, which is
// why it takes the caller's payload: the description retry below calls this
// twice and both attempts have to show up in the request log.
func (e *DevinExecutor) openDevinUpstream(execCtx *ExecutionContext, auth *cliproxyauth.Auth, body, requestPayload []byte) (*http.Response, devinUpstreamRequest, error) {
	upstream, err := e.prepareUpstream(auth, execCtx.BaseModel, body)
	if err != nil {
		return nil, upstream, err
	}
	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, upstream.url, bytes.NewReader(upstream.body))
	if err != nil {
		return nil, upstream, err
	}
	if err = e.PrepareRequest(httpReq, auth); err != nil {
		return nil, upstream, err
	}
	httpResp, err := execCtx.HTTPClient(0).Do(httpReq)
	if err != nil {
		return nil, upstream, err
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("devin executor: close response body: %v", errClose)
		}
		execCtx.Reporter().publishFailureWithContent(execCtx.Context, string(requestPayload), string(b))
		return nil, upstream, devinStatusErr(httpResp.StatusCode, httpResp.Header, b)
	}
	return httpResp, upstream, nil
}

// devinToolDescriptionRetry answers the body to resend when err is the
// upstream's request-level refusal and the request still carried tool prose.
//
// Devin refuses some stock CLI tool descriptions outright: Codex's shell tools
// ("Runs a command in a PTY, returning output or a session ID for ongoing
// interaction.") draw "Unable to process request due to an MCP configuration
// issue." before the first byte, while the same tools with their names and
// parameter schemas but no prose are accepted. The upstream is validating the
// wording of the catalog, not the call, so one retry without the descriptions
// is enough; a second refusal is final and reported as it arrives.
func (e *DevinExecutor) devinToolDescriptionRetry(err error, sentBody []byte, alreadyRetried bool) ([]byte, bool) {
	if alreadyRetried || !devinIsRequestLevelRefusal(err) {
		return nil, false
	}
	return devinBodyWithoutToolDescriptions(sentBody)
}

// devinEmptyStreamRetries bounds how often a stream the upstream closed before
// any frame is resent. One is not enough: the drops come in bursts, and the
// client's own backoff then retries the whole turn five times with the same
// odds. Zero frames were emitted, so nothing the caller saw has to be undone.
const devinEmptyStreamRetries = 2

// devinEmptyStreamReopens bounds how often a stream that produced no output at
// all is reopened mid-flight. The client already holds the response, so this is
// the only way to hide such a drop; the cap keeps a permanently silent upstream
// from holding the connection open.
const devinEmptyStreamReopens = 1

// reopenDevinStream replaces the upstream response of a stream that has produced
// nothing yet.
func (e *DevinExecutor) reopenDevinStream(execCtx *ExecutionContext, auth *cliproxyauth.Auth, body, requestPayload []byte, resp **http.Response, upstream *devinUpstreamRequest) error {
	if resp != nil && *resp != nil && (*resp).Body != nil {
		if errClose := (*resp).Body.Close(); errClose != nil {
			log.Errorf("devin executor: close response body: %v", errClose)
		}
	}
	next, built, err := e.openDevinUpstream(execCtx, auth, body, requestPayload)
	if err != nil {
		return err
	}
	*resp = next
	*upstream = built
	return nil
}

// devinRetryPause waits before an empty-stream retry: the upstream has just
// dropped a connection, so an immediate resend tends to be dropped too.
func devinRetryPause(ctx context.Context, attempt int) {
	// Jittered: a client that retries a turn five times, multiplied by every
	// session doing the same, arrives in step. Spreading the resends breaks that
	// alignment without making any single retry noticeably slower.
	pause := time.Duration(150*(attempt+1))*time.Millisecond + time.Duration(rand.IntN(200))*time.Millisecond
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// devinIsRequestLevelRefusal reports whether err is the refusal the upstream
// sends when it will not accept the request as written. devinEndStreamError
// answers 400 for those and keeps 401 for credential verdicts.
func devinIsRequestLevelRefusal(err error) bool {
	var status statusErr
	if !errors.As(err, &status) {
		return false
	}
	return status.code == http.StatusBadRequest
}

// devinStreamClosedEmpty reports whether err is the upstream closing the stream
// before it sent a single frame.
func devinStreamClosedEmpty(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// devinEmptyStreamError describes a turn the upstream finished without any
// content, so the client is told the upstream produced nothing rather than
// receiving a stream that silently never completes. It is retryable: the next
// request usually does answer.
func devinEmptyStreamError(modelUID string) error {
	return statusErr{
		code: http.StatusBadGateway,
		msg:  fmt.Sprintf("devin: upstream finished the turn without any content for model %s; retry the request", modelUID),
	}
}

// devinRefusedDescriptions remembers the tool prose this upstream has already
// refused, so the second request of a session does not have to be refused again
// to learn what the first one taught us.
//
// It is package level on purpose: the refusal is a property of the upstream, not
// of one credential or one tenant, and a fresh executor per config reload would
// otherwise forget it on every reload.
var (
	devinRefusedDescriptionsMu  sync.Mutex
	devinRefusedDescriptions    = map[string]struct{}{}
	devinRefusedDescriptionsMax = 256
	// devinRefusesDescriptions records that this upstream objects to tool prose
	// at all, not to one phrasing of it. Codex's catalog changes shape as MCP
	// tools come and go, so remembering the refused sentences alone left every
	// catalog that added a tool paying the refusal again; once the upstream has
	// refused any prose, the prose is dropped before the first send.
	devinRefusesDescriptions bool
)

// devinToolDescriptionTexts lists the non-empty descriptions of the function
// declarations in body.
func devinToolDescriptionTexts(body []byte) []string {
	root, ok := devinDecodeBody(body)
	if !ok {
		return nil
	}
	var out []string
	for _, declaration := range devinFunctionDeclarations(root) {
		if description, ok := declaration["description"].(string); ok && strings.TrimSpace(description) != "" {
			out = append(out, description)
		}
	}
	return out
}

// devinToolNames lists the names of the function declarations in body. The
// prose is what the upstream refuses, so the names are what identifies the
// catalog in a log line without quoting the tool text.
func devinToolNames(body []byte) string {
	root, ok := devinDecodeBody(body)
	if !ok {
		return ""
	}
	names := make([]string, 0, 8)
	for _, declaration := range devinFunctionDeclarations(root) {
		if name, ok := declaration["name"].(string); ok && strings.TrimSpace(name) != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ",")
}

// devinRememberRefusedDescriptions records that the upstream refused this
// catalog, so later requests drop the prose before asking.
func devinRememberRefusedDescriptions(body []byte) {
	texts := devinToolDescriptionTexts(body)
	if len(texts) == 0 {
		return
	}
	devinRefusedDescriptionsMu.Lock()
	defer devinRefusedDescriptionsMu.Unlock()
	devinRefusesDescriptions = true
	if len(devinRefusedDescriptions) >= devinRefusedDescriptionsMax {
		return
	}
	for _, text := range texts {
		devinRefusedDescriptions[text] = struct{}{}
	}
}

// devinFormatBody drops the tool prose once the upstream has shown it objects to
// it, and reports whether anything was removed. It is the cheap path: the
// catalog is sent whole until the upstream refuses one.
func devinFormatBody(body []byte) ([]byte, bool) {
	root, ok := devinDecodeBody(body)
	if !ok {
		return body, false
	}
	devinRefusedDescriptionsMu.Lock()
	refusesAll := devinRefusesDescriptions
	if !refusesAll && len(devinRefusedDescriptions) == 0 {
		devinRefusedDescriptionsMu.Unlock()
		return body, false
	}
	removedAny := false
	for _, declaration := range devinFunctionDeclarations(root) {
		description, _ := declaration["description"].(string)
		_, refused := devinRefusedDescriptions[description]
		if !refusesAll && !refused {
			continue
		}
		if strings.TrimSpace(description) == "" {
			continue
		}
		delete(declaration, "description")
		removedAny = true
	}
	devinRefusedDescriptionsMu.Unlock()
	if !removedAny {
		return body, false
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		return body, false
	}
	return encoded, true
}

// devinBodyWithoutToolDescriptions drops the prose from every function
// declaration, keeping names and parameter schemas intact, and reports whether
// anything was removed.
func devinBodyWithoutToolDescriptions(body []byte) ([]byte, bool) {
	root, ok := devinDecodeBody(body)
	if !ok {
		return nil, false
	}
	removed := false
	for _, declaration := range devinFunctionDeclarations(root) {
		if description, ok := declaration["description"].(string); ok && strings.TrimSpace(description) != "" {
			delete(declaration, "description")
			removed = true
		}
	}
	if !removed {
		return nil, false
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

// devinDecodeBody decodes a translated Gemini request body, keeping numbers as
// json.Number so values the prompt is built from survive the round trip.
func devinDecodeBody(body []byte) (map[string]any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var root map[string]any
	if err := decoder.Decode(&root); err != nil {
		return nil, false
	}
	return root, true
}

// devinFunctionDeclarations flattens tools[].functionDeclarations[].
func devinFunctionDeclarations(root map[string]any) []map[string]any {
	tools, _ := root["tools"].([]any)
	var out []map[string]any
	for _, tool := range tools {
		toolMap, ok := tool.(map[string]any)
		if !ok {
			continue
		}
		declarations, _ := toolMap["functionDeclarations"].([]any)
		for _, declaration := range declarations {
			if declMap, ok := declaration.(map[string]any); ok {
				out = append(out, declMap)
			}
		}
	}
	return out
}

// Execute performs a non-streaming request.
func (e *DevinExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat: sdktranslator.FromString("gemini"),
	})
	reporter := execCtx.Reporter()

	body, _ := execCtx.TranslateRequestPair(req.Payload)
	if applied, errThinking := thinking.ApplyThinking(body, req.Model, execCtx.SourceFormat.String(), "gemini", e.Identifier()); errThinking == nil {
		body = applied
	}
	body = execCtx.ApplyPayloadConfig(body, body)

	sentBody, _ := devinFormatBody(body)
	// One turn at a time per session, exactly as for the streaming path: a
	// non-streaming turn that collides with the session's running turn makes the
	// upstream drop one of the two.
	releaseSession, errSession := acquireDevinSession(execCtx.Context, devinTurnGateKey(execCtx.Context, authID(auth), req.Payload, body), devinSessionWait)
	if errSession != nil {
		reporter.trackFailure(execCtx.Context, &errSession)
		return cliproxyexecutor.Response{}, errSession
	}
	defer releaseSession()
	var (
		httpResp *http.Response
		upstream devinUpstreamRequest
		agg      *devinAggregate
	)
	refusalRetried := false
	for {
		resp, built, errSend := e.openDevinUpstream(execCtx, auth, sentBody, req.Payload)
		if errSend != nil {
			reporter.trackFailure(execCtx.Context, &errSend)
			return cliproxyexecutor.Response{}, errSend
		}
		httpResp, upstream = resp, built
		var errRead error
		agg, errRead = readDevinFrames(httpResp.Body)
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("devin executor: close response body: %v", errClose)
		}
		if errRead == nil {
			break
		}
		// The upstream rejected the wording of the tool catalog, not the call:
		// resend once with the descriptions removed.
		if stripped, ok := e.devinToolDescriptionRetry(errRead, sentBody, refusalRetried); ok {
			log.Infof("devin executor: retrying without tool descriptions after %v (model=%s tools=%s)", errRead, req.Model, devinToolNames(body))
			// Learn the refusal before the retry so a retry that fails too still
			// spares every later request the refused round trip.
			devinRememberRefusedDescriptions(body)
			sentBody = stripped
			refusalRetried = true
			continue
		}
		reporter.trackFailure(execCtx.Context, &errRead)
		return cliproxyexecutor.Response{}, errRead
	}

	geminiPayload := agg.geminiResponse(upstream.modelUID)
	if agg.usage != nil {
		reporter.publish(execCtx.Context, usageDetailFromDevin(agg.usage))
	}
	var param any
	out := sdktranslator.TranslateNonStream(execCtx.Context, sdktranslator.FromString("gemini"), execCtx.SourceFormat, req.Model, opts.OriginalRequest, body, geminiPayload, &param)
	return cliproxyexecutor.Response{Payload: []byte(out), Headers: httpResp.Header.Clone()}, nil
}

// ExecuteStream performs a streaming request.
func (e *DevinExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat:      sdktranslator.FromString("gemini"),
		TranslateAsStream: true,
	})
	reporter := execCtx.Reporter()

	body, _ := execCtx.TranslateRequestPair(req.Payload)
	if applied, errThinking := thinking.ApplyThinking(body, req.Model, execCtx.SourceFormat.String(), "gemini", e.Identifier()); errThinking == nil {
		body = applied
	}
	body = execCtx.ApplyPayloadConfig(body, body)

	// The upstream answers this refusal as the first frame of an HTTP 200 stream,
	// so the retry has to happen before the caller is given one: a stream that
	// opens and then dies with only an error in it cannot be retried
	// transparently once the client already has its headers.
	sentBody, _ := devinFormatBody(body)
	// One turn at a time per upstream session: two concurrent turns of the same
	// session make the upstream drop one of them (see devin_session_gate.go).
	releaseSession, errSession := acquireDevinSession(execCtx.Context, devinTurnGateKey(execCtx.Context, authID(auth), req.Payload, body), devinSessionWait)
	if errSession != nil {
		reporter.trackFailure(execCtx.Context, &errSession)
		return nil, errSession
	}
	releasedByStream := false
	defer func() {
		if !releasedByStream {
			releaseSession()
		}
	}()
	var (
		httpResp *http.Response
		upstream devinUpstreamRequest
		pending  []devinPendingFrame
		peekErr  error
	)
	refusalRetried := false
	emptyRetries := 0
	for {
		resp, built, errSend := e.openDevinUpstream(execCtx, auth, sentBody, req.Payload)
		if errSend != nil {
			reporter.trackFailure(execCtx.Context, &errSend)
			return nil, errSend
		}
		httpResp, upstream = resp, built
		flag, payload, errPeek := readConnectFrame(httpResp.Body)
		if errPeek != nil {
			// The upstream accepted the request and then closed the connection
			// before the first frame. Forwarded as it is, that reaches the client
			// as a reply that opens and never completes, and the empty stream is
			// then blamed on the credential. The drops come in bursts, so allow
			// more than one resend; nothing has been emitted yet, so nothing the
			// caller saw has to be taken back.
			if emptyRetries < devinEmptyStreamRetries && devinStreamClosedEmpty(errPeek) {
				emptyRetries++
				log.Infof("devin executor: retrying stream after the upstream closed before the first frame (%d/%d): %v", emptyRetries, devinEmptyStreamRetries, errPeek)
				if errClose := httpResp.Body.Close(); errClose != nil {
					log.Errorf("devin executor: close response body: %v", errClose)
				}
				pending = nil
				devinRetryPause(execCtx.Context, emptyRetries)
				continue
			}
			peekErr = errPeek
			break
		}
		pending = []devinPendingFrame{{flag: flag, payload: payload}}
		if flag&connectFlagEndStream == 0 {
			break
		}
		errUpstream := devinEndStreamError(payload)
		if errUpstream == nil {
			break
		}
		stripped, ok := e.devinToolDescriptionRetry(errUpstream, sentBody, refusalRetried)
		if !ok {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("devin executor: close response body: %v", errClose)
			}
			reporter.publishFailure(execCtx.Context)
			return nil, errUpstream
		}
		log.Infof("devin executor: retrying stream without tool descriptions after %v (model=%s tools=%s)", errUpstream, req.Model, devinToolNames(body))
		// Learn the refusal before the retry: when the retried stream fails too,
		// the catalog still has to be remembered, or every later request pays the
		// refused round trip again.
		devinRememberRefusedDescriptions(body)
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("devin executor: close response body: %v", errClose)
		}
		sentBody = stripped
		refusalRetried = true
		pending = nil
	}

	// The headers belong to the response that was open when the caller asked for
	// the stream; the goroutine may replace httpResp when it reopens, so read
	// them here rather than racing it.
	resultHeaders := httpResp.Header.Clone()
	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer releaseSession()
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("devin executor: close response body: %v", errClose)
			}
		}()
		var param any
		var toolAccumulator devinToolAccumulator
		frames := 0
		// nextFrame replays the frame read while checking for a refusal, then
		// reads the rest of the stream.
		pendingIndex := 0
		nextFrame := func() (byte, []byte, error) {
			if peekErr != nil {
				err := peekErr
				peekErr = nil
				return 0, nil, err
			}
			if pendingIndex < len(pending) {
				frame := pending[pendingIndex]
				pendingIndex++
				return frame.flag, frame.payload, nil
			}
			return readConnectFrame(httpResp.Body)
		}
		// A stream the upstream accepts and then abandons before it says anything
		// is worth another call: the client already has an open SSE response with
		// no events in it, so a reopened stream reads as a slow start rather than
		// as a retry. This covers the drops that carry a frame or two of nothing
		// (a usage notice, a frame we cannot decode), which the peek-time retry
		// cannot see.
		emitted := false
		reopens := 0
		// Counters for the drop that produced nothing: the shape of what did
		// arrive is the only way to tell a thinking-only answer from a frame we
		// cannot decode.
		var textBytes, thinkingBytes, stops, tools, undecodable, emptyLines int
		// sawStop marks a turn the upstream finished on purpose. A turn that ends
		// without one was cut mid-answer.
		sawStop := false
		// sawContent marks a stream that produced something the client can read:
		// text, reasoning or a tool call. Lifecycle events alone (response.created)
		// are not content, so a stream that died after them can still be reopened
		// without the client losing anything.
		sawContent := false
		// Devin reports token usage on its own frame, which can arrive before the
		// stop frame. Keep the last accounting so every terminal chunk can carry
		// it; the Responses translator only reads usage from the terminal event.
		var lastUsage *devinUsage
		var terminalChunk []byte
		terminalDone := false
		for {
			for {
				flag, payload, errRead := nextFrame()
				if errRead != nil {
					if errors.Is(errRead, io.EOF) || errors.Is(errRead, io.ErrUnexpectedEOF) {
						break
					}
					reporter.publishFailure(execCtx.Context)
					out <- cliproxyexecutor.StreamChunk{Err: errRead}
					return
				}
				frames++
				if flag&connectFlagEndStream != 0 {
					if errUpstream := devinEndStreamError(payload); errUpstream != nil {
						reporter.publishFailure(execCtx.Context)
						out <- cliproxyexecutor.StreamChunk{Err: errUpstream}
						return
					}
					break
				}
				frame, errFrame := parseDevinFrame(payload)
				if errFrame != nil {
					undecodable++
					log.Debugf("devin executor: skipping undecodable frame: %v", errFrame)
					continue
				}
				textBytes += len(frame.ContentText)
				thinkingBytes += len(frame.ThinkingText)
				if len(frame.ContentText) > 0 || len(frame.ThinkingText) > 0 || len(frame.ToolCallDeltas) > 0 {
					sawContent = true
				}
				if frame.StopReason != 0 {
					stops++
					// Reason 10 ends a tool-call turn, not the reply: only the
					// other reasons finish it (see geminiStreamChunk).
					if frame.StopReason != 10 {
						sawStop = true
					}
				}
				tools += len(frame.ToolCallDeltas)
				if frame.Usage != nil {
					// Devin can follow the real accounting with an all-zero usage
					// frame just before the stop frame. Keep the last frame that
					// actually counted something so the terminal chunk does not
					// replace real numbers with zeros.
					if lastUsage == nil || frame.Usage.PromptTokens != 0 || frame.Usage.CompletionTokens != 0 || frame.Usage.CachedTokens != 0 {
						lastUsage = frame.Usage
					}
					reporter.publish(execCtx.Context, usageDetailFromDevin(frame.Usage))
				}
				chunk, done := frame.geminiStreamChunk(upstream.modelUID, &toolAccumulator, lastUsage)
				if done && sawContent && len(toolAccumulator.order) == 0 {
					// The stop frame ends the reply, but Devin sends the real
					// token accounting after it. Hold the terminal chunk until
					// the stream ends so the completed event can carry usage.
					// A stop-only frame after a text frame must not replace the
					// held text with nothing.
					terminalChunk = devinMergeTerminalChunk(terminalChunk, chunk)
					terminalDone = true
					continue
				}
				if chunk != nil {
					lines := sdktranslator.TranslateStream(execCtx.Context, sdktranslator.FromString("gemini"), execCtx.SourceFormat, req.Model, opts.OriginalRequest, body, chunk, &param)
					for _, payload := range devinSSELines(lines) {
						if len(bytes.TrimSpace(payload)) == 0 {
							emptyLines++
						} else {
							emitted = true
						}
						out <- cliproxyexecutor.StreamChunk{Payload: payload}
					}
				}
				if done {
					break
				}
			}
			if terminalDone {
				chunk := terminalChunk
				if len(chunk) == 0 {
					chunk = devinStopChunk(upstream.modelUID, lastUsage)
				} else {
					chunk = devinChunkWithUsage(chunk, lastUsage)
				}
				lines := sdktranslator.TranslateStream(execCtx.Context, sdktranslator.FromString("gemini"), execCtx.SourceFormat, req.Model, opts.OriginalRequest, body, chunk, &param)
				for _, payload := range devinSSELines(lines) {
					if len(bytes.TrimSpace(payload)) == 0 {
						emptyLines++
					} else {
						emitted = true
					}
					out <- cliproxyexecutor.StreamChunk{Payload: payload}
				}
			}
			// A turn with no content is worth reopening even when the upstream
			// called it finished: an empty answer reaches the client as a stream
			// that never completes, and the client spends its whole retry budget
			// before it can ask again.
			if sawContent || reopens >= devinEmptyStreamReopens {
				break
			}
			if errReopen := e.reopenDevinStream(execCtx, auth, sentBody, req.Payload, &httpResp, &upstream); errReopen != nil {
				log.Warnf("devin executor: reopening the stream failed: %v", errReopen)
				break
			}
			log.Warnf("devin executor: upstream stream closed without content (frames=%d events=%t text=%dB thinking=%dB stops=%d tools=%d undecodable=%d model=%s); reopened (%d/%d)",
				frames, emitted,
				textBytes, thinkingBytes, stops, tools, undecodable, upstream.modelUID, reopens+1, devinEmptyStreamReopens)
			reopens++
			pending = nil
			peekErr = nil
			pendingIndex = 0
			devinRetryPause(execCtx.Context, reopens)
		}
		// Nothing came back at all: an opened-then-closed stream reaches the client
		// as a reply that never completes, which the Responses tracker blames on the
		// credential. Say what happened instead, and do not let it read as a
		// half-finished completion.
		if emptyLines > 0 {
			// The translator answered a chunk with empty strings: the client sees
			// nothing for content the upstream did send.
			log.Warnf("devin executor: %d translated chunk(s) were empty (frames=%d text=%dB tools=%d format=%s model=%s)",
				emptyLines, frames, textBytes, tools, execCtx.SourceFormat.String(), upstream.modelUID)
		}
		// A tool-call-only turn is content, even though it carries no text: the
		// client runs the call and the conversation continues.
		if !sawContent && len(toolAccumulator.order) > 0 {
			sawContent = true
		}
		if !sawContent {
			// Nothing the client could read came back, and the retries are spent:
			// say the upstream produced nothing instead of closing a stream that
			// looks truncated.
			log.Warnf("devin executor: turn produced no content (frames=%d text=%dB thinking=%dB stops=%d tools=%d undecodable=%d model=%s)",
				frames, textBytes, thinkingBytes, stops, tools, undecodable, upstream.modelUID)
			errEmpty := devinEmptyStreamError(upstream.modelUID)
			reporter.publishFailure(execCtx.Context)
			out <- cliproxyexecutor.StreamChunk{Err: errEmpty}
			return
		}
		// A tool-call turn ends without a textual stop frame: flush what the
		// deltas accumulated so the client sees the calls it must run.
		flushedCalls := toolAccumulator.calls()
		if tail := toolAccumulator.flushChunk(upstream.modelUID, lastUsage); tail != nil {
			lines := sdktranslator.TranslateStream(execCtx.Context, sdktranslator.FromString("gemini"), execCtx.SourceFormat, req.Model, opts.OriginalRequest, body, tail, &param)
			nonEmpty := 0
			for _, payload := range devinSSELines(lines) {
				out <- cliproxyexecutor.StreamChunk{Payload: payload}
				if len(bytes.TrimSpace(payload)) > 0 {
					nonEmpty++
					emitted = true
				}
			}
			if nonEmpty > 0 {
				// The flushed chunk carries finishReason STOP, so the reply is
				// already closed: closing it again would send a second terminal
				// event for the same turn.
				sawStop = true
			}
			if nonEmpty == 0 {
				// The upstream handed us a finished tool call and the translator
				// had nothing to say about it: the client gets a stream with no
				// events and blames the credential.
				log.Warnf("devin executor: flushed %d tool call(s) %v but translated %d event(s), %d non-empty (format=%s model=%s)",
					len(flushedCalls), devinCallNames(flushedCalls), len(lines), nonEmpty, execCtx.SourceFormat.String(), req.Model)
			}
		}
		if sawContent && !sawStop {
			// The upstream cut the answer mid-flight. Closing it out hands the
			// client what did arrive; leaving it open costs it five retries on a
			// reply that is already lost.
			log.Warnf("devin executor: turn ended without a stop frame after %dB of text (%dB reasoning, %d tool call(s), model=%s); closing it out",
				textBytes, thinkingBytes, tools, upstream.modelUID)
			for _, payload := range devinSSELines(sdktranslator.TranslateStream(execCtx.Context, sdktranslator.FromString("gemini"), execCtx.SourceFormat, req.Model, opts.OriginalRequest, body, devinStopChunk(upstream.modelUID, lastUsage), &param)) {
				out <- cliproxyexecutor.StreamChunk{Payload: payload}
			}
		}
		lines := sdktranslator.TranslateStream(execCtx.Context, sdktranslator.FromString("gemini"), execCtx.SourceFormat, req.Model, opts.OriginalRequest, body, []byte("[DONE]"), &param)
		for _, payload := range devinSSELines(lines) {
			out <- cliproxyexecutor.StreamChunk{Payload: payload}
		}
	}()
	releasedByStream = true
	return &cliproxyexecutor.StreamResult{Headers: resultHeaders, Chunks: out}, nil
}

// devinEndStreamError turns the body of an end-stream frame into an error.
//
// Devin answers some refusals with HTTP 200 and an EndStream frame carrying
// {"error":{"code":...,"message":...}} — a model the account's plan does not
// include, for instance. Ignoring the frame yields an empty completion that
// looks successful, so the message is surfaced as the failure it is.
//
// The status it reports decides how much of the account is parked:
// conductor_cooldown_service.go holds every model of the account back on a
// 401, while a 4xx it has no rule for parks nothing. The envelope's code is
// therefore only trusted when the message actually reads as a credential
// verdict; see devinRequestLevelRefusal.
func devinEndStreamError(payload []byte) error {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var envelope struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if errUnmarshal := json.Unmarshal(trimmed, &envelope); errUnmarshal != nil || envelope.Error == nil {
		return nil
	}
	message := strings.TrimSpace(envelope.Error.Message)
	if message == "" {
		message = strings.TrimSpace(envelope.Error.Code)
	}
	if message == "" {
		message = "devin: upstream rejected the request"
	}
	code := http.StatusBadGateway
	switch strings.ToLower(strings.TrimSpace(envelope.Error.Code)) {
	case "not_found":
		code = http.StatusNotFound
	case "unauthenticated", "permission_denied":
		code = http.StatusUnauthorized
	case "resource_exhausted":
		code = http.StatusTooManyRequests
	}
	// Codeium reports a request we built wrong (a tool/MCP configuration it
	// will not accept, an argument it cannot parse) under the same
	// unauthenticated/permission_denied codes it uses for a dead session
	// token. Reporting that as a 401 parks every model of the account for 30
	// minutes, so a single unservable request reads as a dead credential and
	// the whole account goes dark (observed 2026-12-04: "Unable to process
	// request due to an MCP configuration issue." held swe-2-1 out of
	// rotation for half an hour on an account that was otherwise healthy).
	// Answer as the request error it is; nothing is parked.
	if code == http.StatusUnauthorized && devinRequestLevelRefusal(message) {
		code = http.StatusBadRequest
	}

	if period := devinQuotaPeriod(message); period != "" {
		log.Warnf("devin executor: %s usage quota exhausted", period)
	}
	return statusErr{code: code, msg: message}
}

// devinStatusErr maps an upstream refusal onto our status error, keeping the
// retry hint when the upstream names one.
func devinStatusErr(code int, header http.Header, body []byte) error {
	message := strings.TrimSpace(string(body))
	if period := devinQuotaPeriod(message); period != "" {
		log.Warnf("devin executor: %s usage quota exhausted", period)
	}
	return statusErr{code: code, msg: message, headers: failureHeaders(header)}
}

// devinRequestLevelRefusal reports whether an end-stream message names a
// problem with the request we sent rather than a verdict on the credential.
// The phrases are deliberately narrow: a message that does not match keeps the
// upstream's credential code, because wrongly clearing a dead key's cooldown is
// worse than a short outage.
func devinRequestLevelRefusal(message string) bool {
	lower := strings.ToLower(message)
	for _, phrase := range []string{
		"mcp configuration",
		"mcp server",
		"invalid argument",
		"invalid_argument",
		"failed precondition",
		"failed_precondition",
		"tool schema",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// devinQuotaPeriod reports which account-wide quota window a message names.
// Matching is narrow on purpose: the period word, "quota" and "exhausted" must
// all appear, so generic rate limits stay on the short per-model path.
func devinQuotaPeriod(message string) string {
	lower := strings.ToLower(message)
	if !strings.Contains(lower, "quota") || !strings.Contains(lower, "exhausted") {
		return ""
	}
	switch {
	case strings.Contains(lower, "weekly"):
		return "weekly"
	case strings.Contains(lower, "daily"):
		return "daily"
	default:
		return ""
	}
}

// devinAggregate accumulates a non-streaming answer.
type devinAggregate struct {
	text   strings.Builder
	think  strings.Builder
	tools  []devinToolCall
	usage  *devinUsage
	stop   uint64
	letter []byte
}

// readDevinFrames drains the frame stream into one aggregate.
func readDevinFrames(body io.Reader) (*devinAggregate, error) {
	agg := &devinAggregate{}
	var accumulator devinToolAccumulator
	for {
		flag, payload, err := readConnectFrame(body)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return nil, err
		}
		if flag&connectFlagEndStream != 0 {
			if errUpstream := devinEndStreamError(payload); errUpstream != nil {
				return nil, errUpstream
			}
			break
		}
		frame, errFrame := parseDevinFrame(payload)
		if errFrame != nil {
			log.Debugf("devin executor: skipping undecodable frame: %v", errFrame)
			continue
		}
		agg.text.WriteString(frame.ContentText)
		agg.think.WriteString(frame.ThinkingText)
		if frame.Usage != nil {
			agg.usage = frame.Usage
		}
		if frame.StopReason != 0 {
			agg.stop = frame.StopReason
		}
		accumulator.add(frame.ToolCallDeltas)
	}
	agg.tools = accumulator.calls()
	return agg, nil
}

// geminiResponse renders the aggregate as a Gemini generateContent response.
func (a *devinAggregate) geminiResponse(model string) []byte {
	parts := make([]any, 0, 3)
	if thinking := a.think.String(); thinking != "" {
		parts = append(parts, map[string]any{"text": thinking, "thought": true})
	}
	if text := a.text.String(); text != "" {
		parts = append(parts, map[string]any{"text": text})
	}
	for _, call := range a.tools {
		parts = append(parts, map[string]any{"functionCall": map[string]any{
			"name": call.Name,
			"args": devinArgsObject(call.Arguments),
		}})
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	payload := map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": "STOP",
			"index":        0,
		}},
		"modelVersion": model,
	}
	if usage := devinUsageMap(a.usage); usage != nil {
		payload["usageMetadata"] = usage
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP","index":0}]}`)
	}
	return encoded
}

// geminiStreamChunk renders one frame as a Gemini stream chunk. The boolean
// reports that the stream is finished.
func (f devinFrame) geminiStreamChunk(model string, accumulator *devinToolAccumulator, lastUsage *devinUsage) ([]byte, bool) {
	parts := make([]any, 0, 2)
	if f.ThinkingText != "" {
		parts = append(parts, map[string]any{"text": f.ThinkingText, "thought": true})
	}
	if f.ContentText != "" {
		parts = append(parts, map[string]any{"text": f.ContentText})
	}
	if len(f.ToolCallDeltas) > 0 {
		// Tool calls are streamed as fragments; the whole call is emitted once the
		// turn ends, so the client sees a complete, parseable call.
		accumulator.add(f.ToolCallDeltas)
	}
	if len(parts) == 0 {
		return nil, f.StopReason != 0 && f.StopReason != 10
	}
	payload := map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"role": "model", "parts": parts},
			"index":   0,
		}},
		"modelVersion": model,
	}
	if f.StopReason != 0 {
		payload["candidates"].([]any)[0].(map[string]any)["finishReason"] = "STOP"
	}

	usage := f.Usage
	if usage == nil && f.StopReason != 0 {
		usage = lastUsage
	}
	if usage := devinUsageMap(usage); usage != nil {
		payload["usageMetadata"] = usage
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	done := f.StopReason != 0 && f.StopReason != 10
	return encoded, done
}

// devinCallNames lists the tool names of the calls a turn asked for.
func devinCallNames(calls []devinToolCall) []string {
	names := make([]string, 0, len(calls))
	for _, call := range calls {
		names = append(names, call.Name)
	}
	return names
}

// devinStopChunk is a Gemini chunk that carries nothing but the stop reason, so
// the Responses translator finishes the reply it has been streaming.
func devinStopChunk(model string, usage *devinUsage) []byte {
	payload := map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": []any{}},
			"finishReason": "STOP",
			"index":        0,
		}},
		"modelVersion": model,
	}
	if usageMetadata := devinUsageMap(usage); usageMetadata != nil {
		payload["usageMetadata"] = usageMetadata
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return []byte(`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"STOP","index":0}]}`)
	}
	return encoded
}

// devinChunkWithUsage replaces the usage block of an already-rendered Gemini
// chunk. The chunk was built before Devin's trailing usage frame arrived.
func devinChunkWithUsage(chunk []byte, usage *devinUsage) []byte {
	if usage == nil || len(chunk) == 0 {
		return chunk
	}
	var payload map[string]any
	if err := json.Unmarshal(chunk, &payload); err != nil {
		return chunk
	}
	payload["usageMetadata"] = devinUsageMap(usage)
	encoded, err := json.Marshal(payload)
	if err != nil {
		return chunk
	}
	return encoded
}

// devinMergeTerminalChunk keeps the text of a terminal chunk when a later
// stop-only frame arrives before the stream ends. Devin can put the stop reason
// on the text frame itself and follow it with an empty stop frame; replacing the
// held chunk with the empty one dropped the reply the client was waiting for.
func devinMergeTerminalChunk(existing, next []byte) []byte {
	if len(existing) == 0 {
		return next
	}
	if len(next) == 0 {
		return existing
	}
	var existingPayload, nextPayload map[string]any
	if err := json.Unmarshal(existing, &existingPayload); err != nil {
		return existing
	}
	if err := json.Unmarshal(next, &nextPayload); err != nil {
		return existing
	}
	existingCandidates, _ := existingPayload["candidates"].([]any)
	nextCandidates, _ := nextPayload["candidates"].([]any)
	if len(existingCandidates) == 0 || len(nextCandidates) == 0 {
		return existing
	}
	existingCandidate, _ := existingCandidates[0].(map[string]any)
	nextCandidate, _ := nextCandidates[0].(map[string]any)
	existingContent, _ := existingCandidate["content"].(map[string]any)
	nextContent, _ := nextCandidate["content"].(map[string]any)
	existingParts, _ := existingContent["parts"].([]any)
	nextParts, _ := nextContent["parts"].([]any)
	if len(nextParts) > 0 {
		existingContent["parts"] = append(existingParts, nextParts...)
	}
	encoded, err := json.Marshal(existingPayload)
	if err != nil {
		return existing
	}
	return encoded
}

// devinSSELines normalizes the lines a translator returns into complete SSE
// blocks.
//
// The Gemini-to-Responses translator answers with blocks that end in a single
// newline, so concatenating them yields "}}event: next" with no blank line
// between blocks. A spec-following reader then has one unterminated block from
// the start of the stream to its end: the client shows a reply that never
// arrives, and the completion tracker reports "upstream closed without a
// terminal event" for a stream that carried everything.
func devinSSELines(lines []string) [][]byte {
	out := make([][]byte, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			out = append(out, []byte(line))
			continue
		}
		if strings.HasSuffix(line, "\n\n") {
			out = append(out, []byte(line))
			continue
		}
		out = append(out, []byte(strings.TrimRight(line, "\n")+"\n\n"))
	}
	return out
}

// devinPromptTokens is the size of the prompt the model processed. Devin's
// usage frame reports only the uncached part as its prompt count and carries
// cache reads (and writes) as separate fields, while OpenAI and Gemini count
// cache reads inside input_tokens/promptTokenCount. Reporting the raw prompt
// count made Codex see a 1.2k context for a prompt that was really 330k, so its
// auto-compaction never fired and the session looped on a truncated view of the
// task.
func devinPromptTokens(usage *devinUsage) int64 {
	if usage == nil {
		return 0
	}
	return usage.PromptTokens + usage.CachedTokens + usage.CacheWriteTokens
}

// devinUsageMap renders usage in the Gemini field names the translators read.
func devinUsageMap(usage *devinUsage) map[string]any {
	if usage == nil {
		return nil
	}
	prompt := devinPromptTokens(usage)
	out := map[string]any{
		"promptTokenCount":     prompt,
		"candidatesTokenCount": usage.CompletionTokens,
		"totalTokenCount":      prompt + usage.CompletionTokens,
	}
	if usage.CachedTokens > 0 {
		out["cachedContentTokenCount"] = usage.CachedTokens
	}
	return out
}

// usageDetailFromDevin converts upstream accounting into the usage reporter's shape.
func usageDetailFromDevin(usage *devinUsage) coreusage.Detail {
	// Cache reads are now inside InputTokens, so the reporter must not add them
	// again. Cache writes stay outside: promptTokenTotal adds them once.
	input := usage.PromptTokens + usage.CachedTokens
	return coreusage.Detail{
		InputTokens:              input,
		OutputTokens:             usage.CompletionTokens,
		TotalTokens:              input + usage.CacheWriteTokens + usage.CompletionTokens,
		CachedTokens:             usage.CachedTokens,
		CacheReadTokens:          usage.CachedTokens,
		CacheWriteTokens:         usage.CacheWriteTokens,
		CacheReadIncludedInInput: true,
		CacheReported:            usage.CachedTokens > 0 || usage.CacheWriteTokens > 0,
	}
}

// devinToolAccumulator stitches streamed tool-call fragments into whole calls.
type devinToolAccumulator struct {
	order []string
	byKey map[string]*devinToolCall
}

func (a *devinToolAccumulator) add(deltas []devinToolCallDelta) {
	for _, delta := range deltas {
		id := strings.TrimSpace(delta.ID)
		name := strings.TrimSpace(delta.Name)
		key := id
		if key == "" {
			key = name
		}
		if key == "" {
			continue
		}
		if a.byKey == nil {
			a.byKey = make(map[string]*devinToolCall)
		}
		call, ok := a.byKey[key]
		if !ok {
			call = &devinToolCall{ID: id, Name: name}
			a.byKey[key] = call
			a.order = append(a.order, key)
		}
		if name != "" && call.Name == "" {
			call.Name = name
		}
		if delta.Arguments != "" {
			call.Arguments += delta.Arguments
		}
		if delta.InvalidJSONStr != "" {
			call.Arguments += delta.InvalidJSONStr
		}
	}
}

func (a *devinToolAccumulator) calls() []devinToolCall {
	if a == nil || len(a.order) == 0 {
		return nil
	}
	out := make([]devinToolCall, 0, len(a.order))
	for _, key := range a.order {
		if call := a.byKey[key]; call != nil && strings.TrimSpace(call.Name) != "" {
			out = append(out, *call)
		}
	}
	return out
}

// flushChunk emits the accumulated tool calls as a final chunk, once.
func (a *devinToolAccumulator) flushChunk(model string, usage *devinUsage) []byte {
	calls := a.calls()
	if len(calls) == 0 {
		return nil
	}
	parts := make([]any, 0, len(calls))
	for _, call := range calls {
		parts = append(parts, map[string]any{"functionCall": map[string]any{
			"name": call.Name,
			"args": devinArgsObject(call.Arguments),
		}})
	}
	payload := map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": "STOP",
			"index":        0,
		}},
		"modelVersion": model,
	}
	if usageMetadata := devinUsageMap(usage); usageMetadata != nil {
		payload["usageMetadata"] = usageMetadata
	}
	a.order = nil
	a.byKey = nil
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return encoded
}

// devinArgsObject parses a call's argument JSON into the object the Gemini
// response schema expects; malformed arguments degrade to an empty object
// rather than dropping the call.
func devinArgsObject(raw string) any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return map[string]any{}
	}
	if out == nil {
		return map[string]any{}
	}
	return out
}

// devinRetryDelayAfter returns the wait named by an upstream Retry-After header.
func devinRetryDelayAfter(header http.Header, now time.Time) *time.Duration {
	if header == nil {
		return nil
	}
	raw := strings.TrimSpace(header.Get("Retry-After"))
	if raw == "" {
		return nil
	}
	if seconds, err := time.ParseDuration(raw + "s"); err == nil {
		return &seconds
	}
	if at, err := http.ParseTime(raw); err == nil {
		delay := at.Sub(now)
		if delay > 0 {
			return &delay
		}
	}
	return nil
}
