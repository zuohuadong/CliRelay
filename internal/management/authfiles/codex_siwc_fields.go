package authfiles

import (
	"fmt"
	"strings"

	codexauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/codex"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

const (
	metadataKeyDisableImageGeneration = "disable_image_generation"
	metadataKeyCodexHTTPToWS          = "codex_http_to_ws"
	metadataKeyUseSIWC                = "use_siwc"
)

// AddCodexV8LifecycleFields populates SIWC, renewal/recovery state, per-credential
// disable-image-generation, and HTTP-to-WebSocket fields on a management auth-file entry.
func AddCodexV8LifecycleFields(entry map[string]any, auth *coreauth.Auth) {
	if entry == nil || auth == nil {
		return
	}
	if !strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") {
		return
	}
	isOAuth := isCodexOAuthAdmissionAuth(auth)
	if isOAuth {
		hasOuter := strings.TrimSpace(MetadataString(auth.Metadata, "access_token")) != "" &&
			strings.TrimSpace(MetadataString(auth.Metadata, "refresh_token")) != ""
		entry["siwc_bind_supported"] = hasOuter && !IsRuntimeOnly(auth)
		status, bound, useSIWC, expiresAt := codexauth.LocalSIWCStatus(auth.Metadata)
		entry["use_siwc"] = useSIWC
		entry["siwc_status"] = status
		entry["siwc_bound"] = bound
		if expiresAt != "" {
			entry["siwc_expires_at"] = expiresAt
		}
		if exp := strings.TrimSpace(MetadataString(auth.Metadata, "expired")); exp != "" {
			entry["access_token_expires_at"] = exp
		}
		entry["adopted"] = !auth.Disabled && auth.Status != coreauth.StatusDisabled
		if v, ok := metadataBool(auth.Metadata, "requires_sign_in"); ok {
			entry["requires_sign_in"] = v
		} else {
			entry["requires_sign_in"] = false
		}
		if v, ok := metadataBool(auth.Metadata, "inference_verified"); ok {
			entry["inference_verified"] = v
		} else {
			entry["inference_verified"] = false
		}
		if v, ok := metadataBool(auth.Metadata, "renewal_verified"); ok {
			entry["renewal_verified"] = v
		} else {
			entry["renewal_verified"] = !auth.LastRefreshedAt.IsZero()
		}
		if v := strings.TrimSpace(MetadataString(auth.Metadata, "verified_at")); v != "" {
			entry["verified_at"] = v
		}
		if v := strings.TrimSpace(MetadataString(auth.Metadata, "verified_model")); v != "" {
			entry["verified_model"] = v
		}
		renewalState := strings.TrimSpace(MetadataString(auth.Metadata, "renewal_state"))
		if renewalState == "" {
			if reqSign, _ := entry["requires_sign_in"].(bool); reqSign {
				renewalState = "sign_in_required"
			} else if renVer, _ := entry["renewal_verified"].(bool); renVer {
				renewalState = "renewal_verified"
			} else {
				renewalState = "awaiting_first_renewal"
			}
		}
		entry["renewal_state"] = renewalState

		recoveryStage := strings.TrimSpace(MetadataString(auth.Metadata, "recovery_stage"))
		if recoveryStage == "" {
			if reqSign, _ := entry["requires_sign_in"].(bool); reqSign {
				recoveryStage = "sign_in_required"
			} else if infVer, _ := entry["inference_verified"].(bool); infVer {
				recoveryStage = "inference_verified"
			} else if renVer, _ := entry["renewal_verified"].(bool); renVer {
				recoveryStage = "renewal_verified"
			} else {
				recoveryStage = "loaded"
			}
		}
		entry["recovery_stage"] = recoveryStage

		if auth.Metadata != nil {
			if rawErr, ok := auth.Metadata["refresh_error"]; ok && rawErr != nil {
				entry["refresh_error"] = rawErr
			}
		}
		if v := strings.TrimSpace(MetadataString(auth.Metadata, "next_action")); v != "" {
			entry["next_action"] = v
		}
		if v := strings.TrimSpace(MetadataString(auth.Metadata, "recovery_hint")); v != "" {
			entry["recovery_hint"] = v
		}
	}

	if disabledImg, ok := metadataOrAttrBool(auth, metadataKeyDisableImageGeneration, "disable-image-generation"); ok {
		entry["disable_image_generation"] = disabledImg
	}
	if httpToWS, ok := metadataOrAttrBool(auth, metadataKeyCodexHTTPToWS, "codex-http-to-ws"); ok {
		entry["codex_http_to_ws"] = httpToWS
	}
}

func metadataBool(meta map[string]any, key string) (bool, bool) {
	if len(meta) == 0 {
		return false, false
	}
	raw, ok := meta[key]
	if !ok || raw == nil {
		return false, false
	}
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off":
			return false, true
		}
	}
	return false, false
}

func metadataOrAttrBool(auth *coreauth.Auth, keys ...string) (bool, bool) {
	if auth == nil {
		return false, false
	}
	for _, key := range keys {
		if v, ok := metadataBool(auth.Metadata, key); ok {
			return v, true
		}
		if auth.Attributes != nil {
			switch strings.ToLower(strings.TrimSpace(auth.Attributes[key])) {
			case "true", "1", "yes", "on":
				return true, true
			case "false", "0", "no", "off":
				return false, true
			}
		}
	}
	return false, false
}

func applyCodexV8FieldPatches(auth *coreauth.Auth, patch FieldPatch) (bool, error) {
	changed := false
	if patch.UseSIWC != nil {
		if !isCodexOAuthAdmissionAuth(auth) {
			return false, fmt.Errorf("use_siwc is only supported for Codex OAuth auth files")
		}
		meta := ensureMetadata(auth)
		siwcData, _ := codexauth.ExtractSIWCFromMetadata(meta)
		if *patch.UseSIWC && (siwcData == nil || strings.TrimSpace(siwcData.AccessToken) == "") {
			return false, fmt.Errorf("SIWC is not bound on this credential yet; bind SIWC first")
		}
		meta[metadataKeyUseSIWC] = *patch.UseSIWC
		changed = true
	}
	if patch.DisableImageGeneration != nil {
		if !strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") {
			return false, fmt.Errorf("disable_image_generation is only supported for Codex credentials")
		}
		meta := ensureMetadata(auth)
		attrs := ensureAttributes(auth)
		meta[metadataKeyDisableImageGeneration] = *patch.DisableImageGeneration
		if *patch.DisableImageGeneration {
			attrs[metadataKeyDisableImageGeneration] = "true"
		} else {
			attrs[metadataKeyDisableImageGeneration] = "false"
		}
		changed = true
	}
	if patch.CodexHTTPToWS != nil {
		if !isCodexOAuthAdmissionAuth(auth) {
			return false, fmt.Errorf("codex_http_to_ws is only supported for Codex OAuth auth files")
		}
		meta := ensureMetadata(auth)
		attrs := ensureAttributes(auth)
		meta[metadataKeyCodexHTTPToWS] = *patch.CodexHTTPToWS
		if *patch.CodexHTTPToWS {
			attrs[metadataKeyCodexHTTPToWS] = "true"
		} else {
			attrs[metadataKeyCodexHTTPToWS] = "false"
		}
		changed = true
	}
	return changed, nil
}
