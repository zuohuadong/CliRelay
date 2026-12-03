package executor

import (
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// dropToolChoiceWithoutTools removes a tool_choice that no longer has any tool
// to point at.
//
// xAI answers 400 "Invalid request content: A tool_choice was set on the request
// but no tools were specified." OpenAI tolerates the combination, so clients
// that target it (Codex among them) do send tool_choice alone, and our own
// rewrites can leave an empty tool list behind (tool_search removal, filtered
// custom tools). Sending the dropped field is always safer than the 400.
func dropToolChoiceWithoutTools(body []byte) []byte {
	if len(body) == 0 || !gjson.GetBytes(body, "tool_choice").Exists() {
		return body
	}
	if xaiHasToolDeclarations(body) {
		return body
	}
	updated, err := sjson.DeleteBytes(body, "tool_choice")
	if err != nil {
		return body
	}
	if updated, err = sjson.DeleteBytes(updated, "parallel_tool_calls"); err != nil {
		return body
	}
	return updated
}

// xaiHasToolDeclarations reports whether the request still declares at least one
// tool. Responses requests keep them under "tools"; a Lite payload may carry
// them as an input item, which the flattening step lifts before this runs.
func xaiHasToolDeclarations(body []byte) bool {
	if tools := gjson.GetBytes(body, "tools"); tools.Exists() {
		if tools.IsArray() && len(tools.Array()) > 0 {
			return true
		}
		if tools.IsObject() && len(tools.Map()) > 0 {
			return true
		}
	}
	return false
}
