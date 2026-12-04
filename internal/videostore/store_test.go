package videostore

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(store.Close)
	return store
}

func TestStoreRoundTrip(t *testing.T) {
	store := newTestStore(t)
	entry, err := store.Reserve()
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if !validTokenShape(entry.Token) {
		t.Fatalf("token %q is not 64 lowercase hex characters", entry.Token)
	}
	if _, ok := store.LookupRequest("req_1"); ok {
		t.Fatal("a fresh slot must not answer a request lookup")
	}

	clip := []byte("fake mp4 bytes")
	written, err := store.Receive(entry.Token, bytes.NewReader(clip))
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if written != int64(len(clip)) {
		t.Fatalf("written = %d, want %d", written, len(clip))
	}

	store.Bind(entry.Token, "req_1")
	found, ok := store.LookupRequest("req_1")
	if !ok || found.Token != entry.Token || found.Size != int64(len(clip)) {
		t.Fatalf("LookupRequest = %+v, %t", found, ok)
	}

	file, _, err := store.Open(entry.Token)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = file.Close() }()
	got, _ := io.ReadAll(file)
	if !bytes.Equal(got, clip) {
		t.Fatalf("clip round trip = %q", got)
	}

	// One slot accepts exactly one upload; a retry must not overwrite the clip.
	if _, err := store.Receive(entry.Token, bytes.NewReader(clip)); !errors.Is(err, ErrAlreadyUploaded) {
		t.Fatalf("second Receive = %v, want ErrAlreadyUploaded", err)
	}
}

func TestStoreRejectsUnknownAndOversizedUploads(t *testing.T) {
	store := newTestStore(t)
	store.SetMaxBytes(8)

	if _, err := store.Receive(strings.Repeat("a", 64), strings.NewReader("x")); !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("unknown token = %v, want ErrUnknownToken", err)
	}

	entry, err := store.Reserve()
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if _, err := store.Receive(entry.Token, strings.NewReader("0123456789")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized upload = %v, want ErrTooLarge", err)
	}
	if _, _, err := store.Open(entry.Token); !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("a rejected upload must not become readable: %v", err)
	}
}

func TestStoreReleaseDropsTheSlot(t *testing.T) {
	store := newTestStore(t)
	entry, err := store.Reserve()
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	store.Release(entry.Token)
	if _, err := store.Receive(entry.Token, strings.NewReader("x")); !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("Receive after Release = %v, want ErrUnknownToken", err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), entry.Token+".json")); !os.IsNotExist(err) {
		t.Fatalf("metadata survived Release: %v", err)
	}
}

func TestStoreEncryptsURLsWithThePinnedOrigin(t *testing.T) {
	store := newTestStore(t)
	store.SetBaseURL("https://relay.example/")
	entry, err := store.Reserve()
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	want := "https://relay.example" + Path(entry.Token)
	if got := store.URL(entry.Token); got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
}

// A restart must not lose a clip the caller has not fetched yet, and must not
// resurrect one whose lifetime ran out while the process was down.
func TestStoreReloadsFromDisk(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	kept, err := store.Reserve()
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if _, err := store.Receive(kept.Token, strings.NewReader("clip")); err != nil {
		t.Fatalf("Receive: %v", err)
	}
	store.Bind(kept.Token, "req_kept")

	expired, err := store.Reserve()
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if _, err := store.Receive(expired.Token, strings.NewReader("clip")); err != nil {
		t.Fatalf("Receive: %v", err)
	}
	store.Close()

	// Age the expired entry past its lifetime.
	meta := filepath.Join(dir, expired.Token+".json")
	raw, err := os.ReadFile(meta)
	if err != nil {
		t.Fatalf("read metadata: %v", err)
	}
	var onDisk Entry
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	onDisk.ExpiresAt = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	aged, err := json.Marshal(onDisk)
	if err != nil {
		t.Fatalf("encode metadata: %v", err)
	}
	if err := os.WriteFile(meta, aged, 0o600); err != nil {
		t.Fatalf("rewrite metadata: %v", err)
	}

	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(reopened.Close)

	if _, ok := reopened.LookupRequest("req_kept"); !ok {
		t.Fatal("a clip that has not expired must survive a restart")
	}
	if _, _, err := reopened.Open(expired.Token); !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("an expired clip was served after restart: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, expired.Token+".bin")); !os.IsNotExist(err) {
		t.Fatalf("expired clip file survived the sweep: %v", err)
	}
}

func TestStoreSweepDropsExpiredEntries(t *testing.T) {
	store := newTestStore(t)
	store.SetTTL(time.Millisecond)
	entry, err := store.Reserve()
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if _, err := store.Receive(entry.Token, strings.NewReader("clip")); err != nil {
		t.Fatalf("Receive: %v", err)
	}
	store.Bind(entry.Token, "req_old")
	time.Sleep(5 * time.Millisecond)
	store.sweep()
	if _, ok := store.LookupRequest("req_old"); ok {
		t.Fatal("an expired entry survived the sweep")
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), entry.Token+".bin")); !os.IsNotExist(err) {
		t.Fatalf("expired clip file survived the sweep: %v", err)
	}
}

func validTokenShape(token string) bool {
	if len(token) != 64 {
		return false
	}
	for _, r := range token {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
