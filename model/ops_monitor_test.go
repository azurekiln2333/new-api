package model_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// openOpsMonitorTestDB opens a fresh file-backed SQLite database for the ops
// tables. CI runs the same DDL across MySQL and PostgreSQL via the main matrix.
func openOpsMonitorTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "ops-monitor.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(2)
	previousDB, previousType := model.DB, common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		assert.NoError(t, connection.Close())
	})
	require.NoError(t, db.Migrator().DropTable(&model.OpsAlertRule{}, &model.OpsAlertEvent{}, &model.OpsAlertNotification{}, &model.OpsDigest{}))
	require.NoError(t, model.MigrateOpsMonitor(db))
	return db
}

func TestOpsAlertRuleValidationAndCRUD(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{
		Name: "Error rate", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 600,
		NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://example.com/hook", NotifySecret: "topsecret", Enabled: true,
	}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	assert.NotZero(t, rule.ID)
	assert.Equal(t, int64(1), rule.Revision)

	view := model.AdminOpsAlertRuleView(rule)
	assert.True(t, view.HasSecret)
	assert.True(t, view.HasTarget)
	assert.Empty(t, view.NotifySecret)
	assert.Empty(t, view.NotifyTarget)

	bad := model.OpsAlertRule{Name: "bad", Kind: model.OpsAlertRuleKindChannelDown, Threshold: 5, WindowSeconds: 300, NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://x", Enabled: true}
	assert.ErrorIs(t, model.CreateOpsAlertRule(ctx, &bad), model.ErrOpsInput)
	bad = model.OpsAlertRule{Name: "bad", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 10, NotifyChannel: model.OpsAlertChannelEmail, NotifyTarget: "not-an-email", Enabled: true}
	assert.ErrorIs(t, model.CreateOpsAlertRule(ctx, &bad), model.ErrOpsInput)

	previousRule := rule
	next := rule
	next.Threshold = 10
	require.NoError(t, model.UpdateOpsAlertRule(ctx, &previousRule, &next))
	assert.Equal(t, int64(2), next.Revision)

	stale := rule
	stale.Threshold = 20
	assert.ErrorIs(t, model.UpdateOpsAlertRule(ctx, &previousRule, &stale), model.ErrOpsInput)

	require.NoError(t, model.SetOpsAlertRuleEnabled(ctx, rule.ID, false, 1))
	loaded, err := model.GetOpsAlertRule(ctx, rule.ID)
	require.NoError(t, err)
	assert.False(t, loaded.Enabled)
	assert.Equal(t, int64(2), loaded.Revision)

	deleted, err := model.DeleteOpsAlertRule(ctx, rule.ID)
	require.NoError(t, err)
	assert.True(t, deleted)
}

func TestOpsAlertTriggerDedupAndResolve(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{Name: "P95", Kind: model.OpsAlertRuleKindP95Latency, Threshold: 500, WindowSeconds: 300, CooldownSeconds: 60,
		NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://example.com/h", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	now := time.Now().Unix()
	event := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 900, Threshold: 500, WindowSeconds: 300, Detail: "p95 high", TriggeredAt: now}
	event.DedupKey = model.OpsAlertEventDedupKey(rule.ID, rule.Revision, now, rule.Kind)
	created, err := model.RecordOpsAlertTrigger(ctx, &event, &rule, now)
	require.NoError(t, err)
	assert.NotZero(t, created)

	duplicate := event
	duplicate.ID = 0
	again, err := model.RecordOpsAlertTrigger(ctx, &duplicate, &rule, now)
	require.NoError(t, err)
	assert.Zero(t, again)
	notifications, err := model.ListOpsAlertNotifications(ctx, created)
	require.NoError(t, err)
	require.Len(t, notifications, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, notifications[0].Status)

	rules, err := model.ListOpsAlertRules(ctx)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, model.OpsAlertStatusFiring, rules[0].Status)

	require.NoError(t, model.ResolveOpsAlertRule(ctx, rule.ID, rule.Revision, 100, true, "recovered", now+10))
	loaded, err := model.GetOpsAlertRule(ctx, rule.ID)
	require.NoError(t, err)
	assert.Equal(t, model.OpsAlertStatusResolved, loaded.Status)
	page, err := model.ListOpsAlertEvents(ctx, 1, 20, 0, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, model.OpsAlertStatusResolved, page.Items[0].Status)
}

