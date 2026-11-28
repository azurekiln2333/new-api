package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// callLogHandler runs a log handler as the given user and returns the JSON
// lines of the response.
func callLogHandler(t *testing.T, handler gin.HandlerFunc, userId int, role int, query string) []map[string]any {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log?"+query, nil)
	ctx.Set("id", userId)
	ctx.Set("role", role)
	handler(ctx)
	var lines []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(recorder.Body.String()), "\n") {
		var value map[string]any
		require.NoError(t, common.UnmarshalJsonStr(line, &value))
		lines = append(lines, value)
	}
	return lines
}

func exportedRequestIds(lines []map[string]any) []any {
	ids := make([]any, 0, len(lines))
	for _, line := range lines[:len(lines)-1] {
		ids = append(ids, line["request_id"])
	}
	return ids
}

// seedExportLogs stores logs of two users: three in the last hour and one
// from 400 days ago.
func seedExportLogs(t *testing.T, mainDB *gorm.DB, logDB *gorm.DB, now int64) {
	t.Helper()
	require.NoError(t, mainDB.Create(&model.Channel{Id: 9, Name: "primary"}).Error)
	logs := []model.Log{
		{UserId: 1, Username: "alice", CreatedAt: now - 3600, Type: model.LogTypeConsume, ModelName: "gpt-a", ChannelId: 9, Quota: 10, RequestId: "a-1", Other: `{"admin_info":{"use_channel":["9"]}}`},
		{UserId: 2, Username: "bob", CreatedAt: now - 1800, Type: model.LogTypeConsume, ModelName: "gpt-b", ChannelId: 9, Quota: 20, RequestId: "b-1"},
		{UserId: 1, Username: "alice", CreatedAt: now - 60, Type: model.LogTypeError, ModelName: "gpt-a", RequestId: "a-2"},
		{UserId: 1, Username: "alice", CreatedAt: now - 400*24*3600, Type: model.LogTypeConsume, ModelName: "gpt-a", RequestId: "a-old"},
	}
	for i := range logs {
		require.NoError(t, logDB.Create(&logs[i]).Error)
	}
}

func useLogExportDatabases(t *testing.T, mainDB *gorm.DB, logDB *gorm.DB, mainType common.DatabaseType, logType common.DatabaseType) {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis, previousMemory := common.RedisEnabled, common.MemoryCacheEnabled
	model.DB, model.LOG_DB = mainDB, logDB
	common.SetDatabaseTypes(mainType, logType)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.RedisEnabled, common.MemoryCacheEnabled = previousRedis, previousMemory
	})
}

func TestLogExportDatabaseMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
		{"clickhouse", "AUDIT_CLICKHOUSE_DSN", common.DatabaseTypeClickHouse},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			db, isolatedDSN := newAuditTestDatabase(t, tc.kind, dsn)
			mainDB, mainType := db, tc.typ
			if tc.kind == "clickhouse" {
				mainDB, _ = newAuditTestDatabase(t, "sqlite", "")
				mainType = common.DatabaseTypeSQLite
			}
			useLogExportDatabases(t, mainDB, db, mainType, tc.typ)
			testutil.MigrateUsageStatisticsForTestDatabase(t, mainDB)
			require.NoError(t, mainDB.AutoMigrate(&model.Channel{}, &model.QuotaData{}))
			if tc.kind == "clickhouse" {
				t.Setenv("LOG_SQL_DSN", isolatedDSN)
				require.NoError(t, model.InitLogDB())
			} else {
				require.NoError(t, db.AutoMigrate(&model.Log{}))
			}
			versionSQL := "SELECT version()"
			if tc.kind == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, model.LOG_DB.Raw(versionSQL).Scan(&version).Error)
			t.Logf("log database: %s %s", tc.kind, version)
			now := time.Now().Unix()
			activateUsageStatisticsForEmptyRetainedSource(t, model.LOG_DB, now-2*24*3600, now+3600)
			seedUsageStatControllerFact(t, now-3600, 1, 10)
			seedUsageStatControllerFact(t, now-1800, 2, 20)
			seedExportLogs(t, mainDB, model.LOG_DB, now)
			query := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*24*3600, now+3600)

			listed := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, query)[0]
			require.Equal(t, true, listed["success"])
			assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])
			listed = callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query+"&username=alice")[0]
			require.Equal(t, true, listed["success"])
			assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])

			own := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, query)
			require.Len(t, own, 3)
			assert.Equal(t, []any{"a-2", "a-1"}, exportedRequestIds(own))
			assert.Equal(t, map[string]any{"success": true, "message": "", "data": map[string]any{"count": float64(2)}}, own[2])
			assert.Equal(t, float64(1), own[0]["id"], "user exports carry list positions, not row ids")
			assert.Empty(t, own[1]["channel_name"])
			assert.NotContains(t, own[1]["other"], "admin_info")

			all := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, query+"&model_name=gpt-%25&match_mode=exact")
			require.Len(t, all, 4)
			assert.Equal(t, []any{"a-2", "b-1", "a-1"}, exportedRequestIds(all))
			assert.Equal(t, "primary", all[2]["channel_name"])
			assert.Contains(t, all[2]["other"], "admin_info")
			assert.Equal(t, true, all[3]["success"])

			for _, scopeCase := range []struct {
				name  string
				query string
				ids   []any
				quota int
			}{
				{"omitted", "", []any{"a-2", "b-1", "a-1"}, 30},
				{"all", "&user_scope=all", []any{"a-2", "b-1", "a-1"}, 30},
				{"self", "&user_scope=self", []any{"a-2", "a-1"}, 10},
				{"others", "&user_scope=others", []any{"b-1"}, 20},
			} {
				t.Run("admin scope "+scopeCase.name, func(t *testing.T) {
					// Forged identity parameters must not replace the authenticated id.
					scopedQuery := query + scopeCase.query + "&user_id=2&scope_user_id=2"
					listed := callLogHandler(t, GetAllLogs, 1, common.RoleAdminUser, scopedQuery+"&page_size=1")[0]
					require.Equal(t, true, listed["success"])
					assert.EqualValues(t, len(scopeCase.ids), listed["data"].(map[string]any)["total"])
					page := callLogHandler(t, GetAllLogs, 1, common.RoleAdminUser, scopedQuery)[0]
					items := page["data"].(map[string]any)["items"].([]any)
					ids := make([]any, 0, len(items))
					for _, item := range items {
						row := item.(map[string]any)
						ids = append(ids, row["request_id"])
						if row["request_id"] == "a-1" {
							assert.Equal(t, "primary", row["channel_name"])
							assert.Contains(t, row["other"], "admin_info")
						}
					}
					assert.Equal(t, scopeCase.ids, ids)
					stat := callLogHandler(t, GetLogsStat, 1, common.RoleAdminUser, scopedQuery)[0]
					require.Equal(t, true, stat["success"])
					assert.EqualValues(t, scopeCase.quota, stat["data"].(map[string]any)["quota"])
					exported := callLogHandler(t, ExportAllLogs, 1, common.RoleAdminUser, scopedQuery)
					assert.Equal(t, scopeCase.ids, exportedRequestIds(exported))
					assert.EqualValues(t, len(scopeCase.ids), exported[len(exported)-1]["data"].(map[string]any)["count"])
					for _, row := range exported[:len(exported)-1] {
						if row["request_id"] == "a-1" {
							assert.Equal(t, "primary", row["channel_name"])
							assert.Contains(t, row["other"], "admin_info")
						}
					}
				})
			}
			for _, injected := range []string{"all", "others", "", "invalid"} {
				selfQuery := query + "&user_scope=" + injected + "&user_id=2&scope_user_id=2&username=bob"
				self := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, selfQuery)[0]
				require.Equal(t, true, self["success"])
				assert.EqualValues(t, 2, self["data"].(map[string]any)["total"])
				stat := callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, selfQuery)[0]
				require.Equal(t, true, stat["success"])
				assert.EqualValues(t, 10, stat["data"].(map[string]any)["quota"])
				own := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, selfQuery)
				assert.Equal(t, []any{"a-2", "a-1"}, exportedRequestIds(own))
				assert.NotContains(t, own[1]["other"], "admin_info")
			}

			// The default match mode keeps rows containing the value, and LIKE
			// wildcards typed into the value stay literal text.
			fuzzy := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, query+"&model_name=b")
			require.Len(t, fuzzy, 2)
			assert.Equal(t, []any{"b-1"}, exportedRequestIds(fuzzy))
			literal := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, query+"&model_name=%25")
			require.Len(t, literal, 1)
			assert.Equal(t, true, literal[0]["success"])
			assert.EqualValues(t, 0, literal[0]["data"].(map[string]any)["count"])
		})
	}
}

