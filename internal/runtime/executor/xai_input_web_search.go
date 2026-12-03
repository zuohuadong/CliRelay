package executor

import (
	"bytes"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

// Replayed hosted web-search calls.
//
// A Responses client replays the model's earlier hosted-tool calls as input
// items, and xAI types `web_search_call.action` as a struct that requires `url`.
// Codex and the other Responses producers only guarantee `action.type` and, for
// a search, `action.query`, so continuing such a thread on a Grok model fails the
// whole request with 422 before the first token:
//
//	Failed to deserialize the JSON body into the target type:
//	input[207]: invalid "web_search_call" item: action: missing field `url`
//
// The search already ran; xAI executes its own when the tool is declared. The
// item is therefore dropped rather than repaired: inventing a url would replay a
// page the model never opened, and an empty string is what a strict serde would
// accept while the model then reads it as a real source. Only items xAI can
// deserialize are kept, byte for byte.

// xaiWebSearchActionHasURL reports whether a replayed web_search_call action is
// shaped the way xAI's deserializer demands: an object carrying a non-empty url.
func xaiWebSearchActionHasURL(action gjson.Result) bool {
	if !action.IsObject() {
		return false
	}
	url := action.Get("url")
	return url.Type == gjson.String && url.String() != ""
}

// sanitizeXAIWebSearchInputItems removes replayed web_search_call items whose
// action xAI would reject, and reports how many it removed.
//
// The input array is rebuilt in one pass: a long Codex thread carries hundreds of
// items, and deleting through a path per item would re-encode the body for each.
func sanitizeXAIWebSearchInputItems(body []byte) ([]byte, int) {
	input := gjson.GetBytes(body, "input")
	if len(body) == 0 || !input.IsArray() {
		return body, 0
	}
	needsRewrite := false
	input.ForEach(func(_, item gjson.Result) bool {
		needsRewrite = item.Get("type").String() == "web_search_call" && !xaiWebSearchActionHasURL(item.Get("action"))
		return !needsRewrite
	})
	if !needsRewrite {
		return body, 0
	}
	var out bytes.Buffer
	out.Grow(len(input.Raw))
	out.WriteByte('[')
	kept := 0
	removed := 0
	input.ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() == "web_search_call" && !xaiWebSearchActionHasURL(item.Get("action")) {
			removed++
			return true
		}
		if kept > 0 {
			out.WriteByte(',')
		}
		kept++
		out.WriteString(item.Raw)
		return true
	})
	out.WriteByte(']')
	if removed == 0 {
		return body, 0
	}
	log.Debugf("xai executor: dropped %d web_search_call input item(s) without action.url", removed)
	return util.MutateTopLevelObject(body, map[string][]byte{"input": out.Bytes()}, nil), removed
}
