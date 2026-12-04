package api

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/videostore"
)

func newVideoUploadTestServer(t *testing.T) (*Server, *gin.Engine) {
	t.Helper()
	store, err := videostore.New(t.TempDir())
	if err != nil {
		t.Fatalf("videostore.New: %v", err)
	}
	t.Cleanup(store.Close)
	s := &Server{videoStore: store}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.PUT("/v1/videos/uploads/:token", s.handleVideoUpload)
	engine.GET("/v1/videos/uploads/:token", s.handleVideoDownload)
	return s, engine
}

func TestVideoUploadAndDownload(t *testing.T) {
	s, engine := newVideoUploadTestServer(t)
	entry, err := s.videoStore.Reserve()
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}

	clip := []byte("\x00\x00\x00\x20ftypisomfake-clip")
	put := httptest.NewRequest(http.MethodPut, videostore.Path(entry.Token), bytes.NewReader(clip))
	putRec := httptest.NewRecorder()
	engine.ServeHTTP(putRec, put)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body=%s", putRec.Code, putRec.Body.String())
	}

	get := httptest.NewRequest(http.MethodGet, videostore.Path(entry.Token), nil)
	getRec := httptest.NewRecorder()
	engine.ServeHTTP(getRec, get)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body=%s", getRec.Code, getRec.Body.String())
	}
	if got := getRec.Header().Get("Content-Type"); got != "video/mp4" {
		t.Fatalf("Content-Type = %q, want video/mp4", got)
	}
	body, _ := io.ReadAll(getRec.Body)
	if !bytes.Equal(body, clip) {
		t.Fatalf("served clip = %q, want %q", body, clip)
	}
}

func TestVideoUploadRejectsUnknownAndMalformedTokens(t *testing.T) {
	_, engine := newVideoUploadTestServer(t)
	for _, token := range []string{"deadbeef", strings.Repeat("z", 64), strings.Repeat("a", 64)} {
		put := httptest.NewRequest(http.MethodPut, videostore.Path(token), strings.NewReader("x"))
		putRec := httptest.NewRecorder()
		engine.ServeHTTP(putRec, put)
		if putRec.Code != http.StatusNotFound {
			t.Fatalf("PUT %q status = %d, want 404", token, putRec.Code)
		}
		get := httptest.NewRequest(http.MethodGet, videostore.Path(token), nil)
		getRec := httptest.NewRecorder()
		engine.ServeHTTP(getRec, get)
		if getRec.Code != http.StatusNotFound {
			t.Fatalf("GET %q status = %d, want 404", token, getRec.Code)
		}
	}
}

// The upload target only exists while one is configured; a deployment that never
// set a directory must say so instead of accepting anonymous writes.
func TestVideoUploadDisabledWithoutAStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := &Server{}
	engine := gin.New()
	engine.PUT("/v1/videos/uploads/:token", s.handleVideoUpload)
	put := httptest.NewRequest(http.MethodPut, videostore.Path(strings.Repeat("a", 64)), strings.NewReader("x"))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, put)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
