package model

import (
	"encoding/hex"
	"errors"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// ChannelCheckinState owns one channel's durable queue, never its credentials.
// A new binding gets a fresh ID even if it restores an earlier configuration.
type ChannelCheckinState struct {
	ChannelID     int    `gorm:"primaryKey;autoIncrement:false"`
	AccountID     int    `gorm:"not null;index"`
	BindingID     string `gorm:"type:char(32);not null"`
	SiteURL       string `gorm:"type:text;not null"`
	TimeZone      string `gorm:"type:varchar(64)"`
	DailyTime     string `gorm:"type:varchar(5)"`
	JitterSeconds int
	ScheduledDay  string `gorm:"type:varchar(10)"`
	NextRunAt     int64  `gorm:"index"`
	// PendingNextRunAt is the manual queue's own due time; NextRunAt stays
	// reserved for the automatic daily plan so a manual check never pulls the
	// scheduled submit forward.
	PendingNextRunAt int64 `gorm:"index"`
	// PlanVersion is bumped whenever a new automatic plan is armed or a manual
	// request is queued; runners compare it before settling so a stale run
	// cannot overwrite a newer plan or a concurrently queued manual request.
	// Non-null default 0 keeps pre-existing rows updatable after migration.
	PlanVersion int64 `gorm:"not null;default:0"`
	// ReviewNextRunAt is the separate due time of a same-period read-only
	// confirmation after a submission whose outcome is still unconfirmed. It is
	// never derived from the time of a scan, so an unconfirmed period is
	// re-checked at a fixed spaced interval.
	ReviewNextRunAt int64 `gorm:"not null;default:0;index"`
	RetryCount      int
	// Paused stops automatic check-ins (due claims, the due-time check and
	// post-settlement rearming) while manual check-ins and renewal continue.
	// Non-null default false keeps migrated rows unpaused on every dialect.
	Paused bool `gorm:"not null;default:false"`
	// HumanReason is the requires_human cause recorded with the last result:
	// code_required, site_challenge or credentials_invalid. Empty unless the
	// result is requires_human.
	HumanReason     string `gorm:"type:varchar(32);not null;default:''"`
	PendingAction   string `gorm:"type:varchar(16);index"`
	RequestID       string `gorm:"type:varchar(128)"`
	RequestedBy     int
	LastCheckedAt   int64
	LastConfirmedAt int64
	Result          string `gorm:"type:varchar(32)"`
	Balance         *float64
	BalanceUnit     string `gorm:"type:varchar(16)"`
}

// IsCanonicalChannelCheckinSite reports whether the stored binding URL is
// already in the canonical form used for comparison and hashing.
func (s ChannelCheckinState) IsCanonicalChannelCheckinSite() bool {
	return s.SiteURL != "" && s.SiteURL == CanonicalChannelCheckinSiteURL(s.SiteURL)
}

// CanonicalChannelCheckinSiteURL normalizes the site root used for storage,
// comparison, hashing and HTTP requests. The path is cleaned the same way the
// request URL is built (so "/sub/./x" and "/sub/x" identify one site), trailing
// slashes are removed and scheme and host are lower-cased. URLs that do not
// parse are only trimmed.
func CanonicalChannelCheckinSiteURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.Opaque != "" {
		return strings.TrimRight(trimmed, "/")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	if parsed.Path != "" {
		cleaned := path.Clean("/" + parsed.Path)
		if cleaned == "/" {
			cleaned = ""
		}
		parsed.Path = cleaned
	}
	parsed.RawPath = ""
	if parsed.RawQuery == "" {
		parsed.ForceQuery = false
	}
	return strings.TrimRight(parsed.String(), "/")
}

// ChannelCheckinSiteRoot is the site root behind a channel or account URL: the
// canonical URL without a trailing API prefix. Site accounts are matched to
// channels, and check-in endpoints are resolved, against this root.
func ChannelCheckinSiteRoot(raw string) string {
	canonical := CanonicalChannelCheckinSiteURL(raw)
	parsed, err := url.Parse(canonical)
	if err != nil || parsed.Host == "" {
		return canonical
	}
	for _, suffix := range []string{"/api/v1", "/api", "/v1"} {
		if strings.HasSuffix(strings.ToLower(parsed.Path), suffix) {
			parsed.Path = parsed.Path[:len(parsed.Path)-len(suffix)]
			return strings.TrimRight(parsed.String(), "/")
		}
	}
	return canonical
}

// An intent outlives deletion or rebinding of the channel that initiated it.
// Hash the canonical URL so path case remains significant on every dialect.
type ChannelCheckinAttempt struct {
	AccountID   int    `gorm:"primaryKey;autoIncrement:false"`
	SiteHash    string `gorm:"primaryKey;type:char(64)"`
	Period      string `gorm:"primaryKey;type:varchar(32)"`
	OwnerID     string `gorm:"type:char(32);not null"`
	Stage       string `gorm:"type:varchar(16);not null"`
	SubmittedAt int64  `gorm:"index"`
}

// ChannelCheckinSiteHash is the shared attempt key of one account on one site.
func ChannelCheckinSiteHash(siteURL string) string {
	return hex.EncodeToString(common.Sha256Raw([]byte(CanonicalChannelCheckinSiteURL(siteURL))))
}

// ReserveAttemptTx runs after the caller locks and checks the binding and lease.
// The winning transaction commits its intent and audit together. An earlier
// intent written with a non-canonical equivalent URL ("/sub/./x" vs "/sub/x")
// stays valid: reservations use the canonical hash, and a legacy row of the same
// account and period is moved to the canonical hash under the row lock.
func (s ChannelCheckinState) ReserveAttemptTx(tx *gorm.DB, period string, now int64) (bool, error) {
	if s.AccountID <= 0 || s.SiteURL == "" || period == "" || len(period) > 32 || now <= 0 {
		return false, errors.New("invalid channel check-in intent")
	}
	siteHash := ChannelCheckinSiteHash(s.SiteURL)
	intent := ChannelCheckinAttempt{
		AccountID: s.AccountID, SiteHash: siteHash, Period: period, OwnerID: common.GetUUID(), Stage: "pending", SubmittedAt: now,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&intent).Error; err != nil {
		return false, err
	}
	// MySQL's affected-row count depends on clientFoundRows. Compare a unique
	// nonce instead so retries by the very same runner also lose the race.
	var stored ChannelCheckinAttempt
	err := lockForUpdate(tx).Select("owner_id").Where("account_id = ? AND site_hash = ? AND period = ?",
		intent.AccountID, siteHash, period).Take(&stored).Error
	if err != nil {
		return false, err
	}
	won := stored.OwnerID == intent.OwnerID
	if won && !s.IsCanonicalChannelCheckinSite() {
		legacyHash := hex.EncodeToString(common.Sha256Raw([]byte(s.SiteURL)))
		var legacy ChannelCheckinAttempt
		legacyErr := lockForUpdate(tx).Where("account_id = ? AND site_hash = ? AND period = ?", s.AccountID, legacyHash, period).Take(&legacy).Error
		switch {
		case legacyErr == nil:
			if migrateErr := tx.Model(&ChannelCheckinAttempt{}).Where("account_id = ? AND site_hash = ? AND period = ?", s.AccountID, legacyHash, period).
				Updates(map[string]any{"site_hash": siteHash, "owner_id": legacy.OwnerID, "stage": legacy.Stage, "submitted_at": legacy.SubmittedAt}).Error; migrateErr != nil {
				return false, migrateErr
			}
		case !errors.Is(legacyErr, gorm.ErrRecordNotFound):
			return false, legacyErr
		}
	}
	return won, nil
}

// CheckinAuditMeta identifies the performer recorded on a check-in audit event.
type CheckinAuditMeta struct {
	ActorUserId int
	ActorRole   int
	AuthMethod  string
	TaskID      string
	Runner      string
}

// RecordChannelCheckinAuditTx appends one check-in audit obligation on the
// caller's transaction. Binding, reservation and settlement changes commit
// their audit together with the business row.
func RecordChannelCheckinAuditTx(tx *gorm.DB, meta CheckinAuditMeta, action, requestID string, success bool, content string, params map[string]any, at int64) error {
	if meta.ActorUserId > 0 && meta.AuthMethod == "" {
		meta.AuthMethod = "session"
	}
	if meta.TaskID != "" {
		params["task_id"] = meta.TaskID
		params["runner"] = meta.Runner
	}
	if meta.ActorUserId > 0 {
		params["actor_user_id"] = meta.ActorUserId
	}
	_, err := EnqueueAuditEventTx(tx, AuditEventDraft{
		EventId:     common.GetUUID(),
		Category:    "security",
		Action:      action,
		RequestId:   requestID,
		ActorUserId: meta.ActorUserId,
		ActorRole:   meta.ActorRole,
		AuthMethod:  meta.AuthMethod,
		Success:     success,
		Content:     content,
		Other: &AuditOther{Op: &AuditOperation{
			Action: action,
			Params: params,
		}},
	}, at)
	return err
}

func channelCheckinSiteValue(channel *Channel) string {
	value := channel.SiteTypeValue()
	if value != "newapi" && value != "sub2api" {
		return ""
	}
	return value
}

// ChannelCheckinChannel is the channel projection that identifies a binding.
type ChannelCheckinChannel struct {
	SiteType string
	SiteURL  string
}

func channelCheckinChannelOf(channel *Channel) ChannelCheckinChannel {
	return ChannelCheckinChannel{SiteType: channelCheckinSiteValue(channel), SiteURL: CanonicalChannelCheckinSiteURL(channel.GetBaseURL())}
}

// ErrChannelCheckinBindingInvalid reports a missing, deleted, disabled or
// mismatched account or channel while validating a binding.
var ErrChannelCheckinBindingInvalid = errors.New("channel check-in binding is invalid")

// ChannelCheckinTaskLease is the running system task lease passed down from the
// handler. An empty TaskID skips the lease check (direct calls without a task).
type ChannelCheckinTaskLease struct {
	TaskID   string
	RunnerID string
}

// HeldTx confirms inside the caller's transaction that this runner still owns
// the running task and that its per-type lock has not expired.
func (lease ChannelCheckinTaskLease) HeldTx(tx *gorm.DB, now int64) (bool, error) {
	if lease.TaskID == "" {
		return true, nil
	}
	var count int64
	err := tx.Model(&SystemTask{}).
		Where("task_id = ? AND status = ? AND locked_by = ?", lease.TaskID, SystemTaskStatusRunning, lease.RunnerID).
		Where("EXISTS (SELECT 1 FROM system_task_locks WHERE system_task_locks.task_id = system_tasks.task_id AND system_task_locks.locked_by = ? AND system_task_locks.locked_until >= ?)", lease.RunnerID, now).
		Count(&count).Error
	return count > 0, err
}

// LockedChannelCheckinProjection re-reads the channel inside the caller's
// transaction. The bool is false when the channel is gone or no longer names a
// check-in site. SQLite skips FOR UPDATE; callers that write follow up with
// conditionally checked writes.
func LockedChannelCheckinProjection(tx *gorm.DB, channelID int) (ChannelCheckinChannel, bool, error) {
	var channel Channel
	if err := lockForUpdate(tx).Select("id", "site_type", "base_url").Where("id = ?", channelID).Take(&channel).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ChannelCheckinChannel{}, false, nil
		}
		return ChannelCheckinChannel{}, false, err
	}
	current := channelCheckinChannelOf(&channel)
	if current.SiteType == "" || current.SiteURL == "" {
		return ChannelCheckinChannel{}, false, nil
	}
	return current, true, nil
}

