package auth

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrAccountConcurrencyExceeded is returned when an auth credential has reached its max concurrency limit.
	ErrAccountConcurrencyExceeded = errors.New("account concurrency limit exceeded")
)

// AccountConcurrencyLimiter manages in-flight request slots per auth ID.
// It supports querying active load, checking availability, acquiring slots, and releasing slots.
//
// Saturated accounts do not fail immediately: callers may queue through
// AcquireSlotWait, and ReleaseSlot hands a freed slot straight to the
// longest-waiting caller (see account_concurrency_queue.go).
type AccountConcurrencyLimiter struct {
	mu     sync.RWMutex
	active map[string]int
	// waiters holds the FIFO queue of callers blocked on each auth ID.
	waiters map[string][]*slotWaiter
	// coordinator, when set, extends the limits across processes; see
	// account_concurrency_cluster.go.
	coordinator atomic.Pointer[accountSlotCoordinatorRef]
	// clustered and unshared count, per auth ID, the active slots that hold a
	// cluster-wide slot and those taken while cluster counting was down.
	clustered map[string]int
	unshared  map[string]int
	// pressure holds, per auth ID, the slots the upstream's own behaviour has
	// taken out of the configured limit; see NoteUpstreamPressure.
	pressure map[string]*upstreamPressure
}

// Upstream pressure adapts the effective limit to what the account is actually
// serving. The configured limit is a ceiling, not a target: an upstream that
// keeps abandoning requests (a Responses stream that closes before it says
// anything) is being asked for more parallelism than it can take, and every
// request it abandons costs a client a whole turn. Taking a slot away after an
// abandonment, and giving one back after a run of healthy turns, settles at the
// parallelism the upstream sustains instead of at whatever number was typed in.
const (
	// pressureRecoveries is how many healthy turns in a row it takes to give one
	// slot back.
	pressureRecoveries = 6
	// pressureRecoverInterval is the least time between two increases. A limit
	// that moves on every result never settles, and the requests queued behind it
	// see a moving target.
	pressureRecoverInterval = 30 * time.Second
)

// upstreamPressure is the volatility a single account has accumulated.
type upstreamPressure struct {
	// reduction is how many slots are taken out of the configured limit.
	reduction int
	// successes counts the healthy turns since the last change.
	successes int
	// changedAt is when the reduction last moved.
	changedAt time.Time
}

// NewAccountConcurrencyLimiter creates a new thread-safe concurrency limiter.
func NewAccountConcurrencyLimiter() *AccountConcurrencyLimiter {
	return &AccountConcurrencyLimiter{
		active:    make(map[string]int),
		waiters:   make(map[string][]*slotWaiter),
		clustered: make(map[string]int),
		unshared:  make(map[string]int),
		pressure:  make(map[string]*upstreamPressure),
	}
}

