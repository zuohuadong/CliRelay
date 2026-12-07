package executor

// Translation of a Gemini-style body into the Devin prompt history.
//
// The executor declares Gemini as its target format, so the existing translators
// turn any client protocol (OpenAI chat, Anthropic messages, Gemini) into
// {systemInstruction, contents, tools, generationConfig} first. This file is the
// last hop: Gemini parts become protobuf prompts, with the roles the upstream
// understands (1 = user, 2 = model, 4 = tool result).

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// devinPromptRequest is everything one GetChatMessage needs, in our terms.
type devinPromptRequest struct {
	SystemPrompt string
	Prompts      []devinPrompt
	Tools        []devinTool
	Temperature  *float64
	MaxTokens    int
}

// buildDevinPromptRequest reads a Gemini-style body into prompt history.
func buildDevinPromptRequest(body []byte) devinPromptRequest {
	var out devinPromptRequest

	out.SystemPrompt = geminiSystemText(body)

	if maxTokens := gjson.GetBytes(body, "generationConfig.maxOutputTokens"); maxTokens.Exists() && maxTokens.Int() > 0 {
		out.MaxTokens = int(maxTokens.Int())
	}
	if temperature := gjson.GetBytes(body, "generationConfig.temperature"); temperature.Exists() {
		value := temperature.Float()
		out.Temperature = &value
	}

	out.Tools = geminiToolsToDevin(body)

	contents := gjson.GetBytes(body, "contents")
	if !contents.IsArray() {
		return out
	}
	contents.ForEach(func(_ gjson.Result, content gjson.Result) bool {
		prompt, ok := geminiContentToDevinPrompts(content)
		if ok {
			out.Prompts = append(out.Prompts, prompt...)
		}
		return true
	})
	return out
}

// geminiSystemText joins the system instruction parts into one string.
func geminiSystemText(body []byte) string {
	instruction := gjson.GetBytes(body, "systemInstruction")
	if !instruction.Exists() {
		return ""
	}
	if instruction.Type == gjson.String {
		return instruction.String()
	}
	var parts []string
	instruction.Get("parts").ForEach(func(_ gjson.Result, part gjson.Result) bool {
		if text := part.Get("text").String(); text != "" {
			parts = append(parts, text)
		}
		return true
	})
	return strings.Join(parts, "\n\n")
}

// geminiContentToDevinPrompts converts one content block. A single Gemini turn
// can carry text, images, tool calls and tool results, which the upstream models
// as separate prompts, so one block may produce several.
func geminiContentToDevinPrompts(content gjson.Result) ([]devinPrompt, bool) {
	role := strings.ToLower(strings.TrimSpace(content.Get("role").String()))
	source := 1
	if role == "model" || role == "assistant" {
		source = 2
	}

	var text strings.Builder
	var images []devinImage
	var toolCalls []devinToolCall
	var out []devinPrompt

	content.Get("parts").ForEach(func(_ gjson.Result, part gjson.Result) bool {
		// A thought part is the model's internal reasoning; the upstream keeps it
		// out of the replayed history and regenerates it.
		if part.Get("thought").Bool() {
			return true
		}
		if inline := part.Get("inlineData"); inline.Exists() {
			data := strings.TrimSpace(inline.Get("data").String())
			if data == "" {
				if raw := strings.TrimSpace(inline.Get("fileData.fileUri").String()); strings.HasPrefix(raw, "data:") {
					if idx := strings.Index(raw, ","); idx > 0 {
						data = raw[idx+1:]
					}
				}
			}
			if data != "" {
				images = append(images, devinImage{
					Base64Data: data,
					MimeType:   strings.TrimSpace(inline.Get("mimeType").String()),
				})
			}
			return true
		}
		if call := part.Get("functionCall"); call.Exists() {
			args := call.Get("args")
			arguments := "{}"
			if args.Exists() {
				arguments = args.Raw
			}
			toolCalls = append(toolCalls, devinToolCall{
				ID:        strings.TrimSpace(call.Get("id").String()),
				Name:      strings.TrimSpace(call.Get("name").String()),
				Arguments: arguments,
			})
			return true
		}
		if response := part.Get("functionResponse"); response.Exists() {
			payload := response.Get("response")
			body := "{}"
			if payload.Exists() {
				body = payload.Raw
			}
			out = append(out, devinPrompt{
				Source:     4,
				Content:    body,
				ToolCallID: strings.TrimSpace(response.Get("id").String()),
			})
			return true
		}
		if textPart := part.Get("text").String(); textPart != "" {
			if text.Len() > 0 {
				text.WriteString("\n")
			}
			text.WriteString(textPart)
		}
		return true
	})

	if text.Len() > 0 || len(images) > 0 || len(toolCalls) > 0 {
		out = append([]devinPrompt{{
			Source:    source,
			Content:   text.String(),
			Images:    images,
			ToolCalls: toolCalls,
		}}, out...)
	}
	return out, len(out) > 0
}

