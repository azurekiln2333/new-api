package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/msgscan"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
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
			require.Equal(t, true, listed["success"], "%v", listed)
			assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])
			listed = callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query+"&username=alice")[0]
			require.Equal(t, true, listed["success"], "%v", listed)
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
					require.Equal(t, true, listed["success"], "%v", listed)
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

			t.Run("retained_lists_and_exports_empty_after_deletion", func(t *testing.T) {
				statsQuery := query + "&include_rates=true"
				beforeAll := callLogHandler(t, GetLogsStat, 3, common.RoleAdminUser, statsQuery)[0]
				beforeSelf := callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, statsQuery)[0]
				require.Equal(t, true, beforeAll["success"])
				require.Equal(t, true, beforeSelf["success"])
				assert.EqualValues(t, 30, beforeAll["data"].(map[string]any)["quota"])
				assert.EqualValues(t, 10, beforeSelf["data"].(map[string]any)["quota"])
				if tc.kind == "clickhouse" {
					require.NoError(t, model.LOG_DB.Exec("ALTER TABLE logs DELETE WHERE user_id IN (1, 2) SETTINGS mutations_sync = 1").Error)
				} else {
					require.NoError(t, model.LOG_DB.Where("user_id IN ?", []int{1, 2}).Delete(&model.Log{}).Error)
				}
				var retained int64
				require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id IN ?", []int{1, 2}).Count(&retained).Error)
				assert.Zero(t, retained, "the fixture's physical diagnostic rows were removed")
				for _, endpoint := range []struct {
					name    string
					handler gin.HandlerFunc
					userID  int
					role    int
				}{
					{"admin list", GetAllLogs, 3, common.RoleAdminUser},
					{"self list", GetUserLogs, 1, common.RoleCommonUser},
				} {
					response := callLogHandler(t, endpoint.handler, endpoint.userID, endpoint.role, query)[0]
					require.Equal(t, true, response["success"], endpoint.name)
					data := response["data"].(map[string]any)
					assert.EqualValues(t, 0, data["total"], endpoint.name)
					assert.Empty(t, data["items"], endpoint.name)
				}
				for _, endpoint := range []struct {
					name    string
					handler gin.HandlerFunc
					userID  int
					role    int
				}{
					{"admin export", ExportAllLogs, 3, common.RoleAdminUser},
					{"self export", ExportUserLogs, 1, common.RoleCommonUser},
				} {
					response := callLogHandler(t, endpoint.handler, endpoint.userID, endpoint.role, query)
					require.Len(t, response, 1, endpoint.name)
					assert.Equal(t, true, response[0]["success"], endpoint.name)
					assert.EqualValues(t, 0, response[0]["data"].(map[string]any)["count"], endpoint.name)
				}
				afterAll := callLogHandler(t, GetLogsStat, 3, common.RoleAdminUser, statsQuery)[0]
				afterSelf := callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, statsQuery)[0]
				require.Equal(t, true, afterAll["success"])
				require.Equal(t, true, afterSelf["success"])
				assert.Equal(t, beforeAll["data"], afterAll["data"], "admin durable totals and historical rates survive source deletion")
				assert.Equal(t, beforeSelf["data"], afterSelf["data"], "self durable totals and historical rates survive source deletion")
			})
		})
	}
}

