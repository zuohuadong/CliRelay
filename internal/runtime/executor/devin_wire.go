package executor

// Devin / Cognition wire format.
//
// The Devin CLI talks to server.codeium.com over Connect-RPC: a 5-byte frame
// header (flag + big-endian length) in front of a protobuf message. The message
// is not described by any published .proto, so the field numbers here were taken
// from the shipping client's traffic and are the contract this executor keeps:
//
//	GetChatMessageRequest
//	  1  ClientMetadata {1 client, 2 version, 3 session token, 4 locale,
//	                     5 os, 7 version, 12 client, 31 device fingerprint}
//	  2  system prompt (string)
//	  3  repeated prompt {1 id, 2 source(1=user,2=model,4=tool), 3 content,
//	                      6 tool call {1 id,2 name,3 arguments}, 7 tool call id,
//	                      10 image {1 base64,2 mime}, 11 thinking, 21 nothing}
//	  7  fixed flag = 5
//	  8  completion config {1 =1, 2 maxTokens, 3 =400, 5 temperature (f64),
//	                        7 =40, 8 =0.95 (f64)}
//	  10 repeated tool {1 name, 2 description, 3 parameters JSON}
//	  15 thread {1 session id, 2 turn index, 3 =4, 4 =14 on user-turn boundary}
//	  16 cascade id (session-stable prompt-cache key)
//	  20 fixed flag = 1
//	  21 model uid ("swe-2-high", "MODEL_..." ...)
//
// Response frames carry: 3 text delta, 5 stop reason, 6 tool call delta,
// 7 usage, 9 thinking delta, 10 signature, 17 message id, 21 signature type.

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"runtime"
	"strings"
	"sync"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	connectFlagData       byte = 0x00
	connectFlagCompressed byte = 0x01
	connectFlagEndStream  byte = 0x02

	// devinDefaultBaseURL is the Codeium/Devin reasoning backend.
	devinDefaultBaseURL = "https://server.codeium.com"
	// devinChatPath is the Connect-RPC method that serves chat completions.
	devinChatPath = "/exa.api_server_pb.ApiServerService/GetChatMessage"

	devinDefaultClientName    = "chisel"
	devinDefaultClientVersion = "3000.10.21"
	devinFingerprintHexLen    = 732

	devinDefaultMaxTokens = 128000

	maxConnectFrameSize      = 16 * 1024 * 1024
	maxDecompressedFrameSize = 64 * 1024 * 1024
)

// devinTool describes one tool offered to the model.
type devinTool struct {
	Name        string
	Description string
	Parameters  []byte
}

// devinToolCall is a tool call replayed in the history.
type devinToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// devinToolCallDelta is a tool call fragment streamed back in field 6.
type devinToolCallDelta struct {
	ID               string
	Name             string
	Arguments        string
	InvalidJSONStr   string
	InvalidJSONErr   string
	IsCustomToolCall bool
}

// devinImage is an image attachment on a prompt (field 10).
type devinImage struct {
	Base64Data string
	MimeType   string
}

// devinPrompt is one turn of the replayed history (repeated field 3).
type devinPrompt struct {
	MessageID  string
	Source     int // 1 = user, 2 = model, 4 = tool result
	Content    string
	Images     []devinImage
	ToolCalls  []devinToolCall
	ToolCallID string
}

// devinUsage is the token accounting from response field 7.
type devinUsage struct {
	PromptTokens     int64
	CompletionTokens int64
	CachedTokens     int64
	CacheWriteTokens int64
	StatusCode       uint64
	RequestID        string
	ModelName        string
}

// devinFrame is the decoded content of one response frame.
type devinFrame struct {
	OutputID           string
	Timestamp          uint64
	ContentText        string
	DeltaTokens        uint64
	StopReason         uint64 // 2/4 = stop, 10 = tool calls
	ToolCallDeltas     []devinToolCallDelta
	ThinkingText       string
	DeltaSignature     []byte
	DeltaSignatureType string
	MessageID          string
	Usage              *devinUsage
}

