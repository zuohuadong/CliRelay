package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	internalserviceapp "github.com/router-for-me/CLIProxyAPI/v6/internal/app/service"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/modelcatalog"
	modelconfigsettings "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/modelconfig"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	internalrouting "github.com/router-for-me/CLIProxyAPI/v6/internal/routing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/claude"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// unifiedModelsHandler creates a unified handler for the /v1/models endpoint
// that routes to different handlers based on the User-Agent header.
// If User-Agent starts with "claude-cli", it routes to Claude handler,
// otherwise it routes to OpenAI handler.
// It also filters the returned models based on the API key's allowed-models restriction.
func (s *Server) unifiedModelsHandler(openaiHandler *openai.OpenAIAPIHandler, claudeHandler *claude.ClaudeCodeAPIHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		var allowedModels map[string]struct{}
		var allowedChannels map[string]struct{}
		var allowedChannelsRaw string
		var allowedChannelGroupsRaw string
		allowedChannelGroups := allowedChannelGroupsFromAccessMetadata(c)
		routeCtx := pathRouteContextFromGin(c)
		routeGroup := ""
		if routeCtx != nil {
			routeGroup = routeCtx.Group
		}
		if metadataVal, exists := c.Get("accessMetadata"); exists {
			if metadata, ok := metadataVal.(map[string]string); ok {
				allowedChannelsRaw = strings.TrimSpace(metadata["allowed-channels"])
				allowedChannelGroupsRaw = strings.TrimSpace(metadata["allowed-channel-groups"])
				if allowedStr, exists := metadata["allowed-models"]; exists && allowedStr != "" {
					allowedModels = make(map[string]struct{})
					for _, m := range strings.Split(allowedStr, ",") {
						trimmed := strings.TrimSpace(m)
						if trimmed != "" {
							allowedModels[trimmed] = struct{}{}
						}
					}
					if len(allowedModels) == 0 {
						allowedModels = nil
					}
				}
				if allowedStr := allowedChannelsRaw; allowedStr != "" {
					allowedChannels = make(map[string]struct{})
					for _, channel := range strings.Split(allowedStr, ",") {
						trimmed := strings.ToLower(strings.TrimSpace(channel))
						if trimmed != "" {
							allowedChannels[trimmed] = struct{}{}
						}
					}
					if len(allowedChannels) == 0 {
						allowedChannels = nil
					}
				}
			}
		}

		tenantID := requestTenantID(c)
		tenantScoped := tenantID != identity.SystemTenantID
		// The channel-group editor lists models so an operator can tick them into
		// AllowedModels. Filtering that list by AllowedModels makes a model that is
		// not yet allowed impossible to add — the list to edit it is gated on the
		// very setting being edited. Only the editor sets this flag; plaza and
		// catalog keep enforcement.
		ignoreGroupAllowedModels := queryFlagEnabled(c, "ignore_group_allowed_models", "ignore-group-allowed-models")
		// The pi CLIProxyAPI provider registers every id this endpoint returns into
		// pi's /model picker, so pi has to see the operator-curated catalog rather
		// than the raw static registry — otherwise the stale Claude snapshot ids the
		// management model plaza (and ccswitch) already hide reappear as usable pi
		// models. pi asks with client_version=pi, the documented contract for this
		// endpoint, and the catalog stays live: toggling a model in the panel changes
		// what the next pi refresh registers, with no rebuild and no id list to
		// maintain on the client.
		piCatalogRequested := piCatalogRequest(c)
		var portalVisibleModelIDs map[string]struct{}
		if (tenantScoped || piCatalogRequested) && s.handlers != nil {
			portalVisibleModelIDs = modelcatalog.NewForTenant(tenantID, s.cfg, s.handlers.AuthManager).
				PortalVisibleModelIDs(allowedChannelsRaw, allowedChannelGroupsRaw,
					modelcatalog.AvailabilityFilterOptions{IgnoreGroupAllowedModels: ignoreGroupAllowedModels})
		}
		scopedRoutingRestricted := !ignoreGroupAllowedModels &&
			s.hasScopedRoutingModelRestrictionForTenant(tenantID, routeGroup, allowedChannelGroups)
		// A tenant with an empty catalog sees an empty listing — that is what the
		// catalog means for a tenant, and what upstream has always done. The only
		// caller allowed to fall through an empty catalog is the system-tenant pi
		// request, where an unconfigured catalog means "nothing curated yet" rather
		// than "nothing allowed".
		piEmptyCatalogFallback := piCatalogRequested && !tenantScoped && len(portalVisibleModelIDs) == 0
		applyPortalFilter := portalVisibleModelIDs != nil && !piEmptyCatalogFallback
		needsScopeFilter := applyPortalFilter || tenantScoped || allowedModels != nil || allowedChannels != nil || allowedChannelGroups != nil || routeGroup != "" || scopedRoutingRestricted

		recorder := &responseRecorder{
			ResponseWriter: c.Writer,
			body:           &bytes.Buffer{},
		}
		c.Writer = recorder

		userAgent := c.GetHeader("User-Agent")
		if strings.HasPrefix(userAgent, "claude-cli") {
			claudeHandler.ClaudeModels(c)
		} else {
			openaiHandler.OpenAIModels(c)
		}

		var resp struct {
			Object string                   `json:"object"`
			Data   []map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal(recorder.body.Bytes(), &resp); err != nil {
			// Non-list payloads (e.g. Claude-native shape) pass through unchanged.
			recorder.ResponseWriter.WriteHeader(recorder.statusCode)
			_, _ = recorder.ResponseWriter.Write(recorder.body.Bytes())
			return
		}

		if needsScopeFilter {
			filtered := make([]map[string]interface{}, 0, len(resp.Data))
			for _, model := range resp.Data {
				if id, ok := model["id"].(string); ok {
					if applyPortalFilter {
						if _, visible := portalVisibleModelIDs[strings.ToLower(strings.TrimSpace(id))]; !visible {
							continue
						}
					}
					if allowedModels != nil {
						if !modelInSet(id, allowedModels) && !ccSwitchRequestModelAllowedForTarget(id, routeCtx, allowedModels) {
							continue
						}
					}
					if tenantScoped || allowedChannels != nil || allowedChannelGroups != nil || routeGroup != "" {
						if s.handlers == nil || s.handlers.AuthManager == nil || !s.handlers.AuthManager.CanServeModelWithScopesForTenantOpts(
							tenantID, id, allowedChannels, allowedChannelGroups, routeGroup,
							coreauth.ServeModelScopeOptions{IgnoreGroupAllowedModels: ignoreGroupAllowedModels},
						) {
							continue
						}
					}
					if scopedRoutingRestricted && !s.modelAllowedByScopedRoutingGroupsForTenant(tenantID, id, routeGroup, allowedChannelGroups) {
						continue
					}
					filtered = append(filtered, model)
				}
			}
			resp.Data = filtered
		}
		// Virtual models are listed by their own rules (listVirtualModels); the
		// channel-group editor only picks real models.
		if !ignoreGroupAllowedModels {
			resp.Data = appendVirtualModelEntries(resp.Data, s.listVirtualModels(virtualModelListing{
				scope: virtualModelScope{
					tenantID:      tenantID,
					routeGroup:    internalrouting.NormalizeGroupName(routeGroup),
					allowedGroups: allowedChannelGroups,
				},
				allowedModels:   allowedModels,
				allowedChannels: allowedChannels,
				claude:          strings.HasPrefix(userAgent, "claude-cli"),
			}))
		}
		if needsScopeFilter && routeCtx != nil && routeCtx.CcSwitch != nil {
			resp.Data = filterModelsForCcSwitchRoute(resp.Data, routeCtx)
		}

		// A discovery-driven provider (Codex) registers its account's live model
		// list; anything else the static catalog claims for that provider is a
		// model the account cannot actually call. Advertising it makes every
		// client picker offer a 400 waiting to happen. Opt-in: the historical
		// behaviour returns the registry as it is.
		// Only a client asking with an API key gets the filtered list. Management
		// and catalog queries (the panel's model plaza, the pi picker) must keep
		// seeing the whole registry: an operator has to be able to inspect and
		// enable a model the current account cannot call yet.
		if s.cfg != nil && s.cfg.ModelListing.FilterUnavailable {
			if _, usedAPIKey := c.Get("accessMetadata"); usedAPIKey {
				resp.Data = filterModelsNotInAccountCatalog(tenantID, resp.Data)
			}
		}

		// Models switched off in the catalog leave the listing for every caller,
		// not just the scoped ones — the scope filter above is conditional, and an
		// operator disabling a model means it is gone regardless of who asks.
		resp.Data = modelconfigsettings.FilterOutDisabled(tenantID, resp.Data)

		// Attach tenant catalog metadata so public clients (apikey-lookup plaza)
		// can show description + pricing without management credentials.
		enrichOpenAIModelsWithCatalog(tenantID, resp.Data)
		enrichOpenAIModelsWithStaticCapabilities(resp.Data)
		enrichPiOpenAIGrammarToolCapabilities(piCatalogRequested, resp.Data)

		filteredJSON, err := json.Marshal(resp)
		if err != nil {
			recorder.ResponseWriter.WriteHeader(http.StatusInternalServerError)
			return
		}

		recorder.ResponseWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
		recorder.ResponseWriter.Header().Set("Content-Length", fmt.Sprintf("%d", len(filteredJSON)))
		recorder.ResponseWriter.WriteHeader(http.StatusOK)
		_, _ = recorder.ResponseWriter.Write(filteredJSON)
	}
}

