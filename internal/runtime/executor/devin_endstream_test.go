package executor

import (
	"testing"
)

func TestDevinEndStreamError(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    bool
	}{
		{"plan refusal", `{"error":{"code":"not_found","message":"This model is no longer available for your account."}}`, true},
		{"empty", ``, false},
		{"binary", "\x0a\x04test", false},
	}
	for _, tc := range cases {
		err := devinEndStreamError([]byte(tc.payload))
		if (err != nil) != tc.want {
			t.Fatalf("%s: got %v", tc.name, err)
		}
	}
}