func invalidateChannelCheckinTx(tx *gorm.DB, before, after *Channel) error {
	if before.SiteType == nil || *before.SiteType == "" || *before.SiteType == "none" {
		return nil
	}
	if channelCheckinChannelOf(before) == channelCheckinChannelOf(after) {
		return nil
	}
	return tx.Where("channel_id = ?", before.Id).Delete(&ChannelCheckinState{}).Error
}

func pruneChannelCheckinsTx(tx *gorm.DB, channelIDs []int) error {
	var enabled []int
	if err := tx.Model(&Channel{}).Where("id IN ? AND site_type IN ?", channelIDs, []string{"newapi", "sub2api"}).Pluck("id", &enabled).Error; err != nil || len(enabled) == 0 {
		return err
	}
	return tx.Where("channel_id IN ?", enabled).Delete(&ChannelCheckinState{}).Error
}

// pruneChannelCheckinAccountTx clears every binding bound to a deleted or
// removed account together with its queued action. Shared attempt rows remain
// so a later binding for the same account, site and period cannot submit twice.
func pruneChannelCheckinAccountTx(tx *gorm.DB, accountIDs []int) error {
	if len(accountIDs) == 0 {
		return nil
	}
	if !tx.Migrator().HasTable(&ChannelCheckinState{}) {
		return nil
	}
	return tx.Where("account_id IN ?", accountIDs).Delete(&ChannelCheckinState{}).Error
}

