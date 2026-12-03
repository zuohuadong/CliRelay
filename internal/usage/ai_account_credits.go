package usage

import (
	"encoding/json"
	"strings"
)

// CreditBalance is what a Codex account's usage payload says about the credits
// that keep it working after its plan windows are spent.
//
// Codex answers `credits: {balance, has_credits, unlimited}` on
// backend-api/wham/usage. Until now only has_credits/unlimited reached the
// scheduler (see internal/runtime/executor/codex_rate_limits.go) and the number
// itself was dropped, so the panel could show nothing about credits even though
// the account card is where an operator looks when a plan is exhausted.
type CreditBalance struct {
	// Balance is the remaining credit count. HasBalance separates "0 credits"
	// from "the upstream did not say", which the card renders differently.
	Balance    float64 `json:"balance"`
	HasBalance bool    `json:"has_balance"`
	HasCredits bool    `json:"has_credits"`
	Unlimited  bool    `json:"unlimited"`
}

// MenuRow is one line of the usage menu the provider itself would draw.
//
// Keeping the provider's own label/value pair means the card can show
// "Credits 59,515 credits" and "Weekly limit 100% left" exactly as Codex does,
// instead of inventing a second vocabulary for the same numbers.
type MenuRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Hover string `json:"hover,omitempty"`
}

// EncodeCredits renders a balance for the credits_json column. An empty string
// means the provider said nothing this time, which stores as NULL.
func EncodeCredits(credits *CreditBalance) (string, error) {
	if credits == nil {
		return "", nil
	}
	data, err := json.Marshal(credits)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func DecodeCredits(raw string) *CreditBalance {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var credits CreditBalance
	if err := json.Unmarshal([]byte(raw), &credits); err != nil {
		return nil
	}
	return &credits
}

func EncodeMenuRows(rows []MenuRow) (string, error) {
	if len(rows) == 0 {
		return "[]", nil
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func DecodeMenuRows(raw string) []MenuRow {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var rows []MenuRow
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
	}
	return rows
}
