package devin

// Panel-side Devin sign-in.
//
// The flow follows the same shape as every other provider here: the handler
// starts it (registers an OAuth session and returns the URL to open), the
// browser or the panel hands the authorization code back, and this package
// exchanges it with the PKCE verifier it kept to itself and saves the credential.
//
// The code can arrive two ways and both end in the same place:
//   - the panel POSTs /oauth-callback, which writes the callback file the wait
//     below is polling;
//   - app.devin.ai redirects the browser to GET /devin-oauth-callback, which
//     writes the same file.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	devinauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/devin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/misc"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

var (
	ErrPKCEGeneration  = errors.New("failed to generate PKCE codes")
	ErrStateGeneration = errors.New("failed to generate state parameter")
	ErrAuthURL         = errors.New("failed to generate authorization url")
)

// SessionCallbacks mirror the other providers' session bookkeeping.
type SessionCallbacks struct {
	Register         func(state, provider string)
	SetError         func(state, message string)
	Complete         func(state string)
	CompleteProvider func(provider string) int
}

// SaveRecordFunc persists one credential record.
type SaveRecordFunc func(context.Context, *coreauth.Auth) (string, error)

// WaitCallbackFunc waits for the callback file a delivered code lands in.
type WaitCallbackFunc func(authDir, provider, state string, timeout time.Duration) (map[string]string, error)

// CallbackPath is where Devin sends the browser back. It has to be reachable
// without a management key — the redirect carries a code and a state, nothing
// else — so it lives in the public route group.
const CallbackPath = "/v0/management/public/devin/oauth-callback"

// CallbackTargetFunc renders the absolute URL the browser gets redirected to.
type CallbackTargetFunc func(path string) (string, error)

// OAuthLoginOptions carries the handler's dependencies.
type OAuthLoginOptions struct {
	Config              *config.Config
	AuthDir             string
	ProxyURL            string
	CallbackWaitTimeout time.Duration
	// Headless asks app.devin.ai to show the code instead of redirecting. The
	// panel needs it: its operator's browser cannot reach 127.0.0.1:<port> on
	// this server, and Devin only redirects to that. The code is pasted back
	// and redeemed through the same pending session either way.
	Headless       bool
	CallbackTarget CallbackTargetFunc
	WaitCallback   WaitCallbackFunc
	Sessions       SessionCallbacks
	SaveRecord     SaveRecordFunc
	// Auth is injectable for tests; nil builds the real service.
	Auth exchangeService
	// Now and GenerateState are injectable for tests.
	Now           func() time.Time
	GenerateState func() (string, error)
}

// exchangeService is the slice of the auth service the flow needs. It is an
// interface so a test can drive the completion without the network.
type exchangeService interface {
	ExchangeCodeForToken(ctx context.Context, code, verifier string) (string, error)
	CreateAuthRecord(ctx context.Context, token string) (*coreauth.Auth, error)
}

// OAuthLoginResult is what the panel needs to continue.
type OAuthLoginResult struct {
	AuthURL string
	State   string
}

// StartOAuthLogin registers the session, returns the URL, and finishes the login
// in the background once the code arrives.
func StartOAuthLogin(ctx context.Context, opts OAuthLoginOptions) (OAuthLoginResult, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	generateState := opts.GenerateState
	if generateState == nil {
		generateState = misc.GenerateRandomState
	}
	state, errState := generateState()
	if errState != nil {
		return OAuthLoginResult{}, fmt.Errorf("%w: %v", ErrStateGeneration, errState)
	}
	pkce, errPKCE := devinauth.GeneratePKCECodes()
	if errPKCE != nil {
		return OAuthLoginResult{}, fmt.Errorf("%w: %v", ErrPKCEGeneration, errPKCE)
	}

	redirectURI := ""
	if !opts.Headless {
		if opts.CallbackTarget == nil {
			return OAuthLoginResult{}, fmt.Errorf("%w: callback target unavailable", ErrAuthURL)
		}
		target, errTarget := opts.CallbackTarget(CallbackPath)
		if errTarget == nil {
			redirectURI = target
		}
		if strings.TrimSpace(redirectURI) == "" {
			return OAuthLoginResult{}, fmt.Errorf("%w: callback target unavailable", ErrAuthURL)
		}
	}

	// The URL is always built by the real service: a test double only needs to
	// answer the exchange, and the URL shape must stay the shipping client's.
	urlService := devinauth.NewDevinAuthService(util.SetProxy(&opts.Config.SDKConfig, &http.Client{Timeout: 30 * time.Second}))
	var service exchangeService = opts.Auth
	if service == nil {
		service = urlService
	}
	authURL := urlService.BuildAuthorizationURL(redirectURI, pkce.CodeChallenge, state)
	if strings.TrimSpace(authURL) == "" {
		return OAuthLoginResult{}, ErrAuthURL
	}

	if opts.Sessions.Register != nil {
		opts.Sessions.Register(state, "devin")
	}

	timeout := opts.CallbackWaitTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	if opts.WaitCallback == nil {
		if opts.Sessions.SetError != nil {
			opts.Sessions.SetError(state, "callback waiter unavailable")
		}
		return OAuthLoginResult{}, fmt.Errorf("%w: callback waiter unavailable", ErrAuthURL)
	}

	go finishDevinLogin(ctx, finishInput{
		service:     service,
		state:       state,
		verifier:    pkce.CodeVerifier,
		authDir:     opts.AuthDir,
		timeout:     timeout,
		wait:        opts.WaitCallback,
		sessions:    opts.Sessions,
		saveRecord:  opts.SaveRecord,
		startedAt:   now(),
		redirectURI: redirectURI,
	})

	return OAuthLoginResult{AuthURL: authURL, State: state}, nil
}

type finishInput struct {
	service     exchangeService
	state       string
	verifier    string
	authDir     string
	timeout     time.Duration
	wait        WaitCallbackFunc
	sessions    SessionCallbacks
	saveRecord  SaveRecordFunc
	startedAt   time.Time
	redirectURI string
}

// finishDevinLogin waits for the delivered code and completes the login.
func finishDevinLogin(ctx context.Context, in finishInput) {
	fail := func(message string) {
		if in.sessions.SetError != nil {
			in.sessions.SetError(in.state, message)
		}
		log.Warnf("devin oauth: %s", message)
	}

	callback, errWait := in.wait(in.authDir, "devin", in.state, in.timeout)
	if errWait != nil {
		fail("等待 Devin 授权回调超时或失败")
		return
	}
	if errMsg := strings.TrimSpace(callback["error"]); errMsg != "" {
		fail(errMsg)
		return
	}
	code := strings.TrimSpace(callback["code"])
	if code == "" {
		fail("回调中没有授权码")
		return
	}

	token, errExchange := in.service.ExchangeCodeForToken(ctx, code, in.verifier)
	if errExchange != nil {
		fail("授权码换取 Devin 会话令牌失败")
		return
	}
	record, errRecord := in.service.CreateAuthRecord(ctx, devinauth.FormatSessionToken(token))
	if errRecord != nil {
		fail("创建 Devin 凭证失败")
		return
	}
	if in.saveRecord == nil {
		fail("缺少凭证保存回调")
		return
	}
	if _, errSave := in.saveRecord(ctx, record); errSave != nil {
		fail("保存 Devin 凭证失败")
		return
	}

	if in.sessions.Complete != nil {
		in.sessions.Complete(in.state)
	}
	log.Infof("devin oauth: signed in %s", record.Label)
}
