package model

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/gin-gonic/gin"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The log store supplies historical fixtures. Only the independently retained
// rows are visible to the interception query.
func interceptionLogStore(t testing.TB) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&Log{}))
	previous, primary := LOG_DB, DB
	DB = db
	require.NoError(t, MigrateInterceptionStore())
	require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
	LOG_DB = db
	t.Cleanup(func() {
		LOG_DB, DB = previous, primary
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
	require.NoError(t, importInterceptionLog(t.Context(), &row))
}

func TestInterceptionClassifiesHitsFromAdministratorSteps(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	// Hard block: the instance rejected at ingress.
	createC5Log(t, db, "req-reject", []any{
		map[string]any{"instance": "rp_blocked_words_preset_v1", "name": "Blocked words", "plugin": "request-filter",
			"stage": "ingress", "action": "reject", "hit_action": "reject", "rule": "keywords",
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
		"stage": "ingress", "action": "continue", "hit_action": "observe", "rule": "keywords",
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
	require.NoError(t, importInterceptionLog(t.Context(), &row))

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
		{"prehash blocked", map[string]any{"plugin": "request-filter", "action": "reject", "hit_action": "reject", "stage": "ingress", "rule": "prehash"}, InterceptionKindPrehashBlocked, InterceptionOutcomeBlocked},
		{"review failed", map[string]any{"plugin": "content-moderation", "action": "fail", "stage": "ingress", "error_class": "timeout"}, InterceptionKindReviewError, InterceptionOutcomeError},
		// A filter whose review check fails open releases its hook's call
		// timeout: the request goes on, and the administrator still sees the
		// review error with the class that was released.
		{"release on review timeout", map[string]any{"plugin": "request-filter", "action": "fail", "stage": "ingress", "error_class": "timeout",
			"judgment": "review_failed", "released": true,
			"review": map[string]any{"model": "released-model", "failure": "timeout", "policy": "allow"}}, InterceptionKindReviewError, InterceptionOutcomeError},
	}
	for i, tc := range cases {
		step := map[string]any{"instance": "inst-" + tc.name, "name": tc.name}
		for key, value := range tc.step {
			step[key] = value
		}
		createC5Log(t, db, "req-kind-"+tc.name, []any{step}, now-int64(10*i)-10)
	}
	createC5Log(t, db, "req-fail-without-error-class", []any{map[string]any{
		"instance": "content-review", "plugin": "content-moderation", "stage": "ingress", "action": "fail",
	}}, now-100)
	createC5Log(t, db, "req-unowned-observe", []any{map[string]any{
		"instance": "other-plugin-instance", "plugin": "other-plugin", "stage": "ingress", "action": "continue", "hit_action": "observe",
		"findings": []any{map[string]any{"rule": "policy", "category": "sensitive", "count": 1}},
	}}, now-101)
	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: common.RoleAdminUser, Now: now})
	require.NoError(t, err)
	require.Len(t, page.Items, len(cases)+2)
	assert.Equal(t, int64(len(cases)+2), page.Total)
	assert.NotContains(t, page.Counts, InterceptionKindAsyncFlagged)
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

func TestInterceptionSourceAndMatchedCategoryFilters(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	for _, entry := range []struct {
		requestID, instance, plugin, category string
	}{
		{"req-filter-policy", "blocked-words-v1", "request-filter", "policy-a"},
		{"req-filter-other", "blocked-words-v2", "request-filter", "policy-b"},
		{"req-review-policy", "content-moderation", "content-moderation", "policy-a"},
	} {
		createC5Log(t, db, entry.requestID, []any{map[string]any{
			"instance": entry.instance, "name": entry.instance, "plugin": entry.plugin,
			"stage": "ingress", "action": "reject", "hit_action": "reject", "rule": "keywords",
			"findings": []any{map[string]any{"rule": "keywords", "category": entry.category, "count": 1}},
		}}, now-10)
	}

	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{
		ViewerRole: common.RoleAdminUser, Now: now, Source: "BLOCKED-WORDS-V1", Category: "policy-a",
	})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "req-filter-policy", page.Items[0].RequestID)
	assert.Equal(t, int64(1), page.Total)
	assert.Equal(t, map[string]int64{InterceptionKindKeywordBlocked: 1}, page.Counts)
}