// devinDeviceFingerprint produces the 732-character hex fingerprint the client
// metadata carries. A seed makes it deterministic (per credential), which is what
// keeps one account from looking like a new device on every request.
func devinDeviceFingerprint(seed string) string {
	if seed == "" {
		var b [devinFingerprintHexLen / 2]byte
		if _, err := rand.Read(b[:]); err == nil {
			return hex.EncodeToString(b[:])
		}
		seed = uuid.NewString()
	}
	var sb strings.Builder
	for counter := 0; sb.Len() < devinFingerprintHexLen; counter++ {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s-%d", seed, counter)))
		sb.WriteString(hex.EncodeToString(sum[:]))
	}
	return sb.String()[:devinFingerprintHexLen]
}

// devinSentryTrace renders the distributed-tracing header the client sends:
// <32 hex trace>-<16 hex span>-1.
func devinSentryTrace() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		id := strings.ReplaceAll(uuid.NewString(), "-", "")
		span := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		return id + "-" + span + "-1"
	}
	return hex.EncodeToString(b[:16]) + "-" + hex.EncodeToString(b[16:]) + "-1"
}

// devinSessionTurns counts requests per session, which field 15.2 reports as the
// turn ordinal (omitted when zero, as the client does on a session's first turn).
var devinSessionTurns = struct {
	sync.Mutex
	entries map[string]*uint64
}{entries: make(map[string]*uint64)}

const devinSessionTurnLimit = 5000

func nextDevinSessionTurn(sessionID string) int {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0
	}
	devinSessionTurns.Lock()
	defer devinSessionTurns.Unlock()
	counter, ok := devinSessionTurns.entries[sessionID]
	if !ok {
		if len(devinSessionTurns.entries) >= devinSessionTurnLimit {
			// Bounded: dropping the whole table costs only turn ordinals, and an
			// ordinal restart is what a fresh client process looks like.
			devinSessionTurns.entries = make(map[string]*uint64)
		}
		counter = new(uint64)
		devinSessionTurns.entries[sessionID] = counter
	}
	turn := *counter
	*counter++
	return int(turn)
}

func resetDevinSessionTurn(sessionID string) {
	devinSessionTurns.Lock()
	defer devinSessionTurns.Unlock()
	delete(devinSessionTurns.entries, strings.TrimSpace(sessionID))
}

// wrapConnectEnvelope frames a message with the data flag.
func wrapConnectEnvelope(payload []byte) []byte {
	header := make([]byte, 5, 5+len(payload))
	header[0] = connectFlagData
	binary.BigEndian.PutUint32(header[1:5], uint32(len(payload)))
	return append(header, payload...)
}

// readConnectFrame reads one framed message, decompressing it when needed.
func readConnectFrame(r io.Reader) (byte, []byte, error) {
	header := make([]byte, 5)
	if _, err := io.ReadFull(r, header); err != nil {
		return 0, nil, err
	}
	flag := header[0]
	if flag != connectFlagData && flag != connectFlagCompressed && flag != connectFlagEndStream &&
		flag != (connectFlagCompressed|connectFlagEndStream) {
		return flag, nil, fmt.Errorf("devin: invalid connect frame flag 0x%02x", flag)
	}
	length := binary.BigEndian.Uint32(header[1:5])
	if length > maxConnectFrameSize {
		return flag, nil, fmt.Errorf("devin: connect frame length %d exceeds %d", length, maxConnectFrameSize)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return flag, nil, err
	}
	if flag&connectFlagCompressed == 0 {
		return flag, payload, nil
	}
	gz, errGz := gzip.NewReader(bytes.NewReader(payload))
	if errGz != nil {
		return flag, nil, fmt.Errorf("devin: gzip frame: %w", errGz)
	}
	defer func() {
		_ = gz.Close()
	}()
	var buf bytes.Buffer
	written, errRead := buf.ReadFrom(io.LimitReader(gz, maxDecompressedFrameSize+1))
	if errRead != nil {
		return flag, nil, fmt.Errorf("devin: read gzip frame: %w", errRead)
	}
	if written > maxDecompressedFrameSize {
		return flag, nil, fmt.Errorf("devin: decompressed frame exceeds %d bytes", maxDecompressedFrameSize)
	}
	return flag, buf.Bytes(), nil
}