// GetInFlight returns the number of active requests for the specified auth ID.
func (l *AccountConcurrencyLimiter) GetInFlight(authID string) int {
	if l == nil || authID == "" {
		return 0
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.active[authID]
}

// GetLoadRate returns the load ratio (in-flight / maxLimit) between 0.0 and 1.0 (or >1.0 if overloaded).
// If limit <= 0 (unlimited), it returns 0.0.
func (l *AccountConcurrencyLimiter) GetLoadRate(authID string, maxLimit int) float64 {
	if maxLimit <= 0 {
		return 0.0
	}
	inFlight := l.GetInFlight(authID)
	return float64(inFlight) / float64(maxLimit)
}

// HasAvailableSlot checks whether an auth candidate can accept another request.
// If limit <= 0, concurrency is considered unlimited and returns true.
func (l *AccountConcurrencyLimiter) HasAvailableSlot(auth *Auth) bool {
	if l == nil || auth == nil {
		return true
	}
	limit := l.EffectiveLimit(auth)
	if limit <= 0 {
		return true
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.active[auth.ID] < limit
}

// AcquireSlot attempts to acquire a concurrency slot for the given auth without waiting.
// Returns a release function and an error. If acquired, the caller MUST call the returned release function.
// If the limit is reached, it returns nil and an *AccountConcurrencyError wrapping ErrAccountConcurrencyExceeded.
func (l *AccountConcurrencyLimiter) AcquireSlot(auth *Auth) (func(), error) {
	if l == nil || auth == nil {
		return func() {}, nil
	}
	if l.coord() != nil {
		return l.acquireSlotCluster(auth)
	}

	l.mu.Lock()
	if !l.tryAcquireLocked(auth) {
		err := l.saturatedErrorLocked(auth, 0)
		l.mu.Unlock()
		return nil, err
	}
	l.mu.Unlock()

	return l.releaseFunc(auth.ID), nil
}

// ReleaseSlot decrements the in-flight count for the given auth ID.
//
// When callers are queued on this account the slot is transferred to the
// longest-waiting one instead of being released and re-contended: without the
// handoff a burst of fresh requests could keep overtaking a queued caller.
func (l *AccountConcurrencyLimiter) ReleaseSlot(authID string) {
	if l == nil || authID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	current := l.active[authID]
	if current <= 0 {
		return
	}
	// Handing the slot over keeps the in-flight count unchanged, so it is only
	// safe while that count still fits the account's current limit. A limit
	// lowered mid-flight must drain instead, otherwise the account would stay
	// above its new ceiling for as long as requests keep queuing.
	for {
		waiter := l.peekWaiterLocked(authID)
		if waiter == nil {
			break
		}
		if limit := l.adaptiveLimitLocked(authID, waiter.limitFor(authID)); limit > 0 && current > limit {
			break
		}
		l.popWaiterLocked(authID)
		if waiter.tryGrant(authID) {
			return
		}
	}

	if current <= 1 {
		delete(l.active, authID)
	} else {
		l.active[authID] = current - 1
	}
	l.releaseClusterSlotLocked(authID)
}

// FilterAvailableCandidates partitions candidates into available vs saturated by concurrency limit.
// Candidates with reached limits (in-flight >= limit > 0) are filtered out if viable alternatives exist.
func (l *AccountConcurrencyLimiter) FilterAvailableCandidates(candidates []*Auth) []*Auth {
	if l == nil || len(candidates) <= 1 {
		return candidates
	}

	available := make([]*Auth, 0, len(candidates))

	l.mu.RLock()
	for _, c := range candidates {
		if c == nil {
			continue
		}
		limit := l.adaptiveLimitLocked(c.ID, c.ConcurrencyLimit())
		inFlight := l.active[c.ID]
		if limit <= 0 || inFlight < limit {
			available = append(available, c)
		}
	}
	l.mu.RUnlock()

	if len(available) > 0 {
		return available
	}
	// If all candidates are saturated, return all candidates so selector can fail or attempt fallback
	return candidates
}

// NoteUpstreamPressure records that the upstream abandoned a request and takes
// one slot out of the account's effective limit, never below one. A caller that
// does not know the configured limit can pass 0, which leaves the limit alone:
// an unlimited account has no ceiling to lower.
func (l *AccountConcurrencyLimiter) NoteUpstreamPressure(authID string, configured int) {
	if l == nil || authID == "" || configured <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.pressure[authID]
	if state == nil {
		state = &upstreamPressure{}
		l.pressure[authID] = state
	}
	state.successes = 0
	state.changedAt = time.Now()
	if state.reduction < configured-1 {
		state.reduction++
	}
}

// NoteUpstreamSuccess records a healthy turn and gives one slot back once enough
// consecutive turns have succeeded and the last change is old enough to have
// been tested by real traffic.
func (l *AccountConcurrencyLimiter) NoteUpstreamSuccess(authID string) {
	if l == nil || authID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.pressure[authID]
	if state == nil || state.reduction <= 0 {
		return
	}
	state.successes++
	if state.successes < pressureRecoveries || time.Since(state.changedAt) < pressureRecoverInterval {
		return
	}
	state.reduction--
	state.successes = 0
	state.changedAt = time.Now()
	if state.reduction <= 0 {
		delete(l.pressure, authID)
	}
}

// EffectiveLimit reports the limit a request would be measured against right now,
// 0 meaning unlimited. It is what the configured limit plus upstream pressure
// add up to, and what an operator needs to see to know why the account feels
// slower than its setting says.
func (l *AccountConcurrencyLimiter) EffectiveLimit(auth *Auth) int {
	if l == nil || auth == nil {
		return 0
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.adaptiveLimitLocked(auth.ID, auth.ConcurrencyLimit())
}

// adaptiveLimitLocked applies the upstream-pressure reduction to a configured
// limit. Callers must hold l.mu.
func (l *AccountConcurrencyLimiter) adaptiveLimitLocked(authID string, configured int) int {
	limit := l.effectiveLimit(configured)
	if limit <= 0 {
		return limit
	}
	state := l.pressure[authID]
	if state == nil || state.reduction <= 0 {
		return limit
	}
	reduced := limit - state.reduction
	if reduced < 1 {
		reduced = 1
	}
	return reduced
}

// tryAcquireLocked takes a slot when the account has room. Callers must hold l.mu.
func (l *AccountConcurrencyLimiter) tryAcquireLocked(auth *Auth) bool {
	if auth == nil || auth.ID == "" {
		return false
	}
	limit := l.adaptiveLimitLocked(auth.ID, auth.ConcurrencyLimit())
	if limit > 0 && l.active[auth.ID] >= limit {
		return false
	}
	l.active[auth.ID]++
	return true
}

// releaseFunc builds an idempotent release closure for an owned slot.
func (l *AccountConcurrencyLimiter) releaseFunc(authID string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			l.ReleaseSlot(authID)
		})
	}
}
