package model

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// R92: usage_events is an append-only fact table that the usage totals, rate
// and log-stat readers aggregate. It grows without bound, so a large
// deployment carries hundreds of MB of detail it never reads again.
//
// UsageEventArchiveHour stores the measures those readers aggregate for one
// complete hour, and UsageEventArchiveState.RawBoundary records the durable
// split: raw usage_events at or after the boundary, archived hours before it.
// A reader therefore sees every fact exactly once. The boundary only advances
// after an entire hour has been archived and deleted in one transaction, and
// an hour is only archived when none of its rows is still pending or unknown,
// so a pending row can never fall behind the boundary and disappear from
// totals.
type UsageEventArchiveHour struct {
	ID                  int64  `gorm:"primaryKey;autoIncrement"`
	DimensionKey        string `gorm:"type:char(64);not null;uniqueIndex:ux_usage_archive_hour"`
	HourStart           int64  `gorm:"type:bigint;not null;index:ix_usage_archive_hour_time,priority:1"`
	Kind                int16  `gorm:"type:smallint;not null;default:0;index:ix_usage_archive_hour_time,priority:2"`
	UserID              int64  `gorm:"type:bigint;not null;default:0;index:ix_usage_archive_hour_user,priority:1"`
	TokenID             int64  `gorm:"type:bigint;not null;default:0"`
	ChannelID           int64  `gorm:"type:bigint;not null;default:0;index:ix_usage_archive_hour_channel,priority:1"`
	Username            string `gorm:"type:varchar(255);not null;default:''"`
	TokenName           string `gorm:"type:varchar(255);not null;default:''"`
	ModelName           string `gorm:"type:varchar(255);not null;default:''"`
	GroupName           string `gorm:"type:varchar(255);not null;default:''"`
	WriterNode          string `gorm:"type:varchar(255);not null;default:''"`
	ConsumeCount        int64  `gorm:"type:bigint;not null;default:0"`
	QuotaMagnitude      int64  `gorm:"type:bigint;not null;default:0"`
	PromptTokens        int64  `gorm:"type:bigint;not null;default:0"`
	CompletionTokens    int64  `gorm:"type:bigint;not null;default:0"`
	CacheReadTokens     int64  `gorm:"type:bigint;not null;default:0"`
	CacheWriteTokens    int64  `gorm:"type:bigint;not null;default:0"`
	ReportedInputTokens int64  `gorm:"type:bigint;not null;default:0"`
	// AnthropicRead/Write keep the anthropic semantic cache split, because the
	// raw reader adds those into InputTokens/CacheReadTokens separately.
	AnthropicRead  int64 `gorm:"type:bigint;not null;default:0"`
	AnthropicWrite int64 `gorm:"type:bigint;not null;default:0"`
	// KnownMaskAnd is the AND of all archived rows' known masks, so a bucket
	// that lost a filter dimension is reported as unknown exactly like a raw
	// row with the same missing dimension.
	KnownMaskAnd      int64 `gorm:"type:bigint;not null;default:0"`
	CacheUnknownCount int64 `gorm:"type:bigint;not null;default:0"`
	ArchivedAt        int64 `gorm:"type:bigint;not null;default:0"`
}

func (UsageEventArchiveHour) TableName() string { return "usage_event_archive_hours" }

// UsageEventArchiveState is a single row (ID=1) holding the durable raw/archive
// split. RawBoundary is hour-aligned; all rows at or after it stay in
// usage_events, all hours before it are represented by archive buckets.
type UsageEventArchiveState struct {
	ID          int64 `gorm:"primaryKey;autoIncrement:false"`
	RawBoundary int64 `gorm:"type:bigint;not null;default:0"`
	UpdatedAt   int64 `gorm:"type:bigint;not null;default:0"`
}

func (UsageEventArchiveState) TableName() string { return "usage_event_archive_state" }

const usageEventArchiveStateID = 1

