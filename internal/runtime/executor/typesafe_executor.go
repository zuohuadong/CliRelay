package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	coreusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	TypeSafeSystemOneAlt       = "systemone"
	typeSafeOnlyEndpointErrMsg = "typesafe accounts only support POST /v1/systemone"
)

// TypeSafeExecutor serves TypeSafe / Jev credentials exclusively over POST /v1/systemone.
type TypeSafeExecutor struct {
	cfg *config.Config
}

func NewTypeSafeExecutor(cfg *config.Config) *TypeSafeExecutor {
	return &TypeSafeExecutor{cfg: cfg}
}

func (e *TypeSafeExecutor) Identifier() string { return "typesafe" }

func (e *TypeSafeExecutor) EgressProxyURL(auth *cliproxyauth.Auth) string {
	if e == nil {
		return ""
	}
	return resolveAuthProxyURL(e.cfg, auth)
}

func (e *TypeSafeExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	_, apiKey := e.resolveCredentials(auth)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if auth != nil {
		util.ApplyCustomHeadersFromAttrs(req, auth.Attributes)
	}
	return nil
}

func (e *TypeSafeExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("typesafe executor: request is nil")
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

func (e *TypeSafeExecutor) Refresh(_ context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	return auth, nil
}

func (e *TypeSafeExecutor) CountTokens(context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, statusErr{code: http.StatusNotFound, msg: typeSafeOnlyEndpointErrMsg}
}

func (e *TypeSafeExecutor) ExecuteStream(context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, statusErr{code: http.StatusNotFound, msg: typeSafeOnlyEndpointErrMsg}
}

func (e *TypeSafeExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	if strings.TrimSpace(opts.Alt) != TypeSafeSystemOneAlt {
		return resp, statusErr{code: http.StatusNotFound, msg: typeSafeOnlyEndpointErrMsg}
	}

	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	baseURL, apiKey := e.resolveCredentials(auth)
	if apiKey == "" {
		return resp, statusErr{code: http.StatusUnauthorized, msg: "typesafe credential has no api key"}
	}

	upstreamModel := e.resolveUpstreamModel(auth, req.Model)
	payload, errValidate := ValidateAndNormalizeSystemOnePayload(req.Payload, upstreamModel)
	if errValidate != nil {
		return resp, typeSafeClientFaultErr{
			code: http.StatusBadRequest,
			msg:  errValidate.Error(),
		}
	}

	endpoint := resolveTypeSafeSystemOneEndpoint(baseURL)
	httpReq, err := http.NewRequestWithContext(execCtx.Context, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return resp, err
	}
	if err = e.PrepareRequest(httpReq, auth); err != nil {
		return resp, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	recorder := execCtx.Recorder()
	recorder.RecordRequest(endpoint, http.MethodPost, httpReq.Header.Clone(), payload)

	httpResp, err := execCtx.HTTPClient(0).Do(httpReq) //nolint:bodyclose // closed below
	if err != nil {
		recorder.RecordResponseError(err)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), err.Error())
		return resp, err
	}
	defer func() {
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("typesafe executor: close response body error: %v", errClose)
		}
	}()

	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		body := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		recorder.AppendResponseChunk(body)
		reporter.publishFailureWithContent(execCtx.Context, string(req.Payload), string(body))
		if isTypeSafeNonRetryableClientStatus(httpResp.StatusCode) {
			return resp, typeSafeClientFaultErr{
				code:         httpResp.StatusCode,
				msg:          string(body),
				upstreamBody: body,
				headers:      failureHeaders(httpResp.Header),
			}
		}
		return resp, statusErr{
			code:         httpResp.StatusCode,
			msg:          string(body),
			upstreamBody: body,
			headers:      failureHeaders(httpResp.Header),
		}
	}

	body, err := readUpstreamResponseBody(e.Identifier(), httpResp.Body)
	if err != nil {
		recorder.RecordResponseError(err)
		return resp, err
	}
	recorder.AppendResponseChunk(body)

	reporter.publishWithContent(execCtx.Context, parseTypeSafeUsage(body), string(req.Payload), string(body))
	reporter.ensurePublished(execCtx.Context)

	headers := httpResp.Header.Clone()
	headers.Del("Content-Length")
	headers.Del("Content-Encoding")
	return cliproxyexecutor.Response{Payload: body, Headers: headers}, nil
}

