package executor

import (
	"net/http"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

// antigravityTOSViolation reports whether a 403 is the terminal
// PERMISSION_DENIED / TOS_VIOLATION answer Google gives a suspended account,
// and returns the appeal URL when the response carries one.
//
// The scheduler needs this distinction: an ordinary 403 is a per-model
// permission refusal that may clear, while this one means the credential can
// never serve inference again until the operator appeals or replaces it. Left
// as a generic 403 the account keeps being selected every cooldown, and every
// request pays another round trip to the same refusal.
func antigravityTOSViolation(statusCode int, body []byte) (string, bool) {
	if statusCode != http.StatusForbidden || len(body) == 0 {
		return "", false
	}
	errorNode := gjson.GetBytes(body, "error")
	if !errorNode.Exists() {
		return "", false
	}
	if status := strings.TrimSpace(errorNode.Get("status").String()); status != "" && !strings.EqualFold(status, "PERMISSION_DENIED") {
		return "", false
	}
	appealURL := ""
	for _, detail := range errorNode.Get("details").Array() {
		if !strings.EqualFold(strings.TrimSpace(detail.Get("reason").String()), "TOS_VIOLATION") {
			continue
		}
		appealURL = strings.TrimSpace(detail.Get("metadata.appeal_url").String())
		return appealURL, true
	}
	return "", false
}

// antigravitySameAuthRetry429 reports whether a 429 names a wait short enough
// to retry on the same credential instead of switching accounts. Google returns
// RATE_LIMIT_EXCEEDED with a sub-second RetryInfo for brief per-minute bursts;
// failing over for that burns another account's quota and still leaves the
// request waiting. A quota-exhausted reason is never retried here.
const (
	antigravitySameAuthRetryMax      = 3
	antigravityInstantRetryThreshold = 3 * time.Second
	antigravityQuotaExhaustedKeyword = "quota_exhausted"
)

func antigravitySameAuthRetry429(statusCode int, headers http.Header, body []byte) (time.Duration, bool) {
	if statusCode != http.StatusTooManyRequests {
		return 0, false
	}
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, antigravityQuotaExhaustedKeyword) || strings.Contains(lower, "quota exhausted") {
		return 0, false
	}
	for _, detail := range gjson.GetBytes(body, "error.details").Array() {
		reason := strings.TrimSpace(detail.Get("reason").String())
		if strings.EqualFold(reason, "QUOTA_EXHAUSTED") || strings.EqualFold(reason, "INSUFFICIENT_G1_CREDITS_BALANCE") {
			return 0, false
		}
	}
	wait, err := parseRetryDelayWithHeaders(headers, body, time.Now())
	if err != nil || wait == nil || *wait <= 0 || *wait >= antigravityInstantRetryThreshold {
		return 0, false
	}
	return *wait, true
}

// antigravityStatusErr builds the error for an upstream rejection, attaching the
// wait the upstream named.
//
// A capacity answer (503, MODEL_CAPACITY_EXHAUSTED) states its wait the same way
// a throttled 429 does: as RetryInfo/quotaResetDelay in the body, or as an HTTP
// Retry-After header. Only the 429 path used to read either, so a capacity
// refusal reached the scheduler with no number at all and the pool backed off on
// a fixed guess instead of what the upstream asked for.
func antigravityStatusErr(statusCode int, headers http.Header, body []byte) statusErr {
	err := statusErr{code: statusCode, msg: string(body)}
	if appealURL, suspended := antigravityTOSViolation(statusCode, body); suspended {
		if appealURL != "" {
			log.Warnf("antigravity executor: credential suspended for TOS_VIOLATION; submit appeal: %s", appealURL)
		} else {
			log.Warnf("antigravity executor: credential suspended for TOS_VIOLATION")
		}
	}
	switch statusCode {
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		if wait, parseErr := parseRetryDelayWithHeaders(headers, body, time.Now()); parseErr == nil && wait != nil {
			err.retryAfter = wait
		}
	}
	return err
}
