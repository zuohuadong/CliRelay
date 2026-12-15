package usage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/resourcegrants"
	log "github.com/sirupsen/logrus"
)

// Provider kinds, named after the panel's provider tabs. The values appear in
// sharing URLs and grant keys, so they must never be renamed.
const (
	ProviderKindGemini       = "gemini"
	ProviderKindInteractions = "interactions"
	ProviderKindCodex        = "codex"
	ProviderKindXAI          = "xai"
	ProviderKindClaude       = "claude"
	ProviderKindBedrock      = "bedrock"
	ProviderKindOpenCodeGo   = "opencode-go"
	ProviderKindCline        = "cline"
	ProviderKindOllamaCloud  = "ollama-cloud"
	ProviderKindCommandCode  = "commandcode"
	ProviderKindZhipu        = "zhipu"
	ProviderKindDeepSeek     = "deepseek"
	ProviderKindMiniMax      = "minimax"
	ProviderKindTypeSafe     = "typesafe"
	ProviderKindVertex       = "vertex"
	ProviderKindOpenAICompat = "openai"
)

var providerKinds = []string{
	ProviderKindGemini,
	ProviderKindInteractions,
	ProviderKindCodex,
	ProviderKindXAI,
	ProviderKindClaude,
	ProviderKindBedrock,
	ProviderKindOpenCodeGo,
	ProviderKindCline,
	ProviderKindOllamaCloud,
	ProviderKindCommandCode,
	ProviderKindZhipu,
	ProviderKindDeepSeek,
	ProviderKindMiniMax,
	ProviderKindTypeSafe,
	ProviderKindVertex,
	ProviderKindOpenAICompat,
}

// ProviderResourceID is the grant key of a provider entry: its kind and its
// stable ID, joined with a colon.
func ProviderResourceID(kind, id string) string {
	return kind + ":" + id
}

// ParseProviderResourceID splits a provider grant key. ok is false when the
// key is malformed or names an unknown kind.
func ParseProviderResourceID(resourceID string) (kind, id string, ok bool) {
	kind, id, found := strings.Cut(resourceID, ":")
	if !found || id == "" || strings.Contains(id, ":") || !ValidProviderKind(kind) {
		return "", "", false
	}
	return kind, id, true
}

// ValidProviderKind reports whether kind names a shareable provider list.
func ValidProviderKind(kind string) bool {
	return slices.Contains(providerKinds, kind)
}

// ProviderResource names one provider entry the system tenant may share.
type ProviderResource struct {
	Kind string
	ID   string
	Name string
}

// ListProviderResources lists the provider entries of cfg that can be shared,
// in the order of their lists. Entries without a stable ID are skipped: a
// grant must survive a rename, so it cannot be keyed by name.
func ListProviderResources(cfg *config.Config) []ProviderResource {
	if cfg == nil {
		return nil
	}
	var out []ProviderResource
	appendKind := func(kind string, id, name string) {
		if id == "" {
			return
		}
		out = append(out, ProviderResource{Kind: kind, ID: id, Name: name})
	}
	for _, entry := range cfg.GeminiKey {
		appendKind(ProviderKindGemini, entry.ID, entry.Name)
	}
	for _, entry := range cfg.InteractionsKey {
		appendKind(ProviderKindInteractions, entry.ID, entry.Name)
	}
	for _, entry := range cfg.CodexKey {
		appendKind(ProviderKindCodex, entry.ID, entry.Name)
	}
	for _, entry := range cfg.XAIKey {
		appendKind(ProviderKindXAI, entry.ID, entry.Name)
	}
	for _, entry := range cfg.ClaudeKey {
		appendKind(ProviderKindClaude, entry.ID, entry.Name)
	}
	for _, entry := range cfg.BedrockKey {
		appendKind(ProviderKindBedrock, entry.ID, entry.Name)
	}
	for _, entry := range cfg.OpenCodeGoKey {
		appendKind(ProviderKindOpenCodeGo, entry.ID, entry.Name)
	}
	for _, entry := range cfg.ClineKey {
		appendKind(ProviderKindCline, entry.ID, entry.Name)
	}
	for _, entry := range cfg.OllamaCloudKey {
		appendKind(ProviderKindOllamaCloud, entry.ID, entry.Name)
	}
	for _, entry := range cfg.CommandCodeKey {
		appendKind(ProviderKindCommandCode, entry.ID, entry.Name)
	}
	for _, entry := range cfg.ZhipuKey {
		appendKind(ProviderKindZhipu, entry.ID, entry.Name)
	}
	for _, entry := range cfg.DeepSeekKey {
		appendKind(ProviderKindDeepSeek, entry.ID, entry.Name)
	}
	for _, entry := range cfg.MiniMaxKey {
		appendKind(ProviderKindMiniMax, entry.ID, entry.Name)
	}
	for _, entry := range cfg.TypeSafeKey {
		appendKind(ProviderKindTypeSafe, entry.ID, entry.Name)
	}
	for _, entry := range cfg.VertexCompatAPIKey {
		// A Vertex entry has no name; its prefix is the only label it carries.
		appendKind(ProviderKindVertex, entry.ID, entry.Prefix)
	}
	for _, entry := range cfg.OpenAICompatibility {
		appendKind(ProviderKindOpenAICompat, entry.ID, entry.Name)
	}
	return out
}

