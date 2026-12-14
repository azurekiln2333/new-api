package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// This mode opens the exact stores left by the released migration probe. It
// never creates a database, migrates a schema, or recreates financial fixtures.
func TestReleasedModelRemovalAndLogCleanup(t *testing.T) {
	manifestPath := os.Getenv("R53_RELEASED_MANIFEST")
	if manifestPath == "" {
		t.Skip("R53_RELEASED_MANIFEST selects the hosted same-store verification")
	}
	scenario := os.Getenv("R53_RELEASED_SCENARIO")
	require.NotEmpty(t, scenario)
	require.True(t, strings.HasSuffix(scenario, "-upgrade"))
	completed, err := os.ReadFile(os.Getenv("R53_MIGRATION_COMPLETED"))
	require.NoError(t, err)
	for _, phase := range []struct{ name, sha string }{
		{"seed", os.Getenv("R53_RELEASED_SHA")},
		{"upgrade-first", os.Getenv("R53_CURRENT_SHA")},
		{"upgrade-second", os.Getenv("R53_CURRENT_SHA")},
	} {
		require.NotEmpty(t, phase.sha)
		require.Equal(t, 1, strings.Count(string(completed), scenario+"\t"+phase.name+"\t"+phase.sha+"\n"), "same-store behavior requires the completed exact-source startup chain")
	}
	var manifest struct {
		Financial struct {
			Version    int                              `json:"version"`
			Database   string                           `json:"database"`
			Stage      string                           `json:"stage"`
			Released   []releasedFinancialBehaviorTable `json:"released"`
			AfterFirst []releasedFinancialBehaviorTable `json:"after_first"`
		} `json:"r53_financial"`
	}
	encoded, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(encoded, &manifest))
	require.Equal(t, 1, manifest.Financial.Version)
	require.Equal(t, "first_verified", manifest.Financial.Stage)
	require.Len(t, manifest.Financial.Released, 6)
	require.Len(t, manifest.Financial.AfterFirst, 6)
	primary, logs := openReleasedFinancialBehaviorStores(t, manifest.Financial.Database)
	beforeCounts := make(map[string]int64, 6)
	ids := make(map[string]int, 6)
	for i, table := range []string{"users", "tokens", "top_ups", "user_subscriptions", "subscription_orders", "subscription_pre_consume_records"} {
		released, current := manifest.Financial.Released[i].Table, manifest.Financial.AfterFirst[i].Table
		require.Equal(t, table, released.Name)
		require.Equal(t, table, current.Name)
		require.Len(t, released.Rows, 1)
		require.Len(t, current.Rows, 1)
		require.NotNil(t, released.Rows[0]["id"])
		require.Equal(t, released.Rows[0]["id"], current.Rows[0]["id"])
		id, err := strconv.Atoi(*released.Rows[0]["id"])
		require.NoError(t, err)
		require.Positive(t, id)
		ids[table] = id
		var count int64
		require.NoError(t, primary.Table(table).Count(&count).Error)
		beforeCounts[table] = count
		stored := readReleasedFinancialBehaviorRow(t, primary, table, id)
		require.Equal(t, current.Rows[0], stored)
		for column, expected := range released.Rows[0] {
			require.Equal(t, expected, stored[column], "released field %s.%s must survive before behavior starts", table, column)
		}
	}
	var user User
	var token Token
	require.NoError(t, primary.First(&user, ids["users"]).Error)
	require.NoError(t, primary.First(&token, ids["tokens"]).Error)
	require.Equal(t, "r53-history", user.Username)
	require.Equal(t, user.Id, token.UserId)
	require.Equal(t, 9000, user.Quota)
	require.Equal(t, 123, user.UsedQuota)
	require.Equal(t, 2, user.RequestCount)
	require.Equal(t, 700, token.RemainQuota)
	require.Equal(t, 30, token.UsedQuota)
	var subscription UserSubscription
	var charge SubscriptionPreConsumeRecord
	require.NoError(t, primary.First(&subscription, ids["user_subscriptions"]).Error)
	require.NoError(t, primary.First(&charge, ids["subscription_pre_consume_records"]).Error)
	require.Equal(t, user.Id, subscription.UserId)
	require.Equal(t, user.Id, charge.UserId)
	require.Equal(t, subscription.Id, charge.UserSubscriptionId)
	require.EqualValues(t, 1000, subscription.AmountTotal)
	require.EqualValues(t, 25, subscription.AmountUsed)
	require.EqualValues(t, 25, charge.PreConsumed)
	require.Equal(t, "consumed", charge.Status)
	var order SubscriptionOrder
	var topup TopUp
	require.NoError(t, primary.First(&order, ids["subscription_orders"]).Error)
	require.NoError(t, primary.First(&topup, ids["top_ups"]).Error)
	require.Equal(t, user.Id, order.UserId)
	require.Equal(t, user.Id, topup.UserId)
	require.Equal(t, "charged_quota=25", order.ProviderPayload)
	require.EqualValues(t, 50, topup.Amount)
	require.Equal(t, 1.0, topup.Money)
	installed, err := UsageReadLineageInstalled(t.Context())
	require.NoError(t, err)
	require.False(t, installed, "the migration probe's physical schema rows must not impersonate an operational lineage")

	const name, keep = "r53-released-history-model", "r53-released-history-keep"
	const start, end int64 = 1_700_006_400, 1_700_009_999
	metadata := Model{ModelName: name, NameRule: NameRuleExact, Status: 1}
	require.NoError(t, metadata.Insert())
	channels := []Channel{
		{Name: "R53 released first", Type: 1, Key: "r53-released-first", Models: name + "," + keep, Group: "default", Status: common.ChannelStatusEnabled},
		{Name: "R53 released second", Type: 1, Key: "r53-released-second", Models: name + "," + keep, Group: "default", Status: common.ChannelStatusEnabled},
	}
	for i := range channels {
		require.NoError(t, primary.Create(&channels[i]).Error)
		require.NoError(t, channels[i].UpdateAbilities(primary))
	}
	require.NoError(t, primary.Create(&QuotaData{UserID: user.Id, Username: user.Username, ModelName: name,
		CreatedAt: start, Count: 1, TokenUsed: 40, Quota: 3, CacheReadTokens: 10, CacheCreationTokens: 2}).Error)
	report, err := NewUsageSourceReport(t.Context(), UsageEventSourceRelay, UsageEventKindConsume, UsageEventInput{
		OccurredAt: start + 100, UserID: int64(user.Id), Username: user.Username, TokenID: int64(token.Id), TokenName: token.Name,
		ChannelID: int64(channels[0].Id), ModelName: name, GroupName: "default", WriterNode: common.NodeName, ExportNode: common.NodeName,
		RequestID: "r53-released-history-usage", PromptTokens: 100, CompletionTokens: 20, QuotaMagnitude: 7,
		CacheReadTokens: 30, CacheWriteTokens: 5, UsageSemantic: UsageSemanticOpenAI,
		KnownMask: UsageEventKnownUserID | UsageEventKnownUsername | UsageEventKnownTokenID | UsageEventKnownTokenName |
			UsageEventKnownChannelID | UsageEventKnownModelName | UsageEventKnownGroupName | UsageEventKnownWriterNode |
			UsageEventKnownExportNode | UsageEventKnownRequestID | UsageEventKnownUpstreamRequestID | UsageEventKnownPromptTokens |
			UsageEventKnownCompletionTokens | UsageEventKnownQuota | UsageEventKnownCacheReadTokens | UsageEventKnownCacheWriteTokens | UsageEventKnownUsageSemantic,
	})
	require.NoError(t, err)
	require.NoError(t, PrepareUsageSourceReport(t.Context(), report))
	require.NoError(t, ConfirmUsageSourceReport(t.Context(), report, UsageEventSourceReady, "r53-released-finalized"))
	logContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	logContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	logContext.Set("username", user.Username)
	logContext.Set(common.RequestIdKey, report.Input.RequestID)
	other := NewLogOther()
	other.SetPublic("cache_tokens", 30)
	other.SetPublic("cache_write_tokens", 5)
	other.SetPublic("usage_semantic", "openai")
	other.SetAdmin("submit_node_name", common.NodeName)
	RecordConsumeLog(logContext, user.Id, RecordConsumeLogParams{UsageReport: report, ChannelId: channels[0].Id,
		TokenId: token.Id, TokenName: token.Name, ModelName: name, Group: "default", PromptTokens: 100, CompletionTokens: 20, Quota: 7, Other: other})
	var acknowledgement UsageLegacyAcknowledgement
	require.NoError(t, primary.Where("event_key = ?", report.Input.EventKey).Take(&acknowledgement).Error)
	require.Positive(t, acknowledgement.QuotaDataID)
	baseline, err := InspectUsageLegacyQuotaData(t.Context())
	require.NoError(t, err)
	lineage := transitionTestLineage(baseline)
	lineage.LegacySourceNamespace, lineage.LegacyCollectionEpoch = strings.Repeat("9", 32), strings.Repeat("8", 32)
	importTransitionTestLogs(t, logs, lineage, 1, end)
	var checkpoints int64
	require.NoError(t, primary.Model(&UsageEventBackfill{}).Where("source_namespace = ? AND verified_at > 0", lineage.LegacySourceNamespace).Count(&checkpoints).Error)
	require.EqualValues(t, 1, checkpoints)
	require.NoError(t, ActivateUsageStatisticsLineage(t.Context(), lineage, baseline))
	var refundCount int64
	require.NoError(t, primary.Model(&UsageEvent{}).Where("user_id = ? AND kind = ?", user.Id, UsageEventKindRefund).Count(&refundCount).Error)
	for _, stage := range []string{"historical_ids_verified", "one_channel_removed", "all_channels_and_metadata_removed", "verified_logs_cleared", "replayed"} {
		t.Run(stage, func(t *testing.T) {
			switch stage {
			case "one_channel_removed":
				channels[0].Models = keep
				require.NoError(t, channels[0].Update())
				var sibling Channel
				require.NoError(t, primary.First(&sibling, channels[1].Id).Error)
				assert.Equal(t, name+","+keep, sibling.Models)
			case "all_channels_and_metadata_removed":
				result, err := DeleteModelMetadata([]int{metadata.Id}, true, false)
				require.NoError(t, err)
				assert.Equal(t, ModelDeleteResult{DeletedCount: 1, UpdatedChannels: 1}, result)
				for _, channel := range channels {
					var stored Channel
					require.NoError(t, primary.First(&stored, channel.Id).Error)
					assert.Equal(t, keep, stored.Models)
				}
			case "verified_logs_cleared":
				// Other migration fixtures share the store. Check both target logs
				// explicitly and account for the entire eligible batch.
				for _, requestID := range []string{"released-migration-usage", report.Input.RequestID} {
					var count int64
					require.NoError(t, logs.Model(&Log{}).Where("request_id = ? AND created_at <= ?", requestID, end).Count(&count).Error)
					require.EqualValues(t, 1, count, requestID)
				}
				eligible, err := CountOldLog(t.Context(), end+1)
				require.NoError(t, err)
				deleted, err := DeleteOldLogBatch(t.Context(), end+1, 100)
				require.NoError(t, err)
				assert.Equal(t, eligible, deleted)
				remaining, err := CountOldLog(t.Context(), end+1)
				require.NoError(t, err)
				assert.Zero(t, remaining)
			case "replayed":
				require.NoError(t, ConfirmUsageSourceReport(t.Context(), report, UsageEventSourceReady, "r53-released-finalized"))
			}
			for i, table := range manifest.Financial.AfterFirst {
				assert.Equal(t, table.Table.Rows[0], readReleasedFinancialBehaviorRow(t, primary, table.Table.Name, ids[table.Table.Name]), "released ID at stage %s table %d", stage, i)
				var count int64
				require.NoError(t, primary.Table(table.Table.Name).Count(&count).Error)
				assert.Equal(t, beforeCounts[table.Table.Name], count, "no added or removed financial rows")
			}
			usage, err := GetModelUsageTotals(t.Context(), name, start, end)
			require.NoError(t, err)
			assert.Equal(t, ModelUsageTotals{Requests: 2, Tokens: 160, Quota: 10}, usage)
			rankings, err := GetRankingQuotaTotals(start, end)
			require.NoError(t, err)
			var modelTotals []RankingQuotaTotal
			for _, total := range rankings {
				if total.ModelName == name {
					modelTotals = append(modelTotals, total)
				}
			}
			assert.Equal(t, []RankingQuotaTotal{{ModelName: name, TotalTokens: 160, CacheReadTokens: 40, CacheCreationTokens: 7}}, modelTotals)
			users, err := GetModelUserUsageRanking(t.Context(), name, start, end, 20)
			require.NoError(t, err)
			assert.Equal(t, []UserRankingRow{{UserID: user.Id, Requests: 2, Tokens: 160, Quota: 10}}, users)
			var retainedEvent UsageEvent
			require.NoError(t, primary.Where("event_key = ?", report.Input.EventKey).Take(&retainedEvent).Error)
			assert.Equal(t, UsageEventSourceReady, retainedEvent.SourceState)
			assert.Equal(t, UsageEventProjectionVersion, retainedEvent.AppliedVersion)
			var acknowledgements int64
			require.NoError(t, primary.Model(&UsageLegacyAcknowledgement{}).Where("event_key = ?", report.Input.EventKey).Count(&acknowledgements).Error)
			assert.EqualValues(t, 1, acknowledgements)
			charges, malformed, err := GetSubscriptionBalanceUsedQuota(t.Context(), []int{user.Id})
			require.NoError(t, err)
			assert.Zero(t, malformed)
			assert.Equal(t, map[int]int64{user.Id: 25}, charges)
			var refunds int64
			require.NoError(t, primary.Model(&UsageEvent{}).Where("user_id = ? AND kind = ?", user.Id, UsageEventKindRefund).Count(&refunds).Error)
			assert.Equal(t, refundCount, refunds, "cleanup and replay must not create a refund fact")
			var retained int64
			require.NoError(t, logs.Model(&Log{}).Where("request_id = ?", report.Input.RequestID).Count(&retained).Error)
			if stage == "verified_logs_cleared" || stage == "replayed" {
				assert.Zero(t, retained)
			} else {
				assert.EqualValues(t, 1, retained)
			}
		})
	}
}