// piCatalogRequest reports whether the caller is the pi CLIProxyAPI provider, which
// builds its model picker from GET {root}/v1/models?client_version=pi.
func piCatalogRequest(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(c.Query("client_version")), "pi")
}

// enrichOpenAIModelsWithCatalog fills description/pricing/modalities from the
// tenant model catalog. Safe for missing rows — leaves the base model map alone.
func enrichOpenAIModelsWithCatalog(tenantID string, models []map[string]interface{}) {
	if len(models) == 0 {
		return
	}
	configRows := modelconfigsettings.ListAllConfigsForTenant(tenantID)
	configByID := make(map[string]usage.ModelConfigRow, len(configRows))
	for _, row := range configRows {
		configByID[strings.ToLower(strings.TrimSpace(row.ModelID))] = row
	}
	pricingRows := usage.GetAllModelPricingForTenant(tenantID)
	pricingByID := make(map[string]usage.ModelPricingRow, len(pricingRows))
	for modelID, row := range pricingRows {
		pricingByID[strings.ToLower(strings.TrimSpace(modelID))] = row
	}
	for _, model := range models {
		if model == nil {
			continue
		}
		id, _ := model["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if row, ok := configByID[strings.ToLower(id)]; ok {
			if ownedBy := strings.TrimSpace(row.OwnedBy); ownedBy != "" {
				if existing, _ := model["owned_by"].(string); strings.TrimSpace(existing) == "" {
					model["owned_by"] = ownedBy
				}
			}
			if desc := strings.TrimSpace(row.Description); desc != "" {
				model["description"] = desc
			}
			if displayName := strings.TrimSpace(row.DisplayName); displayName != "" {
				if existing, _ := model["display_name"].(string); strings.TrimSpace(existing) == "" {
					model["display_name"] = displayName
				}
			}
			if len(row.InputModalities) > 0 {
				model["input_modalities"] = append([]string(nil), row.InputModalities...)
			}
			if len(row.OutputModalities) > 0 {
				model["output_modalities"] = append([]string(nil), row.OutputModalities...)
			}
			supportsVision := false
			for _, modality := range row.InputModalities {
				if strings.EqualFold(strings.TrimSpace(modality), "image") {
					supportsVision = true
					break
				}
			}
			model["supports_vision"] = supportsVision
		}
		if pricing, ok := usage.ResolveModelPricingRow(id, configByID, pricingByID); ok {
			model["pricing"] = map[string]any{
				"mode":                          pricing.PricingMode,
				"input_price_per_million":       pricing.InputPricePerMillion,
				"output_price_per_million":      pricing.OutputPricePerMillion,
				"cached_price_per_million":      pricing.CachedPricePerMillion,
				"cache_read_price_per_million":  pricing.CacheReadPricePerMillion,
				"cache_write_price_per_million": pricing.CacheWritePricePerMillion,
				"price_per_call":                pricing.PricePerCall,
			}
		}
	}
}

