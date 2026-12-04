package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/buildinfo"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	"github.com/tidwall/gjson"
)

// The MCP video endpoint publishes the same pipeline as POST
// /v1/videos/generations, wrapped so an MCP client (which has no way to poll a
// request id) still gets a clip in one tool call.
//
// Grok Imagine renders for minutes, so the tool waits: keep-alive comments hold
// the connection, the submission is polled, and the answer is either the clip's
// URL or — when the render outlasts the wait budget — the request id plus a
// video_status tool to finish the job later. That split keeps one call from
// running past what a client tolerates.
const (
	// mcpVideoDefaultModel renders when the tool call names none.
	mcpVideoDefaultModel = "grok-imagine-video-1.5"
	// mcpVideoPollInterval is how often the status endpoint is asked.
	mcpVideoPollInterval = 5 * time.Second
	// mcpVideoWaitBudget bounds one tool call. A 10 second clip usually lands in a
	// couple of minutes; anything slower is handed back as a request id.
	mcpVideoWaitBudget = 6 * time.Minute
)

func mcpVideoTools() []gin.H {
	return []gin.H{
		{
			"name": "generate_video",
			"description": "Generate a short video from a text prompt and wait for it to render. " +
				"Returns the clip's URL. If the render outlasts the wait, it returns a request id " +
				"that video_status can be polled with.",
			"inputSchema": gin.H{
				"type": "object",
				"properties": gin.H{
					"prompt": gin.H{"type": "string", "description": "What the video should show."},
					"model": gin.H{"type": "string",
						"description": "Video model, defaults to " + mcpVideoDefaultModel + "."},
					"duration": gin.H{"type": "number", "description": "Clip length in seconds."},
					"aspect_ratio": gin.H{"type": "string",
						"description": "Frame shape such as 16:9 or 9:16."},
					"resolution": gin.H{"type": "string", "description": "Such as 480p or 720p."},
					"image_url": gin.H{"type": "string",
						"description": "Optional first-frame image, https URL or data URI."},
				},
				"required": []string{"prompt"},
			},
		},
		{
			"name":        "video_status",
			"description": "Check a video generation started by generate_video.",
			"inputSchema": gin.H{
				"type": "object",
				"properties": gin.H{
					"request_id": gin.H{"type": "string", "description": "The id generate_video returned."},
				},
				"required": []string{"request_id"},
			},
		},
	}
}

// mcpVideoHandler answers MCP JSON-RPC on POST /mcp/video.
func (s *Server) mcpVideoHandler() gin.HandlerFunc {
	videos := openai.NewOpenAIVideosAPIHandler(s.handlers)
	return func(c *gin.Context) {
		rawJSON, ok := handlers.ReadJSONRequestBody(c)
		if !ok {
			return
		}
		if !gjson.ValidBytes(rawJSON) {
			writeMCPRPCError(c, json.RawMessage("null"), -32700, "parse error: the body is not JSON")
			return
		}
		id := mcpRequestID(rawJSON)
		method := strings.TrimSpace(gjson.GetBytes(rawJSON, "method").String())
		if method == "" {
			writeMCPRPCError(c, id, -32600, "invalid request: method is missing")
			return
		}

		switch method {
		case "initialize":
			protocol := strings.TrimSpace(gjson.GetBytes(rawJSON, "params.protocolVersion").String())
			if protocol == "" {
				protocol = mcpProtocolVersion
			}
			c.Header("Mcp-Session-Id", uuid.NewString())
			writeMCPRPCResult(c, id, gin.H{
				"protocolVersion": protocol,
				"capabilities":    gin.H{"tools": gin.H{"listChanged": false}},
				"serverInfo": gin.H{
					"name":    "clirelay-video",
					"version": buildinfo.Version,
				},
			})
		case "notifications/initialized", "notifications/cancelled":
			c.Status(http.StatusAccepted)
		case "ping":
			writeMCPRPCResult(c, id, gin.H{})
		case "tools/list":
			writeMCPRPCResult(c, id, gin.H{"tools": mcpVideoTools()})
		case "tools/call":
			writeMCPRPCResult(c, id, s.callVideoTool(c, videos, rawJSON))
		default:
			writeMCPRPCError(c, id, -32601, fmt.Sprintf("method %q is not supported", method))
		}
	}
}

// callVideoTool runs one tools/call and returns the tool result.
func (s *Server) callVideoTool(c *gin.Context, videos *openai.OpenAIVideosAPIHandler, rawJSON []byte) gin.H {
	switch name := strings.TrimSpace(gjson.GetBytes(rawJSON, "params.name").String()); name {
	case "generate_video":
		return s.mcpGenerateVideo(c, videos, gjson.GetBytes(rawJSON, "params.arguments"))
	case "video_status":
		return mcpVideoStatus(c, videos, gjson.GetBytes(rawJSON, "params.arguments"), false)
	default:
		return mcpToolError(fmt.Sprintf("unknown tool %q; this server publishes generate_video and video_status", name))
	}
}

