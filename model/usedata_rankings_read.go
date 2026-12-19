package model

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"gorm.io/gorm"
)

const rankingUsageColumns = "user_id, username, model_name, created_at, use_group, token_id, channel_id, node_name, count, quota, token_used, cache_read_tokens, cache_creation_tokens, dimension_known_mask, pending, invalid"

// Only partial UTC hours need source seconds. An inclusive end at :59:59 is
// already a complete hour; an end at :00:00 still needs its one selected second.
func rankingUsageBoundaryHours(start, end int64) []int64 {
	hours := make([]int64, 0, 2)
	if start > 0 && start%3600 != 0 {
		hours = append(hours, start-start%3600)
	}
	if end > 0 && end%3600 != 3599 {
		hour := end - end%3600
		if !slices.Contains(hours, hour) {
			hours = append(hours, hour)
		}
	}
	return hours
}

// Bound source seconds and legacy row times with the same indexable UTC-hour
// ranges. OR selects a shared start/end hour once; MaxInt64 has no next hour.
func rankingUsageBoundaryQuery(query *gorm.DB, column string, hours []int64) *gorm.DB {
	if len(hours) == 0 {
		return query.Where("1 = 0")
	}
	conditions := make([]string, 0, len(hours))
	args := make([]any, 0, len(hours)*2)
	for _, hour := range hours {
		conditions = append(conditions, "("+column+" >= ? AND "+column+" <= ?)")
		args = append(args, hour, hour+min(int64(3599), math.MaxInt64-hour))
	}
	return query.Where("("+strings.Join(conditions, " OR ")+")", args...)
}

// Keep the applied-boundary, pending and acknowledged-legacy token semantics
// identical. The negative sentinel is checked before grouping, so SQL integer
// promotion or cancellation cannot hide an overflowing individual occurrence.
func rankingUsageEventTokensSQL() string {
	return fmt.Sprintf(`CASE
		WHEN e.prompt_tokens < 0 OR e.completion_tokens < 0 OR e.cache_read_tokens < 0 OR e.cache_write_tokens < 0 THEN -1
		WHEN e.usage_semantic NOT IN (%[2]d, %[3]d, %[4]d) THEN -1
		WHEN e.prompt_tokens > %[1]d - e.completion_tokens THEN -1
		WHEN e.usage_semantic <> %[3]d THEN e.prompt_tokens + e.completion_tokens
		WHEN e.cache_read_tokens > %[1]d - e.cache_write_tokens THEN -1
		WHEN e.prompt_tokens + e.completion_tokens > %[1]d - (e.cache_read_tokens + e.cache_write_tokens) THEN -1
		ELSE e.prompt_tokens + e.completion_tokens + e.cache_read_tokens + e.cache_write_tokens END`, int64(math.MaxInt64), UsageSemanticOpenAI, UsageSemanticAnthropic, UsageSemanticOtherExplicit)
}

// Legacy ownership is the same proof for subtracting acknowledged occurrences
// from quota_data and reconstructing their selected source seconds. Invalid
// ownership stays in the result as an error sentinel, never a filtering rule.
func rankingLegacyOwnershipInvalidSQL() string {
	const known = UsageEventKnownUserID | UsageEventKnownUsername | UsageEventKnownModelName | UsageEventKnownGroupName | UsageEventKnownTokenID | UsageEventKnownChannelID | UsageEventKnownExportNode |
		UsageEventKnownPromptTokens | UsageEventKnownCompletionTokens | UsageEventKnownQuota | UsageEventKnownCacheReadTokens | UsageEventKnownCacheWriteTokens | UsageEventKnownUsageSemantic
	return fmt.Sprintf(`CASE WHEN e.id IS NULL OR q.id IS NULL OR e.key_version <> 1 OR a.payload_digest = '' OR a.payload_digest <> e.payload_digest
		OR e.source_state <> %[1]d OR e.kind <> %[2]d OR e.applied_version <> %[3]d OR e.activation_generation <> %[4]d
		OR (e.known_mask & %[5]d) <> %[5]d OR e.quota_magnitude < 0
		OR q.created_at <> e.occurred_at - (e.occurred_at %% 3600)
		OR q.user_id <> e.user_id OR q.username <> e.username OR q.model_name <> e.model_name
		OR q.use_group <> e.group_name OR q.token_id <> e.token_id OR q.channel_id <> e.channel_id OR q.node_name <> e.export_node
		THEN 1 ELSE 0 END`, UsageEventSourceReady, UsageEventKindConsume, UsageEventProjectionVersion, usageDashboardOwnershipVersion, known)
}

