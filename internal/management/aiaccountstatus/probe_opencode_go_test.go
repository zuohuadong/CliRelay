package aiaccountstatus

import "testing"

// /zen/go/v1/usage reports the percentage *used* for three windows. The shared
// quota DTO carries remaining percent, which is what a card draws.
func TestParseOpenCodeGoUsage(t *testing.T) {
	body := []byte(`{"usage":{
		"rolling":{"status":"ok","percent":25,"resetsAt":"2026-12-03T15:45:52.376Z"},
		"weekly":{"status":"ok","percent":1,"resetsAt":"2026-12-07T00:00:00.000Z"},
		"monthly":{"status":"ok","percent":0,"resetsAt":"2027-01-01T08:39:08.000Z"}
	}}`)
	result, err := parseOpenCodeGoUsage(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(result.Quotas) != 3 {
		t.Fatalf("windows = %d, want 3: %+v", len(result.Quotas), result.Quotas)
	}
	byKey := map[string]float64{}
	for _, quota := range result.Quotas {
		if quota.Percent == nil {
			t.Fatalf("%s has no percent", quota.QuotaKey)
		}
		byKey[quota.QuotaKey] = *quota.Percent
		if quota.ResetAt == nil {
			t.Fatalf("%s has no reset time", quota.QuotaKey)
		}
	}
	if byKey["code_5h"] != 75 || byKey["code_week"] != 99 || byKey["code_month"] != 100 {
		t.Fatalf("remaining percent = %v, want 75/99/100 (used 25/1/0)", byKey)
	}
	if result.Quotas[0].WindowSeconds != 18000 || result.Quotas[1].WindowSeconds != 604800 {
		t.Fatalf("window seconds = %d/%d", result.Quotas[0].WindowSeconds, result.Quotas[1].WindowSeconds)
	}
}

func TestParseOpenCodeGoUsageSkipsAbsentWindows(t *testing.T) {
	result, err := parseOpenCodeGoUsage([]byte(`{"usage":{"weekly":{"percent":50}}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(result.Quotas) != 1 || result.Quotas[0].QuotaKey != "code_week" {
		t.Fatalf("quotas = %+v, want only code_week", result.Quotas)
	}
	if _, err := parseOpenCodeGoUsage([]byte(`{"usage":{}}`)); err == nil {
		t.Fatal("an empty usage payload must be an error, not an empty success")
	}
}
