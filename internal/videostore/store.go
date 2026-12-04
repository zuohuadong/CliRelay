// Package videostore holds the clips a video team's upstream uploads to us.
//
// xAI delivers a rendered clip to the URL named in output.upload_url, and a Zero
// Data Retention team has no other delivery path: the status poll then carries no
// video.url at all. The relay therefore offers its own upload target, keeps the
// bytes for a short while, and serves them back from the same path so a caller
// still sees a plain URL.
//
// The upload URL is a capability: the upstream PUTs to it without any credential
// of ours, so the token is the whole secret. It is 32 random bytes, it expires,
// and it only ever accepts one upload.
package videostore

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultTTL is how long a finished clip stays downloadable. A generation runs
// for minutes and the caller usually fetches it straight away; a day is long
// enough for a retry and short enough that the disk does not fill.
const DefaultTTL = 24 * time.Hour

// DefaultMaxBytes bounds one upload. Grok Imagine renders a few megabytes; the
// limit exists so a wrong (or hostile) upload target cannot fill the disk.
const DefaultMaxBytes = 512 << 20

var (
	// ErrUnknownToken is returned for a token that was never issued, has expired,
	// or has already been released.
	ErrUnknownToken = errors.New("videostore: unknown or expired upload token")
	// ErrAlreadyUploaded is returned when the one upload slot is already used.
	ErrAlreadyUploaded = errors.New("videostore: this upload token has already been used")
	// ErrNotUploaded is returned when the clip is not on disk yet.
	ErrNotUploaded = errors.New("videostore: no clip has been uploaded for this token")
	// ErrTooLarge is returned when an upload exceeds MaxBytes.
	ErrTooLarge = errors.New("videostore: upload is larger than the configured limit")
)

