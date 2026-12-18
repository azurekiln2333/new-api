package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Ops monitoring storage. Every table here is read or written out of band by
// the admin ops API and the singleton ops system task; nothing in the relay
// request path touches these tables or adds a per-request observer.

const (
	OpsAlertRuleKindErrorRate       = "error_rate"
	OpsAlertRuleKindP95Latency      = "p95_latency"
	OpsAlertRuleKindCPUPressure     = "cpu_pressure"
	OpsAlertRuleKindChannelDown     = "channel_unavailable"
	OpsAlertCompareGreater          = "gt"
	OpsAlertChannelWebhook          = "webhook"
	OpsAlertChannelEmail            = "email"
	OpsAlertStatusFiring            = "firing"
	OpsAlertStatusResolved          = "resolved"
	OpsAlertNotificationPending     = "pending"
	OpsAlertNotificationSending     = "sending"
	OpsAlertNotificationDelivered   = "delivered"
	OpsAlertNotificationFailed      = "failed"
	OpsAlertNotificationDead        = "dead"
	OpsAlertMaxRules                = 100
	OpsAlertMaxCooldownSeconds      = 7 * 24 * 3600
	OpsAlertMaxWindowSeconds        = 24 * 3600
	OpsAlertMinWindowSeconds        = 60
	OpsAlertEvaluateIntervalSeconds = 60
	OpsAlertMaxAttempts             = 5
	// OpsDigestRecipientMaxAttempts bounds each digest recipient's own failed
	// attempts. The digest stays pending while any untried recipient remains.
	OpsDigestRecipientMaxAttempts  = OpsAlertMaxAttempts
	OpsAlertNotificationLeaseSec   = 120
	OpsEventRetentionOptionKey     = "ops_setting.event_retention_days"
	OpsSystemLogRetentionOptionKey = "ops_setting.system_log_retention_days"
	OpsLogBufferOptionKey          = "ops_setting.system_log_capacity"
	OpsReportEnabledOptionKey      = "ops_setting.report_enabled"
	OpsReportFrequencyOptionKey    = "ops_setting.report_frequency"
	OpsReportRecipientOptionKey    = "ops_setting.report_recipient"
	OpsDigestInterval              = 24 * 3600
	OpsMaxEventRetentionDays       = 365
	OpsMaxSystemLogRetentionDays   = 90
	OpsMinSystemLogRetentionDays   = 1
	OpsMaxSystemLogCapacity        = 5000
	OpsMinSystemLogCapacity        = 100
	OpsMaxSystemLogEntryBytes      = 2048
	OpsMaxDeliveredDigestsPerTask  = 500
)

var ErrOpsInput = errors.New("invalid ops monitor input")

// OpsAlertRule is an admin-authored threshold rule. Evaluation is driven by
// the singleton ops system task; the firing state is kept in the rule row so
// cooldown and deduplication survive restarts without an external lock.
type OpsAlertRule struct {
	ID                 int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	Name               string  `gorm:"type:varchar(128);not null" json:"name"`
	Kind               string  `gorm:"type:varchar(32);not null;index" json:"kind"`
	Threshold          float64 `gorm:"not null" json:"threshold"`
	WindowSeconds      int     `gorm:"not null" json:"window_seconds"`
	CooldownSeconds    int     `gorm:"not null" json:"cooldown_seconds"`
	ChannelID          int64   `gorm:"type:bigint;not null;default:0" json:"channel_id"`
	NotifyChannel      string  `gorm:"type:varchar(16);not null" json:"notify_channel"`
	NotifyTarget       string  `gorm:"type:text;not null" json:"notify_target"`
	NotifySecret       string  `gorm:"type:text;not null" json:"-"`
	Enabled            bool    `gorm:"not null" json:"enabled"`
	Status             string  `gorm:"type:varchar(16);not null;default:''" json:"status"`
	LastTriggeredAt    int64   `gorm:"type:bigint;not null;default:0" json:"last_triggered_at"`
	LastEvaluatedAt    int64   `gorm:"type:bigint;not null;default:0" json:"last_evaluated_at"`
	LastObservedValue  float64 `gorm:"not null;default:0" json:"last_observed_value"`
	LastObservedValid  bool    `gorm:"column:last_observed_valid;not null;default:false" json:"-"`
	LastObservedDetail string  `gorm:"type:text;not null" json:"last_observed_detail"`
	Revision           int64   `gorm:"type:bigint;not null;default:1" json:"revision"`
	CreatedBy          int     `gorm:"type:int;not null;default:0" json:"created_by"`
	UpdatedBy          int     `gorm:"type:int;not null;default:0" json:"updated_by"`
	CreatedAt          int64   `gorm:"type:bigint;not null;default:0" json:"created_at"`
	UpdatedAt          int64   `gorm:"type:bigint;not null;default:0" json:"updated_at"`
}

func (OpsAlertRule) TableName() string { return "ops_alert_rules" }

// OpsAlertRuleView is the admin-facing projection. The webhook secret and
// email recipient are never returned; only whether a secret exists.
type OpsAlertRuleView struct {
	OpsAlertRule
	HasSecret   bool   `json:"has_secret"`
	HasTarget   bool   `json:"has_target"`
	SecretValue string `json:"-"`
	TargetValue string `json:"-"`
}

// AdminOpsAlertRuleView strips the secret and target material from a rule and
// reports whether they exist. The admin API never serializes OpsAlertRule directly.
func AdminOpsAlertRuleView(rule OpsAlertRule) OpsAlertRuleView {
	view := OpsAlertRuleView{OpsAlertRule: rule, HasSecret: rule.NotifySecret != "", HasTarget: rule.NotifyTarget != ""}
	view.OpsAlertRule.NotifySecret = ""
	view.OpsAlertRule.NotifyTarget = ""
	return view
}

type OpsAlertEvent struct {
	ID             int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	RuleID         int64   `gorm:"type:bigint;not null;index" json:"rule_id"`
	RuleRevision   int64   `gorm:"type:bigint;not null" json:"rule_revision"`
	DedupKey       string  `gorm:"type:char(64);not null;uniqueIndex:ux_ops_alert_event_dedup" json:"-"`
	Kind           string  `gorm:"type:varchar(32);not null" json:"kind"`
	Status         string  `gorm:"type:varchar(16);not null" json:"status"`
	ObservedValue  float64 `gorm:"not null" json:"observed_value"`
	Threshold      float64 `gorm:"not null" json:"threshold"`
	WindowSeconds  int     `gorm:"not null" json:"window_seconds"`
	Detail         string  `gorm:"type:text;not null" json:"detail"`
	TriggeredAt    int64   `gorm:"type:bigint;not null;index" json:"triggered_at"`
	ResolvedAt     int64   `gorm:"type:bigint;not null;default:0" json:"resolved_at"`
	LastObservedAt int64   `gorm:"type:bigint;not null;default:0" json:"last_observed_at"`
}

