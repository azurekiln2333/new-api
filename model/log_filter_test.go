package model

import (
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/clickhouse"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const logFilterTestUser = 9001

// logFilterTestRows is the fixture behind the log search and log summary
// tests. Row A uses Anthropic usage semantics (prompt excludes cache), row B
// uses OpenAI semantics (prompt already includes cache), row C carries
// malformed log metadata, and row E is not a consume log.
func logFilterTestRows() []Log {
	return []Log{
		{UserId: logFilterTestUser, CreatedAt: 1000, Type: LogTypeConsume, Username: "alice", TokenName: "tok-main", ModelName: "gpt-4o", Group: "default", RequestId: "req-alpha", PromptTokens: 100, Other: `{"cache_tokens" : 80,"cache_write_tokens" : 20,"usage_semantic" : "anthropic"}`},
		{UserId: logFilterTestUser, CreatedAt: 1001, Type: LogTypeConsume, Username: "alice", TokenName: "tok-alt", ModelName: "gpt-4o-mini", Group: "vip", RequestId: "req-beta", PromptTokens: 200, Other: `{"cache_tokens":50}`},
		{UserId: logFilterTestUser, CreatedAt: 1002, Type: LogTypeConsume, Username: "bob", TokenName: "tok-main", ModelName: "gpt_x", Group: "default", RequestId: "req-gamma", Other: "not-json"},
		{UserId: logFilterTestUser, CreatedAt: 1003, Type: LogTypeConsume, Username: "bob", TokenName: "tok-alt", ModelName: "gptax", Group: "vip", RequestId: "req-delta"},
		{UserId: logFilterTestUser, CreatedAt: 1004, Type: LogTypeError, Username: "alice", ModelName: "gpt-4o", PromptTokens: 999, Other: `{"cache_tokens":999,"usage_semantic":"anthropic"}`},
	}
}

// runLogDatabaseMatrix runs fn against SQLite and, when the matching DSN is
// configured, MySQL, PostgreSQL and ClickHouse. Rows written by these tests
// are scoped to logFilterTestUser and removed afterwards.
func runLogDatabaseMatrix(t *testing.T, fn func(t *testing.T, db *gorm.DB)) {
	t.Helper()
	for _, dialect := range []struct{ kind, env string }{
		{"sqlite", ""},
		{"mysql", "TEST_MYSQL_DSN"},
		{"postgres", "TEST_POSTGRES_DSN"},
		{"clickhouse", "TEST_CLICKHOUSE_DSN"},
	} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := os.Getenv(dialect.env)
			if dialect.env != "" && dsn == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			var driver gorm.Dialector
			switch dialect.kind {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				driver = mysql.Open(dsn)
			case "postgres":
				driver = postgres.Open(dsn)
			case "clickhouse":
				driver = clickhouse.Open(normalizeClickHouseDSN(dsn))
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)

			previousDB, previousType := LOG_DB, common.LogDatabaseType()
			LOG_DB = db
			common.SetLogDatabaseType(common.DatabaseType(dialect.kind))
			initCol()
			t.Cleanup(func() {
				if dialect.kind == "clickhouse" {
					require.NoError(t, db.Exec("ALTER TABLE logs DELETE WHERE user_id = ? SETTINGS mutations_sync = 1", logFilterTestUser).Error)
				} else {
					require.NoError(t, db.Where("user_id = ?", logFilterTestUser).Delete(&Log{}).Error)
				}
				LOG_DB = previousDB
				common.SetLogDatabaseType(previousType)
				initCol()
				require.NoError(t, sqlDB.Close())
			})

			if dialect.kind == "clickhouse" {
				require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
			} else {
				require.NoError(t, db.AutoMigrate(&Log{}))
			}
			fn(t, db)
		})
	}
}

func prepareUsageBackfillFixture(t *testing.T, primary *gorm.DB) {
	t.Helper()
	tables := []any{&UsageEventBackfillTuple{}, &UsageEventBackfill{}, &UsageStatisticsCoverage{}, &UsageStatisticsLineage{},
		&UsageLegacyAcknowledgement{}, &UsageLegacyHour{}, &UsageStatisticsTransition{}}
	require.NoError(t, primary.Migrator().DropTable(tables...))
	t.Cleanup(func() { require.NoError(t, primary.Migrator().DropTable(tables...)) })
	require.NoError(t, MigrateUsageEventBackfill(primary))
	require.NoError(t, MigrateUsageEventBackfill(primary))
}

func usageBackfillFixturePlan(t *testing.T, source *gorm.DB) UsageEventBackfillPlan {
	t.Helper()
	kind := source.Dialector.Name()
	sourceKind := UsageEventSourceLegacyRelational
	highWatermark := int64(0)
	if kind == "clickhouse" {
		sourceKind = UsageEventSourceLegacyClickHouse
	} else {
		require.NoError(t, source.Model(&Log{}).
			Select("COALESCE(MAX(id), 0)").
			Where("created_at >= ? AND created_at <= ? AND type IN ?", int64(1000), int64(1004), []int{LogTypeConsume, LogTypeRefund}).
			Scan(&highWatermark).Error)
	}
	return UsageEventBackfillPlan{
		SourceNamespace: strings.Repeat("c", 32), SourceKind: sourceKind, CollectionEpoch: strings.Repeat("d", 32),
		StartAt: 1000, EndAt: 1004, HighWatermark: highWatermark, FenceDigest: strings.Repeat("d", 64),
	}
}

func inspectUsageBackfillFixture(t *testing.T, source *gorm.DB, plan UsageEventBackfillPlan, limit int) UsageEventBackfillPlan {
	t.Helper()
	cursor := UsageEventBackfillCursor{}
	for {
		page, err := InspectUsageEventBackfillBatch(t.Context(), source, plan, cursor, limit)
		require.NoError(t, err)
		cursor = page.Next
		if page.Exhausted {
			break
		}
	}
	plan.ExpectedRows, plan.ManifestDigest = cursor.Rows, cursor.Digest
	return plan
}

func TestLogFilterTextMatchModes(t *testing.T) {
	runLogDatabaseMatrix(t, func(t *testing.T, db *gorm.DB) {
		require.NoError(t, db.Create(logFilterTestRows()).Error)

		// matchedModels returns the consume logs matching filter, by model name.
		matchedModels := func(filter LogFilter) []string {
			filter.UserId = logFilterTestUser
			filter.Type = LogTypeConsume
			logs, _, err := GetUserLogs(logFilterTestUser, filter, 0, 50)
			require.NoError(t, err)
			models := make([]string, 0, len(logs))
			for _, log := range logs {
				models = append(models, log.ModelName)
			}
			slices.Sort(models)
			return models
		}

		t.Run("fuzzy is the default and matches a substring", func(t *testing.T) {
			assert.Equal(t, []string{"gpt-4o", "gpt-4o-mini"}, matchedModels(LogFilter{ModelName: "4o"}))
			assert.Equal(t, []string{"gpt-4o", "gpt-4o-mini"}, matchedModels(LogFilter{ModelName: "4o", MatchMode: LogMatchFuzzy}))
		})

		t.Run("exact matches the whole value only", func(t *testing.T) {
			assert.Empty(t, matchedModels(LogFilter{ModelName: "4o", MatchMode: LogMatchExact}))
			assert.Equal(t, []string{"gpt-4o"}, matchedModels(LogFilter{ModelName: "gpt-4o", MatchMode: LogMatchExact}))
		})

		t.Run("exact keeps the historical % wildcard on the model name", func(t *testing.T) {
			assert.Equal(t, []string{"gpt-4o", "gpt-4o-mini"}, matchedModels(LogFilter{ModelName: "gpt-4%", MatchMode: LogMatchExact}))
		})

		t.Run("fuzzy treats LIKE wildcards in the value literally", func(t *testing.T) {
			assert.Equal(t, []string{"gpt_x"}, matchedModels(LogFilter{ModelName: "gpt_x"}))
			assert.Empty(t, matchedModels(LogFilter{ModelName: "t%o"}))
		})

		t.Run("fuzzy applies to token, group, username and request id", func(t *testing.T) {
			assert.Equal(t, []string{"gpt-4o", "gpt_x"}, matchedModels(LogFilter{Group: "def"}))
			assert.Len(t, matchedModels(LogFilter{TokenName: "tok-"}), 4)
			assert.Equal(t, []string{"gpt-4o", "gpt-4o-mini"}, matchedModels(LogFilter{Username: "ali"}))
			assert.Equal(t, []string{"gpt-4o"}, matchedModels(LogFilter{RequestId: "alpha"}))
			assert.Empty(t, matchedModels(LogFilter{RequestId: "alpha", MatchMode: LogMatchExact}))
		})

		t.Run("the user scope ignores filters on another user's logs", func(t *testing.T) {
			filter := LogFilter{UserId: logFilterTestUser + 1, MatchMode: LogMatchFuzzy}
			logs, total, err := GetUserLogs(logFilterTestUser+1, filter, 0, 50)
			require.NoError(t, err)
			assert.Zero(t, total)
			assert.Empty(t, logs)
		})
	})
}