func TestInterceptionReadsRuleFromStoredRequestPluginStep(t *testing.T) {
	db := interceptionLogStore(t)
	const now int64 = 1800000000
	createC5Log(t, db, "req-prehash-schema", []relaycommon.RequestPluginStep{{
		Instance: "filter", Plugin: "request-filter", Stage: "ingress",
		Action: "reject", RuleID: "prehash",
	}}, now-1)
	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: common.RoleAdminUser, Now: now})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, InterceptionKindPrehashBlocked, page.Items[0].Kind)
	assert.Equal(t, InterceptionOutcomeBlocked, page.Items[0].Outcome)
	assert.Equal(t, int64(1), page.Counts[InterceptionKindPrehashBlocked])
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

// TestInterceptionTotalAndCountsCoverTheWholeFilteredSet pins the pagination
// semantics: Total and Counts describe every entry the filters matched, so they
// must be identical on page 1 and page 2 and must include hits from logs that
// carry several steps. A log holding one hit and a log holding three both count.
func TestInterceptionTotalAndCountsCoverTheWholeFilteredSet(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	rejectStep := func(instance string) map[string]any {
		return map[string]any{"instance": instance, "name": "Blocked words", "plugin": "request-filter",
			"stage": "ingress", "action": "reject", "hit_action": "reject",
			"findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 1}}}
	}
	observeStep := func(instance string) map[string]any {
		return map[string]any{"instance": instance, "name": "Blocked words", "plugin": "request-filter",
			"stage": "ingress", "action": "continue", "hit_action": "observe",
			"findings": []any{map[string]any{"rule": "keywords", "category": "watch-word", "count": 2}}}
	}
	// One log with three steps: a retry that was blocked, observed, then blocked
	// again. It is a single usage log but three interceptions.
	createC5Log(t, db, "req-multi-step", []any{rejectStep("a"), observeStep("b"), rejectStep("c")}, now-10)
	// One log with a single observe hit.
	createC5Log(t, db, "req-observe", []any{observeStep("d")}, now-20)
	// A log whose only step is a clean continue: no interception.
	createC5Log(t, db, "req-clean", []any{map[string]any{
		"instance": "e", "name": "Blocked words", "plugin": "request-filter", "stage": "ingress", "action": "continue"}}, now-5)

	first, err := QueryInterceptionLog(t.Context(), InterceptionQuery{
		ViewerRole: common.RoleAdminUser, Now: now, Page: 1, PageSize: 2})
	require.NoError(t, err)
	second, err := QueryInterceptionLog(t.Context(), InterceptionQuery{
		ViewerRole: common.RoleAdminUser, Now: now, Page: 2, PageSize: 2})
	require.NoError(t, err)

	assert.Equal(t, int64(4), first.Total, "Total counts entries across all matching logs, not the page")
	assert.Equal(t, first.Total, second.Total, "Total must not depend on which page is requested")
	assert.Equal(t, int64(2), first.Counts[InterceptionKindKeywordBlocked])
	assert.Equal(t, int64(2), first.Counts[InterceptionKindKeywordObserved])
	assert.Equal(t, first.Counts, second.Counts, "Counts must not be limited to the page's logs")
	assert.Zero(t, first.ScannedLogs, "the page does not scan usage logs")
	assert.False(t, first.Truncated)
	require.Len(t, first.Items, 2)
	require.Len(t, second.Items, 2)
	assert.Equal(t, "a", first.Items[0].Instance)
	assert.Equal(t, "b", first.Items[1].Instance)
	assert.Equal(t, "c", second.Items[0].Instance)
	assert.Equal(t, "d", second.Items[1].Instance)
	assert.Equal(t, "gpt-x", second.Items[1].ModelName)
	assert.Equal(t, "d9-user", second.Items[1].Username)
	assert.Equal(t, now-20, second.Items[1].CreatedAt)
	last, err := QueryInterceptionLog(t.Context(), InterceptionQuery{
		ViewerRole: common.RoleAdminUser, Now: now, Page: 3, PageSize: 2})
	require.NoError(t, err)
	assert.Empty(t, last.Items)
	assert.Equal(t, first.Total, last.Total)
	assert.Equal(t, first.Counts, last.Counts)

	// The pages together hold every entry exactly once.
	seen := map[string]int{}
	for _, page := range []InterceptionPage{first, second} {
		for _, item := range page.Items {
			seen[item.RequestID+"|"+item.Instance]++
		}
	}
	assert.Len(t, seen, 4, "every interception appears once across the pages")
	for key, count := range seen {
		assert.Equal(t, 1, count, key)
	}
}

// TestInterceptionTotalUnaffectedByKindFilter pins that a kind filter narrows
// Total and Counts to that kind, and still does so over the whole set rather than
// the page.
func TestInterceptionTotalUnaffectedByKindFilter(t *testing.T) {
	db := interceptionLogStore(t)
	now := time.Now().Unix()
	for i := range 5 {
		createC5Log(t, db, "req-blocked-"+string(rune('a'+i)), []any{map[string]any{
			"instance": "same", "name": "Blocked words", "plugin": "request-filter",
			"stage": "ingress", "action": "reject", "hit_action": "reject"}}, now-int64(i)-10)
	}
	createC5Log(t, db, "req-observed", []any{map[string]any{
		"instance": "same", "name": "Blocked words", "plugin": "request-filter",
		"stage": "ingress", "action": "continue", "hit_action": "observe"}}, now-1)

	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{
		ViewerRole: common.RoleAdminUser, Now: now, Kind: InterceptionKindKeywordBlocked, PageSize: 2})
	require.NoError(t, err)
	assert.Len(t, page.Items, 2, "the page still holds its own entries")
	assert.Equal(t, int64(5), page.Total, "Total follows the kind filter over the whole set")
	assert.Equal(t, map[string]int64{InterceptionKindKeywordBlocked: 5}, page.Counts)
	assert.Zero(t, page.ScannedLogs)
	second, err := QueryInterceptionLog(t.Context(), InterceptionQuery{
		ViewerRole: common.RoleAdminUser, Now: now, Kind: InterceptionKindKeywordBlocked, Page: 2, PageSize: 2})
	require.NoError(t, err)
	require.Len(t, second.Items, 2)
	assert.Equal(t, "req-blocked-c", second.Items[0].RequestID)
	assert.Equal(t, "req-blocked-d", second.Items[1].RequestID)
	assert.Equal(t, page.Total, second.Total)
	assert.Equal(t, page.Counts, second.Counts)
}