func (OpsAlertEvent) TableName() string { return "ops_alert_events" }

// OpsAlertNotification is the durable outbox for one alert event delivery.
// Delivery attempts are leased by the ops task; bounded retries end in dead.
type OpsAlertNotification struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	EventID     int64  `gorm:"type:bigint;not null;uniqueIndex:ux_ops_alert_notification_event" json:"event_id"`
	Channel     string `gorm:"type:varchar(16);not null" json:"channel"`
	Target      string `gorm:"type:text;not null" json:"-"`
	Secret      string `gorm:"type:text;not null" json:"-"`
	Status      string `gorm:"type:varchar(16);not null;index" json:"status"`
	Attempts    int    `gorm:"not null;default:0" json:"attempts"`
	NextRetryAt int64  `gorm:"type:bigint;not null;default:0" json:"next_retry_at"`
	ClaimedBy   string `gorm:"type:varchar(64);not null;default:''" json:"-"`
	ClaimedAt   int64  `gorm:"type:bigint;not null;default:0" json:"-"`
	LastError   string `gorm:"type:varchar(64);not null;default:''" json:"last_error"`
	DeliveredAt int64  `gorm:"type:bigint;not null;default:0" json:"delivered_at"`
	CreatedAt   int64  `gorm:"type:bigint;not null" json:"created_at"`
	UpdatedAt   int64  `gorm:"type:bigint;not null" json:"updated_at"`
}

func (OpsAlertNotification) TableName() string { return "ops_alert_notifications" }

type OpsDigest struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	Frequency   string `gorm:"type:varchar(16);not null" json:"frequency"`
	PeriodStart int64  `gorm:"type:bigint;not null" json:"period_start"`
	PeriodEnd   int64  `gorm:"type:bigint;not null" json:"period_end"`
	DedupKey    string `gorm:"type:char(64);not null;uniqueIndex:ux_ops_digest_dedup" json:"-"`
	Status      string `gorm:"type:varchar(16);not null" json:"status"`
	Attempts    int    `gorm:"not null;default:0" json:"attempts"`
	NextRetryAt int64  `gorm:"type:bigint;not null;default:0" json:"next_retry_at"`
	Body        string `gorm:"type:text;not null" json:"-"`
	LastError   string `gorm:"type:varchar(64);not null;default:''" json:"last_error"`
	DeliveredAt int64  `gorm:"type:bigint;not null;default:0" json:"delivered_at"`
	Target      string `gorm:"type:text;not null" json:"-"`
	// SucceededTargets tracks recipients already delivered in a multi-recipient
	// digest, so a retry skips them and continues with the remaining ones. It
	// is stored as a JSON array: PostgreSQL TEXT rejects NUL bytes, so a
	// concatenated string would lose every recipient after the first.
	SucceededTargets string `gorm:"type:text" json:"-"`
	// FailedTargets tracks recipients that failed in an earlier attempt. The
	// next round sends the never-tried recipients first and returns to these
	// only when no untried recipient is left, so one always-hanging address
	// cannot keep blocking the rest of the list or newer digests. It is a JSON
	// object mapping recipient address to that recipient's failed attempt count:
	// each recipient has its own retry budget, so one permanently failing
	// address never marks the whole digest dead while other recipients are still
	// undelivered.
	FailedTargets string `gorm:"type:text" json:"-"`
	// ClaimedBy is the lease token of the runner that currently owns a sending
	// digest. Release, progress and finish all check the same token, so a
	// stale claimer resuming after another runner reclaimed the lease cannot
	// reset or overwrite the new runner's progress. The token is short and
	// per-claim random (never derived from NODE_NAME), so a long node name can
	// never overflow the varchar(64) lease column.
	ClaimedBy string `gorm:"type:varchar(64);not null;default:''" json:"-"`
	CreatedAt int64  `gorm:"type:bigint;not null" json:"created_at"`
	UpdatedAt int64  `gorm:"type:bigint;not null" json:"updated_at"`
}

func (OpsDigest) TableName() string { return "ops_digests" }

func MigrateOpsMonitor(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	return db.AutoMigrate(&OpsAlertRule{}, &OpsAlertEvent{}, &OpsAlertNotification{}, &OpsDigest{})
}

func normalizeOpsAlertRule(rule *OpsAlertRule) error {
	rule.Name = strings.TrimSpace(rule.Name)
	rule.NotifyTarget = strings.TrimSpace(rule.NotifyTarget)
	if rule.Name == "" || len(rule.Name) > 128 {
		return ErrOpsInput
	}
	switch rule.Kind {
	case OpsAlertRuleKindErrorRate, OpsAlertRuleKindP95Latency, OpsAlertRuleKindCPUPressure, OpsAlertRuleKindChannelDown:
	default:
		return ErrOpsInput
	}
	if math.IsNaN(rule.Threshold) || math.IsInf(rule.Threshold, 0) {
		return ErrOpsInput
	}
	switch rule.Kind {
	case OpsAlertRuleKindErrorRate:
		if rule.Threshold <= 0 || rule.Threshold > 100 {
			return ErrOpsInput
		}
	case OpsAlertRuleKindP95Latency:
		if rule.Threshold <= 0 || rule.Threshold > 3_600_000 {
			return ErrOpsInput
		}
	case OpsAlertRuleKindCPUPressure:
		if rule.Threshold <= 0 || rule.Threshold > 100 {
			return ErrOpsInput
		}
	case OpsAlertRuleKindChannelDown:
		if rule.Threshold < 0 || rule.Threshold > 100 {
			return ErrOpsInput
		}
		if rule.ChannelID <= 0 {
			return ErrOpsInput
		}
	}
	if rule.Kind != OpsAlertRuleKindChannelDown {
		rule.ChannelID = 0
	}
	if rule.WindowSeconds < OpsAlertMinWindowSeconds || rule.WindowSeconds > OpsAlertMaxWindowSeconds {
		return ErrOpsInput
	}
	if rule.CooldownSeconds < 0 || rule.CooldownSeconds > OpsAlertMaxCooldownSeconds {
		return ErrOpsInput
	}
	if rule.NotifyChannel != OpsAlertChannelWebhook && rule.NotifyChannel != OpsAlertChannelEmail {
		return ErrOpsInput
	}
	if rule.NotifyTarget == "" || len(rule.NotifyTarget) > 2048 {
		return ErrOpsInput
	}
	if rule.NotifyChannel == OpsAlertChannelEmail && !validOpsEmailTarget(rule.NotifyTarget) {
		return ErrOpsInput
	}
	if len(rule.NotifySecret) > 512 {
		return ErrOpsInput
	}
	if rule.Status != OpsAlertStatusFiring {
		rule.Status = ""
	}
	return nil
}