func TestLogUserScopesShareListStatAndStream(t *testing.T) {
	runLogDatabaseMatrix(t, func(t *testing.T, db *gorm.DB) {
		primaryKind := db.Dialector.Name()
		if primaryKind == "clickhouse" {
			primaryKind = "sqlite"
		}
		primary := openUsageEventTestDatabase(t, primaryKind)
		prepareUsageBackfillFixture(t, primary)
		const modelName = "r33-scope-fixture"
		const upstreamRequestID = "r33-scope-upstream"
		// Every control row differs from the matched rows in exactly one
		// attribute (model, upstream ID or user scope) and carries its own
		// quota, so a filter or scope that drops a condition returns it.
		const altModelName = "qy2-alt-model"
		const altModelRequestID = "r33-ctrl-model-r"
		const altUpstreamRequestID = "qy2-alt-upstream"
		const altUpstreamModelName = "qy2-alt-up-model"
		const altUpstreamID = "r33-ctrl-upstream-r"
		now := time.Now().Unix()
		rows := []Log{
			{UserId: logFilterTestUser, CreatedAt: now - 3, Type: LogTypeConsume, ModelName: modelName, RequestId: "r33-self-a", UpstreamRequestId: upstreamRequestID, Quota: 10, PromptTokens: 100, CompletionTokens: 10, Other: `{"cache_tokens":20}`},
			{UserId: logFilterTestUser + 1, CreatedAt: now - 2, Type: LogTypeConsume, ModelName: modelName, RequestId: "r33-other", UpstreamRequestId: upstreamRequestID, Quota: 20, PromptTokens: 200, CompletionTokens: 20, Other: `{"cache_tokens":30}`},
			{UserId: logFilterTestUser, CreatedAt: now - 1, Type: LogTypeConsume, ModelName: modelName, RequestId: "r33-self-b", UpstreamRequestId: upstreamRequestID, Quota: 30, PromptTokens: 300, CompletionTokens: 30, Other: `{"cache_tokens":40}`},
			{UserId: logFilterTestUser, CreatedAt: now - 4, Type: LogTypeConsume, ModelName: altModelName, RequestId: altModelRequestID + "-self", UpstreamRequestId: upstreamRequestID, Quota: 1000, PromptTokens: 10000, CompletionTokens: 1000, Other: `{"cache_tokens":200}`},
			{UserId: logFilterTestUser + 1, CreatedAt: now - 5, Type: LogTypeConsume, ModelName: altModelName, RequestId: altModelRequestID + "-other", UpstreamRequestId: upstreamRequestID, Quota: 2000, PromptTokens: 20000, CompletionTokens: 2000, Other: `{"cache_tokens":300}`},
			{UserId: logFilterTestUser, CreatedAt: now - 6, Type: LogTypeConsume, ModelName: altUpstreamModelName, RequestId: altUpstreamID + "-self", UpstreamRequestId: altUpstreamRequestID, Quota: 4000, PromptTokens: 40000, CompletionTokens: 4000, Other: `{"cache_tokens":500}`},
			{UserId: logFilterTestUser + 1, CreatedAt: now - 7, Type: LogTypeConsume, ModelName: altUpstreamModelName, RequestId: altUpstreamID + "-other", UpstreamRequestId: altUpstreamRequestID, Quota: 8000, PromptTokens: 80000, CompletionTokens: 8000, Other: `{"cache_tokens":600}`},
		}
		cleanup := func() error {
			if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				return db.Exec("ALTER TABLE logs DELETE WHERE user_id IN ? AND request_id LIKE ? SETTINGS mutations_sync = 1", []int{logFilterTestUser, logFilterTestUser + 1}, "r33-%").Error
			}
			return db.Where("user_id IN ? AND request_id LIKE ?", []int{logFilterTestUser, logFilterTestUser + 1}, "r33-%").Delete(&Log{}).Error
		}
		require.NoError(t, cleanup())
		t.Cleanup(func() { require.NoError(t, cleanup()) })
		require.NoError(t, db.Create(&rows).Error)
		// This scope-only fixture uses synthetic reader membership, not
		// production activation or coverage proof. No source buffers are cleared.
		require.NoError(t, installUsageReadLineageTestOnly(t.Context(), UsageReadLineage{
			IncludeLegacyQuotaData: true,
			LegacyBaselineDigest:   strings.Repeat("c", 64), FenceDigest: strings.Repeat("d", 64),
			LegacySourceNamespace: strings.Repeat("1", 32), LegacyCollectionEpoch: strings.Repeat("2", 32),
			LiveSourceNamespace: strings.Repeat("a", 32), LiveCollectionEpoch: strings.Repeat("b", 32),
			DashboardEligibility: UsageEventProjectHours,
		}))
		// Numeric summaries read independent ready facts; the retained rows
		// above remain the list/export scope fixture only.
		for i, row := range rows {
			input := usageEventTestInput(int64(i + 1))
			input.OccurredAt, input.UserID = row.CreatedAt, int64(row.UserId)
			input.Username, input.TokenName, input.ModelName = row.Username, row.TokenName, row.ModelName
			input.GroupName, input.RequestID, input.UpstreamRequestID = row.Group, row.RequestId, row.UpstreamRequestId
			input.ChannelID, input.TokenID, input.Eligibility = int64(row.ChannelId), int64(row.TokenId), 0
			input.QuotaMagnitude, input.PromptTokens, input.CompletionTokens = int64(row.Quota), int64(row.PromptTokens), int64(row.CompletionTokens)
			input.CacheReadTokens, input.CacheWriteTokens = []int64{20, 30, 40, 200, 300, 500, 600}[i], 0
			_, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
			require.NoError(t, err)
		}
		assertLogScope := func(t *testing.T, filter LogFilter, wantIDs []string, quota, input, cache int64, rpm, tpm int) {
			t.Helper()
			listed, total, err := GetAllLogs(filter, 0, 50)
			require.NoError(t, err)
			assert.EqualValues(t, len(wantIDs), total)
			ids := make([]string, 0, len(listed))
			for _, row := range listed {
				ids = append(ids, row.RequestId)
			}
			assert.ElementsMatch(t, wantIDs, ids)
			_, pageTotal, err := GetAllLogs(filter, 0, 1)
			require.NoError(t, err)
			assert.EqualValues(t, len(wantIDs), pageTotal)
			stat, err := SumUsedQuota(filter)
			require.NoError(t, err)
			assert.Equal(t, quota, int64(stat.Quota))
			assert.Equal(t, input, stat.InputTokens)
			assert.Equal(t, cache, stat.CacheReadTokens)
			assert.Equal(t, rpm, stat.Rpm)
			assert.Equal(t, tpm, stat.Tpm)
			streamed := make([]string, 0, len(wantIDs))
			require.NoError(t, StreamAllLogs(context.Background(), filter, common.RoleAdminUser, func(row *Log) error {
				streamed = append(streamed, row.RequestId)
				return nil
			}))
			assert.ElementsMatch(t, wantIDs, streamed)
		}
		upstreamIDs := []string{"r33-self-b", "r33-other", "r33-self-a", altModelRequestID + "-self", altModelRequestID + "-other"}
		for _, tc := range []struct {
			scope    LogUserScope
			ids      []string
			quota    int64
			input    int64
			cache    int64
			tpm      int
			upstream []string
			upQuota  int64
			upInput  int64
			upCache  int64
		}{
			{LogUserScopeAll, []string{"r33-self-b", "r33-other", "r33-self-a"}, 60, 600, 90, 660, upstreamIDs, 3060, 30600, 590},
			{LogUserScopeSelf, []string{"r33-self-b", "r33-self-a"}, 40, 400, 60, 440, []string{"r33-self-b", "r33-self-a", altModelRequestID + "-self"}, 1040, 10400, 260},
			{LogUserScopeOthers, []string{"r33-other"}, 20, 200, 30, 220, []string{"r33-other", altModelRequestID + "-other"}, 2020, 20200, 330},
		} {
			t.Run(string(tc.scope), func(t *testing.T) {
				filter := LogFilter{UserScope: tc.scope, ScopeUserId: logFilterTestUser, ModelName: modelName, MatchMode: LogMatchExact}
				assertLogScope(t, filter, tc.ids, tc.quota, tc.input, tc.cache, len(tc.ids), tc.tpm)
				fuzzyFilter := filter
				fuzzyFilter.ModelName = "r33-scope"
				fuzzyFilter.MatchMode = LogMatchFuzzy
				assertLogScope(t, fuzzyFilter, tc.ids, tc.quota, tc.input, tc.cache, len(tc.ids), tc.tpm)
				upstreamFilter := filter
				upstreamFilter.ModelName = ""
				upstreamFilter.UpstreamRequestId = "scope-upstream"
				upstreamFilter.MatchMode = LogMatchFuzzy
				assertLogScope(t, upstreamFilter, tc.upstream, tc.upQuota, tc.upInput, tc.upCache, len(tc.upstream), int(tc.upInput*11/10))

				// The same model name with an unmatched upstream ID, and the
				// same upstream ID with an unmatched model name, are excluded.
				modelOnlyFilter := filter
				modelOnlyFilter.UpstreamRequestId = "no-such-upstream"
				assertLogScope(t, modelOnlyFilter, nil, 0, 0, 0, 0, 0)
				fuzzyModelOnlyFilter := fuzzyFilter
				fuzzyModelOnlyFilter.UpstreamRequestId = "no-such-upstream"
				assertLogScope(t, fuzzyModelOnlyFilter, nil, 0, 0, 0, 0, 0)
				upstreamOnlyFilter := upstreamFilter
				upstreamOnlyFilter.ModelName = "no-such-model"
				assertLogScope(t, upstreamOnlyFilter, nil, 0, 0, 0, 0, 0)

				// Control rows are visible only through their own filter and
				// only inside the user scope that owns them.
				for _, control := range []struct {
					name, model, upstream, selfID, otherID string
					selfQuota, otherQuota                  int64
					selfInput, otherInput                  int64
					selfCache, otherCache                  int64
				}{
					// Matches the primary model filter, but carries an unmatched upstream ID.
					{"alt model", altModelName, upstreamRequestID, altModelRequestID + "-self", altModelRequestID + "-other", 1000, 2000, 10000, 20000, 200, 300},
					// Matches the primary upstream ID, but carries an unmatched model.
					{"alt upstream model", altUpstreamModelName, altUpstreamRequestID, altUpstreamID + "-self", altUpstreamID + "-other", 4000, 8000, 40000, 80000, 500, 600},
				} {
					controlFilter := filter
					controlFilter.ModelName = control.model
					controlFilter.UpstreamRequestId = control.upstream
					var wantIDs []string
					var quota, input, cache int64
					if tc.scope != LogUserScopeOthers {
						wantIDs = append(wantIDs, control.selfID)
						quota += control.selfQuota
						input += control.selfInput
						cache += control.selfCache
					}
					if tc.scope != LogUserScopeSelf {
						wantIDs = append(wantIDs, control.otherID)
						quota += control.otherQuota
						input += control.otherInput
						cache += control.otherCache
					}
					tpm := input + input/10
					assertLogScope(t, controlFilter, wantIDs, quota, input, cache, len(wantIDs), int(tpm))
				}
			})
		}

		for _, filter := range []LogFilter{
			{UserScope: "invalid", ScopeUserId: logFilterTestUser},
			{UserScope: LogUserScopeSelf},
			{UserScope: LogUserScopeOthers, ScopeUserId: -1},
			{ScopeUserId: logFilterTestUser},
		} {
			_, _, err := GetAllLogs(filter, 0, 50)
			assert.ErrorIs(t, err, errInvalidLogUserScope)
			_, err = SumUsedQuota(filter)
			assert.ErrorIs(t, err, errInvalidLogUserScope)
			assert.ErrorIs(t, StreamAllLogs(context.Background(), filter, common.RoleAdminUser, func(*Log) error {
				t.Fatal("invalid scope must not stream a row")
				return nil
			}), errInvalidLogUserScope)
		}
	})
}