// TestInterceptionRejectsUnknownKind pins the closed kind set, so a typo cannot
// silently return an unfiltered page.
func TestInterceptionRejectsUnknownKind(t *testing.T) {
	for _, kind := range []string{"", InterceptionKindKeywordBlocked, InterceptionKindReviewError} {
		assert.True(t, ValidInterceptionKind(kind), kind)
	}
	for _, kind := range []string{"keyword", "blocked", "hit_action", "reject", "async"} {
		assert.False(t, ValidInterceptionKind(kind), kind)
	}
}

func TestInterceptionEvidenceSurvivesLogCleanup(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, upgrade bool) {
		require.NoError(t, DB.AutoMigrate(&AuditEventOutbox{}))
		require.NoError(t, MigrateInterceptionStore())
		require.NoError(t, MigrateInterceptionStore())
		raw := []byte("  {\"messages\":[{\"role\":\"user\",\"content\":\"" + strings.Repeat("original", 35000) + "\"}]}\r\n")
		now := common.GetTimestamp()
		for i, tc := range []struct{ decision, verdict, failure, action string }{
			{"review_failed", "", "timeout", "continue"}, {"confirmed", "violates", "", "reject"}, {"invalid_verdict", "", "invalid_verdict", "continue"}, {"review_passed", "allowed", "", "continue"}, {"unreviewed", "", "", "continue"}, {"review_failed", "", "transport", "reject"},
		} {
			step := map[string]any{"instance": "filter", "stage": "ingress", "plugin": "request-filter", "action": tc.action, "findings": []any{map[string]any{"rule": "keywords", "category": "risk", "count": 1}}}
			if tc.decision != "unreviewed" {
				step["review"] = map[string]any{"verdict": tc.verdict, "failure": tc.failure, "truncated": true}
			}
			row := c5LogWithSteps(t, fmt.Sprintf("req-evidence-%d", i), []any{step}, now)
			require.NoError(t, SaveInterceptions(t.Context(), &row, interceptionEntriesOf(&row), AuditEvidence{Body: raw, BodyAvailable: true, Method: "POST", Route: "/v1/chat/completions"}))
		}
		clean := c5LogWithSteps(t, "req-clean", []any{map[string]any{"plugin": "request-filter", "action": "continue"}}, now)
		require.NoError(t, SaveInterceptions(t.Context(), &clean, interceptionEntriesOf(&clean), AuditEvidence{Body: raw, BodyAvailable: true}))
		for _, table := range []any{&Log{}, &LogRequestDetail{}, &LogRequestContentProtection{}} {
			db := LOG_DB
			if _, ok := table.(*LogRequestContentProtection); ok {
				db = DB
			} else if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				continue
			}
			require.NoError(t, db.Where("1=1").Delete(table).Error)
		}
		t.Setenv("CRYPTO_SECRET", "rotated")
		t.Setenv("SESSION_SECRET", "rotated")
		allowed := true
		query := InterceptionQuery{ViewerRole: common.RoleRootUser, Judgment: "review_failed", Released: &allowed}
		page, err := QueryInterceptionLog(t.Context(), query)
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		hit := page.Items[0]
		assert.Equal(t, "timeout", hit.ReviewFailure)
		assert.True(t, hit.Released)
		assert.True(t, hit.ReviewTruncated)
		evidence, err := GetAuditEvidence(t.Context(), hit.RequestID, common.RoleRootUser)
		require.NoError(t, err)
		require.NotNil(t, evidence)
		assert.True(t, bytes.Equal(raw, evidence.Body))
		assert.Equal(t, sha256HexString(string(raw)), evidence.SHA256)
		denied, err := GetAuditEvidence(t.Context(), hit.RequestID, common.RoleAdminUser)
		require.Error(t, err)
		assert.Nil(t, denied)
		var event AuditEventOutbox
		require.NoError(t, DB.Where("request_id = ?", hit.RequestID).Take(&event).Error)
		assert.Contains(t, event.ParamsJson, evidence.SHA256)
		assert.NotContains(t, event.ParamsJson, "original")
		query.Judgment = "confirmed"
		allowed = false
		page, err = QueryInterceptionLog(t.Context(), query)
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.False(t, page.Items[0].Released)
		counts, err := InterceptionCounts(t.Context())
		require.NoError(t, err)
		assert.Equal(t, int64(4), counts["released_suspect"])
		assert.Equal(t, int64(2), counts["blocked"])
		for _, state := range []string{"confirmed", "invalid_verdict", "review_passed", "unreviewed"} {
			assert.Equal(t, int64(1), counts[state], state)
		}
		var retained int64
		require.NoError(t, DB.Model(&AuditEvidence{}).Count(&retained).Error)
		assert.EqualValues(t, 6, retained)
	})
}