func validOpsEmailTarget(value string) bool {
	if strings.ContainsAny(value, "\r\n\t ;<>,:\"") {
		return false
	}
	local, domain, ok := strings.Cut(value, "@")
	return ok && local != "" && domain != "" && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".") && strings.Contains(domain, ".")
}

// ListOpsAlertRules returns all rules ordered by id. Secret values stay in
// memory only for the evaluator; the admin projection is built by the caller.
func ListOpsAlertRules(ctx context.Context) ([]OpsAlertRule, error) {
	if ctx == nil || DB == nil {
		return nil, ErrOpsInput
	}
	var rules []OpsAlertRule
	err := DB.WithContext(ctx).Order("id").Limit(OpsAlertMaxRules).Find(&rules).Error
	return rules, err
}

func GetOpsAlertRule(ctx context.Context, id int64) (OpsAlertRule, error) {
	var rule OpsAlertRule
	if ctx == nil || DB == nil || id <= 0 {
		return rule, ErrOpsInput
	}
	err := DB.WithContext(ctx).Where("id = ?", id).Take(&rule).Error
	return rule, err
}

func CreateOpsAlertRule(ctx context.Context, rule *OpsAlertRule) error {
	if ctx == nil || DB == nil || rule == nil {
		return ErrOpsInput
	}
	now := time.Now().Unix()
	rule.ID = 0
	rule.Revision = 1
	rule.CreatedAt, rule.UpdatedAt = now, now
	rule.LastTriggeredAt, rule.LastEvaluatedAt = 0, 0
	rule.Status = ""
	if err := normalizeOpsAlertRule(rule); err != nil {
		return err
	}
	var count int64
	if err := DB.WithContext(ctx).Model(&OpsAlertRule{}).Count(&count).Error; err != nil {
		return err
	}
	if count >= OpsAlertMaxRules {
		return ErrOpsInput
	}
	return DB.WithContext(ctx).Create(rule).Error
}

// UpdateOpsAlertRule applies a full replacement to an existing rule and
// bumps the revision so an event firing against the old definition is not
// silently attributed to the new one.
func UpdateOpsAlertRule(ctx context.Context, previous, next *OpsAlertRule) error {
	if ctx == nil || DB == nil || previous == nil || next == nil || previous.ID <= 0 {
		return ErrOpsInput
	}
	next.ID = previous.ID
	next.CreatedBy = previous.CreatedBy
	next.CreatedAt = previous.CreatedAt
	next.UpdatedAt = time.Now().Unix()
	next.Revision = previous.Revision + 1
	next.LastTriggeredAt = previous.LastTriggeredAt
	next.LastEvaluatedAt = previous.LastEvaluatedAt
	next.LastObservedValue = previous.LastObservedValue
	next.LastObservedValid = previous.LastObservedValid
	next.LastObservedDetail = previous.LastObservedDetail
	next.Status = previous.Status
	if err := normalizeOpsAlertRule(next); err != nil {
		return err
	}
	result := DB.WithContext(ctx).Model(&OpsAlertRule{}).Where("id = ? AND revision = ?", previous.ID, previous.Revision).
		Updates(map[string]any{
			"name": next.Name, "kind": next.Kind, "threshold": next.Threshold, "window_seconds": next.WindowSeconds,
			"cooldown_seconds": next.CooldownSeconds, "channel_id": next.ChannelID, "notify_channel": next.NotifyChannel,
			"notify_target": next.NotifyTarget, "notify_secret": next.NotifySecret, "enabled": next.Enabled,
			"revision": next.Revision, "updated_by": next.UpdatedBy, "updated_at": next.UpdatedAt,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrOpsInput
	}
	return nil
}

func DeleteOpsAlertRule(ctx context.Context, id int64) (bool, error) {
	if ctx == nil || DB == nil || id <= 0 {
		return false, ErrOpsInput
	}
	result := DB.WithContext(ctx).Where("id = ?", id).Delete(&OpsAlertRule{})
	return result.RowsAffected == 1, result.Error
}

// SetOpsAlertRuleEnabled toggles only the enabled flag without touching the
// revision that identifies the evaluated rule definition.
func SetOpsAlertRuleEnabled(ctx context.Context, id int64, enabled bool, actor int) error {
	if ctx == nil || DB == nil || id <= 0 {
		return ErrOpsInput
	}
	result := DB.WithContext(ctx).Model(&OpsAlertRule{}).Where("id = ?", id).
		Updates(map[string]any{"enabled": enabled, "updated_by": actor, "updated_at": time.Now().Unix()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrOpsInput
	}
	return nil
}

// OpsAlertEventDedupKey identifies one cooldown occurrence for a rule. A new
// occurrence after cooldown gets a different key, which is what enforces the
// cross-node dedup and cooldown together with the unique index.
func OpsAlertEventDedupKey(ruleID, revision int64, triggeredAt int64, kind string) string {
	return sha256HexString(strconv.FormatInt(ruleID, 10), ":", strconv.FormatInt(revision, 10), ":",
		strconv.FormatInt(triggeredAt, 10), ":", kind)
}

// RecordOpsAlertTrigger atomically claims the firing state of the currently
// enabled rule revision and, only when that claim succeeds, records the event
// and enqueues its notification.
//
// Concurrency: two evaluators can observe the same rule before either writes.
// The conditional claim (enabled = true, revision = ?, status != firing or
// last_triggered_at outside the cooldown window) lets exactly one of them
// transition the rule to firing; the loser sees RowsAffected == 0 and returns
// created == 0 without enqueueing anything. A rule disabled or deleted while
// the evaluation was in flight also fails the claim, so a stale evaluation can
// never enqueue a notification.
func RecordOpsAlertTrigger(ctx context.Context, event *OpsAlertEvent, rule *OpsAlertRule, now int64) (int64, error) {
	if ctx == nil || DB == nil || event == nil || rule == nil {
		return 0, ErrOpsInput
	}
	cooldownStart := now - int64(rule.CooldownSeconds)
	created := int64(0)
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		claim := tx.Model(&OpsAlertRule{}).
			Where("id = ? AND revision = ? AND enabled = ?", rule.ID, rule.Revision, true).
			Where("status <> ? OR last_triggered_at <= ? OR last_triggered_at = 0", OpsAlertStatusFiring, cooldownStart).
			Updates(map[string]any{
				"status": OpsAlertStatusFiring, "last_triggered_at": now,
				"last_evaluated_at": now, "last_observed_value": event.ObservedValue,
				"last_observed_valid": true, "last_observed_detail": event.Detail,
			})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected != 1 {
			// Another evaluator already fired this revision, the rule is in
			// cooldown, or it was disabled/deleted mid-evaluation.
			return nil
		}
		event.RuleID = rule.ID
		event.RuleRevision = rule.Revision
		event.Status = OpsAlertStatusFiring
		if event.TriggeredAt == 0 {
			event.TriggeredAt = now
		}
		event.LastObservedAt = now
		if event.DedupKey == "" {
			event.DedupKey = OpsAlertEventDedupKey(rule.ID, rule.Revision, event.TriggeredAt, event.Kind)
		}
		if err := tx.Create(event).Error; err != nil {
			return err
		}
		notification := OpsAlertNotification{
			EventID: event.ID, Channel: rule.NotifyChannel, Target: rule.NotifyTarget, Secret: rule.NotifySecret,
			Status: OpsAlertNotificationPending, NextRetryAt: now, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&notification).Error; err != nil {
			return err
		}
		created = event.ID
		return nil
	})
	return created, err
}