// UsageArchiveKey derives the deterministic per-hour bucket key from every
// stored dimension plus hour and kind, encoded with the same canonical field
// codec as the event digests and hashed, so MySQL's case-insensitive collation
// cannot merge two different buckets.
func UsageArchiveKey(event UsageEvent) string {
	hour := event.OccurredAt - event.OccurredAt%3600
	var encoded bytes.Buffer
	appendCanonicalString(&encoded, 0, "usage-archive/v1", true)
	appendCanonicalInt64(&encoded, 1, hour, true)
	appendCanonicalInt16(&encoded, 2, int16(event.Kind), true)
	appendCanonicalInt64(&encoded, 3, event.UserID, usageKnown(event.KnownMask, UsageEventKnownUserID))
	appendCanonicalInt64(&encoded, 4, event.TokenID, usageKnown(event.KnownMask, UsageEventKnownTokenID))
	appendCanonicalInt64(&encoded, 5, event.ChannelID, usageKnown(event.KnownMask, UsageEventKnownChannelID))
	appendCanonicalString(&encoded, 6, event.Username, usageKnown(event.KnownMask, UsageEventKnownUsername))
	appendCanonicalString(&encoded, 7, event.TokenName, usageKnown(event.KnownMask, UsageEventKnownTokenName))
	appendCanonicalString(&encoded, 8, event.ModelName, usageKnown(event.KnownMask, UsageEventKnownModelName))
	appendCanonicalString(&encoded, 9, event.GroupName, usageKnown(event.KnownMask, UsageEventKnownGroupName))
	appendCanonicalString(&encoded, 10, event.WriterNode, usageKnown(event.KnownMask, UsageEventKnownWriterNode))
	return digestCanonical(encoded.Bytes())
}

// UsageArchiveBoundary converts a retention window in days into the exclusive
// hour-aligned cutoff the archiving task may advance to. Zero means retention
// is disabled or the window reaches before the Unix epoch.
func UsageArchiveBoundary(now int64) int64 {
	days, _ := operation_setting.UsageEventRetention()
	if days <= 0 || now <= 0 {
		return 0
	}
	cutoff := now - int64(days)*86400
	if cutoff <= 3600 {
		return 0
	}
	return cutoff - cutoff%3600
}

// GetUsageArchiveRawBoundary reads the durable split used by readers. A
// missing state row or an older database without the table means nothing has
// been archived, so readers use raw rows only.
func GetUsageArchiveRawBoundary(ctx context.Context) (int64, error) {
	if ctx == nil || DB == nil {
		return 0, nil
	}
	db := DB.WithContext(ctx)
	if !db.Migrator().HasTable(&UsageEventArchiveState{}) {
		return 0, nil
	}
	var state UsageEventArchiveState
	err := db.Where("id = ?", usageEventArchiveStateID).Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if state.RawBoundary <= 0 {
		return 0, nil
	}
	return state.RawBoundary - state.RawBoundary%3600, nil
}