func TestSumUsedQuotaCountsCacheTokensByUsageSemantics(t *testing.T) {
	runLogDatabaseMatrix(t, func(t *testing.T, db *gorm.DB) {
		require.NoError(t, db.Create(logFilterTestRows()).Error)
		primaryKind := db.Dialector.Name()
		if primaryKind == "clickhouse" {
			primaryKind = "sqlite"
		}
		primary := openUsageEventTestDatabase(t, primaryKind)
		prepareUsageBackfillFixture(t, primary)
		plan := usageBackfillFixturePlan(t, db)
		plan = inspectUsageBackfillFixture(t, db, plan, 2)
		progress, err := RunUsageEventBackfillBatch(t.Context(), db, plan, 100)
		require.NoError(t, err)
		require.True(t, progress.RetainedVerified)
		var eventsBefore, hoursBefore, quotaBefore int64
		require.NoError(t, primary.Model(&UsageEvent{}).Count(&eventsBefore).Error)
		require.NoError(t, primary.Model(&UsageHour{}).Count(&hoursBefore).Error)
		require.NoError(t, primary.Model(&UsageHour{}).Select("COALESCE(SUM(gross_quota), 0)").Scan(&quotaBefore).Error)
		replayed, err := RunUsageEventBackfillBatch(t.Context(), db, plan, 100)
		require.NoError(t, err)
		assert.True(t, replayed.RetainedVerified)
		assert.Zero(t, replayed.BatchRows, "completed import replay is a no-op")
		var eventsAfter, hoursAfter, quotaAfter int64
		require.NoError(t, primary.Model(&UsageEvent{}).Count(&eventsAfter).Error)
		require.NoError(t, primary.Model(&UsageHour{}).Count(&hoursAfter).Error)
		require.NoError(t, primary.Model(&UsageHour{}).Select("COALESCE(SUM(gross_quota), 0)").Scan(&quotaAfter).Error)
		assert.Equal(t, eventsBefore, eventsAfter)
		assert.Equal(t, hoursBefore, hoursAfter)
		assert.Equal(t, quotaBefore, quotaAfter)
		installUsageReaderTestCoverage(t, primary, 0, 1000, 1004)

		for _, tc := range []struct {
			name   string
			filter LogFilter
		}{
			{"unknown cache semantics preserve known usage", LogFilter{UserId: logFilterTestUser}},
			{"cache-read alone cannot prove input semantics or cache writes", LogFilter{UserId: logFilterTestUser, Group: "vi"}},
			{"missing cache metadata is unknown rather than verified zero", LogFilter{UserId: logFilterTestUser, ModelName: "gptax"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				stat, err := SumUsedQuota(tc.filter)
				require.NoError(t, err)
				assert.True(t, stat.CacheUsageUnknown)
				assert.Zero(t, stat.CacheReadTokens, "never expose a partially known cache subtotal")
				assert.Zero(t, stat.InputTokens, "never use an incomplete denominator")
				assert.Zero(t, stat.Quota)
				assert.Zero(t, stat.Rpm, "historical facts are outside the current minute")
				assert.Zero(t, stat.Tpm)
			})
		}

		t.Run("anthropic prompt excludes cache while openai prompt includes it", func(t *testing.T) {
			stat, err := SumUsedQuota(LogFilter{UserId: logFilterTestUser, RequestId: "req-alpha", MatchMode: LogMatchExact})
			require.NoError(t, err)
			assert.False(t, stat.CacheUsageUnknown)
			assert.Equal(t, int64(80), stat.CacheReadTokens)
			assert.Equal(t, int64(200), stat.InputTokens)
		})

		t.Run("known raw tokens remain readable independently of cache metadata", func(t *testing.T) {
			tokens, err := SumUsageEventTokens(t.Context(), LogFilter{UserId: logFilterTestUser})
			require.NoError(t, err)
			assert.Equal(t, 300, tokens)
		})

	})
}

func TestUsageEventRateSeriesDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openUsageEventTestDatabase(t, dialect)
			prepareUsageBackfillFixture(t, db)
			previousLogs := LOG_DB
			LOG_DB = nil
			t.Cleanup(func() { LOG_DB = previousLogs })
			const start int64 = 1700000003
			const owner = 91230
			ctx := t.Context()
			t.Run("inclusive_rates_keep_raw_tokens_scope_and_projection_independence", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				var ready []UsageEventReceipt
				for i, item := range []struct {
					offset     int64
					user       int64
					prompt     int64
					completion int64
					state      UsageEventSourceState
					refund     bool
				}{
					{-1, owner, 1000, 0, UsageEventSourceReady, false},
					{0, owner, 100, 20, UsageEventSourceReady, false},
					{59, owner, 30, 10, UsageEventSourceReady, false},
					{60, owner + 1, 200, 20, UsageEventSourceReady, false},
					{119, owner, 50, 10, UsageEventSourceReady, false},
					{149, owner, 15, 5, UsageEventSourceReady, false},
					{150, owner, 2000, 0, UsageEventSourceReady, false},
					{1, owner, 9000, 0, UsageEventSourcePending, false},
					{2, owner, 9000, 0, UsageEventSourceUnknown, false},
					{3, owner, 0, 0, UsageEventSourceReady, true},
				} {
					input := usageEventTestInput(int64(i + 1))
					input.OccurredAt, input.UserID = start+item.offset, item.user
					input.ModelName, input.TokenName, input.GroupName = "rate-model", "rate-token", "rate-group"
					input.RequestID, input.UpstreamRequestID = "rate-50%_request", "rate-upstream"
					input.PromptTokens, input.CompletionTokens = item.prompt, item.completion
					if item.user != owner {
						input.Username, input.RequestID = "other-owner", "rate-other"
					}
					if item.refund {
						input.Kind, input.Eligibility = UsageEventKindRefund, 0
					}
					state := item.state
					if state == UsageEventSourceUnknown {
						state = UsageEventSourcePending
					}
					receipt, err := PrepareUsageEvent(ctx, input, state)
					require.NoError(t, err)
					if item.state == UsageEventSourceUnknown {
						require.NoError(t, ConfirmUsageEvent(ctx, receipt, UsageEventOutcome{State: UsageEventSourceUnknown, EvidenceRef: "rate-outcome-unknown"}))
					}
					if item.state == UsageEventSourceReady {
						ready = append(ready, receipt)
						if item.offset == 0 {
							require.NoError(t, ApplyUsageEvent(ctx, receipt))
						}
					}
				}
				filter := LogFilter{StartTimestamp: start, EndTimestamp: start + 149}
				want := UsageRateSeries{BucketSeconds: 60, Rates: []UsageRatePoint{
					{Timestamp: start, RPM: 2, TPM: 160},
					{Timestamp: start + 60, RPM: 2, TPM: 280},
					{Timestamp: start + 120, RPM: 2, TPM: 40},
				}}
				series, err := ReadUsageEventRates(ctx, filter)
				require.NoError(t, err)
				assert.Equal(t, want, series)
				installed, err := UsageReadLineageInstalled(ctx)
				require.NoError(t, err)
				assert.False(t, installed, "activation never enables a serving log fallback")
				coverage, err := GetUsageStatisticsCoverage(ctx, UsageStatisticsFacts, start, start+149)
				require.NoError(t, err)
				assert.False(t, coverage.Complete, "dense empty bins remain observed subtotals, not verified historical zero")
				assert.Equal(t, UsageCoveragePartial, coverage.Coverage)

				for _, tc := range []struct {
					name   string
					filter LogFilter
					rates  []UsageRatePoint
				}{
					{"all", LogFilter{UserScope: LogUserScopeAll, ScopeUserId: owner}, want.Rates},
					{"self", LogFilter{UserScope: LogUserScopeSelf, ScopeUserId: owner}, []UsageRatePoint{{start, 2, 160}, {start + 60, 1, 60}, {start + 120, 2, 40}}},
					{"others", LogFilter{UserScope: LogUserScopeOthers, ScopeUserId: owner}, []UsageRatePoint{{start, 0, 0}, {start + 60, 1, 220}, {start + 120, 0, 0}}},
					{"self_id", LogFilter{UserId: owner}, []UsageRatePoint{{start, 2, 160}, {start + 60, 1, 60}, {start + 120, 2, 40}}},
					{"literal_fuzzy_filters", LogFilter{Username: "usage-own", ModelName: "rate-mod", TokenName: "rate-tok", Group: "rate-gro", RequestId: "50%_", UpstreamRequestId: "rate-up", Channel: 91232}, []UsageRatePoint{{start, 2, 160}, {start + 60, 1, 60}, {start + 120, 2, 40}}},
					{"exact_filters", LogFilter{Username: "usage-owner", ModelName: "rate-model", TokenName: "rate-token", Group: "rate-group", RequestId: "rate-50%_request", UpstreamRequestId: "rate-upstream", Channel: 91232, MatchMode: LogMatchExact}, []UsageRatePoint{{start, 2, 160}, {start + 60, 1, 60}, {start + 120, 2, 40}}},
					{"legacy_model_pattern", LogFilter{ModelName: "rate-%", MatchMode: LogMatchExact}, want.Rates},
					{"type_does_not_change_consume_rates", LogFilter{Type: LogTypeRefund}, want.Rates},
					{"empty_match_is_partial_subtotal", LogFilter{TokenName: "missing-token", MatchMode: LogMatchExact}, []UsageRatePoint{{start, 0, 0}, {start + 60, 0, 0}, {start + 120, 0, 0}}},
				} {
					t.Run(tc.name, func(t *testing.T) {
						tc.filter.StartTimestamp, tc.filter.EndTimestamp = start, start+149
						got, err := ReadUsageEventRates(ctx, tc.filter)
						require.NoError(t, err)
						assert.Equal(t, UsageRateSeries{Rates: tc.rates, BucketSeconds: 60}, got)
					})
				}
				// Real retained-row deletion and projection replay cannot change
				// this fact-only curve, including its ready unapplied contribution.
				require.NoError(t, db.AutoMigrate(&Log{}))
				log := Log{UserId: owner, CreatedAt: start, Type: LogTypeConsume, RequestId: "rate-source-row", PromptTokens: 9999}
				require.NoError(t, db.Create(&log).Error)
				t.Cleanup(func() { require.NoError(t, db.Where("id = ?", log.Id).Delete(&Log{}).Error) })
				require.NoError(t, db.Where("id = ?", log.Id).Delete(&Log{}).Error)
				for _, receipt := range ready {
					require.NoError(t, ApplyUsageEvent(ctx, receipt))
					require.NoError(t, ApplyUsageEvent(ctx, receipt))
				}
				after, err := ReadUsageEventRates(ctx, filter)
				require.NoError(t, err)
				assert.Equal(t, want, after)
			})

			t.Run("minute_buckets_are_bounded_and_coarser_final_bins_use_actual_seconds", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				for i, offset := range []int64{119, 120, 86400} {
					input := usageEventTestInput(int64(i + 1))
					input.OccurredAt = start + offset
					_, err := PrepareUsageEvent(ctx, input, UsageEventSourceReady)
					require.NoError(t, err)
				}
				series, err := ReadUsageEventRates(ctx, LogFilter{StartTimestamp: start, EndTimestamp: start + 86399})
				require.NoError(t, err)
				assert.EqualValues(t, 60, series.BucketSeconds)
				require.Len(t, series.Rates, 1440)
				assert.Equal(t, UsageRatePoint{start + 60, 1, 120}, series.Rates[1])
				assert.Equal(t, UsageRatePoint{start + 120, 1, 120}, series.Rates[2])
				series, err = ReadUsageEventRates(ctx, LogFilter{StartTimestamp: start, EndTimestamp: start + 86400})
				require.NoError(t, err)
				assert.EqualValues(t, 120, series.BucketSeconds)
				require.Len(t, series.Rates, 721)
				assert.Equal(t, UsageRatePoint{start, 0.5, 60}, series.Rates[0])
				assert.Equal(t, UsageRatePoint{start + 120, 0.5, 60}, series.Rates[1])
				assert.Equal(t, UsageRatePoint{start + 240, 0, 0}, series.Rates[2])
				assert.Equal(t, UsageRatePoint{start + 86400, 60, 7200}, series.Rates[720])
			})

			t.Run("unknown_required_facts_fail_closed_but_cache_metadata_is_not_required", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				input := usageEventTestInput(1)
				input.OccurredAt, input.Eligibility = start, 0
				input.KnownMask &^= UsageEventKnownCacheReadTokens | UsageEventKnownCacheWriteTokens | UsageEventKnownUsageSemantic
				input.CacheReadTokens, input.CacheWriteTokens, input.UsageSemantic = 0, 0, UsageSemanticUnknown
				_, err := PrepareUsageEvent(ctx, input, UsageEventSourceReady)
				require.NoError(t, err)
				filter := LogFilter{StartTimestamp: start, EndTimestamp: start}
				series, err := ReadUsageEventRates(ctx, filter)
				require.NoError(t, err)
				assert.Equal(t, UsageRateSeries{BucketSeconds: 60, Rates: []UsageRatePoint{{start, 60, 7200}}}, series)
				clearUsageEventTestRows(t, db)
				input.KnownMask &^= UsageEventKnownModelName
				input.ModelName = ""
				_, err = PrepareUsageEvent(ctx, input, UsageEventSourceReady)
				require.NoError(t, err)
				filter.ModelName = "selected-model"
				_, err = ReadUsageEventRates(ctx, filter)
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady, "unknown attribution cannot be silently filtered out")
				filter.UserId = owner + 1
				series, err = ReadUsageEventRates(ctx, filter)
				require.NoError(t, err, "a different known owner excludes the unknown model")
				assert.Equal(t, UsageRateSeries{BucketSeconds: 60, Rates: []UsageRatePoint{{start, 0, 0}}}, series)
				clearUsageEventTestRows(t, db)
				input.KnownMask &^= UsageEventKnownPromptTokens
				input.PromptTokens = 0
				_, err = PrepareUsageEvent(ctx, input, UsageEventSourceReady)
				require.NoError(t, err)
				_, err = ReadUsageEventRates(ctx, LogFilter{StartTimestamp: start, EndTimestamp: start})
				assert.ErrorIs(t, err, ErrUsageStatisticsNotReady, "unknown prompt tokens are not zero TPM")
			})

			t.Run("invalid_intervals_scopes_and_overflow_return_no_partial_series", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				for _, filter := range []LogFilter{
					{}, {StartTimestamp: start}, {EndTimestamp: start},
					{StartTimestamp: -1, EndTimestamp: start}, {StartTimestamp: start, EndTimestamp: start - 1},
				} {
					series, err := ReadUsageEventRates(ctx, filter)
					require.ErrorIs(t, err, ErrUsageEventInvalid)
					assert.Equal(t, UsageRateSeries{}, series)
				}
				_, err := ReadUsageEventRates(ctx, LogFilter{StartTimestamp: start, EndTimestamp: start, UserScope: LogUserScopeSelf})
				assert.ErrorIs(t, err, errInvalidLogUserScope)
				input := usageEventTestInput(1)
				input.OccurredAt, input.Eligibility = start, 0
				input.PromptTokens, input.CompletionTokens = math.MaxInt64, 1
				_, err = PrepareUsageEvent(ctx, input, UsageEventSourceReady)
				require.NoError(t, err)
				series, err := ReadUsageEventRates(ctx, LogFilter{StartTimestamp: start, EndTimestamp: start})
				require.ErrorIs(t, err, ErrUsageEventOverflow)
				assert.Equal(t, UsageRateSeries{}, series)
				input.Identity = usageEventTestInput(2).Identity
				input.PromptTokens, input.CompletionTokens = 1, 0
				_, err = PrepareUsageEvent(ctx, input, UsageEventSourceReady)
				require.NoError(t, err)
				series, err = ReadUsageEventRates(ctx, LogFilter{StartTimestamp: start, EndTimestamp: start})
				require.Error(t, err, "SQL SUM overflow or an out-of-range aggregate scan must fail")
				assert.Equal(t, UsageRateSeries{}, series)
				clearUsageEventTestRows(t, db)
				series, err = ReadUsageEventRates(ctx, LogFilter{StartTimestamp: math.MaxInt64 - 149, EndTimestamp: math.MaxInt64})
				require.NoError(t, err)
				assert.Equal(t, UsageRateSeries{BucketSeconds: 60, Rates: []UsageRatePoint{{math.MaxInt64 - 149, 0, 0}, {math.MaxInt64 - 89, 0, 0}, {math.MaxInt64 - 29, 0, 0}}}, series)
				series, err = ReadUsageEventRates(ctx, LogFilter{StartTimestamp: 1, EndTimestamp: math.MaxInt64})
				require.NoError(t, err)
				require.NotEmpty(t, series.Rates)
				assert.LessOrEqual(t, len(series.Rates), 1440, "a huge explicit interval never allocates lifetime minute bins")
				assert.Zero(t, series.BucketSeconds%60)
			})
		})
	}
}