// UpdateOpsAlertRuleObservation persists the latest evaluated observation for
// a rule; it never changes the revision.
func UpdateOpsAlertRuleObservation(ctx context.Context, ruleID, revision int64, observed float64, valid bool, detail string, now int64) error {
	if ctx == nil || DB == nil || ruleID <= 0 {
		return ErrOpsInput
	}
	return DB.WithContext(ctx).Model(&OpsAlertRule{}).Where("id = ? AND revision = ?", ruleID, revision).
		Updates(map[string]any{
			"last_evaluated_at": now, "last_observed_value": observed,
			"last_observed_valid": valid, "last_observed_detail": detail,
		}).Error
}

// ResolveOpsAlertRule marks every still-firing event of the rule revision
// resolved when the rule recovers, and clears the rule's firing state. All
// writes run in one transaction: the conditional rule update is the claim, and
// a loser (RowsAffected == 0) re-reads inside the same transaction without
// opening a second connection, which would deadlock a single-connection
// SQLite pool while the write transaction is held.
func ResolveOpsAlertRule(ctx context.Context, ruleID, revision int64, observed float64, valid bool, detail string, now int64) error {
	if ctx == nil || DB == nil || ruleID <= 0 {
		return ErrOpsInput
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&OpsAlertRule{}).Where("id = ? AND revision = ? AND status = ?", ruleID, revision, OpsAlertStatusFiring).
			Updates(map[string]any{
				"status": OpsAlertStatusResolved, "last_evaluated_at": now, "last_observed_value": observed,
				"last_observed_valid": valid, "last_observed_detail": detail,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return tx.Model(&OpsAlertRule{}).Where("id = ? AND revision = ?", ruleID, revision).
				Updates(map[string]any{
					"last_evaluated_at": now, "last_observed_value": observed,
					"last_observed_valid": valid, "last_observed_detail": detail,
				}).Error
		}
		// Every firing event of this rule is closed, not only the current
		// revision's events: after a rule is edited its revision bumps but the
		// rule keeps firing, and the old version's events must resolve when the
		// rule recovers instead of staying firing forever.
		return tx.Model(&OpsAlertEvent{}).
			Where("rule_id = ? AND status = ?", ruleID, OpsAlertStatusFiring).
			Updates(map[string]any{"status": OpsAlertStatusResolved, "resolved_at": now, "last_observed_at": now}).Error
	})
}

// ClaimDueOpsAlertNotifications leases a bounded batch of due notifications.
// Stale leases (crashed worker) are reclaimed after the lease expires.
func ClaimDueOpsAlertNotifications(ctx context.Context, runnerID string, now int64, limit int) ([]OpsAlertNotification, error) {
	if ctx == nil || DB == nil || runnerID == "" || limit <= 0 {
		return nil, ErrOpsInput
	}
	if limit > 20 {
		limit = 20
	}
	var claimed []OpsAlertNotification
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := lockForUpdate(tx).
			Where("(status = ? AND next_retry_at <= ?) OR (status = ? AND claimed_at <= ?)",
				OpsAlertNotificationPending, now, OpsAlertNotificationSending, now-OpsAlertNotificationLeaseSec).
			Order("id").Limit(limit)
		if err := query.Find(&claimed).Error; err != nil {
			return err
		}
		// A conditional update per row keeps the claim correct on SQLite too,
		// where the locking clause is skipped: only the node whose update
		// matched the still-due state keeps the row.
		winners := claimed[:0]
		for i := range claimed {
			row := claimed[i]
			result := tx.Model(&OpsAlertNotification{}).
				Where("id = ? AND ((status = ? AND next_retry_at <= ?) OR (status = ? AND claimed_at <= ?))",
					row.ID, OpsAlertNotificationPending, now, OpsAlertNotificationSending, now-OpsAlertNotificationLeaseSec).
				Updates(map[string]any{"status": OpsAlertNotificationSending, "claimed_by": runnerID, "claimed_at": now, "updated_at": now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				continue
			}
			row.Status, row.ClaimedBy, row.ClaimedAt = OpsAlertNotificationSending, runnerID, now
			winners = append(winners, row)
		}
		claimed = winners
		return nil
	})
	return claimed, err
}

// ReleaseOpsAlertNotificationSending returns one claimed notification to
// pending without counting an attempt. It is used when the parent context
// expired before the attempt started: the notification never failed, so it
// must not lose one of its bounded retries.
func ReleaseOpsAlertNotificationSending(ctx context.Context, id int64, runnerID string) (bool, error) {
	if ctx == nil || DB == nil || id <= 0 || runnerID == "" {
		return false, ErrOpsInput
	}
	released := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&OpsAlertNotification{}).
			Where("id = ? AND status = ? AND claimed_by = ?", id, OpsAlertNotificationSending, runnerID).
			Updates(map[string]any{
				"status": OpsAlertNotificationPending, "claimed_by": "", "updated_at": common.GetTimestamp(),
			})
		if result.Error != nil {
			return result.Error
		}
		released = result.RowsAffected == 1
		return nil
	})
	return released, err
}

