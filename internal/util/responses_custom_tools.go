package util

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// ResponsesCustomToolInputSchema is the JSON object schema advertised when a
// Responses custom tool is bridged onto a function-only target protocol.
const ResponsesCustomToolInputSchema = `{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`

// ResponsesCustomToolDescription returns the description for a bridged
// non-apply_patch Responses custom tool. When format.type is "grammar" with a
// non-empty definition, the JSON input wrapper contract and grammar definition
// are appended so cross-protocol translators do not silently drop constraints.
func ResponsesCustomToolDescription(tool gjson.Result) string {
	description := tool.Get("description").String()
	if description == "" {
		description = tool.Get("function.description").String()
	}
	format := tool.Get("format")
	if !format.IsObject() || !strings.EqualFold(strings.TrimSpace(format.Get("type").String()), "grammar") {
		return description
	}
	syntax := strings.TrimSpace(format.Get("syntax").String())
	definition := format.Get("definition").String()
	if definition == "" {
		if nested := format.Get("grammar"); nested.IsObject() {
			if syntax == "" {
				syntax = strings.TrimSpace(nested.Get("syntax").String())
			}
			definition = nested.Get("definition").String()
		}
	}
	if definition == "" {
		return description
	}
	header := "Input grammar:"
	if syntax != "" {
		header = fmt.Sprintf("Input grammar (%s):", syntax)
	}
	guidance := "Call this tool with a JSON object whose input field matches the following grammar.\n\n" + header + "\n" + definition
	if strings.TrimSpace(description) == "" {
		return guidance
	}
	return strings.TrimRight(description, " \t\r\n") + "\n\n" + guidance
}
