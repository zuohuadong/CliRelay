package session

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestGoogleUltraDPoPRoundTrip(t *testing.T) {
	t.Parallel()

	priv, jwk, err := GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey returned error: %v", err)
	}
	parsed, err := ParseDPoPJWK(jwk)
	if err != nil {
		t.Fatalf("ParseDPoPJWK returned error: %v", err)
	}
	if parsed.D.Cmp(priv.D) != 0 || parsed.X.Cmp(priv.X) != 0 || parsed.Y.Cmp(priv.Y) != 0 {
		t.Fatal("parsed DPoP private key does not match generated key")
	}

	jti := CodeDPoPJTI("auth-code-123")
	proof, err := BuildDPoPProof(parsed, "POST", GoogleUltraTokenURL, jti, "server-nonce-1", time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("BuildDPoPProof returned error: %v", err)
	}
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		t.Fatalf("DPoP proof parts = %d, want 3", len(parts))
	}
	rawSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(rawSig) != 64 {
		t.Fatalf("DPoP signature decode err=%v len=%d, want 64", err, len(rawSig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(rawSig[:32])
	s := new(big.Int).SetBytes(rawSig[32:])
	if !ecdsa.Verify(&parsed.PublicKey, digest[:], r, s) {
		t.Fatal("ECDSA verification failed on DPoP proof signature")
	}

	extracted := ExtractDPoPConfig(map[string]any{
		"dpop": map[string]any{
			"nonce": "n1",
			"jwk": map[string]any{
				"kty": jwk.Kty,
				"crv": jwk.Crv,
				"x":   jwk.X,
				"y":   jwk.Y,
				"d":   jwk.D,
			},
		},
	})
	if extracted == nil || extracted.Nonce != "n1" || extracted.JWK.X != jwk.X {
		t.Fatalf("ExtractDPoPConfig = %#v, want nonce n1 and matching JWK", extracted)
	}
}