// FinishOpsAlertNotification completes one delivery attempt. Success marks it
// delivered; failure schedules a bounded retry with capped backoff or dead.
func FinishOpsAlertNotification(ctx context.Context, id int64, runnerID string, delivered bool, errCode string, now int64) error {
	if ctx == nil || DB == nil || id <= 0 {
		return ErrOpsInput
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row OpsAlertNotification
		if err := lockForUpdate(tx).Where("id = ?", id).Take(&row).Error; err != nil {
			return err
		}
		if row.Status != OpsAlertNotificationSending || row.ClaimedBy != runnerID {
			return nil
		}
		if delivered {
			return tx.Model(&OpsAlertNotification{}).Where("id = ?", id).Updates(map[string]any{
				"status": OpsAlertNotificationDelivered, "attempts": row.Attempts + 1, "delivered_at": now,
				"last_error": "", "claimed_by": "", "updated_at": now,
			}).Error
		}
		attempts := row.Attempts + 1
		status := OpsAlertNotificationPending
		var next int64
		if attempts >= OpsAlertMaxAttempts {
			status = OpsAlertNotificationDead
		} else {
			next = now + int64(backoffSeconds(attempts))
		}
		if len(errCode) > 64 {
			errCode = errCode[:64]
		}
		return tx.Model(&OpsAlertNotification{}).Where("id = ?", id).Updates(map[string]any{
			"status": status, "attempts": attempts, "next_retry_at": next, "last_error": errCode,
			"claimed_by": "", "updated_at": now,
		}).Error
	})
}

func backoffSeconds(attempts int) int {
	shift := min(max(attempts-1, 0), 6)
	return min(30<<shift, 3600)
}

type OpsAlertEventView struct {
	OpsAlertEvent
	RuleName string `json:"rule_name"`
}

type OpsAlertEventsPage struct {
	Items    []OpsAlertEventView `json:"items"`
	Total    int64               `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"page_size"`
}

func ListOpsAlertEvents(ctx context.Context, page, pageSize int, ruleID int64, status string) (OpsAlertEventsPage, error) {
	result := OpsAlertEventsPage{Items: []OpsAlertEventView{}, Page: page, PageSize: pageSize}
	if ctx == nil || DB == nil || page <= 0 || pageSize <= 0 || pageSize > 100 || page > 100000 {
		return result, ErrOpsInput
	}
	if status != "" && status != OpsAlertStatusFiring && status != OpsAlertStatusResolved {
		return result, ErrOpsInput
	}
	query := DB.WithContext(ctx).Model(&OpsAlertEvent{})
	if ruleID > 0 {
		query = query.Where("rule_id = ?", ruleID)
	}
	if status != "" {
		query = query.Where("status = ?", status)
	}
	if err := query.Count(&result.Total).Error; err != nil {
		return result, err
	}
	var events []OpsAlertEvent
	if err := query.Order("id desc").Limit(pageSize).Offset((page - 1) * pageSize).Find(&events).Error; err != nil {
		return result, err
	}
	rules := map[int64]string{}
	var ruleRows []OpsAlertRule
	if err := DB.WithContext(ctx).Select("id, name").Find(&ruleRows).Error; err == nil {
		for _, rule := range ruleRows {
			rules[rule.ID] = rule.Name
		}
	}
	for _, event := range events {
		result.Items = append(result.Items, OpsAlertEventView{OpsAlertEvent: event, RuleName: rules[event.RuleID]})
	}
	return result, nil
}