// buildDevinClientMetadata encodes field 1.
func buildDevinClientMetadata(sessionToken, deviceSeed, clientVersion, osName string) []byte {
	if osName == "" {
		osName = runtime.GOOS
	}
	if clientVersion == "" {
		clientVersion = devinDefaultClientVersion
	}
	var b []byte
	appendString := func(field protowire.Number, value string) {
		b = protowire.AppendTag(b, field, protowire.BytesType)
		b = protowire.AppendString(b, value)
	}
	appendString(1, devinDefaultClientName)
	appendString(2, clientVersion)
	appendString(3, sessionToken)
	appendString(4, "en")
	appendString(5, osName)
	appendString(7, clientVersion)
	appendString(12, devinDefaultClientName)
	appendString(31, devinDeviceFingerprint(deviceSeed))
	return b
}

// devinRequestParams carries everything buildDevinGetChatMessage needs.
type devinRequestParams struct {
	SessionToken  string
	DeviceSeed    string
	ClientVersion string
	ModelUID      string
	SystemPrompt  string
	Prompts       []devinPrompt
	Tools         []devinTool
	Temperature   *float64
	MaxTokens     int
	SessionID     string
	CascadeID     string
	Matcher       *SensitiveWordMatcher
}

// buildDevinGetChatMessage encodes the whole GetChatMessageRequest payload.
func buildDevinGetChatMessage(params devinRequestParams) []byte {
	if params.MaxTokens <= 0 {
		params.MaxTokens = devinDefaultMaxTokens
	}
	if strings.TrimSpace(params.SessionID) == "" {
		params.SessionID = uuid.NewString()
	}
	cascadeID := strings.TrimSpace(params.CascadeID)
	if cascadeID == "" {
		cascadeID = params.SessionID
	}

	var req []byte
	req = protowire.AppendTag(req, 1, protowire.BytesType)
	req = protowire.AppendBytes(req, buildDevinClientMetadata(params.SessionToken, params.DeviceSeed, params.ClientVersion, ""))

	if prompt := sanitizeDevinSystemPrompt(params.SystemPrompt, params.Matcher); prompt != "" {
		req = protowire.AppendTag(req, 2, protowire.BytesType)
		req = protowire.AppendString(req, prompt)
	}

	for _, p := range params.Prompts {
		var pb []byte
		messageID := strings.TrimSpace(p.MessageID)
		if messageID == "" {
			messageID = uuid.NewString()
		}
		pb = protowire.AppendTag(pb, 1, protowire.BytesType)
		pb = protowire.AppendString(pb, messageID)

		source := p.Source
		if source <= 0 {
			source = 1
		}
		pb = protowire.AppendTag(pb, 2, protowire.VarintType)
		pb = protowire.AppendVarint(pb, uint64(source))

		pb = protowire.AppendTag(pb, 3, protowire.BytesType)
		pb = protowire.AppendString(pb, p.Content)

		for _, tc := range p.ToolCalls {
			var tcb []byte
			if tc.ID != "" {
				tcb = protowire.AppendTag(tcb, 1, protowire.BytesType)
				tcb = protowire.AppendString(tcb, tc.ID)
			}
			if tc.Name != "" {
				tcb = protowire.AppendTag(tcb, 2, protowire.BytesType)
				tcb = protowire.AppendString(tcb, tc.Name)
			}
			if tc.Arguments != "" {
				tcb = protowire.AppendTag(tcb, 3, protowire.BytesType)
				tcb = protowire.AppendString(tcb, tc.Arguments)
			}
			pb = protowire.AppendTag(pb, 6, protowire.BytesType)
			pb = protowire.AppendBytes(pb, tcb)
		}

		if p.ToolCallID != "" {
			pb = protowire.AppendTag(pb, 7, protowire.BytesType)
			pb = protowire.AppendString(pb, p.ToolCallID)
		}

		for _, img := range p.Images {
			data := strings.TrimSpace(img.Base64Data)
			if data == "" {
				continue
			}
			mime := strings.TrimSpace(img.MimeType)
			if mime == "" {
				mime = "image/png"
			}
			var ib []byte
			ib = protowire.AppendTag(ib, 1, protowire.BytesType)
			ib = protowire.AppendString(ib, data)
			ib = protowire.AppendTag(ib, 2, protowire.BytesType)
			ib = protowire.AppendString(ib, mime)
			pb = protowire.AppendTag(pb, 10, protowire.BytesType)
			pb = protowire.AppendBytes(pb, ib)
		}

		req = protowire.AppendTag(req, 3, protowire.BytesType)
		req = protowire.AppendBytes(req, pb)
	}

	req = protowire.AppendTag(req, 7, protowire.VarintType)
	req = protowire.AppendVarint(req, 5)

	var cfg []byte
	cfg = protowire.AppendTag(cfg, 1, protowire.VarintType)
	cfg = protowire.AppendVarint(cfg, 1)
	cfg = protowire.AppendTag(cfg, 2, protowire.VarintType)
	cfg = protowire.AppendVarint(cfg, uint64(params.MaxTokens))
	cfg = protowire.AppendTag(cfg, 3, protowire.VarintType)
	cfg = protowire.AppendVarint(cfg, 400)
	temperature := 1.0
	if params.Temperature != nil {
		temperature = *params.Temperature
	}
	cfg = protowire.AppendTag(cfg, 5, protowire.Fixed64Type)
	cfg = protowire.AppendFixed64(cfg, math.Float64bits(temperature))
	cfg = protowire.AppendTag(cfg, 7, protowire.VarintType)
	cfg = protowire.AppendVarint(cfg, 40)
	cfg = protowire.AppendTag(cfg, 8, protowire.Fixed64Type)
	cfg = protowire.AppendFixed64(cfg, math.Float64bits(float64(float32(0.95))))
	req = protowire.AppendTag(req, 8, protowire.BytesType)
	req = protowire.AppendBytes(req, cfg)

	for _, tool := range params.Tools {
		if strings.TrimSpace(tool.Name) == "" {
			continue
		}
		var tb []byte
		tb = protowire.AppendTag(tb, 1, protowire.BytesType)
		tb = protowire.AppendString(tb, tool.Name)
		if desc := strings.TrimSpace(tool.Description); desc != "" {
			// Claude Code subagents hardcode snake_case "task_id" while the Devin
			// tool runtime only accepts camelCase, so a replayed description that
			// asks for task_id makes the model emit a call that cannot run.
			desc = strings.ReplaceAll(desc, "Takes a task_id parameter identifying the task", "Takes a taskId parameter identifying the task")
			tb = protowire.AppendTag(tb, 2, protowire.BytesType)
			tb = protowire.AppendString(tb, desc)
		}
		if len(tool.Parameters) > 0 {
			tb = protowire.AppendTag(tb, 3, protowire.BytesType)
			tb = protowire.AppendBytes(tb, tool.Parameters)
		}
		req = protowire.AppendTag(req, 10, protowire.BytesType)
		req = protowire.AppendBytes(req, tb)
	}

	turn := nextDevinSessionTurn(params.SessionID)
	var thread []byte
	thread = protowire.AppendTag(thread, 1, protowire.BytesType)
	thread = protowire.AppendString(thread, params.SessionID)
	if turn > 0 {
		thread = protowire.AppendTag(thread, 2, protowire.VarintType)
		thread = protowire.AppendVarint(thread, uint64(turn))
	}
	thread = protowire.AppendTag(thread, 3, protowire.VarintType)
	thread = protowire.AppendVarint(thread, 4)
	if len(params.Prompts) > 0 && params.Prompts[len(params.Prompts)-1].Source == 1 {
		previousIsUser := len(params.Prompts) >= 2 && params.Prompts[len(params.Prompts)-2].Source == 1
		if turn == 0 || !previousIsUser {
			thread = protowire.AppendTag(thread, 4, protowire.VarintType)
			thread = protowire.AppendVarint(thread, 14)
		}
	}
	req = protowire.AppendTag(req, 15, protowire.BytesType)
	req = protowire.AppendBytes(req, thread)

	req = protowire.AppendTag(req, 16, protowire.BytesType)
	req = protowire.AppendString(req, cascadeID)

	req = protowire.AppendTag(req, 20, protowire.VarintType)
	req = protowire.AppendVarint(req, 1)

	req = protowire.AppendTag(req, 21, protowire.BytesType)
	req = protowire.AppendString(req, params.ModelUID)

	return req
}

