package auth

import "testing"

// TestCodexServiceTierRefusalIsARequestFault keeps one refused field from taking
// the only credential out of selection: the tier is written by this gateway, so
// failing it on another account would only park that account too.
func TestCodexServiceTierRefusalIsARequestFault(t *testing.T) {
	err := &Error{HTTPStatus: 400, Message: `{"detail":"Unsupported service_tier: flex"}`}
	if !isRequestFault(err) {
		t.Fatalf("a service_tier refusal must not be read as an account failure")
	}
}
