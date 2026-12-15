package codexlive

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdkusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
)

type stubCodexExecutor struct {
	client *http.Client
}

func (e *stubCodexExecutor) Identifier() string { return "codex" }

func (e *stubCodexExecutor) PrepareRequest(req *http.Request, a *auth.Auth) error {
	if req != nil && a != nil {
		if tok, _ := a.Metadata["access_token"].(string); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	return nil
}

func (e *stubCodexExecutor) Execute(context.Context, *auth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}

func (e *stubCodexExecutor) ExecuteStream(context.Context, *auth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, nil
}

func (e *stubCodexExecutor) CountTokens(context.Context, *auth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}

func (e *stubCodexExecutor) Refresh(_ context.Context, a *auth.Auth) (*auth.Auth, error) {
	return a, nil
}

func (e *stubCodexExecutor) HttpRequest(ctx context.Context, a *auth.Auth, req *http.Request) (*http.Response, error) {
	if err := e.PrepareRequest(req, a); err != nil {
		return nil, err
	}
	c := e.client
	if c == nil {
		c = http.DefaultClient
	}
	return c.Do(req.WithContext(ctx))
}

func newTestAuthManager(t *testing.T, tenantID string) *auth.Manager {
	t.Helper()
	mgr := auth.NewManager(nil, nil, nil)
	mgr.RegisterExecutor(&stubCodexExecutor{})
	_, err := mgr.Register(context.Background(), &auth.Auth{
		ID:       "codex-oauth-test.json",
		FileName: "codex-oauth-test.json",
		TenantID: tenantID,
		Provider: "codex",
		Label:    "codex-primary",
		Status:   auth.StatusActive,
		Metadata: map[string]any{
			"access_token": "oauth-access-token-123",
			"account_id":   "acct_test_001",
			"email":        "voice@example.com",
		},
	})
	if err != nil {
		t.Fatalf("register codex oauth auth: %v", err)
	}
	return mgr
}

type captureUsagePlugin struct {
	ch chan sdkusage.Record
}

func (p *captureUsagePlugin) HandleUsage(_ context.Context, r sdkusage.Record) {
	select {
	case p.ch <- r:
	default:
	}
}

func TestStatelessHMACClientSecretCrossInstanceVerification(t *testing.T) {
	signerA := newClientSecretSigner()
	signerB := newClientSecretSigner()
	signerA.updateSecret("cluster-shared-hmac-secret", "")
	signerB.updateSecret("cluster-shared-hmac-secret", "")

	now := time.Unix(1760000000, 0)
	signerA.now = func() time.Time { return now }
	signerB.now = func() time.Time { return now.Add(30 * time.Second) }

	session := json.RawMessage(`{"type":"realtime","model":"gpt-live-1-codex","voice":"marin"}`)
	token, created, _, err := signerA.create(session, 5*time.Minute, callerScope{
		TenantID:       "tenant-alpha",
		APIKey:         "sk-tenant-alpha-1",
		APIKeyID:       "key-id-1",
		APIKeyName:     "Alpha Voice Key",
		EndUserID:      "eu-42",
		AccessProvider: "config-api-key",
	})
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	if !strings.HasPrefix(token, "ek_") {
		t.Fatalf("token = %q, want ek_ prefix", token)
	}

	verified, err := signerB.authenticate(token)
	if err != nil {
		t.Fatalf("cross-instance authenticate failed: %v", err)
	}
	if verified.TenantID != "tenant-alpha" || verified.APIKeyID != "key-id-1" || verified.EndUserID != "eu-42" || verified.Principal != created.Principal {
		t.Fatalf("verified claims mismatch: %+v", verified)
	}

	// Wrong secret must fail verification.
	signerC := newClientSecretSigner()
	signerC.updateSecret("different-secret", "")
	signerC.now = signerB.now
	if _, err := signerC.authenticate(token); err == nil {
		t.Fatal("expected token signed with different key to be rejected")
	}

	// Expired token must fail verification.
	signerB.now = func() time.Time { return now.Add(6 * time.Minute) }
	if _, err := signerB.authenticate(token); err == nil {
		t.Fatal("expected expired token to be rejected")
	}
}

func TestPionWebRTCMediaRelayDataChannelBillingAndModerationCutoff(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Upstream mock OpenAI WebRTC endpoint using a real Pion PeerConnection.
	var upstreamPCMu sync.Mutex
	var upstreamPC *webrtc.PeerConnection
	upstreamDataCh := make(chan *webrtc.DataChannel, 1)

	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/realtime/calls/call_pion_1/hangup" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ended"}`))
			return
		}
		if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer oauth-access-token-123" {
			http.Error(w, "missing oauth token", http.StatusUnauthorized)
			return
		}
		if gotAcct := r.Header.Get("Chatgpt-Account-Id"); gotAcct != "acct_test_001" {
			http.Error(w, "missing account header", http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var reqPayload struct {
			SDP string `json:"sdp"`
		}
		if err := json.Unmarshal(body, &reqPayload); err != nil || reqPayload.SDP == "" {
			http.Error(w, "invalid sdp json", http.StatusBadRequest)
			return
		}

		pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		upstreamPCMu.Lock()
		upstreamPC = pc
		upstreamPCMu.Unlock()

		pc.OnDataChannel(func(dc *webrtc.DataChannel) {
			if dc.Label() == "oai-events" {
				select {
				case upstreamDataCh <- dc:
				default:
				}
			}
		})
		track, err := webrtc.NewTrackLocalStaticRTP(opusCodec, "audio", "openai-up")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = pc.AddTrack(track)
		if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: reqPayload.SDP}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gather := webrtc.GatheringCompletePromise(pc)
		ans, err := pc.CreateAnswer(nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := pc.SetLocalDescription(ans); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		<-gather

		w.Header().Set("Content-Type", "application/sdp")
		w.Header().Set("Location", "https://chatgpt.com/backend-api/codex/realtime/calls/call_pion_1")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(pc.LocalDescription().SDP))
	}))
	defer upstreamSrv.Close()
	defer func() {
		upstreamPCMu.Lock()
		pc := upstreamPC
		upstreamPCMu.Unlock()
		if pc != nil {
			_ = pc.Close()
		}
	}()

	usageMgr := sdkusage.NewManager(16)
	defer usageMgr.Stop()
	usageCapture := &captureUsagePlugin{ch: make(chan sdkusage.Record, 4)}
	usageMgr.Register(usageCapture)

	var recordedTPM atomic.Int64
	cfg := &config.Config{}
	cfg.Codex.LiveMediaRelay = config.CodexLiveMediaRelayConfig{
		Enabled:     true,
		MaxSessions: 8,
	}

	authMgr := newTestAuthManager(t, "tenant-voice-1")
	h := NewHandler(
		authMgr,
		cfg,
		WithUsageManager(usageMgr),
		WithUpstreamURLs(upstreamSrv.URL+"/calls", strings.Replace(upstreamSrv.URL, "http://", "ws://", 1)),
		WithTokenUsageRecorder(func(_, _ string, total int64) {
			recordedTPM.Add(total)
		}),
		WithTextPolicyEvaluator(func(_ context.Context, _, _, _, text string) (bool, string) {
			if strings.Contains(text, "FORBIDDEN_SECRET_PHRASE") {
				return true, "blocked by test word policy"
			}
			return false, ""
		}),
	)
	defer h.Close()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("apiKey", "sk-client-voice")
		c.Set("tenantID", "tenant-voice-1")
		c.Set("accessProvider", "api-key")
		c.Set("accessMetadata", map[string]string{
			"api-key-id":   "kid-voice-1",
			"api-key-name": "Voice Key",
			"end-user-id":  "eu-voice-9",
		})
		c.Next()
	})
	router.POST("/v1/realtime/calls", h.Handle)

	// Downstream client Pion PeerConnection.
	clientPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create client PC: %v", err)
	}
	defer func() { _ = clientPC.Close() }()

	clientTrack, err := webrtc.NewTrackLocalStaticRTP(opusCodec, "audio", "client-mic")
	if err != nil {
		t.Fatalf("create client track: %v", err)
	}
	_, _ = clientPC.AddTrack(clientTrack)

	clientDC, err := clientPC.CreateDataChannel("oai-events", nil)
	if err != nil {
		t.Fatalf("create client oai-events dc: %v", err)
	}
	clientDCOpen := make(chan struct{})
	clientDCMsgs := make(chan string, 4)
	clientDCClosed := make(chan struct{})
	var closeOnce sync.Once
	clientDC.OnOpen(func() { close(clientDCOpen) })
	clientDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		if msg.IsString {
			clientDCMsgs <- string(msg.Data)
		}
	})
	clientDC.OnClose(func() { closeOnce.Do(func() { close(clientDCClosed) }) })
	clientPC.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		if st == webrtc.PeerConnectionStateClosed || st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateDisconnected {
			closeOnce.Do(func() { close(clientDCClosed) })
		}
	})

	gather := webrtc.GatheringCompletePromise(clientPC)
	offer, err := clientPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("client CreateOffer: %v", err)
	}
	if err := clientPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("client SetLocalDescription: %v", err)
	}
	<-gather

	reqPayload, _ := json.Marshal(map[string]any{
		"sdp":   clientPC.LocalDescription().SDP,
		"model": "gpt-realtime",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/realtime/calls", bytes.NewReader(reqPayload))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/realtime/calls status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/v1/realtime/calls/call_pion_1" {
		t.Fatalf("Location = %q, want /v1/realtime/calls/call_pion_1", loc)
	}
	if status := h.MediaRelayStatus(); !status.Active || status.ActiveSessions != 1 {
		t.Fatalf("MediaRelayStatus = %+v, want Active=true ActiveSessions=1", status)
	}

	if err := clientPC.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  rec.Body.String(),
	}); err != nil {
		t.Fatalf("client SetRemoteDescription: %v", err)
	}

	var upDC *webrtc.DataChannel
	select {
	case upDC = <-upstreamDataCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for upstream oai-events DataChannel")
	}
	upOpen := make(chan struct{})
	if upDC.ReadyState() == webrtc.DataChannelStateOpen {
		close(upOpen)
	} else {
		upDC.OnOpen(func() { close(upOpen) })
	}
	select {
	case <-upOpen:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for upstream DataChannel open")
	}
	select {
	case <-clientDCOpen:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for client DataChannel open")
	}

	// 1. Send response.done with usage from upstream -> downstream via DataChannel.
	doneEvent := `{"type":"response.done","response":{"id":"resp_live_001","model":"gpt-live-1-codex","usage":{"input_tokens":120,"output_tokens":80,"total_tokens":200,"input_token_details":{"cached_tokens":20}}}}`
	if err := upDC.SendText(doneEvent); err != nil {
		t.Fatalf("upDC.SendText response.done: %v", err)
	}

	select {
	case forwarded := <-clientDCMsgs:
		if !strings.Contains(forwarded, "resp_live_001") {
			t.Fatalf("forwarded message = %s, want resp_live_001", forwarded)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for downstream DataChannel message")
	}

	select {
	case usageRec := <-usageCapture.ch:
		if usageRec.Detail.TotalTokens != 200 || usageRec.Detail.InputTokens != 120 || usageRec.Detail.OutputTokens != 80 || usageRec.Detail.CachedTokens != 20 {
			t.Fatalf("usage Detail = %+v, want 120/80/200 cached=20", usageRec.Detail)
		}
		if usageRec.TrustedTenantID != "tenant-voice-1" || usageRec.APIKeyID != "kid-voice-1" {
			t.Fatalf("usage tenant/key = %s / %s, want tenant-voice-1 / kid-voice-1", usageRec.TrustedTenantID, usageRec.APIKeyID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DataChannel usage record publication")
	}
	if gotTPM := recordedTPM.Load(); gotTPM != 200 {
		t.Fatalf("recordedTPM = %d, want 200", gotTPM)
	}

	// 2. Trigger word-policy violation on transcript event -> session must terminate automatically.
	violationEvent := `{"type":"response.audio_transcript.done","transcript":"hello FORBIDDEN_SECRET_PHRASE world"}`
	_ = upDC.SendText(violationEvent)

	select {
	case <-clientDCClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("expected Pion session to close automatically on word-policy violation")
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if h.MediaRelayStatus().ActiveSessions == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if act := h.MediaRelayStatus().ActiveSessions; act != 0 {
		t.Fatalf("ActiveSessions after violation close = %d, want 0", act)
	}
}

func TestRealtimeDirectWebsocketWithEphemeralSecretAndQuotaCutoff(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upstreamWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		// First frame should be injected session.update from ek_ token.
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if !strings.Contains(string(msg), `"session.update"`) {
			return
		}
		// Reply with response.done carrying 50 tokens.
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"resp_ws_1","usage":{"input_tokens":30,"output_tokens":20,"total_tokens":50}}}`))
		// Keep reading until gateway closes due to quota exhaustion.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer upstreamWS.Close()

	usageMgr := sdkusage.NewManager(8)
	defer usageMgr.Stop()
	usageCapture := &captureUsagePlugin{ch: make(chan sdkusage.Record, 2)}
	usageMgr.Register(usageCapture)

	cfg := &config.Config{}
	cfg.Codex.LiveMediaRelay.ClientSecretHMACKey = "ws-test-hmac"
	h := NewHandler(
		newTestAuthManager(t, "tenant-ws"),
		cfg,
		WithUsageManager(usageMgr),
		WithUpstreamURLs(upstreamWS.URL, strings.Replace(upstreamWS.URL, "http://", "ws://", 1)),
	)
	defer h.Close()

	router := gin.New()
	router.POST("/v1/realtime/client_secrets", func(c *gin.Context) {
		c.Set("apiKey", "sk-ws-key")
		c.Set("tenantID", "tenant-ws")
		c.Set("accessProvider", "api-key")
		h.CreateClientSecret(c)
	})
	router.GET("/v1/realtime", func(c *gin.Context) {
		cs, hasCS, err := h.AuthenticateClientSecret(c.Request)
		if !hasCS || err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set(ClientSecretSessionContextKey, cs.Session)
		c.Set(ClientSecretPrincipalContextKey, cs.Principal)
		c.Set(ClientSecretAuthContextKey, cs)
		// Inject a QuotaGate that rejects right after the first response.done turn!
		c.Set(handlers.QuotaGateContextKey, handlers.QuotaGate(func() (func(), *handlers.QuotaRejection) {
			return nil, &handlers.QuotaRejection{StatusCode: http.StatusTooManyRequests, Body: []byte(`{"error":"quota"}`)}
		}))
		h.HandleRealtimeWebsocket(c)
	})

	srv := httptest.NewServer(router)
	defer srv.Close()

	// 1. Mint ek_... client secret.
	secretResp, err := http.Post(srv.URL+"/v1/realtime/client_secrets", "application/json", strings.NewReader(`{"session":{"type":"realtime","model":"gpt-realtime","voice":"marin"}}`))
	if err != nil {
		t.Fatalf("POST client_secrets: %v", err)
	}
	defer func() { _ = secretResp.Body.Close() }()
	if secretResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(secretResp.Body)
		t.Fatalf("client_secrets status = %d, body = %s", secretResp.StatusCode, string(body))
	}
	var minted clientSecretCreateResponse
	if err := json.NewDecoder(secretResp.Body).Decode(&minted); err != nil {
		t.Fatalf("decode client_secrets: %v", err)
	}

	// 2. Connect to /v1/realtime authenticating via browser subprotocol openai-insecure-api-key.ek_...
	wsURL := strings.Replace(srv.URL, "http://", "ws://", 1) + "/v1/realtime?model=gpt-realtime"
	dialer := websocket.Dialer{
		Subprotocols: []string{"realtime", "openai-insecure-api-key." + minted.Value},
	}
	wsConn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial /v1/realtime: %v", err)
	}
	defer func() { _ = wsConn.Close() }()

	_, msg, err := wsConn.ReadMessage()
	if err != nil {
		t.Fatalf("read response.done: %v", err)
	}
	if !strings.Contains(string(msg), "resp_ws_1") {
		t.Fatalf("ws message = %s, want resp_ws_1", string(msg))
	}

	select {
	case rec := <-usageCapture.ch:
		if rec.Detail.TotalTokens != 50 || rec.TrustedTenantID != "tenant-ws" {
			t.Fatalf("ws usage record = %+v", rec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for WS usage record")
	}

	// Connection must be closed by QuotaGate enforcement.
	_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := wsConn.ReadMessage(); err == nil {
		t.Fatal("expected websocket to close on quota exhaustion")
	}
}
