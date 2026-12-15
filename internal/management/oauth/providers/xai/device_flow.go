package xai

import (
	"context"
	"fmt"
	"strings"
	"time"

	internalxai "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/xai"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	log "github.com/sirupsen/logrus"
)

type DeviceAuth interface {
	StartDeviceFlow(context.Context) (*internalxai.DeviceCodeResponse, error)
	WaitForAuthorization(context.Context, *internalxai.DeviceCodeResponse) (*internalxai.AuthBundle, error)
	CreateTokenStorage(*internalxai.AuthBundle) *internalxai.TokenStorage
}

type DeviceLoginOptions struct {
	Config        *config.Config
	ProxyURL      string
	UsingAPI      bool
	Auth          DeviceAuth
	Sessions      SessionCallbacks
	SaveRecord    SaveRecordFunc
	GenerateState StateFunc
	Now           func() time.Time
}

type DeviceLoginResult struct {
	AuthURL         string
	State           string
	UserCode        string
	VerificationURI string
	ExpiresIn       int
}

// StartDeviceLogin starts an RFC 8628 device-code login session for xAI.
func StartDeviceLogin(ctx context.Context, opts DeviceLoginOptions) (DeviceLoginResult, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	state, errState := generateOAuthValue(opts.GenerateState)
	if errState != nil {
		return DeviceLoginResult{}, fmt.Errorf("%w: %v", ErrStateGeneration, errState)
	}
	if state == "" {
		state = fmt.Sprintf("xai-dev-%d", now().UnixNano())
	}

	auth := opts.Auth
	if auth == nil {
		auth = internalxai.NewXAIAuthWithProxyURL(opts.Config, opts.ProxyURL)
	}

	deviceFlow, err := auth.StartDeviceFlow(ctx)
	if err != nil {
		return DeviceLoginResult{}, fmt.Errorf("%w: %v", ErrDiscovery, err)
	}
	authURL := strings.TrimSpace(deviceFlow.VerificationURIComplete)
	if authURL == "" {
		authURL = strings.TrimSpace(deviceFlow.VerificationURI)
	}
	result := DeviceLoginResult{
		AuthURL:         authURL,
		State:           state,
		UserCode:        strings.TrimSpace(deviceFlow.UserCode),
		VerificationURI: strings.TrimSpace(deviceFlow.VerificationURI),
		ExpiresIn:       deviceFlow.ExpiresIn,
	}
	opts.Sessions.register(state, "xai")

	go func() {
		bundle, errWait := auth.WaitForAuthorization(ctx, deviceFlow)
		if errWait != nil {
			log.WithError(errWait).Warn("xai device oauth authorization failed")
			opts.Sessions.setError(state, "Authentication failed")
			return
		}
		tokenStorage := auth.CreateTokenStorage(bundle)
		record := RecordFromTokenStorage(tokenStorage, now(), opts.UsingAPI)
		if record == nil {
			opts.Sessions.setError(state, "Failed to exchange token")
			return
		}
		if opts.SaveRecord == nil {
			opts.Sessions.setError(state, "Failed to save authentication tokens")
			return
		}
		if _, errSave := opts.SaveRecord(ctx, record); errSave != nil {
			log.WithError(errSave).Error("failed to save xai device oauth token")
			opts.Sessions.setError(state, "Failed to save authentication tokens")
			return
		}
		opts.Sessions.complete(state)
		opts.Sessions.completeProvider("xai")
	}()

	return result, nil
}