// FormatChannelCheckinTime renders a Unix time for audit params.
func FormatChannelCheckinTime(unix int64) string {
	if unix <= 0 {
		return ""
	}
	return time.Unix(unix, 0).UTC().Format(time.RFC3339)
}

// maxCheckinJitterSeconds bounds the uniform whole-minute daily delay.
const maxCheckinJitterSeconds = 120 * 60

// CheckinScheduleInput carries the schedule chosen by the caller for a new
// binding. It is applied only when a fresh binding is written.
type CheckinScheduleInput struct {
	TimeZone      string
	DailyTime     string
	JitterSeconds int
}

// SaveChannelCheckinBinding saves the binding for the account inside the
// caller's transaction, which already locked and verified the channel row.
// The account row is read with the same transaction (never through the pool,
// which a single-connection pool holds busy) and locked, so DeleteAccounts and
// a first-time binding serialize on MySQL/PostgreSQL. SQLite skips FOR UPDATE;
// the write is conditional on the binding row read here and its affected row
// is checked. The audit commits with the row. created is true when a fresh
// BindingID was written; a live binding with the same account and canonical
// site URL is returned unchanged.
func SaveChannelCheckinBinding(tx *gorm.DB, channelID, accountID int, siteType, siteURL string, now int64, input CheckinScheduleInput, computeSchedule func(*ChannelCheckinState) error, meta CheckinAuditMeta) (state ChannelCheckinState, created bool, err error) {
	var account Account
	if err := lockForUpdate(tx).Session(&gorm.Session{Logger: logger.Discard}).Where("id = ? AND deleted_at IS NULL", accountID).Take(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return state, false, ErrChannelCheckinBindingInvalid
		}
		return state, false, err
	}
	if account.Platform != siteType || account.Status != "active" {
		return state, false, ErrChannelCheckinBindingInvalid
	}
	if err := tx.Where("channel_id = ?", channelID).Take(&state).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return state, false, err
	}
	if state.ChannelID != 0 && state.AccountID == accountID && state.IsCanonicalChannelCheckinSite() && state.SiteURL == siteURL && state.BindingID != "" {
		return state, false, nil
	}
	next := state
	next.TimeZone, next.DailyTime, next.JitterSeconds = input.TimeZone, input.DailyTime, input.JitterSeconds
	if next.TimeZone == "" {
		next.TimeZone = "UTC"
	}
	if next.DailyTime == "" {
		next.DailyTime = "08:00"
	}
	if next.JitterSeconds < 0 || next.JitterSeconds > maxCheckinJitterSeconds || next.JitterSeconds%60 != 0 {
		next.JitterSeconds = 0
	}
	next.PendingAction, next.RequestID, next.RequestedBy = "", "", 0
	next.Paused, next.HumanReason = false, ""
	next.Result, next.ScheduledDay, next.NextRunAt, next.PendingNextRunAt, next.ReviewNextRunAt = "", "", 0, 0, 0
	next.RetryCount, next.LastCheckedAt, next.LastConfirmedAt = 0, 0, 0
	next.Balance, next.BalanceUnit = nil, ""
	next.PlanVersion = 0
	if err := computeSchedule(&next); err != nil {
		return state, false, err
	}
	next.ChannelID, next.AccountID, next.SiteURL, next.BindingID = channelID, accountID, siteURL, common.GetUUID()
	next.PlanVersion = 1
	existing := state.ChannelID != 0
	if existing {
		res := tx.Model(&ChannelCheckinState{}).
			Where("channel_id = ? AND binding_id = ? AND account_id = ? AND plan_version = ? AND site_url = ?", channelID, state.BindingID, state.AccountID, state.PlanVersion, state.SiteURL).
			Updates(map[string]any{
				"account_id": next.AccountID, "binding_id": next.BindingID, "site_url": next.SiteURL,
				"time_zone": next.TimeZone, "daily_time": next.DailyTime, "jitter_seconds": next.JitterSeconds,
				"scheduled_day": next.ScheduledDay, "next_run_at": next.NextRunAt, "pending_next_run_at": 0, "review_next_run_at": 0,
				"plan_version": next.PlanVersion, "retry_count": 0, "paused": false, "human_reason": "", "pending_action": "", "request_id": "", "requested_by": 0,
				"last_checked_at": 0, "last_confirmed_at": 0, "result": "", "balance": nil, "balance_unit": "",
			})
		if res.Error != nil {
			return state, false, res.Error
		}
		if res.RowsAffected != 1 {
			return state, false, ErrChannelCheckinBindingInvalid
		}
	} else if err := tx.Create(&next).Error; err != nil {
		return state, false, err
	}
	if err := RecordChannelCheckinAuditTx(tx, meta, "channel.checkin.bind", "", true, "Channel check-in binding saved", map[string]any{
		"channel_id": channelID, "account_id": accountID, "site_type": siteType, "site_url": siteURL,
		"binding_id": next.BindingID, "time_zone": next.TimeZone, "daily_time": next.DailyTime,
		"jitter_seconds": next.JitterSeconds, "scheduled_day": next.ScheduledDay, "next_run_at": next.NextRunAt,
		"replaced_binding": existing, "at": now,
	}, now); err != nil {
		return state, false, err
	}
	return next, true, nil
}