func TestInterceptionRetainsFirstCompletionAfterCleanup(t *testing.T) {
	db := interceptionLogStore(t)
	ctx := t.Context()
	start := common.GetTimestamp() - 60*24*60*60
	row := c5LogWithSteps(t, "rewrite", []any{map[string]any{
		"instance": "redact", "plugin": "request-redact", "stage": "ingress", "action": "continue", "effects": 1, "duration_ms": 17,
	}}, start)
	row.Group, row.TokenName = "standard", "site token"
	require.NoError(t, SaveInterceptions(ctx, &row, interceptionEntriesOf(&row), AuditEvidence{Body: []byte("original"), BodyAvailable: true}))
	page, err := QueryInterceptionLog(ctx, InterceptionQuery{ViewerRole: common.RoleRootUser})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	item := page.Items[0]
	assert.Equal(t, "plugin_processed", item.Kind)
	assert.Empty(t, item.Judgment)
	assert.EqualValues(t, 17, item.DurationMS)
	assert.Positive(t, item.ID)
	row.ChannelId, row.Quota, row.PromptTokens, row.CompletionTokens = 25, 165, 128, 67
	row.Other = `{"cache_tokens":9,"admin_info":{"node_name":"node-a","attempts":[{"channel":25}]},"tiered_prices":[1,2]}`
	require.NoError(t, CompleteInterceptionLog(ctx, &row))
	row.Quota, row.Other = 999, `{}`
	require.NoError(t, CompleteInterceptionLog(ctx, &row))
	require.NoError(t, db.Migrator().DropTable(&Log{}))
	detail, err := GetInterception(ctx, item.ID, common.RoleRootUser)
	require.NoError(t, err)
	require.NotNil(t, detail.Log)
	assert.Equal(t, 165, detail.Log.Quota)
	assert.Equal(t, 128, detail.Log.PromptTokens)
	assert.Equal(t, 67, detail.Log.CompletionTokens)
	assert.Equal(t, "standard", detail.Log.Group)
	assert.Contains(t, detail.Log.Other, "node-a")
	assert.Contains(t, detail.Log.Other, "tiered_prices")
	assert.Contains(t, detail.Log.Other, "request-redact")
	var events []AuditEventOutbox
	require.NoError(t, db.Where("request_id = ?", row.RequestId).Find(&events).Error)
	require.Len(t, events, 2)
	for _, event := range events {
		assert.Contains(t, event.ParamsJson, "snapshot_sha256")
		assert.NotContains(t, event.ParamsJson, "original")
	}
}