type OpsAlertNotificationView struct {
	ID          int64  `json:"id"`
	EventID     int64  `json:"event_id"`
	Channel     string `json:"channel"`
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	NextRetryAt int64  `json:"next_retry_at"`
	LastError   string `json:"last_error"`
	DeliveredAt int64  `json:"delivered_at"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

func ListOpsAlertNotifications(ctx context.Context, eventID int64) ([]OpsAlertNotificationView, error) {
	result := []OpsAlertNotificationView{}
	if ctx == nil || DB == nil {
		return result, ErrOpsInput
	}
	query := DB.WithContext(ctx).Model(&OpsAlertNotification{}).Order("id desc").Limit(200)
	if eventID > 0 {
		query = query.Where("event_id = ?", eventID)
	}
	var rows []OpsAlertNotification
	if err := query.Find(&rows).Error; err != nil {
		return result, err
	}
	for _, row := range rows {
		result = append(result, OpsAlertNotificationView{
			ID: row.ID, EventID: row.EventID, Channel: row.Channel, Status: row.Status, Attempts: row.Attempts,
			NextRetryAt: row.NextRetryAt, LastError: row.LastError, DeliveredAt: row.DeliveredAt,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		})
	}
	return result, nil
}

// CreateOpsDigestIfAbsent records a digest row when its dedup key is new.
func CreateOpsDigestIfAbsent(ctx context.Context, digest *OpsDigest) (bool, error) {
	if ctx == nil || DB == nil || digest == nil || digest.DedupKey == "" {
		return false, ErrOpsInput
	}
	created := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var exists int64
		if err := tx.Model(&OpsDigest{}).Where("dedup_key = ?", digest.DedupKey).Count(&exists).Error; err != nil {
			return err
		}
		if exists > 0 {
			return nil
		}
		digest.ID = 0
		digest.Status = OpsAlertNotificationPending
		digest.NextRetryAt = digest.CreatedAt
		if err := tx.Create(digest).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	return created, err
}

// ClaimDueOpsDigest leases the next due digest to runnerID. A compacted
// lease token is returned on the row; release, recipient progress and finish
// all require that token so a stale claimer can never touch a newer lease.
func ClaimDueOpsDigest(ctx context.Context, runnerID string, now int64) (OpsDigest, bool, error) {
	if ctx == nil || DB == nil || runnerID == "" {
		return OpsDigest{}, false, ErrOpsInput
	}
	var row OpsDigest
	found := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for range 100 {
			leaseCutoff := now - OpsAlertNotificationLeaseSec
			if err := lockForUpdate(tx).Model(&OpsDigest{}).
				Where("(status = ? AND next_retry_at <= ?) OR (status = ? AND updated_at <= ?)",
					OpsAlertNotificationPending, now, OpsAlertNotificationSending, leaseCutoff).
				Order("id").Take(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			result := tx.Model(&OpsDigest{}).
				Where("id = ? AND ((status = ? AND next_retry_at <= ?) OR (status = ? AND updated_at <= ?))",
					row.ID, OpsAlertNotificationPending, now, OpsAlertNotificationSending, leaseCutoff).
				Updates(map[string]any{"status": OpsAlertNotificationSending, "claimed_by": runnerID, "updated_at": now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				continue
			}
			row.Status = OpsAlertNotificationSending
			row.ClaimedBy = runnerID
			found = true
			return nil
		}
		return nil
	})
	return row, found, err
}

// FinishOpsDigest completes one digest delivery attempt for the lease held by
// runnerID. A stale or mismatched lease is ignored. Retries are counted per
// recipient: the digest only becomes dead once every undelivered recipient
// has exhausted its own bounded retry budget, so a permanently failing address
// never invalidates the delivery for recipients that were never tried. When
// the parent context was cut short after some recipients were already
// attempted, the caller passes attempted=true: the failures already observed
// in this round are kept and count as an attempt, while the never-tried
// recipients simply remain pending for the next round. The terminal state is
// always derived from the persisted per-recipient progress first: a release
// (attempted=false) never skips the final delivered/dead determination, so a
// round with no failure cannot leave an already-finished digest in pending.
func FinishOpsDigest(ctx context.Context, id int64, runnerID string, delivered bool, attempted bool, errCode string, now int64) error {
	if ctx == nil || DB == nil || id <= 0 || runnerID == "" {
		return ErrOpsInput
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row OpsDigest
		if err := lockForUpdate(tx).Where("id = ?", id).Take(&row).Error; err != nil {
			return err
		}
		if row.Status != OpsAlertNotificationSending || row.ClaimedBy != runnerID {
			return nil
		}
		if delivered {
			return tx.Model(&OpsDigest{}).Where("id = ? AND claimed_by = ?", id, runnerID).Updates(map[string]any{
				"status": OpsAlertNotificationDelivered, "attempts": row.Attempts + 1, "delivered_at": now, "last_error": "", "claimed_by": "", "updated_at": now,
			}).Error
		}
		succeeded := make(map[string]struct{})
		for _, target := range DeserializeOpsDigestTargets(row.SucceededTargets) {
			succeeded[target] = struct{}{}
		}
		failed := DeserializeOpsDigestFailedTargets(row.FailedTargets)
		remaining := false
		exhausted := false
		for _, recipient := range normalizeDigestTargets(row.Target) {
			if _, ok := succeeded[recipient]; ok {
				continue
			}
			if failed[recipient] >= OpsDigestRecipientMaxAttempts {
				exhausted = true
				continue
			}
			remaining = true
		}
		if !remaining {
			// Every recipient has been delivered or has exhausted its own retry
			// budget. Reach the terminal state even when this round had no
			// failure (or was released): a no-failure round that only delivered
			// the last healthy recipient must not leave the digest pending with
			// an expired next_retry_at, which would pin the head of the queue.
			status := OpsAlertNotificationDelivered
			if exhausted {
				status = OpsAlertNotificationDead
			}
			attempts := row.Attempts
			if attempted {
				attempts = row.Attempts + 1
			}
			if len(errCode) > 64 {
				errCode = errCode[:64]
			}
			updates := map[string]any{
				"status": status, "attempts": attempts, "next_retry_at": 0, "claimed_by": "", "updated_at": now,
			}
			if status == OpsAlertNotificationDelivered {
				updates["delivered_at"] = now
				updates["last_error"] = ""
			} else if attempted && errCode != "" {
				// Only a round that actually observed a failure may overwrite the
				// last_error. A no-failure round that delivered the last healthy
				// recipient keeps the previous failure reason (e.g. the timeout
				// that exhausted the other recipient) for the ops operators.
				updates["last_error"] = errCode
			}
			return tx.Model(&OpsDigest{}).Where("id = ? AND claimed_by = ?", id, runnerID).Updates(updates).Error
		}
		if !attempted {
			// Recipients remain and nothing was attempted before the parent
			// context expired: release the lease without consuming an attempt or
			// a retry backoff.
			return tx.Model(&OpsDigest{}).Where("id = ? AND claimed_by = ?", id, runnerID).Updates(map[string]any{
				"status": OpsAlertNotificationPending, "claimed_by": "", "updated_at": now,
			}).Error
		}
		attempts := row.Attempts + 1
		status := OpsAlertNotificationPending
		next := now + int64(backoffSeconds(attempts))
		if len(errCode) > 64 {
			errCode = errCode[:64]
		}
		updates := map[string]any{
			"status": status, "attempts": attempts, "next_retry_at": next, "last_error": errCode, "claimed_by": "", "updated_at": now,
		}
		return tx.Model(&OpsDigest{}).Where("id = ? AND claimed_by = ?", id, runnerID).Updates(updates).Error
	})
}

// MarkOpsDigestRecipientDelivered records that one recipient of a multi-recipient
// digest received the message. It is durable immediately so a retry after a
// partial failure skips already-delivered recipients and never resends to them.
// The update requires the lease held by runnerID; a stale claimer is ignored.
func MarkOpsDigestRecipientDelivered(ctx context.Context, id int64, runnerID string, recipient string, now int64) error {
	if ctx == nil || DB == nil || id <= 0 || runnerID == "" || recipient == "" {
		return ErrOpsInput
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row OpsDigest
		if err := lockForUpdate(tx).Where("id = ?", id).Take(&row).Error; err != nil {
			return err
		}
		if row.Status != OpsAlertNotificationSending || row.ClaimedBy != runnerID {
			return nil
		}
		succeeded := deserializeOpsDigestTargets(row.SucceededTargets)
		failed := DeserializeOpsDigestFailedTargets(row.FailedTargets)
		for _, existing := range succeeded {
			if existing == recipient {
				return nil
			}
		}
		succeeded = append(succeeded, recipient)
		delete(failed, recipient)
		return tx.Model(&OpsDigest{}).Where("id = ? AND claimed_by = ?", id, runnerID).Updates(map[string]any{
			"succeeded_targets": serializeOpsDigestTargets(succeeded),
			"failed_targets":    serializeOpsDigestFailedTargets(failed),
			"updated_at":        now,
		}).Error
	})
}

// MarkOpsDigestRecipientFailed records that one recipient failed in this lease
// and increments that recipient's own failed-attempt count. The count is kept
// per address (a JSON object) so the digest retry budget is per recipient: one
// permanently failing address cannot consume the whole digest's attempts and
// mark it dead while untried recipients remain. It requires the lease held by
// runnerID and is a no-op once the recipient already succeeded.
func MarkOpsDigestRecipientFailed(ctx context.Context, id int64, runnerID string, recipient string, now int64) error {
	if ctx == nil || DB == nil || id <= 0 || runnerID == "" || recipient == "" {
		return ErrOpsInput
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row OpsDigest
		if err := lockForUpdate(tx).Where("id = ?", id).Take(&row).Error; err != nil {
			return err
		}
		if row.Status != OpsAlertNotificationSending || row.ClaimedBy != runnerID {
			return nil
		}
		succeeded := deserializeOpsDigestTargets(row.SucceededTargets)
		for _, existing := range succeeded {
			if existing == recipient {
				return nil
			}
		}
		failed := DeserializeOpsDigestFailedTargets(row.FailedTargets)
		failed[recipient]++
		return tx.Model(&OpsDigest{}).Where("id = ? AND claimed_by = ?", id, runnerID).Updates(map[string]any{
			"failed_targets": serializeOpsDigestFailedTargets(failed), "updated_at": now,
		}).Error
	})
}

// DeserializeOpsDigestTargets decodes the JSON array of recipients already
// delivered for a digest. The encoding is the same on SQLite, MySQL and
// PostgreSQL (no NUL bytes).
func DeserializeOpsDigestTargets(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	var out []string
	if err := common.UnmarshalJsonStr(value, &out); err != nil {
		return nil
	}
	return out
}

func deserializeOpsDigestTargets(value string) []string {
	return DeserializeOpsDigestTargets(value)
}

// NewOpsLeaseToken returns a short, fixed-length, per-claim random lease token
// for the claimed_by column (varchar(64)). It never includes NODE_NAME, so a
// long node name cannot overflow the column on PostgreSQL or strict MySQL.
func NewOpsLeaseToken() string {
	return "ops-" + common.GetRandomString(24)
}

// normalizeDigestTargets splits a digest target list on commas and semicolons
// and collapses duplicate addresses (after trimming) keeping first order.
func normalizeDigestTargets(value string) []string {
	parts := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' })
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// DeserializeOpsDigestFailedTargets decodes the per-recipient failed-attempt
// counts stored as a JSON object. The encoding is the same on SQLite, MySQL
// and PostgreSQL (no NUL bytes).
func DeserializeOpsDigestFailedTargets(value string) map[string]int {
	out := map[string]int{}
	if strings.TrimSpace(value) == "" {
		return out
	}
	if err := common.UnmarshalJsonStr(value, &out); err != nil {
		return map[string]int{}
	}
	return out
}

func serializeOpsDigestFailedTargets(values map[string]int) string {
	if len(values) == 0 {
		return ""
	}
	encoded, err := common.Marshal(values)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func serializeOpsDigestTargets(values []string) string {
	if len(values) == 0 {
		return ""
	}
	encoded, err := common.Marshal(values)
	if err != nil {
		return ""
	}
	return string(encoded)
}

type OpsDigestView struct {
	ID          int64  `json:"id"`
	Frequency   string `json:"frequency"`
	PeriodStart int64  `json:"period_start"`
	PeriodEnd   int64  `json:"period_end"`
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	LastError   string `json:"last_error"`
	DeliveredAt int64  `json:"delivered_at"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

func ListOpsDigests(ctx context.Context, limit int) ([]OpsDigestView, error) {
	result := []OpsDigestView{}
	if ctx == nil || DB == nil {
		return result, ErrOpsInput
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var rows []OpsDigest
	if err := DB.WithContext(ctx).Order("id desc").Limit(limit).Find(&rows).Error; err != nil {
		return result, err
	}
	for _, row := range rows {
		result = append(result, OpsDigestView{
			ID: row.ID, Frequency: row.Frequency, PeriodStart: row.PeriodStart, PeriodEnd: row.PeriodEnd,
			Status: row.Status, Attempts: row.Attempts, LastError: row.LastError, DeliveredAt: row.DeliveredAt,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		})
	}
	return result, nil
}

// PurgeOpsMonitorData deletes alert events older than the retention cutoff and
// dead/delivered notifications or digests that are older than it. Disabled or
// zero retention keeps everything.
func PurgeOpsMonitorData(ctx context.Context, cutoff int64, limit int) (int64, error) {
	if ctx == nil || DB == nil || cutoff <= 0 || limit <= 0 || limit > 1000 {
		return 0, ErrOpsInput
	}
	var deleted int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Delete notifications of expired events first to keep them consistent.
		// Resolved events are purged whether or not their notification was ever
		// delivered, so a permanently failing webhook cannot pin history forever.
		var eventIDs []int64
		if err := tx.Model(&OpsAlertEvent{}).Where("triggered_at < ?", cutoff).
			Order("id").Limit(limit).Pluck("id", &eventIDs).Error; err != nil {
			return err
		}
		if len(eventIDs) > 0 {
			if err := tx.Where("event_id IN ?", eventIDs).Delete(&OpsAlertNotification{}).Error; err != nil {
				return err
			}
			result := tx.Where("id IN ?", eventIDs).Delete(&OpsAlertEvent{})
			if result.Error != nil {
				return result.Error
			}
			deleted += result.RowsAffected
		}
		remaining := limit - len(eventIDs)
		if remaining > 0 {
			result := tx.Where("status IN ? AND updated_at < ?", []string{OpsAlertNotificationDelivered, OpsAlertNotificationDead}, cutoff).
				Limit(remaining).Delete(&OpsAlertNotification{})
			if result.Error != nil {
				return result.Error
			}
			deleted += result.RowsAffected
			remaining -= int(result.RowsAffected)
		}
		if remaining > 0 {
			result := tx.Where("status IN ? AND updated_at < ?", []string{OpsAlertNotificationDelivered, OpsAlertNotificationDead}, cutoff).
				Limit(remaining).Delete(&OpsDigest{})
			if result.Error != nil {
				return result.Error
			}
			deleted += result.RowsAffected
		}
		return nil
	})
	return deleted, err
}