type releasedFinancialBehaviorTable struct {
	Table struct {
		Name string               `json:"table"`
		Rows []map[string]*string `json:"rows"`
	} `json:"table"`
}

func openReleasedFinancialBehaviorStores(t *testing.T, database string) (*gorm.DB, *gorm.DB) {
	t.Helper()
	previousDB, previousLogDB := DB, LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousSQLite, previousRedis, previousMemory := common.SQLitePath, common.RedisEnabled, common.MemoryCacheEnabled
	previousConsume, previousExport := common.LogConsumeEnabled, common.DataExportEnabled
	common.SQLitePath = os.Getenv("SQLITE_PATH")
	require.NotEmpty(t, os.Getenv("SQL_DSN"))
	if strings.HasPrefix(os.Getenv("SQL_DSN"), "local") || strings.HasPrefix(os.Getenv("LOG_SQL_DSN"), "local") {
		_, err := os.Stat(common.SQLitePath)
		require.NoError(t, err, "the existing probe SQLite file must exist before opening")
		require.Equal(t, os.Getenv("R53_RELEASED_SCENARIO")+".sqlite", filepath.Base(common.SQLitePath))
	}
	primary, mainType, err := chooseDB("SQL_DSN", false)
	require.NoError(t, err)
	require.Equal(t, database, string(mainType))
	scenario := os.Getenv("R53_RELEASED_SCENARIO")
	if mainType != common.DatabaseTypeSQLite {
		require.Equal(t, "migration_"+strings.ReplaceAll(scenario, "-", "_")+"_primary", primary.Migrator().CurrentDatabase())
	}
	logs, logType := primary, mainType
	if os.Getenv("LOG_SQL_DSN") != "" {
		logs, logType, err = chooseDB("LOG_SQL_DSN", true)
		require.NoError(t, err)
	}
	require.NotEqual(t, common.DatabaseTypeClickHouse, logType, "ClickHouse cleanup remains fail-closed and outside this relational behavior mode")
	require.Equal(t, os.Getenv("MIGRATION_LOG_DIALECT"), string(logType))
	require.Equal(t, os.Getenv("MIGRATION_SHARED_LOG") == "true", logs == primary)
	if logs != primary && logType != common.DatabaseTypeSQLite {
		require.Equal(t, "migration_"+strings.ReplaceAll(scenario, "-", "_")+"_log", logs.Migrator().CurrentDatabase())
	}
	DB, LOG_DB = primary, logs
	common.SetDatabaseTypes(mainType, logType)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	common.LogConsumeEnabled, common.DataExportEnabled = true, true
	initCol()
	for _, db := range []*gorm.DB{primary, logs} {
		var version string
		query := "SELECT version()"
		if db.Dialector.Name() == "sqlite" {
			query = "SELECT sqlite_version()"
		}
		require.NoError(t, db.Raw(query).Scan(&version).Error)
		t.Logf("same-store scenario=%s database=%s version=%s released=%s current=%s", scenario, db.Dialector.Name(), version, os.Getenv("R53_RELEASED_SHA"), os.Getenv("R53_CURRENT_SHA"))
	}
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.SQLitePath, common.RedisEnabled, common.MemoryCacheEnabled = previousSQLite, previousRedis, previousMemory
		common.LogConsumeEnabled, common.DataExportEnabled = previousConsume, previousExport
		initCol()
		if logs != primary {
			connection, err := logs.DB()
			require.NoError(t, err)
			assert.NoError(t, connection.Close())
		}
		connection, err := primary.DB()
		require.NoError(t, err)
		assert.NoError(t, connection.Close())
	})
	return primary, logs
}

