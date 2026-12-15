package antigravity

import (
	"errors"
	"testing"
	"time"
)

func TestParseAICodeTokenGrantValidSingleScope(t *testing.T) {
	t.Parallel()
	body := []byte(`{"access_token":"ya29.aicode-ok","expires_in":3599,"scope":"` + AICodeScope + `"}`)
	tok, exp, err := ParseAICodeTokenGrant(body)
	if err != nil {
		t.Fatalf("ParseAICodeTokenGrant returned unexpected error: %v", err)
	}
	if tok != "ya29.aicode-ok" || exp != 3599 {
		t.Fatalf("got (%q, %d), want (ya29.aicode-ok, 3599)", tok, exp)
	}
}

func TestParseAICodeTokenGrantRejectsMultiScopeAndDuplicates(t *testing.T) {
	t.Parallel()
	multi := []byte(`{"access_token":"ya29.multi","expires_in":3600,"scope":"` + AICodeScope + ` openid"}`)
	if _, _, err := ParseAICodeTokenGrant(multi); !errors.Is(err, ErrUnusableAICodeTokenGrant) {
		t.Fatalf("multi-scope error = %v, want ErrUnusableAICodeTokenGrant", err)
	}

	dup := []byte(`{"access_token":"ya29.a","access_token":"ya29.b","expires_in":3600,"scope":"` + AICodeScope + `"}`)
	if _, _, err := ParseAICodeTokenGrant(dup); err == nil {
		t.Fatal("duplicate grant field must be rejected")
	}

	inBandErr := []byte(`{"access_token":"ya29.a","expires_in":3600,"scope":"` + AICodeScope + `","error":"invalid_grant"}`)
	if _, _, err := ParseAICodeTokenGrant(inBandErr); err == nil {
		t.Fatal("in-band error field must be rejected")
	}
}

func TestAICodeTokenExpiresAtCapsMaxTTL(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	got := AICodeTokenExpiresAt(base, AICodeTokenMaxTTLSeconds*5)
	want := base.Add(AICodeTokenMaxTTLSeconds * time.Second)
	if !got.Equal(want) {
		t.Fatalf("AICodeTokenExpiresAt = %v, want %v", got, want)
	}
}
