package executor

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	coreusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// CNMultiProtocolExecutor routes requests across OpenAI Chat Completions,
// OpenAI Responses, and Anthropic Messages endpoints for multi-protocol
// providers ported from Sub2API (Zhipu GLM, DeepSeek, and MiniMax).
type CNMultiProtocolExecutor struct {
	provider       string
	defaultBaseURL string
	cfg            *config.Config
	openai         *OpenAICompatExecutor
	claude         *ClaudeExecutor
}

type ZhipuExecutor struct {
	*CNMultiProtocolExecutor
}

type DeepSeekExecutor struct {
	*CNMultiProtocolExecutor
}

func newCNMultiProtocolExecutor(provider, defaultBaseURL string, cfg *config.Config) *CNMultiProtocolExecutor {
	return &CNMultiProtocolExecutor{
		provider:       provider,
		defaultBaseURL: defaultBaseURL,
		cfg:            cfg,
		openai:         NewOpenAICompatExecutor(provider, cfg),
		claude:         NewClaudeExecutor(cfg),
	}
}

func NewZhipuExecutor(cfg *config.Config) *ZhipuExecutor {
	return &ZhipuExecutor{
		CNMultiProtocolExecutor: newCNMultiProtocolExecutor("zhipu", config.DefaultZhipuBaseURL, cfg),
	}
}

func NewDeepSeekExecutor(cfg *config.Config) *DeepSeekExecutor {
	return &DeepSeekExecutor{
		CNMultiProtocolExecutor: newCNMultiProtocolExecutor("deepseek", config.DefaultDeepSeekBaseURL, cfg),
	}
}

func (e *CNMultiProtocolExecutor) Identifier() string { return e.provider }

func (e *CNMultiProtocolExecutor) EgressProxyURL(auth *cliproxyauth.Auth) string {
	if e == nil {
		return ""
	}
	return resolveAuthProxyURL(e.cfg, auth)
}

func (e *CNMultiProtocolExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	return e.openai.PrepareRequest(req, auth)
}

func (e *CNMultiProtocolExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	return e.openai.HttpRequest(ctx, auth, req)
}

func (e *CNMultiProtocolExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	return auth, nil
}

func (e *CNMultiProtocolExecutor) resolveProtocolAndAuth(auth *cliproxyauth.Auth, sourceFormat sdktranslator.Format, alt string) (string, *cliproxyauth.Auth) {
	cloned := cloneAuthWithAttrs(auth)
	rawBase := strings.TrimSuffix(strings.TrimSpace(cloned.Attributes["base_url"]), "/")
	if rawBase == "" {
		rawBase = e.defaultBaseURL
	}
	protocol := config.NormalizeAPIProtocol(cloned.Attributes["api_protocol"])
	if strings.TrimSpace(alt) == "responses/compact" {
		protocol = config.APIProtocolResponses
	}
	if protocol == config.APIProtocolAdaptive {
		switch sourceFormat {
		case sdktranslator.FormatClaude:
			protocol = config.APIProtocolAnthropic
		case sdktranslator.FormatOpenAIResponse:
			if e.provider == "zhipu" || strings.HasSuffix(strings.ToLower(rawBase), "/api/v1") {
				protocol = config.APIProtocolResponses
			} else {
				protocol = config.APIProtocolOpenAI
			}
		default:
			if strings.HasSuffix(strings.ToLower(rawBase), "/anthropic") {
				protocol = config.APIProtocolAnthropic
			} else {
				protocol = config.APIProtocolOpenAI
			}
		}
	}

	switch protocol {
	case config.APIProtocolAnthropic:
		cloned.Attributes["base_url"] = resolveCNAnthropicBaseURL(e.provider, rawBase)
		cloned.Attributes["skip_anthropic_processing"] = "true"
	case config.APIProtocolResponses:
		cloned.Attributes["base_url"] = resolveCNResponsesBaseURL(e.provider, rawBase)
	default:
		cloned.Attributes["base_url"] = resolveCNChatBaseURL(e.provider, rawBase)
	}
	return protocol, cloned
}

func resolveCNAnthropicBaseURL(provider, rawBase string) string {
	lower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawBase), "/"))
	if strings.HasSuffix(lower, "/anthropic") {
		return strings.TrimSuffix(strings.TrimSpace(rawBase), "/")
	}
	switch provider {
	case "zhipu":
		if strings.Contains(lower, "open.bigmodel.cn") {
			return config.DefaultZhipuAnthropicBaseURL
		}
	case "deepseek":
		if lower == strings.ToLower(config.DefaultDeepSeekBaseURL) || lower == strings.ToLower(config.DefaultDeepSeekBaseURL)+"/v1" {
			return config.DefaultDeepSeekBaseURL + "/anthropic"
		}
	case "minimax":
		if strings.HasSuffix(lower, "/v1") {
			return strings.TrimSuffix(strings.TrimSpace(rawBase), "/v1") + "/anthropic"
		}
	}
	return strings.TrimSuffix(strings.TrimSpace(rawBase), "/v1") + "/anthropic"
}