func readReleasedFinancialBehaviorRow(t *testing.T, database *gorm.DB, table string, id int) map[string]*string {
	t.Helper()
	rows, err := database.Table(table).Where("id = ?", id).Rows()
	require.NoError(t, err)
	defer rows.Close()
	columns, err := rows.Columns()
	require.NoError(t, err)
	require.True(t, rows.Next(), "released ID must remain present in %s", table)
	values := make([]sql.NullString, len(columns))
	targets := make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	require.NoError(t, rows.Scan(targets...))
	result := make(map[string]*string, len(columns))
	for i, column := range columns {
		if !values[i].Valid {
			result[column] = nil
			continue
		}
		value := values[i].String
		if column == "password" || column == "access_token" || column == "key" || column == "verification_code" {
			value = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(value)))
		}
		result[column] = &value
	}
	require.False(t, rows.Next(), "released ID must remain unique")
	require.NoError(t, rows.Err())
	return result
}

func seedFlowQuotaData(t *testing.T, quotaData QuotaData) {
	t.Helper()
	require.NoError(t, DB.Create(&quotaData).Error)
}

func seedFlowLookupData(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.Create(&Channel{Id: 1, Name: "east"}).Error)
	require.NoError(t, DB.Create(&Channel{Id: 2, Name: "west"}).Error)
	require.NoError(t, DB.Create(&Token{Id: 11, UserId: 1, Key: "sk-primary", Name: "primary"}).Error)
	require.NoError(t, DB.Create(&Token{Id: 22, UserId: 2, Key: "sk-backup", Name: "backup"}).Error)
	require.NoError(t, DB.Delete(&Token{Id: 11}).Error)
}

func TestGetFlowQuotaDataUsesQuotaDataRoleSpecificDimensions(t *testing.T) {
	truncateTables(t)
	seedFlowLookupData(t)

	seedFlowQuotaData(t, QuotaData{
		UserID:    1,
		Username:  "alice",
		NodeName:  "node-a",
		TokenID:   11,
		UseGroup:  "vip",
		ModelName: "gpt-a",
		ChannelID: 1,
		CreatedAt: 1000,
		Count:     2,
		Quota:     100,
		TokenUsed: 40,
	})
	seedFlowQuotaData(t, QuotaData{
		UserID:    1,
		Username:  "alice",
		NodeName:  "node-a",
		TokenID:   11,
		UseGroup:  "vip",
		ModelName: "gpt-a",
		ChannelID: 1,
		CreatedAt: 1100,
		Count:     1,
		Quota:     50,
		TokenUsed: 20,
	})
	seedFlowQuotaData(t, QuotaData{
		UserID:    1,
		Username:  "alice",
		NodeName:  "node-a",
		TokenID:   11,
		UseGroup:  "vip",
		ModelName: "gpt-a",
		ChannelID: 2,
		CreatedAt: 1200,
		Count:     1,
		Quota:     25,
		TokenUsed: 10,
	})
	seedFlowQuotaData(t, QuotaData{
		UserID:    2,
		Username:  "bob",
		NodeName:  "node-b",
		TokenID:   22,
		UseGroup:  "default",
		ModelName: "gpt-b",
		ChannelID: 1,
		CreatedAt: 1300,
		Count:     3,
		Quota:     70,
		TokenUsed: 30,
	})
	seedFlowQuotaData(t, QuotaData{
		UserID:    1,
		Username:  "alice",
		ModelName: "legacy",
		CreatedAt: 1400,
		Count:     99,
		Quota:     999,
		TokenUsed: 999,
	})
	require.NoError(t, MigrateUsageStatistics(DB))
	var legacyMaxID int64
	require.NoError(t, DB.Model(&QuotaData{}).Select("COALESCE(MAX(id), 0)").Scan(&legacyMaxID).Error)
	installUsageReaderTestCoverage(t, DB, legacyMaxID, 900, 2000)

	rootRows, err := GetFlowQuotaData(900, 2000, "", 0, common.RoleRootUser)
	require.NoError(t, err)
	require.Len(t, rootRows, 3)
	// Token 11 was soft-deleted, so its name is intentionally left empty for the
	// frontend to render a localized "deleted (id)" label instead.
	require.Equal(t, FlowQuotaData{
		UserID:      1,
		Username:    "alice",
		NodeName:    "node-a",
		TokenID:     11,
		TokenName:   "",
		UseGroup:    "vip",
		ChannelID:   1,
		ChannelName: "east",
		ModelName:   "gpt-a",
		TokenUsed:   60,
		Count:       3,
		Quota:       150,
	}, *rootRows[0])
	// A token that still exists resolves to its current name.
	require.Equal(t, 22, rootRows[1].TokenID)
	require.Equal(t, "backup", rootRows[1].TokenName)

	adminRows, err := GetFlowQuotaData(900, 2000, "alice", 0, common.RoleAdminUser)
	require.NoError(t, err)
	require.Len(t, adminRows, 2)
	require.Equal(t, 0, adminRows[0].TokenID)
	require.Empty(t, adminRows[0].TokenName)
	require.Empty(t, adminRows[0].NodeName)
	require.Equal(t, "alice", adminRows[0].Username)
	require.Equal(t, "vip", adminRows[0].UseGroup)
	require.Equal(t, "east", adminRows[0].ChannelName)
	require.Equal(t, 150, adminRows[0].Quota)

	selfRows, err := GetFlowQuotaData(900, 2000, "", 1, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, selfRows, 1)
	require.Empty(t, selfRows[0].Username)
	require.Equal(t, 0, selfRows[0].ChannelID)
	require.Empty(t, selfRows[0].ChannelName)
	require.Empty(t, selfRows[0].TokenName)
	require.Equal(t, "vip", selfRows[0].UseGroup)
	require.Equal(t, 175, selfRows[0].Quota)
}

func TestUsageStatisticsReadersDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openUsageEventTestDatabase(t, dialect)
			logDB := withOpenTestLogDatabase(t, "sqlite", "")
			require.NoError(t, db.AutoMigrate(&QuotaData{}, &Ability{}, &Channel{}, &Token{}))
			require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&QuotaData{}).Error)
			t.Cleanup(func() {
				require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&QuotaData{}).Error)
			})
			ctx := context.Background()
			const hour int64 = 1699999200
			baseline := QuotaData{UserID: 91230, Username: "old-name", ModelName: "reader-model", CreatedAt: hour,
				UseGroup: "group-甲", TokenID: 91231, ChannelID: 9420, NodeName: "ingress", Count: 2, Quota: 50,
				TokenUsed: 100, CacheReadTokens: 10, CacheCreationTokens: 2}
			require.NoError(t, db.Create(&baseline).Error)
			installUsageReaderTestCoverage(t, db, int64(baseline.Id), hour, hour+3599)
			// This post-fence legacy write must never enter the frozen baseline.
			lateLegacy := baseline
			lateLegacy.Id, lateLegacy.TokenUsed = 0, 9999
			require.NoError(t, db.Create(&lateLegacy).Error)
			var receipts []UsageEventReceipt
			for i := range 2 {
				input := usageEventTestInput(int64(i + 1))
				input.OccurredAt, input.ChannelID, input.ModelName = hour+100+int64(i), 9420, "reader-model"
				input.RequestID, input.UpstreamRequestID = "read-50%_request", "upstream-read"
				if i == 0 {
					input.UsageSemantic = UsageSemanticAnthropic
				} else {
					input.UserID, input.Username = 91234, "second-owner"
				}
				receipt, err := PrepareUsageEvent(ctx, input, UsageEventSourceReady)
				require.NoError(t, err)
				receipts = append(receipts, receipt)
				if i == 0 {
					require.NoError(t, ApplyUsageEvent(ctx, receipt))
				}
				require.NoError(t, logDB.Create(&Log{ChannelId: 9420, UserId: int(input.UserID), Type: LogTypeConsume, CreatedAt: input.OccurredAt, ModelName: input.ModelName, PromptTokens: 100, CompletionTokens: 20, Quota: 7}).Error)
			}
			// Historical imports contribute channel/fact dimensions, never a
			// second copy of the overlapping frozen dashboard baseline.
			historical := usageEventTestInput(3)
			historical.Identity = UsageEventIdentity{SourceNamespace: strings.Repeat("c", 32), SourceKind: UsageEventSourceLegacyRelational, SourceRowID: 1}
			historical.CollectionEpoch, historical.Eligibility = strings.Repeat("d", 32), UsageEventProjectChannel
			historical.OccurredAt, historical.ModelName, historical.RequestID = hour+50, "reader-model", "historical-only"
			historicalReceipt, err := PrepareUsageEvent(ctx, historical, UsageEventSourceReady)
			require.NoError(t, err)
			require.NoError(t, ApplyUsageEvent(ctx, historicalReceipt))

			dashboard, err := GetAllQuotaDates(hour, hour+3599, "")
			require.NoError(t, err)
			require.Len(t, dashboard, 1)
			assert.Equal(t, 375, dashboard[0].TokenUsed)
			assert.Equal(t, 4, dashboard[0].Count)
			assert.Equal(t, 64, dashboard[0].Quota)
			assert.Equal(t, int64(70), dashboard[0].CacheReadTokens)
			assert.Equal(t, int64(12), dashboard[0].CacheCreationTokens)
			// An applied hour from another source namespace in the same epoch is
			// outside the installed live lineage and must not enter the dashboard.
			foreign := usageEventTestInput(5)
			foreign.Identity.SourceNamespace = strings.Repeat("9", 32)
			foreign.OccurredAt, foreign.ModelName = hour+200, "reader-model"
			foreignReceipt, err := PrepareUsageEvent(ctx, foreign, UsageEventSourceReady)
			require.NoError(t, err)
			require.NoError(t, ApplyUsageEvent(ctx, foreignReceipt))
			filteredDashboard, err := GetAllQuotaDates(hour, hour+3599, "")
			require.NoError(t, err)
			assert.Equal(t, dashboard, filteredDashboard)
			rankings, err := GetRankingQuotaTotals(hour, hour+3599)
			require.NoError(t, err)
			require.Equal(t, []RankingQuotaTotal{{ModelName: "reader-model", TotalTokens: 375, CacheReadTokens: 70, CacheCreationTokens: 12}}, rankings)
			buckets, err := GetRankingQuotaBuckets(hour, hour+3599, 3600)
			require.NoError(t, err)
			assert.Equal(t, []RankingQuotaBucket{{ModelName: "reader-model", Bucket: hour, Tokens: 375}}, buckets)
			users, err := GetModelUserUsageRanking(ctx, "reader-model", hour, hour+3599, 1)
			require.NoError(t, err)
			assert.Equal(t, []UserRankingRow{{UserID: 91230, Requests: 3, Tokens: 255, Quota: 57}}, users)
			totals, err := GetModelUsageTotals(ctx, "reader-model", hour, hour+3599)
			require.NoError(t, err)
			assert.Equal(t, ModelUsageTotals{Requests: 4, Tokens: 375, Quota: 64}, totals)
			self, err := GetQuotaDataByUserId(91230, hour, hour+3599)
			require.NoError(t, err)
			assert.Len(t, self, 2, "historical and live usernames retain their own hour dimensions")
			rootFlow, err := GetFlowQuotaData(hour, hour+3599, "", 0, common.RoleRootUser)
			require.NoError(t, err)
			adminFlow, err := GetFlowQuotaData(hour, hour+3599, "", 0, common.RoleAdminUser)
			require.NoError(t, err)
			for _, row := range adminFlow {
				assert.Empty(t, row.NodeName)
				assert.Zero(t, row.TokenID)
			}
			selfFlow, err := GetFlowQuotaData(hour, hour+3599, "second-owner", 91230, common.RoleCommonUser)
			require.NoError(t, err)
			require.Len(t, selfFlow, 1)
			assert.Equal(t, 255, selfFlow[0].TokenUsed)
			assert.Empty(t, selfFlow[0].Username)
			assert.Empty(t, selfFlow[0].NodeName)
			assert.Zero(t, selfFlow[0].ChannelID)

			filter := LogFilter{StartTimestamp: hour + 100, EndTimestamp: hour + 101, RequestId: "50%_", MatchMode: LogMatchFuzzy}
			stat, err := SumUsageEventQuota(ctx, filter)
			require.NoError(t, err)
			assert.Equal(t, Stat{Quota: 14, CacheReadTokens: 60, InputTokens: 235}, stat)
			tokens, err := SumUsageEventTokens(ctx, filter)
			require.NoError(t, err)
			assert.Equal(t, 240, tokens)
			for _, tc := range []struct {
				scope LogUserScope
				quota int
				input int64
			}{
				{LogUserScopeSelf, 7, 135}, {LogUserScopeOthers, 7, 100}, {LogUserScopeAll, 14, 235},
			} {
				scoped := filter
				scoped.UserScope, scoped.ScopeUserId = tc.scope, 91230
				result, err := SumUsageEventQuota(ctx, scoped)
				require.NoError(t, err)
				assert.Equal(t, tc.quota, result.Quota)
				assert.Equal(t, tc.input, result.InputTokens)
			}
			boundary := filter
			boundary.EndTimestamp = hour + 100
			boundary.MatchMode, boundary.RequestId = LogMatchExact, "read-50%_request"
			result, err := SumUsageEventQuota(ctx, boundary)
			require.NoError(t, err)
			assert.Equal(t, 7, result.Quota, "inclusive exact-second boundary retains one event")
			boundary.UserScope = "invalid"
			_, err = SumUsageEventQuota(ctx, boundary)
			assert.ErrorIs(t, err, errInvalidLogUserScope)

			require.NoError(t, logDB.Where("channel_id = ?", 9420).Delete(&Log{}).Error)
			var retained int64
			require.NoError(t, logDB.Model(&Log{}).Where("channel_id = ?", 9420).Count(&retained).Error)
			assert.Zero(t, retained)
			for _, receipt := range receipts {
				require.NoError(t, ApplyUsageEvent(ctx, receipt))
				require.NoError(t, ApplyUsageEvent(ctx, receipt))
			}
			afterDashboard, err := GetAllQuotaDates(hour, hour+3599, "")
			require.NoError(t, err)
			assert.Equal(t, dashboard, afterDashboard)
			afterRankings, err := GetRankingQuotaTotals(hour, hour+3599)
			require.NoError(t, err)
			assert.Equal(t, rankings, afterRankings)
			afterFlow, err := GetFlowQuotaData(hour, hour+3599, "", 0, common.RoleRootUser)
			require.NoError(t, err)
			assert.ElementsMatch(t, rootFlow, afterFlow)
			afterStat, err := SumUsageEventQuota(ctx, filter)
			require.NoError(t, err)
			assert.Equal(t, stat, afterStat)
			partial, err := GetAllQuotaDates(hour-1, hour+3599, "")
			require.NoError(t, err)
			assert.Equal(t, dashboard, partial, "a missing historical certificate does not hide proven durable contributions")
			coverage, err := GetUsageStatisticsCoverage(ctx, UsageStatisticsDashboard, hour-1, hour+3599)
			require.NoError(t, err)
			assert.False(t, coverage.Complete, "a verified interval does not certify omitted history")
			unknown := usageEventTestInput(4)
			unknown.OccurredAt, unknown.ModelName = hour+102, "unknown-semantics"
			unknown.UserID, unknown.Username = 91235, "unknown-owner"
			unknown.UsageSemantic = UsageSemanticUnknown
			unknown.CacheReadTokens = 0
			unknown.KnownMask &^= UsageEventKnownUsageSemantic | UsageEventKnownCacheReadTokens
			unknownReceipt, err := PrepareUsageEvent(ctx, unknown, UsageEventSourceReady)
			require.NoError(t, err)
			for _, applied := range []bool{false, true} {
				if applied {
					require.NoError(t, ApplyUsageEvent(ctx, unknownReceipt))
				}
				unaffectedSelf, err := GetQuotaDataByUserId(91230, hour, hour+3599)
				require.NoError(t, err)
				assert.ElementsMatch(t, self, unaffectedSelf)
				unaffectedName, err := GetQuotaDataByUsername("old-name", hour, hour+3599)
				require.NoError(t, err)
				require.Len(t, unaffectedName, 1)
				assert.Equal(t, 100, unaffectedName[0].TokenUsed)
				unaffectedModel, err := GetModelUsageTotals(ctx, "reader-model", hour, hour+3599)
				require.NoError(t, err)
				assert.Equal(t, totals, unaffectedModel)
				_, err = GetQuotaDataByUserId(91235, hour, hour+3599)
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady)
				_, err = GetQuotaDataByUsername("unknown-owner", hour, hour+3599)
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady)
				_, err = GetModelUsageTotals(ctx, "unknown-semantics", hour, hour+3599)
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady)
				_, err = GetAllQuotaDates(hour, hour+3599, "")
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady, "unknown token semantics are not reported as zero")
			}
			unknownFilter := LogFilter{StartTimestamp: hour + 102, EndTimestamp: hour + 102}
			unknownCache, err := SumUsageEventQuota(ctx, unknownFilter)
			require.NoError(t, err, "unknown cache metadata does not hide known gross usage")
			assert.Equal(t, 7, unknownCache.Quota)
			assert.True(t, unknownCache.CacheUsageUnknown)
			raw, err := SumUsageEventTokens(ctx, unknownFilter)
			require.NoError(t, err, "raw prompt/completion remain independently known")
			assert.Equal(t, 120, raw)
			now := common.GetTimestamp()
			lineage, err := GetUsageReadLineage(ctx)
			require.NoError(t, err)
			require.NoError(t, AttestUsageStatisticsCoverage(ctx, UsageStatisticsCoverage{
				Family: UsageStatisticsFacts, StartAt: now - 120, EndAt: now, LineageDigest: lineage.LineageDigest,
				ManifestDigest: strings.Repeat("e", 64), SourceSeal: strings.Repeat("f", 64),
			}))
			for i, timestamp := range []int64{now - 90, now - 10} {
				input := usageEventTestInput(int64(i + 20))
				input.OccurredAt, input.RequestID = timestamp, "recent-window"
				_, err := PrepareUsageEvent(ctx, input, UsageEventSourceReady)
				require.NoError(t, err)
			}
			recent, err := SumUsageEventQuota(ctx, LogFilter{StartTimestamp: now - 120, EndTimestamp: now, RequestId: "recent-window", MatchMode: LogMatchExact})
			require.NoError(t, err)
			assert.Equal(t, 14, recent.Quota)
			assert.Equal(t, 1, recent.Rpm)
			assert.Equal(t, 120, recent.Tpm)
			past, err := SumUsageEventQuota(ctx, LogFilter{StartTimestamp: now - 120, EndTimestamp: now - 70, RequestId: "recent-window", MatchMode: LogMatchExact})
			require.NoError(t, err)
			assert.Equal(t, 7, past.Quota)
			assert.Zero(t, past.Rpm)
			assert.Zero(t, past.Tpm)
			clearUsageEventTestRows(t, db)
			unattributed := usageEventTestInput(6)
			unattributed.OccurredAt = hour + 100
			unattributed.UserID, unattributed.Username, unattributed.ModelName = 0, "", ""
			unattributed.KnownMask &^= UsageEventKnownUserID | UsageEventKnownUsername | UsageEventKnownModelName
			unattributedReceipt, err := PrepareUsageEvent(ctx, unattributed, UsageEventSourceReady)
			require.NoError(t, err)
			for _, applied := range []bool{false, true} {
				if applied {
					require.NoError(t, ApplyUsageEvent(ctx, unattributedReceipt))
				}
				_, err = GetQuotaDataByUserId(91230, hour, hour+3599)
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady, "unknown ownership cannot certify a self subtotal")
				_, err = GetQuotaDataByUsername("old-name", hour, hour+3599)
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady)
				_, err = GetModelUsageTotals(ctx, "reader-model", hour, hour+3599)
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady)
			}
			clearUsageEventTestRows(t, db)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				for i := range usageReadPendingLimit + 1 {
					input := usageEventTestInput(int64(i + 1))
					input.OccurredAt = hour + 100
					if _, err := PrepareUsageEventTx(tx, input, UsageEventSourceReady); err != nil {
						return err
					}
				}
				return nil
			}))
			_, err = GetAllQuotaDates(hour, hour+3599, "")
			assert.ErrorIs(t, err, ErrUsageStatisticsNotReady, "dashboard does not publish a truncated pending tail")
		})
	}
}

func TestUsageStatisticsTransitionDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openUsageEventTestDatabase(t, dialect)
			logs := withOpenTestLogDatabase(t, "sqlite", "")
			require.NoError(t, db.AutoMigrate(&QuotaData{}, &Ability{}, &Channel{}, &Token{}))
			prepareUsageBackfillFixture(t, db)
			require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&QuotaData{}).Error)
			for _, table := range []any{&UsageLegacyAcknowledgement{}, &UsageLegacyHour{}, &UsageStatisticsTransition{}} {
				require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
			}
			oldLogs, oldExport := common.LogConsumeEnabled, common.DataExportEnabled
			oldCache, oldPending := CacheQuotaData, pendingUsageLegacyReports
			common.LogConsumeEnabled, common.DataExportEnabled = true, true
			CacheQuotaData, pendingUsageLegacyReports = make(map[string]*QuotaData), make(map[string]UsageSourceReport)
			t.Cleanup(func() {
				common.LogConsumeEnabled, common.DataExportEnabled = oldLogs, oldExport
				CacheQuotaData, pendingUsageLegacyReports = oldCache, oldPending
				for _, table := range []any{&UsageLegacyAcknowledgement{}, &UsageLegacyHour{}, &UsageStatisticsTransition{}, &QuotaData{}} {
					require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
				}
			})
			t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")
			const hour int64 = 1699999200
			// Aggregate-only history predates all numeric facts and must survive.
			require.NoError(t, db.Create(&QuotaData{UserID: 91230, Username: "usage-owner", ModelName: "transition-model", CreatedAt: hour,
				UseGroup: "group-甲", TokenID: 91231, ChannelID: 9420, NodeName: common.NodeName, Count: 2, Quota: 50, TokenUsed: 100}).Error)
			ctx := t.Context()
			report := newTransitionUsageReport(t, hour+100)
			writeTransitionConsumeLog(t, report)
			require.NoError(t, mirrorUsageLegacyReport(ctx, report), "replay cannot add the same legacy occurrence twice")
			var acknowledgements int64
			require.NoError(t, db.Model(&UsageLegacyAcknowledgement{}).Count(&acknowledgements).Error)
			assert.EqualValues(t, 1, acknowledgements)
			legacy, err := GetAllQuotaDates(hour, hour+3599, "")
			require.NoError(t, err)
			require.Len(t, legacy, 1)
			assert.Equal(t, 220, legacy[0].TokenUsed)
			assert.Equal(t, 3, legacy[0].Count)
			beforeChannels, err := GetChannelUsages([]int{9420})
			require.NoError(t, err)
			assert.Equal(t, []ChannelUsage{{ChannelId: 9420, RequestCount: 1, PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, Quota: 7}}, beforeChannels)
			_, err = DeleteOldLogBatch(ctx, hour+3599, 100)
			require.ErrorIs(t, err, ErrUsageStatisticsNotReady, "unactivated lineage fences cleanup even for exact applied rows")

			// A failed ownership write cannot leave an ack or aggregate increment.
			failed := newTransitionUsageReport(t, hour+101)
			const callback = "transition:reject-legacy-ack"
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == "usage_legacy_acknowledgements" {
					tx.AddError(errors.New("ownership acknowledgement rejected"))
				}
			}))
			writeTransitionConsumeLog(t, failed)
			require.NoError(t, db.Callback().Create().Remove(callback))
			t.Cleanup(func() { _ = db.Callback().Create().Remove(callback) })
			afterFailedMirror, err := GetAllQuotaDates(hour, hour+3599, "")
			require.NoError(t, err)
			assert.Equal(t, legacy, afterFailedMirror, "a rejected ack rolls back its actual legacy increment")
			baseline, err := InspectUsageLegacyQuotaData(ctx)
			require.NoError(t, err)
			lineage := transitionTestLineage(baseline)
			require.ErrorIs(t, ActivateUsageStatisticsLineage(ctx, lineage, baseline), ErrUsageStatisticsNotReady, "pending keyed ownership must be drained")
			SaveQuotaDataCache()
			require.Empty(t, pendingUsageLegacyReports)
			require.NoError(t, db.Model(&UsageLegacyAcknowledgement{}).Count(&acknowledgements).Error)
			assert.EqualValues(t, 2, acknowledgements)

			// Off-switch and ready-but-unapplied facts are never baseline-owned.
			common.LogConsumeEnabled, common.DataExportEnabled = false, false
			offSwitch := newTransitionUsageReport(t, hour+102)
			writeTransitionConsumeLog(t, offSwitch)
			pending := newTransitionUsageReport(t, hour+103)
			require.NoError(t, ConfirmUsageEvent(ctx, pending.Receipt, UsageEventOutcome{State: UsageEventSourceReady, EvidenceRef: "transition-report"}))
			delayed := newTransitionUsageReport(t, hour+104)
			delayedIdentity := delayed.Input
			common.LogConsumeEnabled, common.DataExportEnabled = true, true
			baseline, err = InspectUsageLegacyQuotaData(ctx)
			require.NoError(t, err)
			lineage = transitionTestLineage(baseline)
			require.ErrorIs(t, ActivateUsageStatisticsLineage(ctx, lineage, baseline), ErrUsageStatisticsNotReady, "unimported retained history cannot be hidden by cutover")
			beforeChannels, err = GetChannelUsages([]int{9420})
			require.NoError(t, err)
			require.Len(t, beforeChannels, 1)
			assert.EqualValues(t, 4, beforeChannels[0].RequestCount, "observed durable usage includes applied and ready-unapplied off-switch facts")
			importTransitionTestLogs(t, logs, lineage, hour, hour+3599)
			importedChannels, err := GetChannelUsages([]int{9420})
			require.NoError(t, err)
			assert.Equal(t, beforeChannels, importedChannels, "verifying linked logs does not add a second occurrence")
			installed, err := UsageReadLineageInstalled(ctx)
			require.NoError(t, err)
			assert.False(t, installed, "observed reads never install historical lineage")
			_, err = DeleteOldLogBatch(ctx, hour+3599, 100)
			require.ErrorIs(t, err, ErrUsageStatisticsNotReady, "available statistics do not authorize cleanup before activation")
			require.NoError(t, ActivateUsageStatisticsLineage(ctx, lineage, baseline))
			require.NoError(t, ActivateUsageStatisticsLineage(ctx, lineage, baseline), "activation replay is idempotent")
			activatedChannels, err := GetChannelUsages([]int{9420})
			require.NoError(t, err)
			assert.Equal(t, beforeChannels, activatedChannels, "real activation preserves observed durable channel totals")
			current, err := GetAllQuotaDates(hour, hour+3599, "")
			require.NoError(t, err)
			require.Len(t, current, 1)
			assert.Equal(t, 580, current[0].TokenUsed, "aggregate-only100 + four distinct live120, with no double-owned copy")
			assert.Equal(t, 6, current[0].Count)
			assert.Equal(t, 78, current[0].Quota)
			post := newTransitionUsageReport(t, hour+105)
			writeTransitionConsumeLog(t, post)
			require.NoError(t, ConfirmUsageSourceReport(ctx, delayed, UsageEventSourceReady, "transition-report"))
			writeTransitionConsumeLog(t, delayed)
			assert.Equal(t, delayedIdentity, delayed.Input, "a pending object never changes its frozen payload at activation")
			require.NoError(t, mirrorUsageLegacyReport(ctx, report), "late duplicate cannot mutate the baseline")
			observed, err := InspectUsageLegacyQuotaData(ctx)
			require.NoError(t, err)
			assert.Equal(t, baseline, observed)
			LogQuotaData(QuotaDataLogParams{UserID: 1, ModelName: "late-old-writer", CreatedAt: hour, Quota: 99})
			assert.Empty(t, CacheQuotaData, "a delayed anonymous writer cannot enqueue after activation")
			current, err = GetAllQuotaDates(hour, hour+3599, "")
			require.NoError(t, err)
			require.Len(t, current, 1)
			assert.Equal(t, 820, current[0].TokenUsed)
			assert.Equal(t, 8, current[0].Count)
			assert.Equal(t, 92, current[0].Quota)
			rankings, err := GetRankingQuotaTotals(hour, hour+3599)
			require.NoError(t, err)
			require.Len(t, rankings, 1)
			assert.EqualValues(t, 820, rankings[0].TotalTokens)
			flow, err := GetFlowQuotaData(hour, hour+3599, "", 0, common.RoleRootUser)
			require.NoError(t, err)
			require.Len(t, flow, 1)
			assert.Equal(t, 820, flow[0].TokenUsed)
			stat, err := SumUsedQuota(LogFilter{Channel: 9420, StartTimestamp: hour, EndTimestamp: hour + 3599})
			require.NoError(t, err)
			assert.Equal(t, 42, stat.Quota)
			channels, err := GetChannelUsages([]int{9420})
			require.NoError(t, err)
			require.Len(t, channels, 1)
			assert.EqualValues(t, beforeChannels[0].RequestCount+2, channels[0].RequestCount, "only the two newly confirmed occurrences are added")
			deleted, err := DeleteOldLogBatch(ctx, hour+3599, 100)
			require.NoError(t, err)
			assert.EqualValues(t, 4, deleted)
			var retained int64
			require.NoError(t, logs.Model(&Log{}).Count(&retained).Error)
			assert.Zero(t, retained)
			_, err = RecoverUsageEventProjections(ctx, 100)
			require.NoError(t, err)
			after, err := GetAllQuotaDates(hour, hour+3599, "")
			require.NoError(t, err)
			assert.Equal(t, current, after)
			afterChannels, err := GetChannelUsages([]int{9420})
			require.NoError(t, err)
			assert.Equal(t, channels, afterChannels)
			afterStat, err := SumUsedQuota(LogFilter{Channel: 9420, StartTimestamp: hour, EndTimestamp: hour + 3599})
			require.NoError(t, err)
			assert.Equal(t, stat, afterStat)
			afterRankings, err := GetRankingQuotaTotals(hour, hour+3599)
			require.NoError(t, err)
			assert.Equal(t, rankings, afterRankings)
			afterFlow, err := GetFlowQuotaData(hour, hour+3599, "", 0, common.RoleRootUser)
			require.NoError(t, err)
			assert.Equal(t, flow, afterFlow)
			coverage, err := GetUsageStatisticsCoverage(ctx, UsageStatisticsDashboard, hour, hour+3599)
			require.NoError(t, err)
			assert.False(t, coverage.Complete, "retained import and ownership never invent all-history completeness")

			t.Run("global_activation_requires_all_retained_numeric_logs", func(t *testing.T) {
				for _, tc := range []struct {
					name            string
					at              int64
					emptyCheckpoint bool
					mutatePayload   bool
				}{
					{name: "before_verified_range", at: 900},
					{name: "after_verified_range", at: 2100},
					{name: "after_verified_high_watermark", at: 1500, emptyCheckpoint: true},
					{name: "changed_retained_payload", at: 1500, mutatePayload: true},
				} {
					t.Run(tc.name, func(t *testing.T) {
						clearTransitionTestHistory(t, db, logs)
						common.LogConsumeEnabled, common.DataExportEnabled = true, true
						lineage := transitionTestLineage(UsageLegacyQuotaDataBaseline{})
						if tc.emptyCheckpoint {
							importTransitionTestLogs(t, logs, lineage, 1000, 2000)
						}
						report := newTransitionUsageReport(t, tc.at)
						writeTransitionConsumeLog(t, report)
						if !tc.emptyCheckpoint {
							importTransitionTestLogs(t, logs, lineage, 1000, 2000)
						}
						if tc.mutatePayload {
							require.NoError(t, logs.Model(&Log{}).Where("channel_id = ?", 9420).Update("quota", 8).Error)
						}
						baseline, err := InspectUsageLegacyQuotaData(ctx)
						require.NoError(t, err)
						lineage = transitionTestLineage(baseline)
						require.ErrorIs(t, ActivateUsageStatisticsLineage(ctx, lineage, baseline), ErrUsageStatisticsNotReady)
						installed, err := UsageReadLineageInstalled(ctx)
						require.NoError(t, err)
						assert.False(t, installed, "a bounded import cannot silently replace lifetime history")
						channels, err := GetChannelUsages([]int{9420})
						require.NoError(t, err)
						require.Len(t, channels, 1)
						assert.EqualValues(t, 7, channels[0].Quota, "failed historical proof does not hide or rewrite the observed fact")
						stat, err := SumUsedQuota(LogFilter{Channel: 9420})
						require.NoError(t, err)
						assert.Equal(t, 7, stat.Quota, "retained payload mutations are not a serving fallback")
						_, err = DeleteOldLogBatch(ctx, 3000, 100)
						require.ErrorIs(t, err, ErrUsageStatisticsNotReady)
						var retained int64
						require.NoError(t, logs.Model(&Log{}).Count(&retained).Error)
						assert.EqualValues(t, 1, retained)
						observed, err := InspectUsageLegacyQuotaData(ctx)
						require.NoError(t, err)
						assert.Equal(t, baseline, observed, "failed cutover preserves aggregate-only history")
					})
				}
			})

			t.Run("statistics_never_read_log_database", func(t *testing.T) {
				for _, tc := range []struct {
					name string
					read func() (any, error)
				}{
					{name: "channel_summary", read: func() (any, error) { return GetChannelUsages([]int{9420}) }},
					{name: "channel_detail", read: func() (any, error) { return GetChannelUsageDetail(9420, []string{"unused"}) }},
					{name: "quota", read: func() (any, error) { return SumUsedQuota(LogFilter{Channel: 9420}) }},
				} {
					t.Run(tc.name, func(t *testing.T) {
						clearTransitionTestHistory(t, db, logs)
						common.LogConsumeEnabled, common.DataExportEnabled = true, true
						report := newTransitionUsageReport(t, hour+100)
						writeTransitionConsumeLog(t, report)
						pending := newTransitionUsageReport(t, hour+101)
						require.NoError(t, ConfirmUsageEvent(ctx, pending.Receipt, UsageEventOutcome{State: UsageEventSourceReady, EvidenceRef: "transition-report"}))
						baseline, err := InspectUsageLegacyQuotaData(ctx)
						require.NoError(t, err)
						lineage := transitionTestLineage(baseline)
						want, err := tc.read()
						require.NoError(t, err)
						switch value := want.(type) {
						case []ChannelUsage:
							require.Len(t, value, 1)
							assert.EqualValues(t, 2, value[0].RequestCount)
							assert.EqualValues(t, 240, value[0].TotalTokens)
						case *ChannelUsageDetail:
							require.NotNil(t, value)
							assert.EqualValues(t, 2, value.RequestCount)
							assert.EqualValues(t, 240, value.TotalTokens)
						case Stat:
							assert.Equal(t, Stat{Quota: 14, CacheReadTokens: 60, InputTokens: 200}, value)
						}
						var unavailable atomic.Bool
						var logReads atomic.Int64
						rejectLogRead := func(tx *gorm.DB) {
							if unavailable.Load() {
								logReads.Add(1)
								tx.AddError(errors.New("fixture: log database unavailable"))
							}
						}
						const callback = "transition:reject-serving-log-read"
						require.NoError(t, logs.Callback().Query().Before("gorm:query").Register(callback, rejectLogRead))
						t.Cleanup(func() { _ = logs.Callback().Query().Remove(callback) })
						require.NoError(t, logs.Callback().Row().Before("gorm:row").Register(callback, rejectLogRead))
						t.Cleanup(func() { _ = logs.Callback().Row().Remove(callback) })
						t.Cleanup(func() { LOG_DB = logs })
						for _, activated := range []bool{false, true} {
							if activated {
								unavailable.Store(false)
								importTransitionTestLogs(t, logs, lineage, hour, hour+3599)
								require.NoError(t, ActivateUsageStatisticsLineage(ctx, lineage, baseline))
							}
							unavailable.Store(true)
							for _, source := range []*gorm.DB{logs, nil} {
								LOG_DB = source
								got, err := tc.read()
								require.NoError(t, err, "observed ready statistics do not require a log connection or historical activation")
								assert.Equal(t, want, got)
							}
							LOG_DB = logs
							assert.Zero(t, logReads.Load(), "serving readers must not attempt a log query")
							installed, err := UsageReadLineageInstalled(ctx)
							require.NoError(t, err)
							assert.Equal(t, activated, installed, "serving reads never activate a lineage")
							for _, family := range []UsageStatisticsFamily{UsageStatisticsFacts, UsageStatisticsChannels} {
								coverage, err := GetUsageStatisticsCoverage(ctx, family, hour, hour+3599)
								require.NoError(t, err)
								assert.False(t, coverage.Complete)
								assert.Equal(t, UsageCoveragePartial, coverage.Coverage)
								assert.Equal(t, UsageCoverageUnknown, coverage.HistoricalCoverage)
							}
						}
					})
				}
			})

			t.Run("legacy_read_activation_cleanup_barriers", func(t *testing.T) {
				for _, tc := range []struct {
					name         string
					dashboardRow bool
					read         func() (any, error)
				}{
					{name: "dashboard_all", read: func() (any, error) { return GetAllQuotaDates(hour, hour+3599, "") }},
					{name: "dashboard_username", read: func() (any, error) { return GetQuotaDataByUsername("usage-owner", hour, hour+3599) }},
					{name: "dashboard_self", read: func() (any, error) { return GetQuotaDataByUserId(91230, hour, hour+3599) }},
					{name: "dashboard_users", read: func() (any, error) { return GetQuotaDataGroupByUser(hour, hour+3599) }},
					{name: "rankings", dashboardRow: true, read: func() (any, error) { return GetRankingQuotaTotals(hour, hour+3599) }},
					{name: "model_totals", dashboardRow: true, read: func() (any, error) { return GetModelUsageTotals(ctx, "transition-model", hour, hour+3599) }},
					{name: "flow", dashboardRow: true, read: func() (any, error) { return GetFlowQuotaData(hour, hour+3599, "", 0, common.RoleAdminUser) }},
				} {
					t.Run(tc.name, func(t *testing.T) {
						clearTransitionTestHistory(t, db, logs)
						common.LogConsumeEnabled, common.DataExportEnabled = true, true
						at := hour + 100
						report := newTransitionUsageReport(t, at)
						writeTransitionConsumeLog(t, report)
						baseline, err := InspectUsageLegacyQuotaData(ctx)
						require.NoError(t, err)
						lineage := transitionTestLineage(baseline)
						importTransitionTestLogs(t, logs, lineage, report.Input.OccurredAt, report.Input.OccurredAt)
						want, err := tc.read()
						require.NoError(t, err)
						// The old dashboard intentionally misses this off-switch
						// fact. A cutover-racing reader must retry to include it.
						common.LogConsumeEnabled, common.DataExportEnabled = false, false
						writeTransitionConsumeLog(t, newTransitionUsageReport(t, at+1))
						common.LogConsumeEnabled, common.DataExportEnabled = true, true
						barrierCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
						t.Cleanup(cancel)
						entered, resume := make(chan struct{}), make(chan struct{})
						var blocked atomic.Bool
						barrier := func(tx *gorm.DB) {
							if tx.Statement.Table != "quota_data" {
								return
							}
							if !blocked.CompareAndSwap(false, true) {
								return
							}
							close(entered)
							select {
							case <-resume:
							case <-barrierCtx.Done():
								tx.AddError(barrierCtx.Err())
							}
						}
						const callback = "transition:legacy-reader-barrier"
						barrierDB := db
						if !tc.dashboardRow {
							require.NoError(t, barrierDB.Callback().Query().Before("gorm:query").Register(callback, barrier))
							t.Cleanup(func() { _ = barrierDB.Callback().Query().Remove(callback) })
						} else {
							require.NoError(t, barrierDB.Callback().Row().Before("gorm:row").Register(callback, barrier))
							t.Cleanup(func() { _ = barrierDB.Callback().Row().Remove(callback) })
						}
						results := make(chan struct {
							value any
							err   error
						}, 1)
						var readers sync.WaitGroup
						var release sync.Once
						readers.Go(func() {
							value, err := tc.read()
							results <- struct {
								value any
								err   error
							}{value, err}
						})
						t.Cleanup(func() {
							release.Do(func() { close(resume) })
							readers.Wait()
						})
						select {
						case <-entered:
						case <-barrierCtx.Done():
							t.Fatal("legacy reader did not reach its SQL barrier")
						}
						require.NoError(t, ActivateUsageStatisticsLineage(barrierCtx, lineage, baseline))
						switched, err := tc.read()
						require.NoError(t, err)
						assert.NotEqual(t, want, switched, "durable cutover includes the off-switch fact")
						want = switched
						deleted, err := DeleteOldLogBatch(barrierCtx, report.Input.OccurredAt+1, 100)
						require.NoError(t, err)
						assert.EqualValues(t, 1, deleted)
						require.NoError(t, ActivateUsageStatisticsLineage(barrierCtx, lineage, baseline), "replay remains valid after proven source cleanup")
						release.Do(func() { close(resume) })
						select {
						case result := <-results:
							require.NoError(t, result.err)
							assert.Equal(t, want, result.value, "return the whole durable response, never a legacy/cleaned hybrid")
						case <-barrierCtx.Done():
							t.Fatal("legacy reader did not complete after cutover")
						}
					})
				}
			})

			t.Run("empty_model_detail_equal_after_activation_and_cleanup", func(t *testing.T) {
				clearTransitionTestHistory(t, db, logs)
				common.LogConsumeEnabled, common.DataExportEnabled = true, true
				writeTransitionConsumeLog(t, newTransitionUsageReport(t, hour+100))
				input := usageEventTestInput(1)
				input.Identity, input.CollectionEpoch = UsageEventIdentity{}, ""
				input.OccurredAt, input.ChannelID, input.ModelName = hour+101, 9420, ""
				input.WriterNode, input.ExportNode = common.NodeName, common.NodeName
				blank, err := NewUsageSourceReport(ctx, UsageEventSourceRelay, UsageEventKindConsume, input)
				require.NoError(t, err)
				require.NoError(t, PrepareUsageSourceReport(ctx, blank))
				writeTransitionConsumeLog(t, blank)
				before, err := GetChannelUsages([]int{9420})
				require.NoError(t, err)
				require.Len(t, before, 1)
				assert.EqualValues(t, 2, before[0].RequestCount)
				assert.EqualValues(t, 240, before[0].TotalTokens)
				detail, err := GetChannelUsageDetail(9420, []string{"configured", ""})
				require.NoError(t, err)
				assert.EqualValues(t, 1, detail.RequestCount)
				assert.EqualValues(t, 120, detail.TotalTokens)
				require.Len(t, detail.Models, 2)
				baseline, err := InspectUsageLegacyQuotaData(ctx)
				require.NoError(t, err)
				lineage := transitionTestLineage(baseline)
				importTransitionTestLogs(t, logs, lineage, hour, hour+3599)
				require.NoError(t, ActivateUsageStatisticsLineage(ctx, lineage, baseline))
				for _, cleanup := range []bool{false, true} {
					if cleanup {
						deleted, err := DeleteOldLogBatch(ctx, hour+3599, 100)
						require.NoError(t, err)
						assert.EqualValues(t, 2, deleted)
					}
					after, err := GetChannelUsages([]int{9420})
					require.NoError(t, err)
					assert.Equal(t, before, after)
					afterDetail, err := GetChannelUsageDetail(9420, []string{"configured", ""})
					require.NoError(t, err)
					assert.Equal(t, detail, afterDetail)
				}
			})
		})
	}
}

