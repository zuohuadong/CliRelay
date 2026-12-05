package executor

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcquireDevinSessionSerialisesTurns(t *testing.T) {
	ctx := context.Background()
	release, err := acquireDevinSession(ctx, "session-a", time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	var inFlight int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		second, errSecond := acquireDevinSession(ctx, "session-a", 2*time.Second)
		if errSecond != nil {
			t.Errorf("second acquire: %v", errSecond)
			return
		}
		if got := atomic.AddInt32(&inFlight, 1); got != 1 {
			t.Errorf("in flight = %d, want 1: the first turn still holds the session", got)
		}
		atomic.AddInt32(&inFlight, -1)
		second()
	}()

	// A different session must not be blocked by the first one.
	other, errOther := acquireDevinSession(ctx, "session-b", 50*time.Millisecond)
	if errOther != nil {
		t.Fatalf("other session acquire: %v", errOther)
	}
	other()

	time.Sleep(100 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("the second turn of one session ran while the first held it")
	default:
	}

	release()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the second turn did not start after the first released the session")
	}
}

func TestAcquireDevinSessionTellsARetryToComeBack(t *testing.T) {
	ctx := context.Background()
	release, err := acquireDevinSession(ctx, "session-busy", time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer release()

	start := time.Now()
	_, errWait := acquireDevinSession(ctx, "session-busy", 80*time.Millisecond)
	if errWait == nil {
		t.Fatal("a second turn of a busy session must not be let in")
	}
	if got := errWait.(statusErr); got.code != 429 {
		t.Fatalf("error code = %d, want 429 so the client backs off", got.code)
	}
	if waited := time.Since(start); waited < 60*time.Millisecond {
		t.Fatalf("waited %v, want at least the configured wait", waited)
	}
}

func TestAcquireDevinSessionReleasesTheGateWhenIdle(t *testing.T) {
	ctx := context.Background()
	countBefore := devinSessionGateCount()

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := acquireDevinSession(ctx, "session-transient", time.Second)
			if err != nil {
				t.Errorf("acquire: %v", err)
				return
			}
			release()
		}()
	}
	wg.Wait()

	if got := devinSessionGateCount(); got != countBefore {
		t.Fatalf("gates in the map = %d, want %d: an unused session must not stay", got, countBefore)
	}
}

func TestAcquireDevinSessionTimeoutDoesNotStealTheSlot(t *testing.T) {
	ctx := context.Background()
	release, err := acquireDevinSession(ctx, "session-held", time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer release()

	_, errWait := acquireDevinSession(ctx, "session-held", 40*time.Millisecond)
	if errWait == nil {
		t.Fatal("the waiter was let in")
	}

	start := time.Now()
	_, errThird := acquireDevinSession(ctx, "session-held", 50*time.Millisecond)
	if errThird == nil {
		t.Fatal("a timed-out waiter released the turn that is still running")
	}
	if waited := time.Since(start); waited < 40*time.Millisecond {
		t.Fatalf("third acquire returned in %v, the slot looks free", waited)
	}
}

func TestAcquireDevinSessionCancelDoesNotStealTheSlot(t *testing.T) {
	ctx := context.Background()
	release, err := acquireDevinSession(ctx, "session-cancel", time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer release()

	waitCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = acquireDevinSession(waitCtx, "session-cancel", time.Second)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled waiter did not return")
	}

	_, errThird := acquireDevinSession(ctx, "session-cancel", 40*time.Millisecond)
	if errThird == nil {
		t.Fatal("cancelling a waiter released the turn that is still running")
	}
}

func TestDevinTurnGateKeyFollowsTheClientSession(t *testing.T) {
	original := []byte(`{"prompt_cache_key":"thread-7","messages":[{"role":"user","content":"hi"}]}`)
	withTools := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"exec_command","description":"long prose"}]}]}`)
	stripped := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"exec_command"}]}]}`)
	otherChat := []byte(`{"prompt_cache_key":"thread-8"}`)

	same := devinTurnGateKey(context.Background(), "auth-1", original, withTools)
	repeat := devinTurnGateKey(context.Background(), "auth-1", original, stripped)
	if same == "" || same != repeat {
		t.Fatalf("one client session must share a gate across tool catalogs: %q vs %q", same, repeat)
	}
	if other := devinTurnGateKey(context.Background(), "auth-1", otherChat, withTools); other == same {
		t.Fatal("different client sessions must not share a gate")
	}
}

func TestDevinTurnGateKeyIgnoresToolCatalogWithoutAClientSession(t *testing.T) {
	withTools := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"exec_command","description":"long prose"}]}]}`)
	stripped := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"exec_command"}]}]}`)
	other := []byte(`{"contents":[{"role":"user","parts":[{"text":"other"}]}],"tools":[{"functionDeclarations":[{"name":"exec_command"}]}]}`)

	left := devinTurnGateKey(context.Background(), "auth-1", nil, withTools)
	right := devinTurnGateKey(context.Background(), "auth-1", nil, stripped)
	if left == "" || left != right {
		t.Fatalf("tool prose must not split the conversation gate: %q vs %q", left, right)
	}
	if got := devinTurnGateKey(context.Background(), "auth-1", nil, other); got == left {
		t.Fatal("a different first turn must not reuse the gate")
	}
}