// ArchiveUsageEventRetentionBatch archives complete hours below target, up to
// roughly limit raw rows, and advances the durable raw boundary in the same
// transaction as each hour's bucket upsert and delete. It returns the number
// of rows archived and the boundary after the call.
//
// An hour is skipped (and the boundary stops) when any of its rows is still
// pending, not reported or unknown: those rows are still part of the live
// projection and readers must keep seeing them. Hours with no rows at all are
// stepped over. This keeps the boundary monotonic and every fact visible
// exactly once, even across restarts and concurrent nodes (the state row is
// locked for update).
func ArchiveUsageEventRetentionBatch(ctx context.Context, target int64, limit int) (archived int64, boundary int64, err error) {
	if ctx == nil || DB == nil || target <= 0 {
		return 0, 0, ErrUsageEventInvalid
	}
	if limit <= 0 {
		return 0, 0, nil
	}
	limit = min(limit, 2000)
	target -= target % 3600
	now := common.GetTimestamp()
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := reserveUsageEventSQLiteWriter(tx); err != nil {
			return err
		}
		state := UsageEventArchiveState{ID: usageEventArchiveStateID}
		if err := lockForUpdate(tx).Where("id = ?", usageEventArchiveStateID).Take(&state).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			state = UsageEventArchiveState{ID: usageEventArchiveStateID}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&state).Error; err != nil {
				return err
			}
			if err := lockForUpdate(tx).Where("id = ?", usageEventArchiveStateID).Take(&state).Error; err != nil {
				return err
			}
		}
		boundary = state.RawBoundary - state.RawBoundary%3600
		start := boundary
		if start == 0 {
			var oldest struct{ Value int64 }
			if err := tx.Model(&UsageEvent{}).
				Select("COALESCE(MIN(occurred_at), 0) AS value").
				Where("occurred_at < ?", target).
				Scan(&oldest).Error; err != nil {
				return err
			}
			if oldest.Value <= 0 {
				return nil
			}
			start = oldest.Value - oldest.Value%3600
		}
		for hour := start; hour+3600 <= target; hour += 3600 {
			// Any row in this hour that is not ready+applied blocks the hour:
			// archiving part of it would drop the rest from reader totals.
			var blocking int64
			if err := tx.Model(&UsageEvent{}).
				Where("occurred_at >= ? AND occurred_at < ? AND (source_state <> ? OR applied_version <> ?)",
					hour, hour+3600, UsageEventSourceReady, UsageEventProjectionVersion).
				Count(&blocking).Error; err != nil {
				return err
			}
			if blocking > 0 {
				break
			}
			var rows []UsageEvent
			if err := tx.Select("id", "kind", "known_mask", "occurred_at", "usage_semantic", "user_id", "token_id", "channel_id", "username", "token_name", "model_name", "group_name", "writer_node", "prompt_tokens", "completion_tokens", "cache_read_tokens", "cache_write_tokens", "reported_input_tokens", "quota_magnitude").
				Where("occurred_at >= ? AND occurred_at < ? AND source_state = ? AND applied_version = ?",
					hour, hour+3600, UsageEventSourceReady, UsageEventProjectionVersion).
				Order("id").Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) > 0 {
				if err := archiveUsageEventRows(tx, rows, now); err != nil {
					return err
				}
			}
			if err := tx.Model(&UsageEventArchiveState{}).
				Where("id = ?", usageEventArchiveStateID).
				Updates(map[string]any{"raw_boundary": hour + 3600, "updated_at": now}).Error; err != nil {
				return err
			}
			boundary = hour + 3600
			archived += int64(len(rows))
			if archived >= int64(limit) {
				break
			}
		}
		return nil
	})
	return archived, boundary, err
}

