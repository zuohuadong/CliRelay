package codexlive

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/contentmoderation"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	sdkusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

// TokenUsageRecorder records TPM consumption against the caller's API key / end-user window.
type TokenUsageRecorder func(apiKey, endUserID string, totalTokens int64)

type callerScope struct {
	TenantID       string
	APIKey         string
	APIKeyID       string
	APIKeyName     string
	EndUserID      string
	AccessProvider string
	UserAgent      string
	QuotaGate      handlers.QuotaGate
}

func callerScopeFromGin(c *gin.Context) callerScope {
	var scope callerScope
	if c == nil {
		return scope
	}
	if authVal, ok := c.Get(ClientSecretAuthContextKey); ok {
		if cs, ok := authVal.(ClientSecretAuthorization); ok {
			scope.TenantID = strings.TrimSpace(cs.TenantID)
			scope.APIKey = strings.TrimSpace(cs.IssuerPrincipal)
			scope.APIKeyID = strings.TrimSpace(cs.APIKeyID)
			scope.APIKeyName = strings.TrimSpace(cs.APIKeyName)
			scope.EndUserID = strings.TrimSpace(cs.EndUserID)
			scope.AccessProvider = strings.TrimSpace(cs.IssuerProvider)
		}
	}
	if v, ok := c.Get("tenantID"); ok {
		if s, _ := v.(string); strings.TrimSpace(s) != "" {
			scope.TenantID = strings.TrimSpace(s)
		}
	}
	if v, ok := c.Get("apiKey"); ok {
		if s, _ := v.(string); strings.TrimSpace(s) != "" && !strings.HasPrefix(strings.TrimSpace(s), clientSecretPrefix) {
			scope.APIKey = strings.TrimSpace(s)
		}
	}
	if v, ok := c.Get("accessProvider"); ok {
		if s, _ := v.(string); strings.TrimSpace(s) != "" && scope.AccessProvider == "" {
			scope.AccessProvider = strings.TrimSpace(s)
		}
	}
	if v, ok := c.Get("accessMetadata"); ok {
		if meta, _ := v.(map[string]string); len(meta) > 0 {
			if id := strings.TrimSpace(meta["api-key-id"]); id != "" {
				scope.APIKeyID = id
			}
			if name := strings.TrimSpace(meta["api-key-name"]); name != "" {
				scope.APIKeyName = name
			}
			if eu := strings.TrimSpace(meta["end-user-id"]); eu != "" {
				scope.EndUserID = eu
			}
		}
	}
	if scope.APIKey != "" && scope.APIKeyID == "" {
		if ident := usage.ResolveAPIKeyIdentity(scope.APIKey); ident != nil {
			scope.APIKeyID = ident.ID
			scope.APIKeyName = ident.Name
		}
	}
	if scope.TenantID == "" && scope.APIKey != "" {
		scope.TenantID = usage.ResolveAPIKeyTenant(scope.APIKey)
	}
	if c.Request != nil {
		scope.UserAgent = strings.TrimSpace(c.Request.UserAgent())
	}
	scope.QuotaGate = handlers.QuotaGateFromGin(c)
	return scope
}

type realtimeEventObserver struct {
	caller             callerScope
	requestedModel     string
	upstreamModel      string
	selectedAuthID     string
	selectedAuthIndex  string
	selectedChannel    string
	apiIdentifier      string
	usageManager       *sdkusage.Manager
	recordTokens       TokenUsageRecorder
	evaluateTextPolicy func(ctx context.Context, tenantID, apiKeyID, endUserID, text string) (bool, string)
	onViolation        func(reason string)
}

type eventInspector func(direction string, isText bool, payload []byte)

func (h *Handler) newEventInspector(
	caller callerScope,
	requestedModel, upstreamModel string,
	selected *auth.Auth,
	apiIdentifier string,
	onViolation func(reason string),
) eventInspector {
	authID := ""
	authIndex := ""
	channelName := ""
	if selected != nil {
		authID = strings.TrimSpace(selected.ID)
		authIndex = strings.TrimSpace(selected.EnsureIndex())
		channelName = strings.TrimSpace(selected.ChannelName())
	}
	usageMgr := h.usageManager
	if usageMgr == nil {
		usageMgr = sdkusage.DefaultManager()
	}
	evalPolicy := h.evaluateTextPolicy
	if evalPolicy == nil {
		evalPolicy = func(ctx context.Context, tenantID, apiKeyID, endUserID, text string) (bool, string) {
			return contentmoderation.Runtime().EvaluateRealtimeText(ctx, tenantID, apiKeyID, endUserID, text)
		}
	}
	obs := &realtimeEventObserver{
		caller:             caller,
		requestedModel:     strings.TrimSpace(requestedModel),
		upstreamModel:      strings.TrimSpace(upstreamModel),
		selectedAuthID:     authID,
		selectedAuthIndex:  authIndex,
		selectedChannel:    channelName,
		apiIdentifier:      apiIdentifier,
		usageManager:       usageMgr,
		recordTokens:       h.tokenUsageRecorder,
		evaluateTextPolicy: evalPolicy,
		onViolation:        onViolation,
	}
	return obs.inspect
}

func (o *realtimeEventObserver) inspect(direction string, isText bool, payload []byte) {
	if o == nil || !isText || len(payload) == 0 {
		return
	}
	hasResponseDone := direction == "upToDown" && bytes.Contains(payload, []byte(`"response.done"`))
	hasModeratable := bytes.Contains(payload, []byte(`"transcript"`)) ||
		bytes.Contains(payload, []byte(`"conversation.item.create"`)) ||
		bytes.Contains(payload, []byte(`"response.text.done"`)) ||
		bytes.Contains(payload, []byte(`"response.output_text.done"`)) ||
		bytes.Contains(payload, []byte(`"session.update"`))
	if !hasResponseDone && !hasModeratable {
		return
	}
	copied := append([]byte(nil), payload...)
	go o.processEvent(direction, copied)
}

