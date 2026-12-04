package openai

import (
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Video generation is asynchronous end to end.
//
// POST /v1/videos/generations returns the upstream request id, and the caller
// polls GET /v1/videos/{request_id} until status leaves "pending". The proxy does
// not collapse this into one blocking call: a clip takes minutes to render, far
// past the timeouts clients and intermediaries apply to a single request.
//
// Polling has to reach the same account that submitted the job — a request id is
// scoped to the credential that created it — so submissions are remembered in
// videoJobRegistry and the poll is pinned to that credential.
const (
	openAIVideoGenerationAlt = "videos/generations"
	openAIVideoStatusAlt     = "videos/status"

	defaultVideoModelID = "grok-imagine-video-1.5"
)

type OpenAIVideosAPIHandler struct {
	*handlers.BaseAPIHandler
}

func NewOpenAIVideosAPIHandler(apiHandlers *handlers.BaseAPIHandler) *OpenAIVideosAPIHandler {
	return &OpenAIVideosAPIHandler{BaseAPIHandler: apiHandlers}
}

// RunGenerations executes one submission and answers with the upstream body, the
// response headers and a client-facing error. The HTTP route and the MCP tool both
// go through here, so a JSON-RPC caller gets the same quotas, request log and
// upload handling as a REST one.
func (h *OpenAIVideosAPIHandler) RunGenerations(c *gin.Context, rawJSON []byte) ([]byte, http.Header, *ImageExecError) {
	modelName := strings.TrimSpace(gjson.GetBytes(rawJSON, "model").String())
	if modelName == "" {
		modelName = defaultVideoModelID
		if updated, err := sjson.SetBytes(rawJSON, "model", modelName); err == nil {
			rawJSON = updated
		}
	}
	provider := openAIVideoGenerationProvider(modelName)
	if provider == "" {
		return nil, nil, &ImageExecError{Status: http.StatusBadRequest, Kind: "invalid_request_error",
			Message: fmt.Sprintf("model %q is not a supported video generation model", modelName)}
	}
	if strings.TrimSpace(gjson.GetBytes(rawJSON, "prompt").String()) == "" {
		return nil, nil, &ImageExecError{Status: http.StatusBadRequest, Kind: "invalid_request_error", Message: "prompt is required"}
	}
	if h.AuthManager == nil {
		return nil, nil, &ImageExecError{Status: http.StatusInternalServerError, Kind: "server_error",
			Message: "authentication manager not initialized"}
	}

	// A Zero Data Retention team gets no clip back through the status poll: xAI
	// uploads it to output.upload_url instead. When the caller named none, lend it
	// ours, so the clip comes back to this deployment and the poll can still answer
	// with a plain video.url.
	uploadToken := ""
	if !gjson.GetBytes(rawJSON, "output.upload_url").Exists() {
		if store := sharedVideoUploadStore(); store != nil {
			token, uploadURL, reserveErr := store.Reserve(videoUploadOrigin(c))
			if reserveErr != nil {
				log.WithError(reserveErr).Warn("openai videos: could not reserve an upload slot; the caller must supply output.upload_url")
			} else if updated, setErr := sjson.SetBytes(rawJSON, "output.upload_url", uploadURL); setErr == nil {
				rawJSON = updated
				uploadToken = token
			} else {
				store.Release(token)
			}
		}
	}

	cliCtx := ginRequestContext(c)
	meta := requestImageExecutionMetadata(c)

	stopKeepAlive := h.StartNonStreamingKeepAlive(c, cliCtx)
	defer stopKeepAlive()

	execMeta := cloneImageExecutionMetadata(meta)
	selected := &selectedAuthRecorder{}
	execMeta[coreexecutor.SelectedAuthCallbackMetadataKey] = selected.record
	resp, err := h.AuthManager.Execute(cliCtx, []string{provider}, coreexecutor.Request{
		Model:   modelName,
		Payload: rawJSON,
		Format:  sdktranslator.FromString("openai"),
	}, coreexecutor.Options{
		Alt:             openAIVideoGenerationAlt,
		OriginalRequest: rawJSON,
		SourceFormat:    sdktranslator.FromString("openai"),
		Metadata:        execMeta,
	})
	if err != nil {
		if uploadToken != "" {
			if store := sharedVideoUploadStore(); store != nil {
				store.Release(uploadToken)
			}
		}
		status := http.StatusBadGateway
		if statusErr, ok := err.(coreexecutor.StatusError); ok && statusErr.StatusCode() > 0 {
			status = statusErr.StatusCode()
		}
		return nil, nil, &ImageExecError{Status: status, Kind: errorTypeForStatus(status), Message: err.Error()}
	}

	if requestID := strings.TrimSpace(gjson.GetBytes(resp.Payload, "request_id").String()); requestID != "" {
		if uploadToken != "" {
			if store := sharedVideoUploadStore(); store != nil {
				store.Bind(uploadToken, requestID)
			}
		}
		route := VideoJobRoute{
			Model:    modelName,
			Provider: provider,
			AuthID:   selected.id(),
			TenantID: tenantIDFromMetadata(meta),
		}
		if errRemember := rememberVideoJob(cliCtx, requestID, route); errRemember != nil {
			// The job exists upstream either way, so the caller still gets its id;
			// polls will answer that the id is unknown rather than guess an account.
			log.WithError(errRemember).WithField("request_id", requestID).Warn("openai videos: failed to record video submission")
		}
	}

	return resp.Payload, resp.Headers, nil
}

func (h *OpenAIVideosAPIHandler) Generations(c *gin.Context) {
	rawJSON, ok := handlers.ReadJSONRequestBody(c)
	if !ok {
		return
	}
	payload, headers, execErr := h.RunGenerations(c, rawJSON)
	if execErr != nil {
		writeOpenAIImagesError(c, execErr.Status, execErr.Kind, execErr.Message)
		return
	}
	handlers.WriteUpstreamHeaders(c.Writer.Header(), headers)
	c.Data(http.StatusOK, "application/json; charset=utf-8", payload)
}

// Status serves GET /v1/videos/:request_id.
func (h *OpenAIVideosAPIHandler) Status(c *gin.Context) {
	payload, headers, execErr := h.RunStatus(c, strings.TrimSpace(c.Param("request_id")))
	if execErr != nil {
		writeOpenAIImagesError(c, execErr.Status, execErr.Kind, execErr.Message)
		return
	}
	handlers.WriteUpstreamHeaders(c.Writer.Header(), headers)
	c.Data(http.StatusOK, "application/json; charset=utf-8", payload)
}

// RunStatus polls one generation. It answers with the upstream body, the response
// headers and a client-facing error; the HTTP route and the MCP tool share it.
func (h *OpenAIVideosAPIHandler) RunStatus(c *gin.Context, requestID string) ([]byte, http.Header, *ImageExecError) {
	if requestID == "" {
		return nil, nil, &ImageExecError{Status: http.StatusBadRequest, Kind: "invalid_request_error", Message: "request_id is required"}
	}

	cliCtx := ginRequestContext(c)
	meta := requestImageExecutionMetadata(c)

	job, ok, err := lookupVideoJob(cliCtx, requestID)
	if err != nil {
		return nil, nil, &ImageExecError{Status: http.StatusServiceUnavailable, Kind: "server_error",
			Message: "video request lookup is unavailable; retry shortly"}
	}
	// Another tenant's id is answered exactly like an unknown one, so polling
	// cannot confirm that an id exists.
	if ok && coreauth.NormalizedTenantID(job.TenantID) != coreauth.NormalizedTenantID(tenantIDFromMetadata(meta)) {
		ok = false
	}
	if !ok {
		// The mapping expires with the job, so an id from a restarted process or
		// from hours ago is genuinely unknown here. Say so rather than guessing an
		// account: polling with the wrong credential returns someone else's 404.
		return nil, nil, &ImageExecError{Status: http.StatusNotFound, Kind: "invalid_request_error",
			Message: fmt.Sprintf("video request %q is not known to this server; it may have expired", requestID)}
	}

	if h.AuthManager == nil {
		return nil, nil, &ImageExecError{Status: http.StatusInternalServerError, Kind: "server_error",
			Message: "authentication manager not initialized"}
	}

	payload, err := sjson.SetBytes([]byte(`{}`), "request_id", requestID)
	if err != nil {
		return nil, nil, &ImageExecError{Status: http.StatusInternalServerError, Kind: "server_error",
			Message: "encode video status request"}
	}

	execMeta := cloneImageExecutionMetadata(meta)
	if job.AuthID != "" {
		execMeta[coreexecutor.PinnedAuthMetadataKey] = job.AuthID
	}
	resp, err := h.AuthManager.Execute(cliCtx, []string{job.Provider}, coreexecutor.Request{
		Model:   job.Model,
		Payload: payload,
		Format:  sdktranslator.FromString("openai"),
	}, coreexecutor.Options{
		Alt:             openAIVideoStatusAlt,
		OriginalRequest: payload,
		SourceFormat:    sdktranslator.FromString("openai"),
		Metadata:        execMeta,
	})
	if err != nil {
		status := http.StatusBadGateway
		if statusErr, ok := err.(coreexecutor.StatusError); ok && statusErr.StatusCode() > 0 {
			status = statusErr.StatusCode()
		}
		return nil, nil, &ImageExecError{Status: status, Kind: errorTypeForStatus(status), Message: err.Error()}
	}

	if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(resp.Payload, "status").String()), "done") {
		if errForget := forgetVideoJob(cliCtx, requestID); errForget != nil {
			log.WithError(errForget).WithField("request_id", requestID).Debug("openai videos: failed to drop finished video submission")
		}
	}

	return withRelayedVideoURL(c, requestID, resp.Payload), resp.Headers, nil
}