func (e *TypeSafeExecutor) resolveCredentials(auth *cliproxyauth.Auth) (baseURL, apiKey string) {
	baseURL = config.DefaultTypeSafeBaseURL
	if auth != nil && auth.Attributes != nil {
		if b := strings.TrimSpace(auth.Attributes["base_url"]); b != "" {
			baseURL = strings.TrimSuffix(b, "/")
		}
		apiKey = strings.TrimSpace(auth.Attributes["api_key"])
	}
	return baseURL, apiKey
}

func (e *TypeSafeExecutor) resolveUpstreamModel(auth *cliproxyauth.Auth, requestedModel string) string {
	target := strings.TrimSpace(requestedModel)
	if target == "" {
		target = registry.DefaultTypeSafeModelID
	}
	if e == nil || e.cfg == nil || auth == nil {
		return target
	}
	attrID := ""
	attrKey := ""
	if auth.Attributes != nil {
		attrID = strings.TrimSpace(auth.Attributes["provider_key_id"])
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
	}
	for i := range e.cfg.TypeSafeKey {
		entry := &e.cfg.TypeSafeKey[i]
		if (attrID != "" && entry.ID == attrID) || (attrKey != "" && entry.APIKey == attrKey) {
			for _, m := range entry.Models {
				alias := strings.TrimSpace(m.Alias)
				name := strings.TrimSpace(m.Name)
				if name == "" {
					continue
				}
				if (alias != "" && strings.EqualFold(alias, target)) || strings.EqualFold(name, target) {
					return name
				}
			}
			// Single-entry TypeSafe model mapping without explicit alias acts as upstream override for jev-latest.
			if strings.EqualFold(target, registry.DefaultTypeSafeModelID) && len(entry.Models) == 1 && strings.TrimSpace(entry.Models[0].Alias) == "" && strings.TrimSpace(entry.Models[0].Name) != "" {
				return strings.TrimSpace(entry.Models[0].Name)
			}
			break
		}
	}
	return target
}

func resolveTypeSafeSystemOneEndpoint(baseURL string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		trimmed = config.DefaultTypeSafeBaseURL
	}
	if strings.HasSuffix(strings.ToLower(trimmed), "/v1/systemone") {
		return trimmed
	}
	if strings.HasSuffix(strings.ToLower(trimmed), "/v1") {
		return trimmed + "/systemone"
	}
	return trimmed + "/v1/systemone"
}

func isTypeSafeNonRetryableClientStatus(status int) bool {
	return status == http.StatusBadRequest ||
		status == http.StatusRequestEntityTooLarge ||
		status == http.StatusUnprocessableEntity
}

func parseTypeSafeUsage(body []byte) coreusage.Detail {
	detail := parseOpenAIUsage(body)
	if detail.InputTokens == 0 && detail.OutputTokens == 0 && gjson.ValidBytes(body) {
		in := gjson.GetBytes(body, "usage.input_tokens").Int()
		out := gjson.GetBytes(body, "usage.output_tokens").Int()
		total := gjson.GetBytes(body, "usage.total_tokens").Int()
		if total == 0 {
			total = in + out
		}
		if in > 0 || out > 0 || total > 0 {
			detail.InputTokens = in
			detail.OutputTokens = out
			detail.TotalTokens = total
		}
	}
	return detail
}

// typeSafeClientFaultErr marks HTTP 400, 413, and 422 responses as non-retryable
// client request faults so AuthManager neither retries another account nor marks
// the responding TypeSafe account unschedulable/cooling.
type typeSafeClientFaultErr struct {
	code         int
	msg          string
	upstreamBody []byte
	headers      http.Header
}