// ConfirmChannelCheckinRowTx locks and re-reads one channel row inside the
// caller's transaction and reports whether its site type and canonical base
// URL still match. The caller then validates the unique account and saves the
// binding on the same transaction.
func ConfirmChannelCheckinRowTx(tx *gorm.DB, channelID int, siteType, siteURL string) (bool, error) {
	var channel Channel
	if err := lockForUpdate(tx).Select("id", "site_type", "base_url").Where("id = ?", channelID).Take(&channel).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	current := channelCheckinChannelOf(&channel)
	return current.SiteType == siteType && current.SiteURL == siteURL, nil
}

// SetActiveChannelCheckinSiteTypeTx sets the site type of a channel that has
// none yet inside the caller's transaction, without touching any other channel
// column. The channel form stores "none" for a channel whose site type was
// never picked, so "none" counts as unset. The conditional update only matches
// a channel whose site_type is still unset; when another writer already changed it the update touches no
// row and ErrChannelCheckinBindingInvalid reports the conflict so the caller
// skips the binding instead of overriding the current site type.
func SetActiveChannelCheckinSiteTypeTx(tx *gorm.DB, channelID int, siteType string) error {
	if siteType != "newapi" && siteType != "sub2api" {
		return ErrChannelCheckinBindingInvalid
	}
	res := tx.Model(&Channel{}).Where("id = ? AND (site_type IS NULL OR site_type = '' OR site_type = ?)", channelID, "none").
		UpdateColumn("site_type", siteType)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrChannelCheckinBindingInvalid
	}
	return nil
}