// Entry is what the store remembers about one upload slot.
type Entry struct {
	Token     string    `json:"token"`
	RequestID string    `json:"request_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Size      int64     `json:"size"`
	Complete  bool      `json:"complete"`
}

// Store is a directory of upload slots. It is safe for concurrent use.
type Store struct {
	dir      string
	baseURL  string
	ttl      time.Duration
	maxBytes int64

	mu        sync.Mutex
	entries   map[string]*Entry
	byRequest map[string]string

	stopOnce sync.Once
	stop     chan struct{}
}

// New opens (and creates) a store rooted at dir. An empty dir disables nothing by
// itself: callers that want video uploads must name a directory.
func New(dir string) (*Store, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("videostore: a directory is required")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("videostore: create %s: %w", dir, err)
	}
	s := &Store{
		dir:       dir,
		ttl:       DefaultTTL,
		maxBytes:  DefaultMaxBytes,
		entries:   make(map[string]*Entry),
		byRequest: make(map[string]string),
		stop:      make(chan struct{}),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	go s.janitor()
	return s, nil
}

// SetBaseURL pins the public origin used in generated URLs. Empty means the
// caller derives it from the incoming request.
func (s *Store) SetBaseURL(baseURL string) {
	if s == nil {
		return
	}
	s.baseURL = strings.TrimSuffix(strings.TrimSpace(baseURL), "/")
}

// BaseURL is the pinned origin, or empty when URLs are derived per request.
func (s *Store) BaseURL() string {
	if s == nil {
		return ""
	}
	return s.baseURL
}

// SetTTL overrides how long entries live.
func (s *Store) SetTTL(ttl time.Duration) {
	if s == nil || ttl <= 0 {
		return
	}
	s.ttl = ttl
}

// SetMaxBytes overrides the upload size limit.
func (s *Store) SetMaxBytes(limit int64) {
	if s == nil || limit <= 0 {
		return
	}
	s.maxBytes = limit
}

// Dir is the directory the store owns.
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// Reserve creates an empty slot and returns it. The caller names it in
// output.upload_url and binds the resulting request id afterwards.
func (s *Store) Reserve() (*Entry, error) {
	if s == nil {
		return nil, errors.New("videostore: store is not configured")
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	entry := &Entry{Token: token, CreatedAt: now, ExpiresAt: now.Add(s.ttl)}
	if err := s.persist(entry); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.entries[token] = entry
	s.mu.Unlock()
	return entry, nil
}

// Bind remembers which upstream request id an upload slot belongs to, so the
// status poll can turn the delivered file back into a URL.
func (s *Store) Bind(token, requestID string) {
	requestID = strings.TrimSpace(requestID)
	if s == nil || requestID == "" {
		return
	}
	s.mu.Lock()
	entry, ok := s.entries[token]
	if ok {
		entry.RequestID = requestID
		if !entry.ExpiresAt.After(time.Now()) {
			entry.ExpiresAt = time.Now().Add(s.ttl)
		}
		s.byRequest[requestID] = token
	}
	s.mu.Unlock()
	if ok {
		_ = s.persist(entry)
	}
}

// Release drops a slot whose submission failed, so a failed attempt does not
// leave a usable upload target behind.
func (s *Store) Release(token string) {
	if s == nil || token == "" {
		return
	}
	s.mu.Lock()
	entry := s.entries[token]
	delete(s.entries, token)
	if entry != nil && entry.RequestID != "" {
		delete(s.byRequest, entry.RequestID)
	}
	s.mu.Unlock()
	s.removeFiles(token)
}

// Receive streams one upload into the slot. The bytes are staged in a temporary
// file first, so a client that disconnects mid-upload cannot leave a truncated
// clip behind as if it were finished.
func (s *Store) Receive(token string, body io.Reader) (int64, error) {
	if s == nil {
		return 0, errors.New("videostore: store is not configured")
	}
	s.mu.Lock()
	entry, ok := s.entries[token]
	used := ok && entry.Complete
	s.mu.Unlock()
	switch {
	case !ok:
		return 0, ErrUnknownToken
	case used:
		return 0, ErrAlreadyUploaded
	}

	staged, err := os.CreateTemp(s.dir, token+".part-*")
	if err != nil {
		return 0, fmt.Errorf("videostore: stage upload: %w", err)
	}
	stagedName := staged.Name()
	defer func() {
		_ = staged.Close()
		_ = os.Remove(stagedName)
	}()

	written, err := io.Copy(staged, io.LimitReader(body, s.maxBytes+1))
	if err != nil {
		return 0, fmt.Errorf("videostore: receive upload: %w", err)
	}
	if written > s.maxBytes {
		return 0, ErrTooLarge
	}
	if err := staged.Close(); err != nil {
		return 0, fmt.Errorf("videostore: close upload: %w", err)
	}
	if err := os.Rename(stagedName, s.clipPath(token)); err != nil {
		return 0, fmt.Errorf("videostore: store upload: %w", err)
	}

	s.mu.Lock()
	entry, ok = s.entries[token]
	if ok {
		entry.Size = written
		entry.Complete = true
		entry.ExpiresAt = time.Now().Add(s.ttl)
	}
	s.mu.Unlock()
	if !ok {
		_ = os.Remove(s.clipPath(token))
		return 0, ErrUnknownToken
	}
	_ = s.persist(entry)
	return written, nil
}

// Open returns the stored clip for a token.
func (s *Store) Open(token string) (*os.File, *Entry, error) {
	if s == nil {
		return nil, nil, ErrUnknownToken
	}
	s.mu.Lock()
	entry, ok := s.entries[token]
	var snapshot Entry
	if ok {
		snapshot = *entry
	}
	s.mu.Unlock()
	if !ok || !snapshot.Complete {
		return nil, nil, ErrUnknownToken
	}
	file, err := os.Open(s.clipPath(token))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, ErrNotUploaded
		}
		return nil, nil, err
	}
	return file, &snapshot, nil
}

// LookupRequest finds the slot bound to an upstream request id.
func (s *Store) LookupRequest(requestID string) (*Entry, bool) {
	requestID = strings.TrimSpace(requestID)
	if s == nil || requestID == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	token, ok := s.byRequest[requestID]
	if !ok {
		return nil, false
	}
	entry, ok := s.entries[token]
	if !ok || !entry.Complete {
		return nil, false
	}
	snapshot := *entry
	return &snapshot, true
}

// Path is the URL path a clip is served from.
func Path(token string) string {
	return "/v1/videos/uploads/" + token
}

// URL is the absolute URL for a token, using the pinned origin when set.
func (s *Store) URL(token string) string {
	if s == nil {
		return Path(token)
	}
	if s.baseURL == "" {
		return Path(token)
	}
	return s.baseURL + Path(token)
}

// Close stops the janitor. The store stays usable for reads until reopened.
func (s *Store) Close() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stop) })
}

func (s *Store) clipPath(token string) string {
	return filepath.Join(s.dir, token+".bin")
}

func (s *Store) metaPath(token string) string {
	return filepath.Join(s.dir, token+".json")
}

// persist writes the metadata atomically, so a crash cannot leave a half-written
// entry that later looks like a valid slot.
func (s *Store) persist(entry *Entry) error {
	if entry == nil {
		return nil
	}
	raw, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, entry.Token+".json-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Rename(name, s.metaPath(entry.Token))
}

func (s *Store) removeFiles(token string) {
	_ = os.Remove(s.clipPath(token))
	_ = os.Remove(s.metaPath(token))
}

// load rebuilds the in-memory index from the directory, dropping entries that
// expired while the process was down.
func (s *Store) load() error {
	metas, err := filepath.Glob(filepath.Join(s.dir, "*.json"))
	if err != nil {
		return err
	}
	now := time.Now()
	for _, meta := range metas {
		raw, readErr := os.ReadFile(meta)
		if readErr != nil {
			continue
		}
		var entry Entry
		if err := json.Unmarshal(raw, &entry); err != nil || entry.Token == "" {
			// An unreadable entry names no clip that could still be served, so the
			// file is only taking up space.
			_ = os.Remove(meta)
			continue
		}
		if !entry.ExpiresAt.After(now) {
			s.removeFiles(entry.Token)
			continue
		}
		if _, statErr := os.Stat(s.clipPath(entry.Token)); statErr != nil {
			// The metadata of an upload that never arrived is worthless.
			s.removeFiles(entry.Token)
			continue
		}
		copied := entry
		s.entries[copied.Token] = &copied
		if copied.RequestID != "" {
			s.byRequest[copied.RequestID] = copied.Token
		}
	}
	return nil
}

func (s *Store) janitor() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			s.sweep()
		}
	}
}

func (s *Store) sweep() {
	now := time.Now()
	s.mu.Lock()
	expired := make([]string, 0, 8)
	for token, entry := range s.entries {
		if entry.ExpiresAt.After(now) {
			continue
		}
		expired = append(expired, token)
		delete(s.entries, token)
		if entry.RequestID != "" {
			delete(s.byRequest, entry.RequestID)
		}
	}
	s.mu.Unlock()
	sort.Strings(expired)
	for _, token := range expired {
		s.removeFiles(token)
	}
	// Staged uploads of a crashed process are not referenced by any entry.
	partial, _ := filepath.Glob(filepath.Join(s.dir, "*.part-*"))
	for _, name := range partial {
		if info, err := os.Stat(name); err == nil && now.Sub(info.ModTime()) > s.ttl {
			_ = os.Remove(name)
		}
	}
}

func newToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("videostore: token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