// enrichOpenAIModelsWithStaticCapabilities publishes the capability metadata the
// static registry already knows about (context window, completion cap, reasoning
// efforts, modalities) on the OpenAI-compatible /v1/models payload.
//
// Clients that build their model catalog from this endpoint (Codex CLI, the pi
// CLIProxyAPI provider, ...) otherwise have to fall back to conservative
// defaults such as a 128k context window and no reasoning support.
// Existing keys are never overwritten, except that a provider-advertised
// context window is clamped to the static registry limit: a larger number is a
// request the upstream truncates, not a wider model.
func enrichOpenAIModelsWithStaticCapabilities(models []map[string]interface{}) {
	for _, model := range models {
		if model == nil {
			continue
		}
		id, _ := model["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		info := registry.LookupStaticModelInfo(id)
		if info == nil {
			if resolved := registry.LookupModelInfo(id); resolved != nil {
				info = resolved
			}
		}
		if info == nil {
			continue
		}

		contextWindow := info.ContextLength
		if contextWindow <= 0 {
			contextWindow = info.InputTokenLimit
		}
		if contextWindow > 0 {
			clampModelNumber(model, "context_window", contextWindow)
			clampModelNumber(model, "max_context_window", contextWindow)
		}

		maxCompletion := info.MaxCompletionTokens
		if maxCompletion <= 0 {
			maxCompletion = info.OutputTokenLimit
		}
		if maxCompletion > 0 {
			if _, exists := model["max_completion_tokens"]; !exists {
				model["max_completion_tokens"] = maxCompletion
			}
			if _, exists := model["max_output_tokens"]; !exists {
				model["max_output_tokens"] = maxCompletion
			}
		}

		if displayName := strings.TrimSpace(info.DisplayName); displayName != "" {
			if existing, _ := model["display_name"].(string); strings.TrimSpace(existing) == "" {
				model["display_name"] = displayName
			}
		}

		if levels := staticReasoningLevels(info); len(levels) > 0 {
			if _, exists := model["supported_reasoning_levels"]; !exists {
				model["supported_reasoning_levels"] = levels
			}
		}

		// Modalities are not synthesised here: the registry holds no modality data, so
		// this could only guess by provider family. enrichOpenAIModelsWithCatalog
		// publishes the real values from model_configs.
	}
}

// clampModelNumber keeps a provider-advertised capability from exceeding the
// static registry's limit. Missing or non-numeric values are replaced; a
// smaller value is kept because it is already within the upstream limit.
func clampModelNumber(model map[string]interface{}, key string, limit int) {
	if existing, ok := modelNumber(model[key]); !ok || existing > float64(limit) {
		model[key] = limit
	}
}

func modelNumber(value interface{}) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	default:
		return 0, false
	}
}