// Two evaluators observing the same rule in different clock seconds must
// still produce at most one firing event inside the cooldown window, and a
// rule disabled mid-evaluation must not enqueue a stale notification.
func TestOpsAlertTriggerCooldownAndStaleRuleClaim(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{Name: "Cooldown", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 600,
		NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://example.com/h", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	now := time.Now().Unix()

	first := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: now}
	first.DedupKey = model.OpsAlertEventDedupKey(rule.ID, rule.Revision, now, rule.Kind)
	created, err := model.RecordOpsAlertTrigger(ctx, &first, &rule, now)
	require.NoError(t, err)
	require.NotZero(t, created)

	// A second evaluator one second later passes its own in-memory snapshot
	// (still non-firing); the conditional claim must reject it.
	second := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 60, Threshold: 5, WindowSeconds: 300, TriggeredAt: now + 1}
	second.DedupKey = model.OpsAlertEventDedupKey(rule.ID, rule.Revision, now+1, rule.Kind)
	again, err := model.RecordOpsAlertTrigger(ctx, &second, &rule, now+1)
	require.NoError(t, err)
	assert.Zero(t, again)

	// After the cooldown the same revision may fire once more; the second
	// firing event coexists with the first, and resolve closes both.
	afterCooldown := now + int64(rule.CooldownSeconds) + 1
	third := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 70, Threshold: 5, WindowSeconds: 300, TriggeredAt: afterCooldown}
	third.DedupKey = model.OpsAlertEventDedupKey(rule.ID, rule.Revision, afterCooldown, rule.Kind)
	created, err = model.RecordOpsAlertTrigger(ctx, &third, &rule, afterCooldown)
	require.NoError(t, err)
	require.NotZero(t, created)

	require.NoError(t, model.ResolveOpsAlertRule(ctx, rule.ID, rule.Revision, 1, true, "recovered", afterCooldown+30))
	page, err := model.ListOpsAlertEvents(ctx, 1, 20, 0, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	for _, item := range page.Items {
		assert.Equal(t, model.OpsAlertStatusResolved, item.Status, "every firing occurrence must be resolved")
	}
	notifications, err := model.ListOpsAlertNotifications(ctx, 0)
	require.NoError(t, err)
	assert.Len(t, notifications, 2)

	// A rule disabled after the evaluator loaded it cannot be claimed.
	disabled := model.OpsAlertRule{Name: "Disabled", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 60,
		NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://example.com/h", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &disabled))
	require.NoError(t, model.SetOpsAlertRuleEnabled(ctx, disabled.ID, false, 1))
	stale := model.OpsAlertEvent{Kind: disabled.Kind, ObservedValue: 99, Threshold: 5, WindowSeconds: 300, TriggeredAt: now}
	stale.DedupKey = model.OpsAlertEventDedupKey(disabled.ID, disabled.Revision, now, disabled.Kind)
	created, err = model.RecordOpsAlertTrigger(ctx, &stale, &disabled, now)
	require.NoError(t, err)
	assert.Zero(t, created)
	rounded, err := model.ListOpsAlertEvents(ctx, 1, 20, 0, "")
	require.NoError(t, err)
	assert.Len(t, rounded.Items, 2, "a disabled rule must not enqueue a stale event")
}

func TestOpsNotificationLeaseBackoffAndDead(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{Name: "Rule", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300,
		NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://example.com/h", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	now := time.Now().Unix()
	event := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: now}
	event.DedupKey = model.OpsAlertEventDedupKey(rule.ID, rule.Revision, now, rule.Kind)
	_, err := model.RecordOpsAlertTrigger(ctx, &event, &rule, now)
	require.NoError(t, err)

	claimed, err := model.ClaimDueOpsAlertNotifications(ctx, "runner-a", now, 20)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	other, err := model.ClaimDueOpsAlertNotifications(ctx, "runner-b", now, 20)
	require.NoError(t, err)
	assert.Empty(t, other)

	reclaimed, err := model.ClaimDueOpsAlertNotifications(ctx, "runner-b", now+model.OpsAlertNotificationLeaseSec+1, 20)
	require.NoError(t, err)
	require.Len(t, reclaimed, 1)

	// A crashed runner's lease expires after the lease window and another
	// runner reclaims it. Repeated failures end in dead after the bounded
	// attempt count, and the old owner can no longer finish the row.
	id := claimed[0].ID
	current := now + model.OpsAlertNotificationLeaseSec + 1
	for attempt := range model.OpsAlertMaxAttempts {
		// The first attempt uses the already-claimed runner-b lease; later
		// attempts reclaim it after the lease window expires again.
		lease := reclaimed
		if attempt > 0 {
			var claimErr error
			lease, claimErr = model.ClaimDueOpsAlertNotifications(ctx, "runner-b", current, 20)
			require.NoError(t, claimErr)
		}
		require.Len(t, lease, 1, "attempt %d", attempt)
		require.NoError(t, model.FinishOpsAlertNotification(ctx, id, "runner-b", false, "webhook_status_500", current))
		if attempt == 0 {
			// The stale owner cannot complete a row it no longer leases.
			require.NoError(t, model.FinishOpsAlertNotification(ctx, id, "runner-a", true, "", current))
		}
		current += 7200
	}
	rows, err := model.ListOpsAlertNotifications(ctx, event.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationDead, rows[0].Status)
	assert.Equal(t, model.OpsAlertMaxAttempts, rows[0].Attempts)
}

func TestOpsPurgeMonitorData(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{Name: "Rule", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300,
		NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://example.com/h", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	old := int64(1_700_000_000)
	event := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: old}
	event.DedupKey = model.OpsAlertEventDedupKey(rule.ID, rule.Revision, old, rule.Kind)
	_, err := model.RecordOpsAlertTrigger(ctx, &event, &rule, old)
	require.NoError(t, err)
	deleted, err := model.PurgeOpsMonitorData(ctx, old+1000, 100)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	notifications, err := model.ListOpsAlertNotifications(ctx, 0)
	require.NoError(t, err)
	assert.Empty(t, notifications)
}

func TestOpsDigestCreateClaimFinish(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	now := time.Now().Unix()
	digest := model.OpsDigest{Frequency: "daily", PeriodStart: now - 86400, PeriodEnd: now, DedupKey: "d1", Body: "{}", Target: "a@example.com", CreatedAt: now, UpdatedAt: now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	assert.True(t, created)
	duplicate := digest
	duplicate.ID = 0
	created, err = model.CreateOpsDigestIfAbsent(ctx, &duplicate)
	require.NoError(t, err)
	assert.False(t, created)

	claimed, found, err := model.ClaimDueOpsDigest(ctx, "runner-a", now)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.OpsAlertNotificationSending, claimed.Status)
	_, found, err = model.ClaimDueOpsDigest(ctx, "runner-a", now)
	require.NoError(t, err)
	assert.False(t, found)

	require.NoError(t, model.FinishOpsDigest(ctx, claimed.ID, "runner-a", true, true, "", now+1))
	rows, err := model.ListOpsDigests(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationDelivered, rows[0].Status)
	assert.Equal(t, int64(now+1), rows[0].DeliveredAt)
}

// A digest left in sending by a crashed process or an expired task context is
// reclaimed once the lease window elapses, so a restart does not strand it.
func TestOpsDigestClaimReclaimsStaleSending(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	now := time.Now().Unix()
	digest := model.OpsDigest{Frequency: "daily", PeriodStart: now - 86400, PeriodEnd: now - 3600, DedupKey: "d-lease", Body: "{}", Target: "a@example.com", CreatedAt: now, UpdatedAt: now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, created)
	claimed, found, err := model.ClaimDueOpsDigest(ctx, "runner-a", now)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, claimed.ID, digest.ID)

	// Before the lease expires another pass cannot steal the row.
	_, found, err = model.ClaimDueOpsDigest(ctx, "runner-b", now+model.OpsAlertNotificationLeaseSec-1)
	require.NoError(t, err)
	assert.False(t, found)

	// After the lease expires the stranded row is reclaimed by a new lease.
	reclaimed, found, err := model.ClaimDueOpsDigest(ctx, "runner-b", now+model.OpsAlertNotificationLeaseSec+1)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, claimed.ID, reclaimed.ID)
	require.Equal(t, "runner-b", reclaimed.ClaimedBy)
	// A stale claimer resuming after the takeover must not touch the new
	// lease: release, progress and finish all verify the same lease token.
	require.NoError(t, model.MarkOpsDigestRecipientDelivered(ctx, reclaimed.ID, "runner-a", "a@example.com", now+model.OpsAlertNotificationLeaseSec+2))
	require.NoError(t, model.FinishOpsDigest(ctx, reclaimed.ID, "runner-a", false, false, "stale", now+model.OpsAlertNotificationLeaseSec+2))
	var row model.OpsDigest
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", reclaimed.ID).Take(&row).Error)
	assert.Equal(t, model.OpsAlertNotificationSending, row.Status, "a stale claimer cannot release the new lease")
	assert.Equal(t, "runner-b", row.ClaimedBy)
	assert.Empty(t, model.DeserializeOpsDigestTargets(row.SucceededTargets), "a stale claimer cannot record progress")
	require.NoError(t, model.FinishOpsDigest(ctx, reclaimed.ID, "runner-b", true, true, "", now+model.OpsAlertNotificationLeaseSec+2))
	rows, err := model.ListOpsDigests(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationDelivered, rows[0].Status)
}