// adminAuditStep renders one administrator request-plugin step as the relay
// stores it under other.admin_info.request_plugins.
func adminAuditStep(fields map[string]any) string {
	t := map[string]any{"instance": "inst-1", "name": "Prohibited words", "plugin": "request-filter", "stage": "ingress", "action": "continue"}
	for k, v := range fields {
		t[k] = v
	}
	encoded, err := common.Marshal(t)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func auditStepList(steps ...string) string {
	return `{"admin_info":{"request_plugins":[` + strings.Join(steps, ",") + `]}}`
}

// TestAuditFilterPagesAndExportBeyondOneScanRowVerifies that a filtered list,
// its total and its export read one ordered result row by row: more than one
// scan buffer of matching rows (plus a later non-matching row whose SQL
// precheck passes) yields unique ids, the exact total and the same exported
// set, both cut to the requested page.
func TestAuditFilterPagesAndExportBeyondOneScanRow(t *testing.T) {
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
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			db, _ := newAuditTestDatabase(t, tc.kind, dsn)
			useLogExportDatabases(t, db, db, tc.typ, tc.typ)
			require.NoError(t, db.AutoMigrate(&model.Log{}, &model.Channel{}))

			// Two scan buffers worth of matching rows, newest first, then two
			// rows that pass the SQL precheck but not the outcome: another
			// plugin's rejection and a rewrite without a hit.
			const matching = 2*200 + 1
			now := time.Now().Unix()
			rows := make([]model.Log, 0, matching+2)
			for i := range matching {
				rows = append(rows, model.Log{UserId: 1, Username: "u", CreatedAt: now - int64(i+1), Type: model.LogTypeConsume, ModelName: "m", RequestId: fmt.Sprintf("bulk-%03d", matching-i), Other: auditStepList(adminAuditStep(map[string]any{"action": "reject", "hit_action": "reject", "rule": "keywords"}))})
			}
			rows = append(rows,
				model.Log{UserId: 1, Username: "u", CreatedAt: now - int64(matching+3), Type: model.LogTypeConsume, ModelName: "m", RequestId: "tail-other-plugin", Other: auditStepList(`{"instance":"i2","plugin":"content-moderation","stage":"ingress","action":"reject","judgment":"confirmed"}`)},
				model.Log{UserId: 1, Username: "u", CreatedAt: now - int64(matching+4), Type: model.LogTypeConsume, ModelName: "m", RequestId: "tail-rewrite", Other: auditStepList(adminAuditStep(map[string]any{"action": "continue", "effects": 1}))},
			)
			require.NoError(t, db.CreateInBatches(&rows, 100).Error)

			want := make([]string, 0, matching)
			for id := matching; id >= 1; id-- {
				want = append(want, fmt.Sprintf("bulk-%03d", id))
			}

			listed := callLogHandler(t, GetAllLogs, 1, common.RoleAdminUser, "audit_filter=word_blocked&p=1&page_size=50")[0]
			require.Equal(t, true, listed["success"], "%v", listed)
			data := listed["data"].(map[string]any)
			assert.EqualValues(t, matching, data["total"], "rows that fail the outcome are not counted")
			items := data["items"].([]any)
			require.Len(t, items, 50)
			page := make([]string, 0, len(items))
			for _, item := range items {
				page = append(page, item.(map[string]any)["request_id"].(string))
			}
			assert.Equal(t, want[:50], page, "the first page is the newest 50 matches")

			exported := callLogHandler(t, ExportAllLogs, 1, common.RoleAdminUser, "audit_filter=word_blocked")
			require.Equal(t, true, exported[len(exported)-1]["success"])
			exportedIds := exportedRequestIds(exported)
			require.Len(t, exportedIds, matching, "every matching id is exported once")
			assert.Equal(t, want, toStrings(exportedIds), "every matching id is exported once, newest first")
			exportedSet := make(map[string]struct{}, len(exportedIds))
			for _, id := range exportedIds {
				exportedSet[id.(string)] = struct{}{}
			}
			assert.Len(t, exportedSet, matching, "no duplicate exported id")
		})
	}
}

