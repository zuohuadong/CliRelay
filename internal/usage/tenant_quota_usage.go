package usage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// Tenant-wide quota usage.
//
// Every rollup row already carries tenant_id, so a tenant's total usage is the
// sum over all subjects (keys, end users, shared account subjects) of that
// tenant. The 5h anchor is stored like a subject anchor under subject_type
// "tenant"; day/week/month use the same calendar windows and lifetime uses the
// lifetime bucket as account and key snapshots do.

const periodResetSubjectTenant = "tenant"

// QueryTenantQuotaUsageSnapshot returns one tenant's usage matrix.
func QueryTenantQuotaUsageSnapshot(tenantID string) (QuotaUsageSnapshot, error) {
	values, err := QueryTenantQuotaUsageSnapshotsAt([]string{tenantID}, time.Now())
	if err != nil {
		return QuotaUsageSnapshot{}, err
	}
	return values[strings.TrimSpace(tenantID)], nil
}

// QueryTenantQuotaUsageSnapshotsAt returns usage snapshots for several tenants.
func QueryTenantQuotaUsageSnapshotsAt(tenantIDs []string, now time.Time) (map[string]QuotaUsageSnapshot, error) {
	db := getReadDB()
	if db == nil {
		return nil, ErrQuotaUsageUnavailable
	}
	clean := make([]string, 0, len(tenantIDs))
	for _, id := range dedupeExactStrings(tenantIDs) {
		if id = strings.TrimSpace(id); id != "" {
			clean = append(clean, id)
		}
	}
	out := make(map[string]QuotaUsageSnapshot, len(clean))
	if len(clean) == 0 {
		return out, nil
	}
	keys := PeriodWindowKeysAt(now, getUsageLocation())
	from := keys.MonthFrom
	if keys.WeekFrom < from {
		from = keys.WeekFrom
	}
	for _, tenantID := range clean {
		snapshot := QuotaUsageSnapshot{Models: map[string]quota.Matrix{}}
		var dayCost, weekCost, monthCost, dayReq, weekReq, monthReq, dayTok, weekTok, monthTok float64
		err := db.QueryRow(`
			SELECT
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN cost_total ELSE 0 END), 0),
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN cost_total ELSE 0 END), 0),
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN cost_total ELSE 0 END), 0),
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN request_count ELSE 0 END), 0),
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN request_count ELSE 0 END), 0),
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN request_count ELSE 0 END), 0),
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN total_tokens ELSE 0 END), 0),
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN total_tokens ELSE 0 END), 0),
			  COALESCE(SUM(CASE WHEN bucket_start >= ? THEN total_tokens ELSE 0 END), 0)
			  FROM usage_rollup_buckets
			 WHERE tenant_id = ? AND bucket_kind = ? AND bucket_start >= ? AND bucket_start < ?
		`, keys.Day, keys.WeekFrom, keys.MonthFrom,
			keys.Day, keys.WeekFrom, keys.MonthFrom,
			keys.Day, keys.WeekFrom, keys.MonthFrom,
			normalizeTenantID(tenantID), rollupBucketDay, from, keys.DayTo,
		).Scan(&dayCost, &weekCost, &monthCost, &dayReq, &weekReq, &monthReq, &dayTok, &weekTok, &monthTok)
		if err != nil {
			return nil, fmt.Errorf("%w: query tenant day usage: %v", ErrQuotaUsageUnavailable, err)
		}
		snapshot.Total.Set(quota.MetricCost, quota.PeriodDay, dayCost)
		snapshot.Total.Set(quota.MetricCost, quota.PeriodWeek, weekCost)
		snapshot.Total.Set(quota.MetricCost, quota.PeriodMonth, monthCost)
		snapshot.Total.Set(quota.MetricRequests, quota.PeriodDay, dayReq)
		snapshot.Total.Set(quota.MetricRequests, quota.PeriodWeek, weekReq)
		snapshot.Total.Set(quota.MetricRequests, quota.PeriodMonth, monthReq)
		snapshot.Total.Set(quota.MetricTokens, quota.PeriodDay, dayTok)
		snapshot.Total.Set(quota.MetricTokens, quota.PeriodWeek, weekTok)
		snapshot.Total.Set(quota.MetricTokens, quota.PeriodMonth, monthTok)

		var lifeCost, lifeReq, lifeTok float64
		if err := db.QueryRow(`
			SELECT COALESCE(SUM(cost_total), 0), COALESCE(SUM(request_count), 0), COALESCE(SUM(total_tokens), 0)
			  FROM usage_rollup_buckets
			 WHERE tenant_id = ? AND bucket_kind = ?
		`, normalizeTenantID(tenantID), rollupBucketLifetime).Scan(&lifeCost, &lifeReq, &lifeTok); err != nil {
			return nil, fmt.Errorf("%w: query tenant lifetime usage: %v", ErrQuotaUsageUnavailable, err)
		}
		snapshot.Total.Set(quota.MetricCost, quota.PeriodLifetime, lifeCost)
		snapshot.Total.Set(quota.MetricRequests, quota.PeriodLifetime, lifeReq)
		snapshot.Total.Set(quota.MetricTokens, quota.PeriodLifetime, lifeTok)

		anchor := ""
		err = db.QueryRow(`
			SELECT window_start FROM period_window_anchors
			 WHERE tenant_id = ? AND subject_type = ? AND subject_id = ? AND period = ? AND window_start > ?
		`, normalizeTenantID(tenantID), periodResetSubjectTenant, normalizeTenantID(tenantID),
			string(quota.PeriodFiveHour), fiveHourExpiryThreshold(now)).Scan(&anchor)
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !isMissingTenantQuotaTableError(err) {
			return nil, fmt.Errorf("%w: query tenant 5h anchor: %v", ErrQuotaUsageUnavailable, err)
		}
		if strings.TrimSpace(anchor) != "" {
			var fiveCost, fiveReq, fiveTok float64
			if err := db.QueryRow(`
				SELECT COALESCE(SUM(cost_total), 0), COALESCE(SUM(request_count), 0), COALESCE(SUM(total_tokens), 0)
				  FROM usage_rollup_buckets
				 WHERE tenant_id = ? AND bucket_kind = ? AND bucket_start >= ? AND bucket_start < ?
			`, normalizeTenantID(tenantID), rollupBucketQuotaMinuteUTC, anchor, keys.FiveHourTo).Scan(&fiveCost, &fiveReq, &fiveTok); err != nil {
				return nil, fmt.Errorf("%w: query tenant 5h usage: %v", ErrQuotaUsageUnavailable, err)
			}
			snapshot.Total.Set(quota.MetricCost, quota.PeriodFiveHour, fiveCost)
			snapshot.Total.Set(quota.MetricRequests, quota.PeriodFiveHour, fiveReq)
			snapshot.Total.Set(quota.MetricTokens, quota.PeriodFiveHour, fiveTok)
			if start, parsed := parseQuotaMinuteKey(anchor); parsed {
				snapshot.FiveHourWindowStart = start
			}
		}
		out[tenantID] = snapshot
	}
	return out, nil
}

func isMissingTenantQuotaTableError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such table") ||
		strings.Contains(message, "does not exist") ||
		strings.Contains(message, "undefined table")
}