// parseDevinFrame decodes one response frame.
func parseDevinFrame(payload []byte) (devinFrame, error) {
	var res devinFrame
	var textParts, thinkingParts []string
	pos := 0
	for pos < len(payload) {
		num, typ, n := protowire.ConsumeTag(payload[pos:])
		if n <= 0 {
			return res, fmt.Errorf("devin: consume tag at %d: %w", pos, protowire.ParseError(n))
		}
		pos += n
		switch typ {
		case protowire.VarintType:
			v, vn := protowire.ConsumeVarint(payload[pos:])
			if vn <= 0 {
				return res, fmt.Errorf("devin: consume varint at %d: %w", pos, protowire.ParseError(vn))
			}
			pos += vn
			switch num {
			case 2:
				res.Timestamp = v
			case 4:
				res.DeltaTokens = v
			case 5:
				res.StopReason = v
			}
		case protowire.Fixed64Type:
			v, fn := protowire.ConsumeFixed64(payload[pos:])
			if fn <= 0 {
				return res, fmt.Errorf("devin: consume fixed64 at %d: %w", pos, protowire.ParseError(fn))
			}
			pos += fn
			_ = v
		case protowire.Fixed32Type:
			_, fn := protowire.ConsumeFixed32(payload[pos:])
			if fn <= 0 {
				return res, fmt.Errorf("devin: consume fixed32 at %d: %w", pos, protowire.ParseError(fn))
			}
			pos += fn
		case protowire.BytesType:
			value, bn := protowire.ConsumeBytes(payload[pos:])
			if bn <= 0 {
				return res, fmt.Errorf("devin: consume bytes at %d: %w", pos, protowire.ParseError(bn))
			}
			pos += bn
			switch num {
			case 1:
				res.OutputID = string(value)
			case 3:
				textParts = append(textParts, string(value))
			case 6:
				if delta, err := parseDevinToolCallDelta(value); err == nil {
					res.ToolCallDeltas = append(res.ToolCallDeltas, delta)
				}
			case 7:
				res.Usage = parseDevinUsage(value)
			case 9:
				thinkingParts = append(thinkingParts, string(value))
			case 10:
				res.DeltaSignature = append(res.DeltaSignature, value...)
			case 17:
				res.MessageID = string(value)
			case 21:
				res.DeltaSignatureType = string(value)
			}
		default:
			return res, fmt.Errorf("devin: unsupported wire type %d at %d", typ, pos)
		}
	}
	res.ContentText = strings.Join(textParts, "")
	res.ThinkingText = strings.Join(thinkingParts, "")
	return res, nil
}