// Editing a firing rule bumps its revision but keeps it firing. When the new
// version recovers, the old version's still-firing events must also resolve
// (they were opened against the previous revision).
func TestOpsResolveClosesPriorRevisionFiringEvents(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{Name: "v1", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 600,
		NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://example.com/h", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	now := time.Now().Unix()
	first := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: now}
	first.DedupKey = model.OpsAlertEventDedupKey(rule.ID, rule.Revision, now, rule.Kind)
	created, err := model.RecordOpsAlertTrigger(ctx, &first, &rule, now)
	require.NoError(t, err)
	require.NotZero(t, created)

	// Rename only: revision bumps to 2 while the rule stays firing.
	previous := rule
	next := rule
	next.Name = "v2"
	require.NoError(t, model.UpdateOpsAlertRule(ctx, &previous, &next))
	require.Equal(t, int64(2), next.Revision)
	loaded, err := model.GetOpsAlertRule(ctx, rule.ID)
	require.NoError(t, err)
	require.Equal(t, model.OpsAlertStatusFiring, loaded.Status)

	// The new revision recovers: resolve on v2 must close the v1 firing event
	// too, leaving no firing event for the rule.
	require.NoError(t, model.ResolveOpsAlertRule(ctx, rule.ID, next.Revision, 1, true, "recovered", now+30))
	page, err := model.ListOpsAlertEvents(ctx, 1, 20, rule.ID, model.OpsAlertStatusFiring)
	require.NoError(t, err)
	assert.Empty(t, page.Items, "no firing event may remain after recovery of the edited rule")
	all, err := model.ListOpsAlertEvents(ctx, 1, 20, rule.ID, "")
	require.NoError(t, err)
	require.Len(t, all.Items, 1)
	assert.Equal(t, model.OpsAlertStatusResolved, all.Items[0].Status)
	assert.EqualValues(t, 1, all.Items[0].RuleRevision)
}

