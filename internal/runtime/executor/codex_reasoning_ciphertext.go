package executor

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Reasoning ciphertext and client `include` for the Codex upstream.
//
// A Responses request replays earlier reasoning as items carrying an opaque
// `encrypted_content`. Only the model family that wrote it can read it back, so
// a conversation that began on Claude or Gemini and moves to a Codex model
// arrives with ciphertext the ChatGPT backend cannot decrypt, and the whole
// request is refused with `invalid_encrypted_content`. The Responses translators
// carry other vendors' signatures in that same field, and nothing between the
// client and the upstream looked at it.
//
// Two layers handle it. Before sending, ciphertext that is plainly not OpenAI's
// is removed (below). After the upstream refuses a request anyway, the sender
// strips every reasoning ciphertext and retries once (codex_responses_send.go),
// which is the only thing that can catch OpenAI ciphertext minted for a
// different account or organization. The websocket transport has no such retry
// (the refusal arrives as an event on a connection that may carry other turns),
// so it gets the first layer only.

// codexOpenAICiphertextPrefix is how OpenAI's reasoning ciphertext begins: it is
// a Fernet token, whose base64 form always opens with the version byte and the
// zero high bytes of the timestamp. Claude signatures, Gemini thought signatures
// and the `claude-redacted-thinking:` prefix the translators add all start
// differently.
const codexOpenAICiphertextPrefix = "gAAAA"

// codexEncryptedContentKey is matched with its quotes so the include entry
// "reasoning.encrypted_content", which every translated request carries, does
// not make an otherwise ciphertext-free body look like it has work to do.
var codexEncryptedContentKey = []byte(`"encrypted_content"`)

func isForeignCodexCiphertext(ciphertext string) bool {
	// An empty value is not foreign ciphertext; the upstream accepts it, and
	// dropping it before sending would change histories that are fine as-is.
	return ciphertext != "" && !strings.HasPrefix(ciphertext, codexOpenAICiphertextPrefix)
}

func anyCodexCiphertext(string) bool { return true }

// dropCodexReasoningItems removes reasoning input items whose ciphertext drop
// selects, and returns how many it removed.
//
// The whole item goes, not just its ciphertext field: a reasoning item without
// ciphertext carries nothing the model can use (summaries are never fed back),
// and a half-empty one invites the upstream to look it up by id.
//
// The predicate decides what an empty `encrypted_content` means: the up-front
// filter keeps it because the upstream accepts empty values, while the retry
// filter removes it, because a compaction request can be refused for carrying
// reasoning items whose ciphertext is empty.
func dropCodexReasoningItems(body []byte, drop func(ciphertext string) bool) ([]byte, int) {
	if len(body) == 0 || !bytes.Contains(body, codexEncryptedContentKey) {
		return body, 0
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, 0
	}
	kept := make([][]byte, 0, 16)
	dropped := 0
	input.ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() == "reasoning" {
			ciphertext := item.Get("encrypted_content")
			if ciphertext.Type == gjson.String && drop(ciphertext.String()) {
				dropped++
				return true
			}
		}
		// Codex's inter-agent agent_message items carry the sender's reasoning
		// as an encrypted_content part inside their content array. That
		// ciphertext is bound to the account that minted it just like a
		// reasoning item's, so a retry that only strips top-level reasoning
		// items still trips over it.
		raw, removed := dropCodexNestedCiphertextParts(item, drop)
		if removed > 0 {
			dropped += removed
			if len(raw) > 0 {
				kept = append(kept, raw)
			}
			return true
		}
		kept = append(kept, []byte(item.Raw))
		return true
	})
	if dropped == 0 {
		return body, 0
	}
	rebuilt := make([]byte, 0, len(input.Raw))
	rebuilt = append(rebuilt, '[')
	for i, raw := range kept {
		if i > 0 {
			rebuilt = append(rebuilt, ',')
		}
		rebuilt = append(rebuilt, raw...)
	}
	rebuilt = append(rebuilt, ']')
	updated, err := sjson.SetRawBytes(body, "input", rebuilt)
	if err != nil {
		return body, 0
	}
	return updated, dropped
}