// geminiToolsToDevin converts function declarations into upstream tools.
func geminiToolsToDevin(body []byte) []devinTool {
	var out []devinTool
	bodyTools := gjson.GetBytes(body, "tools")
	if !bodyTools.IsArray() {
		return nil
	}
	bodyTools.ForEach(func(_ gjson.Result, tool gjson.Result) bool {
		tool.Get("functionDeclarations").ForEach(func(_ gjson.Result, decl gjson.Result) bool {
			name := strings.TrimSpace(decl.Get("name").String())
			if name == "" {
				return true
			}
			parameters := []byte("{}")
			if schema := decl.Get("parameters"); schema.Exists() {
				parameters = []byte(schema.Raw)
			} else if schema := decl.Get("parametersJsonSchema"); schema.Exists() {
				// The Responses-to-Gemini translator writes the OpenAI tool
				// schema under parametersJsonSchema. Gemini-native bodies use
				// parameters; read either so the model sees the arguments it
				// is allowed to send.
				parameters = []byte(schema.Raw)
			}
			out = append(out, devinTool{
				Name:        name,
				Description: strings.TrimSpace(decl.Get("description").String()),
				Parameters:  parameters,
			})
			return true
		})
		return true
	})
	return out
}

// devinSessionID derives the session id (field 15.1) and the prompt-cache key
// (field 16) from the credential, the conversation's first user turn and the
// tool catalog.
//
// A gateway is stateless between requests, so the id has to be derived rather
// than remembered: two requests that start from the same conversation keep
// hitting the same upstream cache entry, and two different conversations never
// share one.
//
// The tools belong in the seed because the upstream pins a session's catalog:
// continuing a session whose tool set changed is refused with "Unable to
// process request due to an MCP configuration issue." (400), which reads as a
// broken credential and used to park the account. Two conversations that open
// with the same words — "hi", a fixed preamble, a regenerated turn — but carry
// different tools are different sessions, and now get different ids.
func devinSessionID(authID string, body []byte) string {
	var seed strings.Builder
	seed.WriteString(strings.TrimSpace(authID))
	firstUser := ""
	contents := gjson.GetBytes(body, "contents")
	if contents.IsArray() {
		contents.ForEach(func(_ gjson.Result, content gjson.Result) bool {
			if strings.EqualFold(content.Get("role").String(), "user") {
				firstUser = content.Raw
				return false
			}
			return true
		})
	}
	seed.WriteString("\x00")
	seed.WriteString(firstUser)
	seed.WriteString("\x00")
	seed.WriteString(strings.TrimSpace(gjson.GetBytes(body, "tools").Raw))

	sum := sha1.Sum([]byte(seed.String()))
	raw := sum[:16]
	// Render as a UUID so the upstream sees the shape its own client sends.
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(raw[0:4]),
		hex.EncodeToString(raw[4:6]),
		hex.EncodeToString(raw[6:8]),
		hex.EncodeToString(raw[8:10]),
		hex.EncodeToString(raw[10:16]))
}

// devinImageFromURL splits a data URL into the base64 payload and mime type.
func devinImageFromURL(url string) (devinImage, bool) {
	trimmed := strings.TrimSpace(url)
	if !strings.HasPrefix(trimmed, "data:") {
		return devinImage{}, false
	}
	comma := strings.Index(trimmed, ",")
	if comma <= 0 {
		return devinImage{}, false
	}
	header := trimmed[len("data:"):comma]
	if !strings.Contains(header, ";base64") {
		return devinImage{}, false
	}
	mime := strings.SplitN(header, ";", 2)[0]
	data := trimmed[comma+1:]
	if data == "" {
		return devinImage{}, false
	}
	if _, err := base64.StdEncoding.DecodeString(data); err != nil {
		if _, errRaw := base64.RawStdEncoding.DecodeString(data); errRaw != nil {
			return devinImage{}, false
		}
	}
	return devinImage{Base64Data: data, MimeType: mime}, true
}