// confirmChannelCheckinBindingTx re-reads the channel projection and the live
// account with plain reads inside the caller's transaction.
func confirmChannelCheckinBindingTx(tx *gorm.DB, channelID, accountID int, siteType, siteURL string) error {
	var channel Channel
	if err := tx.Select("id", "site_type", "base_url").Where("id = ?", channelID).Take(&channel).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrChannelCheckinBindingInvalid
		}
		return err
	}
	current := channelCheckinChannelOf(&channel)
	if current.SiteType != siteType || current.SiteURL != siteURL {
		return ErrChannelCheckinBindingInvalid
	}
	var accounts int64
	if err := tx.Model(&Account{}).Where("id = ? AND platform = ? AND status = ?", accountID, siteType, "active").Count(&accounts).Error; err != nil {
		return err
	}
	if accounts != 1 {
		return ErrChannelCheckinBindingInvalid
	}
	return nil
}

// ChannelCheckinSchedule is the automatic plan saved for one binding. All
// fields are required by the caller; the model validates what it stores.
type ChannelCheckinSchedule struct {
	DailyTime     string
	TimeZone      string
	JitterSeconds int
	Paused        bool
}

// SaveChannelCheckinSchedule replaces the automatic plan of the live binding.
// computeSchedule receives the row with the new plan applied and returns the
// next nominal day and timestamp (empty when paused, so nothing is armed
// while paused). The row is rewritten only while it still holds the plan
// version, binding ID and account read here, and the audit commits with it.
// The caller locked the channel row inside tx and verified the binding and
// channel site first.
func SaveChannelCheckinSchedule(tx *gorm.DB, channelID int, schedule ChannelCheckinSchedule, now int64, computeSchedule func(ChannelCheckinState) (string, int64, error), meta CheckinAuditMeta) (ChannelCheckinState, error) {
	var state ChannelCheckinState
	if err := tx.Where("channel_id = ?", channelID).Take(&state).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return state, ErrChannelCheckinBindingInvalid
		}
		return state, err
	}
	if state.AccountID <= 0 || state.BindingID == "" || !state.IsCanonicalChannelCheckinSite() {
		return state, ErrChannelCheckinBindingInvalid
	}
	next := state
	next.DailyTime, next.TimeZone, next.JitterSeconds, next.Paused = schedule.DailyTime, schedule.TimeZone, schedule.JitterSeconds, schedule.Paused
	day, runAt, err := computeSchedule(next)
	if err != nil {
		return state, err
	}
	nextVersion := state.PlanVersion + 1
	res := tx.Model(&ChannelCheckinState{}).
		Where("channel_id = ? AND binding_id = ? AND account_id = ? AND plan_version = ?", state.ChannelID, state.BindingID, state.AccountID, state.PlanVersion).
		Updates(map[string]any{
			"daily_time": schedule.DailyTime, "time_zone": schedule.TimeZone, "jitter_seconds": schedule.JitterSeconds,
			"paused": schedule.Paused, "scheduled_day": day, "next_run_at": runAt, "plan_version": nextVersion,
			// A saved plan supersedes any queued retry or review slot; a manual
			// request that is still pending keeps its own queue fields.
			"review_next_run_at": 0, "retry_count": 0,
		})
	if res.Error != nil {
		return state, res.Error
	}
	if res.RowsAffected != 1 {
		return state, ErrChannelCheckinBindingInvalid
	}
	state.DailyTime, state.TimeZone, state.JitterSeconds = schedule.DailyTime, schedule.TimeZone, schedule.JitterSeconds
	state.Paused, state.ScheduledDay, state.NextRunAt, state.PlanVersion = schedule.Paused, day, runAt, nextVersion
	state.ReviewNextRunAt, state.RetryCount = 0, 0
	if err := RecordChannelCheckinAuditTx(tx, meta, "channel.checkin.schedule", "", true, "Channel check-in schedule saved", map[string]any{
		"channel_id": channelID, "account_id": state.AccountID, "daily_time": state.DailyTime, "time_zone": state.TimeZone,
		"jitter_minutes": state.JitterSeconds / 60, "paused": state.Paused, "scheduled_day": state.ScheduledDay,
		"next_run_at": state.NextRunAt, "plan_version": state.PlanVersion, "at": now,
	}, now); err != nil {
		return state, err
	}
	return state, nil
}