func TestAdminLogScopeRejectsExplicitInvalidValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range []struct {
		path    string
		handler gin.HandlerFunc
	}{
		{"/api/log", GetAllLogs},
		{"/api/log/stat", GetLogsStat},
		{"/api/log/export", ExportAllLogs},
	} {
		for _, query := range []string{
			"user_scope=", "user_scope", "user_scope=invalid", "user_scope=ALL",
			"user_scope=%20self", "user_scope=all&user_scope=self",
			"user_scope=%zz", "user_scope=all;ignored=true",
		} {
			t.Run(route.path+"?"+query, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, route.path+"?"+query, nil)
				ctx.Set("id", 1)
				ctx.Set("role", common.RoleAdminUser)
				route.handler(ctx)
				assert.Equal(t, http.StatusBadRequest, recorder.Code)
				var body map[string]any
				require.NoError(t, common.UnmarshalJsonStr(recorder.Body.String(), &body))
				assert.Equal(t, false, body["success"])
				assert.Equal(t, "Invalid parameters", body["message_key"])
			})
		}
	}
}

func TestLogExportRules(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.QuotaData{}))
	testutil.MigrateUsageStatisticsForTestDatabase(t, db)
	now := time.Now().Unix()
	seedExportLogs(t, db, db, now)
	logSetting := operation_setting.GetLogSetting()
	previousSetting := *logSetting
	t.Cleanup(func() { *logSetting = previousSetting })
	recent := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*24*3600, now)
	tooLong := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-366*24*3600, now)

	t.Run("time range", func(t *testing.T) {
		rejected := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, tooLong)
		require.Len(t, rejected, 1)
		assert.Equal(t, false, rejected[0]["success"])
		assert.Equal(t, "The time range cannot exceed {{days}} days", rejected[0]["message_key"])
		assert.Equal(t, map[string]any{"days": float64(365)}, rejected[0]["message_params"])

		assert.Equal(t, false, callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, tooLong)[0]["success"])
		assert.Equal(t, false, callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, tooLong)[0]["success"])
		assert.Equal(t, true, callLogHandler(t, GetUserLogs, 3, common.RoleAdminUser, tooLong)[0]["success"], "administrators search their own logs without a limit")

		// The dashboard follows the same range instead of its old one-month limit.
		fortyDays := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-40*24*3600, now)
		for _, handler := range []gin.HandlerFunc{GetUserQuotaDates, GetUserFlowQuotaDates} {
			assert.Equal(t, "The time range cannot exceed {{days}} days", callLogHandler(t, handler, 1, common.RoleCommonUser, tooLong)[0]["message_key"])
			assert.Equal(t, true, callLogHandler(t, handler, 1, common.RoleCommonUser, fortyDays)[0]["success"])
		}

		// Without a start, a user's search reaches back the whole range.
		listed := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, "")[0]
		assert.Equal(t, true, listed["success"])
		assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])

		logSetting.MaxRangeDays = 400
		assert.Equal(t, true, callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, tooLong)[0]["success"])
		logSetting.MaxRangeDays = previousSetting.MaxRangeDays
	})

	t.Run("user export switch", func(t *testing.T) {
		logSetting.UserExportEnabled = false
		t.Cleanup(func() { logSetting.UserExportEnabled = previousSetting.UserExportEnabled })
		disabled := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent)
		require.Len(t, disabled, 1)
		assert.Equal(t, "Log export is disabled", disabled[0]["message_key"])
		assert.Equal(t, true, callLogHandler(t, ExportUserLogs, 3, common.RoleAdminUser, recent)[0]["success"], "administrators export their own logs even when users cannot")
	})

	t.Run("one export per user", func(t *testing.T) {
		release, ok, err := service.AcquireLogExportLock(1)
		require.NoError(t, err)
		require.True(t, ok)
		busy := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent)
		require.Len(t, busy, 1)
		assert.Equal(t, "Another log export is running. Try again after it finishes.", busy[0]["message_key"])
		other := callLogHandler(t, ExportUserLogs, 2, common.RoleCommonUser, recent)
		assert.Equal(t, true, other[len(other)-1]["success"], "other users are not blocked")
		release()
		assert.Len(t, callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent), 3)
	})
}

