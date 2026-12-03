package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/resourcegrants"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

const (
	sharedGeminiID  = "a0000000-0000-4000-8000-000000000001"
	privateGeminiID = "a0000000-0000-4000-8000-000000000002"
	sharedCompatID  = "c0000000-0000-4000-8000-000000000001"
	sharedBedrockID = "e0000000-0000-4000-8000-000000000001"
	sharedClineID   = "f0000000-0000-4000-8000-000000000001"
)

func seedSharedProviders(t *testing.T) {
	t.Helper()
	store := func(key string, value any) {
		t.Helper()
		if err := usage.UpsertRuntimeSettingForTenant(identity.SystemTenantID, key, value); err != nil {
			t.Fatalf("store %s: %v", key, err)
		}
	}
	store(usage.RuntimeSettingGeminiKeys, []config.GeminiKey{
		{
			ID:      sharedGeminiID,
			APIKey:  "platform-gemini-secret",
			Name:    "Platform Gemini",
			BaseURL: "https://gemini.example/v1?key=query-secret",
			Headers: map[string]string{"Authorization": "Bearer header-secret"},
		},
		{ID: privateGeminiID, APIKey: "private-gemini-secret", Name: "Private"},
	})
	store(usage.RuntimeSettingOpenAICompatibility, []config.OpenAICompatibility{{
		ID:      sharedCompatID,
		Name:    "Compat",
		BaseURL: "https://compat.example/v1",
		APIKeyEntries: []config.OpenAICompatibilityAPIKey{
			{ID: "c0000000-0000-4000-8000-000000000002", APIKey: "compat-secret", ProxyURL: "http://user:pass@proxy.internal:8080"},
		},
	}})
	store(usage.RuntimeSettingBedrockKeys, []config.BedrockKey{{
		ID:              sharedBedrockID,
		AccessKeyID:     "AKIASECRET",
		SecretAccessKey: "bedrock-secret",
		SessionToken:    "session-secret",
	}})
	store(usage.RuntimeSettingClineKeys, []config.ClineKey{{
		ID:         sharedClineID,
		APIKey:     "cline-secret",
		AuthCookie: "cookie-secret",
	}})
	// Tenant A has its own Gemini entry under the shared one's ID.
	if err := usage.UpsertRuntimeSettingForTenant(sharingTenantA, usage.RuntimeSettingGeminiKeys, []config.GeminiKey{
		{ID: sharedGeminiID, APIKey: "tenant-gemini-secret", Name: "A's Gemini"},
	}); err != nil {
		t.Fatal(err)
	}
}

func shareProvider(t *testing.T, h *Handler, caller sharingCaller, kind, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	return serveSharing(t, caller, http.MethodPut, "/providers/"+kind+"/"+id+"/sharing", body,
		gin.Params{{Key: "kind", Value: kind}, {Key: "id", Value: id}}, h.PutProviderSharing)
}

func TestProviderSharingIsReservedForPlatformAdminsInTheSystemTenant(t *testing.T) {
	h := setupSharingTest(t)
	seedSharedProviders(t)

	for _, caller := range []sharingCaller{
		{tenantID: identity.SystemTenantID},
		{tenantID: sharingTenantA, platformAdmin: true},
		tenantAAdmin,
	} {
		if w := shareProvider(t, h, caller, usage.ProviderKindGemini, sharedGeminiID, `{"all":true}`); w.Code != http.StatusForbidden {
			t.Fatalf("caller %+v: status = %d, body = %s", caller, w.Code, w.Body.String())
		}
	}
	if grants, _ := usage.ListResourceGrants(context.Background(), resourcegrants.KindProvider); len(grants) != 0 {
		t.Fatalf("a refused request still wrote grants: %v", grants)
	}
}

