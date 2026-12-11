package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// D9 / C5: the interception projection reads one source only — the
// administrator request-plugin record that log_info_generate already writes at
// admin_info.request_plugins (service/log_info_generate.go:93). It never reads
// or invents public record fields, and it stores nothing itself.
//
// Frozen p1A contract used here: RequestPluginStep carries
// HitAction string `json:"hit_action,omitempty"` set to "reject" or "observe"
// only. An observe hit is Action "continue" with the same Findings, so the
// distinction is the hit action, not a second record type.
//
// Authorization follows the existing administrator projection: an administrator
// sees the matched rule and configured words, exactly as they already see them in
// the usage-log detail; a common user sees no interception at all.

// interceptionLogStore gives each test its own log database, so the projection is
// exercised without depending on rows another test left behind.
func interceptionLogStore(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&Log{}))
	previous := LOG_DB
	LOG_DB = db
	t.Cleanup(func() {
		LOG_DB = previous
		_ = sqlDB.Close()
	})
	return db
}

func c5LogWithSteps(t *testing.T, requestID string, steps any, createdAt int64) Log {
	t.Helper()
	logOther := NewLogOther()
	logOther.MergeAdmin(map[string]any{"request_plugins": steps})
	return Log{
		UserId: 3101, Username: "d9-user", CreatedAt: createdAt, Type: LogTypeConsume,
		ModelName: "gpt-x", RequestId: requestID, Ip: "203.0.113.9", Other: logOther.JSONString(),
	}
}

func createC5Log(t *testing.T, db *gorm.DB, requestID string, steps any, createdAt int64) {
	t.Helper()
	row := c5LogWithSteps(t, requestID, steps, createdAt)
	require.NoError(t, db.Create(&row).Error)
}

func TestInterceptionClassifiesHitsFromAdministratorSteps(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	// Hard block: the instance rejected at ingress.
	createC5Log(t, db, "req-reject", []any{
		map[string]any{"instance": "rp_blocked_words_preset_v1", "name": "Blocked words", "plugin": "request-filter",
			"stage": "ingress", "action": "reject", "hit_action": "reject", "rule_id": "keywords",
			"findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 1}}},
	}, now-300)
	// Observe: the same instance found a hit and let the request through.
	createC5Log(t, db, "req-observe", []any{
		map[string]any{"instance": "rp_blocked_words_preset_v1", "name": "Blocked words", "plugin": "request-filter",
			"stage": "ingress", "action": "continue", "hit_action": "observe", "effects": 0,
			"findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 2}}},
	}, now-200)
	// Continue without any hit: not an interception.
	createC5Log(t, db, "req-clean", []any{
		map[string]any{"instance": "rp_blocked_words_preset_v1", "name": "Blocked words", "plugin": "request-filter",
			"stage": "ingress", "action": "continue"},
	}, now-100)

	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: common.RoleAdminUser, Now: now})
	require.NoError(t, err)
	require.Len(t, page.Items, 2, "only hits are listed; a clean continue is not an interception")

	byRequest := map[string]InterceptionEntry{}
	for _, item := range page.Items {
		byRequest[item.RequestID] = item
	}
	blocked, ok := byRequest["req-reject"]
	require.True(t, ok)
	assert.Equal(t, InterceptionKindKeywordBlocked, blocked.Kind)
	assert.Equal(t, InterceptionOutcomeBlocked, blocked.Outcome)
	assert.Equal(t, "rp_blocked_words_preset_v1", blocked.Instance)

	observed, ok := byRequest["req-observe"]
	require.True(t, ok, "an observe hit is an interception even though the request continued")
	assert.Equal(t, InterceptionKindKeywordObserved, observed.Kind)
	assert.Equal(t, InterceptionOutcomeObserved, observed.Outcome,
		"observed and hard-blocked are distinct outcomes, not one number")
	assert.Equal(t, 2, observed.MatchCount)
	assert.Equal(t, []string{"banned-word"}, observed.Categories)
}

// TestInterceptionAuthorizationFollowsAdministratorProjection pins D9: an
// administrator sees the matched rule and configured words, as they already do in
// the usage-log detail, and a common user sees no interception at all.
func TestInterceptionAuthorizationFollowsAdministratorProjection(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	steps := []any{map[string]any{
		"instance": "rp_blocked_words_preset_v1", "name": "Blocked words", "plugin": "request-filter",
		"stage": "ingress", "action": "continue", "hit_action": "observe", "rule_id": "keywords",
		"findings": []any{map[string]any{"rule": "keywords", "category": "very-private-word", "count": 1}},
	}}
	createC5Log(t, db, "req-secret-category", steps, now-60)

	for _, viewer := range []int{common.RoleAdminUser, common.RoleRootUser} {
		page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: viewer, Now: now})
		require.NoError(t, err)
		require.Len(t, page.Items, 1, "an administrator sees the interception")
		assert.Equal(t, []string{"very-private-word"}, page.Items[0].Categories,
			"the administrator projection already carries the matched category")
		assert.Equal(t, 1, page.Items[0].MatchCount)
	}

	user, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: common.RoleCommonUser, Now: now})
	require.NoError(t, err)
	assert.Empty(t, user.Items, "a common user learns nothing about the filter")
	assert.Empty(t, user.Counts)
	assert.Zero(t, user.Total)
}

