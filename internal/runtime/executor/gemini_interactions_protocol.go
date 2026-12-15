package executor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	// GeminiInteractionsAPIRevision is the Api-Revision header required by the Google Interactions API.
	GeminiInteractionsAPIRevision = "2026-05-20"
)

// convertGeminiRequestToInteractions converts a translated Gemini generateContent
// request body into a native Google Interactions v1beta request payload.
func convertGeminiRequestToInteractions(modelName string, geminiBody []byte, stream bool) ([]byte, error) {
	root := gjson.ParseBytes(geminiBody)
	if root.Get("input").Exists() && !root.Get("contents").Exists() {
		out := geminiBody
		if modelName != "" {
			out, _ = sjson.SetBytes(out, "model", modelName)
		}
		out, _ = sjson.SetBytes(out, "stream", stream)
		out, _ = sjson.DeleteBytes(out, "session_id")
		return out, nil
	}

	out := []byte(`{"model":"","input":[]}`)
	out, _ = sjson.SetBytes(out, "model", modelName)

	if sysText := extractGeminiSystemInstructionText(root); sysText != "" {
		out, _ = sjson.SetBytes(out, "system_instruction", sysText)
	}
	if genCfg := root.Get("generationConfig"); genCfg.Exists() && genCfg.IsObject() {
		snakeCfg := camelObjectToSnakeJSON([]byte(genCfg.Raw))
		out, _ = sjson.SetRawBytes(out, "generation_config", snakeCfg)
		if level := genCfg.Get("thinkingConfig.thinkingLevel"); level.Exists() {
			out, _ = sjson.SetBytes(out, "generation_config.thinking_level", strings.ToLower(strings.TrimSpace(level.String())))
		}
		if budget := genCfg.Get("thinkingConfig.thinkingBudget"); budget.Exists() {
			out, _ = sjson.SetRawBytes(out, "generation_config.thinking_budget", []byte(budget.Raw))
		}
		if inc := genCfg.Get("thinkingConfig.includeThoughts"); inc.Exists() {
			summary := "none"
			if inc.Bool() {
				summary = "auto"
			}
			out, _ = sjson.SetBytes(out, "generation_config.thinking_summaries", summary)
		}
	}
	if toolsRaw := convertGeminiToolsToInteractions(root.Get("tools")); len(toolsRaw) > 0 {
		out, _ = sjson.SetRawBytes(out, "tools", toolsRaw)
	}

	steps := make([]json.RawMessage, 0, int(root.Get("contents.#").Int()))
	root.Get("contents").ForEach(func(_, content gjson.Result) bool {
		role := strings.TrimSpace(content.Get("role").String())
		stepType := "user_input"
		if role == "model" {
			stepType = "model_output"
		}
		content.Get("parts").ForEach(func(_, part gjson.Result) bool {
			if fc := part.Get("functionCall"); fc.Exists() {
				callID := strings.TrimSpace(fc.Get("id").String())
				if callID == "" {
					callID = fmt.Sprintf("call_%s_%d", strings.TrimSpace(fc.Get("name").String()), len(steps))
				}
				argsRaw := "{}"
				if args := fc.Get("args"); args.Exists() {
					argsRaw = args.Raw
				}
				step := []byte(`{"type":"function_call","id":"","name":"","arguments":{}}`)
				step, _ = sjson.SetBytes(step, "id", callID)
				step, _ = sjson.SetBytes(step, "name", fc.Get("name").String())
				step, _ = sjson.SetRawBytes(step, "arguments", []byte(argsRaw))
				steps = append(steps, step)
				return true
			}
			if fr := part.Get("functionResponse"); fr.Exists() {
				callID := strings.TrimSpace(fr.Get("id").String())
				if callID == "" {
					callID = strings.TrimSpace(fr.Get("name").String())
				}
				respRaw := "{}"
				if resp := fr.Get("response"); resp.Exists() {
					respRaw = resp.Raw
				}
				step := []byte(`{"type":"function_result","call_id":"","name":"","result":{}}`)
				step, _ = sjson.SetBytes(step, "call_id", callID)
				step, _ = sjson.SetBytes(step, "name", fr.Get("name").String())
				step, _ = sjson.SetRawBytes(step, "result", []byte(respRaw))
				steps = append(steps, step)
				return true
			}
			if part.Get("thought").Bool() && role == "model" {
				sig := strings.TrimSpace(part.Get("thoughtSignature").String())
				if sig != "" {
					thoughtStep := []byte(`{"type":"thought"}`)
					thoughtStep, _ = sjson.SetBytes(thoughtStep, "signature", sig)
					if txt := part.Get("text").String(); txt != "" {
						item := []byte(`[{"type":"text","text":""}]`)
						item, _ = sjson.SetBytes(item, "0.text", txt)
						thoughtStep, _ = sjson.SetRawBytes(thoughtStep, "summary", item)
					}
					steps = append(steps, thoughtStep)
				}
				return true
			}
			if item := geminiPartToInteractionsItem(part); len(item) > 0 {
				step := []byte(`{"type":"","content":[]}`)
				step, _ = sjson.SetBytes(step, "type", stepType)
				step, _ = sjson.SetRawBytes(step, "content.0", item)
				steps = append(steps, step)
			}
			return true
		})
		return true
	})

	inputBytes, _ := json.Marshal(steps)
	out, _ = sjson.SetRawBytes(out, "input", inputBytes)
	out, _ = sjson.SetBytes(out, "stream", stream)
	return out, nil
}

