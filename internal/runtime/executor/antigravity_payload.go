package executor

import (
	"hash/fnv"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	randSource      = rand.New(rand.NewSource(time.Now().UnixNano()))
	randSourceMutex sync.Mutex
)

func geminiToAntigravity(modelName string, payload []byte, projectID string, sessionGeneration int) []byte {
	return geminiToAntigravityForAuth(modelName, payload, projectID, sessionGeneration, "")
}

func geminiToAntigravityForAuth(modelName string, payload []byte, projectID string, sessionGeneration int, authID string) []byte {
	var requestRaw string
	if reqNode := gjson.GetBytes(payload, "request"); reqNode.IsObject() {
		requestRaw = reqNode.Raw
	} else {
		requestRaw = string(payload)
	}

	template := `{"project":"","model":"","userAgent":"antigravity","requestType":"agent","requestId":"","request":{}}`
	// The project is the account's own. It used to be invented when the
	// credential had none, which Google answers for a free-tier account with
	// 403 SUBSCRIPTION_REQUIRED (#1032); buildRequest now refuses to get here
	// without one, and an empty value is left out rather than made up.
	if projectID = strings.TrimSpace(projectID); projectID != "" {
		template, _ = sjson.Set(template, "project", projectID)
	} else {
		template, _ = sjson.Delete(template, "project")
	}
	template, _ = sjson.Set(template, "model", modelName)
	template, _ = sjson.Set(template, "requestId", generateRequestID())
	template, _ = sjson.SetRaw(template, "request", requestRaw)
	template, _ = sjson.Set(template, "request.sessionId", antigravitySessionIDForRequest(payload, sessionGeneration, authID))

	template, _ = sjson.Delete(template, "request.safetySettings")
	if toolConfig := gjson.Get(template, "toolConfig"); toolConfig.Exists() && !gjson.Get(template, "request.toolConfig").Exists() {
		template, _ = sjson.SetRaw(template, "request.toolConfig", toolConfig.Raw)
		template, _ = sjson.Delete(template, "toolConfig")
	}
	return []byte(template)
}

func generateRequestID() string {
	return "agent-" + uuid.NewString()
}

// hashAntigravitySessionID formats the 64-bit FNV-1a hash as a signed int64
// decimal string, the shape the Hub uses for request.sessionId.
func hashAntigravitySessionID(input string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(input))
	return strconv.FormatInt(int64(h.Sum64()), 10)
}

func generateSessionID() string {
	randSourceMutex.Lock()
	n := int64(randSource.Uint64())
	randSourceMutex.Unlock()
	return strconv.FormatInt(n, 10)
}

// antigravitySessionIDForRequest derives the upstream session id. An explicit
// client session id is scoped to the credential so one account's server-side
// cache is never fed another account's conversation. Without one, the first
// user text seeds a stable id, with the generation mixing in a rotation after
// the per-session token wall.
func antigravitySessionIDForRequest(payload []byte, sessionGeneration int, authID string) string {
	incoming := strings.TrimSpace(gjson.GetBytes(payload, "sessionId").String())
	if incoming == "" {
		incoming = strings.TrimSpace(gjson.GetBytes(payload, "request.sessionId").String())
	}
	if incoming != "" {
		return scopeAntigravitySessionID(authID, incoming)
	}
	return generateStableSessionIDForAuth(payload, sessionGeneration, authID)
}

func scopeAntigravitySessionID(authID, sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	authID = strings.TrimSpace(authID)
	if sessionID == "" || authID == "" {
		return sessionID
	}
	return hashAntigravitySessionID(strings.Join([]string{sessionID, authID, "explicit-session", "antigravity", "cli-proxy-api"}, "\x00"))
}

// generateStableSessionID derives a deterministic session id from the first user
// turn so that every request in a conversation reuses one upstream session and
// benefits from server-side prefix caching.
//
// sessionGeneration lets the caller rotate that id without changing the
// conversation. The upstream accumulates input server-side per session; once a
// long tool-loop pushes the accumulated input past the 1,048,576-token ceiling,
// every further request on that session fails with a 400 "input token count
// exceeds the maximum". Bumping the generation derives a fresh session id from
// the same first turn, so the conversation transparently continues on a new
// upstream session. Generation 0 is unchanged for backward compatibility.
func generateStableSessionID(payload []byte, sessionGeneration int) string {
	return generateStableSessionIDForAuth(payload, sessionGeneration, "")
}

func generateStableSessionIDForAuth(payload []byte, sessionGeneration int, authID string) string {
	contents := gjson.GetBytes(payload, "request.contents")
	if !contents.Exists() {
		contents = gjson.GetBytes(payload, "contents")
	}
	if contents.IsArray() {
		for _, content := range contents.Array() {
			if content.Get("role").String() != "user" {
				continue
			}
			var text string
			content.Get("parts").ForEach(func(_, part gjson.Result) bool {
				if candidate := part.Get("text").String(); candidate != "" {
					text = candidate
					return false
				}
				return true
			})
			if text == "" {
				continue
			}
			seed := text
			if sessionGeneration > 0 {
				seed += "#clirelay-session-gen=" + strconv.Itoa(sessionGeneration)
			}
			return hashAntigravitySessionID(strings.Join([]string{seed, strings.TrimSpace(authID), "content-session", "antigravity", "cli-proxy-api"}, "\x00"))
		}
	}
	return generateSessionID()
}
