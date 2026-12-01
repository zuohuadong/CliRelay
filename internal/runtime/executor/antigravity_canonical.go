package executor

import (
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// The Antigravity upstream reads proto-JSON, which accepts both camelCase and
// snake_case spellings of the same field. Sending both at once is not the same
// as sending either: the upstream sees duplicate oneof members and rejects the
// request with a bare 400 that names no field. Our entrypoint translators each
// emit a different spelling, so the last point they share canonicalizes the
// containers before the request goes out.

// antigravityProtoKey returns the camelCase spelling for the snake_case keys
// that appear in the payloads our translators produce.
func antigravityProtoKey(key string) string {
	switch normalizeAntigravityProtoKey(key) {
	case "maxoutputtokens":
		return "maxOutputTokens"
	case "thinkingconfig":
		return "thinkingConfig"
	case "thinkingbudget":
		return "thinkingBudget"
	case "includethoughts":
		return "includeThoughts"
	case "thinkinglevel":
		return "thinkingLevel"
	case "toolconfig":
		return "toolConfig"
	case "functioncallingconfig":
		return "functionCallingConfig"
	case "allowedfunctionnames":
		return "allowedFunctionNames"
	case "stopsequences":
		return "stopSequences"
	case "responsemimetype":
		return "responseMimeType"
	case "responseschema":
		return "responseSchema"
	case "candidatescount":
		return "candidateCount"
	case "presencepenalty":
		return "presencePenalty"
	case "frequencypenalty":
		return "frequencyPenalty"
	case "topk":
		return "topK"
	case "topp":
		return "topP"
	}
	return key
}

func normalizeAntigravityProtoKey(key string) string {
	var b strings.Builder
	b.Grow(len(key))
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c == '_' {
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

func escapeAntigravityProtoKey(key string) string {
	var b strings.Builder
	b.Grow(len(key))
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (i == 0 && (c == ':' || c == '[' || c == '{' || c == '!')) ||
			c == '.' || c == '\\' || c == '|' || c == '#' || c == '*' || c == '?' || c == '@' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// mergeAntigravityProtoObject merges src into the object at dstPath. Existing
// destination keys win, matched by their case- and underscore-insensitive
// proto-JSON form, and a key is written with its canonical camelCase spelling.
func mergeAntigravityProtoObject(payload []byte, dstPath string, src gjson.Result) []byte {
	if len(payload) == 0 || !src.IsObject() {
		return payload
	}
	existing := make(map[string]struct{})
	dst := gjson.GetBytes(payload, dstPath)
	if dst.IsObject() {
		dst.ForEach(func(key, _ gjson.Result) bool {
			existing[normalizeAntigravityProtoKey(key.String())] = struct{}{}
			return true
		})
	} else if dst.Exists() {
		payload, _ = sjson.DeleteBytes(payload, dstPath)
		dst = gjson.Result{}
	}
	if !dst.IsObject() {
		payload, _ = sjson.SetBytes(payload, dstPath, map[string]any{})
	}
	src.ForEach(func(key, value gjson.Result) bool {
		k := antigravityProtoKey(key.String())
		norm := normalizeAntigravityProtoKey(k)
		if _, ok := existing[norm]; ok {
			return true
		}
		payload, _ = sjson.SetRawBytes(payload, dstPath+"."+escapeAntigravityProtoKey(k), []byte(value.Raw))
		existing[norm] = struct{}{}
		return true
	})
	return payload
}

// canonicalizeAntigravityGenerationConfig merges the snake_case
// generation_config container into generationConfig and removes the duplicate.
func canonicalizeAntigravityGenerationConfig(payload []byte) []byte {
	if !gjson.GetBytes(payload, "request").Exists() {
		return payload
	}
	if snake := gjson.GetBytes(payload, "request.generation_config"); snake.Exists() {
		payload = mergeAntigravityProtoObject(payload, "request.generationConfig", snake)
		payload, _ = sjson.DeleteBytes(payload, "request.generation_config")
	}
	gen := gjson.GetBytes(payload, "request.generationConfig")
	if !gen.IsObject() {
		return payload
	}
	for _, alias := range []string{"max_output_tokens", "thinking_config", "response_mime_type", "response_schema", "stop_sequences", "candidate_count"} {
		value := gen.Get(alias)
		if !value.Exists() {
			continue
		}
		payload = mergeAntigravityProtoObject(payload, "request.generationConfig", gjson.Parse(`{"`+antigravityProtoKey(alias)+`":`+value.Raw+`}`))
		payload, _ = sjson.DeleteBytes(payload, "request.generationConfig."+escapeAntigravityProtoKey(alias))
	}
	if thinking := gjson.GetBytes(payload, "request.generationConfig.thinking_config"); thinking.Exists() {
		payload = mergeAntigravityProtoObject(payload, "request.generationConfig.thinkingConfig", thinking)
		payload, _ = sjson.DeleteBytes(payload, "request.generationConfig.thinking_config")
	}
	for _, prefix := range []string{"request.generationConfig.thinkingConfig", "request.generationConfig.thinking_config"} {
		payload = canonicalizeAntigravityAliasKeys(payload, prefix, map[string]string{
			"thinking_budget":  "thinkingBudget",
			"include_thoughts": "includeThoughts",
			"thinking_level":   "thinkingLevel",
		})
	}
	return payload
}

// canonicalizeAntigravityAliasKeys renames known snake_case members of one
// object, preserving an existing camelCase member.
func canonicalizeAntigravityAliasKeys(payload []byte, prefix string, aliases map[string]string) []byte {
	for alias, canonical := range aliases {
		value := gjson.GetBytes(payload, prefix+"."+alias)
		if !value.Exists() {
			continue
		}
		if !gjson.GetBytes(payload, prefix+"."+canonical).Exists() {
			payload, _ = sjson.SetRawBytes(payload, prefix+"."+canonical, []byte(value.Raw))
		}
		payload, _ = sjson.DeleteBytes(payload, prefix+"."+alias)
	}
	return payload
}

// canonicalizeAntigravityToolConfig folds every acceptable spelling of the tool
// configuration into request.toolConfig before the Claude path sets VALIDATED.
func canonicalizeAntigravityToolConfig(payload []byte) []byte {
	if !gjson.GetBytes(payload, "request").Exists() {
		return payload
	}
	for _, path := range []string{"request.toolConfig", "request.tool_config", "toolConfig", "tool_config"} {
		node := gjson.GetBytes(payload, path)
		if !node.Exists() {
			continue
		}
		if path != "request.toolConfig" {
			payload = mergeAntigravityProtoObject(payload, "request.toolConfig", node)
			payload, _ = sjson.DeleteBytes(payload, path)
		}
	}
	if !gjson.GetBytes(payload, "request.toolConfig").IsObject() {
		return payload
	}
	if snake := gjson.GetBytes(payload, "request.toolConfig.function_calling_config"); snake.Exists() {
		payload = mergeAntigravityProtoObject(payload, "request.toolConfig.functionCallingConfig", snake)
		payload, _ = sjson.DeleteBytes(payload, "request.toolConfig.function_calling_config")
	}
	for _, prefix := range []string{"request.toolConfig.functionCallingConfig", "request.toolConfig.function_calling_config"} {
		payload = canonicalizeAntigravityAliasKeys(payload, prefix, map[string]string{
			"allowed_function_names": "allowedFunctionNames",
		})
	}
	return payload
}

func antigravityToolChoiceModeIsNone(payload []byte) bool {
	for _, path := range []string{
		"request.toolConfig.functionCallingConfig.mode",
		"request.toolConfig.function_calling_config.mode",
	} {
		if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(payload, path).String()), "NONE") {
			return true
		}
	}
	return false
}

// stripAntigravityMaxOutputTokens removes maxOutputTokens and every alias of it,
// pruning a generation_config that only held that field.
func stripAntigravityMaxOutputTokens(payload []byte) []byte {
	for _, path := range []string{
		"request.generationConfig.maxOutputTokens",
		"request.generationConfig.max_output_tokens",
		"request.generation_config.maxOutputTokens",
		"request.generation_config.max_output_tokens",
	} {
		payload, _ = sjson.DeleteBytes(payload, path)
	}
	if gen := gjson.GetBytes(payload, "request.generation_config"); gen.IsObject() && len(gen.Map()) == 0 {
		payload, _ = sjson.DeleteBytes(payload, "request.generation_config")
	}
	return payload
}
