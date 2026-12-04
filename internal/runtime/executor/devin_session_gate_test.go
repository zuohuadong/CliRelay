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