// withRelayedVideoURL names the clip the upstream uploaded to us. A ZDR team's
// status poll carries no video.url, and a client that was handed a request id has
// no other way to learn where the bytes are.
func withRelayedVideoURL(c *gin.Context, requestID string, payload []byte) []byte {
	if strings.TrimSpace(gjson.GetBytes(payload, "video.url").String()) != "" {
		return payload
	}
	store := sharedVideoUploadStore()
	if store == nil {
		return payload
	}
	url, ok := store.LookupRequest(videoUploadOrigin(c), requestID)
	if !ok {
		return payload
	}
	updated, err := sjson.SetBytes(payload, "video.url", url)
	if err != nil {
		return payload
	}
	return updated
}

// videoUploadOrigin is the absolute origin the caller used. The relay sits behind
// a TLS terminator, so the forwarded headers win over the local listen address.
func videoUploadOrigin(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	scheme := strings.TrimSpace(c.GetHeader("X-Forwarded-Proto"))
	if scheme == "" {
		scheme = "https"
		if c.Request.TLS == nil {
			scheme = "http"
		}
	}
	host := strings.TrimSpace(strings.Split(c.GetHeader("X-Forwarded-Host"), ",")[0])
	if host == "" {
		host = c.Request.Host
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func tenantIDFromMetadata(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	tenant, _ := meta[coreexecutor.TenantMetadataKey].(string)
	return strings.TrimSpace(tenant)
}

// selectedAuthRecorder learns which credential the scheduler picked for a
// submission. The scheduler reports each pick through the callback; the last
// one is the credential that produced the response.
type selectedAuthRecorder struct {
	mu     sync.Mutex
	authID string
}

func (r *selectedAuthRecorder) record(authID string) {
	r.mu.Lock()
	r.authID = strings.TrimSpace(authID)
	r.mu.Unlock()
}

func (r *selectedAuthRecorder) id() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.authID
}