// CheckinQueueInput is one durable manual request to queue.
type CheckinQueueInput struct {
	ChannelID   int
	AccountID   int
	SiteType    string
	BindingID   string
	RequestID   string
	RequestedBy int
	Action      string
	Now         int64
	Meta        CheckinAuditMeta
}

// QueueChannelCheckinTx stores a manual request inside the caller's
// transaction after it locked the channel row and verified the binding. The
// stored binding must still match the account, binding ID and canonical site
// URL of the locked channel. Every queued request bumps plan_version and is
// written only when the row still holds the version read; an automatic runner
// that read the earlier version can no longer settle. A same-action pending
// request is returned unchanged. The request audit commits with the row.
func QueueChannelCheckinTx(tx *gorm.DB, input CheckinQueueInput) (ChannelCheckinState, bool, error) {
	var state ChannelCheckinState
	if input.Action != "check" && input.Action != "checkin" || input.SiteType != "newapi" && input.SiteType != "sub2api" || input.RequestID == "" {
		return state, false, ErrChannelCheckinBindingInvalid
	}
	if err := tx.Where("channel_id = ?", input.ChannelID).Take(&state).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return state, false, ErrChannelCheckinBindingInvalid
		}
		return state, false, err
	}
	siteURL := CanonicalChannelCheckinSiteURL(state.SiteURL)
	if state.AccountID != input.AccountID || state.BindingID != input.BindingID || state.BindingID == "" || siteURL != CanonicalChannelCheckinSiteURL(state.SiteURL) {
		return state, false, ErrChannelCheckinBindingInvalid
	}
	if err := confirmChannelCheckinBindingTx(tx, input.ChannelID, input.AccountID, input.SiteType, CanonicalChannelCheckinSiteURL(siteURL)); err != nil {
		return state, false, err
	}
	if state.PendingAction == input.Action {
		return state, false, nil
	}
	if state.TimeZone == "" {
		state.TimeZone = "UTC"
	}
	if state.DailyTime == "" {
		state.DailyTime = "08:00"
	}
	if state.JitterSeconds < 0 || state.JitterSeconds > maxCheckinJitterSeconds || state.JitterSeconds%60 != 0 {
		state.JitterSeconds = 0
	}
	if state.PendingAction != input.Action {
		state.RetryCount = 0
		state.ReviewNextRunAt = 0
	}
	nextVersion := state.PlanVersion + 1
	res := tx.Model(&ChannelCheckinState{}).
		Where("channel_id = ? AND binding_id = ? AND account_id = ? AND plan_version = ?", state.ChannelID, state.BindingID, state.AccountID, state.PlanVersion).
		Updates(map[string]any{
			"site_url": siteURL, "time_zone": state.TimeZone, "daily_time": state.DailyTime, "jitter_seconds": state.JitterSeconds,
			"retry_count": state.RetryCount, "review_next_run_at": state.ReviewNextRunAt,
			"pending_action": input.Action, "request_id": input.RequestID, "requested_by": input.RequestedBy,
			"result": "", "pending_next_run_at": input.Now, "plan_version": nextVersion,
		})
	if res.Error != nil {
		return state, false, res.Error
	}
	if res.RowsAffected != 1 {
		return state, false, ErrChannelCheckinBindingInvalid
	}
	state.SiteURL = siteURL
	state.PendingAction = input.Action
	state.RequestID = input.RequestID
	state.RequestedBy = input.RequestedBy
	state.Result = ""
	state.PendingNextRunAt = input.Now
	state.PlanVersion = nextVersion
	if err := RecordChannelCheckinAuditTx(tx, input.Meta, "channel.checkin.request", input.RequestID, true, "Channel check-in requested", map[string]any{
		"channel_id": state.ChannelID, "account_id": state.AccountID, "action": input.Action, "request_id": input.RequestID,
		"plan_version": state.PlanVersion, "at": input.Now,
	}, input.Now); err != nil {
		return state, false, err
	}
	return state, true, nil
}