func TestUsageLegacyQuotaDataBaselineIsBoundedAndStable(t *testing.T) {
	db := openUsageEventTestDatabase(t, "sqlite")
	tables := []any{&UsageEventBackfillTuple{}, &UsageEventBackfill{}, &UsageStatisticsCoverage{}, &UsageStatisticsLineage{}, &QuotaData{}}
	require.NoError(t, db.AutoMigrate(tables...))
	require.NoError(t, db.Migrator().DropTable(&UsageEventBackfillTuple{}, &UsageEventBackfill{}, &UsageStatisticsCoverage{}, &UsageStatisticsLineage{}))
	require.NoError(t, MigrateUsageEventBackfill(db))
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	require.NoError(t, db.Create(&[]QuotaData{
		{Id: 11, UserID: 1, Username: "alice", ModelName: "m1", CreatedAt: 1000, Quota: 4, Count: 1},
		{Id: 12, UserID: 2, Username: "bob", ModelName: "m2", CreatedAt: 2000, Quota: 8, Count: 1},
	}).Error)
	baseline, err := InspectUsageLegacyQuotaData(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 2, baseline.Rows)
	assert.EqualValues(t, 12, baseline.MaxID)
	assert.Len(t, baseline.Digest, usageEventDigestLength)

	// A changed row invalidates the captured evidence before activation.
	require.NoError(t, db.Model(&QuotaData{}).Where("id = ?", 12).Update("quota", 9).Error)
	lineage := UsageReadLineage{
		IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: baseline.MaxID, LegacyBaselineDigest: baseline.Digest,
		FenceDigest: strings.Repeat("f", usageEventDigestLength), LegacySourceNamespace: strings.Repeat("1", 32),
		LegacyCollectionEpoch: strings.Repeat("2", 32), LiveSourceNamespace: UsageLiveSourceNamespace(),
		LiveCollectionEpoch: UsageLiveCollectionEpoch(), DashboardEligibility: UsageEventProjectHours,
	}
	assert.ErrorIs(t, ActivateUsageStatisticsLineage(t.Context(), lineage, baseline), ErrUsageStatisticsNotReady)
}

func TestRetainedUsageLogVerificationDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openUsageEventTestDatabase(t, dialect)
			require.NoError(t, db.AutoMigrate(&QuotaData{}))
			prepareUsageBackfillFixture(t, db)
			sourceDSN := ""
			if dialect == "mysql" {
				sourceDSN = os.Getenv("TEST_MYSQL_DSN")
			} else if dialect == "postgres" {
				sourceDSN = os.Getenv("TEST_POSTGRES_DSN")
			}
			logs := withOpenTestLogDatabase(t, dialect, sourceDSN)
			oldCache, oldPending := CacheQuotaData, pendingUsageLegacyReports
			t.Cleanup(func() { CacheQuotaData, pendingUsageLegacyReports = oldCache, oldPending })
			clearTransitionTestHistory(t, db, logs)
			t.Cleanup(func() { clearTransitionTestHistory(t, db, logs) })
			var seeded []Log
			for i := range 100 {
				seeded = append(seeded, Log{UserId: logFilterTestUser, ChannelId: channelUsageTestChannel,
					CreatedAt: int64(1000 + i), Type: LogTypeConsume, ModelName: "retained-model", Quota: 2,
					PromptTokens: 3, CompletionTokens: 1, Content: "private-content-not-for-progress",
					Other: `{"cache_tokens":0,"cache_write_tokens":0,"usage_semantic":"openai"}`})
			}
			require.NoError(t, logs.Create(&seeded).Error)
			input := usageEventTestInput(500)
			input.Identity, input.CollectionEpoch = UsageEventIdentity{}, ""
			input.OccurredAt, input.UserID, input.ChannelID = 1100, logFilterTestUser, channelUsageTestChannel
			input.ModelName, input.PromptTokens, input.CompletionTokens, input.QuotaMagnitude = "retained-model", 3, 1, 2
			input.CacheReadTokens, input.CacheWriteTokens, input.ReportedInputTokens = 1, 0, 3
			report, err := NewUsageSourceReport(t.Context(), UsageEventSourceRelay, UsageEventKindRefund, input)
			require.NoError(t, err)
			require.NoError(t, PrepareUsageSourceReport(t.Context(), report))
			require.NoError(t, ConfirmUsageSourceReport(t.Context(), report, UsageEventSourceReady, ""))
			refund := Log{UserId: int(input.UserID), TokenId: int(input.TokenID), ChannelId: int(input.ChannelID),
				Type: LogTypeRefund, ModelName: input.ModelName, Group: input.GroupName,
				PromptTokens: int(input.PromptTokens), CompletionTokens: int(input.CompletionTokens), Quota: int(input.QuotaMagnitude)}
			bound, err := bindUsageSourceReport(&refund, NewLogOther(), report)
			require.NoError(t, err)
			refund.Other = bound.JSONString()
			require.NoError(t, logs.Create(&refund).Error)
			require.NoError(t, logs.Create(&Log{UserId: logFilterTestUser, ChannelId: channelUsageTestChannel, CreatedAt: 900, Type: LogTypeError}).Error)
			target := int64(1100)
			missing, err := VerifyRetainedUsageLogs(t.Context(), &target, nil)
			require.NoError(t, err)
			assert.EqualValues(t, 100, missing.Total, "the cutoff excludes the refund exactly at its second")
			assert.Zero(t, missing.Checked, "missing lineage cannot fabricate attempted proofs")
			assert.Equal(t, missing.Total, missing.Blocked)
			assert.False(t, missing.ActivationInstalled)
			assert.False(t, missing.SnapshotVerified)
			assert.Equal(t, UsageStatisticsVerificationLineageNotInstalled, missing.ReasonCode)
			var lineageRows int64
			require.NoError(t, db.Model(&UsageStatisticsLineage{}).Count(&lineageRows).Error)
			assert.Zero(t, lineageRows, "verification cannot install the missing lineage")

			baseline, err := InspectUsageLegacyQuotaData(t.Context())
			require.NoError(t, err)
			lineage := transitionTestLineage(baseline)
			importTransitionTestLogs(t, logs, lineage, 1000, 1100)
			require.NoError(t, ActivateUsageStatisticsLineage(t.Context(), lineage, baseline))
			beforeProjections := readUsageEventProjections(t, db)
			var beforeEvents []UsageEvent
			require.NoError(t, db.Order("id").Find(&beforeEvents).Error)
			var beforeLogs []Log
			require.NoError(t, logs.Order("id").Find(&beforeLogs).Error)
			var writes int
			observeWrite := func(tx *gorm.DB) { writes++ }
			const callback = "retained-usage-verification:observe-writes"
			for _, connection := range []*gorm.DB{db, logs} {
				require.NoError(t, connection.Callback().Create().Before("gorm:create").Register(callback, observeWrite))
				require.NoError(t, connection.Callback().Update().Before("gorm:update").Register(callback, observeWrite))
				require.NoError(t, connection.Callback().Delete().Before("gorm:delete").Register(callback, observeWrite))
			}
			var states []UsageStatisticsVerificationState
			result, err := VerifyRetainedUsageLogs(t.Context(), nil, func(state UsageStatisticsVerificationState) error {
				states = append(states, state)
				return nil
			})
			for _, connection := range []*gorm.DB{db, logs} {
				require.NoError(t, connection.Callback().Create().Remove(callback))
				require.NoError(t, connection.Callback().Update().Remove(callback))
				require.NoError(t, connection.Callback().Delete().Remove(callback))
			}
			require.NoError(t, err)
			assert.Zero(t, writes, "verification must not Prepare, Confirm, Apply, import, activate or delete")
			assert.EqualValues(t, 101, result.Total)
			assert.Equal(t, result.Total, result.Checked)
			assert.Equal(t, result.Total, result.Verified)
			assert.Zero(t, result.Blocked)
			assert.True(t, result.ScanComplete)
			assert.True(t, result.SnapshotVerified)
			assert.False(t, result.SourceChanged)
			assert.True(t, result.CleanupSupported)
			assert.True(t, result.ActivationInstalled)
			assert.Equal(t, "relational", result.SourceKind)
			assert.Equal(t, UsageCoverageUnknown, result.FullHistoryCoverage)
			assert.Equal(t, UsageStatisticsVerificationVerified, result.ReasonCode)
			assert.Equal(t, 100, result.Progress)
			require.NotNil(t, result.MinTimestamp)
			require.NotNil(t, result.MaxTimestamp)
			assert.EqualValues(t, 1000, *result.MinTimestamp)
			assert.EqualValues(t, 1100, *result.MaxTimestamp)
			require.Len(t, states, 3, "101 rows require two bounded proof pages after the initial observation")
			assert.EqualValues(t, 100, states[1].Checked)
			assert.EqualValues(t, 101, states[2].Checked)
			encoded, err := common.Marshal(result)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), "private-content")
			assert.NotContains(t, string(encoded), "high_watermark")
			assert.NotContains(t, string(encoded), "event_key")
			var afterEvents []UsageEvent
			require.NoError(t, db.Order("id").Find(&afterEvents).Error)
			assert.Equal(t, beforeEvents, afterEvents)
			assert.Equal(t, beforeProjections, readUsageEventProjections(t, db))
			var afterLogs []Log
			require.NoError(t, logs.Order("id").Find(&afterLogs).Error)
			assert.Equal(t, beforeLogs, afterLogs)
			cutoffResult, err := VerifyRetainedUsageLogs(t.Context(), &target, nil)
			require.NoError(t, err)
			assert.True(t, cutoffResult.SnapshotVerified)
			assert.EqualValues(t, 100, cutoffResult.Verified)
			emptyTarget := int64(1)
			empty, err := VerifyRetainedUsageLogs(t.Context(), &emptyTarget, nil)
			require.NoError(t, err)
			assert.True(t, empty.SnapshotVerified)
			assert.True(t, empty.ScanComplete)
			assert.Zero(t, empty.Total)
			assert.Nil(t, empty.MinTimestamp)
			assert.Nil(t, empty.MaxTimestamp)

			lateRow := Log{UserId: logFilterTestUser, ChannelId: channelUsageTestChannel, CreatedAt: 1000,
				Type: LogTypeConsume, ModelName: "late-row", Quota: 1}
			var lateInserted bool
			changed, err := VerifyRetainedUsageLogs(t.Context(), nil, func(state UsageStatisticsVerificationState) error {
				if state.Checked == 0 || lateInserted {
					return nil
				}
				lateInserted = true
				return logs.Create(&lateRow).Error
			})
			require.NoError(t, err)
			assert.True(t, lateInserted)
			assert.True(t, changed.SourceChanged)
			assert.True(t, changed.ScanComplete, "only the starting set was scanned")
			assert.False(t, changed.SnapshotVerified)
			assert.EqualValues(t, 101, changed.Total)
			assert.EqualValues(t, 101, changed.Verified, "every starting row passed but the verdict is invalidated by the late row")
			assert.Equal(t, UsageStatisticsVerificationSourceChanged, changed.ReasonCode)
			require.NoError(t, logs.Where("id = ?", lateRow.Id).Delete(&Log{}).Error)

			// A missing fact, unapplied fact and changed source payload each
			// block only their own row, without altering other statistics.
			firstKey, err := CanonicalUsageEventKey(UsageEventIdentity{SourceNamespace: lineage.LegacySourceNamespace,
				SourceKind: UsageEventSourceLegacyRelational, SourceRowID: int64(seeded[0].Id)})
			require.NoError(t, err)
			require.NoError(t, db.Where("event_key = ?", firstKey).Delete(&UsageEvent{}).Error)
			secondKey, err := CanonicalUsageEventKey(UsageEventIdentity{SourceNamespace: lineage.LegacySourceNamespace,
				SourceKind: UsageEventSourceLegacyRelational, SourceRowID: int64(seeded[1].Id)})
			require.NoError(t, err)
			require.NoError(t, db.Model(&UsageEvent{}).Where("event_key = ?", secondKey).Update("applied_version", 0).Error)
			require.NoError(t, logs.Model(&Log{}).Where("id = ?", seeded[2].Id).Update("quota", 9).Error)
			mixed, err := VerifyRetainedUsageLogs(t.Context(), nil, nil)
			require.NoError(t, err)
			assert.EqualValues(t, 101, mixed.Checked)
			assert.EqualValues(t, 98, mixed.Verified)
			assert.EqualValues(t, 3, mixed.Blocked)
			assert.True(t, mixed.ScanComplete)
			assert.False(t, mixed.SnapshotVerified)
			assert.Equal(t, UsageStatisticsVerificationRowProofBlocked, mixed.ReasonCode)

			cancelledCtx, cancel := context.WithCancel(t.Context())
			cancelled, err := VerifyRetainedUsageLogs(cancelledCtx, nil, func(state UsageStatisticsVerificationState) error {
				if state.Checked > 0 {
					cancel()
				}
				return nil
			})
			cancel()
			require.ErrorIs(t, err, context.Canceled)
			assert.False(t, cancelled.SnapshotVerified)
			assert.False(t, cancelled.ScanComplete)
			assert.Equal(t, UsageStatisticsVerificationCancelled, cancelled.ReasonCode)

			const queryCallback = "retained-usage-verification:query-failure"
			rejectExtent := func(tx *gorm.DB) { tx.AddError(errors.New("fixture: source unavailable")) }
			require.NoError(t, logs.Callback().Row().Before("gorm:row").Register(queryCallback, rejectExtent))
			failed, err := VerifyRetainedUsageLogs(t.Context(), nil, nil)
			require.NoError(t, logs.Callback().Row().Remove(queryCallback))
			require.Error(t, err)
			assert.False(t, failed.SnapshotVerified)
			assert.False(t, failed.ScanComplete)
			assert.Equal(t, UsageStatisticsVerificationQueryFailed, failed.ReasonCode)

			rejectPage := func(tx *gorm.DB) {
				if tx.Statement.Table == "logs" {
					tx.AddError(errors.New("fixture: source page unavailable"))
				}
			}
			require.NoError(t, logs.Callback().Query().Before("gorm:query").Register(queryCallback, rejectPage))
			failed, err = VerifyRetainedUsageLogs(t.Context(), nil, nil)
			require.NoError(t, logs.Callback().Query().Remove(queryCallback))
			require.Error(t, err)
			assert.EqualValues(t, 101, failed.Total)
			assert.Zero(t, failed.Checked)
			assert.False(t, failed.SnapshotVerified)
			assert.Equal(t, UsageStatisticsVerificationQueryFailed, failed.ReasonCode)

			var extentReads int
			require.NoError(t, logs.Callback().Row().Before("gorm:row").Register(queryCallback, func(tx *gorm.DB) {
				extentReads++
				if extentReads > 1 {
					tx.AddError(errors.New("fixture: final extent unavailable"))
				}
			}))
			failed, err = VerifyRetainedUsageLogs(t.Context(), nil, nil)
			require.NoError(t, logs.Callback().Row().Remove(queryCallback))
			require.Error(t, err)
			assert.EqualValues(t, 101, failed.Checked)
			assert.False(t, failed.SnapshotVerified)
			assert.Equal(t, UsageStatisticsVerificationQueryFailed, failed.ReasonCode)

			stateFailure := errors.New("fixture: progress unavailable")
			failed, err = VerifyRetainedUsageLogs(t.Context(), nil, func(UsageStatisticsVerificationState) error { return stateFailure })
			require.ErrorIs(t, err, stateFailure)
			assert.False(t, failed.SnapshotVerified)
			assert.Zero(t, failed.Checked)
			assert.Equal(t, UsageStatisticsVerificationStateUpdateFailed, failed.ReasonCode)

			// The row verifier joins not-ready with its SQL error. Such a
			// failure must remain an error, not merely an unproved row.
			rejectFact := func(tx *gorm.DB) {
				if tx.Statement.Table == "usage_events" {
					tx.AddError(errors.New("fixture: numeric store unavailable"))
				}
			}
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(queryCallback, rejectFact))
			failed, err = VerifyRetainedUsageLogs(t.Context(), nil, nil)
			require.NoError(t, db.Callback().Query().Remove(queryCallback))
			require.Error(t, err)
			assert.False(t, failed.SnapshotVerified)
			assert.Equal(t, UsageStatisticsVerificationQueryFailed, failed.ReasonCode)

			var lineageReads int
			rejectLaterLineage := func(tx *gorm.DB) {
				if tx.Statement.Table == "usage_statistics_lineages" {
					lineageReads++
					if lineageReads > 1 {
						tx.AddError(errors.New("fixture: lineage store unavailable during proof"))
					}
				}
			}
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(queryCallback, rejectLaterLineage))
			failed, err = VerifyRetainedUsageLogs(t.Context(), nil, nil)
			require.NoError(t, db.Callback().Query().Remove(queryCallback))
			require.Error(t, err, "a prerequisite read failure collapsed by the row proof still fails the verification")
			assert.False(t, failed.SnapshotVerified)
			assert.Equal(t, UsageStatisticsVerificationQueryFailed, failed.ReasonCode)
		})
	}
}