func clearTransitionTestHistory(t *testing.T, primary, source *gorm.DB) {
	t.Helper()
	clearUsageEventTestRows(t, primary)
	for _, table := range []any{&UsageEventBackfillTuple{}, &UsageEventBackfill{}, &UsageStatisticsCoverage{}, &UsageStatisticsLineage{},
		&UsageLegacyAcknowledgement{}, &UsageLegacyHour{}, &UsageStatisticsTransition{}, &QuotaData{}} {
		require.NoError(t, primary.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
	}
	require.NoError(t, source.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&Log{}).Error)
	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	CacheQuotaData, pendingUsageLegacyReports = make(map[string]*QuotaData), make(map[string]UsageSourceReport)
}

func TestUsageStatisticsTransitionRejectsAmbiguousHistoryAndBuffers(t *testing.T) {
	db := openUsageEventTestDatabase(t, "sqlite")
	logs := withOpenTestLogDatabase(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&QuotaData{}))
	prepareUsageBackfillFixture(t, db)
	oldCache, oldPending := CacheQuotaData, pendingUsageLegacyReports
	CacheQuotaData, pendingUsageLegacyReports = make(map[string]*QuotaData), make(map[string]UsageSourceReport)
	t.Cleanup(func() { CacheQuotaData, pendingUsageLegacyReports = oldCache, oldPending })
	baseline, err := InspectUsageLegacyQuotaData(t.Context())
	require.NoError(t, err)
	lineage := transitionTestLineage(baseline)
	importTransitionTestLogs(t, logs, lineage, 1000, 2000)
	CacheQuotaData["old-node-buffer"] = &QuotaData{UserID: 1, ModelName: "old-model", CreatedAt: 0, Count: 1, Quota: 9}
	require.ErrorIs(t, ActivateUsageStatisticsLineage(t.Context(), lineage, baseline), ErrUsageStatisticsNotReady)
	SaveQuotaDataCache()
	require.Empty(t, CacheQuotaData)
	baseline, err = InspectUsageLegacyQuotaData(t.Context())
	require.NoError(t, err)
	lineage = transitionTestLineage(baseline)
	ambiguous := usageEventTestInput(1)
	ambiguous.Identity.SourceNamespace, ambiguous.CollectionEpoch = UsageLiveSourceNamespace(), UsageLiveCollectionEpoch()
	_, err = PrepareUsageEvent(t.Context(), ambiguous, UsageEventSourceReady)
	require.NoError(t, err)
	require.ErrorIs(t, ActivateUsageStatisticsLineage(t.Context(), lineage, baseline), ErrUsageStatisticsNotReady, "old codec facts have no occurrence-level overlap proof")
	installed, err := UsageReadLineageInstalled(t.Context())
	require.NoError(t, err)
	assert.False(t, installed)
	var retained int64
	require.NoError(t, db.Model(&UsageEvent{}).Count(&retained).Error)
	assert.EqualValues(t, 1, retained, "ambiguous facts are neither discarded nor relabelled")
}