func TestInterceptionMigrationRunsOnce(t *testing.T) {
	db := interceptionLogStore(t)
	row := c5LogWithSteps(t, "legacy", []any{map[string]any{"plugin": "request-filter", "action": "reject"}}, common.GetTimestamp())
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, BackfillInterceptions(t.Context()))
	require.NoError(t, BackfillInterceptions(t.Context()))
	require.NoError(t, db.Migrator().DropTable(&Log{}))
	require.NoError(t, BackfillInterceptions(t.Context()))
	page, err := QueryInterceptionLog(t.Context(), InterceptionQuery{ViewerRole: common.RoleAdminUser})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "legacy", page.Items[0].RequestID)
}

func TestRetainInterceptionsRequiresOnlyBlockedOrViolatingEntries(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want bool
	}{
		{InterceptionKindProcessed, false},
		{InterceptionKindKeywordObserved, true},
		{InterceptionKindKeywordBlocked, true},
		{InterceptionKindReviewRejected, true},
		{InterceptionKindReviewError, true},
	} {
		assert.Equal(t, tc.want, InterceptionEvidenceRequired([]InterceptionEntry{{Kind: tc.kind}}), tc.kind)
	}
}

func TestRetainInterceptionsPlainRewriteSkipsEvidence(t *testing.T) {
	db := interceptionLogStore(t)
	ctx := t.Context()
	now := common.GetTimestamp()
	rewrite := map[string]any{"instance": "redact", "plugin": "request-redact", "stage": "ingress", "action": "continue", "effects": 1}
	for i := range 3 {
		row := c5LogWithSteps(t, fmt.Sprintf("req-rewrite-%d", i), []any{rewrite}, now)
		row.RequestId = fmt.Sprintf("req-rewrite-%d", i)
		require.NoError(t, RetainInterceptions(ctx, &row, AuditEvidence{Body: []byte("original"), BodyAvailable: true}))
	}
	flagged := c5LogWithSteps(t, "req-flagged", []any{map[string]any{"plugin": "request-filter", "action": "reject", "findings": []any{map[string]any{"rule": "keywords", "category": "risk", "count": 1}}}}, now)
	require.NoError(t, RetainInterceptions(ctx, &flagged, AuditEvidence{Body: []byte("flagged-original"), BodyAvailable: true}))
	page, err := QueryInterceptionLog(ctx, InterceptionQuery{ViewerRole: common.RoleRootUser})
	require.NoError(t, err)
	require.Len(t, page.Items, 4, "3 plain rewrites + 1 hit must all be searchable")
	assert.Equal(t, int64(4), page.Total)
	var rows []AuditEvidence
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1, "a plain rewrite is searchable but must not retain its source bytes")
	assert.Equal(t, "req-flagged", rows[0].RequestID)
	assert.Equal(t, []byte("flagged-original"), rows[0].Body)
	for _, id := range []string{"req-rewrite-0", "req-rewrite-1", "req-rewrite-2"} {
		evidence, err := GetAuditEvidence(ctx, id, common.RoleRootUser)
		require.NoError(t, err)
		assert.Nil(t, evidence, "a plain rewrite must return no evidence")
	}
}