func extractGeminiSystemInstructionText(root gjson.Result) string {
	sys := root.Get("systemInstruction")
	if !sys.Exists() {
		sys = root.Get("system_instruction")
	}
	if !sys.Exists() {
		return ""
	}
	if sys.Type == gjson.String {
		return sys.String()
	}
	var b strings.Builder
	sys.Get("parts").ForEach(func(_, part gjson.Result) bool {
		t := part.Get("text").String()
		if t == "" {
			return true
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(t)
		return true
	})
	return b.String()
}

func convertGeminiToolsToInteractions(tools gjson.Result) []byte {
	if !tools.Exists() || !tools.IsArray() {
		return nil
	}
	normalized := make([]map[string]any, 0)
	tools.ForEach(func(_, tool gjson.Result) bool {
		if tool.Get("googleSearch").Exists() || tool.Get("google_search").Exists() {
			normalized = append(normalized, map[string]any{"type": "google_search"})
		}
		if tool.Get("codeExecution").Exists() || tool.Get("code_execution").Exists() {
			normalized = append(normalized, map[string]any{"type": "code_execution"})
		}
		if tool.Get("urlContext").Exists() || tool.Get("url_context").Exists() {
			normalized = append(normalized, map[string]any{"type": "url_context"})
		}
		decls := tool.Get("functionDeclarations")
		if !decls.Exists() {
			decls = tool.Get("function_declarations")
		}
		decls.ForEach(func(_, decl gjson.Result) bool {
			name := strings.TrimSpace(decl.Get("name").String())
			if name == "" {
				return true
			}
			entry := map[string]any{"type": "function", "name": name}
			if desc := decl.Get("description"); desc.Exists() {
				entry["description"] = desc.String()
			}
			if params := decl.Get("parameters"); params.Exists() {
				entry["parameters"] = json.RawMessage(params.Raw)
			} else if params := decl.Get("parametersJsonSchema"); params.Exists() {
				entry["parameters"] = json.RawMessage(params.Raw)
			}
			normalized = append(normalized, entry)
			return true
		})
		return true
	})
	if len(normalized) == 0 {
		return nil
	}
	raw, _ := json.Marshal(normalized)
	return raw
}

func geminiPartToInteractionsItem(part gjson.Result) []byte {
	if txt := part.Get("text"); txt.Exists() {
		item := []byte(`{"type":"text","text":""}`)
		item, _ = sjson.SetBytes(item, "text", txt.String())
		return item
	}
	if inline := part.Get("inlineData"); inline.Exists() {
		mimeType := inline.Get("mimeType").String()
		if mimeType == "" {
			mimeType = inline.Get("mime_type").String()
		}
		kind := "document"
		switch {
		case strings.HasPrefix(strings.ToLower(mimeType), "image/"):
			kind = "image"
		case strings.HasPrefix(strings.ToLower(mimeType), "audio/"):
			kind = "audio"
		case strings.HasPrefix(strings.ToLower(mimeType), "video/"):
			kind = "video"
		}
		item := []byte(`{"type":"","mime_type":"","data":""}`)
		item, _ = sjson.SetBytes(item, "type", kind)
		item, _ = sjson.SetBytes(item, "mime_type", mimeType)
		item, _ = sjson.SetBytes(item, "data", inline.Get("data").String())
		return item
	}
	return nil
}

// convertInteractionsNonStreamToGemini converts a completed Google Interactions
// JSON object into a standard Gemini generateContent response object.
func convertInteractionsNonStreamToGemini(modelName string, raw []byte) []byte {
	root := gjson.ParseBytes(raw)
	interaction := root
	if nested := root.Get("interaction"); nested.Exists() && nested.IsObject() {
		interaction = nested
	}
	respID := strings.TrimSpace(interaction.Get("id").String())
	if respID == "" {
		respID = fmt.Sprintf("interaction_%d", time.Now().UnixNano())
	}
	resolvedModel := strings.TrimSpace(interaction.Get("model").String())
	if resolvedModel == "" {
		resolvedModel = modelName
	}

	parts := make([]json.RawMessage, 0, 4)
	steps := interaction.Get("steps")
	if !steps.Exists() {
		steps = root.Get("steps")
	}
	steps.ForEach(func(_, step gjson.Result) bool {
		parts = append(parts, interactionsStepToGeminiParts(step)...)
		return true
	})

	finishReason := mapInteractionsFinishToGemini(root, interaction)
	return buildGeminiResponseFromInteractions(respID, resolvedModel, parts, finishReason, extractInteractionsUsageNode(root, interaction))
}

type interactionsStreamTranslator struct {
	id         string
	model      string
	stepNames  map[int]string
	stepIDs    map[int]string
	stepArgs   map[int]*strings.Builder
	stepTypes  map[int]string
	stepEmits  map[int]bool
	terminated bool
}

func newInteractionsStreamTranslator(modelName string) *interactionsStreamTranslator {
	return &interactionsStreamTranslator{
		model:     modelName,
		stepNames: make(map[int]string),
		stepIDs:   make(map[int]string),
		stepArgs:  make(map[int]*strings.Builder),
		stepTypes: make(map[int]string),
		stepEmits: make(map[int]bool),
	}
}

func (st *interactionsStreamTranslator) pushSSEPayload(payload []byte) (geminiChunk []byte, usageDetail *usage.Detail, isTerminal bool, streamErr error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("[DONE]")) {
		return nil, nil, bytes.Equal(trimmed, []byte("[DONE]")), nil
	}
	root := gjson.ParseBytes(trimmed)
	if !root.Exists() {
		return nil, nil, false, nil
	}
	eventType := strings.TrimSpace(root.Get("event_type").String())
	if eventType == "" {
		eventType = strings.TrimSpace(root.Get("type").String())
	}

	switch eventType {
	case "error", "interaction.failed", "response.failed":
		errNode := root.Get("error")
		if !errNode.Exists() {
			errNode = root.Get("interaction.error")
		}
		code := strings.TrimSpace(errNode.Get("code").String())
		if code == "" {
			code = strings.TrimSpace(errNode.Get("status").String())
		}
		msg := strings.TrimSpace(errNode.Get("message").String())
		if msg == "" {
			msg = "Google Interactions stream failed"
		}
		return nil, nil, true, statusErr{code: mapInteractionsErrorStatus(code), msg: msg}

	case "interaction.created", "interaction.start":
		inter := root.Get("interaction")
		if id := strings.TrimSpace(inter.Get("id").String()); id != "" {
			st.id = id
		}
		if m := strings.TrimSpace(inter.Get("model").String()); m != "" {
			st.model = m
		}
		return nil, nil, false, nil

	case "step.start", "step.created":
		idx := int(root.Get("index").Int())
		step := root.Get("step")
		sType := strings.TrimSpace(step.Get("type").String())
		st.stepTypes[idx] = sType
		if name := strings.TrimSpace(step.Get("name").String()); name != "" {
			st.stepNames[idx] = name
		}
		if id := strings.TrimSpace(step.Get("id").String()); id != "" {
			st.stepIDs[idx] = id
		} else if cid := strings.TrimSpace(step.Get("call_id").String()); cid != "" {
			st.stepIDs[idx] = cid
		}
		if sType == "function_call" && step.Get("arguments").Exists() {
			part := interactionsFunctionStepToGeminiPart(step)
			st.stepEmits[idx] = true
			return buildGeminiResponseFromInteractions(st.id, st.model, []json.RawMessage{part}, "", gjson.Result{}), nil, false, nil
		}
		return nil, nil, false, nil

	case "step.delta", "content.delta":
		idx := int(root.Get("index").Int())
		delta := root.Get("delta")
		if !delta.Exists() {
			delta = root
		}
		if argFrag := delta.Get("arguments"); argFrag.Exists() {
			buf := st.stepArgs[idx]
			if buf == nil {
				buf = &strings.Builder{}
				st.stepArgs[idx] = buf
			}
			if argFrag.Type == gjson.String {
				buf.WriteString(argFrag.String())
			} else {
				buf.WriteString(argFrag.Raw)
			}
			return nil, nil, false, nil
		}
		isThought := st.stepTypes[idx] == "thought" || delta.Get("type").String() == "thought"
		if txt := delta.Get("text"); txt.Exists() && txt.String() != "" {
			part := buildGeminiTextPart(txt.String(), isThought)
			return buildGeminiResponseFromInteractions(st.id, st.model, []json.RawMessage{part}, "", gjson.Result{}), nil, false, nil
		}
		if content := delta.Get("content"); content.Exists() {
			parts := interactionsContentToGeminiParts(content, isThought)
			if len(parts) > 0 {
				return buildGeminiResponseFromInteractions(st.id, st.model, parts, "", gjson.Result{}), nil, false, nil
			}
		}
		return nil, nil, false, nil

	case "step.stop", "step.completed":
		idx := int(root.Get("index").Int())
		if !st.stepEmits[idx] && (st.stepTypes[idx] == "function_call" || st.stepArgs[idx] != nil) {
			name := st.stepNames[idx]
			if name == "" {
				name = root.Get("step.name").String()
			}
			if name != "" {
				argsRaw := "{}"
				if buf := st.stepArgs[idx]; buf != nil && strings.TrimSpace(buf.String()) != "" {
					candidate := strings.TrimSpace(buf.String())
					if gjson.Valid(candidate) {
						argsRaw = candidate
					}
				} else if stepArgs := root.Get("step.arguments"); stepArgs.Exists() {
					argsRaw = stepArgs.Raw
				}
				part := []byte(`{"functionCall":{"name":"","args":{}}}`)
				part, _ = sjson.SetBytes(part, "functionCall.name", name)
				if id := st.stepIDs[idx]; id != "" {
					part, _ = sjson.SetBytes(part, "functionCall.id", id)
				}
				part, _ = sjson.SetRawBytes(part, "functionCall.args", []byte(argsRaw))
				st.stepEmits[idx] = true
				return buildGeminiResponseFromInteractions(st.id, st.model, []json.RawMessage{part}, "", gjson.Result{}), nil, false, nil
			}
		}
		return nil, nil, false, nil

	case "interaction.completed", "interaction.complete", "finish":
		st.terminated = true
		inter := root.Get("interaction")
		if id := strings.TrimSpace(inter.Get("id").String()); id != "" {
			st.id = id
		}
		if m := strings.TrimSpace(inter.Get("model").String()); m != "" {
			st.model = m
		}
		if err := checkInteractionsTerminalStatus(root, inter); err != nil {
			return nil, nil, true, err
		}
		usageNode := extractInteractionsUsageNode(root, inter)
		detail := parseInteractionsUsageDetail(usageNode)
		chunk := buildGeminiResponseFromInteractions(st.id, st.model, nil, mapInteractionsFinishToGemini(root, inter), usageNode)
		return chunk, &detail, true, nil
	}
	return nil, nil, false, nil
}