func TestLogStatisticsReturnsCoverageAndHonorsAdminUserScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.QuotaData{}))
	testutil.MigrateUsageStatisticsForTestDatabase(t, db)
	now := time.Now().Unix()
	activateUsageStatisticsForEmptyRetainedSource(t, db, now-60, now)
	seedUsageStatControllerFact(t, now-30, 1, 11)
	seedUsageStatControllerFact(t, now-30, 2, 13)
	query := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-60, now)

	self := callLogHandler(t, GetLogsStat, 1, common.RoleAdminUser, query+"&user_scope=self")[0]
	require.Equal(t, true, self["success"])
	assert.EqualValues(t, 11, self["data"].(map[string]any)["quota"])
	assertUsageFactCoverageMap(t, self["coverage"].(map[string]any), now-60, now)

	others := callLogHandler(t, GetLogsStat, 1, common.RoleAdminUser, query+"&user_scope=others")[0]
	require.Equal(t, true, others["success"])
	assert.EqualValues(t, 13, others["data"].(map[string]any)["quota"])
	assertUsageFactCoverageMap(t, others["coverage"].(map[string]any), now-60, now)

	invalid := callLogHandler(t, GetLogsStat, 1, common.RoleAdminUser, query+"&user_scope=self&user_scope=others")[0]
	assert.Equal(t, false, invalid["success"], "duplicate authenticated scope selectors must fail closed")

	own := callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, query)[0]
	require.Equal(t, true, own["success"])
	assert.EqualValues(t, 11, own["data"].(map[string]any)["quota"])
	assertUsageFactCoverageMap(t, own["coverage"].(map[string]any), now-60, now)
}

func TestLogStatisticsHistoricalRatesAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.QuotaData{}))
	testutil.MigrateUsageStatisticsForTestDatabase(t, db)
	activateUsageStatisticsForEmptyRetainedSource(t, db, 1001, 1061)
	seedUsageStatControllerFact(t, 1001, 1, 11)
	seedUsageStatControllerFact(t, 1061, 2, 13)

	query := "start_timestamp=1001&end_timestamp=1061"
	withoutRates := callLogHandler(t, GetLogsStat, 1, common.RoleAdminUser, query)[0]
	withFalse := callLogHandler(t, GetLogsStat, 1, common.RoleAdminUser, query+"&include_rates=false")[0]
	for _, response := range []map[string]any{withoutRates, withFalse} {
		require.Equal(t, true, response["success"])
		data := response["data"].(map[string]any)
		for _, key := range []string{"quota", "rpm", "tpm", "cache_read_tokens", "input_tokens"} {
			assert.Contains(t, data, key)
		}
		assert.NotContains(t, data, "rates")
		assert.NotContains(t, data, "bucket_seconds")
		assert.EqualValues(t, 0, data["rpm"], "historical facts must not change the recent-60-second card")
		assert.EqualValues(t, 0, data["tpm"], "historical facts must not change the recent-60-second card")
		assertUsageFactCoverageMap(t, response["coverage"].(map[string]any), 1001, 1061)
	}
	withoutData := withoutRates["data"].(map[string]any)
	falseData := withFalse["data"].(map[string]any)
	assert.Equal(t, withoutData["rpm"], falseData["rpm"])
	assert.Equal(t, withoutData["tpm"], falseData["tpm"])

	allRates := []any{
		map[string]any{"timestamp": float64(1001), "rpm": float64(1), "tpm": float64(5)},
		map[string]any{"timestamp": float64(1061), "rpm": float64(60), "tpm": float64(300)},
	}
	userOneRates := []any{
		map[string]any{"timestamp": float64(1001), "rpm": float64(1), "tpm": float64(5)},
		map[string]any{"timestamp": float64(1061), "rpm": float64(0), "tpm": float64(0)},
	}
	userTwoRates := []any{
		map[string]any{"timestamp": float64(1001), "rpm": float64(0), "tpm": float64(0)},
		map[string]any{"timestamp": float64(1061), "rpm": float64(60), "tpm": float64(300)},
	}
	for _, tc := range []struct {
		name     string
		handler  gin.HandlerFunc
		userID   int
		role     int
		query    string
		expected []any
	}{
		{"admin all", GetLogsStat, 1, common.RoleAdminUser, query + "&include_rates=true&user_scope=all", allRates},
		{"admin self", GetLogsStat, 1, common.RoleAdminUser, query + "&include_rates=true&user_scope=self", userOneRates},
		{"admin others", GetLogsStat, 1, common.RoleAdminUser, query + "&include_rates=true&user_scope=others", userTwoRates},
		{"self binds to authenticated user", GetLogsSelfStat, 1, common.RoleCommonUser, query + "&include_rates=true&user_id=2&scope_user_id=2", userOneRates},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := callLogHandler(t, tc.handler, tc.userID, tc.role, tc.query)[0]
			require.Equal(t, true, response["success"])
			data := response["data"].(map[string]any)
			assert.Equal(t, float64(60), data["bucket_seconds"])
			assert.Equal(t, tc.expected, data["rates"])
			assert.EqualValues(t, 0, data["rpm"], "historical facts must not change the recent-60-second card")
			assert.EqualValues(t, 0, data["tpm"], "historical facts must not change the recent-60-second card")
			assertUsageFactCoverageMap(t, response["coverage"].(map[string]any), 1001, 1061)
		})
	}

	maxRange := operation_setting.GetLogSetting().MaxRangeSeconds()
	longQuery := fmt.Sprintf("start_timestamp=1001&end_timestamp=%d&include_rates=true", 1001+maxRange+1)
	ordinarySelf := callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, longQuery)[0]
	require.Equal(t, false, ordinarySelf["success"])
	assert.Equal(t, "The time range cannot exceed {{days}} days", ordinarySelf["message_key"])
	adminSelf := callLogHandler(t, GetLogsSelfStat, 1, common.RoleAdminUser, longQuery)[0]
	require.Equal(t, true, adminSelf["success"], "administrators retain the unrestricted self-stat range")
	assert.Contains(t, adminSelf["data"].(map[string]any), "rates")

	invalidQueries := []string{
		"include_rates=TRUE&start_timestamp=1001&end_timestamp=1061",
		"include_rates=1&start_timestamp=1001&end_timestamp=1061",
		"include_rates=true&include_rates=false&start_timestamp=1001&end_timestamp=1061",
		"include_rates=true&start_timestamp=1001",
		"include_rates=true&end_timestamp=1061",
		"include_rates=true&start_timestamp=1001&start_timestamp=1002&end_timestamp=1061",
		"include_rates=true&start_timestamp=1001&end_timestamp=1061&end_timestamp=1062",
		"include_rates=true&start_timestamp=0&end_timestamp=1061",
		"include_rates=true&start_timestamp=-1&end_timestamp=1061",
		"include_rates=true&start_timestamp=bad&end_timestamp=1061",
		"include_rates=true&start_timestamp=1062&end_timestamp=1061",
	}
	for _, route := range []struct {
		name    string
		path    string
		handler gin.HandlerFunc
		role    int
	}{
		{"admin", "/api/log/stat", GetLogsStat, common.RoleAdminUser},
		{"self", "/api/log/self/stat", GetLogsSelfStat, common.RoleCommonUser},
	} {
		for _, invalidQuery := range invalidQueries {
			t.Run(route.name+"/"+invalidQuery, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, route.path+"?"+invalidQuery, nil)
				ctx.Set("id", 1)
				ctx.Set("role", route.role)
				route.handler(ctx)
				require.Equal(t, http.StatusBadRequest, recorder.Code)
				var response map[string]any
				require.NoError(t, common.UnmarshalJsonStr(recorder.Body.String(), &response))
				assert.Equal(t, false, response["success"])
				assert.Equal(t, "Invalid parameters", response["message_key"])
				assert.NotContains(t, response, "data")
			})
		}
	}
}