// staticReasoningLevels maps the registry thinking capability onto the discrete
// effort vocabulary that OpenAI-responses style clients expect.
func staticReasoningLevels(info *registry.ModelInfo) []string {
	if info == nil || info.Thinking == nil {
		return nil
	}
	thinking := info.Thinking
	// Checked before building the list so a lone "none" cannot be assembled and
	// then discarded with it.
	if len(thinking.Levels) == 0 && thinking.Max <= 0 && !thinking.DynamicAllowed {
		return nil
	}
	levels := make([]string, 0, 6)
	if thinking.ZeroAllowed {
		levels = append(levels, "none")
	}
	if len(thinking.Levels) > 0 {
		for _, level := range thinking.Levels {
			level = strings.ToLower(strings.TrimSpace(level))
			if level == "" || level == "none" {
				continue
			}
			levels = append(levels, level)
		}
		return levels
	}
	return append(levels, "low", "medium", "high")
}

func ccSwitchRequestModelAllowedForTarget(id string, route *internalrouting.PathRouteContext, allowedModels map[string]struct{}) bool {
	id = strings.TrimSpace(id)
	if id == "" || route == nil || route.CcSwitch == nil || len(allowedModels) == 0 {
		return false
	}
	for _, mapping := range route.CcSwitch.ModelMappings {
		target := strings.TrimSpace(mapping.TargetModel)
		request := strings.TrimSpace(mapping.RequestModel)
		if target == "" || request == "" || !strings.EqualFold(target, id) {
			continue
		}
		if modelInSet(request, allowedModels) {
			return true
		}
	}
	return false
}

