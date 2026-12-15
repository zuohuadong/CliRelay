package executor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

// IsDevinContentPolicyText reports whether text describes a Devin
// permission_denied content-policy rejection.
func IsDevinContentPolicyText(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	return lower != "" &&
		strings.Contains(lower, "devin upstream error (permission_denied):") &&
		strings.Contains(lower, "blocked by our content policy")
}

// FormatDevinDirectContentPolicyError normalizes a direct HTTP 403 content-policy
// rejection from Devin into the canonical Devin upstream error text so downstream
// handlers consistently map it to HTTP 403 with code "unauthorized_client".
func FormatDevinDirectContentPolicyError(body []byte) (string, bool) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return "", false
	}
	if gjson.Valid(trimmed) {
		root := gjson.Parse(trimmed)
		if root.IsObject() {
			errObj := root
			if nested := root.Get("error"); nested.IsObject() {
				errObj = nested
			}
			errCode := strings.TrimSpace(errObj.Get("code").String())
			errMsg := strings.TrimSpace(errObj.Get("message").String())
			if strings.EqualFold(errCode, "permission_denied") &&
				strings.Contains(strings.ToLower(errMsg), "blocked by our content policy") {
				return fmt.Sprintf("devin upstream error (%s): %s", errCode, errMsg), true
			}
		}
		return "", false
	}
	lower := strings.ToLower(trimmed)
	if !strings.Contains(lower, "permission_denied") || !strings.Contains(lower, "blocked by our content policy") {
		return "", false
	}
	if IsDevinContentPolicyText(trimmed) {
		return trimmed, true
	}
	return fmt.Sprintf("devin upstream error (permission_denied): %s", trimmed), true
}

// devinEndStreamError turns the body of an end-stream frame into an error.
func devinEndStreamError(payload []byte) error {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var envelope struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if errUnmarshal := json.Unmarshal(trimmed, &envelope); errUnmarshal != nil || envelope.Error == nil {
		return nil
	}
	rawCode := strings.TrimSpace(envelope.Error.Code)
	message := strings.TrimSpace(envelope.Error.Message)
	if message == "" {
		message = rawCode
	}
	if message == "" {
		message = "devin: upstream rejected the request"
	}
	if strings.EqualFold(rawCode, "permission_denied") &&
		strings.Contains(strings.ToLower(message), "blocked by our content policy") {
		canonical := message
		if !IsDevinContentPolicyText(canonical) {
			canonical = fmt.Sprintf("devin upstream error (%s): %s", rawCode, message)
		}
		return statusErr{code: http.StatusForbidden, msg: canonical}
	}

	code := http.StatusBadGateway
	switch strings.ToLower(rawCode) {
	case "not_found":
		code = http.StatusNotFound
	case "unauthenticated", "permission_denied":
		code = http.StatusUnauthorized
	case "resource_exhausted":
		code = http.StatusTooManyRequests
	}
	if code == http.StatusUnauthorized && devinRequestLevelRefusal(message) {
		code = http.StatusBadRequest
	}
	if period := devinQuotaPeriod(message); period != "" {
		log.Warnf("devin executor: %s usage quota exhausted", period)
	}
	return statusErr{code: code, msg: message}
}

// devinStatusErr maps an upstream refusal onto our status error, keeping the
// retry hint and normalizing HTTP 403 content-policy rejections.
func devinStatusErr(code int, header http.Header, body []byte) error {
	message := strings.TrimSpace(string(body))
	if code == http.StatusForbidden {
		if formatted, ok := FormatDevinDirectContentPolicyError(body); ok {
			message = formatted
		}
	}
	if period := devinQuotaPeriod(message); period != "" {
		log.Warnf("devin executor: %s usage quota exhausted", period)
	}
	return statusErr{code: code, msg: message, headers: failureHeaders(header)}
}

func devinRequestLevelRefusal(message string) bool {
	lower := strings.ToLower(message)
	for _, phrase := range []string{
		"mcp configuration",
		"mcp server",
		"invalid argument",
		"invalid_argument",
		"failed precondition",
		"failed_precondition",
		"tool schema",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func devinQuotaPeriod(message string) string {
	lower := strings.ToLower(message)
	if !strings.Contains(lower, "quota") || !strings.Contains(lower, "exhausted") {
		return ""
	}
	switch {
	case strings.Contains(lower, "weekly"):
		return "weekly"
	case strings.Contains(lower, "daily"):
		return "daily"
	default:
		return ""
	}
}