type rankingLegacyScanBounds struct {
	start        int64
	end          int64
	boundaryOnly bool
}

// rankingLegacyUsageQuery preserves quota_data's original row-time visibility.
// Only boundary rows lose their proven, acknowledged live contributions. The
// caller applies the original range for values, or all overlapping boundary
// hours for coverage, including a start-hour row excluded from the values.
// Pushing the time bounds into the quota_data scan lets idx_qdt_created_at skip
// out-of-range rows before the boundary ownership join and row projection run.
func rankingLegacyUsageQuery(ctx context.Context, lineage UsageReadLineage, boundaryHours []int64, bounds rankingLegacyScanBounds) *gorm.DB {
	query := DB.WithContext(ctx).Table("quota_data AS q")
	if lineage.IncludeLegacyQuotaData {
		query = query.Where("q.id <= ?", lineage.LegacyQuotaDataMaxID)
	}
	if bounds.boundaryOnly {
		query = rankingUsageBoundaryQuery(query, "q.created_at", boundaryHours)
	} else {
		if bounds.start > 0 {
			query = query.Where("q.created_at >= ?", bounds.start)
		}
		if bounds.end > 0 {
			query = query.Where("q.created_at <= ?", bounds.end)
		}
	}
	columns := []string{"q.user_id", "q.username", "q.model_name", "q.created_at", "q.use_group", "q.token_id", "q.channel_id", "q.node_name"}
	invalid := make([]string, 0, 12)
	if len(boundaryHours) > 0 {
		// Ownership covers the whole legacy hour, not just occurrences selected
		// by start/end. Otherwise out-of-range owned events survive as residue.
		acknowledged := DB.WithContext(ctx).Table("usage_legacy_acknowledgements AS a").
			Joins("JOIN quota_data AS q ON q.id = a.quota_data_id").
			Joins("LEFT JOIN usage_events AS e ON e.event_key = a.event_key").
			Where("(e.id IS NULL OR (e.source_namespace = ? AND e.collection_epoch = ? AND (e.eligibility & ?) <> 0))", lineage.LiveSourceNamespace, lineage.LiveCollectionEpoch, UsageEventProjectHours).
			Select(`a.quota_data_id, e.quota_magnitude AS quota, ` + rankingUsageEventTokensSQL() + ` AS token_used,
				e.cache_read_tokens, e.cache_write_tokens AS cache_creation_tokens, ` + rankingLegacyOwnershipInvalidSQL() + ` AS invalid`)
		acknowledged = rankingUsageBoundaryQuery(acknowledged, "q.created_at", boundaryHours)
		if lineage.IncludeLegacyQuotaData {
			acknowledged = acknowledged.Where("q.id <= ?", lineage.LegacyQuotaDataMaxID)
		}
		owned := DB.WithContext(ctx).Table("(?) AS acknowledged", acknowledged).
			Select(`quota_data_id, COUNT(*) AS count, COALESCE(SUM(quota), 0) AS quota,
				COALESCE(SUM(token_used), 0) AS token_used, COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
				COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens,
				SUM(CASE WHEN invalid <> 0 OR token_used < 0 OR cache_read_tokens < 0 OR cache_creation_tokens < 0 THEN 1 ELSE 0 END) AS invalid`).
			Group("quota_data_id")
		query = query.Joins("LEFT JOIN (?) AS owned ON owned.quota_data_id = q.id", owned)
		invalid = append(invalid, "COALESCE(owned.invalid, 0) <> 0")
	}
	for _, column := range []string{"count", "quota", "token_used", "cache_read_tokens", "cache_creation_tokens"} {
		value := "q." + column
		invalid = append(invalid, value+" < 0")
		if len(boundaryHours) > 0 {
			owned := "COALESCE(owned." + column + ", 0)"
			invalid = append(invalid, owned+" < 0", value+" < "+owned)
			value = "CASE WHEN " + value + " < 0 OR " + owned + " < 0 OR " + value + " < " + owned + " THEN -1 ELSE " + value + " - " + owned + " END"
		}
		columns = append(columns, value+" AS "+column)
	}
	columns = append(columns, "-1 AS dimension_known_mask", "0 AS pending", "CASE WHEN "+strings.Join(invalid, " OR ")+" THEN 1 ELSE 0 END AS invalid")
	return query.Select(strings.Join(columns, ", "))
}