// filterModelsForCcSwitchRoute shapes the listing of a CC Switch preset route.
// A preset's mappings rename models; they do not narrow the list. The route
// serves what its channel group serves, and the scope filter before this one
// already applied the group, so a model the upstream adds later is listed here
// as soon as the group admits it, the same way the request gate treats it.
func filterModelsForCcSwitchRoute(models []map[string]interface{}, route *internalrouting.PathRouteContext) []map[string]interface{} {
	if route == nil || route.CcSwitch == nil {
		return models
	}
	// OpenAI-protocol apps send the request names and the route rewrites them
	// (ccSwitchOpenAIModelMapping), so a mapped model is offered under those.
	// Other apps send real ids, which nothing rewrites, so they get the list as is.
	if usage.CcSwitchClientUsesOpenAIProtocol(route.CcSwitch.ClientType) {
		return renameMappedModelsForCcSwitchRoute(models, route.CcSwitch)
	}
	return models
}

func renameMappedModelsForCcSwitchRoute(models []map[string]interface{}, ccSwitch *internalrouting.CcSwitchRouteContext) []map[string]interface{} {
	targetToRequests := make(map[string][]string)
	requestNames := make(map[string]struct{})
	for _, mapping := range ccSwitch.ModelMappings {
		request := strings.TrimSpace(mapping.RequestModel)
		target := strings.TrimSpace(mapping.TargetModel)
		if request == "" || target == "" {
			continue
		}
		key := strings.ToLower(target)
		targetToRequests[key] = appendUniqueModel(targetToRequests[key], request)
		requestNames[strings.ToLower(request)] = struct{}{}
	}
	if len(targetToRequests) == 0 {
		return models
	}

	listed := make([]map[string]interface{}, 0, len(models))
	seen := make(map[string]struct{})
	for _, model := range models {
		id, ok := model["id"].(string)
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(id))
		if requests := targetToRequests[key]; len(requests) > 0 {
			for _, request := range requests {
				appendModelClone(&listed, seen, model, request)
			}
			continue
		}
		// A mapping sends this name to another model, so on this route the name
		// reaches the mapping's target; listing this model under it would lie.
		if _, shadowed := requestNames[key]; shadowed {
			continue
		}
		appendModelClone(&listed, seen, model, id)
	}
	return listed
}

func appendUniqueModel(models []string, model string) []string {
	for _, existing := range models {
		if strings.EqualFold(existing, model) {
			return models
		}
	}
	return append(models, model)
}

func appendModelClone(models *[]map[string]interface{}, seen map[string]struct{}, model map[string]interface{}, id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	key := strings.ToLower(id)
	if _, exists := seen[key]; exists {
		return
	}
	seen[key] = struct{}{}
	clone := make(map[string]interface{}, len(model))
	for k, v := range model {
		clone[k] = v
	}
	clone["id"] = id
	*models = append(*models, clone)
}

// responseRecorder captures the response body for post-processing.
type responseRecorder struct {
	gin.ResponseWriter
	body       *bytes.Buffer
	statusCode int
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	return r.body.Write(b)
}

func (r *responseRecorder) WriteHeader(code int) {
	r.statusCode = code
}

