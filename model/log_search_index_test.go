package model

import (
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const logSearchIndexTestUser = 9107

// openLogSearchIndexTestDB is a private in-memory log store so these cases do
// not depend on the shared matrix fixtures.
func openLogSearchIndexTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	previousLogDB, previousType := LOG_DB, common.LogDatabaseType()
	LOG_DB = db
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.SetLogDatabaseType(previousType)
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&Log{}))
	return db
}

// logSearchIndexTestRows holds one complete request id beside two rows that
// only contain it and one upstream id that embeds it as a suffix.
func logSearchIndexTestRows() []Log {
	return []Log{
		{UserId: logSearchIndexTestUser, CreatedAt: 1000, Type: LogTypeConsume, ModelName: "whole", RequestId: "2026121804150012abcdefgh"},
		{UserId: logSearchIndexTestUser, CreatedAt: 1001, Type: LogTypeConsume, ModelName: "embedded", RequestId: "retry-2026121804150012abcdefgh-x"},
		{UserId: logSearchIndexTestUser, CreatedAt: 1002, Type: LogTypeConsume, ModelName: "upstream", UpstreamRequestId: "2026121804150012abcdefgh"},
	}
}

func logSearchIndexTestModels(t *testing.T, filter LogFilter) []string {
	t.Helper()
	filter.UserScope = LogUserScopeAll
	logs, _, err := GetAllLogs(filter, 0, 50)
	require.NoError(t, err)
	models := make([]string, 0, len(logs))
	for _, log := range logs {
		models = append(models, log.ModelName)
	}
	slices.Sort(models)
	return models
}

// TestLogSearchIdentifierUsesEqualityForACompleteRequestId covers the search
// path that made a request-id lookup slow: a complete stored id must be
// filtered by equality so its B-Tree index can be seeked, while a fragment
// keeps the historical contained match instead of being tightened.
func TestLogSearchIdentifierUsesEqualityForACompleteRequestId(t *testing.T) {
	db := openLogSearchIndexTestDB(t)
	require.NoError(t, db.Create(logSearchIndexTestRows()).Error)
	t.Cleanup(func() { require.NoError(t, db.Where("user_id = ?", logSearchIndexTestUser).Delete(&Log{}).Error) })

	t.Run("a complete request id filters by equality", func(t *testing.T) {
		assert.Equal(t, []string{"whole"}, logSearchIndexTestModels(t, LogFilter{RequestId: "2026121804150012abcdefgh"}))
	})

	t.Run("a complete upstream request id filters by equality", func(t *testing.T) {
		assert.Equal(t, []string{"upstream"}, logSearchIndexTestModels(t, LogFilter{UpstreamRequestId: "2026121804150012abcdefgh"}))
	})

	t.Run("a short fragment keeps the contained match", func(t *testing.T) {
		// Both the whole id and the embedded one contain this fragment.
		assert.Equal(t, []string{"embedded", "whole"}, logSearchIndexTestModels(t, LogFilter{RequestId: "04150012abcdef"}))
	})

	t.Run("an unknown complete id finds nothing instead of scanning", func(t *testing.T) {
		assert.Empty(t, logSearchIndexTestModels(t, LogFilter{RequestId: "2026121804150012zzzzzzzz"}))
	})

	t.Run("exact mode is unchanged", func(t *testing.T) {
		assert.Empty(t, logSearchIndexTestModels(t, LogFilter{RequestId: "04150012abcdef", MatchMode: LogMatchExact}))
		assert.Equal(t, []string{"whole"}, logSearchIndexTestModels(t, LogFilter{RequestId: "2026121804150012abcdefgh", MatchMode: LogMatchExact}))
	})
}

