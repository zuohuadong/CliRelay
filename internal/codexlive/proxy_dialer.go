package codexlive

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
	"golang.org/x/net/proxy"
)

type proxyMode int

const (
	proxyModeNone proxyMode = iota
	proxyModeDirect
	proxyModeProxy
)

type httpConnectDialer struct {
	proxyURL *url.URL
	base     *net.Dialer
}

func (d *httpConnectDialer) Dial(network, addr string) (net.Conn, error) {
	return d.DialContext(context.Background(), network, addr)
}

func (d *httpConnectDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if d == nil || d.proxyURL == nil {
		return nil, errors.New("HTTP proxy URL is not configured")
	}
	host := d.proxyURL.Host
	if d.proxyURL.Port() == "" {
		if strings.EqualFold(d.proxyURL.Scheme, "https") {
			host = net.JoinHostPort(d.proxyURL.Hostname(), "443")
		} else {
			host = net.JoinHostPort(d.proxyURL.Hostname(), "80")
		}
	}
	rawConn, errDial := d.base.DialContext(ctx, "tcp", host)
	if errDial != nil {
		return nil, fmt.Errorf("dial HTTP proxy %s: %w", host, errDial)
	}
	conn := rawConn
	if strings.EqualFold(d.proxyURL.Scheme, "https") {
		tlsConn := tls.Client(rawConn, &tls.Config{
			ServerName: d.proxyURL.Hostname(),
			MinVersion: tls.VersionTLS12,
		})
		if errHandshake := tlsConn.HandshakeContext(ctx); errHandshake != nil {
			_ = rawConn.Close()
			return nil, fmt.Errorf("TLS handshake with HTTPS proxy: %w", errHandshake)
		}
		conn = tlsConn
	}

	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: make(http.Header),
	}
	if d.proxyURL.User != nil {
		username := d.proxyURL.User.Username()
		password, _ := d.proxyURL.User.Password()
		basic := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		req.Header.Set("Proxy-Authorization", "Basic "+basic)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
		defer func() { _ = conn.SetDeadline(time.Time{}) }()
	}
	if errWrite := req.Write(conn); errWrite != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("send CONNECT to HTTP proxy: %w", errWrite)
	}
	br := bufio.NewReader(conn)
	resp, errResp := http.ReadResponse(br, req)
	if errResp != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read CONNECT response from HTTP proxy: %w", errResp)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("HTTP proxy CONNECT rejected with status %d", resp.StatusCode)
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, reader: io.MultiReader(br, conn)}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	reader io.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}

func buildProxyContextDialer(rawProxyURL string) (proxy.ContextDialer, proxyMode, error) {
	trimmed := strings.TrimSpace(rawProxyURL)
	if trimmed == "" {
		return &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}, proxyModeNone, nil
	}
	if strings.EqualFold(trimmed, "direct") || strings.EqualFold(trimmed, "none") {
		return &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}, proxyModeDirect, nil
	}
	parsed, errParse := url.Parse(trimmed)
	if errParse != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, proxyModeNone, fmt.Errorf("invalid proxy URL %q", trimmed)
	}
	baseDialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	switch strings.ToLower(parsed.Scheme) {
	case "socks5", "socks5h":
		var proxyAuth *proxy.Auth
		if parsed.User != nil {
			username := parsed.User.Username()
			password, _ := parsed.User.Password()
			proxyAuth = &proxy.Auth{User: username, Password: password}
		}
		socksDialer, errSOCKS := proxy.SOCKS5("tcp", parsed.Host, proxyAuth, baseDialer)
		if errSOCKS != nil {
			return nil, proxyModeNone, fmt.Errorf("create SOCKS5 dialer: %w", errSOCKS)
		}
		if ctxDialer, ok := socksDialer.(proxy.ContextDialer); ok {
			return ctxDialer, proxyModeProxy, nil
		}
		return &contextDialerAdapter{dialer: socksDialer}, proxyModeProxy, nil
	case "http", "https":
		return &httpConnectDialer{proxyURL: parsed, base: baseDialer}, proxyModeProxy, nil
	default:
		return nil, proxyModeNone, fmt.Errorf("unsupported proxy scheme %q", parsed.Scheme)
	}
}

type contextDialerAdapter struct {
	dialer proxy.Dialer
}

func (a *contextDialerAdapter) DialContext(_ context.Context, network, address string) (net.Conn, error) {
	return a.dialer.Dial(network, address)
}