func TestLogStatisticsHistoricalRatesRequiresReadyFacts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.QuotaData{}))
	testutil.MigrateUsageStatisticsForTestDatabase(t, db)
	query := "start_timestamp=1001&end_timestamp=1061&include_rates=true"
	for _, route := range []struct {
		name    string
		path    string
		handler gin.HandlerFunc
		role    int
	}{
		{"admin", "/api/log/stat", GetLogsStat, common.RoleAdminUser},
		{"self", "/api/log/self/stat", GetLogsSelfStat, common.RoleCommonUser},
	} {
		t.Run(route.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, route.path+"?"+query, nil)
			ctx.Set("id", 1)
			ctx.Set("role", route.role)
			route.handler(ctx)
			require.Equal(t, http.StatusOK, recorder.Code)
			var response map[string]any
			require.NoError(t, common.UnmarshalJsonStr(recorder.Body.String(), &response))
			assert.Equal(t, false, response["success"])
			assert.Equal(t, model.ErrUsageStatisticsNotReady.Error(), response["message"])
			assert.NotContains(t, response, "data")
		})
	}
}

func seedUsageStatControllerFact(t *testing.T, occurredAt int64, userID, quota int64) {
	t.Helper()
	known := model.UsageEventKnownUserID | model.UsageEventKnownUsername | model.UsageEventKnownModelName |
		model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens | model.UsageEventKnownQuota |
		model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens | model.UsageEventKnownUsageSemantic
	report, err := model.NewUsageSourceReport(context.Background(), model.UsageEventSourceRelay, model.UsageEventKindConsume, model.UsageEventInput{
		KnownMask: known, OccurredAt: occurredAt, UserID: userID, Username: fmt.Sprintf("user-%d", userID),
		ModelName: "coverage-test", PromptTokens: 3, CompletionTokens: 2, QuotaMagnitude: quota,
		UsageSemantic: model.UsageSemanticOpenAI,
	})
	require.NoError(t, err)
	require.NoError(t, model.PrepareUsageSourceReport(context.Background(), report))
	require.NoError(t, model.ConfirmUsageSourceReport(context.Background(), report, model.UsageEventSourceReady, fmt.Sprintf("coverage-test-%d", userID)))
}

func assertUsageFactCoverageMap(t *testing.T, coverage map[string]any, start, end int64) {
	t.Helper()
	assert.Equal(t, false, coverage["complete"])
	assert.Equal(t, string(model.UsageCoveragePartial), coverage["coverage"])
	assert.Equal(t, string(model.UsageCoverageUnknown), coverage["historical_coverage"])
	assert.Equal(t, string(model.UsageCoveragePartial), coverage["live_coverage"])
	assert.EqualValues(t, start, coverage["start_timestamp"])
	assert.EqualValues(t, end, coverage["end_timestamp"])
	assert.Equal(t, false, coverage["legacy_baseline_included"])
}