func (s *Server) mcpGenerateVideo(c *gin.Context, videos *openai.OpenAIVideosAPIHandler, arguments gjson.Result) gin.H {
	prompt := strings.TrimSpace(arguments.Get("prompt").String())
	if prompt == "" {
		return mcpToolError("prompt is required")
	}
	model := strings.TrimSpace(arguments.Get("model").String())
	if model == "" {
		model = mcpVideoDefaultModel
	}
	if gate := handlers.ModelGateFromGin(c); gate != nil {
		if verdict := gate(model); verdict != nil {
			return mcpToolError(verdict.Error.Error())
		}
	}

	body := gin.H{"model": model, "prompt": prompt}
	if duration := arguments.Get("duration"); duration.Exists() {
		if duration.Type != gjson.Number || duration.Float() <= 0 {
			return mcpToolError("duration must be a positive number of seconds")
		}
		body["duration"] = duration.Float()
	}
	if aspect := strings.TrimSpace(arguments.Get("aspect_ratio").String()); aspect != "" {
		body["aspect_ratio"] = aspect
	}
	if resolution := strings.TrimSpace(arguments.Get("resolution").String()); resolution != "" {
		body["resolution"] = resolution
	}
	if imageURL := strings.TrimSpace(arguments.Get("image_url").String()); imageURL != "" {
		body["image"] = gin.H{"url": imageURL}
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return mcpToolError("could not encode the video request")
	}

	stopKeepAlive := startMCPKeepAlive(c)
	defer stopKeepAlive()

	submitted, _, execErr := videos.RunGenerations(c, payload)
	if execErr != nil {
		return mcpToolError(fmt.Sprintf("video generation failed: %s", execErr.Message))
	}
	requestID := strings.TrimSpace(gjson.GetBytes(submitted, "request_id").String())
	if requestID == "" {
		return mcpToolError("the video model returned no request id")
	}

	return mcpVideoStatus(c, videos, gjson.Parse(fmt.Sprintf(`{"request_id":%q}`, requestID)), true)
}

// mcpVideoStatus polls once, or until the wait budget runs out when wait is set.
func mcpVideoStatus(c *gin.Context, videos *openai.OpenAIVideosAPIHandler, arguments gjson.Result, wait bool) gin.H {
	requestID := strings.TrimSpace(arguments.Get("request_id").String())
	if requestID == "" {
		return mcpToolError("request_id is required")
	}
	// The keep-alive is started by the caller for generate_video, where the wait
	// happens; a plain status call returns at once and needs none of it.
	deadline := time.Now().Add(mcpVideoWaitBudget)
	for {
		payload, _, execErr := videos.RunStatus(c, requestID)
		if execErr != nil {
			return mcpToolError(fmt.Sprintf("video status failed: %s", execErr.Message))
		}
		status := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "status").String()))
		switch status {
		case "done", "completed", "succeeded", "success":
			return mcpVideoResult(payload, requestID)
		case "failed", "error", "expired", "cancelled", "canceled":
			message := strings.TrimSpace(gjson.GetBytes(payload, "error.message").String())
			if message == "" {
				message = strings.TrimSpace(gjson.GetBytes(payload, "error").String())
			}
			if message == "" {
				message = fmt.Sprintf("the video job ended as %q", status)
			}
			return mcpToolError(message)
		}
		if !wait || time.Now().After(deadline) {
			return mcpToolPending(payload, requestID)
		}
		select {
		case <-c.Request.Context().Done():
			return mcpToolPending(payload, requestID)
		case <-time.After(mcpVideoPollInterval):
		}
	}
}

// mcpVideoResult answers a finished job with the clip URL. MCP content has no
// video block, so the bytes stay where they are and the model gets a link.
func mcpVideoResult(payload []byte, requestID string) gin.H {
	url := strings.TrimSpace(gjson.GetBytes(payload, "video.url").String())
	summary := fmt.Sprintf("video %s is ready", requestID)
	if duration := gjson.GetBytes(payload, "video.duration").Float(); duration > 0 {
		summary += fmt.Sprintf(" (%gs)", duration)
	}
	content := []gin.H{{"type": "text", "text": summary}}
	if url != "" {
		content = append(content, gin.H{
			"type":     "resource_link",
			"uri":      url,
			"name":     "generated video",
			"mimeType": "video/mp4",
		})
	}
	return gin.H{"content": content, "isError": false}
}

// mcpToolPending answers a job that is still rendering.
func mcpToolPending(payload []byte, requestID string) gin.H {
	status := strings.TrimSpace(gjson.GetBytes(payload, "status").String())
	if status == "" {
		status = "pending"
	}
	progress := gjson.GetBytes(payload, "progress").Float()
	summary := fmt.Sprintf("video %s is still rendering (status %s", requestID, status)
	if progress > 0 {
		summary += fmt.Sprintf(", %g%%", progress)
	}
	summary += "); call video_status with this request_id to collect it"
	return gin.H{
		"content": []gin.H{{"type": "text", "text": summary}},
		"isError": false,
	}
}