func interactionsStepToGeminiParts(step gjson.Result) []json.RawMessage {
	switch step.Get("type").String() {
	case "function_call":
		return []json.RawMessage{interactionsFunctionStepToGeminiPart(step)}
	case "thought":
		parts := interactionsContentToGeminiParts(step.Get("summary"), true)
		if len(parts) == 0 {
			parts = interactionsContentToGeminiParts(step.Get("content"), true)
		}
		if sig := strings.TrimSpace(step.Get("signature").String()); sig != "" {
			if len(parts) == 0 {
				p := buildGeminiTextPart("", true)
				p, _ = sjson.SetBytes(p, "thoughtSignature", sig)
				parts = append(parts, p)
			} else {
				last, _ := sjson.SetBytes(parts[len(parts)-1], "thoughtSignature", sig)
				parts[len(parts)-1] = last
			}
		}
		return parts
	default:
		return interactionsContentToGeminiParts(step.Get("content"), false)
	}
}

func interactionsFunctionStepToGeminiPart(step gjson.Result) []byte {
	part := []byte(`{"functionCall":{"name":"","args":{}}}`)
	part, _ = sjson.SetBytes(part, "functionCall.name", step.Get("name").String())
	if id := strings.TrimSpace(step.Get("id").String()); id != "" {
		part, _ = sjson.SetBytes(part, "functionCall.id", id)
	} else if cid := strings.TrimSpace(step.Get("call_id").String()); cid != "" {
		part, _ = sjson.SetBytes(part, "functionCall.id", cid)
	}
	args := step.Get("arguments")
	if args.Exists() {
		if args.Type == gjson.String && gjson.Valid(args.String()) {
			part, _ = sjson.SetRawBytes(part, "functionCall.args", []byte(args.String()))
		} else if args.IsObject() {
			part, _ = sjson.SetRawBytes(part, "functionCall.args", []byte(args.Raw))
		}
	}
	return part
}