func TestProviderSharingValidatesKindEntryAndTenants(t *testing.T) {
	h := setupSharingTest(t)
	seedSharedProviders(t)

	if w := shareProvider(t, h, platformAdmin, "ampcode", sharedGeminiID, `{"all":true}`); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown kind: status = %d, body = %s", w.Code, w.Body.String())
	}
	if w := shareProvider(t, h, platformAdmin, usage.ProviderKindCodex, sharedGeminiID, `{"all":true}`); w.Code != http.StatusNotFound {
		t.Fatalf("a Gemini ID under the codex kind: status = %d, body = %s", w.Code, w.Body.String())
	}
	if w := shareProvider(t, h, platformAdmin, usage.ProviderKindGemini, "00000000-0000-4000-8000-000000000000", `{"all":true}`); w.Code != http.StatusNotFound {
		t.Fatalf("unknown entry: status = %d, body = %s", w.Code, w.Body.String())
	}
	for _, body := range []string{
		`{"tenant_ids":["33333333-3333-3333-3333-333333333333"]}`,
		`{"tenant_ids":["` + identity.SystemTenantID + `"]}`,
	} {
		if w := shareProvider(t, h, platformAdmin, usage.ProviderKindGemini, sharedGeminiID, body); w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, body = %s", body, w.Code, w.Body.String())
		}
	}
	if grants, _ := usage.ListResourceGrants(context.Background(), resourcegrants.KindProvider); len(grants) != 0 {
		t.Fatalf("a refused request still wrote grants: %v", grants)
	}
}

