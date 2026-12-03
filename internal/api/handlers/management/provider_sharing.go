package management

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	serviceapp "github.com/router-for-me/CLIProxyAPI/v6/internal/app/service"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/resourcegrants"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// Sharing of the system tenant's provider key entries. The grant model is
// the one of proxies and credentials (sqlstore/resourcegrants); the runtime
// side merges the granted entries into a tenant's runtime config
// (usage.MergeSharedProviders). A shared entry is a grant, never a copy: the
// platform rotates the key once and every tenant follows.

// sharedProviderResource is one provider entry of the system tenant as the
// platform sees it: what it is, and who may use it.
type sharedProviderResource struct {
	ResourceID string           `json:"resource_id"`
	Kind       string           `json:"kind"`
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Sharing    *resourceSharing `json:"sharing"`
}

// providerSecretFields are the JSON fields of a provider entry that carry a
// credential. They are replaced wherever they appear, nested included, so
// a key entry of an OpenAI-compatible provider is covered like a top-level one.
var providerSecretFields = map[string]struct{}{
	"api-key":           {},
	"api_key":           {},
	"access-key-id":     {},
	"secret-access-key": {},
	"session-token":     {},
	"auth-cookie":       {},
}

// providerDroppedFields are removed from a shared entry altogether: extra
// headers can carry credentials of their own (Authorization, x-api-key) and
// are the platform's business, not something a grantee needs to see.
var providerDroppedFields = map[string]struct{}{
	"headers": {},
}

// providerURLFields are reduced to scheme and host, so a grantee can tell
// endpoints apart without learning the platform's path or query.
var providerURLFields = map[string]struct{}{
	"base-url":  {},
	"proxy-url": {},
}

// sharedProviderEntries is the body of GET /providers/shared. The system
// tenant gets resources, every entry with its grants; a grantee gets shared,
// the entries it was granted with every credential redacted. Both get the
// sharing capability so the panel knows whether the caller may change grants.
type sharedProviderEntries struct {
	Sharing   sharingCapability           `json:"sharing"`
	Resources []sharedProviderResource    `json:"resources,omitempty"`
	Shared    map[string][]map[string]any `json:"shared,omitempty"`
}

// GetSharedProviders lists the provider entries the platform shares: for the
// system tenant every entry with its grants, for any other tenant the entries
// it was granted, redacted. The tenant's own entries stay on their list
// endpoints; this view only ever adds the shared ones.
func (h *Handler) GetSharedProviders(c *gin.Context) {
	tenantID := effectiveTenantID(c)
	body := sharedProviderEntries{Sharing: sharingCapabilityFor(c)}
	if !usage.ResourceGrantsAvailable() {
		c.JSON(http.StatusOK, body)
		return
	}
	ctx := sharingContext(c)
	if tenantID == identity.SystemTenantID {
		grants, err := usage.ListResourceGrants(ctx, resourcegrants.KindProvider)
		if err != nil {
			writeInternalError(c, "读取提供商共享授权列表", err)
			return
		}
		body.Resources = make([]sharedProviderResource, 0)
		for _, resource := range usage.ListProviderResources(h.freshConfig(identity.SystemTenantID)) {
			body.Resources = append(body.Resources, sharedProviderResource{
				ResourceID: usage.ProviderResourceID(resource.Kind, resource.ID),
				Kind:       resource.Kind,
				ID:         resource.ID,
				Name:       resource.Name,
				Sharing:    sharingFromGrantees(grants[usage.ProviderResourceID(resource.Kind, resource.ID)]),
			})
		}
		c.JSON(http.StatusOK, body)
		return
	}
	shared := usage.SharedProvidersForTenant(h.freshConfig(identity.SystemTenantID), tenantID)
	body.Shared = map[string][]map[string]any{
		usage.ProviderKindGemini:       redactProviderEntries(shared.Gemini),
		usage.ProviderKindCodex:        redactProviderEntries(shared.Codex),
		usage.ProviderKindClaude:       redactProviderEntries(shared.Claude),
		usage.ProviderKindBedrock:      redactProviderEntries(shared.Bedrock),
		usage.ProviderKindOpenCodeGo:   redactProviderEntries(shared.OpenCodeGo),
		usage.ProviderKindCline:        redactProviderEntries(shared.Cline),
		usage.ProviderKindOllamaCloud:  redactProviderEntries(shared.OllamaCloud),
		usage.ProviderKindCommandCode:  redactProviderEntries(shared.CommandCode),
		usage.ProviderKindOpenAICompat: redactProviderEntries(shared.OpenAICompatibility),
		usage.ProviderKindVertex:       redactProviderEntries(shared.VertexCompat),
	}
	c.JSON(http.StatusOK, body)
}