// The digest recipient markers persist per-address progress so a retry after a
// partial multi-recipient failure does not resend to already-delivered
// recipients.
func TestOpsDigestRecipientProgressPersists(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	now := time.Now().Unix()
	digest := model.OpsDigest{Frequency: "daily", PeriodStart: now - 86400, PeriodEnd: now - 3600, DedupKey: "d-recipients", Body: "{}", Target: "a@example.com,b@example.com,c@example.com", CreatedAt: now, UpdatedAt: now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, created)
	claimed, found, err := model.ClaimDueOpsDigest(ctx, "runner-a", now)
	require.NoError(t, err)
	require.True(t, found)

	require.NoError(t, model.MarkOpsDigestRecipientDelivered(ctx, claimed.ID, "runner-a", "a@example.com", now))
	require.NoError(t, model.MarkOpsDigestRecipientDelivered(ctx, claimed.ID, "runner-a", "b@example.com", now))
	// A failure after A and B: finish with failure so the row is due for a retry.
	require.NoError(t, model.FinishOpsDigest(ctx, claimed.ID, "runner-a", false, true, "email_delivery_failed", now))
	rows, err := model.ListOpsDigests(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, rows[0].Status)

	// The reclaimed row still carries the delivered recipient markers, stored as
	// a JSON array without NUL bytes so PostgreSQL TEXT can hold every address.
	var row model.OpsDigest
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", claimed.ID).Take(&row).Error)
	assert.Equal(t, `["a@example.com","b@example.com"]`, row.SucceededTargets)
	assert.NotContains(t, row.SucceededTargets, "\x00")
	assert.Equal(t, []string{"a@example.com", "b@example.com"}, model.DeserializeOpsDigestTargets(row.SucceededTargets))
	// After backoff the same row is claimed again and the marker persists, so
	// the dispatcher can skip A and B and continue with C.
	reclaimAt := now + int64(backoffForTest(1))
	reclaimed, found, err := model.ClaimDueOpsDigest(ctx, "runner-b", reclaimAt)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, claimed.ID, reclaimed.ID)
	assert.Equal(t, []string{"a@example.com", "b@example.com"}, model.DeserializeOpsDigestTargets(reclaimed.SucceededTargets))
}

