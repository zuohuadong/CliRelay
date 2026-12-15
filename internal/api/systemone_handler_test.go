package api

import (
	"bytes"
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	proxyconfig "github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

type stubSystemOneExecutor struct {
	inner     *executor.TypeSafeExecutor
	transport http.RoundTripper
}

func (s *stubSystemOneExecutor) Identifier() string { return "typesafe" }
func (s *stubSystemOneExecutor) PrepareRequest(req *http.Request, auth *coreauth.Auth) error {
	return s.inner.PrepareRequest(req, auth)
}
func (s *stubSystemOneExecutor) HttpRequest(ctx context.Context, auth *coreauth.Auth, req *http.Request) (*http.Response, error) {
	return s.inner.HttpRequest(coreexecutor.WithRoundTripper(ctx, s.transport), auth, req)
}
func (s *stubSystemOneExecutor) Refresh(ctx context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return s.inner.Refresh(ctx, auth)
}
func (s *stubSystemOneExecutor) CountTokens(ctx context.Context, auth *coreauth.Auth, req coreexecutor.Request, opts coreexecutor.Options) (coreexecutor.Response, error) {
	return s.inner.CountTokens(ctx, auth, req, opts)
}
func (s *stubSystemOneExecutor) ExecuteStream(ctx context.Context, auth *coreauth.Auth, req coreexecutor.Request, opts coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	return s.inner.ExecuteStream(ctx, auth, req, opts)
}
func (s *stubSystemOneExecutor) Execute(ctx context.Context, auth *coreauth.Auth, req coreexecutor.Request, opts coreexecutor.Options) (coreexecutor.Response, error) {
	return s.inner.Execute(coreexecutor.WithRoundTripper(ctx, s.transport), auth, req, opts)
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPublicSystemOneRoutesGroupRoutingAndBuiltInPricing(t *testing.T) {
	// Verify built-in fallback pricing for jev-latest ($0.042 / 1M input tokens, $0 output)
	cost := usage.CalculateCostV2("jev-latest", usage.TokenStats{
		InputTokens:  1_000_000,
		OutputTokens: 500_000,
	})
	if math.Abs(cost-0.042) > 1e-9 {
		t.Fatalf("CalculateCostV2(jev-latest, 1M in, 500k out) = %v, want 0.042", cost)
	}

	srv := newRouteTestServer(t, func(cfg *proxyconfig.Config) {
		cfg.Routing = proxyconfig.RoutingConfig{
			Strategy:            "fill-first",
			IncludeDefaultGroup: true,
			ChannelGroups: []proxyconfig.RoutingChannelGroup{
				{
					Name:  "ts-group",
					Match: proxyconfig.ChannelGroupMatch{Channels: []string{"TypeSafe Primary", "TypeSafe Backup"}},
				},
			},
			PathRoutes: []proxyconfig.RoutingPathRoute{
				{Path: "/ts", Group: "ts-group", StripPrefix: true},
			},
		}
		cfg.TypeSafeKey = []proxyconfig.TypeSafeKey{
			{ID: "ts-1", APIKey: "ts-secret-1", Name: "TypeSafe Primary"},
			{ID: "ts-2", APIKey: "ts-secret-2", Name: "TypeSafe Backup"},
		}
	})

	var upstreamCalls atomic.Int32
	var seenModel string
	transport := rtFunc(func(r *http.Request) (*http.Response, error) {
		n := upstreamCalls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		seenModel = gjson.GetBytes(raw, "model").String()
		if strings.Contains(string(raw), `"trigger_401"`) && n == 1 {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":"invalid token"}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"answers":{"q1":"yes"},"usage":{"input_tokens":500,"output_tokens":0}}`)),
		}, nil
	})

	srv.handlers.AuthManager.SetConfig(srv.cfg)
	srv.handlers.AuthManager.RegisterExecutor(&stubSystemOneExecutor{
		inner:     executor.NewTypeSafeExecutor(srv.cfg),
		transport: transport,
	})
	for _, item := range []struct{ id, label, key string }{
		{"ts-auth-a", "TypeSafe Primary", "ts-secret-1"},
		{"ts-auth-b", "TypeSafe Backup", "ts-secret-2"},
	} {
		a := &coreauth.Auth{
			ID:       item.id,
			Label:    item.label,
			Provider: "typesafe",
			Status:   coreauth.StatusActive,
			Attributes: map[string]string{
				"api_key":  item.key,
				"base_url": proxyconfig.DefaultTypeSafeBaseURL,
			},
		}
		if _, err := srv.handlers.AuthManager.Register(context.Background(), a); err != nil {
			t.Fatalf("register %s: %v", item.id, err)
		}
		registry.GetGlobalRegistry().RegisterClient(a.ID, "typesafe", registry.GetTypeSafeModels())
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(a.ID) })
	}

	// 1. POST /v1/systemone with omitted model defaults to jev-latest and succeeds
	req1 := httptest.NewRequest(http.MethodPost, "/v1/systemone", bytes.NewBufferString(`{"state":"customer message","questions":{"q1":{"type":"noul"}}}`))
	req1.Header.Set("Authorization", "Bearer test-key")
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	srv.engine.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("POST /v1/systemone status = %d, body = %s", rec1.Code, rec1.Body.String())
	}
	if seenModel != "jev-latest" {
		t.Fatalf("defaulted model = %q, want jev-latest", seenModel)
	}

	// 2. POST /:group/v1/systemone (/ts/v1/systemone) fails over on 401 from account A to account B
	upstreamCalls.Store(0)
	req2 := httptest.NewRequest(http.MethodPost, "/ts/v1/systemone", bytes.NewBufferString(`{"state":"trigger_401","questions":{"q1":{"type":"choice","criteria":{"yes":"approve","no":"deny"}}}}`))
	req2.Header.Set("Authorization", "Bearer test-key")
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	srv.engine.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || upstreamCalls.Load() != 2 {
		t.Fatalf("POST /ts/v1/systemone status=%d calls=%d body=%s", rec2.Code, upstreamCalls.Load(), rec2.Body.String())
	}

	// 3. Invalid schema rejected at HTTP edge with 400 before touching upstream
	upstreamCalls.Store(0)
	req3 := httptest.NewRequest(http.MethodPost, "/v1/systemone", bytes.NewBufferString(`{"state":"missing questions"}`))
	req3.Header.Set("Authorization", "Bearer test-key")
	req3.Header.Set("Content-Type", "application/json")
	rec3 := httptest.NewRecorder()
	srv.engine.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusBadRequest || upstreamCalls.Load() != 0 {
		t.Fatalf("invalid systemone body status=%d calls=%d body=%s", rec3.Code, upstreamCalls.Load(), rec3.Body.String())
	}
}
