package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// The functions here take *StreamErrorMessage, the sdk alias of
// interfaces.ErrorMessage, so that this file needs no internal import.

// WriteErrorResponseAs writes msg as an error body in format, the shape the
// client's protocol uses (see FormatErrorBody). The status may differ from the
// one msg carries: an over-long prompt is always a 400.
func (h *BaseAPIHandler) WriteErrorResponseAs(c *gin.Context, msg *StreamErrorMessage, format ErrorFormat) {
	h.writeErrorResponse(c, msg, func(status int, errText string) (int, []byte) {
		return FormatErrorBody(format, status, errText)
	})
}

// FormatErrorMessage is FormatErrorBody for msg, for errors written inside a
// stream after the response has started.
func FormatErrorMessage(format ErrorFormat, msg *StreamErrorMessage) (int, []byte) {
	status, errText := ErrorMessageText(msg)
	return FormatErrorBody(format, status, errText)
}

// ErrorMessageText returns the status and text of msg, with the defaults the
// error writers use when msg carries neither.
func ErrorMessageText(msg *StreamErrorMessage) (int, string) {
	status := http.StatusInternalServerError
	if msg != nil && msg.StatusCode > 0 {
		status = msg.StatusCode
	}
	errText := http.StatusText(status)
	if msg != nil && msg.Error != nil {
		if v := strings.TrimSpace(msg.Error.Error()); v != "" {
			errText = v
		}
	}
	// A capacity refusal forwarded with its own code is fatal to Codex; the
	// message is kept and the code becomes the retryable one.
	return status, SanitizeCapacityShedErrorText(errText)
}

func (h *BaseAPIHandler) writeErrorResponse(c *gin.Context, msg *StreamErrorMessage, build func(status int, errText string) (int, []byte)) {
	if msg != nil && msg.Addon != nil && PassthroughHeadersEnabled(h.Cfg) {
		for key, values := range msg.Addon {
			if len(values) == 0 {
				continue
			}
			c.Writer.Header().Del(key)
			for _, value := range values {
				c.Writer.Header().Add(key, value)
			}
		}
	}
	if retryAfter := localRetryAfter(msg); retryAfter != "" {
		c.Writer.Header().Set("Retry-After", retryAfter)
	}

	status, errText := ErrorMessageText(msg)
	status, body := build(status, errText)
	// Append first to preserve upstream response logs, then drop duplicate payloads if already recorded.
	var previous []byte
	if existing, exists := c.Get("API_RESPONSE"); exists {
		if existingBytes, ok := existing.([]byte); ok && len(existingBytes) > 0 {
			previous = existingBytes
		}
	}
	appendAPIResponse(c, body)
	trimmedErrText := strings.TrimSpace(errText)
	trimmedBody := bytes.TrimSpace(body)
	if len(previous) > 0 {
		if (trimmedErrText != "" && bytes.Contains(previous, []byte(trimmedErrText))) ||
			(len(trimmedBody) > 0 && bytes.Contains(previous, trimmedBody)) {
			c.Set("API_RESPONSE", previous)
		}
	}

	if !c.Writer.Written() {
		c.Writer.Header().Set("Content-Type", "application/json")
	}
	c.Status(status)
	_, _ = c.Writer.Write(body)
}

// IsDevinContentPolicyText reports whether text describes a Devin
// permission_denied content-policy rejection that maps to unauthorized_client.
func IsDevinContentPolicyText(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	return lower != "" &&
		strings.Contains(lower, "devin upstream error (permission_denied):") &&
		strings.Contains(lower, "blocked by our content policy")
}

// BuildErrorResponseBody builds an OpenAI-compatible JSON error response body.
// If errText is already valid JSON, it is returned as-is to preserve upstream error payloads.
func BuildErrorResponseBody(status int, errText string) []byte {
	if status <= 0 {
		status = http.StatusInternalServerError
	}
	if strings.TrimSpace(errText) == "" {
		errText = http.StatusText(status)
	}

	trimmed := strings.TrimSpace(errText)
	if trimmed != "" && json.Valid([]byte(trimmed)) {
		return []byte(trimmed)
	}

	errType := "invalid_request_error"
	var code string
	switch status {
	case http.StatusUnauthorized:
		errType = "authentication_error"
		code = "invalid_api_key"
	case http.StatusForbidden:
		errType = "permission_error"
		if IsDevinContentPolicyText(errText) {
			code = "unauthorized_client"
		} else {
			code = "insufficient_quota"
		}
	case http.StatusTooManyRequests:
		errType = "rate_limit_error"
		code = "rate_limit_exceeded"
	case http.StatusNotFound:
		errType = "invalid_request_error"
		code = "model_not_found"
	case http.StatusRequestTimeout:
		errType = "request_timeout"
		code = "request_timeout"
	default:
		if status >= http.StatusInternalServerError {
			errType = "server_error"
			code = "internal_server_error"
		}
	}

	payload, err := json.Marshal(ErrorResponse{
		Error: ErrorDetail{
			Message: errText,
			Type:    errType,
			Code:    code,
		},
	})
	if err != nil {
		return []byte(fmt.Sprintf(`{"error":{"message":%q,"type":"server_error","code":"internal_server_error"}}`, errText))
	}
	return payload
}