// SharedProviders holds the system tenant's provider entries a tenant was
// granted, by list.
type SharedProviders struct {
	Gemini              []config.GeminiKey
	Interactions        []config.GeminiKey
	Codex               []config.CodexKey
	XAI                 []config.XAIKey
	Claude              []config.ClaudeKey
	Bedrock             []config.BedrockKey
	OpenCodeGo          []config.OpenCodeGoKey
	Cline               []config.ClineKey
	OllamaCloud         []config.OllamaCloudKey
	CommandCode         []config.CommandCodeKey
	Zhipu               []config.ZhipuKey
	DeepSeek            []config.DeepSeekKey
	MiniMax             []config.MiniMaxKey
	TypeSafe            []config.TypeSafeKey
	OpenAICompatibility []config.OpenAICompatibility
	VertexCompat        []config.VertexCompatKey
}

// HasSharedProviders reports whether any provider entry is shared with any
// tenant. Callers use it to skip the tenant refresh nothing would change.
func HasSharedProviders() bool {
	if !ResourceGrantsAvailable() {
		return false
	}
	grants, err := ListResourceGrants(context.Background(), resourcegrants.KindProvider)
	if err != nil {
		log.WithError(err).Warn("usage: read shared provider grants")
		return false
	}
	return len(grants) > 0
}

