package model

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// AccountPoolRuntimeOutcome records either the real transport dispatch boundary
// or a received HTTP status. The host reports 401 only after its one refresh
// attempt is exhausted. RetryAfter is parsed as a bounded hint, never stored.
// Neither quota policy nor generation capacity is managed by this writer.
type AccountPoolRuntimeOutcome struct {
	Dispatched bool
	StatusCode int
	RetryAfter string
}

// RecordAccountPoolRuntime applies evidence only to the exact encrypted source
// that authorized the request. Notes and capacity edits do not revoke that
// identity; manual disable, deletion, proxy edits and newer credentials do.
func RecordAccountPoolRuntime(ctx context.Context, expected *Account, outcome AccountPoolRuntimeOutcome) error {
	if expected == nil || expected.Id <= 0 || expected.Credentials == "" || expected.DeletedAt.Valid || expected.ProxyId != nil ||
		expected.Status != "active" || !expected.Schedulable ||
		!(expected.Platform == "anthropic" && (expected.Type == "oauth" || expected.Type == "setup-token") ||
			expected.Platform == "openai" && expected.Type == "oauth") ||
		outcome.Dispatched && outcome.StatusCode != 0 ||
		!outcome.Dispatched && (outcome.StatusCode < 100 || outcome.StatusCode > 599) {
		return ErrAccountInvalid
	}
	if ctx == nil || DB == nil {
		return ErrAccountStorage
	}
	if ctx.Err() != nil {
		return ErrAccountStorage
	}
	if !outcome.Dispatched && outcome.StatusCode != http.StatusUnauthorized &&
		outcome.StatusCode != http.StatusForbidden && outcome.StatusCode != http.StatusTooManyRequests && outcome.StatusCode < 500 {
		// A success never clears a newer failure or restores administrative state.
		return nil
	}

	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			// Acquire the writer before reading even with a deferred SQLite DSN.
			if tx.Model(&Account{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error != nil {
				return ErrAccountStorage
			}
		}
		var current Account
		if err := lockForUpdate(tx).First(&current, expected.Id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccountConflict
			}
			return ErrAccountStorage
		}
		// Compare envelope bytes in Go, not under MySQL's TEXT collation.
		if current.Credentials != expected.Credentials || current.Platform != expected.Platform || current.Type != expected.Type ||
			current.ImportData != expected.ImportData || current.Extra != expected.Extra || current.ExpiresAt != expected.ExpiresAt ||
			(current.ProxyId == nil) != (expected.ProxyId == nil) || current.ProxyId != nil && *current.ProxyId != *expected.ProxyId ||
			current.DeletedAt.Valid || current.Status != "active" || !current.Schedulable {
			return ErrAccountConflict
		}

		now := time.Now().Unix()
		updates := make(map[string]any)
		if outcome.Dispatched {
			if current.ExpiresAt > 0 && current.ExpiresAt <= now || current.RateLimitResetAt > now ||
				current.OverloadUntil > now || current.TempUnschedulableUntil > now {
				return ErrAccountConflict
			}
			// Quota observations serialize on this account identity too. Recheck
			// through the same transaction so a pause preceding this guarded
			// write is not hidden by the service's earlier admission snapshot.
			policy, _, policyErr := readAccountQuotaPolicy(tx, current.Id)
			if policyErr != nil {
				return ErrAccountStorage
			}
			if policy.AccountID != current.Id || policy.State != AccountQuotaStateActive {
				return ErrAccountConflict
			}
			updates["last_used_at"] = max(now, current.LastUsedAt)
		} else {
			switch outcome.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden:
				updates["status"] = "error"
				updates["error_message"] = "Account authentication failed"
			case http.StatusTooManyRequests:
				resetAt := now + 60
				if hint := strings.TrimSpace(outcome.RetryAfter); len(hint) <= 256 {
					if seconds, err := strconv.ParseInt(hint, 10, 64); err == nil && seconds > 0 {
						resetAt = now + min(seconds, int64(86400))
					} else if at, err := http.ParseTime(hint); err == nil && at.Unix() > now {
						resetAt = min(at.Unix(), now+86400)
					}
				}
				updates["rate_limited_at"] = max(now, current.RateLimitedAt)
				updates["rate_limit_reset_at"] = max(resetAt, current.RateLimitResetAt)
				updates["error_message"] = "Account rate limit exceeded"
			case 529:
				updates["overload_until"] = max(now+300, current.OverloadUntil)
				updates["error_message"] = "Account is temporarily overloaded"
			default:
				updates["temp_unschedulable_until"] = max(now+60, current.TempUnschedulableUntil)
				updates["temp_unschedulable_reason"] = "Account upstream service is temporarily unavailable"
				updates["error_message"] = "Account upstream service is temporarily unavailable"
			}
		}
		// Keep all unrelated metadata, quota observations and manual scheduling
		// fields. Zero affected rows on MySQL can be an identical same-second write.
		if tx.Model(&current).Updates(updates).Error != nil {
			return ErrAccountStorage
		}
		return nil
	})
	if errors.Is(err, ErrAccountConflict) {
		return ErrAccountConflict
	}
	if err != nil {
		return ErrAccountStorage
	}
	return nil
}