func TestEvidenceOriginalExceedsDetailLimitAndSurvivesLogCleanup(t *testing.T) {
	db := interceptionLogStore(t)
	ctx := t.Context()
	// A body larger than the default detail capture limit but below the server
	// hard cap must still be retained verbatim when it is a hit.
	payload := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"` + strings.Repeat("long-text ", common.RequestContentDefaultMaxBytes/8) + `"}]}`)
	requestID := "req-oversize-hit"
	common.StoreEvidenceOriginalBytes(requestID, payload)
	t.Cleanup(func() { common.DropEvidenceOriginal(requestID) })
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 3101)
	c.Set("token_id", 11)
	c.Set(common.RequestIdKey, requestID)
	// Detail capture is configured off: this must not suppress evidence.
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")
	blocked := c5LogWithSteps(t, requestID, []any{map[string]any{"plugin": "request-filter", "action": "reject", "findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 1}}}}, common.GetTimestamp())
	blocked.UserId = 3101
	blocked.TokenId = 11
	logCtx := context.WithValue(ctx, logRequestContextKey{}, c)
	require.NoError(t, writeRequestLog(logCtx, &blocked, nil, nil))
	// The usage-log row kept the detail-cap payload projection empty, but the
	// evidence row holds the complete original bytes and SHA-256.
	require.NoError(t, db.Where("1=1").Delete(&Log{}).Error)
	if db.Migrator().HasTable(&LogRequestDetail{}) {
		require.NoError(t, db.Where("1=1").Delete(&LogRequestDetail{}).Error)
	}
	evidence, err := GetAuditEvidence(ctx, requestID, common.RoleRootUser)
	require.NoError(t, err)
	require.NotNil(t, evidence)
	assert.True(t, evidence.BodyAvailable)
	assert.Equal(t, payload, evidence.Body)
	assert.Equal(t, sha256HexString(string(payload)), evidence.SHA256)
}

func TestRetainInterceptionWithoutLogKeepsEvidenceWhenConsumeLogOff(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled=%t", cancelled), func(t *testing.T) {
			db := interceptionLogStore(t)
			ctx := t.Context()
			requestID := fmt.Sprintf("req-consume-off-%t", cancelled)
			body := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"observe"}]}`)
			common.StoreEvidenceOriginalBytes(requestID, body)
			t.Cleanup(func() { common.DropEvidenceOriginal(requestID) })
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			if cancelled {
				// A client that disconnected after the decision made its request
				// context unusable; the evidence write must still commit.
				requestContext, cancel := context.WithCancel(request.Context())
				cancel()
				request = request.WithContext(requestContext)
			}
			c.Request = request
			c.Set("id", 3101)
			c.Set(common.RequestIdKey, requestID)
			steps := []any{map[string]any{"plugin": "request-filter", "action": "continue", "hit_action": "observe", "findings": []any{map[string]any{"rule": "keywords", "category": "risk", "count": 1}}}}
			RetainInterceptionWithoutLog(c, LogTypeConsume, "gpt-4o", 5, steps)
			page, err := QueryInterceptionLog(ctx, InterceptionQuery{ViewerRole: common.RoleRootUser, RequestID: requestID})
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			evidence, err := GetAuditEvidence(ctx, requestID, common.RoleRootUser)
			require.NoError(t, err)
			require.NotNil(t, evidence)
			assert.Equal(t, body, evidence.Body)
			var logs int64
			require.NoError(t, db.Model(&Log{}).Count(&logs).Error)
			assert.Zero(t, logs, "no usage log is written when the consume log switch is off")
		})
	}
}

func TestDeleteAuditEvidenceMatchesStoredKeyExactly(t *testing.T) {
	db := interceptionLogStore(t)
	ctx := t.Context()
	row := &Log{RequestId: "req-A", UserId: 3101, CreatedAt: common.GetTimestamp()}
	require.NoError(t, SaveInterceptions(ctx, row, []InterceptionEntry{{Kind: InterceptionKindKeywordBlocked, Judgment: "confirmed"}}, AuditEvidence{Body: []byte("proof"), BodyAvailable: true}))
	draft := AuditEventDraft{Category: AuditCategorySecurity, Action: "audit.evidence.delete", ActorUserId: 3101, ActorRole: common.RoleRootUser, Success: true, Content: "delete"}
	// A case variant must not delete the stored key (MySQL's collation would
	// otherwise match req-A for req-a).
	deleted, err := DeleteAuditEvidence(ctx, "req-a", common.RoleRootUser, draft)
	require.NoError(t, err)
	assert.False(t, deleted)
	retained, err := GetAuditEvidence(ctx, "req-A", common.RoleRootUser)
	require.NoError(t, err)
	require.NotNil(t, retained, "a case-variant delete must keep the stored row")
	assert.True(t, retained.BodyAvailable)
	assert.Equal(t, []byte("proof"), retained.Body)
	// Only a non-root caller is refused outright.
	deleted, err = DeleteAuditEvidence(ctx, "req-A", common.RoleAdminUser, draft)
	assert.Error(t, err)
	assert.False(t, deleted)
	// The exact key deletes and records one audit event.
	deleted, err = DeleteAuditEvidence(ctx, "req-A", common.RoleRootUser, draft)
	require.NoError(t, err)
	assert.True(t, deleted)
	gone, err := GetAuditEvidence(ctx, "req-A", common.RoleRootUser)
	require.NoError(t, err)
	assert.Nil(t, gone)
	var events []AuditEventOutbox
	require.NoError(t, db.Where("action = ?", "audit.evidence.delete").Find(&events).Error)
	require.Len(t, events, 2, "both refused-but-audited attempts record only the request id")
	seen := map[string]bool{}
	for _, event := range events {
		assert.NotContains(t, event.ParamsJson, "proof")
		for _, key := range []string{"req-a", "req-A"} {
			if strings.Contains(event.ParamsJson, `"request_id":"`+key+`"`) {
				seen[key] = true
			}
		}
	}
	assert.True(t, seen["req-a"], "the refused case-variant delete is audited under the requested key")
	assert.True(t, seen["req-A"], "the real delete is audited under the stored key")
}