func TestLogRequestContentAuthorizationAndLinks(t *testing.T) {
	admin, _ := setupAccessTokenAudit(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Token{}))
	require.NoError(t, model.MigrateLogRequestDetails())
	root := model.User{Username: "diagnostics-root", Password: "placeholder", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "diagnostics-root"}
	user := model.User{Username: "diagnostics-user", Password: "placeholder", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "diagnostics-user"}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&user).Error)
	_, adminJWT := createAccessTokenTestSession(t, admin.Id, "diagnostics-admin-session")
	_, rootJWT := createAccessTokenTestSession(t, root.Id, "diagnostics-root-session")
	_, userJWT := createAccessTokenTestSession(t, user.Id, "diagnostics-user-session")
	logPAT, _ := createScopedAccessToken(t, admin.Id, time.Now().Add(time.Hour).Unix(), "log:read")
	unscopedPAT, _ := createScopedAccessToken(t, admin.Id, time.Now().Add(time.Hour).Unix(), "usage:read")
	modelToken := "diagnosticsmodeltoken"
	require.NoError(t, db.Create(&model.Token{UserId: admin.Id, Key: modelToken, Status: common.TokenStatusEnabled,
		UnlimitedQuota: true, ExpiredTime: -1}).Error)

	router := gin.New()
	router.GET("/api/log/request/:ref", middleware.DisableCache(), middleware.AdminAuth(), GetLogRequestContent)
	snapshot := &common.RequestContentSnapshot{
		Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: user.Id, SubmitNodeName: "hk01",
		CreatedAt: common.GetTimestamp(), Status: common.RequestContentStatusRecorded,
		Payload: common.RawMessage(`{"messages":[{"role":"user","content":"private-original-prompt"}]}`),
	}
	snapshot.CapturedBytes = len(snapshot.Payload)
	other := model.NewLogOther()
	other.SetAdmin("node_name", "us01")
	other.SetAdmin("submit_node_name", snapshot.SubmitNodeName)
	other.SetAdmin("request_content", common.RequestContentMetadata{Ref: snapshot.Ref, Status: snapshot.Status})
	linked := model.Log{UserId: snapshot.UserID, RequestId: snapshot.RequestID,
		CreatedAt: snapshot.CreatedAt, Type: model.LogTypeError, Other: other.JSONString()}
	require.NoError(t, model.WithLogRequestDetail(t.Context(), snapshot, func(db *gorm.DB, detailErr error) error {
		if detailErr != nil {
			return detailErr
		}
		return db.Create(&linked).Error
	}))
	path := "/api/log/request/" + snapshot.Ref
	for _, tc := range []struct {
		name, credential string
		status           int
	}{
		{"anonymous", "", http.StatusUnauthorized},
		{"ordinary owner", userJWT, http.StatusForbidden},
		{"model token", "sk-" + modelToken, http.StatusUnauthorized},
		{"PAT missing log scope", unscopedPAT, http.StatusForbidden},
		{"scoped admin PAT", logPAT, http.StatusOK},
		{"admin session", adminJWT, http.StatusOK},
		{"root session", rootJWT, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := accessTokenRequest(router, http.MethodGet, path, tc.credential, "", "")
			require.Equal(t, tc.status, resp.Code)
			assert.Contains(t, resp.Header().Get("Cache-Control"), "no-store")
			if tc.status != http.StatusOK {
				assert.NotContains(t, resp.Body.String(), "private-original-prompt")
				return
			}
			var body struct {
				Success bool `json:"success"`
				Data    struct {
					Ref        string            `json:"ref"`
					SubmitNode string            `json:"submit_node_name"`
					Payload    common.RawMessage `json:"payload"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &body))
			assert.True(t, body.Success)
			assert.Equal(t, snapshot.Ref, body.Data.Ref)
			assert.Equal(t, "hk01", body.Data.SubmitNode)
			assert.JSONEq(t, string(snapshot.Payload), string(body.Data.Payload))
		})
	}

	list, _, err := model.GetUserLogs(user.Id, model.LogFilter{}, 0, 5)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.NotContains(t, list[0].Other, snapshot.Ref)
	assert.NotContains(t, linked.Other, "private-original-prompt")
	require.NoError(t, db.Model(&linked).UpdateColumn("user_id", admin.Id).Error)
	for _, ref := range []string{snapshot.Ref, strings.ToUpper(snapshot.Ref), common.GetUUID()} {
		resp := accessTokenRequest(router, http.MethodGet, "/api/log/request/"+ref, adminJWT, "", "")
		assert.Equal(t, http.StatusNotFound, resp.Code, "no exact live link or valid ref")
		assert.Empty(t, resp.Body.String())
	}
}

func TestAcquireLogExportLock(t *testing.T) {
	for _, useRedis := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%v", useRedis), func(t *testing.T) {
			previousRedis, previousClient := common.RedisEnabled, common.RDB
			common.RedisEnabled = useRedis
			if useRedis {
				server := miniredis.RunT(t)
				common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
				require.NoError(t, common.RDB.Ping(context.Background()).Err())
			}
			t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })

			release, ok, err := service.AcquireLogExportLock(1)
			require.NoError(t, err)
			require.True(t, ok)
			_, ok, err = service.AcquireLogExportLock(1)
			require.NoError(t, err)
			assert.False(t, ok, "a second export of the same user must wait")
			releaseOther, ok, err := service.AcquireLogExportLock(2)
			require.NoError(t, err)
			assert.True(t, ok)
			releaseOther()
			release()
			releaseAgain, ok, err := service.AcquireLogExportLock(1)
			require.NoError(t, err)
			assert.True(t, ok, "a finished export frees the user")
			releaseAgain()
		})
	}
}
