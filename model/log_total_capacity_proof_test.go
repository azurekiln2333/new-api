package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// capacityLinkedUsageLog is a consume log bound to one ready+applied usage
// event exactly the way the live relay binds it. It is the fixture the
// deletion proofs accept: its admin_info carries the usage_event_key, the
// payload digest and the typed facts, while the matching usage_events detail
// row carries the same numbers.
type capacityLinkedUsageLog struct {
	EventKey string
	Log      *Log
}

func createCapacityLinkedUsageLog(t *testing.T, db *gorm.DB, sequence, occurredAt int64) capacityLinkedUsageLog {
	t.Helper()
	report := createCapacityUsageEvent(t, sequence, occurredAt, UsageEventSourceReady)

	log := &Log{
		UserId: int(report.Input.UserID), Username: report.Input.Username, CreatedAt: report.Input.OccurredAt,
		Type: LogTypeConsume, TokenName: report.Input.TokenName, ModelName: report.Input.ModelName,
		PromptTokens: int(report.Input.PromptTokens), CompletionTokens: int(report.Input.CompletionTokens),
		Quota: int(report.Input.QuotaMagnitude), ChannelId: int(report.Input.ChannelID),
		TokenId: int(report.Input.TokenID), Group: report.Input.GroupName, RequestId: report.Input.RequestID,
		UpstreamRequestId: report.Input.UpstreamRequestID,
	}
	other := NewLogOther()
	other.SetPublic("cache_tokens", report.Input.CacheReadTokens)
	other.SetPublic("cache_write_tokens", report.Input.CacheWriteTokens)
	other.SetPublic("usage_semantic", "openai")
	other.SetAdmin("node_name", report.Input.WriterNode)
	other.SetAdmin("submit_node_name", report.Input.ExportNode)
	bound, err := bindUsageSourceReport(log, other, report)
	require.NoError(t, err)
	log.Other = bound.JSONString()
	require.NoError(t, db.Create(log).Error)
	return capacityLinkedUsageLog{EventKey: report.Input.EventKey, Log: log}
}

// createCapacityUsageEvent prepares and applies (or leaves pending) one usage
// event fact with a valid identity and payload digest.
func createCapacityUsageEvent(t *testing.T, sequence, occurredAt int64, state UsageEventSourceState) *UsageSourceReport {
	t.Helper()
	input := usageEventTestInput(sequence)
	input.Identity, input.CollectionEpoch = UsageEventIdentity{}, ""
	input.OccurredAt = occurredAt
	report, err := NewUsageSourceReport(t.Context(), UsageEventSourceRelay, UsageEventKindConsume, input)
	require.NoError(t, err)
	require.NoError(t, PrepareUsageSourceReport(t.Context(), report))
	if state == UsageEventSourceReady {
		require.NoError(t, ConfirmUsageSourceReport(t.Context(), report, UsageEventSourceReady, ""))
	}
	return report
}

// installCapacityLineage installs the usage read lineage marker the deletion
// proofs require, with a synthetic but structurally valid lineage.
func installCapacityLineage(t *testing.T) {
	t.Helper()
	require.NoError(t, MigrateUsageEventBackfill(DB))
	require.NoError(t, installUsageReadLineageTestOnly(t.Context(), UsageReadLineage{
		IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: 0,
		LegacyBaselineDigest:  strings.Repeat("1", usageEventDigestLength),
		FenceDigest:           strings.Repeat("2", usageEventDigestLength),
		LegacySourceNamespace: strings.Repeat("3", usageEventUIDLength),
		LegacyCollectionEpoch: strings.Repeat("4", usageEventUIDLength),
		LiveSourceNamespace:   UsageLiveSourceNamespace(),
		LiveCollectionEpoch:   UsageLiveCollectionEpoch(),
		DashboardEligibility:  UsageEventProjectHours,
	}))
}

// completeCapacityArchiveHour archives every row of the given hour into
// usage_event_archive_hours, deleting the raw usage_events detail rows and
// advancing the durable archive boundary past that hour.
func completeCapacityArchiveHour(t *testing.T, hour int64) {
	t.Helper()
	archived, boundary, err := ArchiveUsageEventRetentionBatch(t.Context(), hour+3600, 2000)
	require.NoError(t, err)
	require.NotZero(t, archived, "fixture hour must hold archivable events")
	require.GreaterOrEqual(t, boundary, hour+3600)
}