func newTransitionUsageReport(t *testing.T, at int64) *UsageSourceReport {
	t.Helper()
	input := usageEventTestInput(at)
	input.Identity, input.CollectionEpoch = UsageEventIdentity{}, ""
	input.OccurredAt, input.ChannelID, input.ModelName = at, 9420, "transition-model"
	input.WriterNode, input.ExportNode = common.NodeName, common.NodeName
	report, err := NewUsageSourceReport(t.Context(), UsageEventSourceRelay, UsageEventKindConsume, input)
	require.NoError(t, err)
	require.NoError(t, PrepareUsageSourceReport(t.Context(), report))
	return report
}

func writeTransitionConsumeLog(t *testing.T, report *UsageSourceReport) {
	t.Helper()
	require.NoError(t, ConfirmUsageSourceReport(t.Context(), report, UsageEventSourceReady, "transition-report"))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set("username", report.Input.Username)
	other := NewLogOther()
	other.SetPublic("cache_tokens", int(report.Input.CacheReadTokens))
	other.SetPublic("cache_write_tokens", int(report.Input.CacheWriteTokens))
	other.SetPublic("usage_semantic", "openai")
	RecordConsumeLog(c, int(report.Input.UserID), RecordConsumeLogParams{
		UsageReport: report, ChannelId: int(report.Input.ChannelID), TokenId: int(report.Input.TokenID),
		TokenName: report.Input.TokenName, ModelName: report.Input.ModelName, Group: report.Input.GroupName,
		PromptTokens: int(report.Input.PromptTokens), CompletionTokens: int(report.Input.CompletionTokens),
		Quota: int(report.Input.QuotaMagnitude), Other: other,
	})
}