// queryFlagEnabled reads a boolean query flag under either naming convention.
func queryFlagEnabled(c *gin.Context, primary, fallback string) bool {
	raw := strings.TrimSpace(c.Query(primary))
	if raw == "" && fallback != "" {
		raw = strings.TrimSpace(c.Query(fallback))
	}
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// filterModelsNotInAccountCatalog removes models that a discovery-driven
// provider advertises statically but whose live upstream list does not contain.
//
// Codex answers model_not_in_accessible_catalog for a model its ChatGPT plan
// cannot use, yet the compiled-in catalog still registers ids such as
// gpt-5.1-codex. The account's own list (modeldiscovery) is the only evidence
// of what it may call, so where such a list exists it wins.
//
// Fails open in both directions: a provider with no stored list keeps its
// models, and ids registered by other providers are never touched.
func filterModelsNotInAccountCatalog(tenantID string, models []map[string]interface{}) []map[string]interface{} {
	reg := registry.GetGlobalRegistry()
	providers := internalserviceapp.ProviderDiscoveryRoutingProviders()
	if reg == nil || len(models) == 0 || len(providers) == 0 {
		return models
	}
	blocked := make(map[string]struct{})
	for _, provider := range providers {
		snapshot := internalserviceapp.ProviderDiscoverySnapshot(tenantID, provider)
		if len(snapshot) == 0 {
			continue
		}
		allowed := make(map[string]struct{}, len(snapshot))
		for _, info := range snapshot {
			if info == nil {
				continue
			}
			allowed[strings.ToLower(strings.TrimSpace(info.ID))] = struct{}{}
		}
		if len(allowed) == 0 {
			continue
		}
		for _, info := range reg.GetAvailableModelsByProvider(provider) {
			if info == nil {
				continue
			}
			id := strings.ToLower(strings.TrimSpace(info.ID))
			if id == "" {
				continue
			}
			if _, ok := allowed[id]; ok {
				continue
			}
			// A compatibility alias is registered under the name the client
			// sends and runs on another model (gpt-6-2-sol on gpt-6.2-sol). It is
			// callable whenever that model is in the account's catalog.
			if upstream := strings.ToLower(strings.TrimSpace(info.UpstreamModelID)); upstream != "" && upstream != id {
				if _, ok := allowed[upstream]; ok {
					continue
				}
			}
			blocked[id] = struct{}{}
		}
	}
	if len(blocked) == 0 {
		return models
	}
	kept := make([]map[string]interface{}, 0, len(models))
	for _, model := range models {
		id, _ := model["id"].(string)
		if _, drop := blocked[strings.ToLower(strings.TrimSpace(id))]; drop {
			continue
		}
		kept = append(kept, model)
	}
	return kept
}

func enrichPiOpenAIGrammarToolCapabilities(piCatalogRequested bool, models []map[string]interface{}) {
	for _, model := range models {
		if model == nil {
			continue
		}
		if !piCatalogRequested {
			delete(model, "supports_openai_grammar_tools")
			continue
		}
		id, _ := model["id"].(string)
		model["supports_openai_grammar_tools"] = modelSupportsNativeOpenAIGrammarTools(strings.TrimSpace(id), model)
	}
}

func modelSupportsNativeOpenAIGrammarTools(modelID string, entry map[string]interface{}) bool {
	if modelID == "" || registry.IsImageGenerationModel(modelID) {
		return false
	}
	lowerID := strings.ToLower(modelID)
	for _, marker := range []string{"image", "audio", "realtime", "tts", "transcribe", "whisper", "embedding"} {
		if strings.Contains(lowerID, marker) {
			return false
		}
	}
	if inMods, ok := entry["input_modalities"].([]string); ok && len(inMods) > 0 && !modalitiesIncludeText(inMods) {
		return false
	}
	if outMods, ok := entry["output_modalities"].([]string); ok && len(outMods) > 0 && !modalitiesIncludeText(outMods) {
		return false
	}
	reg := registry.GetGlobalRegistry()
	if reg != nil {
		if providers := reg.GetModelProviders(modelID); len(providers) > 0 {
			for _, p := range providers {
				if !strings.EqualFold(strings.TrimSpace(p), "codex") {
					return false
				}
			}
			return true
		}
	}
	ownedBy, _ := entry["owned_by"].(string)
	typ, _ := entry["type"].(string)
	return strings.EqualFold(strings.TrimSpace(ownedBy), "codex") || strings.EqualFold(strings.TrimSpace(typ), "codex")
}

func modalitiesIncludeText(modalities []string) bool {
	for _, m := range modalities {
		if strings.EqualFold(strings.TrimSpace(m), "text") {
			return true
		}
	}
	return false
}
