package kimi

import (
	"strings"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

const (
	// KimiDefaultDomain is the default domain for Kimi (.com).
	KimiDefaultDomain = "kimi.com"
	// KimiAIDomain is the overseas domain for Kimi (.ai).
	KimiAIDomain = "kimi.ai"

	// KimiOAuthHost is the OAuth server endpoint for Kimi (.com).
	KimiOAuthHost = "https://auth.kimi.com"
	// KimiAIOAuthHost is the OAuth server endpoint for Kimi.ai.
	KimiAIOAuthHost = "https://auth.kimi.ai"

	// KimiAIAPIBaseURL is the base URL for Kimi.ai API requests.
	KimiAIAPIBaseURL = "https://api.kimi.ai/coding"
)

// IsKimiAIDomain checks whether a domain, provider, or URL string represents kimi.ai.
func IsKimiAIDomain(domain string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	return d == "kimi.ai" || d == "ai" || d == "kimi-ai" ||
		strings.HasSuffix(d, ".kimi.ai") || strings.Contains(d, "://api.kimi.ai") || strings.Contains(d, "://auth.kimi.ai")
}

// NormalizeKimiDomain normalizes a domain hint into "kimi.ai" or "kimi.com".
func NormalizeKimiDomain(domain string) string {
	if IsKimiAIDomain(domain) {
		return KimiAIDomain
	}
	return KimiDefaultDomain
}

// ResolveKimiOAuthHost returns the OAuth host for the given domain.
func ResolveKimiOAuthHost(domain string) string {
	if IsKimiAIDomain(domain) {
		return KimiAIOAuthHost
	}
	return KimiOAuthHost
}

// ResolveKimiAPIBaseURL returns the API base URL for the given domain.
func ResolveKimiAPIBaseURL(domain string) string {
	if IsKimiAIDomain(domain) {
		return KimiAIAPIBaseURL
	}
	return KimiAPIBaseURL
}

// ResolveKimiDomainFromAuth detects whether an Auth credential belongs to kimi.ai or kimi.com.
func ResolveKimiDomainFromAuth(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return KimiDefaultDomain
	}
	if auth.Attributes != nil {
		if IsKimiAIDomain(auth.Attributes["domain"]) || IsKimiAIDomain(auth.Attributes["base_url"]) {
			return KimiAIDomain
		}
	}
	if auth.Metadata != nil {
		for _, key := range []string{"domain", "type", "base_url", "provider"} {
			if raw, ok := auth.Metadata[key].(string); ok && IsKimiAIDomain(raw) {
				return KimiAIDomain
			}
		}
	}
	if storage, ok := auth.Storage.(*KimiTokenStorage); ok && storage != nil {
		if IsKimiAIDomain(storage.Domain) || IsKimiAIDomain(storage.Type) || IsKimiAIDomain(storage.BaseURL) {
			return KimiAIDomain
		}
	}
	if IsKimiAIDomain(auth.Provider) {
		return KimiAIDomain
	}
	lowerID := strings.ToLower(strings.TrimSpace(auth.ID))
	lowerFile := strings.ToLower(strings.TrimSpace(auth.FileName))
	if strings.Contains(lowerID, "kimi-ai") || strings.Contains(lowerID, "kimi.ai") ||
		strings.Contains(lowerFile, "kimi-ai") || strings.Contains(lowerFile, "kimi.ai") {
		return KimiAIDomain
	}
	return KimiDefaultDomain
}

// ResolveKimiBaseURL resolves the effective upstream API base URL for a Kimi credential.
func ResolveKimiBaseURL(auth *cliproxyauth.Auth) string {
	if auth != nil {
		if auth.Attributes != nil {
			if raw := strings.TrimRight(strings.TrimSpace(auth.Attributes["base_url"]), "/"); raw != "" {
				return raw
			}
		}
		if auth.Metadata != nil {
			if raw, ok := auth.Metadata["base_url"].(string); ok && strings.TrimSpace(raw) != "" {
				return strings.TrimRight(strings.TrimSpace(raw), "/")
			}
		}
		if storage, ok := auth.Storage.(*KimiTokenStorage); ok && storage != nil && strings.TrimSpace(storage.BaseURL) != "" {
			return strings.TrimRight(strings.TrimSpace(storage.BaseURL), "/")
		}
	}
	return ResolveKimiAPIBaseURL(ResolveKimiDomainFromAuth(auth))
}