// Releasing a claimed digest or notification returns it to pending without an
// attempt, so an untried row keeps its full retry budget.
func TestOpsReleaseSendingDoesNotCountAttempt(t *testing.T) {
	openOpsMonitorTestDB(t)
	ctx := context.Background()
	now := time.Now().Unix()
	digest := model.OpsDigest{Frequency: "daily", PeriodStart: now - 86400, PeriodEnd: now - 3600, DedupKey: "d-release", Body: "{}", Target: "a@example.com", CreatedAt: now, UpdatedAt: now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, created)
	claimed, found, err := model.ClaimDueOpsDigest(ctx, "runner-a", now)
	require.NoError(t, err)
	require.True(t, found)
	// Releasing without an attempt returns the row to pending with zero attempts.
	require.NoError(t, model.FinishOpsDigest(ctx, claimed.ID, "runner-a", false, false, "", now))
	rows, err := model.ListOpsDigests(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, rows[0].Status)
	assert.Equal(t, 0, rows[0].Attempts, "an untried release must not consume an attempt")

	rule := model.OpsAlertRule{Name: "release", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 60,
		NotifyChannel: model.OpsAlertChannelEmail, NotifyTarget: "a@example.com", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	event := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: now}
	createdEvent, err := model.RecordOpsAlertTrigger(ctx, &event, &rule, now)
	require.NoError(t, err)
	require.NotZero(t, createdEvent)
	notifications, err := model.ClaimDueOpsAlertNotifications(ctx, "runner-release", now, 10)
	require.NoError(t, err)
	require.Len(t, notifications, 1)
	notificationReleased, err := model.ReleaseOpsAlertNotificationSending(ctx, notifications[0].ID, "runner-release")
	require.NoError(t, err)
	assert.True(t, notificationReleased)
	list, err := model.ListOpsAlertNotifications(ctx, event.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, list[0].Status)
	assert.Equal(t, 0, list[0].Attempts)
}

func backoffForTest(attempts int) int {
	shift := attempts - 1
	if shift < 0 {
		shift = 0
	}
	return 30 << shift
}

// Ops latency reads must convert Log.UseTime (seconds) into milliseconds: a
// 3-second consume row is 3000ms, not 3ms.
func TestOpsLatencySamplesUseTimeIsSeconds(t *testing.T) {
	openOpsMonitorTestDB(t)
	logDB := openOpsLogTestDB(t)
	now := time.Now().Unix()
	require.NoError(t, logDB.Create(&model.Log{CreatedAt: now - 10, Type: model.LogTypeConsume, ChannelId: 7, ModelName: "m", UseTime: 3}).Error)
	require.NoError(t, logDB.Create(&model.Log{CreatedAt: now - 9, Type: model.LogTypeConsume, ChannelId: 7, ModelName: "m", UseTime: 0}).Error)
	samples, err := model.ReadOpsLatencySamples(context.Background(), now-60, now, 100)
	require.NoError(t, err)
	require.Len(t, samples, 1, "zero use_time rows do not count as samples")
	assert.Equal(t, int64(3000), samples[0].DurationMs)
}

