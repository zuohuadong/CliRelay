package executor

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
)

// Turns of one Devin conversation share an upstream session, and that session is
// a state machine: a second request that arrives while the first is still
// streaming makes the upstream abandon one of them, which the client sees as a
// stream that opens and never replies. Codex retries a stalled turn by itself, so
// the collision is self-inflicted and arrives in bursts.
//
// The gate below serialises the turns of one session. A caller that cannot get in
// within the wait is told to come back instead of being sent into the same
// collision: the wait happens before anything reaches the upstream, so the client
// gets a clean 429 with a Retry-After and nothing half-started.
const (
	// devinSessionWait is how long a turn waits for the previous turn of its own
	// session. A streaming turn lasts seconds to a couple of minutes; a caller
	// still waiting after this is almost certainly a retry of a turn that is
	// still running, and letting the client back off costs less than two streams
	// cutting each other down.
	devinSessionWait = 45 * time.Second
)

// devinSessionGate is a one-slot semaphore with a reference count, so a session
// that stops being used does not stay in the map for the life of the process.
type devinSessionGate struct {
	slot chan struct{}
	refs int
}

var (
	devinSessionGatesMu sync.Mutex
	devinSessionGates   = map[string]*devinSessionGate{}
)

// acquireDevinSession serialises the turns of one session. The returned release
// must be called exactly once, when the turn is over.
func acquireDevinSession(ctx context.Context, sessionID string, wait time.Duration) (func(), error) {
	if sessionID == "" {
		return func() {}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	devinSessionGatesMu.Lock()
	gate := devinSessionGates[sessionID]
	if gate == nil {
		gate = &devinSessionGate{slot: make(chan struct{}, 1)}
		devinSessionGates[sessionID] = gate
	}
	gate.refs++
	devinSessionGatesMu.Unlock()

	// held is set only after this caller takes the slot. A waiter that times out
	// or is cancelled still drops its reference, but it must not receive from
	// the slot: that token belongs to the turn already in flight, and taking it
	// let the next request of the same session reach the upstream beside it.
	// The two streams then cut each other down; the one that lost came back
	// about sixteen seconds later (observed on swe-2-1, one Devin account).
	held := false
	release := func() {
		if held {
			select {
			case <-gate.slot:
			default:
			}
		}
		devinSessionGatesMu.Lock()
		gate.refs--
		if gate.refs <= 0 {
			delete(devinSessionGates, sessionID)
		}
		devinSessionGatesMu.Unlock()
	}

	if wait <= 0 {
		wait = devinSessionWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case gate.slot <- struct{}{}:
		held = true
		return release, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-timer.C:
		release()
		return nil, statusErr{
			code: http.StatusTooManyRequests,
			msg:  "devin: the previous turn of this session is still running; retry when it finishes",
		}
	}
}

// devinTurnGateKey is the lock for one conversation.
//
// The upstream session id includes the tool catalog, because the upstream
// refuses a session whose tools changed. Two turns of one Codex chat often
// differ by exactly that (a tool description stripped after a refusal, an MCP
// tool appearing), so locking on the upstream id let both through. The client
// session id stays put across those turns. Without one, the lock ignores the
// tool catalog and keeps the conversation's first user turn.
func devinTurnGateKey(ctx context.Context, authID string, original, translated []byte) string {
	authID = strings.TrimSpace(authID)
	if id := devinClientConversationID(ctx, original); id != "" {
		return authID + "\x00" + id
	}
	return devinSessionID(authID, devinBodyWithoutTools(translated))
}

func devinClientConversationID(ctx context.Context, original []byte) string {
	for _, path := range []string{
		"prompt_cache_key",
		"session_id",
		"conversation_id",
		"client_metadata.session_id",
		"metadata.session_id",
	} {
		if id := strings.TrimSpace(gjson.GetBytes(original, path).String()); id != "" {
			return id
		}
	}
	ginCtx, _ := ctx.Value(util.ContextKeyGin).(*gin.Context)
	if ginCtx == nil || ginCtx.Request == nil {
		return ""
	}
	for _, header := range []string{
		"Session-Id",
		"session_id",
		"X-Session-Id",
		"X-Codex-Session-Id",
		"Thread-Id",
		"Conversation-Id",
	} {
		if id := strings.TrimSpace(ginCtx.GetHeader(header)); id != "" {
			return id
		}
	}
	raw := strings.TrimSpace(ginCtx.GetHeader("X-Codex-Turn-Metadata"))
	if raw == "" {
		return ""
	}
	for _, path := range []string{"session_id", "thread_id"} {
		if id := strings.TrimSpace(gjson.Get(raw, path).String()); id != "" {
			return id
		}
	}
	return ""
}

func devinBodyWithoutTools(body []byte) []byte {
	if !gjson.GetBytes(body, "tools").Exists() {
		return body
	}
	stripped, err := sjson.DeleteBytes(body, "tools")
	if err != nil || len(stripped) == 0 {
		return body
	}
	return stripped
}

// devinSessionGateCount reports how many sessions hold a gate. Test-only.
func devinSessionGateCount() int {
	devinSessionGatesMu.Lock()
	defer devinSessionGatesMu.Unlock()
	return len(devinSessionGates)
}