// dropCodexNestedCiphertextParts removes encrypted_content parts nested in an
// input item's content or output array. The rewritten item is returned along
// with the number of parts removed; a nil item means the parts were all it had
// left.
//
// Both arrays are checked because the wire shape puts a message's or an
// agent_message's parts in content and a function_call_output's parts in
// output. An item whose parts were all encrypted carries nothing the model can
// read, so it is dropped rather than left behind empty.
func dropCodexNestedCiphertextParts(item gjson.Result, drop func(ciphertext string) bool) ([]byte, int) {
	raw := []byte(item.Raw)
	removed := 0
	for _, field := range [...]string{"content", "output"} {
		parts := item.Get(field)
		if !parts.IsArray() {
			continue
		}
		kept := make([][]byte, 0, 8)
		removedParts := 0
		parts.ForEach(func(_, part gjson.Result) bool {
			ciphertext := part.Get("encrypted_content")
			if part.Get("type").String() == "encrypted_content" && ciphertext.Type == gjson.String && ciphertext.String() != "" && drop(ciphertext.String()) {
				removedParts++
				return true
			}
			kept = append(kept, []byte(part.Raw))
			return true
		})
		if removedParts == 0 {
			continue
		}
		removed += removedParts
		if len(kept) == 0 {
			next, err := sjson.DeleteBytes(raw, field)
			if err != nil {
				return nil, removed
			}
			raw = next
			continue
		}
		rebuilt := make([]byte, 0, len(parts.Raw))
		rebuilt = append(rebuilt, '[')
		for i, part := range kept {
			if i > 0 {
				rebuilt = append(rebuilt, ',')
			}
			rebuilt = append(rebuilt, part...)
		}
		rebuilt = append(rebuilt, ']')
		next, err := sjson.SetRawBytes(raw, field, rebuilt)
		if err != nil {
			return nil, removed
		}
		raw = next
	}
	if removed == 0 {
		return nil, 0
	}
	if !codexItemHasVisibleParts(raw) {
		return nil, removed
	}
	return raw, removed
}

// codexItemHasVisibleParts reports whether an item still has a content or
// output array with at least one part.
func codexItemHasVisibleParts(raw []byte) bool {
	for _, field := range [...]string{"content", "output"} {
		if parts := gjson.GetBytes(raw, field); parts.IsArray() && parts.Get("#").Int() > 0 {
			return true
		}
	}
	return false
}

// dropCodexCompactionItems removes replayed compaction items.
//
// A compaction item is an opaque blob the upstream issued (see
// isCodexCompactionItemType) and normally has to be replayed byte for byte. It is
// bound to the account that minted it just like reasoning ciphertext, so when the
// upstream has already refused the request for unreadable ciphertext the blob is
// the remaining suspect: dropping it lets the same history be compacted again
// instead of failing the turn.
func dropCodexCompactionItems(body []byte) ([]byte, int) {
	if len(body) == 0 || !bytes.Contains(body, []byte(`"compaction`)) {
		return body, 0
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, 0
	}
	kept := make([][]byte, 0, 16)
	dropped := 0
	input.ForEach(func(_, item gjson.Result) bool {
		if isCodexCompactionItemType(strings.TrimSpace(item.Get("type").String())) {
			dropped++
			return true
		}
		kept = append(kept, []byte(item.Raw))
		return true
	})
	if dropped == 0 {
		return body, 0
	}
	rebuilt := make([]byte, 0, len(input.Raw))
	rebuilt = append(rebuilt, '[')
	for i, raw := range kept {
		if i > 0 {
			rebuilt = append(rebuilt, ',')
		}
		rebuilt = append(rebuilt, raw...)
	}
	rebuilt = append(rebuilt, ']')
	updated, err := sjson.SetRawBytes(body, "input", rebuilt)
	if err != nil {
		return body, 0
	}
	return updated, dropped
}

// mergeCodexClientInclude adds the `include` entries the client asked for to the
// ones the translator wrote.
//
// The Responses->Codex translator overwrites `include` with the one value this
// proxy needs (reasoning.encrypted_content, so reasoning can be replayed), which
// silently dropped everything else a client asked for, such as
// web_search_call.action.sources or message.output_text.logprobs. Entries are
// unioned rather than replaced so the translator's value is never lost; the body
// is only rewritten when the client asked for something the translator did not.
// Other source formats are left alone: their payloads have no `include` of this
// meaning (Chat Completions and Claude have no such field).
func mergeCodexClientInclude(body, clientPayload []byte, source sdktranslator.Format) []byte {
	if source != sdktranslator.FormatOpenAIResponse {
		return body
	}
	client := gjson.GetBytes(clientPayload, "include")
	if !client.IsArray() {
		return body
	}
	merged := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	add := func(_, entry gjson.Result) bool {
		if entry.Type != gjson.String {
			return true
		}
		value := strings.TrimSpace(entry.String())
		if value == "" {
			return true
		}
		if _, dup := seen[value]; !dup {
			seen[value] = struct{}{}
			merged = append(merged, value)
		}
		return true
	}
	translated := gjson.GetBytes(body, "include")
	if translated.IsArray() {
		translated.ForEach(add)
	}
	before := len(merged)
	client.ForEach(add)
	if len(merged) == before {
		return body
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return body
	}
	return util.MutateTopLevelObject(body, map[string][]byte{"include": raw}, nil)
}