func TestSharedProvidersAreRedactedForGranteesAndAnnotatedForThePlatform(t *testing.T) {
	h := setupSharingTest(t)
	seedSharedProviders(t)

	for kind, id := range map[string]string{
		usage.ProviderKindGemini:       sharedGeminiID,
		usage.ProviderKindOpenAICompat: sharedCompatID,
		usage.ProviderKindBedrock:      sharedBedrockID,
		usage.ProviderKindCline:        sharedClineID,
	} {
		w := shareProvider(t, h, platformAdmin, kind, id, `{"tenant_ids":["`+sharingTenantA+`"]}`)
		if w.Code != http.StatusOK {
			t.Fatalf("share %s: status = %d, body = %s", kind, w.Code, w.Body.String())
		}
		var resp struct {
			Sharing *resourceSharing `json:"sharing"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Sharing == nil || len(resp.Sharing.TenantIDs) != 1 || resp.Sharing.TenantIDs[0] != sharingTenantA {
			t.Fatalf("share %s response = %s", kind, w.Body.String())
		}
	}

	// Tenant A sees exactly what it was granted, with every credential
	// replaced and the platform's headers gone.
	w := serveSharing(t, tenantAAdmin, http.MethodGet, "/providers/shared", "", nil, h.GetSharedProviders)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant A GET: %d %s", w.Code, w.Body.String())
	}
	for _, secret := range []string{
		"platform-gemini-secret", "private-gemini-secret", "Bearer header-secret", "query-secret",
		"compat-secret", "user:pass", "AKIASECRET", "bedrock-secret", "session-secret", "cline-secret", "cookie-secret",
	} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("a grantee saw %q: %s", secret, w.Body.String())
		}
	}
	if strings.Contains(w.Body.String(), privateGeminiID) {
		t.Fatalf("a grantee was shown an entry it was not granted: %s", w.Body.String())
	}
	var tenantView struct {
		Sharing sharingCapability           `json:"sharing"`
		Shared  map[string][]map[string]any `json:"shared"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tenantView); err != nil {
		t.Fatal(err)
	}
	if !tenantView.Sharing.Supported || tenantView.Sharing.Manageable {
		t.Fatalf("tenant capability = %+v", tenantView.Sharing)
	}
	if got := tenantView.Shared[usage.ProviderKindGemini]; len(got) != 1 || got[0]["id"] != sharedGeminiID ||
		got[0]["shared"] != true || got[0]["name"] != "Platform Gemini" || got[0]["api-key"] != "****" ||
		got[0]["base-url"] != "https://gemini.example/***" {
		t.Fatalf("tenant A shared gemini = %v", got)
	}
	if _, leaked := tenantView.Shared[usage.ProviderKindGemini][0]["headers"]; leaked {
		t.Fatalf("shared gemini carries the platform's headers: %v", tenantView.Shared[usage.ProviderKindGemini][0])
	}
	compat := tenantView.Shared[usage.ProviderKindOpenAICompat]
	if len(compat) != 1 {
		t.Fatalf("tenant A shared compat = %v", compat)
	}
	compatKey := compat[0]["api-key-entries"].([]any)[0].(map[string]any)
	if compatKey["api-key"] != "****" || compatKey["proxy-url"] != "http://proxy.internal:8080/***" {
		t.Fatalf("tenant A shared compat key = %v", compatKey)
	}
	bedrock := tenantView.Shared[usage.ProviderKindBedrock]
	if len(bedrock) != 1 || bedrock[0]["access-key-id"] != "****" || bedrock[0]["secret-access-key"] != "****" || bedrock[0]["session-token"] != "****" {
		t.Fatalf("tenant A shared bedrock = %v", bedrock)
	}
	cline := tenantView.Shared[usage.ProviderKindCline]
	if len(cline) != 1 || cline[0]["auth-cookie"] != "****" {
		t.Fatalf("tenant A shared cline = %v", cline)
	}
	for _, kind := range []string{usage.ProviderKindCodex, usage.ProviderKindClaude, usage.ProviderKindOllamaCloud} {
		if got := tenantView.Shared[kind]; len(got) != 0 {
			t.Fatalf("tenant A shared %s = %v, want none", kind, got)
		}
	}

	// Tenant B was granted nothing.
	w = serveSharing(t, tenantBAdmin, http.MethodGet, "/providers/shared", "", nil, h.GetSharedProviders)
	var tenantBView struct {
		Shared map[string][]map[string]any `json:"shared"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tenantBView); err != nil {
		t.Fatal(err)
	}
	for kind, entries := range tenantBView.Shared {
		if len(entries) != 0 {
			t.Fatalf("tenant B shared %s = %v, want none", kind, entries)
		}
	}

	// The platform sees every entry with its grants; the private one has none.
	w = serveSharing(t, platformAdmin, http.MethodGet, "/providers/shared", "", nil, h.GetSharedProviders)
	var platformView struct {
		Sharing   sharingCapability        `json:"sharing"`
		Resources []sharedProviderResource `json:"resources"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &platformView); err != nil {
		t.Fatal(err)
	}
	if !platformView.Sharing.Manageable {
		t.Fatalf("platform capability = %+v", platformView.Sharing)
	}
	if strings.Contains(w.Body.String(), "platform-gemini-secret") {
		t.Fatalf("the sharing view need not carry keys, and did: %s", w.Body.String())
	}
	byResource := map[string]sharedProviderResource{}
	for _, resource := range platformView.Resources {
		byResource[resource.ResourceID] = resource
	}
	if r := byResource["gemini:"+sharedGeminiID]; r.Sharing == nil || len(r.Sharing.TenantIDs) != 1 || r.Name != "Platform Gemini" {
		t.Fatalf("shared gemini resource = %+v", r)
	}
	if r := byResource["gemini:"+privateGeminiID]; r.Sharing != nil {
		t.Fatalf("unshared entry shows sharing: %+v", r)
	}
	for _, resourceID := range []string{
		"openai:" + sharedCompatID, "bedrock:" + sharedBedrockID, "cline:" + sharedClineID,
	} {
		if r := byResource[resourceID]; r.Sharing == nil {
			t.Fatalf("%s has no sharing in the platform view: %+v", resourceID, r)
		}
	}
}

func TestGrantedProvidersReachTheTenantRuntimeWithEveryField(t *testing.T) {
	h := setupSharingTest(t)
	seedSharedProviders(t)
	if w := shareProvider(t, h, platformAdmin, usage.ProviderKindGemini, sharedGeminiID, `{"all":true}`); w.Code != http.StatusOK {
		t.Fatalf("share gemini: %d %s", w.Code, w.Body.String())
	}
	if w := shareProvider(t, h, platformAdmin, usage.ProviderKindCline, sharedClineID, `{"tenant_ids":["`+sharingTenantB+`"]}`); w.Code != http.StatusOK {
		t.Fatalf("share cline: %d %s", w.Code, w.Body.String())
	}
	system := usage.FreshRuntimeConfig(&config.Config{}, identity.SystemTenantID)

	// Tenant A's own entry under the shared ID wins, and it is not duplicated.
	a := usage.BuildTenantRuntimeConfig(system, sharingTenantA)
	if len(a.GeminiKey) != 1 || a.GeminiKey[0].APIKey != "tenant-gemini-secret" {
		t.Fatalf("tenant A gemini = %+v, want only its own entry", a.GeminiKey)
	}
	if len(a.ClineKey) != 0 {
		t.Fatalf("tenant A got cline it was not granted: %+v", a.ClineKey)
	}

	b := usage.BuildTenantRuntimeConfig(system, sharingTenantB)
	if len(b.GeminiKey) != 1 || b.GeminiKey[0].APIKey != "platform-gemini-secret" || b.GeminiKey[0].BaseURL != "https://gemini.example/v1?key=query-secret" {
		t.Fatalf("tenant B gemini = %+v, want the shared entry whole", b.GeminiKey)
	}
	if len(b.ClineKey) != 1 || b.ClineKey[0].AuthCookie != "cookie-secret" {
		t.Fatalf("tenant B cline = %+v, want the shared entry with its auth cookie", b.ClineKey)
	}
}

func TestProviderSharingDropsGrantsOfRemovedEntries(t *testing.T) {
	h := setupSharingTest(t)
	seedSharedProviders(t)
	if w := shareProvider(t, h, platformAdmin, usage.ProviderKindGemini, sharedGeminiID, `{"all":true}`); w.Code != http.StatusOK {
		t.Fatalf("share gemini: %d %s", w.Code, w.Body.String())
	}
	if w := shareProvider(t, h, platformAdmin, usage.ProviderKindCline, sharedClineID, `{"all":true}`); w.Code != http.StatusOK {
		t.Fatalf("share cline: %d %s", w.Code, w.Body.String())
	}

	// A save that still holds both entries revokes nothing.
	var revoked bool
	serveSharing(t, platformAdmin, http.MethodGet, "/", "", nil, func(c *gin.Context) {
		revoked = h.dropRemovedProviderGrants(c, usage.FreshRuntimeConfig(&config.Config{}, identity.SystemTenantID))
	})
	if revoked {
		t.Fatal("dropping grants reported a change although every entry is still there")
	}
	if grants, _ := usage.ListResourceGrants(context.Background(), resourcegrants.KindProvider); len(grants) != 2 {
		t.Fatalf("grants = %v, want both kept", grants)
	}

	// The next save without the Gemini entry revokes its grant only.
	withoutGemini := usage.FreshRuntimeConfig(&config.Config{}, identity.SystemTenantID)
	withoutGemini.GeminiKey = nil
	serveSharing(t, platformAdmin, http.MethodGet, "/", "", nil, func(c *gin.Context) {
		revoked = h.dropRemovedProviderGrants(c, withoutGemini)
	})
	if !revoked {
		t.Fatal("dropping grants reported no change although the Gemini entry is gone")
	}
	grants, _ := usage.ListResourceGrants(context.Background(), resourcegrants.KindProvider)
	if _, kept := grants["cline:"+sharedClineID]; !kept {
		t.Fatalf("the cline grant was dropped with the gemini one: %v", grants)
	}
	if _, stale := grants["gemini:"+sharedGeminiID]; stale {
		t.Fatalf("the grant outlived its entry: %v", grants)
	}
}