// PutProviderSharing sets which tenants may use one of the system tenant's
// provider entries: {"all": true} for every tenant, {"tenant_ids": [...]} for
// some, neither to stop sharing it.
func (h *Handler) PutProviderSharing(c *gin.Context) {
	if !requireSharingManager(c) {
		return
	}
	kind, id := c.Param("kind"), c.Param("id")
	if !usage.ValidProviderKind(kind) {
		writeInvalidFieldError(c, "kind", "unknown provider kind: "+kind)
		return
	}
	if !providerResourceExists(h.freshConfig(identity.SystemTenantID), kind, id) {
		writeNotFoundError(c, "提供商条目", id)
		return
	}
	var req sharingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	grantees, err := resolveGrantees(sharingContext(c), req)
	if err != nil {
		writeInvalidFieldError(c, "tenant_ids", err.Error())
		return
	}
	if _, err := usage.ReplaceResourceGrants(sharingContext(c), resourcegrants.KindProvider,
		[]string{usage.ProviderResourceID(kind, id)}, grantees); err != nil {
		writeInternalError(c, "保存提供商共享配置", err)
		return
	}
	// A revocation must reach the tenants too, so this is not gated on any
	// grant remaining.
	h.refreshSharedProviders()
	c.JSON(http.StatusOK, gin.H{"status": "ok", "sharing": sharingFromGrantees(grantees)})
}

func providerResourceExists(cfg *config.Config, kind, id string) bool {
	return slices.ContainsFunc(usage.ListProviderResources(cfg), func(resource usage.ProviderResource) bool {
		return resource.Kind == kind && resource.ID == id
	})
}

func redactProviderEntries[T any](entries []T) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, redactProviderEntry(entry))
	}
	return out
}

// redactProviderEntry renders a shared entry as a grantee sees it: the
// entry's own JSON shape with credentials replaced and headers dropped, plus
// shared so the panel can tell it from a tenant-owned entry.
func redactProviderEntry(entry any) map[string]any {
	data, err := json.Marshal(entry)
	if err != nil {
		return map[string]any{"shared": true}
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return map[string]any{"shared": true}
	}
	redactProviderValue(doc)
	doc["shared"] = true
	return doc
}

func redactProviderValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if _, drop := providerDroppedFields[key]; drop {
				delete(typed, key)
				continue
			}
			if _, secret := providerSecretFields[key]; secret {
				if text, ok := child.(string); !ok || text != "" {
					typed[key] = "****"
				}
				continue
			}
			if _, urlField := providerURLFields[key]; urlField {
				if text, ok := child.(string); ok {
					typed[key] = maskBaseURL(text)
				}
				continue
			}
			typed[key] = redactProviderValue(child)
		}
		return typed
	case []any:
		for i, child := range typed {
			typed[i] = redactProviderValue(child)
		}
		return typed
	default:
		return value
	}
}

// refreshSharedProviders re-applies the provider grants on this node right
// away: the tenants' config-derived credentials are re-synced in place.
func (h *Handler) refreshSharedProviders() {
	if h == nil || h.authManager == nil {
		return
	}
	h.mu.Lock()
	base := h.cfg
	h.mu.Unlock()
	serviceapp.RefreshSharedProviders(base, h.authManager)
}

// dropRemovedProviderGrants revokes the grants of the provider entries the
// system tenant just deleted, so a grant never outlives its entry: an entry
// created later under the same ID would otherwise be shared without anybody
// deciding so. It reports whether it revoked any, in which case it already
// refreshed the tenants.
func (h *Handler) dropRemovedProviderGrants(c *gin.Context, cfg *config.Config) bool {
	if !usage.ResourceGrantsAvailable() {
		return false
	}
	grants, err := usage.ListResourceGrants(sharingContext(c), resourcegrants.KindProvider)
	if err != nil || len(grants) == 0 {
		return false
	}
	live := make(map[string]struct{})
	for _, resource := range usage.ListProviderResources(cfg) {
		live[usage.ProviderResourceID(resource.Kind, resource.ID)] = struct{}{}
	}
	var stale []string
	for resourceID := range grants {
		if _, ok := live[resourceID]; !ok {
			stale = append(stale, resourceID)
		}
	}
	if len(stale) == 0 {
		return false
	}
	slices.Sort(stale)
	// The save already went through; a stale grant is inert (nothing in the
	// config matches it), so a failed revocation is logged, not reported as
	// a failed save. The next save retries it.
	if _, err := usage.ReplaceResourceGrants(sharingContext(c), resourcegrants.KindProvider, stale, nil); err != nil {
		log.WithError(err).Warn("provider sharing: revoke grants of removed entries")
		return false
	}
	h.refreshSharedProviders()
	return true
}