func (o *realtimeEventObserver) processEvent(direction string, raw []byte) {
	eventType := strings.TrimSpace(gjson.GetBytes(raw, "type").String())
	if eventType == "" {
		return
	}

	if direction == "upToDown" && eventType == "response.done" {
		o.recordResponseDone(raw)
	}

	if text := extractModeratableRealtimeText(direction, eventType, raw); text != "" && o.evaluateTextPolicy != nil {
		blocked, _ := o.evaluateTextPolicy(context.Background(), o.caller.TenantID, o.caller.APIKeyID, o.caller.EndUserID, text)
		if blocked && o.onViolation != nil {
			log.WithFields(log.Fields{
				"tenant_id":  o.caller.TenantID,
				"api_key_id": o.caller.APIKeyID,
				"event_type": eventType,
			}).Warn("codex live: terminating realtime session on word-policy violation")
			o.onViolation("content_policy_violation")
			return
		}
	}
}

func (o *realtimeEventObserver) recordResponseDone(raw []byte) {
	usageNode := gjson.GetBytes(raw, "response.usage")
	if !usageNode.Exists() {
		return
	}
	inputTokens := usageNode.Get("input_tokens").Int()
	outputTokens := usageNode.Get("output_tokens").Int()
	totalTokens := usageNode.Get("total_tokens").Int()
	if totalTokens <= 0 {
		totalTokens = inputTokens + outputTokens
	}
	cachedTokens := usageNode.Get("input_token_details.cached_tokens").Int()
	reasoningTokens := usageNode.Get("output_token_details.reasoning_tokens").Int()
	cacheReported := usageNode.Get("input_token_details.cached_tokens").Exists()

	respID := strings.TrimSpace(gjson.GetBytes(raw, "response.id").String())
	respModel := strings.TrimSpace(gjson.GetBytes(raw, "response.model").String())
	modelName := o.requestedModel
	if modelName == "" {
		modelName = o.upstreamModel
	}
	if modelName == "" {
		modelName = defaultLiveModel
	}
	idempotencyKey := ""
	if respID != "" {
		idempotencyKey = "realtime:" + respID
	}

	if o.recordTokens != nil && totalTokens > 0 {
		o.recordTokens(o.caller.APIKey, o.caller.EndUserID, totalTokens)
	}

	if o.usageManager != nil && (totalTokens > 0 || inputTokens > 0 || outputTokens > 0) {
		reqID := respID
		if reqID == "" {
			reqID = uuid.NewString()
		}
		o.usageManager.Publish(context.Background(), sdkusage.Record{
			Provider:              "codex",
			Model:                 modelName,
			UpstreamModel:         o.upstreamModel,
			UpstreamResponseModel: respModel,
			APIKey:                o.caller.APIKey,
			APIKeyID:              o.caller.APIKeyID,
			APIKeyName:            o.caller.APIKeyName,
			AuthID:                o.selectedAuthID,
			AuthIndex:             o.selectedAuthIndex,
			ChannelName:           o.selectedChannel,
			RequestedAt:           time.Now(),
			ResponseStatus:        200,
			Streaming:             true,
			APIIdentifier:         o.apiIdentifier,
			RequestID:             reqID,
			UserAgent:             o.caller.UserAgent,
			TrustedTenantID:       o.caller.TenantID,
			IdempotencyKey:        idempotencyKey,
			Detail: sdkusage.Detail{
				InputTokens:              inputTokens,
				OutputTokens:             outputTokens,
				ReasoningTokens:          reasoningTokens,
				CachedTokens:             cachedTokens,
				CacheReadTokens:          cachedTokens,
				CacheReadIncludedInInput: cachedTokens > 0,
				CacheReported:            cacheReported,
				TotalTokens:              totalTokens,
			},
		})
	}

	if o.caller.QuotaGate != nil {
		release, rejection := o.caller.QuotaGate()
		if release != nil {
			release()
		}
		if rejection != nil && o.onViolation != nil {
			log.WithFields(log.Fields{
				"tenant_id":  o.caller.TenantID,
				"api_key_id": o.caller.APIKeyID,
				"status":     rejection.StatusCode,
			}).Warn("codex live: terminating realtime session after quota exhaustion")
			o.onViolation("quota_exceeded")
		}
	}
}

func extractModeratableRealtimeText(direction, eventType string, raw []byte) string {
	switch direction {
	case "downToUp":
		switch eventType {
		case "session.update":
			return strings.TrimSpace(gjson.GetBytes(raw, "session.instructions").String())
		case "conversation.item.create":
			var parts []string
			gjson.GetBytes(raw, "item.content").ForEach(func(_, item gjson.Result) bool {
				if t := strings.TrimSpace(item.Get("text").String()); t != "" {
					parts = append(parts, t)
				}
				if tr := strings.TrimSpace(item.Get("transcript").String()); tr != "" {
					parts = append(parts, tr)
				}
				return true
			})
			return strings.Join(parts, "\n")
		}
	case "upToDown":
		switch eventType {
		case "conversation.item.input_audio_transcription.completed",
			"response.audio_transcript.done",
			"response.output_audio_transcript.done":
			return strings.TrimSpace(gjson.GetBytes(raw, "transcript").String())
		case "response.text.done", "response.output_text.done":
			return strings.TrimSpace(gjson.GetBytes(raw, "text").String())
		}
	}
	return ""
}