func TestRetainedUsageLogVerificationClickHouseMetadata(t *testing.T) {
	dsn := os.Getenv("TEST_CLICKHOUSE_DSN")
	if dsn == "" {
		t.Skip("set TEST_CLICKHOUSE_DSN to run this database")
	}
	primary := openUsageEventTestDatabase(t, "sqlite")
	prepareUsageBackfillFixture(t, primary)
	source := withOpenTestLogDatabase(t, "clickhouse", dsn)
	require.NoError(t, source.Exec("ALTER TABLE logs DELETE WHERE user_id = ? SETTINGS mutations_sync = 1", logFilterTestUser).Error)
	t.Cleanup(func() {
		require.NoError(t, source.Exec("ALTER TABLE logs DELETE WHERE user_id = ? SETTINGS mutations_sync = 1", logFilterTestUser).Error)
	})
	rows := []Log{
		{UserId: logFilterTestUser, ChannelId: channelUsageTestChannel, CreatedAt: 1000, Type: LogTypeConsume, Quota: 1},
		{UserId: logFilterTestUser, ChannelId: channelUsageTestChannel, CreatedAt: 1002, Type: LogTypeRefund, Quota: 2},
		{UserId: logFilterTestUser, ChannelId: channelUsageTestChannel, CreatedAt: 1001, Type: LogTypeError},
	}
	require.NoError(t, source.Create(&rows).Error)
	target := int64(1003)
	var expected int64
	require.NoError(t, source.Model(&Log{}).Where("created_at < ? AND type IN ?", target, []int{LogTypeConsume, LogTypeRefund}).Count(&expected).Error)
	result, err := VerifyRetainedUsageLogs(t.Context(), &target, nil)
	require.NoError(t, err)
	assert.Equal(t, "clickhouse", result.SourceKind)
	assert.Equal(t, expected, result.Total)
	assert.Equal(t, expected, result.Blocked)
	assert.Zero(t, result.Checked)
	assert.False(t, result.CleanupSupported)
	assert.False(t, result.ScanComplete)
	assert.False(t, result.SnapshotVerified)
	assert.Equal(t, UsageStatisticsVerificationClickHouseUnsupported, result.ReasonCode)
	require.NotNil(t, result.MinTimestamp)
	require.NotNil(t, result.MaxTimestamp)
	assert.LessOrEqual(t, *result.MinTimestamp, int64(1000))
	assert.GreaterOrEqual(t, *result.MaxTimestamp, int64(1002))
}