func resolveCNResponsesBaseURL(provider, rawBase string) string {
	lower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawBase), "/"))
	if provider == "zhipu" && strings.Contains(lower, "open.bigmodel.cn") && !strings.HasSuffix(lower, "/api/v1") {
		return config.DefaultZhipuResponsesBaseURL
	}
	return strings.TrimSuffix(strings.TrimSpace(rawBase), "/")
}

func resolveCNChatBaseURL(provider, rawBase string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(rawBase), "/")
	lower := strings.ToLower(trimmed)
	if strings.HasSuffix(lower, "/anthropic") {
		switch provider {
		case "zhipu":
			if strings.Contains(lower, "open.bigmodel.cn") {
				return config.DefaultZhipuBaseURL
			}
		case "minimax":
			return strings.TrimSuffix(trimmed, "/anthropic") + "/v1"
		default:
			return strings.TrimSuffix(trimmed, "/anthropic")
		}
	}
	return trimmed
}

func cloneAuthWithAttrs(auth *cliproxyauth.Auth) *cliproxyauth.Auth {
	if auth == nil {
		return &cliproxyauth.Auth{Attributes: map[string]string{}}
	}
	cp := *auth
	attrs := make(map[string]string, len(auth.Attributes)+3)
	for k, v := range auth.Attributes {
		attrs[k] = v
	}
	cp.Attributes = attrs
	return &cp
}

func (e *CNMultiProtocolExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	protocol, routedAuth := e.resolveProtocolAndAuth(auth, opts.SourceFormat, opts.Alt)
	var (
		resp cliproxyexecutor.Response
		err  error
	)
	switch protocol {
	case config.APIProtocolAnthropic:
		resp, err = e.claude.Execute(ctx, routedAuth, req, opts)
	case config.APIProtocolResponses:
		resp, err = e.executeResponses(ctx, routedAuth, req, opts)
	default:
		resp, err = e.openai.Execute(ctx, routedAuth, req, opts)
	}
	return resp, e.wrapProviderError(err)
}

func (e *CNMultiProtocolExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	protocol, routedAuth := e.resolveProtocolAndAuth(auth, opts.SourceFormat, opts.Alt)
	var (
		res *cliproxyexecutor.StreamResult
		err error
	)
	switch protocol {
	case config.APIProtocolAnthropic:
		res, err = e.claude.ExecuteStream(ctx, routedAuth, req, opts)
	case config.APIProtocolResponses:
		res, err = e.executeResponsesStream(ctx, routedAuth, req, opts)
	default:
		res, err = e.openai.ExecuteStream(ctx, routedAuth, req, opts)
	}
	return res, e.wrapProviderError(err)
}

func (e *CNMultiProtocolExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	protocol, routedAuth := e.resolveProtocolAndAuth(auth, opts.SourceFormat, opts.Alt)
	if protocol == config.APIProtocolAnthropic {
		return e.claude.CountTokens(ctx, routedAuth, req, opts)
	}
	return e.openai.CountTokens(ctx, routedAuth, req, opts)
}

// wrapProviderError applies Zhipu's short 3-second cooldown hint on HTTP 429
// overload responses that omit an explicit Retry-After header (Sub2API v0.2.26-v0.2.28).
func (e *CNMultiProtocolExecutor) wrapProviderError(err error) error {
	if err == nil || e == nil || e.provider != "zhipu" {
		return err
	}
	se, ok := err.(statusErr)
	if !ok || se.code != http.StatusTooManyRequests {
		return err
	}
	if se.headers != nil && strings.TrimSpace(se.headers.Get("Retry-After")) != "" {
		return err
	}
	if se.headers == nil {
		se.headers = make(http.Header)
	} else {
		se.headers = se.headers.Clone()
	}
	se.headers.Set("Retry-After", "3")
	return se
}