func opsTestUsageEventInput(sequence int64) model.UsageEventInput {
	return model.UsageEventInput{
		Identity: model.UsageEventIdentity{
			SourceNamespace: "0123456789abcdef0123456789abcdef", SourceKind: model.UsageEventSourceRelay,
			OccurrenceUID: fmt.Sprintf("%032x", sequence),
		},
		CollectionEpoch: "fedcba9876543210fedcba9876543210", Kind: model.UsageEventKindConsume,
		Eligibility: model.UsageEventProjectHours | model.UsageEventProjectChannel,
		KnownMask: model.UsageEventKnownUserID | model.UsageEventKnownTokenID | model.UsageEventKnownChannelID |
			model.UsageEventKnownUsername | model.UsageEventKnownTokenName | model.UsageEventKnownModelName |
			model.UsageEventKnownGroupName | model.UsageEventKnownRequestID | model.UsageEventKnownUpstreamRequestID |
			model.UsageEventKnownWriterNode | model.UsageEventKnownExportNode | model.UsageEventKnownPromptTokens |
			model.UsageEventKnownCompletionTokens | model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens |
			model.UsageEventKnownReportedInputTokens | model.UsageEventKnownQuota | model.UsageEventKnownUsageSemantic,
		OccurredAt: 1700000123, UserID: 91230, TokenID: 91231, ChannelID: 91232,
		Username: "usage-owner", TokenName: "historical-token", ModelName: "model-a", GroupName: "group-a",
		RequestID: "shared-request", UpstreamRequestID: "shared-upstream", WriterNode: "writer", ExportNode: "ingress",
		PromptTokens: 100, CompletionTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 5,
		ReportedInputTokens: 999, QuotaMagnitude: 7, UsageSemantic: model.UsageSemanticOpenAI,
	}
}

// Refund rows are billing corrections; they are not errors. The error count
// comes from the request error monitor in the service layer.
func TestOpsDurableTotalsExcludeRefundsFromErrors(t *testing.T) {
	db := openOpsMonitorTestDB(t)
	ctx := context.Background()
	require.NoError(t, model.MigrateUsageStatistics(db))
	now := time.Now().Unix()
	consumeInput := opsTestUsageEventInput(1)
	consumeInput.OccurredAt = now - 5
	consume, err := model.PrepareUsageEvent(ctx, consumeInput, model.UsageEventSourceReady)
	require.NoError(t, err)
	require.NoError(t, model.ApplyUsageEvent(ctx, consume))

	refundInput := opsTestUsageEventInput(2)
	refundInput.Kind = model.UsageEventKindRefund
	refundInput.OccurredAt = now - 4
	refundInput.Eligibility = 0
	refundReceipt, err := model.PrepareUsageEvent(ctx, refundInput, model.UsageEventSourceReady)
	require.NoError(t, err)
	require.NoError(t, model.ApplyUsageEvent(ctx, refundReceipt))

	totals, err := model.ReadOpsDurableWindowTotals(ctx, now-60, now)
	require.NoError(t, err)
	assert.EqualValues(t, 1, totals.ConsumeCount)
	assert.Zero(t, totals.ErrorCount, "a refund is a correction, not a failed request")
}

func TestOpsChannelSwitchUsesDistinctChannelTrail(t *testing.T) {
	switched := func(other string) bool {
		_, ok := model.OpsChannelSwitchCountFromOther(other)
		return ok
	}
	assert.False(t, switched(`{"admin_info":{"use_channel":["7"]}}`))
	assert.False(t, switched(`{"admin_info":{"use_channel":["7","7"]}}`))
	assert.True(t, switched(`{"admin_info":{"use_channel":["7","9"]}}`))
	assert.True(t, switched(`{"admin_info":{"use_channel":[7,9]}}`))
	assert.False(t, switched(`{"admin_info":{}}`))
	assert.False(t, switched(`{"retry_index":2}`))
	assert.False(t, switched(`not-json`))
}

func openOpsLogTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "ops-logs.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	previousLogDB := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() {
		model.LOG_DB = previousLogDB
		assert.NoError(t, connection.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	return db
}