func interactionsContentToGeminiParts(content gjson.Result, thought bool) []json.RawMessage {
	if !content.Exists() {
		return nil
	}
	if content.Type == gjson.String {
		return []json.RawMessage{buildGeminiTextPart(content.String(), thought)}
	}
	var out []json.RawMessage
	addOne := func(item gjson.Result) {
		if item.Get("type").String() == "image" || item.Get("data").Exists() {
			mime := item.Get("mime_type").String()
			if mime == "" {
				mime = "image/png"
			}
			p := []byte(`{"inlineData":{"mimeType":"","data":""}}`)
			p, _ = sjson.SetBytes(p, "inlineData.mimeType", mime)
			p, _ = sjson.SetBytes(p, "inlineData.data", item.Get("data").String())
			out = append(out, p)
			return
		}
		if txt := item.Get("text"); txt.Exists() {
			out = append(out, buildGeminiTextPart(txt.String(), thought))
		}
	}
	if content.IsArray() {
		content.ForEach(func(_, item gjson.Result) bool {
			addOne(item)
			return true
		})
	} else if content.IsObject() {
		addOne(content)
	}
	return out
}

func buildGeminiTextPart(text string, thought bool) []byte {
	p := []byte(`{"text":""}`)
	p, _ = sjson.SetBytes(p, "text", text)
	if thought {
		p, _ = sjson.SetBytes(p, "thought", true)
	}
	return p
}