// Before activation, complete hours stay legacy-only and partial hours resolve
// only acknowledged legacy-owned occurrences. Installed readers use complete
// projections, partial-hour applied seconds and the bounded ready tail. All
// parts share ONE statement snapshot with the baseline and ownership subtraction,
// so Apply/mirroring cannot move a fact between independently observed components.
// No diagnostic store is consulted.
func readRankingUsage(ctx context.Context, start, end int64, filter usageDashboardFilter, dimensions []string, dayStarts ...int64) ([]usageDashboardRow, error) {
	if ctx == nil || DB == nil {
		return nil, ErrUsageStatisticsNotReady
	}
	if start < 0 || end < 0 || start > 0 && end > 0 && end < start || filter.RankingLimit < 0 {
		return nil, ErrUsageEventInvalid
	}
	knownDimensions := map[string]UsageEventKnownMask{
		"user_id": UsageEventKnownUserID, "username": UsageEventKnownUsername, "model_name": UsageEventKnownModelName,
		"created_at": 0, "use_group": UsageEventKnownGroupName, "token_id": UsageEventKnownTokenID,
		"channel_id": UsageEventKnownChannelID, "node_name": UsageEventKnownExportNode,
	}
	var dimensionMask UsageEventKnownMask
	for _, dimension := range dimensions {
		known, ok := knownDimensions[dimension]
		if !ok {
			return nil, ErrUsageEventInvalid
		}
		dimensionMask |= known
	}
	if filter.UserID != 0 {
		dimensionMask |= UsageEventKnownUserID
	}
	if filter.FilterUsername || filter.Username != "" {
		dimensionMask |= UsageEventKnownUsername
	}
	if filter.FilterModel || filter.ModelName != "" || filter.NonemptyModel {
		dimensionMask |= UsageEventKnownModelName
	}
	if filter.NonemptyGroup {
		dimensionMask |= UsageEventKnownGroupName
	}
	required := dimensionMask | UsageEventKnownPromptTokens | UsageEventKnownCompletionTokens | UsageEventKnownQuota | UsageEventKnownCacheReadTokens | UsageEventKnownCacheWriteTokens | UsageEventKnownUsageSemantic
	// Calendar-day cuts can split a UTC hour without coinciding with the
	// selected range edges. Re-read those hours from occurrence facts below.
	boundaryHours := rankingUsageBoundaryHours(start, end)
	for _, dayStart := range dayStarts {
		if dayStart <= start || end > 0 && dayStart > end || dayStart%3600 == 0 {
			continue
		}
		hour := dayStart - dayStart%3600
		if !slices.Contains(boundaryHours, hour) {
			boundaryHours = append(boundaryHours, hour)
		}
	}
	slices.Sort(boundaryHours)
	lineage, err := GetUsageReadLineage(ctx)
	if err != nil {
		return nil, err
	}
	for range 2 {
		legacy := rankingLegacyUsageQuery(ctx, lineage, boundaryHours, rankingLegacyScanBounds{start: start, end: end})

		type rankingUsagePart struct {
			alias     string
			query     *gorm.DB
			isPending bool
		}
		activeParts := make([]rankingUsagePart, 0, 4)
		activeParts = append(activeParts, rankingUsagePart{alias: "legacy", query: legacy})

		if lineage.IncludeLegacyQuotaData {
			hourColumns := []string{"h.user_id", "h.username", "h.model_name", "h.hour_start", "h.group_name", "h.token_id", "h.channel_id", "h.export_node", "h.dimension_known_mask"}
			ownershipInvalid := []string{"owned.dimension_key IS NOT NULL AND (owned.projection_version <> h.projection_version OR owned.source_namespace <> h.source_namespace OR owned.collection_epoch <> h.collection_epoch)"}
			for _, column := range []string{"consume_count", "gross_quota", "prompt_tokens", "completion_tokens", "ranking_tokens", "cache_read_tokens", "cache_write_tokens", "input_denominator", "cache_unknown_count", "semantic_unknown_count"} {
				owned := "COALESCE(owned." + column + ", 0)"
				if column == "cache_unknown_count" || column == "semantic_unknown_count" {
					// Removing baseline-owned values never removes their unknownness.
					hourColumns = append(hourColumns, "h."+column)
				} else {
					hourColumns = append(hourColumns, "CASE WHEN h."+column+" < 0 OR "+owned+" < 0 OR h."+column+" < "+owned+" THEN -1 ELSE h."+column+" - "+owned+" END AS "+column)
				}
				ownershipInvalid = append(ownershipInvalid, "h."+column+" < 0", owned+" < 0", "h."+column+" < "+owned)
			}
			hourColumns = append(hourColumns, "CASE WHEN "+strings.Join(ownershipInvalid, " OR ")+" THEN 1 ELSE 0 END AS ownership_invalid")
			netHours := DB.WithContext(ctx).Table("usage_hours AS h").
				Joins("LEFT JOIN usage_legacy_hours AS owned ON owned.dimension_key = h.dimension_key").
				Select(strings.Join(hourColumns, ", ")).
				Where("h.projection_version = ? AND h.source_namespace = ? AND h.collection_epoch = ?", UsageEventProjectionVersion, lineage.LiveSourceNamespace, lineage.LiveCollectionEpoch)
			if start > 0 {
				netHours = netHours.Where("h.hour_start >= ?", start)
			}
			if end > 0 {
				netHours = netHours.Where("h.hour_start <= ?", end)
			}
			if len(boundaryHours) > 0 {
				netHours = netHours.Where("h.hour_start NOT IN ?", boundaryHours)
			}
			hours := DB.WithContext(ctx).Table("(?) AS unowned", netHours).
				Select("user_id, username, model_name, hour_start AS created_at, group_name AS use_group, token_id, channel_id, export_node AS node_name, consume_count AS count, gross_quota AS quota, ranking_tokens AS token_used, cache_read_tokens, cache_write_tokens AS cache_creation_tokens, dimension_known_mask, 0 AS pending, CASE WHEN ownership_invalid <> 0 OR cache_unknown_count <> 0 OR semantic_unknown_count <> 0 OR (dimension_known_mask & ?) <> ? THEN 1 ELSE 0 END AS invalid", dimensionMask, dimensionMask).
				Where("consume_count <> 0 OR ownership_invalid <> 0 OR cache_unknown_count <> 0 OR semantic_unknown_count <> 0 OR (dimension_known_mask & ?) <> ?", dimensionMask, dimensionMask)
			activeParts = append(activeParts, rankingUsagePart{alias: "hours", query: hours})
		}

		if len(boundaryHours) > 0 || lineage.IncludeLegacyQuotaData {
			factTimestamp := "e.occurred_at - (e.occurred_at % 3600)"
			if len(dayStarts) > 0 {
				factTimestamp = "e.occurred_at"
			}
			factColumns := "e.user_id, e.username, e.model_name, " + factTimestamp + " AS created_at, e.group_name AS use_group, e.token_id, e.channel_id, e.export_node AS node_name, 1 AS count, e.quota_magnitude AS quota, " + rankingUsageEventTokensSQL() + " AS token_used, e.cache_read_tokens, e.cache_write_tokens AS cache_creation_tokens, e.known_mask AS dimension_known_mask"
			facts := DB.WithContext(ctx).Table("usage_events AS e").
				Select(factColumns+", CASE WHEN (e.known_mask & ?) <> ? THEN 1 ELSE 0 END AS invalid", required, required).
				Where("e.source_namespace = ? AND e.collection_epoch = ? AND (e.eligibility & ?) <> 0", lineage.LiveSourceNamespace, lineage.LiveCollectionEpoch, UsageEventProjectHours)
			if start > 0 {
				facts = facts.Where("e.occurred_at >= ?", start)
			}
			if end > 0 {
				facts = facts.Where("e.occurred_at <= ?", end)
			}
			if len(boundaryHours) > 0 {
				// Session clones keep the common immutable fact selection
				// without mutating the other component's predicates.
				applied := facts.Session(&gorm.Session{})
				if lineage.IncludeLegacyQuotaData {
					applied = applied.Where("e.source_state = ? AND e.kind = ? AND e.applied_version = ?", UsageEventSourceReady, UsageEventKindConsume, UsageEventProjectionVersion)
				} else {
					// Capture alone must not change the selected legacy history. Only
					// acknowledged occurrences already in its actual quota row can
					// resolve a partial hour; unowned hours/tail wait for cutover.
					// Keep ready/applied/protocol checks in the error sentinel, not
					// WHERE, and retain a missing quota row as an invalid proof.
					applied = applied.
						Joins("JOIN usage_legacy_acknowledgements AS a ON a.event_key = e.event_key").
						Joins("LEFT JOIN quota_data AS q ON q.id = a.quota_data_id").
						Select(factColumns + ", " + rankingLegacyOwnershipInvalidSQL() + " AS invalid")
				}
				applied = rankingUsageBoundaryQuery(applied, "e.occurred_at", boundaryHours)
				activeParts = append(activeParts, rankingUsagePart{alias: "boundary", query: applied})
			}
			if lineage.IncludeLegacyQuotaData {
				tail := facts.Session(&gorm.Session{}).
					Where("e.source_state = ? AND e.kind = ? AND e.applied_version = 0", UsageEventSourceReady, UsageEventKindConsume)
				activeParts = append(activeParts, rankingUsagePart{alias: "pending", query: tail, isPending: true})
			}
		}

		for i := range activeParts {
			part := DB.WithContext(ctx).Table("(?) AS ranking_part", activeParts[i].query)
			// Uncertain attribution stays only in the dimension being filtered;
			// it cannot widen a different, known dimension.
			if filter.UserID != 0 {
				part = part.Where("(user_id = ? OR (dimension_known_mask & ?) = 0)", filter.UserID, UsageEventKnownUserID)
			}
			if filter.FilterUsername || filter.Username != "" {
				part = part.Where("(username = ? OR (dimension_known_mask & ?) = 0)", filter.Username, UsageEventKnownUsername)
			}
			if filter.FilterModel || filter.ModelName != "" {
				part = part.Where("(model_name = ? OR (dimension_known_mask & ?) = 0)", filter.ModelName, UsageEventKnownModelName)
			}
			if filter.NonemptyGroup {
				part = part.Where("(use_group <> '' OR (dimension_known_mask & ?) = 0)", UsageEventKnownGroupName)
			}
			if filter.NonemptyModel {
				part = part.Where("(model_name <> '' OR (dimension_known_mask & ?) = 0)", UsageEventKnownModelName)
			}
			pending := "0"
			if activeParts[i].isPending {
				pending = "1"
				part = part.Limit(usageReadPendingLimit + 1)
			}
			activeParts[i].query = part.Select("user_id, username, model_name, created_at, use_group, token_id, channel_id, node_name, count, quota, token_used, cache_read_tokens, cache_creation_tokens, dimension_known_mask, " + pending + " AS pending, CASE WHEN invalid <> 0 OR count < 0 OR quota < 0 OR token_used < 0 OR cache_read_tokens < 0 OR cache_creation_tokens < 0 THEN 1 ELSE 0 END AS invalid")
		}
		var combined *gorm.DB
		if len(activeParts) == 1 {
			combined = activeParts[0].query
		} else {
			unionClauses := make([]string, 0, len(activeParts))
			unionArgs := make([]any, 0, len(activeParts))
			for _, part := range activeParts {
				unionClauses = append(unionClauses, "SELECT "+rankingUsageColumns+" FROM (?) AS "+part.alias)
				unionArgs = append(unionArgs, part.query)
			}
			combined = DB.WithContext(ctx).Raw(strings.Join(unionClauses, " UNION ALL "), unionArgs...)
		}
		selection := append([]string{}, dimensions...)
		selection = append(selection, "COALESCE(SUM(count), 0) AS count", "COALESCE(SUM(quota), 0) AS quota", "COALESCE(SUM(token_used), 0) AS token_used",
			"COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens", "COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens", "COALESCE(SUM(pending), 0) AS pending", "COALESCE(SUM(invalid), 0) AS invalid")
		query := DB.WithContext(ctx).Table("(?) AS quota_data", combined).Select(strings.Join(selection, ", "))
		if len(dimensions) > 0 {
			// The database owns model-name equality/collation, just as before.
			query = query.Group(strings.Join(dimensions, ", "))
		}
		_, readErr := GetUsageStatisticsCoverage(ctx, UsageStatisticsDashboard, start, end)
		var rows []usageDashboardRow
		if readErr == nil {
			readErr = query.Scan(&rows).Error
		}
		var pending int64
		if readErr == nil {
			for _, row := range rows {
				if row.Invalid != 0 {
					readErr = ErrUsageStatisticsNotReady
					break
				}
				if row.Count < 0 || row.Quota < 0 || row.TokenUsed < 0 || row.CacheReadTokens < 0 || row.CacheCreationTokens < 0 {
					readErr = ErrUsageEventOverflow
					break
				}
				pending, readErr = checkedUsageAdd(pending, row.Pending)
				if readErr != nil {
					break
				}
			}
			if readErr == nil && pending > usageReadPendingLimit {
				readErr = ErrUsageStatisticsNotReady
			}
		}
		if !lineage.IncludeLegacyQuotaData {
			observed, err := GetUsageReadLineage(ctx)
			if err != nil {
				return nil, err
			}
			if observed.IncludeLegacyQuotaData {
				// Discard the entire old-lineage result, including a SQL error.
				lineage = observed
				continue
			}
		}
		if readErr != nil {
			return nil, readErr
		}
		if filter.RankingLimit > 0 {
			// Validate every group and the pending sentinel before Top-N can
			// conceal a bad contribution belonging to a lower-ranked user.
			slices.SortFunc(rows, func(a, b usageDashboardRow) int {
				if order := cmp.Compare(b.TokenUsed, a.TokenUsed); order != 0 {
					return order
				}
				return cmp.Compare(a.UserID, b.UserID)
			})
			rows = rows[:min(filter.RankingLimit, len(rows))]
		}
		return rows, nil
	}
	return nil, ErrUsageStatisticsNotReady
}