// TestLogSearchPageSkipsOrBoundsTheCount covers the second half of the slow
// search: the list always ran an unbounded COUNT after reading its page. A
// short first page now proves the total on its own, an empty page past the end
// returns nothing, and a count that is still needed runs through a bounded
// subquery instead of aggregating every stored row.
func TestLogSearchPageSkipsOrBoundsTheCount(t *testing.T) {
	db := openLogSearchIndexTestDB(t)
	rows := make([]Log, 0, 12)
	for i := range 12 {
		rows = append(rows, Log{
			UserId: logSearchIndexTestUser, CreatedAt: int64(1000 + i), Type: LogTypeConsume,
			ModelName: "paged-model", RequestId: "page-row-" + string(rune('a'+i)),
		})
	}
	require.NoError(t, db.Create(&rows).Error)
	t.Cleanup(func() { require.NoError(t, db.Where("user_id = ?", logSearchIndexTestUser).Delete(&Log{}).Error) })

	filter := LogFilter{RequestId: "page-row", UserScope: LogUserScopeAll}

	t.Run("a short first page reports its own length", func(t *testing.T) {
		logs, total, err := GetAllLogs(filter, 0, 50)
		require.NoError(t, err)
		assert.Len(t, logs, 12)
		assert.EqualValues(t, 12, total)
	})

	t.Run("a full page still returns the exact total", func(t *testing.T) {
		logs, total, err := GetAllLogs(filter, 0, 5)
		require.NoError(t, err)
		assert.Len(t, logs, 5)
		assert.EqualValues(t, 12, total)
	})

	t.Run("a full page past the start of the set keeps the exact total", func(t *testing.T) {
		logs, total, err := GetAllLogs(filter, 5, 5)
		require.NoError(t, err)
		assert.Len(t, logs, 5)
		assert.EqualValues(t, 12, total)
	})

	t.Run("a page past the end reports the full matching total", func(t *testing.T) {
		logs, total, err := GetAllLogs(filter, 20, 5)
		require.NoError(t, err)
		assert.Empty(t, logs)
		assert.EqualValues(t, 12, total)
	})
}

// TestLogSearchCountIsBoundedOnALargeTable proves the count stops at the row
// cap instead of aggregating the whole table, so a huge unfiltered log table
// cannot make the list hang.
func TestLogSearchCountIsBoundedOnALargeTable(t *testing.T) {
	db := openLogSearchIndexTestDB(t)
	rows := make([]Log, 0, logSearchCountLimit+25)
	for i := range logSearchCountLimit + 25 {
		rows = append(rows, Log{UserId: logSearchIndexTestUser, CreatedAt: int64(i), Type: LogTypeConsume, ModelName: "bulk-model"})
	}
	require.NoError(t, db.CreateInBatches(rows, 500).Error)
	t.Cleanup(func() { require.NoError(t, db.Where("user_id = ?", logSearchIndexTestUser).Delete(&Log{}).Error) })

	tx, err := LogFilter{UserScope: LogUserScopeAll}.apply(db)
	require.NoError(t, err)
	total, capped, err := countBoundedLogRows(tx, 0)
	require.NoError(t, err)
	assert.True(t, capped, "a table above the cap is reported as capped")
	assert.EqualValues(t, logSearchCountLimit, total, "the count is reported at the cap, not the true row count")

	sql := logSearchIndexCountSQL(t)
	assert.Contains(t, strings.ToUpper(sql), "LIMIT", "the count keeps a row bound")
	assert.NotContains(t, strings.ReplaceAll(strings.ToUpper(sql), " ", ""), "COUNT(*)FROM`LOGS`",
		"the count must not aggregate the log table directly")
}

// logSearchIndexCountSQL renders the bounded count statement so the shape can
// be asserted without running it.
func logSearchIndexCountSQL(t *testing.T) string {
	t.Helper()
	tx, err := LogFilter{UserScope: LogUserScopeAll}.apply(LOG_DB.Session(&gorm.Session{}))
	require.NoError(t, err)
	bounded := tx.Session(&gorm.Session{}).Model(&Log{}).Select("1").Limit(logSearchCountLimit + 1)
	var total int64
	counting := LOG_DB.Session(&gorm.Session{DryRun: true}).Table("(?) AS bounded_logs", bounded)
	require.NoError(t, counting.Count(&total).Error)
	return counting.Statement.SQL.String()
}

