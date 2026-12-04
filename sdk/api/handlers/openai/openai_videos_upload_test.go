package openai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type fakeUploadStore struct {
	reservedOrigin string
	reservedToken  string
	boundToken     string
	boundRequest   string
	released       []string
	lookup         map[string]string
}

func (f *fakeUploadStore) Reserve(origin string) (string, string, error) {
	f.reservedOrigin = origin
	f.reservedToken = "tok_1"
	return "tok_1", origin + "/v1/videos/uploads/tok_1", nil
}

func (f *fakeUploadStore) Bind(token, requestID string) {
	f.boundToken, f.boundRequest = token, requestID
}

func (f *fakeUploadStore) Release(token string) { f.released = append(f.released, token) }

func (f *fakeUploadStore) LookupRequest(_, requestID string) (string, bool) {
	url, ok := f.lookup[requestID]
	return url, ok
}

func newUploadTestContext(origin string) *gin.Context {
	req := httptest.NewRequest(http.MethodPost, "/v1/videos/generations", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", origin)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req
	return c
}

func TestVideoUploadOriginUsesForwardedHeaders(t *testing.T) {
	c := newUploadTestContext("relay.example")
	if got := videoUploadOrigin(c); got != "https://relay.example" {
		t.Fatalf("origin = %q", got)
	}
}

// A ZDR team's poll carries no video.url; the relay names the clip it received.
func TestWithRelayedVideoURLFillsTheGap(t *testing.T) {
	store := &fakeUploadStore{lookup: map[string]string{"req_1": "https://relay.example/v1/videos/uploads/tok_1"}}
	SetVideoUploadStore(store)
	t.Cleanup(func() { SetVideoUploadStore(nil) })

	c := newUploadTestContext("relay.example")
	out := withRelayedVideoURL(c, "req_1", []byte(`{"status":"done"}`))
	if got := gjson.GetBytes(out, "video.url").String(); got != "https://relay.example/v1/videos/uploads/tok_1" {
		t.Fatalf("video.url = %q, want the relayed clip", got)
	}

	// An upstream that still hands out its own URL wins: those bytes are not ours.
	kept := withRelayedVideoURL(c, "req_1", []byte(`{"status":"done","video":{"url":"https://x.ai/clip.mp4"}}`))
	if got := gjson.GetBytes(kept, "video.url").String(); got != "https://x.ai/clip.mp4" {
		t.Fatalf("video.url = %q, want the upstream URL untouched", got)
	}

	// Nothing was uploaded for that id, so the body must not be touched.
	untouched := withRelayedVideoURL(c, "req_2", []byte(`{"status":"done"}`))
	if gjson.GetBytes(untouched, "video.url").Exists() {
		t.Fatalf("an unknown request must not gain a URL: %s", untouched)
	}
}

func TestWithRelayedVideoURLNeedsAStore(t *testing.T) {
	SetVideoUploadStore(nil)
	c := newUploadTestContext("relay.example")
	in := []byte(`{"status":"done"}`)
	if got := string(withRelayedVideoURL(c, "req_1", in)); got != string(in) {
		t.Fatalf("body changed without a store: %s", got)
	}
}