// CheckinReserveInput identifies one runner's attempt to claim a period.
type CheckinReserveInput struct {
	ChannelID int
	AccountID int
	SiteType  string
	BindingID string
	SiteURL   string
	Period    string
	Action    string
	Now       int64
	Plan      int64
	RequestID string
	Manual    bool
	Meta      CheckinAuditMeta
	Lease     ChannelCheckinTaskLease
}

// CheckinReserveOutcome describes a reservation transaction. Stale means a
// newer plan or manual request replaced the claim, Changed means the binding,
// channel, account or site no longer matches, LeaseLost means the task lease
// expired or moved to another runner.
type CheckinReserveOutcome struct {
	Won       bool
	RequestID string
	Stale     bool
	LeaseLost bool
	Changed   bool
}

// ReserveChannelCheckinAttemptTx locks the binding row, confirms the task
// lease, re-reads the channel projection and the live account from the database
// and reserves the period for the account and canonical site hash. The
// reservation and its audit commit in the caller's transaction; a lost lease, a
// superseded claim or a changed binding writes nothing.
func ReserveChannelCheckinAttemptTx(tx *gorm.DB, input CheckinReserveInput) (CheckinReserveOutcome, error) {
	var outcome CheckinReserveOutcome
	if err := lockChannelCheckinRowTx(tx, input.ChannelID); err != nil {
		return outcome, err
	}
	held, err := input.Lease.HeldTx(tx, input.Now)
	if err != nil {
		return outcome, err
	}
	if !held {
		outcome.LeaseLost = true
		return outcome, nil
	}
	var state ChannelCheckinState
	if err := tx.Where("channel_id = ?", input.ChannelID).Take(&state).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			outcome.Changed = true
			return outcome, nil
		}
		return outcome, err
	}
	if state.BindingID != input.BindingID || state.AccountID != input.AccountID || CanonicalChannelCheckinSiteURL(state.SiteURL) != input.SiteURL {
		outcome.Changed = true
		return outcome, nil
	}
	if state.PlanVersion != input.Plan || state.PendingAction != input.Action {
		outcome.Stale = true
		return outcome, nil
	}
	if err := confirmChannelCheckinBindingTx(tx, input.ChannelID, input.AccountID, input.SiteType, input.SiteURL); err != nil {
		if errors.Is(err, ErrChannelCheckinBindingInvalid) {
			outcome.Changed = true
			return outcome, nil
		}
		return outcome, err
	}
	won, reserveErr := state.ReserveAttemptTx(tx, input.Period, input.Now)
	if reserveErr != nil {
		return outcome, reserveErr
	}
	outcome.Won = won
	outcome.RequestID = input.RequestID
	if outcome.RequestID == "" {
		outcome.RequestID = common.GetUUID()
	}
	params := map[string]any{
		"channel_id": input.ChannelID, "account_id": input.AccountID, "action": input.Action, "period": input.Period,
		"won": won, "request_id": outcome.RequestID, "plan_version": input.Plan, "at": input.Now,
	}
	if !won {
		params["result"] = "already_reserved"
	}
	if err := RecordChannelCheckinAuditTx(tx, input.Meta, "channel.checkin.reserve", outcome.RequestID, won, "Channel check-in submission reserved", params, input.Now); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// CheckinSettleInput is the owned state transition one execution writes back.
// A manual claim is matched to its request_id and pending action, an automatic
// claim to the plan_version it read and an empty pending action, so a stale
// runner can never clear or overwrite a concurrently queued manual request. The
// ownership token is the compare-and-set condition (checked affected row), and
// the two queue fields are only written by the owner that holds them: automatic
// settlements never touch the manual fields.
type CheckinSettleInput struct {
	ChannelID   int
	AccountID   int
	BindingID   string
	Manual      bool
	RequestID   string
	PlanVersion int64
	Action      string
	AuditAction string
	AuditResult string
	AuditReason string
	Audit       bool
	Updates     map[string]any
	Lease       ChannelCheckinTaskLease
	Now         int64
}

// CheckinSettleOutcome is the result of one guarded settlement.
type CheckinSettleOutcome struct {
	Applied   bool
	Stale     bool
	LeaseLost bool
}

