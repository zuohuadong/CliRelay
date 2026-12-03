package aiaccountstatus

import (
	"testing"

	"github.com/tidwall/gjson"
)

// The credits object the Codex usage endpoint returns. Only has_credits and
// unlimited used to be read (by the executor, for overage scheduling); the
// balance is what an operator looks for on the account card.
func TestParseCodexCredits(t *testing.T) {
	body := `{"credits":{"has_credits":true,"unlimited":false,"balance":59514.92}}`
	got := parseCodexCredits(gjson.Get(body, "credits"))
	if got == nil {
		t.Fatal("parseCodexCredits returned nil for a credits object")
	}
	if !got.HasBalance || got.Balance != 59514.92 {
		t.Fatalf("balance = %v (has=%v), want 59514.92", got.Balance, got.HasBalance)
	}
	if !got.HasCredits || got.Unlimited {
		t.Fatalf("has_credits/unlimited = %v/%v, want true/false", got.HasCredits, got.Unlimited)
	}
}

// "0 credits" and "no credits field" are different states: the first must keep
// a balance so the card can show 0, the second must leave the stored value
// alone rather than overwrite it with a zero.
func TestParseCodexCreditsDistinguishesZeroFromAbsent(t *testing.T) {
	zero := parseCodexCredits(gjson.Parse(`{"has_credits":false,"unlimited":false,"balance":0}`))
	if zero == nil || !zero.HasBalance || zero.Balance != 0 {
		t.Fatalf("zero balance = %+v, want has_balance with 0", zero)
	}
	if absent := parseCodexCredits(gjson.Parse(`{}`)); absent != nil {
		t.Fatalf("empty credits object = %+v, want nil", absent)
	}
	if missing := parseCodexCredits(gjson.Result{}); missing != nil {
		t.Fatalf("missing credits = %+v, want nil", missing)
	}
}

// Codex's own menu wording is what the card should print, so the labels and
// values are copied verbatim instead of being re-derived from quotas.
func TestParseCodexUsageMenu(t *testing.T) {
	root := gjson.Parse(`{
		"ambient_usage": {"default": {"menu": {"rows": [
			{"label":"Weekly limit","value":{"text":"100% left","tone":"neutral"},"hover":{"text":"Resets in 6d 23h"}},
			{"label":"Credits","value":{"text":"59,515 credits"}},
			{"label":"","value":{}}
		]}}}
	}`)
	rows := parseCodexUsageMenu(root)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (the empty one is dropped): %+v", len(rows), rows)
	}
	if rows[0].Label != "Weekly limit" || rows[0].Value != "100% left" || rows[0].Hover != "Resets in 6d 23h" {
		t.Fatalf("first row = %+v", rows[0])
	}
	if rows[1].Label != "Credits" || rows[1].Value != "59,515 credits" || rows[1].Hover != "" {
		t.Fatalf("second row = %+v", rows[1])
	}
}

func TestParseCodexUsageMenuAbsent(t *testing.T) {
	if rows := parseCodexUsageMenu(gjson.Parse(`{"rate_limit":{}}`)); rows != nil {
		t.Fatalf("rows = %+v, want nil", rows)
	}
}

// Codex renders the balance as a decimal *string*; a value the probe cannot
// parse must leave has_balance false rather than silently reporting zero.
func TestParseCodexCreditsStringBalance(t *testing.T) {
	got := parseCodexCredits(gjson.Parse(`{"has_credits":true,"unlimited":false,"balance":"59514.9227660000"}`))
	if got == nil || !got.HasBalance {
		t.Fatalf("string balance = %+v, want has_balance", got)
	}
	if got.Balance != 59514.922766 {
		t.Fatalf("balance = %v, want 59514.922766", got.Balance)
	}
	if bad := parseCodexCredits(gjson.Parse(`{"has_credits":true,"balance":"n/a"}`)); bad == nil || bad.HasBalance {
		t.Fatalf("unparseable balance = %+v, want has_balance false", bad)
	}
}