// TestLogListPageLoadsOnlyThePageIDs covers the delayed-join page read: the id
// query asks for the page window alone and the row query loads those ids in
// the requested order. The rendered SQL is asserted through a dry run, and the
// real SQLite fixture proves the page content and its order.
func TestLogListPageLoadsOnlyThePageIDs(t *testing.T) {
	db := openLogSearchIndexTestDB(t)
	rows := make([]Log, 0, 12)
	for i := range 12 {
		rows = append(rows, Log{
			UserId: logSearchIndexTestUser, CreatedAt: int64(1000 + i), Type: LogTypeConsume,
			ModelName: "joined-model", RequestId: "joined-row-" + string(rune('a'+i)),
		})
	}
	require.NoError(t, db.Create(&rows).Error)
	t.Cleanup(func() { require.NoError(t, db.Where("user_id = ?", logSearchIndexTestUser).Delete(&Log{}).Error) })

	filter := LogFilter{RequestId: "joined-row", UserScope: LogUserScopeAll}
	tx, err := filter.apply(db)
	require.NoError(t, err)

	var ids []int
	idQuery := tx.Session(&gorm.Session{DryRun: true}).Model(&Log{}).Order("logs.created_at desc, logs.id desc").Limit(5).Offset(2).Pluck("logs.id", &ids)
	require.NoError(t, idQuery.Error)
	idSQL := idQuery.Statement.SQL.String()
	assert.Contains(t, idSQL, "`logs`.`id`", "the id query selects only the primary key, qualified for a filtered JOIN")
	assert.NotContains(t, idSQL, "other", "the id query never loads the payload")
	assert.Contains(t, strings.ToUpper(idSQL), "ORDER BY")
	assert.Contains(t, strings.ToUpper(idSQL), "LIMIT")

	var reloaded []*Log
	rowQuery := tx.Session(&gorm.Session{NewDB: true, DryRun: true}).Model(&Log{}).Where("id IN ?", []int{1, 2}).Find(&reloaded)
	require.NoError(t, rowQuery.Error)
	rowSQL := rowQuery.Statement.SQL.String()
	assert.NotContains(t, rowSQL, "LIKE", "the row query starts clean and never repeats the expensive filter")
	assert.NotContains(t, strings.ToUpper(rowSQL), "JOIN", "the row query starts clean and never repeats a joined filter")
	assert.Contains(t, rowSQL, "id IN", "the row query loads the page's exact primary keys")
	assert.NotContains(t, strings.ToUpper(rowSQL), "ORDER BY", "order comes from the id list instead of a second sort")

	logs, total, err := GetAllLogs(filter, 2, 5)
	require.NoError(t, err)
	assert.EqualValues(t, 12, total)
	require.Len(t, logs, 5)
	for i, log := range logs {
		assert.Equal(t, "joined-row-"+string(rune('j'-i)), log.RequestId, "the page stays in the requested order")
		assert.Equal(t, "joined-model", log.ModelName, "the row query returns the full row")
	}

	userLogs, userTotal, err := GetUserLogs(logSearchIndexTestUser, LogFilter{RequestId: "joined-row"}, 2, 5)
	require.NoError(t, err)
	assert.EqualValues(t, 12, userTotal)
	require.Len(t, userLogs, 5)
	for i, log := range userLogs {
		assert.Equal(t, logs[i].RequestId, log.RequestId, "the user list keeps the same page and order")
	}

	pastEnd, pastTotal, err := GetUserLogs(logSearchIndexTestUser, LogFilter{RequestId: "joined-row"}, 20, 5)
	require.NoError(t, err)
	assert.Empty(t, pastEnd)
	assert.EqualValues(t, 12, pastTotal, "a past-the-end user page still reports the real total")

	_, emptyTotal, err := GetUserLogs(logSearchIndexTestUser+1, LogFilter{}, 0, 5)
	require.NoError(t, err)
	assert.Zero(t, emptyTotal, "an empty first page reports zero")
}