// OpsDurableWindowTotals reads the durable consume facts for one finite
// window from the primary UsageEvent table. It returns proven subtotal facts
// plus the count of events whose required numeric measures are unknown, so a
// caller never certifies an unknown measure as zero.
type OpsDurableWindowTotals struct {
	ConsumeCount     int64
	ErrorCount       int64
	UnknownMeasure   int64
	PromptTokens     int64
	CompletionTokens int64
	QuotaMagnitude   int64
}

func ReadOpsDurableWindowTotals(ctx context.Context, start, end int64) (OpsDurableWindowTotals, error) {
	var totals OpsDurableWindowTotals
	if ctx == nil || DB == nil || start <= 0 || end < start {
		return totals, ErrOpsInput
	}
	query := DB.WithContext(ctx).Model(&UsageEvent{}).
		Where("occurred_at >= ? AND occurred_at <= ?", start, end)
	required := UsageEventKnownPromptTokens | UsageEventKnownCompletionTokens | UsageEventKnownQuota
	// ErrorCount deliberately excludes refund events: a refund is a billing
	// correction, not a failed request. Failures are counted from the request
	// error monitor by ReadOpsDurableWindowTotals in service/ops_monitor.go.
	err := query.Select(`COALESCE(SUM(CASE WHEN source_state = ? AND kind = ? THEN 1 ELSE 0 END), 0) AS consume_count,
		COALESCE(SUM(CASE WHEN (known_mask & ?) <> ? THEN 1 ELSE 0 END), 0) AS unknown_measure,
		COALESCE(SUM(CASE WHEN source_state = ? AND kind = ? AND (known_mask & ?) = ? THEN prompt_tokens ELSE 0 END), 0) AS prompt_tokens,
		COALESCE(SUM(CASE WHEN source_state = ? AND kind = ? AND (known_mask & ?) = ? THEN completion_tokens ELSE 0 END), 0) AS completion_tokens,
		COALESCE(SUM(CASE WHEN source_state = ? AND kind = ? AND (known_mask & ?) = ? THEN quota_magnitude ELSE 0 END), 0) AS quota_magnitude`,
		UsageEventSourceReady, UsageEventKindConsume, required, required,
		UsageEventSourceReady, UsageEventKindConsume, required, required,
		UsageEventSourceReady, UsageEventKindConsume, required, required,
		UsageEventSourceReady, UsageEventKindConsume, required, required).
		Scan(&totals).Error
	return totals, err
}