func (e *CNMultiProtocolExecutor) executeResponses(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	to := sdktranslator.FromString("openai-response")
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat:      to,
		TranslateAsStream: false,
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	baseURL, apiKey := e.openai.resolveCredentials(auth)
	if baseURL == "" {
		return resp, statusErr{code: http.StatusUnauthorized, msg: "missing provider baseURL"}
	}
	translated, originalTranslated := execCtx.TranslateRequestPair(req.Payload)
	translated, _ = sjson.SetBytes(translated, "model", execCtx.BaseModel)
	translated = execCtx.ApplyPayloadConfig(translated, originalTranslated)
	translated, err = thinking.ApplyThinking(translated, req.Model, execCtx.SourceFormat.String(), to.String(), e.Identifier())
	if err != nil {
		return resp, err
	}
	translated, _ = sjson.SetBytes(translated, "stream", false)

	endpoint := "/responses"
	if opts.Alt == "responses/compact" {
		endpoint = "/responses/compact"
		translated, _ = sjson.DeleteBytes(translated, "stream")
	}
	targetURL := strings.TrimSuffix(baseURL, "/") + endpoint
	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, targetURL, bytes.NewReader(translated))
	if err != nil {
		return resp, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, auth.Attributes)
	recorder := execCtx.Recorder()
	recorder.RecordRequest(targetURL, http.MethodPost, httpReq.Header.Clone(), translated)

	httpResp, err := execCtx.HTTPClient(0).Do(httpReq) //nolint:bodyclose // closed below
	if err != nil {
		recorder.RecordResponseError(err)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), err.Error())
		return resp, err
	}
	defer func() { _ = httpResp.Body.Close() }()

	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		recorder.AppendResponseChunk(b)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), string(b))
		return resp, newOpenAICompatStatusErr(httpResp.StatusCode, b, httpResp.Header)
	}
	body, err := readUpstreamResponseBody(e.Identifier(), httpResp.Body)
	if err != nil {
		recorder.RecordResponseError(err)
		return resp, err
	}
	recorder.AppendResponseChunk(body)
	reporter.publishWithContent(execCtx.Context, parseOpenAIUsage(body), string(req.Payload), string(body))
	reporter.ensurePublished(execCtx.Context)

	var param any
	out := sdktranslator.TranslateNonStream(execCtx.Context, to, execCtx.SourceFormat, req.Model, opts.OriginalRequest, translated, body, &param)
	return cliproxyexecutor.Response{Payload: []byte(out), Headers: httpResp.Header.Clone()}, nil
}

func (e *CNMultiProtocolExecutor) executeResponsesStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, err error) {
	to := sdktranslator.FromString("openai-response")
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat:      to,
		TranslateAsStream: true,
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	baseURL, apiKey := e.openai.resolveCredentials(auth)
	if baseURL == "" {
		return nil, statusErr{code: http.StatusUnauthorized, msg: "missing provider baseURL"}
	}
	translated, originalTranslated := execCtx.TranslateRequestPair(req.Payload)
	translated, _ = sjson.SetBytes(translated, "model", execCtx.BaseModel)
	translated = execCtx.ApplyPayloadConfig(translated, originalTranslated)
	translated, err = thinking.ApplyThinking(translated, req.Model, execCtx.SourceFormat.String(), to.String(), e.Identifier())
	if err != nil {
		return nil, err
	}
	translated, _ = sjson.SetBytes(translated, "stream", true)

	targetURL := strings.TrimSuffix(baseURL, "/") + "/responses"
	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, targetURL, bytes.NewReader(translated))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Cache-Control", "no-cache")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, auth.Attributes)
	recorder := execCtx.Recorder()
	recorder.RecordRequest(targetURL, http.MethodPost, httpReq.Header.Clone(), translated)

	httpResp, err := execCtx.HTTPClient(0).Do(httpReq) //nolint:bodyclose // closed in stream goroutine
	if err != nil {
		recorder.RecordResponseError(err)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), err.Error())
		return nil, err
	}
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		recorder.AppendResponseChunk(b)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), string(b))
		_ = httpResp.Body.Close()
		return nil, newOpenAICompatStatusErr(httpResp.StatusCode, b, httpResp.Header)
	}

	out := make(chan cliproxyexecutor.StreamChunk)
	reporter.setInputContent(string(req.Payload))
	go func() {
		defer close(out)
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("%s executor: close response body error: %v", e.Identifier(), errClose)
			}
		}()
		scanner := bufio.NewScanner(httpResp.Body)
		scanner.Buffer(nil, 52_428_800)
		var param any
		var lastUsage coreusage.Detail
		hasUsage := false
		for scanner.Scan() {
			line := scanner.Bytes()
			recorder.AppendResponseChunk(line)
			reporter.appendOutputChunk(line)
			if detail, ok := parseOpenAIStreamUsage(line); ok {
				lastUsage = detail
				hasUsage = true
			}
			if len(line) == 0 {
				continue
			}
			chunks := sdktranslator.TranslateStream(execCtx.Context, to, execCtx.SourceFormat, req.Model, opts.OriginalRequest, translated, bytes.Clone(line), &param)
			for i := range chunks {
				out <- cliproxyexecutor.StreamChunk{Payload: []byte(chunks[i])}
			}
		}
		if errScan := scanner.Err(); errScan != nil {
			recorder.RecordResponseError(errScan)
			reporter.publishFailure(execCtx.Context)
			out <- cliproxyexecutor.StreamChunk{Err: errScan}
		}
		if hasUsage {
			reporter.publish(execCtx.Context, lastUsage)
		}
		reporter.ensurePublished(execCtx.Context)
	}()
	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

