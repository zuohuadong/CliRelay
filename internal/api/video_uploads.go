package api

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/videostore"
	openaihandlers "github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	log "github.com/sirupsen/logrus"
)

// Relay-hosted delivery of rendered videos.
//
// xAI delivers a clip to the URL named in output.upload_url, and a Zero Data
// Retention team has no other delivery path. The relay therefore offers an
// upload target of its own: POST /v1/videos/generations names it when the caller
// named none, the upstream PUTs the bytes to it, and the same path serves the
// clip back. See internal/videostore for what is stored and for how long.
//
// These two routes deliberately sit outside the inference middleware. The
// upstream holds no API key of ours; the random upload token is the whole
// credential, which is why it is only ever handed to xAI and never logged.

// videoUploadTokenPattern bounds what reaches the file system: tokens are 64 hex
// characters, and anything else is rejected before a path is built.
func validVideoUploadToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	for _, r := range token {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return true
}

// handleVideoUpload stores one clip the upstream PUTs at its upload URL.
func (s *Server) handleVideoUpload(c *gin.Context) {
	if s.videoStore == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "video upload is not configured on this server"})
		return
	}
	token := strings.TrimSpace(c.Param("token"))
	if !validVideoUploadToken(token) {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown upload target"})
		return
	}
	written, err := s.videoStore.Receive(token, c.Request.Body)
	if err != nil {
		switch {
		case errors.Is(err, videostore.ErrUnknownToken):
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown or expired upload target"})
		case errors.Is(err, videostore.ErrAlreadyUploaded):
			c.JSON(http.StatusConflict, gin.H{"error": "this upload target has already been used"})
		case errors.Is(err, videostore.ErrTooLarge):
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "the clip is larger than this server accepts"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not store the clip"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "bytes": written})
}

// handleVideoDownload serves a stored clip.
func (s *Server) handleVideoDownload(c *gin.Context) {
	if s.videoStore == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "video upload is not configured on this server"})
		return
	}
	token := strings.TrimSpace(c.Param("token"))
	if !validVideoUploadToken(token) {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown clip"})
		return
	}
	file, entry, err := s.videoStore.Open(token)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown or expired clip"})
		return
	}
	defer func() { _ = file.Close() }()

	c.Header("Content-Type", videoContentType(file))
	if entry.Size > 0 {
		c.Header("Content-Length", strconv.FormatInt(entry.Size, 10))
	}
	c.Header("Cache-Control", "private, max-age=600")
	c.Header("Content-Disposition", `inline; filename="clip.mp4"`)
	http.ServeContent(c.Writer, c.Request, "clip.mp4", entry.CreatedAt, file)
}

// videoContentType names the container from its first bytes. Grok Imagine
// renders MP4, so that is the default; a browser would otherwise download an
// unplayable file.
func videoContentType(file io.ReadSeeker) string {
	header := make([]byte, 12)
	n, _ := file.Read(header)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "video/mp4"
	}
	header = header[:n]
	if len(header) >= 8 && string(header[4:8]) == "ftyp" {
		return "video/mp4"
	}
	if len(header) >= 4 && header[0] == 0x1A && header[1] == 0x45 && header[2] == 0xDF && header[3] == 0xA3 {
		return "video/webm"
	}
	return "video/mp4"
}

// videoStoreAdapter exposes the store to the SDK's video handlers, which must not
// depend on the storage layout.
type videoStoreAdapter struct {
	store *videostore.Store
}

func (a videoStoreAdapter) Reserve(origin string) (string, string, error) {
	entry, err := a.store.Reserve()
	if err != nil {
		return "", "", err
	}
	path := videostore.Path(entry.Token)
	if base := a.store.BaseURL(); base != "" {
		return entry.Token, base + path, nil
	}
	origin = strings.TrimSuffix(strings.TrimSpace(origin), "/")
	if origin == "" {
		a.store.Release(entry.Token)
		return "", "", errors.New("api: cannot build an upload URL without an origin")
	}
	return entry.Token, origin + path, nil
}

func (a videoStoreAdapter) Bind(token, requestID string) { a.store.Bind(token, requestID) }

func (a videoStoreAdapter) Release(token string) { a.store.Release(token) }

func (a videoStoreAdapter) LookupRequest(origin, requestID string) (string, bool) {
	entry, ok := a.store.LookupRequest(requestID)
	if !ok {
		return "", false
	}
	path := videostore.Path(entry.Token)
	if base := a.store.BaseURL(); base != "" {
		return base + path, true
	}
	origin = strings.TrimSuffix(strings.TrimSpace(origin), "/")
	if origin == "" {
		return "", false
	}
	return origin + path, true
}

// configureVideoStore builds the upload store named by cfg, or leaves it off.
func (s *Server) configureVideoStore(cfg *config.Config) {
	if cfg == nil || strings.TrimSpace(cfg.VideoUploadDir) == "" {
		return
	}
	dir := cfg.VideoUploadDir
	if !filepath.IsAbs(dir) {
		// The process working directory, so the documented default keeps working
		// whoever starts the service.
		dir = filepath.Join(".", dir)
	}
	store, err := videostore.New(dir)
	if err != nil {
		log.Errorf("video upload: %v; callers of a Zero Data Retention team must supply output.upload_url themselves", err)
		return
	}
	if cfg.VideoUploadBaseURL != "" {
		store.SetBaseURL(cfg.VideoUploadBaseURL)
	}
	if cfg.VideoUploadTTLHours > 0 {
		store.SetTTL(time.Duration(cfg.VideoUploadTTLHours) * time.Hour)
	}
	if cfg.VideoUploadMaxMB > 0 {
		store.SetMaxBytes(int64(cfg.VideoUploadMaxMB) << 20)
	}
	s.videoStore = store
	openaihandlers.SetVideoUploadStore(videoStoreAdapter{store: store})
	log.Infof("video upload: relaying clips through %s", store.Dir())
}