func TestWriteRequestLogWithDetailDoesNotNestPrimaryWrite(t *testing.T) {
	// Regression for the SQLite immediate-write deadlock: the detail writer
	// holds a primary write transaction while the log callback runs, so
	// interception retention must commit before that transaction opens and the
	// completion append only after the log row is committed.
	db := interceptionLogStore(t)
	for _, table := range []any{&LogRequestDetail{}, &LogRequestContentProtection{}, &LogRequestRawPending{}, &LogRequestManifest{}} {
		if db.Migrator().HasTable(table) {
			continue
		}
		require.NoError(t, db.AutoMigrate(table))
	}
	ctx := t.Context()
	require.NoError(t, db.Exec("PRAGMA busy_timeout = 2000").Error)
	body := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"deadlock"}]}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 3101)
	c.Set("token_id", 11)
	c.Set(common.RequestIdKey, "req-detail-deadlock")
	require.True(t, common.BeginRequestContentCapture(c))
	t.Cleanup(func() { common.ReleaseRequestContentRaw(c) })
	_, err := common.GetRequestBody(c)
	require.NoError(t, err)
	snapshot := common.RequestContent(c)
	require.NotNil(t, snapshot)
	requestID := snapshot.RequestID
	t.Cleanup(func() { common.DropEvidenceOriginal(requestID) })
	common.StoreEvidenceOriginalBytes(requestID, body)
	blocked := c5LogWithSteps(t, requestID, []any{map[string]any{"plugin": "request-filter", "action": "reject", "findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 1}}}}, common.GetTimestamp())
	blocked.UserId = snapshot.UserID
	blocked.TokenId = snapshot.TokenID
	blocked.Username = "d9-user"
	logCtx := context.WithValue(ctx, logRequestContextKey{}, c)
	require.NoError(t, writeRequestLog(logCtx, &blocked, nil, snapshot), "the detail write transaction and interception retention must not deadlock")
	var stored Log
	require.NoError(t, db.Where("request_id = ?", requestID).Take(&stored).Error)
	require.NotZero(t, stored.Id)
	page, err := QueryInterceptionLog(ctx, InterceptionQuery{ViewerRole: common.RoleRootUser, RequestID: requestID})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	var record InterceptionRecord
	require.NoError(t, db.Where("request_id = ?", requestID).Take(&record).Error)
	require.NotNil(t, record.CompletionSnapshot, "completion snapshot must be appended after the log commit")
	evidence, err := GetAuditEvidence(ctx, requestID, common.RoleRootUser)
	require.NoError(t, err)
	require.NotNil(t, evidence)
	assert.Equal(t, body, evidence.Body)
	assert.True(t, evidence.BodyAvailable)
	var detail LogRequestDetail
	require.NoError(t, db.Where("request_id = ?", requestID).Take(&detail).Error, "the usage-log detail must be persisted too")
}

func TestRewriteAndHitOnlineBackfillSearchableButOnlyHitEvidence(t *testing.T) {
	for _, mode := range []string{"online", "backfill"} {
		t.Run(mode, func(t *testing.T) {
			db := interceptionLogStore(t)
			ctx := t.Context()
			now := common.GetTimestamp()
			rewrite := map[string]any{"instance": "redact", "plugin": "request-redact", "stage": "ingress", "action": "continue", "effects": 1}
			rows := []Log{
				c5LogWithSteps(t, "req-rw-0", []any{rewrite}, now),
				c5LogWithSteps(t, "req-rw-1", []any{rewrite}, now),
				c5LogWithSteps(t, "req-rw-2", []any{rewrite}, now),
				c5LogWithSteps(t, "req-hit", []any{map[string]any{"plugin": "request-filter", "action": "reject", "findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 1}}}}, now),
			}
			for i := range rows {
				if mode == "online" {
					common.StoreEvidenceOriginalBytes(rows[i].RequestId, []byte("original-"+rows[i].RequestId))
					require.NoError(t, writeRequestLog(ctx, &rows[i], nil, nil))
					common.DropEvidenceOriginal(rows[i].RequestId)
				} else {
					require.NoError(t, db.Create(&rows[i]).Error)
				}
			}
			if mode == "backfill" {
				require.NoError(t, BackfillInterceptions(ctx))
			}
			page, err := QueryInterceptionLog(ctx, InterceptionQuery{ViewerRole: common.RoleRootUser})
			require.NoError(t, err)
			require.Len(t, page.Items, 4)
			var evidence []AuditEvidence
			require.NoError(t, db.Find(&evidence).Error)
			require.Len(t, evidence, 1)
			assert.Equal(t, "req-hit", evidence[0].RequestID)
			if mode == "online" {
				assert.Equal(t, []byte("original-req-hit"), evidence[0].Body)
				require.NoError(t, db.Migrator().DropTable(&Log{}, &LogRequestDetail{}))
				got, err := GetAuditEvidence(ctx, "req-hit", common.RoleRootUser)
				require.NoError(t, err)
				require.NotNil(t, got)
				assert.Equal(t, evidence[0].SHA256, got.SHA256)
				assert.Equal(t, []byte("original-req-hit"), got.Body)
			}
		})
	}
}

func TestWriteRequestLogRetainsDecisionEvidenceIndependently(t *testing.T) {
	for _, firstStartup := range []bool{false, true} {
		t.Run(fmt.Sprintf("firstStartup=%t", firstStartup), func(t *testing.T) {
			db := interceptionLogStore(t)
			ctx := t.Context()
			now := common.GetTimestamp()
			if !firstStartup {
				require.NoError(t, BackfillInterceptions(ctx))
			}
			blocked := c5LogWithSteps(t, "req-live-blocked", []any{map[string]any{"plugin": "request-filter", "action": "reject", "findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 1}}}}, now)
			require.NoError(t, writeRequestLog(ctx, &blocked, nil, nil))
			record, err := GetAuditEvidence(ctx, "req-live-blocked", common.RoleRootUser)
			require.NoError(t, err)
			require.NotNil(t, record, "a blocked request must be retained on the real log write path")
			page, err := QueryInterceptionLog(ctx, InterceptionQuery{ViewerRole: common.RoleRootUser, RequestID: "req-live-blocked"})
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			assert.Equal(t, InterceptionKindKeywordBlocked, page.Items[0].Kind)
			var stored InterceptionRecord
			require.NoError(t, db.Where("request_id = ?", "req-live-blocked").Take(&stored).Error)
			require.NotNil(t, stored.CompletionSnapshot, "the completion snapshot follows the log write")
			require.NoError(t, db.Migrator().DropTable(&Log{}))
			detail, err := GetInterception(ctx, page.Items[0].ID, common.RoleRootUser)
			require.NoError(t, err)
			require.NotNil(t, detail.Log)
			assert.Equal(t, blocked.RequestId, detail.Log.RequestId)
			require.NoError(t, db.AutoMigrate(&Log{}))
			// A clean redirect alone must not retain source bytes.
			clean := c5LogWithSteps(t, "req-live-clean", []any{map[string]any{"instance": "redact", "plugin": "request-redact", "stage": "ingress", "action": "continue", "effects": 1}}, now)
			require.NoError(t, writeRequestLog(ctx, &clean, nil, nil))
			cleanEvidence, err := GetAuditEvidence(ctx, "req-live-clean", common.RoleRootUser)
			require.NoError(t, err)
			assert.Nil(t, cleanEvidence)
		})
	}
}

func BenchmarkInterceptionFirstPage100K(b *testing.B) {
	db := interceptionLogStore(b)
	now := common.GetTimestamp()
	rows := make([]InterceptionRecord, 100000)
	for i := range rows {
		rows[i].SourceKey = fmt.Sprint(i)
		rows[i].InterceptionEntry = InterceptionEntry{RequestID: fmt.Sprint(i), CreatedAt: now - int64(i), Kind: InterceptionKindKeywordObserved, Judgment: "unreviewed", Released: true}
	}
	require.NoError(b, db.CreateInBatches(&rows, 100).Error)
	for b.Loop() {
		page, err := QueryInterceptionLog(b.Context(), InterceptionQuery{ViewerRole: common.RoleRootUser, PageSize: 50, Now: now})
		require.NoError(b, err)
		require.Len(b, page.Items, 50)
		require.EqualValues(b, 100000, page.Total)
	}
}