// SharedProvidersForTenant returns the provider entries of system, the system
// tenant's configuration, that are shared with tenantID. The system tenant
// owns them and gets nothing. Every entry is a copy: a tenant's runtime config
// must not alias the live system configuration. A failed read is logged and
// yields nothing, like a failed read of shared proxies does.
func SharedProvidersForTenant(system *config.Config, tenantID string) SharedProviders {
	tenantID = normalizeTenantID(tenantID)
	if system == nil || tenantID == systemTenantID || !ResourceGrantsAvailable() {
		return SharedProviders{}
	}
	grants, err := ListResourceGrants(context.Background(), resourcegrants.KindProvider)
	if err != nil {
		log.WithError(err).Warn("usage: read shared provider grants")
		return SharedProviders{}
	}
	if len(grants) == 0 {
		return SharedProviders{}
	}
	granted := func(kind, id string) bool {
		return id != "" && resourcegrants.Allows(grants[ProviderResourceID(kind, id)], tenantID)
	}
	var shared SharedProviders
	for _, entry := range system.GeminiKey {
		if granted(ProviderKindGemini, entry.ID) {
			shared.Gemini = append(shared.Gemini, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.InteractionsKey {
		if granted(ProviderKindInteractions, entry.ID) {
			shared.Interactions = append(shared.Interactions, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.CodexKey {
		if granted(ProviderKindCodex, entry.ID) {
			shared.Codex = append(shared.Codex, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.XAIKey {
		if granted(ProviderKindXAI, entry.ID) {
			shared.XAI = append(shared.XAI, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.ClaudeKey {
		if granted(ProviderKindClaude, entry.ID) {
			shared.Claude = append(shared.Claude, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.BedrockKey {
		if granted(ProviderKindBedrock, entry.ID) {
			shared.Bedrock = append(shared.Bedrock, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.OpenCodeGoKey {
		if granted(ProviderKindOpenCodeGo, entry.ID) {
			shared.OpenCodeGo = append(shared.OpenCodeGo, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.ClineKey {
		if granted(ProviderKindCline, entry.ID) {
			shared.Cline = append(shared.Cline, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.OllamaCloudKey {
		if granted(ProviderKindOllamaCloud, entry.ID) {
			shared.OllamaCloud = append(shared.OllamaCloud, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.CommandCodeKey {
		if granted(ProviderKindCommandCode, entry.ID) {
			shared.CommandCode = append(shared.CommandCode, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.ZhipuKey {
		if granted(ProviderKindZhipu, entry.ID) {
			shared.Zhipu = append(shared.Zhipu, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.DeepSeekKey {
		if granted(ProviderKindDeepSeek, entry.ID) {
			shared.DeepSeek = append(shared.DeepSeek, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.MiniMaxKey {
		if granted(ProviderKindMiniMax, entry.ID) {
			shared.MiniMax = append(shared.MiniMax, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.TypeSafeKey {
		if granted(ProviderKindTypeSafe, entry.ID) {
			shared.TypeSafe = append(shared.TypeSafe, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.OpenAICompatibility {
		if granted(ProviderKindOpenAICompat, entry.ID) {
			shared.OpenAICompatibility = append(shared.OpenAICompatibility, cloneProviderEntry(entry))
		}
	}
	for _, entry := range system.VertexCompatAPIKey {
		if granted(ProviderKindVertex, entry.ID) {
			shared.VertexCompat = append(shared.VertexCompat, cloneProviderEntry(entry))
		}
	}
	return shared
}

// MergeSharedProviders appends to cfg the provider entries the system tenant
// shared with tenantID, taken from the system configuration in system. An
// entry the tenant owns under the same ID wins: its accounts keep using it.
// The entries are copies, so a later edit of the system configuration never
// changes a tenant's runtime snapshot underneath it.
func MergeSharedProviders(cfg, system *config.Config, tenantID string) {
	if cfg == nil {
		return
	}
	shared := SharedProvidersForTenant(system, tenantID)
	cfg.GeminiKey = mergeByStableID(cfg.GeminiKey, shared.Gemini, func(e config.GeminiKey) string { return e.ID })
	cfg.InteractionsKey = mergeByStableID(cfg.InteractionsKey, shared.Interactions, func(e config.GeminiKey) string { return e.ID })
	cfg.CodexKey = mergeByStableID(cfg.CodexKey, shared.Codex, func(e config.CodexKey) string { return e.ID })
	cfg.XAIKey = mergeByStableID(cfg.XAIKey, shared.XAI, func(e config.XAIKey) string { return e.ID })
	cfg.ClaudeKey = mergeByStableID(cfg.ClaudeKey, shared.Claude, func(e config.ClaudeKey) string { return e.ID })
	cfg.BedrockKey = mergeByStableID(cfg.BedrockKey, shared.Bedrock, func(e config.BedrockKey) string { return e.ID })
	cfg.OpenCodeGoKey = mergeByStableID(cfg.OpenCodeGoKey, shared.OpenCodeGo, func(e config.OpenCodeGoKey) string { return e.ID })
	cfg.ClineKey = mergeByStableID(cfg.ClineKey, shared.Cline, func(e config.ClineKey) string { return e.ID })
	cfg.OllamaCloudKey = mergeByStableID(cfg.OllamaCloudKey, shared.OllamaCloud, func(e config.OllamaCloudKey) string { return e.ID })
	cfg.CommandCodeKey = mergeByStableID(cfg.CommandCodeKey, shared.CommandCode, func(e config.CommandCodeKey) string { return e.ID })
	cfg.ZhipuKey = mergeByStableID(cfg.ZhipuKey, shared.Zhipu, func(e config.ZhipuKey) string { return e.ID })
	cfg.DeepSeekKey = mergeByStableID(cfg.DeepSeekKey, shared.DeepSeek, func(e config.DeepSeekKey) string { return e.ID })
	cfg.MiniMaxKey = mergeByStableID(cfg.MiniMaxKey, shared.MiniMax, func(e config.MiniMaxKey) string { return e.ID })
	cfg.TypeSafeKey = mergeByStableID(cfg.TypeSafeKey, shared.TypeSafe, func(e config.TypeSafeKey) string { return e.ID })
	cfg.OpenAICompatibility = mergeByStableID(cfg.OpenAICompatibility, shared.OpenAICompatibility, func(e config.OpenAICompatibility) string { return e.ID })
	cfg.VertexCompatAPIKey = mergeByStableID(cfg.VertexCompatAPIKey, shared.VertexCompat, func(e config.VertexCompatKey) string { return e.ID })
}

// mergeByStableID appends to own the shared entries whose ID own does not
// already hold. Shared entries without an ID are never granted, so none is
// expected here; one is skipped rather than keyed by its position.
func mergeByStableID[T any](own, shared []T, id func(T) string) []T {
	if len(shared) == 0 {
		return own
	}
	held := make(map[string]struct{}, len(own))
	for _, entry := range own {
		if entryID := id(entry); entryID != "" {
			held[entryID] = struct{}{}
		}
	}
	for _, entry := range shared {
		entryID := id(entry)
		if entryID == "" {
			continue
		}
		if _, ok := held[entryID]; ok {
			continue
		}
		own = append(own, entry)
	}
	return own
}

// cloneProviderEntry copies a provider entry through JSON, the encoding the
// runtime settings use, so a shared entry shares no slice or map with the
// system configuration. Every provider field is tagged for JSON, including
// auth-cookie, which is excluded from YAML only.
func cloneProviderEntry[T any](entry T) T {
	data, err := json.Marshal(entry)
	if err != nil {
		return entry
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		return entry
	}
	return out
}
