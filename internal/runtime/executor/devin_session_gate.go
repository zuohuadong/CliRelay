package executor

import (
	"context"
	"net/http"
	"sync"
	"time"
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

	release := func() {
		// Only give the slot back when this caller holds it: the timeout and
		// cancellation paths release the reference without having taken the slot.
		select {
		case <-gate.slot:
		default:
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

// devinSessionGateCount reports how many sessions hold a gate. Test-only.
func devinSessionGateCount() int {
	devinSessionGatesMu.Lock()
	defer devinSessionGatesMu.Unlock()
	return len(devinSessionGates)
}