func transitionTestLineage(baseline UsageLegacyQuotaDataBaseline) UsageReadLineage {
	return UsageReadLineage{
		IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: baseline.MaxID, LegacyBaselineDigest: baseline.Digest,
		FenceDigest: strings.Repeat("e", 64), LegacySourceNamespace: strings.Repeat("c", 32), LegacyCollectionEpoch: strings.Repeat("d", 32),
		LiveSourceNamespace: UsageLiveSourceNamespace(), LiveCollectionEpoch: UsageLiveCollectionEpoch(), DashboardEligibility: UsageEventProjectHours,
	}
}

func importTransitionTestLogs(t *testing.T, source *gorm.DB, lineage UsageReadLineage, start, end int64) {
	t.Helper()
	var high int64
	require.NoError(t, source.Model(&Log{}).Select("COALESCE(MAX(id), 0)").Scan(&high).Error)
	plan := UsageEventBackfillPlan{
		SourceNamespace: lineage.LegacySourceNamespace, SourceKind: UsageEventSourceLegacyRelational,
		CollectionEpoch: lineage.LegacyCollectionEpoch, StartAt: start, EndAt: end, HighWatermark: high, FenceDigest: lineage.FenceDigest,
	}
	cursor := UsageEventBackfillCursor{}
	for {
		page, err := InspectUsageEventBackfillBatch(t.Context(), source, plan, cursor, 100)
		require.NoError(t, err)
		cursor = page.Next
		if page.Exhausted {
			break
		}
	}
	plan.ExpectedRows, plan.ManifestDigest = cursor.Rows, cursor.Digest
	for {
		progress, err := RunUsageEventBackfillBatch(t.Context(), source, plan, 100)
		require.NoError(t, err)
		if progress.RetainedVerified {
			break
		}
	}
}

func TestLogQuotaDataSplitsRowsByUseGroupTokenChannelAndNode(t *testing.T) {
	truncateTables(t)
	require.NoError(t, MigrateUsageStatistics(DB))
	require.NoError(t, MigrateUsageEventBackfill(DB))
	CacheQuotaDataLock.Lock()
	CacheQuotaData = make(map[string]*QuotaData)
	CacheQuotaDataLock.Unlock()

	LogQuotaData(QuotaDataLogParams{
		UserID:    1,
		Username:  "alice",
		ModelName: "gpt-a",
		CreatedAt: 3661,
		UseGroup:  "vip",
		TokenID:   11,
		ChannelID: 1,
		NodeName:  "node-a",
		Quota:     100,
		TokenUsed: 40,
	})
	LogQuotaData(QuotaDataLogParams{
		UserID:    1,
		Username:  "alice",
		ModelName: "gpt-a",
		CreatedAt: 3700,
		UseGroup:  "vip",
		TokenID:   11,
		ChannelID: 1,
		NodeName:  "node-a",
		Quota:     50,
		TokenUsed: 20,
	})
	LogQuotaData(QuotaDataLogParams{
		UserID:    1,
		Username:  "alice",
		ModelName: "gpt-a",
		CreatedAt: 3700,
		UseGroup:  "default",
		TokenID:   11,
		ChannelID: 1,
		NodeName:  "node-a",
		Quota:     25,
		TokenUsed: 10,
	})

	SaveQuotaDataCache()

	var rows []QuotaData
	require.NoError(t, DB.Order("quota DESC").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, int64(3600), rows[0].CreatedAt)
	require.Equal(t, "vip", rows[0].UseGroup)
	require.Equal(t, 11, rows[0].TokenID)
	require.Equal(t, 1, rows[0].ChannelID)
	require.Equal(t, "node-a", rows[0].NodeName)
	require.Equal(t, 2, rows[0].Count)
	require.Equal(t, 150, rows[0].Quota)
	require.Equal(t, 60, rows[0].TokenUsed)
	require.Equal(t, "default", rows[1].UseGroup)
	require.Equal(t, 25, rows[1].Quota)
}

func TestSaveQuotaDataCacheRetainsPendingRowsWhenLineageLookupFails(t *testing.T) {
	previousDB := DB
	previousCache := CacheQuotaData
	DB = nil
	CacheQuotaDataLock.Lock()
	CacheQuotaData = map[string]*QuotaData{"pending": {UserID: 7, Username: "alice", ModelName: "m", CreatedAt: 100, Quota: 9, Count: 1}}
	CacheQuotaDataLock.Unlock()
	t.Cleanup(func() {
		DB = previousDB
		CacheQuotaDataLock.Lock()
		CacheQuotaData = previousCache
		CacheQuotaDataLock.Unlock()
	})

	SaveQuotaDataCache()

	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	require.Len(t, CacheQuotaData, 1)
	require.Equal(t, 9, CacheQuotaData["pending"].Quota)
}