// normalizeStrictChatDeveloperRoles rewrites messages[].role == "developer" to "system"
// for strict Chat Completions upstreams (Zhipu GLM, DeepSeek, MiniMax, and OpenCode Go /
// compatibility relays serving glm-*, deepseek-*, or minimax-* models) that reject the
// OpenAI "developer" role with HTTP 400/422 (Sub2API #8375, v0.2.23-v0.2.28).
func normalizeStrictChatDeveloperRoles(payload []byte, provider, model string) []byte {
	if len(payload) == 0 || !gjson.ValidBytes(payload) || !requiresStrictChatSystemRole(provider, model) {
		return payload
	}
	messages := gjson.GetBytes(payload, "messages")
	if !messages.IsArray() {
		return payload
	}
	updated := payload
	for i, msg := range messages.Array() {
		if strings.EqualFold(strings.TrimSpace(msg.Get("role").String()), "developer") {
			if next, err := sjson.SetBytes(updated, fmt.Sprintf("messages.%d.role", i), "system"); err == nil {
				updated = next
			}
		}
	}
	return updated
}

func requiresStrictChatSystemRole(provider, model string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "zhipu", "deepseek", "minimax":
		return true
	}
	base := canonicalBareModelID(model)
	return strings.HasPrefix(base, "glm-") ||
		strings.HasPrefix(base, "deepseek-") ||
		strings.HasPrefix(base, "minimax-") ||
		strings.HasPrefix(base, "abab")
}

// normalizeDeepSeekToolTurnReasoning preserves or backfills reasoning_content on
// assistant tool-call turns for DeepSeek thinking/reasoner models so multi-turn
// tool continuations never fail DeepSeek's schema check.
func normalizeDeepSeekToolTurnReasoning(payload []byte, provider, model string) []byte {
	if len(payload) == 0 || !gjson.ValidBytes(payload) || !isDeepSeekReasoningModel(provider, model) {
		return payload
	}
	messages := gjson.GetBytes(payload, "messages")
	if !messages.IsArray() {
		return payload
	}
	updated := payload
	for i, msg := range messages.Array() {
		if !strings.EqualFold(strings.TrimSpace(msg.Get("role").String()), "assistant") {
			continue
		}
		toolCalls := msg.Get("tool_calls")
		if !toolCalls.IsArray() || len(toolCalls.Array()) == 0 {
			continue
		}
		if msg.Get("reasoning_content").Exists() {
			continue
		}
		if next, err := sjson.SetBytes(updated, fmt.Sprintf("messages.%d.reasoning_content", i), ""); err == nil {
			updated = next
		}
	}
	return updated
}

func isDeepSeekReasoningModel(provider, model string) bool {
	base := canonicalBareModelID(model)
	if !strings.HasPrefix(base, "deepseek-") && !strings.EqualFold(strings.TrimSpace(provider), "deepseek") {
		return false
	}
	return strings.Contains(base, "reasoner") ||
		strings.HasPrefix(base, "deepseek-r1") ||
		strings.HasPrefix(base, "deepseek-v4") ||
		strings.Contains(base, "thinking")
}

// normalizeMiniMaxReasoningEffort preserves "max" thinking effort on MiniMax-M4
// (and maps "xhigh" -> "max" on M4, or -> "high" on earlier MiniMax-M2/M3 models).
func normalizeMiniMaxReasoningEffort(payload []byte, model string) []byte {
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return payload
	}
	base := canonicalBareModelID(model)
	if !strings.HasPrefix(base, "minimax-") {
		return payload
	}
	effort := gjson.GetBytes(payload, "reasoning_effort")
	if !effort.Exists() {
		return payload
	}
	val := strings.ToLower(strings.TrimSpace(effort.String()))
	if strings.HasPrefix(base, "minimax-m4") {
		if val == "xhigh" {
			if next, err := sjson.SetBytes(payload, "reasoning_effort", "max"); err == nil {
				return next
			}
		}
		return payload
	}
	if val == "xhigh" || val == "max" {
		if next, err := sjson.SetBytes(payload, "reasoning_effort", "high"); err == nil {
			return next
		}
	}
	return payload
}

func canonicalBareModelID(model string) string {
	base := strings.ToLower(strings.TrimSpace(thinking.ParseSuffix(model).ModelName))
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	return base
}