// SettleChannelCheckinTx applies the guarded settlement and writes its audit
// obligation in the same transaction. Only the owning claim can settle: a
// superseded plan version, a different request_id or pending action, a cleanup
// of a binding that no longer matches the channel, or an expired task lease
// writes nothing. A write that affects no row is reported as stale.
func SettleChannelCheckinTx(tx *gorm.DB, input CheckinSettleInput) (CheckinSettleOutcome, error) {
	var outcome CheckinSettleOutcome
	held, err := input.Lease.HeldTx(tx, input.Now)
	if err != nil {
		return outcome, err
	}
	if !held {
		outcome.LeaseLost = true
		return outcome, nil
	}
	updates := make(map[string]any, len(input.Updates)+3)
	for key, value := range input.Updates {
		updates[key] = value
	}
	if !input.Manual {
		// An automatic result owns only its plan fields; a manual request queued
		// while the site was called keeps its pending fields and request_id.
		delete(updates, "pending_action")
		delete(updates, "request_id")
		delete(updates, "pending_next_run_at")
	}
	scope := tx.Model(&ChannelCheckinState{}).Where("channel_id = ? AND binding_id = ? AND account_id = ?", input.ChannelID, input.BindingID, input.AccountID)
	if input.Manual {
		scope = scope.Where("request_id = ? AND pending_action = ?", input.RequestID, input.Action)
	} else {
		scope = scope.Where("plan_version = ? AND pending_action = '' AND request_id = ''", input.PlanVersion)
	}
	res := scope.Updates(updates)
	if res.Error != nil {
		return outcome, res.Error
	}
	if res.RowsAffected == 0 {
		outcome.Stale = true
		return outcome, nil
	}
	if input.Audit {
		action := input.Action
		if !input.Manual || action == "" {
			action = "checkin"
		}
		if input.AuditAction != "" {
			action = input.AuditAction
		}
		params := map[string]any{
			"channel_id": input.ChannelID, "account_id": input.AccountID, "action": action, "result": input.AuditResult,
			"request_id": input.RequestID, "plan_version": input.PlanVersion, "at": input.Now,
		}
		if input.AuditReason != "" {
			params["reason"] = input.AuditReason
		}
		if err := RecordChannelCheckinAuditTx(tx, CheckinAuditMeta{}, "channel.checkin.settled", input.RequestID, true, "Channel check-in settled", params, input.Now); err != nil {
			return outcome, err
		}
	}
	outcome.Applied = true
	return outcome, nil
}

// DeleteStaleChannelCheckinTx removes a queue row whose binding no longer
// matches the persisted channel. It is conditional on the exact binding ID and
// account that was scanned, so a row rewritten for a newer binding is kept.
func DeleteStaleChannelCheckinTx(tx *gorm.DB, channelID int, accountID int, bindingID string) (bool, error) {
	res := tx.Where("channel_id = ? AND account_id = ? AND binding_id = ?", channelID, accountID, bindingID).Delete(&ChannelCheckinState{})
	return res.RowsAffected > 0, res.Error
}

// SaveCheckinBalanceTx writes a confirmed USD balance of a single-key check-in
// channel. The caller validated the ChannelInfo.IsMultiKey flag on the same
// locked channel row inside this transaction. The write is conditional on the
// sample not being older than the stored one, so a late result cannot
// overwrite a newer sample; a valid zero is written. Missing values are never
// written as zero by this function.
func SaveCheckinBalanceTx(tx *gorm.DB, channel *Channel, amount float64, at int64) (bool, error) {
	if channel == nil || channel.Id <= 0 || channel.ChannelInfo.IsMultiKey {
		return false, nil
	}
	res := tx.Model(&Channel{}).
		Where("id = ? AND balance_updated_time <= ?", channel.Id, at).
		UpdateColumns(map[string]any{"balance": amount, "balance_updated_time": at})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// ensureChannelCheckinSchema prepares the ChannelCheckinState table for
// AutoMigrate. A database that ran an intermediate version has the columns but
// may hold NULL plan_version or review_next_run_at values; SQLite rebuilds the
// table to apply NOT NULL, PostgreSQL sets NOT NULL before copying and strict
// MySQL runs MODIFY COLUMN, and all three reject NULL. NULLs are backfilled
// first, so the upgrade works for no table, an existing table with NULLs and a
// table that already has positive versions, and a second start is a no-op.
func EnsureChannelCheckinSchema(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(&ChannelCheckinState{}) {
		return nil
	}
	for _, column := range []string{"plan_version", "review_next_run_at"} {
		if !db.Migrator().HasColumn(&ChannelCheckinState{}, column) {
			continue
		}
		if err := db.Model(&ChannelCheckinState{}).Where(column+" IS NULL").UpdateColumn(column, 0).Error; err != nil {
			return err
		}
	}
	return nil
}

func lockChannelCheckinRowTx(tx *gorm.DB, channelID int) error {
	query := tx.Model(&ChannelCheckinState{}).Where("channel_id = ?", channelID)
	if !common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return query.UpdateColumn("retry_count", gorm.Expr("retry_count")).Error
}