// prepareCodexResponsesBody applies the Codex-specific input rules that must run
// after translation. chatGPTBackend selects the ciphertext check, which relies on
// the ChatGPT backend's token format and so must not touch API-key upstreams.
// edits is an optional tally of what was removed (see codexBodyEdits).
func prepareCodexResponsesBody(body, clientPayload []byte, source sdktranslator.Format, chatGPTBackend bool, edits ...*codexBodyEdits) []byte {
	body = mergeCodexClientInclude(body, clientPayload, source)
	if chatGPTBackend {
		body = normalizeCodexInputAudio(body)
		body = normalizeCodexReasoningContent(body, edits...)
		var dropped int
		body, dropped = dropCodexReasoningItems(body, isForeignCodexCiphertext)
		if dropped > 0 {
			log.Debugf("codex executor: dropped %d reasoning item(s) carrying non-OpenAI encrypted_content", dropped)
			firstCodexEdits(edits).noteForeignReasoning(dropped)
		}
	}
	return body
}

// prepareCodexResponsesForUpstream scopes reasoning compatibility to the actual
// destination. API-key accounts must not get the OAuth ciphertext filter, but a
// real OpenAI endpoint still rejects replayed, visible reasoning.content.
func prepareCodexResponsesForUpstream(body, clientPayload []byte, source sdktranslator.Format, auth *cliproxyauth.Auth, baseURL string, edits ...*codexBodyEdits) []byte {
	chatGPTBackend := isCodexChatGPTBackendBaseURL(auth, baseURL)
	body = prepareCodexResponsesBody(body, clientPayload, source, chatGPTBackend, edits...)
	if !chatGPTBackend {
		target, err := url.Parse(strings.TrimSpace(baseURL))
		if err == nil && (strings.EqualFold(target.Hostname(), "api.openai.com") || strings.EqualFold(target.Hostname(), codexChatGPTHost)) {
			body = normalizeCodexReasoningContent(body, edits...)
		}
	}
	return body
}

// normalizeCodexReasoningContent removes only nonempty reasoning.content arrays
// from histories replayed to OpenAI. Compatible providers can persist visible
// reasoning there; the OpenAI input schema accepts an empty array only. Keep
// summaries, ciphertext, extensions and ordinary message/tool content intact.
// Rebuild input once so long sessions do not copy the whole body per item, and
// preserve raw JSON numbers (opaque fields may exceed float64's integer range).
func normalizeCodexReasoningContent(body []byte, edits ...*codexBodyEdits) []byte {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body
	}
	needsNormalization := false
	input.ForEach(func(_, item gjson.Result) bool {
		content := item.Get("content")
		needsNormalization = item.Get("type").String() == "reasoning" && content.IsArray() && content.Get("#").Int() > 0
		return !needsNormalization
	})
	if !needsNormalization {
		return body
	}
	removed := 0
	var out bytes.Buffer
	out.Grow(len(input.Raw))
	out.WriteByte('[')
	input.ForEach(func(index, item gjson.Result) bool {
		if index.Int() > 0 {
			out.WriteByte(',')
		}
		raw := []byte(item.Raw)
		content := item.Get("content")
		if item.Get("type").String() == "reasoning" && content.IsArray() && content.Get("#").Int() > 0 {
			raw = util.MutateTopLevelObject(raw, nil, []string{"content"})
			removed++
		}
		out.Write(raw)
		return true
	})
	out.WriteByte(']')
	if tally := firstCodexEdits(edits); tally != nil {
		tally.ReasoningContentsRemoved += removed
	}
	return util.MutateTopLevelObject(body, map[string][]byte{"input": out.Bytes()}, nil)
}
