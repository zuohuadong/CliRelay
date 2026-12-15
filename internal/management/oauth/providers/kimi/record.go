package kimi

import (
	"fmt"
	"strings"
	"time"

	internalkimi "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/kimi"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func RecordFromAuthBundle(tokenStorage *internalkimi.KimiTokenStorage, authBundle *internalkimi.KimiAuthBundle, now time.Time) *coreauth.Auth {
	if tokenStorage == nil || authBundle == nil || authBundle.TokenData == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	isAI := internalkimi.IsKimiAIDomain(authBundle.Domain) || internalkimi.IsKimiAIDomain(tokenStorage.Domain) || internalkimi.IsKimiAIDomain(tokenStorage.Type)
	providerName := "kimi"
	label := "Kimi User"
	fileName := CredentialFileName(now)
	if isAI {
		providerName = "kimi-ai"
		label = "Kimi.ai User"
		fileName = fmt.Sprintf("kimi-ai-%d.json", now.UnixMilli())
	}
	meta := MetadataFromAuthBundle(authBundle, now)
	if isAI {
		meta["type"] = "kimi-ai"
		meta["domain"] = internalkimi.KimiAIDomain
		meta["base_url"] = internalkimi.KimiAIAPIBaseURL
	}
	return &coreauth.Auth{
		ID:       fileName,
		Provider: providerName,
		FileName: fileName,
		Label:    label,
		Storage:  tokenStorage,
		Metadata: meta,
	}
}

func MetadataFromAuthBundle(authBundle *internalkimi.KimiAuthBundle, now time.Time) map[string]any {
	if now.IsZero() {
		now = time.Now()
	}
	metadata := map[string]any{
		"type":      "kimi",
		"timestamp": now.UnixMilli(),
	}
	if authBundle == nil || authBundle.TokenData == nil {
		return metadata
	}

	metadata["access_token"] = authBundle.TokenData.AccessToken
	metadata["refresh_token"] = authBundle.TokenData.RefreshToken
	metadata["token_type"] = authBundle.TokenData.TokenType
	metadata["scope"] = authBundle.TokenData.Scope
	if authBundle.TokenData.ExpiresAt > 0 {
		metadata["expired"] = time.Unix(authBundle.TokenData.ExpiresAt, 0).UTC().Format(time.RFC3339)
	}
	if deviceID := strings.TrimSpace(authBundle.DeviceID); deviceID != "" {
		metadata["device_id"] = deviceID
	}
	return metadata
}

func CredentialFileName(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return fmt.Sprintf("kimi-%d.json", now.UnixMilli())
}