// archiveUsageEventRows aggregates one page of complete hours into buckets and
// deletes exactly those rows inside the caller's transaction.
func archiveUsageEventRows(tx *gorm.DB, rows []UsageEvent, now int64) error {
	buckets := make([]UsageEventArchiveHour, 0, len(rows))
	byKey := make(map[string]int, len(rows))
	for i := range rows {
		event := rows[i]
		key := UsageArchiveKey(event)
		cacheUnknown := int64(0)
		if !usageKnown(event.KnownMask, UsageEventKnownCacheReadTokens) ||
			!usageKnown(event.KnownMask, UsageEventKnownCacheWriteTokens) ||
			!usageKnown(event.KnownMask, UsageEventKnownUsageSemantic) {
			cacheUnknown = 1
		}
		anthropicRead, anthropicWrite := int64(0), int64(0)
		if event.UsageSemantic == UsageSemanticAnthropic {
			anthropicRead, anthropicWrite = event.CacheReadTokens, event.CacheWriteTokens
		}
		if index, ok := byKey[key]; ok {
			bucket := &buckets[index]
			bucket.ConsumeCount++
			bucket.QuotaMagnitude += event.QuotaMagnitude
			bucket.PromptTokens += event.PromptTokens
			bucket.CompletionTokens += event.CompletionTokens
			bucket.CacheReadTokens += event.CacheReadTokens
			bucket.CacheWriteTokens += event.CacheWriteTokens
			bucket.ReportedInputTokens += event.ReportedInputTokens
			bucket.AnthropicRead += anthropicRead
			bucket.AnthropicWrite += anthropicWrite
			bucket.KnownMaskAnd &= int64(event.KnownMask)
			bucket.CacheUnknownCount += cacheUnknown
			continue
		}
		byKey[key] = len(buckets)
		buckets = append(buckets, UsageEventArchiveHour{
			DimensionKey: key, HourStart: event.OccurredAt - event.OccurredAt%3600,
			Kind: int16(event.Kind), UserID: event.UserID, TokenID: event.TokenID, ChannelID: event.ChannelID,
			Username: event.Username, TokenName: event.TokenName, ModelName: event.ModelName,
			GroupName: event.GroupName, WriterNode: event.WriterNode, ConsumeCount: 1,
			QuotaMagnitude: event.QuotaMagnitude, PromptTokens: event.PromptTokens,
			CompletionTokens: event.CompletionTokens, CacheReadTokens: event.CacheReadTokens,
			CacheWriteTokens: event.CacheWriteTokens, ReportedInputTokens: event.ReportedInputTokens,
			AnthropicRead: anthropicRead, AnthropicWrite: anthropicWrite,
			KnownMaskAnd: int64(event.KnownMask), CacheUnknownCount: cacheUnknown, ArchivedAt: now,
		})
	}
	// Additive upsert: a resumed or concurrent run extends an existing bucket
	// instead of replacing its counters. MySQL exposes candidate columns via
	// VALUES(col) (compatible with MySQL 5.7.8 and 8.x), while SQLite and
	// PostgreSQL expose them via excluded.col.
	candidateCol := func(col string) string {
		if tx.Dialector.Name() == "mysql" {
			return "VALUES(" + col + ")"
		}
		return "excluded." + col
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "dimension_key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"consume_count":         gorm.Expr("usage_event_archive_hours.consume_count + " + candidateCol("consume_count")),
			"quota_magnitude":       gorm.Expr("usage_event_archive_hours.quota_magnitude + " + candidateCol("quota_magnitude")),
			"prompt_tokens":         gorm.Expr("usage_event_archive_hours.prompt_tokens + " + candidateCol("prompt_tokens")),
			"completion_tokens":     gorm.Expr("usage_event_archive_hours.completion_tokens + " + candidateCol("completion_tokens")),
			"cache_read_tokens":     gorm.Expr("usage_event_archive_hours.cache_read_tokens + " + candidateCol("cache_read_tokens")),
			"cache_write_tokens":    gorm.Expr("usage_event_archive_hours.cache_write_tokens + " + candidateCol("cache_write_tokens")),
			"reported_input_tokens": gorm.Expr("usage_event_archive_hours.reported_input_tokens + " + candidateCol("reported_input_tokens")),
			"anthropic_read":        gorm.Expr("usage_event_archive_hours.anthropic_read + " + candidateCol("anthropic_read")),
			"anthropic_write":       gorm.Expr("usage_event_archive_hours.anthropic_write + " + candidateCol("anthropic_write")),
			"known_mask_and":        gorm.Expr("usage_event_archive_hours.known_mask_and & " + candidateCol("known_mask_and")),
			"cache_unknown_count":   gorm.Expr("usage_event_archive_hours.cache_unknown_count + " + candidateCol("cache_unknown_count")),
			"archived_at":           now,
		}),
	}).Create(&buckets).Error; err != nil {
		return err
	}
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	result := tx.Where("id IN ? AND source_state = ? AND applied_version = ?", ids, UsageEventSourceReady, UsageEventProjectionVersion).Delete(&UsageEvent{})
	return result.Error
}

// CountExpiredUsageEvents counts ready+applied raw facts below target that the
// archiver has not consumed yet.
func CountExpiredUsageEvents(ctx context.Context, target int64) (int64, error) {
	if ctx == nil || DB == nil || target <= 0 {
		return 0, ErrUsageEventInvalid
	}
	var total int64
	err := DB.WithContext(ctx).Model(&UsageEvent{}).
		Where("occurred_at < ? AND applied_version = ? AND source_state = ?", target, UsageEventProjectionVersion, UsageEventSourceReady).
		Count(&total).Error
	return total, err
}

