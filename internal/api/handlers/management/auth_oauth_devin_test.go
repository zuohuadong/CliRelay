package management

import (
	"testing"
	"time"
)

func TestDevinFlowIsSingleUseAndExpires(t *testing.T) {
	now := time.Now()
	parkDevinFlow("state-1", "verifier-1", now)

	verifier, ok := takeDevinFlow("state-1", now)
	if !ok || verifier != "verifier-1" {
		t.Fatalf("takeDevinFlow = %q/%v, want verifier-1/true", verifier, ok)
	}
	if _, okAgain := takeDevinFlow("state-1", now); okAgain {
		t.Fatal("a completed flow must not be replayable")
	}
}

func TestDevinFlowExpiresAfterTheTTL(t *testing.T) {
	now := time.Now()
	parkDevinFlow("state-2", "verifier-2", now)

	if _, ok := takeDevinFlow("state-2", now.Add(devinPendingTTL+time.Minute)); ok {
		t.Fatal("an expired flow must not be usable")
	}
}

func TestDevinFlowIgnoresEmptyState(t *testing.T) {
	parkDevinFlow("", "verifier", time.Now())
	if _, ok := takeDevinFlow("", time.Now()); ok {
		t.Fatal("an empty state must never resolve")
	}
}
