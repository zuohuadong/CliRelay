package executor

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// CopilotCompatRule captures upstream compat.json wire routing rules per model.
type CopilotCompatRule struct {
	Endpoint         string
	SystemPromptMode string // "instructions" or "system"
	DefaultEffort    string
}

var copilotExactCompatRules = map[string]CopilotCompatRule{
	"claude-fable-5":       {Endpoint: "/v1/messages", DefaultEffort: "medium"},
	"claude-fable-5.1":     {Endpoint: "/v1/messages", DefaultEffort: "medium"},
	"claude-fable-5.2":     {Endpoint: "/v1/messages", DefaultEffort: "medium"},
	"claude-haiku-4.5":     {Endpoint: "/v1/messages"},
	"claude-haiku-5.5":     {Endpoint: "/v1/messages", DefaultEffort: "medium"},
	"claude-opus-4.8-fast": {Endpoint: "/v1/messages", DefaultEffort: "medium"},
	"claude-opus-5.5":      {Endpoint: "/v1/messages", DefaultEffort: "medium"},
	"claude-sonnet-5":      {Endpoint: "/v1/messages", DefaultEffort: "medium"},
	"claude-sonnet-5.5":    {Endpoint: "/v1/messages", DefaultEffort: "medium"},
	"gemini-4-argon":       {Endpoint: "/chat/completions", DefaultEffort: "medium"},
	"gemini-4-carbon":      {Endpoint: "/chat/completions", DefaultEffort: "medium"},
	"gemini-4-hydrogen":    {Endpoint: "/chat/completions", DefaultEffort: "medium"},
	"gemini-4-neon":        {Endpoint: "/chat/completions", DefaultEffort: "medium"},
	"kimi-k3":              {Endpoint: "/chat/completions", DefaultEffort: "high"},
	"gpt-5.3-codex":        {Endpoint: "/responses", SystemPromptMode: "instructions", DefaultEffort: "medium"},
	"gpt-5.6-luna":         {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"gpt-5.6-sol":          {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"gpt-6-astra":          {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"gpt-6-luna-decisions": {Endpoint: "/v1/decisions"},
	"gpt-6-luna":           {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"gpt-6-sol":            {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"gpt-6.1-sol":          {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"gpt-6.1-terra":        {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"gpt-6.2-astra":        {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"gpt-6.2-sol":          {Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"},
	"grok-4.6":             {Endpoint: "/responses", SystemPromptMode: "instructions", DefaultEffort: "medium"},
	"grok-4.7":             {Endpoint: "/responses", SystemPromptMode: "instructions", DefaultEffort: "high"},
	"mai-code-1.1-flash":   {Endpoint: "/responses", SystemPromptMode: "instructions", DefaultEffort: "medium"},
	"mai-code-2":           {Endpoint: "/responses", SystemPromptMode: "instructions", DefaultEffort: "medium"},
	"mai-code-2-flash":     {Endpoint: "/responses", SystemPromptMode: "instructions", DefaultEffort: "medium"},
}

// ResolveCopilotVirtualTierModel maps Copilot Auto / Fusion virtual tier IDs onto
// concrete Copilot upstream models.
func ResolveCopilotVirtualTierModel(modelName string) string {
	norm := strings.ToLower(strings.TrimSpace(modelName))
	switch norm {
	case "copilot-auto", "auto", "fusion-standard":
		return "gpt-5"
	case "fusion-high":
		return "claude-sonnet-4.5"
	case "fusion-max":
		return "claude-opus-4.6"
	default:
		return strings.TrimSpace(modelName)
	}
}

// LookupCopilotCompatRule resolves the upstream protocol rule for a Copilot model.
func LookupCopilotCompatRule(modelName string) CopilotCompatRule {
	norm := strings.ToLower(strings.TrimSpace(ResolveCopilotVirtualTierModel(modelName)))
	if rule, ok := copilotExactCompatRules[norm]; ok {
		return rule
	}
	switch {
	case strings.Contains(norm, "codex"), strings.HasPrefix(norm, "mai-code"):
		return CopilotCompatRule{Endpoint: "/responses", SystemPromptMode: "instructions", DefaultEffort: "medium"}
	case strings.HasPrefix(norm, "gpt-5.6-"), strings.HasPrefix(norm, "gpt-6"):
		return CopilotCompatRule{Endpoint: "/responses", SystemPromptMode: "system", DefaultEffort: "medium"}
	case strings.HasPrefix(norm, "grok-4.6"), strings.HasPrefix(norm, "grok-4.7"):
		return CopilotCompatRule{Endpoint: "/responses", SystemPromptMode: "instructions", DefaultEffort: "medium"}
	default:
		return CopilotCompatRule{Endpoint: "/chat/completions"}
	}
}

// DetectCopilotInitiator determines X-Initiator ("agent" vs "user") so tool-loop
// continuation turns do not burn separate user-initiated Copilot billing units.
func DetectCopilotInitiator(payload []byte) string {
	if len(payload) == 0 {
		return "user"
	}
	root := gjson.ParseBytes(payload)
	if msgs := root.Get("messages"); msgs.IsArray() {
		arr := msgs.Array()
		for _, msg := range arr {
			role := strings.ToLower(strings.TrimSpace(msg.Get("role").String()))
			if role == "tool" || role == "function" {
				return "agent"
			}
			if content := msg.Get("content"); content.IsArray() {
				for _, part := range content.Array() {
					if part.Get("type").String() == "tool_result" {
						return "agent"
					}
				}
			}
		}
		if len(arr) > 0 && strings.EqualFold(arr[len(arr)-1].Get("role").String(), "assistant") {
			return "agent"
		}
	}
	if input := root.Get("input"); input.IsArray() {
		arr := input.Array()
		for _, item := range arr {
			switch item.Get("type").String() {
			case "function_call_output", "custom_tool_call_output", "tool_result":
				return "agent"
			}
			if strings.EqualFold(item.Get("role").String(), "tool") {
				return "agent"
			}
		}
		if len(arr) > 0 {
			last := arr[len(arr)-1]
			if last.Get("type").String() == "function_call" || strings.EqualFold(last.Get("role").String(), "assistant") {
				return "agent"
			}
		}
	}
	if contents := root.Get("contents"); contents.IsArray() {
		for _, c := range contents.Array() {
			if strings.EqualFold(c.Get("role").String(), "function") {
				return "agent"
			}
			for _, p := range c.Get("parts").Array() {
				if p.Get("functionResponse").Exists() {
					return "agent"
				}
			}
		}
	}
	return "user"
}

// DetectCopilotVision reports whether payload contains multimodal image inputs
// requiring Copilot-Vision-Request: true.
func DetectCopilotVision(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	if !bytes.Contains(payload, []byte("image")) && !bytes.Contains(payload, []byte("inlineData")) && !bytes.Contains(payload, []byte("inline_data")) {
		return false
	}
	root := gjson.ParseBytes(payload)
	for _, msg := range root.Get("messages").Array() {
		for _, part := range msg.Get("content").Array() {
			switch part.Get("type").String() {
			case "image_url", "image", "input_image":
				return true
			}
		}
	}
	for _, item := range root.Get("input").Array() {
		if item.Get("type").String() == "input_image" {
			return true
		}
		for _, part := range item.Get("content").Array() {
			if part.Get("type").String() == "input_image" || part.Get("type").String() == "image_url" {
				return true
			}
		}
	}
	for _, c := range root.Get("contents").Array() {
		for _, p := range c.Get("parts").Array() {
			if p.Get("inlineData").Exists() || p.Get("inline_data").Exists() {
				return true
			}
		}
	}
	return false
}

// NormalizeCopilotResponsesBody normalizes Responses API system prompt placement
// ("instructions" vs leading "system" input item) according to compat.json.
func NormalizeCopilotResponsesBody(modelName string, body []byte, stream bool) []byte {
	rule := LookupCopilotCompatRule(modelName)
	resolvedModel := ResolveCopilotVirtualTierModel(modelName)
	body, _ = sjson.SetBytes(body, "model", resolvedModel)
	body, _ = sjson.SetBytes(body, "stream", stream)
	if rule.SystemPromptMode == "system" {
		if instr := strings.TrimSpace(gjson.GetBytes(body, "instructions").String()); instr != "" {
			sysItem := `{"type":"message","role":"system","content":[{"type":"input_text","text":""}]}`
			sysItem, _ = sjson.Set(sysItem, "content.0.text", instr)
			existing := gjson.GetBytes(body, "input")
			merged := "[" + sysItem
			if existing.IsArray() {
				for _, item := range existing.Array() {
					merged += "," + item.Raw
				}
			} else if existing.Type == gjson.String && existing.String() != "" {
				userItem := `{"type":"message","role":"user","content":[{"type":"input_text","text":""}]}`
				userItem, _ = sjson.Set(userItem, "content.0.text", existing.String())
				merged += "," + userItem
			}
			merged += "]"
			body, _ = sjson.SetRawBytes(body, "input", []byte(merged))
			body, _ = sjson.DeleteBytes(body, "instructions")
		}
	}
	return body
}
