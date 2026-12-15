package config

import (
	"os"
	"strings"
)

const (
	OAuthClientGemini      = "gemini"
	OAuthClientAntigravity = "antigravity"
	OAuthClientGoogleUltra = "google-ultra"

	// GeminiCLIOAuthClientID and GeminiCLIOAuthClientSecret are the OAuth
	// client credentials published by Google's Gemini CLI for Code Assist login.
	GeminiCLIOAuthClientID     = "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com" // #nosec G101 -- upstream-published OAuth client ID, overridable by config/env.
	GeminiCLIOAuthClientSecret = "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"                                      // #nosec G101 -- upstream-published OAuth client secret, overridable by config/env.

	// AntigravityOAuthClientID and AntigravityOAuthClientSecret are the OAuth
	// client credentials used by Antigravity for Google Code Assist login.
	AntigravityOAuthClientID     = "1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com" // #nosec G101 -- upstream-published OAuth client ID, overridable by config/env.
	AntigravityOAuthClientSecret = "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"                                       // #nosec G101 -- upstream-published OAuth client secret, overridable by config/env.

	EnvGeminiOAuthClientID     = "CLIRELAY_GEMINI_OAUTH_CLIENT_ID"
	EnvGeminiOAuthClientSecret = "CLIRELAY_GEMINI_OAUTH_CLIENT_SECRET"

	EnvAntigravityOAuthClientID     = "CLIRELAY_ANTIGRAVITY_OAUTH_CLIENT_ID"
	EnvAntigravityOAuthClientSecret = "CLIRELAY_ANTIGRAVITY_OAUTH_CLIENT_SECRET"

	EnvGoogleUltraOAuthClientID     = "CLIRELAY_GOOGLE_ULTRA_OAUTH_CLIENT_ID"
	EnvGoogleUltraOAuthClientSecret = "CLIRELAY_GOOGLE_ULTRA_OAUTH_CLIENT_SECRET"
	EnvGoogleUltraClientVersion     = "CLIRELAY_GOOGLE_ULTRA_CLIENT_VERSION"
)

// OAuthClients groups optional OAuth2 client credentials.
type OAuthClients struct {
	Gemini      OAuthClient            `yaml:"gemini" json:"gemini,omitempty"`
	Antigravity OAuthClient            `yaml:"antigravity" json:"antigravity,omitempty"`
	GoogleUltra GoogleUltraOAuthClient `yaml:"google-ultra,omitempty" json:"google-ultra,omitempty"`
}

// OAuthClient stores a single OAuth2 client credential pair.
type OAuthClient struct {
	ClientID     string `yaml:"client-id" json:"client-id,omitempty"`
	ClientSecret string `yaml:"client-secret" json:"client-secret,omitempty"`
}

// GoogleUltraOAuthClient stores Google AI Ultra OAuth credentials and attribution version.
type GoogleUltraOAuthClient struct {
	ClientID      string `yaml:"client-id,omitempty" json:"client-id,omitempty"`
	ClientSecret  string `yaml:"client-secret,omitempty" json:"client-secret,omitempty"`
	ClientVersion string `yaml:"client-version,omitempty" json:"client-version,omitempty"`
}

func (cfg *Config) GoogleUltraClientSettings() (clientID, clientSecret, clientVersion string) {
	if cfg != nil {
		clientID = strings.TrimSpace(cfg.OAuthClients.GoogleUltra.ClientID)
		clientSecret = strings.TrimSpace(cfg.OAuthClients.GoogleUltra.ClientSecret)
		clientVersion = strings.TrimSpace(cfg.OAuthClients.GoogleUltra.ClientVersion)
	}
	if clientID == "" {
		clientID = strings.TrimSpace(os.Getenv(EnvGoogleUltraOAuthClientID))
	}
	if clientSecret == "" {
		clientSecret = strings.TrimSpace(os.Getenv(EnvGoogleUltraOAuthClientSecret))
	}
	if clientVersion == "" {
		clientVersion = strings.TrimSpace(os.Getenv(EnvGoogleUltraClientVersion))
	}
	return clientID, clientSecret, clientVersion
}

func (cfg *Config) OAuthClientCredentials(kind string) (clientID, clientSecret string) {
	if cfg != nil {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case OAuthClientGemini:
			clientID = strings.TrimSpace(cfg.OAuthClients.Gemini.ClientID)
			clientSecret = strings.TrimSpace(cfg.OAuthClients.Gemini.ClientSecret)
		case OAuthClientAntigravity:
			clientID = strings.TrimSpace(cfg.OAuthClients.Antigravity.ClientID)
			clientSecret = strings.TrimSpace(cfg.OAuthClients.Antigravity.ClientSecret)
		case OAuthClientGoogleUltra:
			clientID, clientSecret, _ = cfg.GoogleUltraClientSettings()
			return clientID, clientSecret
		}
	}

	// Env fallback (allows running without storing credentials in config.yaml).
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case OAuthClientGemini:
		if clientID == "" {
			clientID = strings.TrimSpace(os.Getenv(EnvGeminiOAuthClientID))
		}
		if clientSecret == "" {
			clientSecret = strings.TrimSpace(os.Getenv(EnvGeminiOAuthClientSecret))
		}
	case OAuthClientAntigravity:
		if clientID == "" {
			clientID = strings.TrimSpace(os.Getenv(EnvAntigravityOAuthClientID))
		}
		if clientSecret == "" {
			clientSecret = strings.TrimSpace(os.Getenv(EnvAntigravityOAuthClientSecret))
		}
	case OAuthClientGoogleUltra:
		clientID = strings.TrimSpace(os.Getenv(EnvGoogleUltraOAuthClientID))
		clientSecret = strings.TrimSpace(os.Getenv(EnvGoogleUltraOAuthClientSecret))
		return clientID, clientSecret
	}

	if strings.EqualFold(strings.TrimSpace(kind), OAuthClientGemini) {
		if clientID == "" {
			clientID = GeminiCLIOAuthClientID
		}
		if clientSecret == "" && clientID == GeminiCLIOAuthClientID {
			clientSecret = GeminiCLIOAuthClientSecret
		}
	}
	if strings.EqualFold(strings.TrimSpace(kind), OAuthClientAntigravity) {
		if clientID == "" {
			clientID = AntigravityOAuthClientID
		}
		if clientSecret == "" && clientID == AntigravityOAuthClientID {
			clientSecret = AntigravityOAuthClientSecret
		}
	}

	return clientID, clientSecret
}