func TestDeleteOldLogBatchRequiresExactLinkedEventPayload(t *testing.T) {
	for _, semantic := range []struct {
		label string
		value UsageSemantic
	}{
		{"openai", UsageSemanticOpenAI},
		{"anthropic", UsageSemanticAnthropic},
		{"provider-specific", UsageSemanticOtherExplicit},
	} {
		t.Run(semantic.label, func(t *testing.T) {
			db := openUsageEventTestDatabase(t, "sqlite")
			previousLogDB, previousType := LOG_DB, common.LogDatabaseType()
			LOG_DB = db
			common.SetLogDatabaseType(common.DatabaseTypeSQLite)
			initCol()
			t.Cleanup(func() {
				LOG_DB = previousLogDB
				common.SetLogDatabaseType(previousType)
				initCol()
			})
			require.NoError(t, MigrateUsageStatistics(db))
			require.NoError(t, db.AutoMigrate(&Log{}, &QuotaData{}))
			prepareUsageBackfillFixture(t, db)
			input := usageEventTestInput(77)
			input.Identity, input.CollectionEpoch = UsageEventIdentity{}, ""
			input.UsageSemantic = semantic.value
			report, err := NewUsageSourceReport(t.Context(), UsageEventSourceRelay, UsageEventKindConsume, input)
			require.NoError(t, err)
			input = report.Input
			require.NoError(t, PrepareUsageSourceReport(t.Context(), report))
			require.NoError(t, ConfirmUsageSourceReport(t.Context(), report, UsageEventSourceReady, ""))
			baseline, err := InspectUsageLegacyQuotaData(t.Context())
			require.NoError(t, err)
			lineage := transitionTestLineage(baseline)
			importTransitionTestLogs(t, db, lineage, input.OccurredAt, input.OccurredAt)
			require.NoError(t, ActivateUsageStatisticsLineage(t.Context(), lineage, baseline))
			var before UsageHour
			require.NoError(t, db.Take(&before).Error)

			conflictingLabel := "openai"
			if semantic.value == UsageSemanticOpenAI {
				conflictingLabel = "anthropic"
			}
			for _, tc := range []struct {
				name       string
				cacheRead  any
				cacheWrite any
				label      any
				omit       bool
				retain     bool
			}{
				{"matching_label", input.CacheReadTokens, input.CacheWriteTokens, semantic.label, false, semantic.value == UsageSemanticOtherExplicit},
				{"cache_read_conflict", input.CacheReadTokens + 1, input.CacheWriteTokens, semantic.label, false, true},
				{"cache_write_conflict", input.CacheReadTokens, input.CacheWriteTokens + 1, semantic.label, false, true},
				{"semantic_conflict", input.CacheReadTokens, input.CacheWriteTokens, conflictingLabel, false, true},
				{"semantic_numeric_enum_is_not_a_label", input.CacheReadTokens, input.CacheWriteTokens, input.UsageSemantic, false, true},
				{"optional_duplicates_absent", nil, nil, nil, true, false},
				{"optional_duplicates_null", nil, nil, nil, false, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					log := &Log{
						UserId: int(input.UserID), Username: input.Username, CreatedAt: input.OccurredAt, Type: LogTypeConsume,
						TokenName: input.TokenName, ModelName: input.ModelName, PromptTokens: int(input.PromptTokens),
						CompletionTokens: int(input.CompletionTokens), Quota: int(input.QuotaMagnitude), ChannelId: int(input.ChannelID),
						TokenId: int(input.TokenID), Group: input.GroupName, RequestId: input.RequestID, UpstreamRequestId: input.UpstreamRequestID,
					}
					other := NewLogOther()
					if !tc.omit {
						other.SetPublic("cache_tokens", tc.cacheRead)
						other.SetPublic("cache_write_tokens", tc.cacheWrite)
						other.SetPublic("usage_semantic", tc.label)
					}
					other.SetAdmin("node_name", input.WriterNode)
					other.SetAdmin("submit_node_name", input.ExportNode)
					bound, err := bindUsageSourceReport(log, other, report)
					require.NoError(t, err)
					log.Other = bound.JSONString()
					require.NoError(t, db.Create(log).Error)
					target := input.OccurredAt + 1
					verification, err := VerifyRetainedUsageLogs(t.Context(), &target, nil)
					require.NoError(t, err)
					assert.EqualValues(t, 1, verification.Checked)
					assert.Equal(t, !tc.retain, verification.SnapshotVerified)
					if tc.name == "optional_duplicates_absent" && semantic.value == UsageSemanticOpenAI {
						require.NoError(t, db.Model(&Log{}).Where("id = ?", log.Id).Update("quota", input.QuotaMagnitude+1).Error)
						deleted, err := DeleteOldLogBatch(t.Context(), target, 10)
						require.NoError(t, err, "a blocked row is skipped, not a whole-batch error")
						assert.Zero(t, deleted, "cleanup must recheck even a just-verified row after it changes")
						require.NoError(t, db.Model(&Log{}).Where("id = ?", log.Id).Update("quota", input.QuotaMagnitude).Error)
					}
					deleted, err := DeleteOldLogBatch(t.Context(), input.OccurredAt+1, 10)
					if tc.retain {
						require.NoError(t, err, "an unprovable row is skipped instead of failing the batch")
						assert.Zero(t, deleted)
						var count int64
						require.NoError(t, db.Model(&Log{}).Where("id = ?", log.Id).Count(&count).Error)
						assert.EqualValues(t, 1, count, "unproven display metadata must retain the source row")
						// Removing optional display copies does not remove the
						// mandatory exact typed facts emitted by the binding.
						bound, err = bindUsageSourceReport(log, NewLogOther(), report)
						require.NoError(t, err)
						require.NoError(t, db.Model(&Log{}).Where("id = ?", log.Id).Update("other", bound.JSONString()).Error)
						deleted, err = DeleteOldLogBatch(t.Context(), input.OccurredAt+1, 10)
					}
					require.NoError(t, err)
					assert.EqualValues(t, 1, deleted)
				})
			}
			var eventsAfter int64
			require.NoError(t, db.Model(&UsageEvent{}).Count(&eventsAfter).Error)
			assert.EqualValues(t, 1, eventsAfter)
			var after UsageHour
			require.NoError(t, db.Take(&after).Error)
			assert.Equal(t, before, after, "deleting optional sink rows must not mutate durable usage")
		})
	}
}
