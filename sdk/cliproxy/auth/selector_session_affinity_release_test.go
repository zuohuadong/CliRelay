package auth

import (
	"context"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

func TestSessionStickyRebindOnQuotaAndModels(t *testing.T) {
	ctx := context.Background()
	a := &Auth{ID: "auth-a", Provider: "codex", Status: StatusActive}
	b := &Auth{ID: "auth-b", Provider: "codex", Status: StatusActive}
	pool := map[string]*Auth{"auth-a": a, "auth-b": b}
	lookup := func(id string) *Auth { return pool[id] }

	rr := &RoundRobinSelector{}
	sticky := NewSessionStickySelector(rr)

	opts := cliproxyexecutor.Options{
		Metadata: map[string]any{
			cliproxyexecutor.SessionStickyMetadataKey: "sess-quota-1",
			stickyEnabledMetadataKey:                  "true",
			stickyRebindOnKey:                         "quota",
		},
	}

	first, err := sticky.pickWithLookup(ctx, "codex", "gpt-5.4", opts, []*Auth{a, b}, []*Auth{a, b}, lookup)
	if err != nil || first == nil {
		t.Fatalf("initial pick failed: %v", err)
	}
	boundID := first.ID
	other := b
	if boundID == "auth-b" {
		other = a
	}

	// Simulate transient 503 cooldown on bound account: failover serves on `other`
	// without overwriting the sticky binding, so recovery returns to `boundID`.
	now := time.Now()
	pool[boundID].ModelStates = map[string]*ModelState{
		"gpt-5.4": {
			Unavailable:    true,
			Status:         StatusError,
			NextRetryAfter: now.Add(5 * time.Second),
			LastError:      &Error{HTTPStatus: 503, Message: "service unavailable"},
		},
	}
	failoverPick, err := sticky.pickWithLookup(ctx, "codex", "gpt-5.4", opts, []*Auth{other}, []*Auth{other}, lookup)
	if err != nil || failoverPick == nil || failoverPick.ID != other.ID {
		t.Fatalf("expected failover onto %s, got %+v (err=%v)", other.ID, failoverPick, err)
	}

	// Recover bound account -> next turn must snap back to boundID!
	pool[boundID].ModelStates = nil
	recovered, err := sticky.pickWithLookup(ctx, "codex", "gpt-5.4", opts, []*Auth{a, b}, []*Auth{a, b}, lookup)
	if err != nil || recovered == nil || recovered.ID != boundID {
		t.Fatalf("expected session to return to %s after transient 503, got %+v", boundID, recovered)
	}

	// Simulate 429 quota exhaustion -> rebind-on: quota MUST rebind permanently to `other`.
	pool[boundID].ModelStates = map[string]*ModelState{
		"gpt-5.4": {
			Unavailable:    true,
			Status:         StatusError,
			NextRetryAfter: now.Add(time.Hour),
			Quota:          QuotaState{Exceeded: true, NextRecoverAt: now.Add(time.Hour)},
			LastError:      &Error{HTTPStatus: 429, Message: "quota exhausted"},
		},
	}
	rebound, err := sticky.pickWithLookup(ctx, "codex", "gpt-5.4", opts, []*Auth{other}, []*Auth{other}, lookup)
	if err != nil || rebound == nil || rebound.ID != other.ID {
		t.Fatalf("expected quota failover onto %s, got %+v", other.ID, rebound)
	}
	pool[boundID].ModelStates = nil
	afterQuota, err := sticky.pickWithLookup(ctx, "codex", "gpt-5.4", opts, []*Auth{a, b}, []*Auth{a, b}, lookup)
	if err != nil || afterQuota == nil || afterQuota.ID != other.ID {
		t.Fatalf("expected binding to remain rebound to %s after quota release, got %+v", other.ID, afterQuota)
	}

	// Test rebind-on-models forcing "never" even when global rebind-on is "any" and thinking suffix is used.
	optsPinnedModel := cliproxyexecutor.Options{
		Metadata: map[string]any{
			cliproxyexecutor.SessionStickyMetadataKey: "sess-model-pin",
			stickyEnabledMetadataKey:                  "true",
			stickyRebindOnKey:                         "any",
			stickyRebindOnModelsKey:                   "claude-opus-4-6",
		},
	}
	p1, err := sticky.pickWithLookup(ctx, "claude", "claude-opus-4-6(high)", optsPinnedModel, []*Auth{a, b}, []*Auth{a, b}, lookup)
	if err != nil || p1 == nil {
		t.Fatalf("pinned model initial pick failed: %v", err)
	}
	pinnedID := p1.ID
	alt := b
	if pinnedID == "auth-b" {
		alt = a
	}
	pool[pinnedID].ModelStates = map[string]*ModelState{
		"claude-opus-4-6": {
			Unavailable:    true,
			Status:         StatusError,
			NextRetryAfter: now.Add(time.Hour),
			Quota:          QuotaState{Exceeded: true, NextRecoverAt: now.Add(time.Hour)},
			LastError:      &Error{HTTPStatus: 429, Message: "quota exhausted"},
		},
	}
	_, err = sticky.pickWithLookup(ctx, "claude", "claude-opus-4-6(high)", optsPinnedModel, []*Auth{alt}, []*Auth{alt}, lookup)
	if err != nil {
		t.Fatalf("pinned model temporary fallback failed: %v", err)
	}
	pool[pinnedID].ModelStates = nil
	pRecovered, err := sticky.pickWithLookup(ctx, "claude", "claude-opus-4-6(high)", optsPinnedModel, []*Auth{a, b}, []*Auth{a, b}, lookup)
	if err != nil || pRecovered == nil || pRecovered.ID != pinnedID {
		t.Fatalf("expected rebind-on-models to preserve binding to %s, got %+v", pinnedID, pRecovered)
	}
}

func TestWeightedStickyCreditCompensationAndInvalidate(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(nil, nil, nil)
	a := &Auth{ID: "auth-1", Provider: "codex", Status: StatusActive}
	b := &Auth{ID: "auth-2", Provider: "codex", Status: StatusActive}
	_, _ = mgr.Register(WithSkipPersist(ctx), a)
	_, _ = mgr.Register(WithSkipPersist(ctx), b)

	stickyOpts := func(sess string) cliproxyexecutor.Options {
		return cliproxyexecutor.Options{
			Metadata: map[string]any{
				cliproxyexecutor.SessionStickyMetadataKey: sess,
				distributionMetadataKey:                   "weighted",
				stickyEnabledMetadataKey:                  "true",
			},
		}
	}

	first, err := mgr.sessionStickySelector.Pick(ctx, "codex", "gpt-5.4", stickyOpts("hot-session"), []*Auth{a, b})
	if err != nil || first == nil {
		t.Fatalf("first sticky pick failed: %v", err)
	}
	// Run 5 honoured turns on hot-session -> non-bound account accumulates positive credit.
	for i := 0; i < 5; i++ {
		got, errPick := mgr.sessionStickySelector.Pick(ctx, "codex", "gpt-5.4", stickyOpts("hot-session"), []*Auth{a, b})
		if errPick != nil || got.ID != first.ID {
			t.Fatalf("sticky turn %d drifted: %+v (%v)", i, got, errPick)
		}
	}

	// Next 2 distinct new sessions should steer to the non-bound account due to credit compensation.
	otherID := "auth-2"
	if first.ID == "auth-2" {
		otherID = "auth-1"
	}
	newPick1, err := mgr.sessionStickySelector.Pick(ctx, "codex", "gpt-5.4", stickyOpts("new-sess-1"), []*Auth{a, b})
	if err != nil || newPick1.ID != otherID {
		t.Fatalf("expected weighted sticky credit compensation to steer new-sess-1 to %s, got %+v", otherID, newPick1)
	}

	// Online invalidation by session_id releases hot-session without affecting new-sess-1.
	rel := mgr.InvalidateSessionAffinity(ctx, defaultTenantID, "hot-session")
	if rel.Removed != 1 || rel.Active != 1 {
		t.Fatalf("unexpected release result: %+v", rel)
	}

	// Online invalidation by authID releases remaining binding on otherID.
	relAuth := mgr.InvalidateAuthSessionAffinity(ctx, defaultTenantID, otherID)
	if relAuth.Removed != 1 || relAuth.Active != 0 {
		t.Fatalf("unexpected auth release result: %+v", relAuth)
	}
}