// TestInterceptionReadsNoPublicRecordFields pins the single-source rule: the
// public capped RequestPluginRecord is not an input, so a log that only carries
// the public record yields no interception even when it names findings.
func TestInterceptionIgnoresPublicRequestPluginRecord(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	logOther := NewLogOther()
	logOther.SetPublic("request_plugins", []any{map[string]any{
		"plugin": "request-filter", "stage": "ingress", "hit_action": "reject",
		"findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 3}},
	}})
	row := Log{UserId: 3102, Username: "d9-public", CreatedAt: now - 60, Type: LogTypeConsume,
		RequestId: "req-public-only", Other: logOther.JSONString()}
	require.NoError(t, db.Create(&row).Error)

	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: common.RoleAdminUser, Now: now})
	require.NoError(t, err)
	assert.Empty(t, page.Items, "the projection reads administrator steps, never the public record")
}

// TestInterceptionKindsStayDistinct covers the categories this slice can derive
// today. async_flagged and auto_banned need the background review and ban writers
// that C2/C3 own, so they are not asserted here.
func TestInterceptionKindsStayDistinct(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	cases := []struct {
		name     string
		step     map[string]any
		expected string
		outcome  string
	}{
		{"keyword blocked", map[string]any{"plugin": "request-filter", "action": "reject", "hit_action": "reject", "stage": "ingress"}, InterceptionKindKeywordBlocked, InterceptionOutcomeBlocked},
		{"keyword observed", map[string]any{"plugin": "request-filter", "action": "continue", "hit_action": "observe", "stage": "ingress"}, InterceptionKindKeywordObserved, InterceptionOutcomeObserved},
		{"review rejected", map[string]any{"plugin": "content-moderation", "action": "reject", "hit_action": "reject", "stage": "ingress"}, InterceptionKindReviewRejected, InterceptionOutcomeBlocked},
		{"prehash blocked", map[string]any{"plugin": "request-filter", "action": "reject", "hit_action": "reject", "stage": "ingress", "rule_id": "prehash"}, InterceptionKindPrehashBlocked, InterceptionOutcomeBlocked},
		{"review failed", map[string]any{"plugin": "content-moderation", "action": "fail", "stage": "ingress", "error_class": "timeout"}, InterceptionKindReviewError, InterceptionOutcomeError},
	}
	for i, tc := range cases {
		step := map[string]any{"instance": "inst-" + tc.name, "name": tc.name}
		for key, value := range tc.step {
			step[key] = value
		}
		createC5Log(t, db, "req-kind-"+tc.name, []any{step}, now-int64(10*i)-10)
	}
	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: common.RoleAdminUser, Now: now})
	require.NoError(t, err)
	require.Len(t, page.Items, len(cases))
	byRequest := map[string]InterceptionEntry{}
	for _, item := range page.Items {
		byRequest[item.RequestID] = item
	}
	for _, tc := range cases {
		item, ok := byRequest["req-kind-"+tc.name]
		require.True(t, ok, tc.name)
		assert.Equal(t, tc.expected, item.Kind, tc.name)
		assert.Equal(t, tc.outcome, item.Outcome, tc.name)
	}
}

// TestInterceptionCountsAndRequestLink covers the tab summary and the link to the
// raw request that C5 requires.
func TestInterceptionCountsAndRequestLink(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	for i, step := range []map[string]any{
		{"plugin": "request-filter", "action": "reject", "hit_action": "reject", "stage": "ingress"},
		{"plugin": "request-filter", "action": "reject", "hit_action": "reject", "stage": "ingress"},
		{"plugin": "request-filter", "action": "continue", "hit_action": "observe", "stage": "ingress"},
	} {
		step["instance"] = "rp_blocked_words_preset_v1"
		step["name"] = "Blocked words"
		createC5Log(t, db, "req-count-"+string(rune('a'+i)), []any{step}, now-int64(i)-10)
	}
	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: common.RoleAdminUser, Now: now})
	require.NoError(t, err)
	assert.Equal(t, int64(2), page.Counts[InterceptionKindKeywordBlocked])
	assert.Equal(t, int64(1), page.Counts[InterceptionKindKeywordObserved])
	for _, item := range page.Items {
		assert.NotEmpty(t, item.RequestID, "every entry links to its raw request by request_id")
		assert.Equal(t, "gpt-x", item.ModelName)
		assert.Equal(t, "d9-user", item.Username)
	}
}

// TestInterceptionKindFilterAndTimeWindow covers the filters C5 lists.
func TestInterceptionKindFilterAndTimeWindow(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	createC5Log(t, db, "req-window-old", []any{map[string]any{
		"instance": "a", "plugin": "request-filter", "stage": "ingress", "action": "reject", "hit_action": "reject"}}, now-7200)
	createC5Log(t, db, "req-window-new", []any{map[string]any{
		"instance": "b", "plugin": "request-filter", "stage": "ingress", "action": "continue", "hit_action": "observe"}}, now-60)

	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{
		ViewerRole: common.RoleAdminUser, Now: now, StartAt: now - 3600})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "req-window-new", page.Items[0].RequestID)

	page, err = QueryInterceptionLog(t.Context(), InterceptionQuery{
		ViewerRole: common.RoleAdminUser, Now: now, Kind: InterceptionKindKeywordBlocked})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "req-window-old", page.Items[0].RequestID)
}