func buildGeminiResponseFromInteractions(id, model string, parts []json.RawMessage, finishReason string, usageNode gjson.Result) []byte {
	resp := []byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[]}}]}`)
	if id != "" {
		resp, _ = sjson.SetBytes(resp, "responseId", id)
	}
	if model != "" {
		resp, _ = sjson.SetBytes(resp, "modelVersion", model)
	}
	if len(parts) > 0 {
		rawParts, _ := json.Marshal(parts)
		resp, _ = sjson.SetRawBytes(resp, "candidates.0.content.parts", rawParts)
	}
	if finishReason != "" {
		resp, _ = sjson.SetBytes(resp, "candidates.0.finishReason", finishReason)
	}
	if usageNode.Exists() {
		inTok := firstInteractionsInt(usageNode, "total_input_tokens", "input_tokens", "promptTokenCount")
		outTok := firstInteractionsInt(usageNode, "total_output_tokens", "output_tokens", "candidatesTokenCount")
		totTok := firstInteractionsInt(usageNode, "total_tokens", "totalTokenCount")
		if totTok == 0 {
			totTok = inTok + outTok
		}
		resp, _ = sjson.SetBytes(resp, "usageMetadata.promptTokenCount", inTok)
		resp, _ = sjson.SetBytes(resp, "usageMetadata.candidatesTokenCount", outTok)
		resp, _ = sjson.SetBytes(resp, "usageMetadata.totalTokenCount", totTok)
		if cached := firstInteractionsInt(usageNode, "cached_input_tokens", "cachedContentTokenCount"); cached > 0 {
			resp, _ = sjson.SetBytes(resp, "usageMetadata.cachedContentTokenCount", cached)
		}
		if thoughts := firstInteractionsInt(usageNode, "total_thought_tokens", "reasoning_tokens", "thoughtsTokenCount"); thoughts > 0 {
			resp, _ = sjson.SetBytes(resp, "usageMetadata.thoughtsTokenCount", thoughts)
		}
	}
	return resp
}

func extractInteractionsUsageNode(root, inter gjson.Result) gjson.Result {
	if u := inter.Get("usage"); u.Exists() {
		return u
	}
	return root.Get("usage")
}

func parseInteractionsUsageDetail(u gjson.Result) usage.Detail {
	if !u.Exists() {
		return usage.Detail{}
	}
	inTok := firstInteractionsInt(u, "total_input_tokens", "input_tokens")
	outTok := firstInteractionsInt(u, "total_output_tokens", "output_tokens")
	totTok := firstInteractionsInt(u, "total_tokens")
	if totTok == 0 {
		totTok = inTok + outTok
	}
	return usage.Detail{
		InputTokens:     inTok,
		OutputTokens:    outTok,
		TotalTokens:     totTok,
		CachedTokens:    firstInteractionsInt(u, "cached_input_tokens"),
		ReasoningTokens: firstInteractionsInt(u, "total_thought_tokens", "reasoning_tokens"),
	}
}

func firstInteractionsInt(node gjson.Result, keys ...string) int64 {
	for _, k := range keys {
		if v := node.Get(k); v.Exists() {
			return v.Int()
		}
	}
	return 0
}

func mapInteractionsFinishToGemini(root, inter gjson.Result) string {
	fr := strings.ToLower(strings.TrimSpace(inter.Get("finish_reason").String()))
	if fr == "" {
		fr = strings.ToLower(strings.TrimSpace(root.Get("finish_reason").String()))
	}
	switch fr {
	case "safety", "content_filter":
		return "SAFETY"
	case "recitation":
		return "RECITATION"
	case "max_tokens", "max_output_tokens", "length":
		return "MAX_TOKENS"
	}
	if strings.EqualFold(strings.TrimSpace(inter.Get("status").String()), "incomplete") {
		return "MAX_TOKENS"
	}
	return "STOP"
}

func checkInteractionsTerminalStatus(root, inter gjson.Result) error {
	if errObj := root.Get("error"); errObj.Exists() && errObj.IsObject() {
		code := firstNonEmptyStr(errObj.Get("code").String(), errObj.Get("status").String())
		msg := firstNonEmptyStr(errObj.Get("message").String(), "Google Interactions request failed")
		return statusErr{code: mapInteractionsErrorStatus(code), msg: msg}
	}
	status := firstNonEmptyStr(inter.Get("status").String(), root.Get("status").String())
	if status != "" && status != "completed" && status != "requires_action" && status != "incomplete" {
		return statusErr{code: 502, msg: fmt.Sprintf("Google Interactions API completed with status: %s", status)}
	}
	return nil
}

func mapInteractionsErrorStatus(code string) int {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "INVALID_ARGUMENT", "400":
		return 400
	case "UNAUTHENTICATED", "401":
		return 401
	case "PERMISSION_DENIED", "403":
		return 403
	case "NOT_FOUND", "404":
		return 404
	case "RESOURCE_EXHAUSTED", "RATE_LIMIT_EXCEEDED", "429":
		return 429
	case "UNAVAILABLE", "503":
		return 503
	case "DEADLINE_EXCEEDED", "504":
		return 504
	default:
		return 502
	}
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func camelObjectToSnakeJSON(raw []byte) []byte {
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return raw
	}
	out, err := json.Marshal(camelValueToSnake(decoded))
	if err != nil {
		return raw
	}
	return out
}

func camelValueToSnake(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			out[camelKeyToSnake(k)] = camelValueToSnake(val)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i := range typed {
			out[i] = camelValueToSnake(typed[i])
		}
		return out
	default:
		return v
	}
}

func camelKeyToSnake(s string) string {
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && runes[i-1] != '_' && (!unicode.IsUpper(runes[i-1]) || (i+1 < len(runes) && unicode.IsLower(runes[i+1]))) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
