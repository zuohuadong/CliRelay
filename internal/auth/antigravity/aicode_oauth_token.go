package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	// AICodeScope is the single OAuth scope required for Google AI Code token grants.
	AICodeScope = "https://www.googleapis.com/auth/aicode"
	// AICodeScopeMissingCooldown is the back-off duration when a credential lacks AICodeScope.
	AICodeScopeMissingCooldown = 1 * time.Hour
	// AICodeAPIEndpoint is the consumer Google AI Code API endpoint.
	AICodeAPIEndpoint = "https://aicode.googleapis.com"
	// AICodeAPIVersion is the wire API version for Google AI Code endpoints.
	AICodeAPIVersion = "v1alpha"
	// BusinessAICodeAPIEndpoint is the enterprise Google AI Code API endpoint.
	BusinessAICodeAPIEndpoint = "https://businessaicode.googleapis.com"

	AICodeTokenMaxResponseBytes = 64 << 10
	AICodeTokenMaxTTLSeconds    = 24 * 60 * 60
)

// ErrUnusableAICodeTokenGrant indicates that the exchange did not grant the exact AICode scope.
var ErrUnusableAICodeTokenGrant = errors.New("aicode token exchange did not return a usable single-scope grant")

// ErrInvalidAICodeToken indicates that the exchange did not return a valid token and lifetime.
var ErrInvalidAICodeToken = errors.New("aicode token exchange returned an invalid access token or lifetime")

// ParseAICodeTokenGrant validates a successful local OAuth response. Callers
// handle HTTP/RPC failures, credential binding, and cache policy separately.
func ParseAICodeTokenGrant(body []byte) (string, int64, error) {
	if !json.Valid(body) {
		return "", 0, errors.New("aicode token exchange returned invalid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return "", 0, errors.New("aicode token exchange returned invalid JSON")
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return "", 0, errors.New("aicode token exchange returned a non-object response")
	}

	seen := make(map[string]bool, 4)
	var (
		hasAccessToken bool
		accessToken    string
		hasExpiresIn   bool
		expiresIn      int64
		hasScope       bool
		scopeStr       string
	)

	for dec.More() {
		keyTok, errKey := dec.Token()
		if errKey != nil {
			return "", 0, errors.New("aicode token exchange returned invalid JSON")
		}
		name, _ := keyTok.(string)
		var raw json.RawMessage
		if errVal := dec.Decode(&raw); errVal != nil {
			return "", 0, errors.New("aicode token exchange returned invalid JSON")
		}
		trimmedRaw := bytes.TrimSpace(raw)
		switch name {
		case "scope", "access_token", "expires_in", "error":
			if seen[name] {
				return "", 0, errors.New("aicode token exchange returned duplicate grant fields")
			}
			seen[name] = true
		default:
			continue
		}

		switch name {
		case "error":
			if !bytes.Equal(trimmedRaw, []byte("null")) {
				return "", 0, errors.New("aicode token exchange returned an in-band error payload")
			}
		case "access_token":
			var s string
			if len(trimmedRaw) == 0 || trimmedRaw[0] != '"' || json.Unmarshal(trimmedRaw, &s) != nil {
				return "", 0, ErrInvalidAICodeToken
			}
			accessToken = strings.TrimSpace(s)
			hasAccessToken = true
		case "expires_in":
			if len(trimmedRaw) == 0 || trimmedRaw[0] == '"' || bytes.Equal(trimmedRaw, []byte("null")) {
				return "", 0, ErrInvalidAICodeToken
			}
			parsed, errParse := strconv.ParseInt(string(trimmedRaw), 10, 64)
			if errParse != nil || parsed <= 0 {
				return "", 0, ErrInvalidAICodeToken
			}
			expiresIn = parsed
			hasExpiresIn = true
		case "scope":
			if bytes.Equal(trimmedRaw, []byte("null")) {
				hasScope = true
				scopeStr = ""
				continue
			}
			var s string
			if len(trimmedRaw) == 0 || trimmedRaw[0] != '"' || json.Unmarshal(trimmedRaw, &s) != nil {
				return "", 0, errors.New("aicode token exchange returned an invalid scope field type")
			}
			hasScope = true
			scopeStr = s
		}
	}

	if _, errEnd := dec.Token(); errEnd != nil {
		return "", 0, errors.New("aicode token exchange returned invalid JSON")
	}
	if _, errTrailing := dec.Token(); !errors.Is(errTrailing, io.EOF) {
		return "", 0, errors.New("aicode token exchange returned trailing JSON tokens")
	}

	if !hasAccessToken || accessToken == "" || !hasExpiresIn || expiresIn <= 0 {
		return "", 0, ErrInvalidAICodeToken
	}
	if !hasScope {
		return "", 0, ErrUnusableAICodeTokenGrant
	}
	grantedScopes := strings.Fields(scopeStr)
	if len(grantedScopes) != 1 || grantedScopes[0] != AICodeScope {
		return "", 0, ErrUnusableAICodeTokenGrant
	}
	return strings.Clone(accessToken), expiresIn, nil
}

// AICodeTokenExpiresAt caps the validated lifetime from before the exchange.
// Use wall time so suspended hosts do not extend the token lifetime.
func AICodeTokenExpiresAt(requestedAt time.Time, expiresIn int64) time.Time {
	ttl := expiresIn
	if ttl > AICodeTokenMaxTTLSeconds {
		ttl = AICodeTokenMaxTTLSeconds
	}
	return requestedAt.Round(0).Add(time.Duration(ttl) * time.Second)
}