func (e typeSafeClientFaultErr) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return fmt.Sprintf("status %d", e.code)
}
func (e typeSafeClientFaultErr) StatusCode() int          { return e.code }
func (e typeSafeClientFaultErr) ClientRequestFault() bool { return true }
func (e typeSafeClientFaultErr) Headers() http.Header {
	if e.headers == nil {
		return nil
	}
	return e.headers.Clone()
}
func (e typeSafeClientFaultErr) UpstreamErrorBody() []byte {
	if len(e.upstreamBody) == 0 {
		return nil
	}
	return append([]byte(nil), e.upstreamBody...)
}

// ValidateAndNormalizeSystemOnePayload validates a POST /v1/systemone request
// against the TypeSafe OpenAPI / SDK v0.5.7 contract and normalizes score
// integer-keyed criteria maps into ordered JSON arrays.
func ValidateAndNormalizeSystemOnePayload(payload []byte, targetModel string) ([]byte, error) {
	if len(bytes.TrimSpace(payload)) == 0 || !gjson.ValidBytes(payload) {
		return nil, fmt.Errorf("request body must be valid JSON")
	}
	root := gjson.ParseBytes(payload)
	if !root.IsObject() {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	if gjson.GetBytes(payload, "stream").Type == gjson.True {
		return nil, fmt.Errorf("POST /v1/systemone does not support streaming")
	}

	stateField := root.Get("state")
	if !stateField.Exists() || stateField.Type != gjson.String {
		return nil, fmt.Errorf("field \"state\" is required and must be a string")
	}

	questionsField := root.Get("questions")
	if !questionsField.Exists() || !questionsField.IsObject() {
		return nil, fmt.Errorf("field \"questions\" is required and must be a non-empty object")
	}
	questionMap := questionsField.Map()
	if len(questionMap) == 0 {
		return nil, fmt.Errorf("field \"questions\" must contain at least one question")
	}

	normalized := append([]byte(nil), payload...)
	modelToSet := strings.TrimSpace(targetModel)
	if modelToSet == "" {
		if m := root.Get("model"); m.Exists() && m.Type == gjson.String && strings.TrimSpace(m.String()) != "" {
			modelToSet = strings.TrimSpace(m.String())
		} else {
			modelToSet = registry.DefaultTypeSafeModelID
		}
	} else if m := root.Get("model"); m.Exists() && m.Type != gjson.String && m.Type != gjson.Null {
		return nil, fmt.Errorf("field \"model\" must be a string when provided")
	}
	var err error
	normalized, err = sjson.SetBytes(normalized, "model", modelToSet)
	if err != nil {
		return nil, fmt.Errorf("normalize model: %w", err)
	}

	questionKeys := make([]string, 0, len(questionMap))
	for k := range questionMap {
		questionKeys = append(questionKeys, k)
	}
	sort.Strings(questionKeys)

	for _, qKey := range questionKeys {
		if strings.TrimSpace(qKey) == "" {
			return nil, fmt.Errorf("questions keys must be non-empty")
		}
		qVal := questionMap[qKey]
		if !qVal.IsObject() {
			return nil, fmt.Errorf("questions.%s must be an object", qKey)
		}
		if inst := qVal.Get("instructions"); inst.Exists() && inst.Type != gjson.String && inst.Type != gjson.Null {
			return nil, fmt.Errorf("questions.%s.instructions must be a string or null", qKey)
		}
		qType := strings.TrimSpace(qVal.Get("type").String())
		criteria := qVal.Get("criteria")
		switch qType {
		case "noul":
			if criteria.Exists() && criteria.Type != gjson.Null {
				if !criteria.IsObject() {
					return nil, fmt.Errorf("questions.%s.criteria for type \"noul\" must be an object or null", qKey)
				}
				for ck, cv := range criteria.Map() {
					if ck != "true" && ck != "false" {
						return nil, fmt.Errorf("questions.%s.criteria for type \"noul\" only accepts \"true\" and \"false\" keys", qKey)
					}
					if !isSystemOneCriteriaValue(cv, true) {
						return nil, fmt.Errorf("questions.%s.criteria.%s has unsupported value type", qKey, ck)
					}
				}
			}
		case "choice":
			if !criteria.Exists() || !criteria.IsObject() {
				return nil, fmt.Errorf("questions.%s.criteria for type \"choice\" is required and must be a non-empty object", qKey)
			}
			cmap := criteria.Map()
			if len(cmap) == 0 {
				return nil, fmt.Errorf("questions.%s.criteria for type \"choice\" must not be empty", qKey)
			}
			for ck, cv := range cmap {
				if strings.TrimSpace(ck) == "" || !isSystemOneCriteriaValue(cv, true) {
					return nil, fmt.Errorf("questions.%s.criteria.%s has invalid value", qKey, ck)
				}
			}
		case "score":
			if !criteria.Exists() {
				return nil, fmt.Errorf("questions.%s.criteria for type \"score\" is required", qKey)
			}
			if criteria.IsArray() {
				arr := criteria.Array()
				if len(arr) == 0 {
					return nil, fmt.Errorf("questions.%s.criteria for type \"score\" must not be empty", qKey)
				}
				for idx, cv := range arr {
					if !isSystemOneCriteriaValue(cv, false) {
						return nil, fmt.Errorf("questions.%s.criteria[%d] must be a string, object, or array", qKey, idx)
					}
				}
			} else if criteria.IsObject() {
				cmap := criteria.Map()
				if len(cmap) == 0 {
					return nil, fmt.Errorf("questions.%s.criteria for type \"score\" must not be empty", qKey)
				}
				type indexedItem struct {
					idx int
					raw string
				}
				items := make([]indexedItem, 0, len(cmap))
				for ck, cv := range cmap {
					idx, errAtoi := strconv.Atoi(strings.TrimSpace(ck))
					if errAtoi != nil {
						return nil, fmt.Errorf("questions.%s.criteria object keys for type \"score\" must be integers", qKey)
					}
					if !isSystemOneCriteriaValue(cv, false) {
						return nil, fmt.Errorf("questions.%s.criteria.%s must be a string, object, or array", qKey, ck)
					}
					items = append(items, indexedItem{idx: idx, raw: cv.Raw})
				}
				sort.Slice(items, func(i, j int) bool { return items[i].idx < items[j].idx })
				var rawArr bytes.Buffer
				rawArr.WriteByte('[')
				for i, item := range items {
					if i > 0 {
						rawArr.WriteByte(',')
					}
					rawArr.WriteString(item.raw)
				}
				rawArr.WriteByte(']')
				escapedKey := escapeSJSONPathToken(qKey)
				normalized, err = sjson.SetRawBytes(normalized, "questions."+escapedKey+".criteria", rawArr.Bytes())
				if err != nil {
					return nil, fmt.Errorf("normalize questions.%s.criteria: %w", qKey, err)
				}
			} else {
				return nil, fmt.Errorf("questions.%s.criteria for type \"score\" must be a non-empty array or integer-keyed object", qKey)
			}
		default:
			return nil, fmt.Errorf("questions.%s.type must be one of \"noul\", \"choice\", or \"score\"", qKey)
		}
	}

	if !json.Valid(normalized) {
		return nil, fmt.Errorf("normalized systemone payload is invalid JSON")
	}
	return normalized, nil
}

func isSystemOneCriteriaValue(v gjson.Result, allowNull bool) bool {
	switch v.Type {
	case gjson.String:
		return true
	case gjson.Null:
		return allowNull
	case gjson.JSON:
		return v.IsObject() || v.IsArray()
	default:
		return false
	}
}

func escapeSJSONPathToken(token string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`.`, `\.`,
		`*`, `\*`,
		`?`, `\?`,
		`:`, `\:`,
	)
	return replacer.Replace(token)
}