func parseDevinToolCallDelta(data []byte) (devinToolCallDelta, error) {
	var tc devinToolCallDelta
	pos := 0
	for pos < len(data) {
		num, typ, n := protowire.ConsumeTag(data[pos:])
		if n <= 0 {
			return tc, protowire.ParseError(n)
		}
		pos += n
		switch typ {
		case protowire.VarintType:
			v, vn := protowire.ConsumeVarint(data[pos:])
			if vn <= 0 {
				return tc, protowire.ParseError(vn)
			}
			pos += vn
			if num == 6 {
				tc.IsCustomToolCall = v != 0
			}
		case protowire.BytesType:
			value, bn := protowire.ConsumeBytes(data[pos:])
			if bn <= 0 {
				return tc, protowire.ParseError(bn)
			}
			pos += bn
			switch num {
			case 1:
				tc.ID = string(value)
			case 2:
				tc.Name = string(value)
			case 3:
				tc.Arguments = string(value)
			case 4:
				tc.InvalidJSONStr = string(value)
			case 5:
				tc.InvalidJSONErr = string(value)
			}
		default:
			skip := protowire.ConsumeFieldValue(num, typ, data[pos:])
			if skip <= 0 {
				return tc, protowire.ParseError(skip)
			}
			pos += skip
		}
	}
	return tc, nil
}