func TestAuditFilterSelectsRecordedOutcomes(t *testing.T) {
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
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			db, _ := newAuditTestDatabase(t, tc.kind, dsn)
			useLogExportDatabases(t, db, db, tc.typ, tc.typ)
			require.NoError(t, db.AutoMigrate(&model.Log{}, &model.Channel{}))
			now := time.Now().Unix()

			// One log per stored audit record shape. Every record is under the
			// administrator projection only; the public record never carries
			// review data or matched words.
			rows := []struct {
				owner  int
				id     string
				other  string
				users  bool
				reason string
			}{
				{1, "kw-block", auditStepList(adminAuditStep(map[string]any{"action": "reject", "hit_action": "reject", "rule": "keywords"})), false, "keyword block"},
				{1, "kw-block-plain", auditStepList(adminAuditStep(map[string]any{"action": "reject", "hit_action": "reject"})), false, "keyword block without a findings rule"},
				{1, "kw-observe-plain", auditStepList(adminAuditStep(map[string]any{"action": "continue", "hit_action": "observe"})), false, "observe hit without findings"},
				{1, "legacy-action-reject", auditStepList(`{"instance":"i1","plugin":"request-filter","stage":"ingress","action":"reject"}`), false, "oldest request-filter reject, no hit_action or findings"},
				{1, "legacy-not-json", `not json`, false, "malformed metadata"},
				{1, "legacy-null-admin", `{"admin_info":null}`, false, "null admin info"},
				{1, "kw-legacy", auditStepList(adminAuditStep(map[string]any{"action": "reject", "rule": "keywords"})), false, "legacy request-filter reject without hit_action"},
				{1, "kw-observe", auditStepList(adminAuditStep(map[string]any{"action": "continue", "hit_action": "observe"})), false, "unreviewed keyword hit let through"},
				{1, "review-pass", auditStepList(adminAuditStep(map[string]any{"hit_action": "observe", "judgment": "review_passed", "released": true, "review": map[string]any{"model": "m", "verdict": "allowed", "category": "none"}})), false, "review allowed"},
				{1, "review-legacy-pass", auditStepList(adminAuditStep(map[string]any{"hit_action": "observe", "review": map[string]any{"model": "m", "verdict": "allowed"}})), false, "older row without judgment"},
				{1, "review-violates", auditStepList(adminAuditStep(map[string]any{"action": "reject", "hit_action": "reject", "judgment": "confirmed", "released": false, "review": map[string]any{"model": "m", "verdict": "violates", "category": "abuse"}})), false, "review violates"},
				{1, "review-fail", auditStepList(adminAuditStep(map[string]any{"action": "continue", "hit_action": "observe", "judgment": "review_failed", "released": true, "review": map[string]any{"model": "m", "failure": "timeout"}})), false, "review failure released"},
				{1, "review-invalid", auditStepList(adminAuditStep(map[string]any{"action": "continue", "hit_action": "observe", "judgment": "invalid_verdict", "released": true, "review": map[string]any{"model": "m", "failure": "invalid_verdict"}})), false, "invalid verdict"},
				{1, "redact-only", auditStepList(adminAuditStep(map[string]any{"action": "continue", "effects": 1})), false, "rewrite without a hit"},
				{1, "other-plugin-reject", auditStepList(`{"instance":"i2","plugin":"content-moderation","stage":"ingress","action":"reject","judgment":"confirmed","review":{"model":"m","verdict":"violates"}}`), false, "another plugin's rejection"},
				{1, "mixed-plugin-steps", auditStepList(adminAuditStep(map[string]any{"action": "continue", "effects": 1}) + `,{"instance":"i2","plugin":"content-moderation","stage":"ingress","action":"reject","judgment":"confirmed","review":{"model":"m","verdict":"violates"}}`), false, "request-filter step plus another plugin's confirmed rejection"},
				{1, "review-released-violates", auditStepList(adminAuditStep(map[string]any{"action": "continue", "hit_action": "observe", "judgment": "confirmed", "released": true, "review": map[string]any{"model": "m", "verdict": "violates"}})), false, "confirmed violation released by policy"},
				{1, "reply-stop", auditStepList(adminAuditStep(map[string]any{"stage": "reply", "action": "stop", "hit_action": "reject"})), false, "reply check stopped the answer"},
				{1, "legacy-empty", `{}`, false, "historical log without admin info"},
				{2, "other-user-kw-block", auditStepList(adminAuditStep(map[string]any{"action": "reject", "hit_action": "reject"})), true, "block by another user"},
			}
			for i, row := range rows {
				log := model.Log{UserId: row.owner, Username: "u", CreatedAt: now - int64(100-i), Type: model.LogTypeConsume, ModelName: "m", RequestId: row.id, Other: row.other}
				require.NoError(t, db.Create(&log).Error)
			}
			// Tables are read newest first; compare every expectation in list order
			// (the reverse of insertion order).
			reverse := func(ids []string) []string {
				out := slices.Clone(ids)
				slices.Reverse(out)
				return out
			}

			cases := []struct {
				filter string
				ids    []string
			}{
				{"word_blocked", []string{"kw-block", "kw-block-plain", "legacy-action-reject", "kw-legacy", "review-violates", "reply-stop", "other-user-kw-block"}},
				{"word_observed", []string{"kw-observe-plain", "kw-observe", "review-pass", "review-legacy-pass", "review-fail", "review-invalid", "review-released-violates"}},
				{"review_allowed", []string{"review-pass", "review-legacy-pass"}},
				{"review_rejected", []string{"review-violates", "review-released-violates"}},
				{"review_failed", []string{"review-fail", "review-invalid"}},
			}
			for _, c := range cases {
				t.Run(c.filter, func(t *testing.T) {
					for _, scope := range []struct {
						scope string
						ids   []string
					}{
						{"all", c.ids},
						{"self", slices.DeleteFunc(slices.Clone(c.ids), func(id string) bool { return id == "other-user-kw-block" })},
						{"others", slices.DeleteFunc(slices.Clone(c.ids), func(id string) bool { return id != "other-user-kw-block" })},
					} {
						base := fmt.Sprintf("audit_filter=%s&user_scope=%s", c.filter, scope.scope)
						// Page through the filtered set one row at a time: each page
						// reports the full filtered total of this scope. Beyond the
						// last page items is an empty array, not null.
						paged := make([]string, 0, len(scope.ids))
						for page := 1; page <= len(scope.ids)+1; page++ {
							listed := callLogHandler(t, GetAllLogs, 1, common.RoleAdminUser, fmt.Sprintf("%s&p=%d&page_size=1", base, page))[0]
							require.Equal(t, true, listed["success"], "%v", listed)
							data := listed["data"].(map[string]any)
							assert.EqualValues(t, len(scope.ids), data["total"], "total counts the whole filtered set, not the page")
							items, ok := data["items"].([]any)
							require.True(t, ok, "items must be an array on every page")
							for _, item := range items {
								paged = append(paged, item.(map[string]any)["request_id"].(string))
							}
						}
						assert.Equal(t, reverse(scope.ids), paged, "scope %s", scope.scope)

						// Exported lines are the log objects and end with the result
						exported := callLogHandler(t, ExportAllLogs, 1, common.RoleAdminUser, base)
						require.Equal(t, true, exported[len(exported)-1]["success"])
						assert.Equal(t, reverse(scope.ids), toStrings(exportedRequestIds(exported)), "export uses the same filter and scope")

						// A common user who supplies the parameter stays on the self
						// log projection: no administrator record, no filter effect.
						commonUser := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, "audit_filter="+c.filter)[0]
						require.Equal(t, true, commonUser["success"])
						for _, item := range commonUser["data"].(map[string]any)["items"].([]any) {
							assert.NotContains(t, item.(map[string]any)["other"], "admin_info")
						}
					}
					// The statistics facts do not carry the audit record.
					stat := callLogHandler(t, GetLogsStat, 1, common.RoleAdminUser, "audit_filter="+c.filter)[0]
					assert.Equal(t, false, stat["success"])
					assert.Equal(t, "The audit filter is not available for log statistics", stat["message_key"])
				})
			}

			// Existing filters combine with the audit filter.
			combined := callLogHandler(t, GetAllLogs, 1, common.RoleAdminUser, "audit_filter=word_blocked&user_scope=all&username=u&model_name=m&match_mode=exact&request_id=kw-block&page_size=50")[0]
			require.Equal(t, true, combined["success"])
			assert.EqualValues(t, 1, combined["data"].(map[string]any)["total"])
			assert.Equal(t, []any{"kw-block"}, collectRequestIds(combined["data"].(map[string]any)["items"].([]any)))
		})
	}
}

