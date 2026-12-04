package auth

import (
	"strconv"
	"testing"
	"time"
)

func pressureAuth(id string, limit int) *Auth {
	return &Auth{ID: id, Attributes: map[string]string{"concurrency_limit": strconv.Itoa(limit)}}
}

func TestUpstreamPressureLowersTheEffectiveLimit(t *testing.T) {
	limiter := NewAccountConcurrencyLimiter()
	auth := pressureAuth("devin-1", 3)

	if got := limiter.EffectiveLimit(auth); got != 3 {
		t.Fatalf("effective limit = %d, want the configured 3", got)
	}
	limiter.NoteUpstreamPressure(auth.ID, auth.ConcurrencyLimit())
	if got := limiter.EffectiveLimit(auth); got != 2 {
		t.Fatalf("effective limit = %d, want 2 after one abandonment", got)
	}
	limiter.NoteUpstreamPressure(auth.ID, auth.ConcurrencyLimit())
	limiter.NoteUpstreamPressure(auth.ID, auth.ConcurrencyLimit())
	limiter.NoteUpstreamPressure(auth.ID, auth.ConcurrencyLimit())
	if got := limiter.EffectiveLimit(auth); got != 1 {
		t.Fatalf("effective limit = %d, want a floor of 1", got)
	}

	// The reduced limit is what acquisition respects, not the configured one.
	release, err := limiter.AcquireSlot(auth)
	if err != nil {
		t.Fatalf("first slot: %v", err)
	}
	if _, err := limiter.AcquireSlot(auth); err == nil {
		t.Fatal("a second slot was granted past the reduced limit of 1")
	}
	release()
}

func TestUpstreamPressureGivesSlotsBackAfterAHealthyRun(t *testing.T) {
	limiter := NewAccountConcurrencyLimiter()
	auth := pressureAuth("devin-2", 3)
	limiter.NoteUpstreamPressure(auth.ID, auth.ConcurrencyLimit())
	if got := limiter.EffectiveLimit(auth); got != 2 {
		t.Fatalf("effective limit = %d, want 2", got)
	}

	// A short run is not enough: the reduction has to be tested by real traffic
	// before the limit moves again, otherwise it swings on every result.
	for i := 0; i < pressureRecoveries; i++ {
		limiter.NoteUpstreamSuccess(auth.ID)
	}
	if got := limiter.EffectiveLimit(auth); got != 2 {
		t.Fatalf("effective limit = %d, want it still reduced inside the hold window", got)
	}

	limiter.mu.Lock()
	limiter.pressure[auth.ID].changedAt = time.Now().Add(-pressureRecoverInterval - time.Second)
	limiter.mu.Unlock()

	limiter.NoteUpstreamSuccess(auth.ID)
	if got := limiter.EffectiveLimit(auth); got != 3 {
		t.Fatalf("effective limit = %d, want the configured 3 back after the hold window and a healthy run", got)
	}
}

func TestUpstreamPressureIgnoresUnlimitedAccounts(t *testing.T) {
	limiter := NewAccountConcurrencyLimiter()
	auth := pressureAuth("unlimited", 0)
	limiter.NoteUpstreamPressure(auth.ID, auth.ConcurrencyLimit())
	if got := limiter.EffectiveLimit(auth); got != 0 {
		t.Fatalf("effective limit = %d, want 0 (unlimited) for an account with no ceiling", got)
	}
}