func proxyURLForAuth(authManager *auth.Manager, cfg *config.Config, selected *auth.Auth) string {
	if authManager != nil && selected != nil {
		if resolved := strings.TrimSpace(authManager.EgressProxyURL(selected)); resolved != "" {
			if strings.EqualFold(resolved, "direct") || strings.EqualFold(resolved, "none") {
				return ""
			}
			return resolved
		}
	}
	if selected != nil && strings.TrimSpace(selected.ProxyURL) != "" {
		trimmed := strings.TrimSpace(selected.ProxyURL)
		if strings.EqualFold(trimmed, "direct") || strings.EqualFold(trimmed, "none") {
			return ""
		}
		return trimmed
	}
	if cfg != nil && strings.TrimSpace(cfg.ProxyURL) != "" {
		return strings.TrimSpace(cfg.ProxyURL)
	}
	return ""
}

func newProxyAwareSidebandDialer(authManager *auth.Manager, cfg *config.Config, selected *auth.Auth) *websocket.Dialer {
	rawProxyURL := proxyURLForAuth(authManager, cfg, selected)
	dialer := &websocket.Dialer{
		Proxy:             http.ProxyFromEnvironment,
		HandshakeTimeout:  30 * time.Second,
		EnableCompression: true,
		NetDialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}
	if rawProxyURL == "" {
		dialer.Proxy = nil
		return dialer
	}
	ctxDialer, mode, errBuild := buildProxyContextDialer(rawProxyURL)
	if errBuild != nil {
		log.WithError(errBuild).Warn("codex live: invalid outbound proxy URL, failing closed")
		dialer.Proxy = nil
		dialer.NetDialContext = func(_ context.Context, _, _ string) (net.Conn, error) {
			return nil, errBuild
		}
		return dialer
	}
	if mode == proxyModeProxy {
		dialer.Proxy = nil
		dialer.NetDialContext = ctxDialer.DialContext
	}
	return dialer
}

func isProviderNotFoundAuthError(err error) bool {
	var authErr *auth.Error
	return errors.As(err, &authErr) && authErr != nil && authErr.Code == "provider_not_found"
}

func applyDirectCodexOAuthHeaders(req *http.Request, selected *auth.Auth) error {
	if req == nil {
		return errors.New("http request is nil")
	}
	if selected == nil {
		return errors.New("codex auth is nil")
	}
	token, _ := selected.Metadata["access_token"].(string)
	token = strings.TrimSpace(token)
	if token == "" {
		return errors.New("codex OAuth access_token is missing")
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	setAccountHeader(req.Header, selected)
	return nil
}

func prepareCodexOAuthRequest(ctx context.Context, authManager *auth.Manager, selected *auth.Auth, req *http.Request) error {
	if authManager != nil {
		errPrepare := authManager.PrepareHttpRequest(ctx, selected, req)
		if errPrepare == nil {
			return nil
		}
		if !isProviderNotFoundAuthError(errPrepare) {
			return errPrepare
		}
	}
	return applyDirectCodexOAuthHeaders(req, selected)
}

func executeCodexOAuthHTTPRequest(
	ctx context.Context,
	authManager *auth.Manager,
	cfg *config.Config,
	selected *auth.Auth,
	method string,
	targetURL string,
	body []byte,
	headers http.Header,
) (*http.Response, error) {
	if authManager != nil {
		req, errReq := authManager.NewHttpRequest(ctx, selected, method, targetURL, body, headers)
		if errReq != nil && !isProviderNotFoundAuthError(errReq) {
			return nil, errReq
		}
		if errReq == nil {
			resp, errDo := authManager.HttpRequest(ctx, selected, req)
			if errDo == nil || !isProviderNotFoundAuthError(errDo) {
				return resp, errDo
			}
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, errReq := http.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(body))
	if errReq != nil {
		return nil, errReq
	}
	if len(headers) > 0 {
		req.Header = headers.Clone()
	}
	if errAuth := applyDirectCodexOAuthHeaders(req, selected); errAuth != nil {
		return nil, errAuth
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	if rawProxyURL := proxyURLForAuth(authManager, cfg, selected); rawProxyURL != "" {
		ctxDialer, mode, errBuild := buildProxyContextDialer(rawProxyURL)
		if errBuild != nil {
			return nil, errBuild
		}
		if mode == proxyModeProxy {
			transport.DialContext = ctxDialer.DialContext
		}
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   90 * time.Second,
	}
	return client.Do(req)
}