// usageFactArchiveTotals adds archived buckets to a totals query. It returns
// false when the filter cannot be answered from archived dimensions (request
// IDs are detail-only) so the caller can keep the raw answer.
func usageFactArchiveTotals(ctx context.Context, filter LogFilter, boundary int64, totals *usageFactTotals) (bool, error) {
	if totals == nil || boundary <= 0 || filter.RequestId != "" || filter.UpstreamRequestId != "" {
		return false, nil
	}
	query := DB.WithContext(ctx).Model(&UsageEventArchiveHour{}).
		Where("kind = ? AND hour_start < ?", UsageEventKindConsume, boundary)
	// Archived buckets are whole hours. Include a bucket when it overlaps the
	// requested range; a range edge inside an archived hour therefore counts
	// that whole hour. Hour-aligned ranges (day/hour pickers) are exact, which
	// is why the boundary itself is hour-aligned. The admin storage view states
	// this hour granularity next to the setting.
	if filter.StartTimestamp > 0 {
		query = query.Where("hour_start + 3600 > ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("hour_start <= ?", filter.EndTimestamp)
	}
	if filter.UserId != 0 {
		query = query.Where("(user_id = ? OR (known_mask_and & ?) = 0)", filter.UserId, UsageEventKnownUserID)
	}
	if filter.UserScope == LogUserScopeSelf || filter.UserScope == LogUserScopeOthers {
		operator := "="
		if filter.UserScope == LogUserScopeOthers {
			operator = "<>"
		}
		query = query.Where("(user_id "+operator+" ? OR (known_mask_and & ?) = 0)", filter.ScopeUserId, UsageEventKnownUserID)
	}
	for _, field := range []struct {
		column  string
		value   string
		pattern bool
		known   UsageEventKnownMask
	}{
		{"model_name", filter.ModelName, true, UsageEventKnownModelName},
		{"username", filter.Username, true, UsageEventKnownUsername},
		{"token_name", filter.TokenName, false, UsageEventKnownTokenName},
		{"group_name", filter.Group, false, UsageEventKnownGroupName},
	} {
		if field.value == "" {
			continue
		}
		condition, value := field.column+" = ?", field.value
		if filter.MatchMode != LogMatchExact {
			value = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(value)
			condition, value = field.column+" LIKE ? ESCAPE '!'", "%"+value+"%"
		} else if field.pattern && strings.Contains(value, "%") {
			var err error
			value, err = sanitizeLikePattern(value)
			if err != nil {
				return false, err
			}
			condition = field.column + " LIKE ? ESCAPE '!'"
		}
		query = query.Where("("+condition+" OR (known_mask_and & ?) = 0)", value, field.known)
	}
	if filter.Channel != 0 {
		query = query.Where("(channel_id = ? OR (known_mask_and & ?) = 0)", filter.Channel, UsageEventKnownChannelID)
	}
	var archive usageFactTotals
	required := UsageEventKnownQuota | UsageEventKnownPromptTokens | UsageEventKnownCompletionTokens
	err := query.Select(`COALESCE(SUM(quota_magnitude), 0) AS quota,
		COALESCE(SUM(prompt_tokens), 0) AS prompt,
		COALESCE(SUM(completion_tokens), 0) AS completion,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read,
		COALESCE(SUM(anthropic_read), 0) AS anthropic_read,
		COALESCE(SUM(anthropic_write), 0) AS anthropic_write,
		COALESCE(SUM(CASE WHEN (known_mask_and & ?) <> ? THEN 1 ELSE 0 END), 0) AS unknown_count,
		COALESCE(SUM(cache_unknown_count), 0) AS cache_unknown_count`,
		required, required).Scan(&archive).Error
	if err != nil {
		return false, err
	}
	totals.Quota += archive.Quota
	totals.Prompt += archive.Prompt
	totals.Completion += archive.Completion
	totals.CacheRead += archive.CacheRead
	totals.AnthropicRead += archive.AnthropicRead
	totals.AnthropicWrite += archive.AnthropicWrite
	totals.UnknownCount += archive.UnknownCount
	totals.CacheUnknownCount += archive.CacheUnknownCount
	return true, nil
}

// UsageEventRetentionStats is the admin-facing summary of the fact store.
type UsageEventRetentionStats struct {
	RetainedEvents int64 `json:"retained_events"`
	OldestAt       int64 `json:"oldest_occurred_at"`
	ArchiveRows    int64 `json:"archive_rows"`
	LegacyAcks     int64 `json:"legacy_acknowledgements"`
	RawBoundary    int64 `json:"raw_boundary"`
}

// GetUsageEventRetentionStats reports row counts, the oldest retained fact and
// the archive boundary so the admin storage view can show growth and effect.
func GetUsageEventRetentionStats(ctx context.Context) (UsageEventRetentionStats, error) {
	var stats UsageEventRetentionStats
	if ctx == nil || DB == nil {
		return stats, errors.New("primary database is unavailable")
	}
	db := DB.WithContext(ctx)
	if err := db.Model(&UsageEvent{}).Count(&stats.RetainedEvents).Error; err != nil {
		return stats, err
	}
	var oldest struct{ Value int64 }
	if err := db.Model(&UsageEvent{}).Select("COALESCE(MIN(occurred_at), 0) AS value").Scan(&oldest).Error; err != nil {
		return stats, err
	}
	stats.OldestAt = oldest.Value
	if db.Migrator().HasTable(&UsageEventArchiveHour{}) {
		if err := db.Model(&UsageEventArchiveHour{}).Count(&stats.ArchiveRows).Error; err != nil {
			return stats, err
		}
	}
	if db.Migrator().HasTable(&UsageLegacyAcknowledgement{}) {
		if err := db.Model(&UsageLegacyAcknowledgement{}).Count(&stats.LegacyAcks).Error; err != nil {
			return stats, err
		}
	}
	boundary, err := GetUsageArchiveRawBoundary(ctx)
	if err != nil {
		return stats, err
	}
	stats.RawBoundary = boundary
	return stats, nil
}

// CountStaleLegacyAcknowledgements counts acknowledgements whose backing
// quota_data row is gone. They no longer protect a covered-hour subtraction.
func CountStaleLegacyAcknowledgements(ctx context.Context) (int64, error) {
	if ctx == nil || DB == nil {
		return 0, nil
	}
	db := DB.WithContext(ctx)
	if !db.Migrator().HasTable(&UsageLegacyAcknowledgement{}) || !db.Migrator().HasTable(&QuotaData{}) {
		return 0, nil
	}
	var total int64
	err := db.Model(&UsageLegacyAcknowledgement{}).
		Where("NOT EXISTS (SELECT 1 FROM quota_data WHERE quota_data.id = usage_legacy_acknowledgements.quota_data_id)").
		Count(&total).Error
	return total, err
}

// DeleteStaleLegacyAcknowledgementsBatch removes up to limit stale rows in one
// short transaction. usage_legacy_hours is untouched: it protects live hours
// owned by the legacy baseline, independent of the acknowledgement row.
func DeleteStaleLegacyAcknowledgementsBatch(ctx context.Context, limit int) (int64, error) {
	if ctx == nil || DB == nil {
		return 0, nil
	}
	limit = min(max(limit, 1), 2000)
	var deleted int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !tx.Migrator().HasTable(&UsageLegacyAcknowledgement{}) || !tx.Migrator().HasTable(&QuotaData{}) {
			return nil
		}
		var rows []UsageLegacyAcknowledgement
		if err := lockForUpdate(tx).
			Where("NOT EXISTS (SELECT 1 FROM quota_data WHERE quota_data.id = usage_legacy_acknowledgements.quota_data_id)").
			Order("event_key").Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		keys := make([]string, 0, len(rows))
		for i := range rows {
			keys = append(keys, rows[i].EventKey)
		}
		result := tx.Where("event_key IN ?", keys).Delete(&UsageLegacyAcknowledgement{})
		deleted = result.RowsAffected
		return result.Error
	})
	return deleted, err
}