// OpsLatencySample is one observed duration sample from a retained consume
// log row. Only rows that actually recorded a positive duration contribute;
// percentiles are never inferred from an average.
type OpsLatencySample struct {
	DurationMs int64
	OccurredAt int64
	ChannelID  int64
	ModelName  string
}

// ReadOpsLatencySamples reads retained consume logs in the window from the
// log database, capped to a bounded sample size so the ops read stays finite.
// Log.UseTime is recorded in whole seconds (see model/log.go and
// service/text_quota.go); the sample is converted to milliseconds here so
// every downstream percentile is expressed in ms.
func ReadOpsLatencySamples(ctx context.Context, start, end int64, limit int) ([]OpsLatencySample, error) {
	if ctx == nil || LOG_DB == nil || start <= 0 || end < start || limit <= 0 || limit > 50000 {
		return nil, ErrOpsInput
	}
	rows := []OpsLatencySample{}
	query := LOG_DB.WithContext(ctx).Model(&Log{}).
		Where("created_at >= ? AND created_at <= ? AND type = ? AND use_time > 0", start, end, LogTypeConsume)
	err := query.Select("use_time * 1000 AS duration_ms, created_at AS occurred_at, channel_id, model_name").
		Order("created_at desc").Limit(limit).Scan(&rows).Error
	return rows, err
}

// OpsChannelSwitchLog is one retained consume log row that carries the
// attempted-channel trail. The trail is written under other.admin_info.
// use_channel as a JSON array of channel IDs in attempt order.
type OpsChannelSwitchLog struct {
	Other string
}

// ReadOpsRequestErrorMonitorCount returns the exact number of retained
// request error monitor occurrences in a window, clamped to the monitor's
// retention. It is a single COUNT over the occurrence table, so it is not
// bounded by the first page of grouped results.
func ReadOpsRequestErrorMonitorCount(ctx context.Context, start, end int64) (int64, error) {
	if ctx == nil || DB == nil || start <= 0 || end < start {
		return 0, ErrOpsInput
	}
	now := time.Now().Unix()
	filterStart := max(start, now-RequestErrorMonitorRetentionSeconds)
	if filterStart > end || filterStart <= 0 || end > now || end-filterStart > RequestErrorMonitorRetentionSeconds {
		return 0, nil
	}
	var total int64
	err := DB.WithContext(ctx).Model(&RequestErrorMonitorOccurrence{}).
		Where("occurred_at >= ? AND occurred_at <= ?", filterStart, end).
		Select("COUNT(*)").Scan(&total).Error
	return total, err
}

// ReadOpsChannelSwitchLogs returns the bounded set of consume log rows in the
// window that carry a non-trivial channel trail. Callers count a switch only
// when the trail contains at least two distinct channels, so a single-attempt
// request that merely records its one channel is not counted as a switch.
func ReadOpsChannelSwitchLogs(ctx context.Context, start, end int64, limit int) ([]OpsChannelSwitchLog, error) {
	if ctx == nil || LOG_DB == nil || start <= 0 || end < start || limit <= 0 || limit > 50000 {
		return nil, ErrOpsInput
	}
	rows := []OpsChannelSwitchLog{}
	err := LOG_DB.WithContext(ctx).Model(&Log{}).
		Where("created_at >= ? AND created_at <= ? AND type = ?", start, end, LogTypeConsume).
		Select("other").
		Order("created_at desc").Limit(limit).Scan(&rows).Error
	return rows, err
}

// OpsChannelSwitchCountFromOther reports whether one consume-log row records a
// real channel switch: its admin_info.use_channel trail contains at least two
// distinct channel IDs.
func OpsChannelSwitchCountFromOther(other string) (attempted int, switched bool) {
	if other == "" {
		return 0, false
	}
	var envelope struct {
		AdminInfo struct {
			UseChannel []any `json:"use_channel"`
		} `json:"admin_info"`
	}
	if err := common.UnmarshalJsonStr(other, &envelope); err != nil {
		return 0, false
	}
	trail := envelope.AdminInfo.UseChannel
	if len(trail) == 0 {
		return 0, false
	}
	seen := make(map[string]struct{}, len(trail))
	for _, entry := range trail {
		id := strings.TrimSpace(fmt.Sprint(entry))
		if id == "" {
			continue
		}
		seen[id] = struct{}{}
	}
	return len(trail), len(seen) >= 2
}

// OpsChannelP95 is one channel's observed duration percentile over the
// sample set that actually carried a recorded duration.
type OpsChannelP95 struct {
	ChannelID int64   `json:"channel_id"`
	Samples   int64   `json:"samples"`
	P95Ms     float64 `json:"p95_ms"`
	AvgMs     float64 `json:"avg_ms"`
}

type OpsChannelHealth struct {
	ChannelID    int64   `json:"channel_id"`
	ChannelName  string  `json:"channel_name"`
	SuccessCount int64   `json:"success_count"`
	ErrorCount   int64   `json:"error_count"`
	ErrorRate    float64 `json:"error_rate"`
	Observed     bool    `json:"observed"`
}

type OpsChannelHealthWindow struct {
	StartTimestamp int64              `json:"start_timestamp"`
	EndTimestamp   int64              `json:"end_timestamp"`
	Items          []OpsChannelHealth `json:"items"`
	Observed       bool               `json:"observed"`
	Detail         string             `json:"detail"`
}