func toStrings(values []any) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, value.(string))
	}
	return out
}

func collectRequestIds(items []any) []any {
	ids := make([]any, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.(map[string]any)["request_id"])
	}
	return ids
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
		queries := []string{
			"user_scope=", "user_scope", "user_scope=invalid", "user_scope=ALL",
			"user_scope=%20self", "user_scope=all&user_scope=self",
			"user_scope=%zz", "user_scope=all;ignored=true",
		}
		if route.path != "/api/log/stat" {
			queries = append(queries, "audit_filter=invalid", "audit_filter="+url.QueryEscape(" word_blocked"),
				"audit_filter=word_blocked&audit_filter=review_allowed", "audit_filter=WORD_BLOCKED")
		}
		for _, query := range queries {
			_ = url.QueryEscape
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

func TestLogStatisticsObservedDurableFactsDatabaseMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, engine := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
	} {
		t.Run(engine.kind, func(t *testing.T) {
			dsn := os.Getenv(engine.env)
			if engine.env != "" && dsn == "" {
				t.Skip(engine.env + " is not configured")
			}
			for _, installation := range []string{"fresh", "upgraded"} {
				t.Run(installation, func(t *testing.T) {
					db, _ := newAuditTestDatabase(t, engine.kind, dsn)
					logs, _ := newAuditTestDatabase(t, "sqlite", "")
					useLogExportDatabases(t, db, logs, engine.typ, common.DatabaseTypeSQLite)
					require.NoError(t, db.AutoMigrate(&model.QuotaData{}))
					require.NoError(t, logs.AutoMigrate(&model.Log{}))
					if installation == "upgraded" {
						require.NoError(t, db.Create(&model.QuotaData{UserID: 1, Username: "legacy-owner", ModelName: "legacy-model", CreatedAt: 1001, Count: 9, Quota: 999, TokenUsed: 9999}).Error)
						require.NoError(t, logs.Create(&model.Log{UserId: 1, Username: "legacy-owner", Type: model.LogTypeConsume, CreatedAt: 1001, Quota: 999, PromptTokens: 9999}).Error)
					}
					testutil.MigrateUsageStatisticsForTestDatabase(t, db)
					now := time.Now().Unix()
					start := now - 59
					query := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", start, now)
					known := model.UsageEventKnownUserID | model.UsageEventKnownUsername | model.UsageEventKnownModelName |
						model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens | model.UsageEventKnownQuota |
						model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens | model.UsageEventKnownUsageSemantic |
						model.UsageEventKnownRequestID
					for i, input := range []model.UsageEventInput{
						{KnownMask: known, OccurredAt: now - 30, UserID: 1, Username: "user-1", ModelName: "observed-model", RequestID: "observed", PromptTokens: 100, CompletionTokens: 20, QuotaMagnitude: 11, CacheReadTokens: 30, CacheWriteTokens: 5, UsageSemantic: model.UsageSemanticAnthropic},
						{KnownMask: known, OccurredAt: now - 30, UserID: 2, Username: "user-2", ModelName: "observed-model", RequestID: "observed", PromptTokens: 50, CompletionTokens: 10, QuotaMagnitude: 13, CacheReadTokens: 5, CacheWriteTokens: 2, UsageSemantic: model.UsageSemanticOpenAI},
					} {
						report, err := model.NewUsageSourceReport(t.Context(), model.UsageEventSourceRelay, model.UsageEventKindConsume, input)
						require.NoError(t, err)
						require.NoError(t, model.PrepareUsageSourceReport(t.Context(), report))
						require.NoError(t, model.ConfirmUsageEvent(t.Context(), report.Receipt, model.UsageEventOutcome{State: model.UsageEventSourceReady, EvidenceRef: "observed-api-fixture"}))
						if i == 0 {
							require.NoError(t, model.ApplyUsageEvent(t.Context(), report.Receipt))
						}
					}
					// A missing diagnostic connection must not hide either applied or
					// ready-unapplied facts, and reads must never activate/import history.
					model.LOG_DB = nil
					for _, route := range []struct {
						name                         string
						handler                      gin.HandlerFunc
						role                         int
						filter                       string
						quota, rpm, tpm, read, input int
					}{
						{"admin_all", GetLogsStat, common.RoleAdminUser, "&user_scope=all", 24, 2, 180, 35, 185},
						{"admin_self", GetLogsStat, common.RoleAdminUser, "&user_scope=self&user_id=2&scope_user_id=2", 11, 1, 120, 30, 135},
						{"admin_others", GetLogsStat, common.RoleAdminUser, "&user_scope=others", 13, 1, 60, 5, 50},
						{"self", GetLogsSelfStat, common.RoleCommonUser, "&user_scope=others&user_id=2&scope_user_id=2&username=user-2", 11, 1, 120, 30, 135},
						{"empty", GetLogsStat, common.RoleAdminUser, "&request_id=not-observed&match_mode=exact", 0, 0, 0, 0, 0},
					} {
						t.Run(route.name, func(t *testing.T) {
							for _, includeRates := range []bool{false, true} {
								response := callLogHandler(t, route.handler, 1, route.role, query+route.filter+fmt.Sprintf("&include_rates=%t", includeRates))[0]
								require.Equal(t, true, response["success"])
								data := response["data"].(map[string]any)
								assert.EqualValues(t, route.quota, data["quota"])
								assert.EqualValues(t, route.rpm, data["rpm"])
								assert.EqualValues(t, route.tpm, data["tpm"])
								assert.EqualValues(t, route.read, data["cache_read_tokens"])
								assert.EqualValues(t, route.input, data["input_tokens"])
								assertUsageFactCoverageMap(t, response["coverage"].(map[string]any), start, now)
								if includeRates {
									assert.EqualValues(t, 60, data["bucket_seconds"])
									assert.Equal(t, []any{map[string]any{"timestamp": float64(start), "rpm": float64(route.rpm), "tpm": float64(route.tpm)}}, data["rates"])
								} else {
									assert.NotContains(t, data, "rates")
								}
							}
						})
					}

					cacheUnknown, err := model.NewUsageSourceReport(t.Context(), model.UsageEventSourceRelay, model.UsageEventKindConsume, model.UsageEventInput{
						KnownMask:  known &^ (model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens | model.UsageEventKnownUsageSemantic),
						OccurredAt: now - 30, UserID: 1, Username: "user-1", ModelName: "observed-model", RequestID: "observed",
						PromptTokens: 10, CompletionTokens: 5, QuotaMagnitude: 17,
					})
					require.NoError(t, err)
					require.NoError(t, model.PrepareUsageSourceReport(t.Context(), cacheUnknown))
					require.NoError(t, model.ConfirmUsageEvent(t.Context(), cacheUnknown.Receipt, model.UsageEventOutcome{State: model.UsageEventSourceReady, EvidenceRef: "observed-api-fixture"}))
					for _, applied := range []bool{false, true} {
						if applied {
							require.NoError(t, model.ApplyUsageEvent(t.Context(), cacheUnknown.Receipt))
						}
						for _, route := range []struct {
							handler         gin.HandlerFunc
							role            int
							quota, rpm, tpm int
						}{
							{GetLogsStat, common.RoleAdminUser, 41, 3, 195},
							{GetLogsSelfStat, common.RoleCommonUser, 28, 2, 135},
						} {
							response := callLogHandler(t, route.handler, 1, route.role, query+"&include_rates=true")[0]
							require.Equal(t, true, response["success"], "unknown cache metadata alone must not hide known usage or rates")
							data := response["data"].(map[string]any)
							assert.EqualValues(t, route.quota, data["quota"])
							assert.EqualValues(t, route.rpm, data["rpm"])
							assert.EqualValues(t, route.tpm, data["tpm"])
							for _, field := range []string{"cache_read_tokens", "input_tokens"} {
								assert.Contains(t, data, field)
								assert.Nil(t, data[field], "unavailable cache measures are null, not invented zero")
							}
							assert.EqualValues(t, 60, data["bucket_seconds"])
							assert.Equal(t, []any{map[string]any{"timestamp": float64(start), "rpm": float64(route.rpm), "tpm": float64(route.tpm)}}, data["rates"])
							assertUsageFactCoverageMap(t, response["coverage"].(map[string]any), start, now)
						}
					}
					unaffected := callLogHandler(t, GetLogsStat, 1, common.RoleAdminUser, query+"&user_scope=others")[0]
					require.Equal(t, true, unaffected["success"])
					assert.EqualValues(t, 5, unaffected["data"].(map[string]any)["cache_read_tokens"])
					assert.EqualValues(t, 50, unaffected["data"].(map[string]any)["input_tokens"])

					for _, missing := range []struct {
						name string
						bit  model.UsageEventKnownMask
					}{
						{"quota", model.UsageEventKnownQuota},
						{"prompt", model.UsageEventKnownPromptTokens},
						{"completion", model.UsageEventKnownCompletionTokens},
						{"owner", model.UsageEventKnownUserID},
					} {
						t.Run("unknown_"+missing.name, func(t *testing.T) {
							input := cacheUnknown.Input
							input.EventKey, input.Identity.OccurrenceUID = "", common.GetUUID()
							input.Eligibility, input.KnownMask = 0, input.KnownMask&^missing.bit
							switch missing.bit {
							case model.UsageEventKnownQuota:
								input.QuotaMagnitude = 0
							case model.UsageEventKnownPromptTokens:
								input.PromptTokens = 0
							case model.UsageEventKnownCompletionTokens:
								input.CompletionTokens = 0
							case model.UsageEventKnownUserID:
								input.UserID = 0
							}
							receipt, err := model.PrepareUsageEvent(t.Context(), input, model.UsageEventSourceReady)
							require.NoError(t, err)
							for _, handler := range []gin.HandlerFunc{GetLogsStat, GetLogsSelfStat} {
								response := callLogHandler(t, handler, 1, common.RoleAdminUser, query+"&user_scope=self&include_rates=true")[0]
								assert.Equal(t, false, response["success"])
								assert.Equal(t, model.ErrUsageStatisticsNotReady.Error(), response["message"])
								assert.NotContains(t, response, "data")
							}
							require.NoError(t, db.Where("event_key = ?", receipt.EventKey).Delete(&model.UsageEvent{}).Error)
						})
					}
					installed, err := model.UsageReadLineageInstalled(t.Context())
					require.NoError(t, err)
					assert.False(t, installed, "statistics reads never activate historical lineage")
					var facts int64
					require.NoError(t, db.Model(&model.UsageEvent{}).Count(&facts).Error)
					assert.EqualValues(t, 3, facts, "reads do not import retained logs or fabricate facts")
					connection, err := db.DB()
					require.NoError(t, err)
					require.NoError(t, connection.Close())
					for _, handler := range []gin.HandlerFunc{GetLogsStat, GetLogsSelfStat} {
						response := callLogHandler(t, handler, 1, common.RoleAdminUser, query+"&include_rates=true")[0]
						assert.Equal(t, false, response["success"], "a primary database failure cannot become successful empty statistics")
						assert.NotEmpty(t, response["message"])
						assert.NotContains(t, response, "data")
					}
				})
			}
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
	router.GET("/api/log/request-id/:request_id", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), GetLogRequestByID)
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
	requestIDPath := "/api/log/request-id/" + snapshot.RequestID
	requestIDResponse := accessTokenRequest(router, http.MethodGet, requestIDPath, adminJWT, "", "")
	require.Equal(t, http.StatusOK, requestIDResponse.Code)
	assert.Contains(t, requestIDResponse.Body.String(), snapshot.Ref)
	exactIDMismatch := accessTokenRequest(router, http.MethodGet, "/api/log/request-id/"+strings.ToUpper(snapshot.RequestID), adminJWT, "", "")
	assert.Equal(t, http.StatusNotFound, exactIDMismatch.Code, "request id matching remains exact under case-insensitive collations")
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

func TestLogRequestSessionRoutesAuthorizationAndRaw(t *testing.T) {
	gin.SetMode(gin.TestMode)
	admin, _ := setupAccessTokenAudit(t)
	// This fixture uses SQLite :memory: for both stores. Separate pooled
	// connections each get a distinct database, so the asynchronous raw writer
	// can otherwise see a different schema from the request that queued it.
	sqlDB, err := model.LOG_DB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	user := model.User{Username: "session-read-user", Password: "placeholder", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "session-read-user"}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.MigrateLogRequestDetails())
	_, adminJWT := createAccessTokenTestSession(t, admin.Id, "session-read-admin")
	_, userJWT := createAccessTokenTestSession(t, user.Id, "session-read-user")
	logPAT, _ := createScopedAccessToken(t, admin.Id, time.Now().Add(time.Hour).Unix(), "log:read")
	noLogPAT, _ := createScopedAccessToken(t, admin.Id, time.Now().Add(time.Hour).Unix(), "usage:read")

	body := []byte(`{"messages":[{"role":"user","content":"private raw prompt"}]}`)
	scan, err := msgscan.ScanMessages(body)
	require.NoError(t, err)
	segments := make([]common.RequestContentSegment, 0, len(scan.Segments))
	for _, segment := range scan.Segments {
		segments = append(segments, common.RequestContentSegment{
			Index: segment.Index, Start: segment.Start, End: segment.End, Role: segment.Role,
			RawSHA256: hex.EncodeToString(segment.RawSHA256[:]), CanonSHA256: hex.EncodeToString(segment.CanonSHA256[:]), Canonical: segment.Canonical,
		})
	}
	digest := sha256.Sum256(body)
	snapshot := &common.RequestContentSnapshot{
		Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: user.Id, TokenID: 0,
		CreatedAt: common.GetTimestamp(), Status: common.RequestContentStatusRecorded,
		Payload: common.RawMessage(body), CapturedBytes: len(body),
		Raw: &common.RequestContentRaw{
			Ref: "", RequestID: "", UserID: user.Id, TokenID: 0, CreatedAt: common.GetTimestamp(),
			TotalBytes: int64(len(body)), SHA256: hex.EncodeToString(digest[:]), Container: scan.Container,
			Kind: uint8(scan.ContainerKind), Segments: segments, ExplicitSessionKey: "controller-session",
			Source: &common.RequestContentRawSource{Size: int64(len(body)), Reader: io.NopCloser(strings.NewReader(string(body)))},
		},
	}
	snapshot.Raw.Ref, snapshot.Raw.RequestID = snapshot.Ref, snapshot.RequestID
	requestCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	requestCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	common.RestoreRequestContent(requestCtx, snapshot)
	finishContentWrites := model.TrackRequestContentWrites(requestCtx)
	require.NoError(t, model.WithLogRequestDetail(requestCtx.Request.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
		if detailErr != nil {
			return detailErr
		}
		other := model.NewLogOther()
		other.SetAdmin("request_content", common.RequestContentMetadata{Ref: snapshot.Ref, Status: snapshot.Status})
		return logDB.Create(&model.Log{UserId: user.Id, TokenId: 0, Username: user.Username, RequestId: snapshot.RequestID,
			CreatedAt: snapshot.CreatedAt, Type: model.LogTypeConsume, Other: other.JSONString()}).Error
	}))
	finishContentWrites()
	require.Eventually(t, func() bool {
		detail, err := model.GetLogRequestDetail(t.Context(), snapshot.Ref)
		return err == nil && detail.StorageVersion == 2
	}, 10*time.Second, 20*time.Millisecond, "raw writer should finish before endpoint assertions")

	router := gin.New()
	router.GET("/api/log/request/:ref/raw", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), GetLogRequestRaw)
	router.GET("/api/log/request-id/:request_id", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), GetLogRequestByID)
	router.GET("/api/log/session/:session_id", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), GetLogRequestSession)
	router.GET("/api/log/session/:session_id/turn/:turn", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), GetLogRequestSessionTurn)
	// Session IDs are store-generated and are not the caller's explicit key.
	storedDetail, err := model.GetLogRequestDetail(t.Context(), snapshot.Ref)
	require.NoError(t, err)
	require.NotEmpty(t, storedDetail.SessionID)
	base := "/api/log/session/" + storedDetail.SessionID
	rawPath := "/api/log/request/" + snapshot.Ref + "/raw"
	requestIDPath := "/api/log/request-id/" + snapshot.RequestID
	turnPath := base + "/turn/1"

	for _, tc := range []struct {
		name, credential string
		status           int
	}{
		{"anonymous", "", http.StatusUnauthorized},
		{"ordinary user", userJWT, http.StatusForbidden},
		{"PAT without log scope", noLogPAT, http.StatusForbidden},
		{"scoped admin PAT", logPAT, http.StatusOK},
		{"admin session", adminJWT, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := accessTokenRequest(router, http.MethodGet, rawPath, tc.credential, "", "")
			require.Equal(t, tc.status, resp.Code)
			assert.Contains(t, resp.Header().Get("Cache-Control"), "no-store")
			if tc.status == http.StatusOK {
				assert.Equal(t, body, resp.Body.Bytes(), "raw route returns the exact request bytes")
				assert.Equal(t, hex.EncodeToString(digest[:]), resp.Header().Get("X-Content-SHA256"))
			}
		})
	}
	requestIDResponse := accessTokenRequest(router, http.MethodGet, requestIDPath, adminJWT, "", "")
	require.Equal(t, http.StatusOK, requestIDResponse.Code)
	assert.Contains(t, requestIDResponse.Header().Get("Cache-Control"), "no-store")
	assert.Contains(t, requestIDResponse.Body.String(), snapshot.Ref)

	for _, path := range []string{base + "?direction=forward&context=8", turnPath} {
		resp := accessTokenRequest(router, http.MethodGet, path, adminJWT, "", "")
		require.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Header().Get("Cache-Control"), "no-store")
		assert.NotContains(t, resp.Body.String(), "private raw prompt", "session endpoints expose metadata only")
		assert.Contains(t, resp.Body.String(), snapshot.Ref)
	}
	for _, path := range []string{
		rawPath + "?user_id=" + fmt.Sprint(user.Id),
		rawPath + "?scope_user_id=" + fmt.Sprint(user.Id),
		rawPath + "?user_id=",
		rawPath + "?token_id=",
		requestIDPath + "?user_id=" + fmt.Sprint(user.Id),
		requestIDPath + "?scope_user_id=",
		base + "?token_id=0",
		base + "?scope_user_id=" + fmt.Sprint(user.Id),
	} {
		resp := accessTokenRequest(router, http.MethodGet, path, adminJWT, "", "")
		assert.Equal(t, http.StatusNotFound, resp.Code, "caller-supplied scope is rejected")
	}
	for _, query := range []string{"?user_scope=self", "?user_scope=others"} {
		resp := accessTokenRequest(router, http.MethodGet, base+query, adminJWT, "", "")
		if query == "?user_scope=self" {
			assert.Equal(t, http.StatusNotFound, resp.Code, "self scope does not expose another user's session")
		} else {
			assert.Equal(t, http.StatusOK, resp.Code, "authorized others scope uses the session's stored owner")
		}
	}
	for _, path := range []string{rawPath, requestIDPath, base, turnPath} {
		resp := accessTokenRequest(router, http.MethodGet, path, noLogPAT, "", "")
		assert.Equal(t, http.StatusForbidden, resp.Code)
	}
	require.NoError(t, authz.SetUserPermissions(admin.Id, authz.PermissionsMap{authz.ResourceLog: {authz.ActionRead: false}}))
	t.Cleanup(func() { require.NoError(t, authz.ClearUserPermissions(admin.Id)) })
	for _, path := range []string{rawPath, requestIDPath, base, turnPath} {
		resp := accessTokenRequest(router, http.MethodGet, path, adminJWT, "", "")
		assert.Equal(t, http.StatusForbidden, resp.Code, "each route enforces LogRead after authentication")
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