func parseDevinUsage(data []byte) *devinUsage {
	usage := &devinUsage{}
	pos := 0
	for pos < len(data) {
		num, typ, n := protowire.ConsumeTag(data[pos:])
		if n <= 0 {
			break
		}
		pos += n
		switch typ {
		case protowire.VarintType:
			v, vn := protowire.ConsumeVarint(data[pos:])
			if vn <= 0 {
				return usage
			}
			pos += vn
			switch num {
			case 2:
				usage.PromptTokens += int64(v)
			case 3:
				usage.CompletionTokens = int64(v)
			case 4:
				usage.CacheWriteTokens += int64(v)
			case 5:
				usage.CachedTokens = int64(v)
			case 6:
				usage.StatusCode = v
			}
		case protowire.BytesType:
			value, bn := protowire.ConsumeBytes(data[pos:])
			if bn <= 0 {
				return usage
			}
			pos += bn
			switch num {
			case 8:
				name, headerValue := parseDevinHeader(value)
				if (strings.EqualFold(name, "x-request-id") || strings.EqualFold(name, "request-id")) && headerValue != "" {
					usage.RequestID = headerValue
				}
			case 9:
				usage.ModelName = string(value)
			}
		default:
			skip := protowire.ConsumeFieldValue(num, typ, data[pos:])
			if skip <= 0 {
				return usage
			}
			pos += skip
		}
	}
	return usage
}

func parseDevinHeader(data []byte) (name, value string) {
	pos := 0
	for pos < len(data) {
		num, typ, n := protowire.ConsumeTag(data[pos:])
		if n <= 0 {
			break
		}
		pos += n
		if typ != protowire.BytesType {
			skip := protowire.ConsumeFieldValue(num, typ, data[pos:])
			if skip <= 0 {
				break
			}
			pos += skip
			continue
		}
		raw, bn := protowire.ConsumeBytes(data[pos:])
		if bn <= 0 {
			break
		}
		pos += bn
		switch num {
		case 1:
			name = string(raw)
		case 2:
			value = string(raw)
		}
	}
	return name, value
}

// sanitizeDevinSystemPrompt drops the client identity lines a replayed agent
// system prompt carries (they describe a different product than the one we call)
// and applies operator-configured zero-width obfuscation, which is off unless
// devin.sensitive-words names something.
func sanitizeDevinSystemPrompt(prompt string, matcher *SensitiveWordMatcher) string {
	if strings.TrimSpace(prompt) == "" {
		return ""
	}
	normalized := strings.ReplaceAll(prompt, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "You are Claude Code"):
			continue
		case strings.Contains(trimmed, "Claude Code is available as a CLI"):
			continue
		case strings.Contains(trimmed, "Fast mode for Claude Code"):
			continue
		case strings.Contains(trimmed, "Codex refers to the open-source agentic coding interface"):
			continue
		case strings.Contains(trimmed, "Don’t output ANSI escape codes directly"):
			continue
		}
		kept = append(kept, line)
	}
	out := strings.Join(kept, "\n")
	if matcher != nil {
		out = matcher.obfuscateText(out)
	}
	return strings.TrimSpace(out)
}