// GetRankingUsageCoverage uses the existing dashboard-family certificate, but
// aggregate-only boundary residue cannot attest a second-resolved interval.
// Its visibility remains unchanged in values; even an excluded start-hour row
// makes that historical boundary partial. Live evidence and the baseline flag
// retain their original meanings.
func GetRankingUsageCoverage(ctx context.Context, start, end int64) (UsageStatisticsCoverageView, error) {
	view := UsageStatisticsCoverageView{
		Coverage: UsageCoveragePartial, HistoricalCoverage: UsageCoverageUnknown, LiveCoverage: UsageCoveragePartial,
		StartTimestamp: start, EndTimestamp: end,
	}
	if ctx == nil || DB == nil || start < 0 || end < 0 || start > 0 && end > 0 && end < start {
		return view, ErrUsageEventInvalid
	}
	lineage, err := GetUsageReadLineage(ctx)
	if err != nil {
		return view, err
	}
	boundaryHours := rankingUsageBoundaryHours(start, end)
	if start == 0 {
		// Lifetime coverage keeps its original unbounded-history envelope.
		boundaryHours = nil
	}
	for range 2 {
		var readErr error
		view, readErr = GetUsageStatisticsCoverage(ctx, UsageStatisticsDashboard, start, end)
		var boundary struct {
			Residue int64
			Invalid int64
		}
		if readErr == nil && len(boundaryHours) > 0 {
			legacy := DB.WithContext(ctx).Table("(?) AS legacy_residue", rankingLegacyUsageQuery(ctx, lineage, boundaryHours, rankingLegacyScanBounds{boundaryOnly: true}))
			legacy = legacy.Select("CASE WHEN count <> 0 OR quota <> 0 OR token_used <> 0 OR cache_read_tokens <> 0 OR cache_creation_tokens <> 0 THEN 1 ELSE 0 END AS residue, invalid")
			readErr = DB.WithContext(ctx).Table("(?) AS boundary", legacy).
				Select("COALESCE(SUM(residue), 0) AS residue, COALESCE(SUM(invalid), 0) AS invalid").Scan(&boundary).Error
			if readErr == nil && boundary.Invalid != 0 {
				readErr = ErrUsageStatisticsNotReady
			}
		}
		if !lineage.IncludeLegacyQuotaData {
			observed, err := GetUsageReadLineage(ctx)
			if err != nil {
				return view, err
			}
			if observed.IncludeLegacyQuotaData {
				lineage = observed
				continue
			}
		}
		if readErr != nil {
			return view, readErr
		}
		if boundary.Residue != 0 {
			view.Complete = false
			view.Coverage, view.HistoricalCoverage = UsageCoveragePartial, UsageCoveragePartial
		}
		return view, nil
	}
	return view, ErrUsageStatisticsNotReady
}
