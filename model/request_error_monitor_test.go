package model_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

func requestErrorMonitorDatabase(t *testing.T, dialect string) (*gorm.DB, *gorm.DB) {
	t.Helper()
	var driver gorm.Dialector
	switch dialect {
	case "sqlite":
		driver = sqlite.Open(filepath.Join(t.TempDir(), "error-monitor.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=deferred")
	case "mysql":
		dsn := os.Getenv("TEST_MYSQL_DSN")
		if dsn == "" {
			t.Skip("TEST_MYSQL_DSN is not configured")
		}
		driver = mysql.Open(dsn)
	case "postgres":
		dsn := os.Getenv("TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
	}
	prefix := "rem_test_"
	db, err := gorm.Open(driver, &gorm.Config{Logger: logger.Discard, NamingStrategy: schema.NamingStrategy{TablePrefix: prefix}})
	require.NoError(t, err)
	peer, err := gorm.Open(driver, &gorm.Config{Logger: logger.Discard, NamingStrategy: schema.NamingStrategy{TablePrefix: prefix}})
	require.NoError(t, err)
	for _, handle := range []*gorm.DB{db, peer} {
		sqlDB, err := handle.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(4)
		t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	}
	previousDB, previousType, previousCache := model.DB, common.MainDatabaseType(), common.MemoryCacheEnabled
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseType(dialect))
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.MemoryCacheEnabled = previousCache
		assert.NoError(t, db.Migrator().DropTable(&model.RequestErrorMonitorOccurrence{}, &model.RequestErrorMonitorState{}, &model.Channel{}))
	})
	require.NoError(t, db.Migrator().DropTable(&model.RequestErrorMonitorOccurrence{}, &model.RequestErrorMonitorState{}, &model.Channel{}))
	for range 2 {
		require.NoError(t, model.MigrateRequestErrorMonitor(db))
	}
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	var version string
	versionSQL := "SELECT version()"
	if dialect == "sqlite" {
		versionSQL = "SELECT sqlite_version()"
	}
	require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
	t.Logf("request error monitor database version: %s", version)
	return db, peer
}

func resetRequestErrorMonitor(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Where("1 = 1").Delete(&model.RequestErrorMonitorOccurrence{}).Error)
	require.NoError(t, db.Model(&model.RequestErrorMonitorState{}).Where("id = ?", 1).Updates(map[string]any{
		"retained_count": 0, "discarded_total": 0, "discarded_total_saturated": false,
		"truncated_until": 0, "coverage_started_at": time.Now().Unix() - model.RequestErrorMonitorRetentionSeconds,
	}).Error)
}

func TestRequestErrorMonitorDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db, peer := requestErrorMonitorDatabase(t, dialect)
			t.Run("attempt replay dimensions unknown safety and log independence", func(t *testing.T) {
				resetRequestErrorMonitor(t, db)
				requestID := common.NewRequestId()
				input := model.RequestErrorMonitorInput{
					Correlation: requestID, RequestID: requestID, ChannelID: 1, ModelName: "model-a",
					Category: "upstream", Code: "upstream", StatusCode: 503, Protocol: "openai", Phase: "attempt", AttemptSequence: 1,
				}
				for i := range 22 {
					input.ChannelID, input.ModelName = i+1, fmt.Sprintf("model-%02d", i)
					input.RetryIndex, input.AttemptSequence = i, i+1
					inserted, err := model.RecordRequestErrorMonitor(t.Context(), db, input)
					require.NoError(t, err)
					require.True(t, inserted)
					inserted, err = model.RecordRequestErrorMonitor(t.Context(), peer, input)
					require.NoError(t, err)
					assert.False(t, inserted, "same callback on another connection remains one retained occurrence")
				}
				groups, err := model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{})
				require.NoError(t, err)
				require.Len(t, groups.Items, 1)
				group := groups.Items[0]
				assert.EqualValues(t, 22, group.Count)
				wantChannels := make([]int, 20)
				wantModels := make([]string, 20)
				for i := range wantChannels {
					wantChannels[i], wantModels[i] = i+1, fmt.Sprintf("model-%02d", i)
				}
				assert.Equal(t, wantChannels, group.ChannelIDs, "dimension bounds retain the first observed distinct values")
				assert.Equal(t, wantModels, group.ModelNames)
				assert.True(t, group.ChannelIDsTruncated)
				assert.True(t, group.ModelNamesTruncated)
				assert.False(t, groups.WindowTruncated)
				assert.True(t, groups.Incomplete)
				assert.False(t, groups.CaptureContinuityVerified, "optional capture has no durable uninterrupted-coverage proof")
				samples, err := model.GetRequestErrorMonitorSamples(t.Context(), db, group.Fingerprint, model.RequestErrorMonitorFilter{PageSize: 20})
				require.NoError(t, err)
				assert.EqualValues(t, 22, samples.Total)
				require.Len(t, samples.Items, 20)
				assert.Equal(t, 22, samples.Items[0].AttemptSequence)
				assert.Equal(t, requestID, samples.Items[0].RequestID)
				secondPage, err := model.GetRequestErrorMonitorSamples(t.Context(), db, group.Fingerprint, model.RequestErrorMonitorFilter{Page: 2, PageSize: 20})
				require.NoError(t, err)
				assert.Len(t, secondPage.Items, 2)
				channelID := 3
				filtered, err := model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{ChannelID: &channelID, ModelName: "model-02", Category: "upstream", StatusCode: 503})
				require.NoError(t, err)
				require.Len(t, filtered.Items, 1)
				assert.EqualValues(t, 1, filtered.Items[0].Count)
				input.RetryIndex, input.AttemptSequence, input.ChannelID = 22, 23, 1
				input.ModelName, input.Category, input.Code, input.Protocol = "https://secret.invalid/sk-test?token=credential", "provider secret", "sk-credential", "https://private.invalid"
				input.RequestID, input.StatusCode = "192.0.2.1-token-secret", -1
				inserted, err := model.RecordRequestErrorMonitor(t.Context(), db, input)
				require.NoError(t, err)
				require.True(t, inserted)
				unknown, err := model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{Category: "unknown"})
				require.NoError(t, err)
				require.Len(t, unknown.Items, 1)
				assert.Equal(t, "unknown", unknown.Items[0].Code)
				assert.Equal(t, "unknown", unknown.Items[0].Protocol)
				assert.Zero(t, unknown.Items[0].StatusCode)
				unknownSamples, err := model.GetRequestErrorMonitorSamples(t.Context(), db, unknown.Items[0].Fingerprint, model.RequestErrorMonitorFilter{})
				require.NoError(t, err)
				require.Len(t, unknownSamples.Items, 1)
				assert.Empty(t, unknownSamples.Items[0].RequestID)
				assert.Empty(t, unknownSamples.Items[0].ModelName)
				var rows []model.RequestErrorMonitorOccurrence
				require.NoError(t, db.Find(&rows).Error)
				encoded, err := common.Marshal(rows)
				require.NoError(t, err)
				for _, secret := range []string{"credential", "secret.invalid", "private.invalid", "192.0.2.1", "provider secret"} {
					assert.NotContains(t, string(encoded), secret)
				}
				// Use a separate diagnostic database, then delete its actual logs.
				// The monitor reads neither that handle nor raw error contents.
				logs, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
				require.NoError(t, err)
				logSQL, err := logs.DB()
				require.NoError(t, err)
				logSQL.SetMaxOpenConns(1)
				defer logSQL.Close()
				require.NoError(t, logs.AutoMigrate(&model.Log{}))
				require.NoError(t, logs.Create(&model.Log{Type: model.LogTypeError, RequestId: requestID, Content: "diagnostic only"}).Error)
				previousLogDB := model.LOG_DB
				model.LOG_DB = logs
				t.Cleanup(func() { model.LOG_DB = previousLogDB })
				require.NoError(t, logs.Where("1 = 1").Delete(&model.Log{}).Error)
				afterDelete, err := model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{Category: "upstream"})
				require.NoError(t, err)
				assert.Equal(t, group, afterDelete.Items[0], "diagnostic deletion does not change compact numeric summaries")
				for range 2 {
					require.NoError(t, model.MigrateRequestErrorMonitor(db))
				}
				var retained int64
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Count(&retained).Error)
				assert.EqualValues(t, 23, retained, "repeat migration preserves data and retained dedup keys")
				inserted, err = model.RecordRequestErrorMonitor(t.Context(), db, input)
				require.NoError(t, err)
				assert.False(t, inserted)
				duplicate := rows[0]
				duplicate.ID = 0
				require.Error(t, db.Create(&duplicate).Error, "repeat migration preserves occurrence uniqueness")
				channelID = 3
				filtered, err = model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{ChannelID: &channelID, ModelName: "MODEL-02"})
				require.NoError(t, err)
				assert.Empty(t, filtered.Items, "model filters preserve exact case across dialects")
				input = model.RequestErrorMonitorInput{
					Correlation: requestID, RequestID: requestID, ChannelID: 3, ModelName: "MODEL-02",
					Category: "upstream", Code: "upstream", StatusCode: 503, Protocol: "openai", Phase: "attempt",
					RetryIndex: 23, AttemptSequence: 24,
				}
				inserted, err = model.RecordRequestErrorMonitor(t.Context(), db, input)
				require.NoError(t, err)
				require.True(t, inserted)
				filtered, err = model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{ChannelID: &channelID})
				require.NoError(t, err)
				require.Len(t, filtered.Items, 1)
				assert.EqualValues(t, 2, filtered.Items[0].Count)
				assert.Equal(t, []string{"MODEL-02", "model-02"}, filtered.Items[0].ModelNames, "dimension grouping must not collapse case-distinct models")
				assert.False(t, filtered.Items[0].ModelNamesTruncated)

				paginationNow := time.Now().Unix()
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Where("category = ?", "upstream").Update("occurred_at", paginationNow-60).Error)
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Where("category = ?", "unknown").Update("occurred_at", paginationNow-30).Error)
				pageFilter := model.RequestErrorMonitorFilter{StartTimestamp: paginationNow - 120, EndTimestamp: paginationNow, PageSize: 1}
				for i, expected := range []struct {
					fingerprint string
					category    string
					statusCode  int
					code        string
					protocol    string
					count       int64
					seenAt      int64
				}{
					{unknown.Items[0].Fingerprint, "unknown", 0, "unknown", "unknown", 1, paginationNow - 30},
					{group.Fingerprint, "upstream", 503, "upstream", "openai", 23, paginationNow - 60},
				} {
					pageFilter.Page = i + 1
					page, err := model.GetRequestErrorMonitorGroups(t.Context(), db, pageFilter)
					require.NoError(t, err)
					assert.EqualValues(t, 2, page.Total, "pagination counts groups rather than occurrences")
					assert.Equal(t, i+1, page.Page)
					assert.Equal(t, 1, page.PageSize)
					require.Len(t, page.Items, 1)
					item := page.Items[0]
					assert.Equal(t, expected.fingerprint, item.Fingerprint)
					assert.Equal(t, expected.category, item.Category)
					assert.Equal(t, expected.statusCode, item.StatusCode)
					assert.Equal(t, expected.code, item.Code)
					assert.Equal(t, expected.protocol, item.Protocol)
					assert.Equal(t, "attempt", item.Phase)
					assert.Equal(t, expected.count, item.Count)
					assert.Equal(t, expected.seenAt, item.FirstSeen)
					assert.Equal(t, expected.seenAt, item.LatestSeen)
				}
				pageFilter.Page = 3
				emptyPage, err := model.GetRequestErrorMonitorGroups(t.Context(), db, pageFilter)
				require.NoError(t, err)
				assert.EqualValues(t, 2, emptyPage.Total)
				assert.Empty(t, emptyPage.Items)

				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Where("category = ?", "unknown").Update("occurred_at", paginationNow-60).Error)
				tiedFingerprints := []string{group.Fingerprint, unknown.Items[0].Fingerprint}
				if tiedFingerprints[0] > tiedFingerprints[1] {
					tiedFingerprints[0], tiedFingerprints[1] = tiedFingerprints[1], tiedFingerprints[0]
				}
				for i, fingerprint := range tiedFingerprints {
					pageFilter.Page = i + 1
					page, err := model.GetRequestErrorMonitorGroups(t.Context(), db, pageFilter)
					require.NoError(t, err)
					assert.EqualValues(t, 2, page.Total)
					require.Len(t, page.Items, 1)
					assert.Equal(t, fingerprint, page.Items[0].Fingerprint, "equal latest timestamps use fingerprint order across pages")
				}

				input.ChannelID, input.ModelName = 1, "model-00"
				input.RetryIndex, input.AttemptSequence = 24, 25
				inserted, err = model.RecordRequestErrorMonitor(t.Context(), db, input)
				require.NoError(t, err)
				require.True(t, inserted)
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).
					Where("fingerprint = ? AND channel_id = ?", group.Fingerprint, 22).
					Update("occurred_at", paginationNow-110).Error)
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).
					Where("fingerprint = ? AND attempt_sequence = ?", group.Fingerprint, 25).
					Update("occurred_at", paginationNow-10).Error)
				repeatedGroups, err := model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{
					StartTimestamp: paginationNow - 120, EndTimestamp: paginationNow, Category: "upstream",
				})
				require.NoError(t, err)
				assert.EqualValues(t, 1, repeatedGroups.Total)
				require.Len(t, repeatedGroups.Items, 1)
				expectedRepeated := group
				expectedRepeated.Count = 24
				expectedRepeated.FirstSeen, expectedRepeated.LatestSeen = paginationNow-110, paginationNow-10
				assert.Equal(t, expectedRepeated, repeatedGroups.Items[0], "interleaved repeated dimensions keep occurrence totals, timestamp extrema, labels and first-observed dimension bounds")

				if dialect == "sqlite" {
					var reversedGroups model.RequestErrorMonitorGroups
					err := db.Connection(func(conn *gorm.DB) error {
						if err := conn.Exec("PRAGMA reverse_unordered_selects = ON").Error; err != nil {
							return err
						}
						defer func() { assert.NoError(t, conn.Exec("PRAGMA reverse_unordered_selects = OFF").Error) }()
						var queryErr error
						reversedGroups, queryErr = model.GetRequestErrorMonitorGroups(t.Context(), conn, model.RequestErrorMonitorFilter{
							StartTimestamp: paginationNow - 120, EndTimestamp: paginationNow, Category: "upstream",
						})
						return queryErr
					})
					require.NoError(t, err)
					assert.Equal(t, repeatedGroups.Total, reversedGroups.Total)
					assert.Equal(t, repeatedGroups.Items, reversedGroups.Items, "reversing the SQLite scan preserves exact summaries and first-observed dimensions")
				}

				var beforeCancellation model.RequestErrorMonitorState
				require.NoError(t, db.First(&beforeCancellation, 1).Error)
				cancelled, cancel := context.WithCancel(t.Context())
				defer cancel()
				dimensionsReached := false
				const cancelDimensions = "request-monitor:cancel-dimensions"
				require.NoError(t, db.Callback().Row().After("gorm:row").Register(cancelDimensions, func(tx *gorm.DB) {
					// Cancel after the dimension cursor opens, before
					// completing any group page. No sleeps or timing assumptions.
					if tx.Statement.Table == db.NamingStrategy.TableName("RequestErrorMonitorOccurrence") &&
						len(tx.Statement.Selects) == 1 && strings.HasPrefix(tx.Statement.Selects[0], "fingerprint, channel_id, ") {
						dimensionsReached = true
						cancel()
					}
				}))
				removeCancellation := sync.OnceFunc(func() { assert.NoError(t, db.Callback().Row().Remove(cancelDimensions)) })
				t.Cleanup(removeCancellation)
				_, err = model.GetRequestErrorMonitorGroups(cancelled, db, model.RequestErrorMonitorFilter{})
				removeCancellation()
				require.True(t, dimensionsReached)
				require.ErrorIs(t, err, context.Canceled, "a cancelled dimension read cannot return a successful partial group page")
				var afterCancellation model.RequestErrorMonitorState
				require.NoError(t, db.First(&afterCancellation, 1).Error)
				assert.Equal(t, beforeCancellation, afterCancellation, "cancelled reads preserve the singleton and counters")
			})

			t.Run("strict capacity concurrent nodes and oldest eviction", func(t *testing.T) {
				resetRequestErrorMonitor(t, db)
				now := time.Now().Unix()
				// This exact-size fixture tests the public hard bound, not stress or
				// timing. Seed compact rows directly to avoid 50000 transactions.
				// Every row shares one occurred_at, so ordering, eviction and grouping
				// must follow insertion order rather than timestamp ticks.
				rows := make([]model.RequestErrorMonitorOccurrence, model.RequestErrorMonitorCapacity)
				for i := range rows {
					key := sha256.Sum256([]byte(fmt.Sprintf("capacity-fixture-%d", i)))
					rows[i] = model.RequestErrorMonitorOccurrence{
						OccurrenceKey: hex.EncodeToString(key[:]), Fingerprint: strings.Repeat("a", 64), OccurredAt: now - 60,
						Category: "upstream", Code: "upstream", StatusCode: 503, Protocol: "openai", Phase: "attempt",
						ChannelID: 17, ModelName: "capacity-model",
					}
				}
				require.NoError(t, db.CreateInBatches(&rows, 200).Error)
				require.NoError(t, db.Model(&model.RequestErrorMonitorState{}).Where("id = ?", 1).Update("retained_count", model.RequestErrorMonitorCapacity).Error)
				firstID := rows[0].ID
				// Observe inside each insertion transaction, not just after commit:
				// insertion must never transiently precede its required eviction.
				for _, handle := range []*gorm.DB{db, peer} {
					require.NoError(t, handle.Callback().Create().Before("gorm:create").Register("request_monitor_capacity_guard", func(tx *gorm.DB) {
						if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "RequestErrorMonitorOccurrence" {
							return
						}
						var count int64
						if err := tx.Session(&gorm.Session{NewDB: true}).Model(&model.RequestErrorMonitorOccurrence{}).Count(&count).Error; err != nil {
							tx.AddError(err)
						} else if count >= model.RequestErrorMonitorCapacity {
							tx.AddError(errors.New("insertion would exceed compact occurrence capacity"))
						}
					}))
				}
				t.Cleanup(func() {
					assert.NoError(t, db.Callback().Create().Remove("request_monitor_capacity_guard"))
					assert.NoError(t, peer.Callback().Create().Remove("request_monitor_capacity_guard"))
				})
				input := model.RequestErrorMonitorInput{Correlation: common.NewRequestId(), ChannelID: 1, Phase: "attempt", Category: "transport", Code: "transport", StatusCode: 502, Protocol: "openai", AttemptSequence: 1}
				start := make(chan struct{})
				errorsCh := make(chan error, 2)
				insertedCh := make(chan bool, 2)
				var workers sync.WaitGroup
				for _, handle := range []*gorm.DB{db, peer} {
					workers.Go(func() {
						<-start
						inserted, err := model.RecordRequestErrorMonitor(t.Context(), handle, input)
						insertedCh <- inserted
						errorsCh <- err
					})
				}
				close(start)
				workers.Wait()
				insertedCount := 0
				for range 2 {
					require.NoError(t, <-errorsCh)
					if <-insertedCh {
						insertedCount++
					}
				}
				assert.Equal(t, 1, insertedCount, "concurrent callback replay retains one occurrence")
				start = make(chan struct{})
				for i, handle := range []*gorm.DB{db, peer} {
					next := input
					next.AttemptSequence, next.RetryIndex = i+2, i+1
					workers.Go(func() {
						<-start
						inserted, err := model.RecordRequestErrorMonitor(t.Context(), handle, next)
						insertedCh <- inserted
						errorsCh <- err
					})
				}
				close(start)
				workers.Wait()
				for range 2 {
					require.NoError(t, <-errorsCh)
					assert.True(t, <-insertedCh, "distinct concurrent attempts with the same request ID are not collapsed")
				}
				var count int64
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Count(&count).Error)
				assert.EqualValues(t, model.RequestErrorMonitorCapacity, count)
				var first model.RequestErrorMonitorOccurrence
				assert.ErrorIs(t, db.First(&first, firstID).Error, gorm.ErrRecordNotFound, "oldest compact evidence was evicted")
				var state model.RequestErrorMonitorState
				require.NoError(t, db.First(&state, 1).Error)
				assert.Equal(t, count, state.RetainedCount)
				assert.EqualValues(t, 3, state.DiscardedTotal)
				// All writers have joined. Observe only this grouped read, then remove
				// the callbacks before running any failure-only diagnostic query.
				var groupReadStarted, lastPhaseAt, dimensionCursorReturnedAt time.Time
				var groupReadPhases []string
				var dimensionSQL string
				var dimensionVars []any
				var removeReadDiagnostics []func()
				for _, phase := range []struct {
					name     string
					register func(string, func(*gorm.DB)) error
					remove   func(string) error
				}{
					{"lock.update.before", db.Callback().Update().Before("gorm:update").Register, db.Callback().Update().Remove},
					{"lock.update.after", db.Callback().Update().After("gorm:update").Register, db.Callback().Update().Remove},
					{"state.query.before", db.Callback().Query().Before("gorm:query").Register, db.Callback().Query().Remove},
					{"state.query.after", db.Callback().Query().After("gorm:query").Register, db.Callback().Query().Remove},
					{"dimensions.row.before", db.Callback().Row().Before("gorm:row").Register, db.Callback().Row().Remove},
					{"dimensions.row.after", db.Callback().Row().After("gorm:row").Register, db.Callback().Row().Remove},
				} {
					name := "request-monitor:capacity-read:" + phase.name
					require.NoError(t, phase.register(name, func(tx *gorm.DB) {
						if tx.Statement.Schema == nil {
							return
						}
						if strings.HasPrefix(phase.name, "dimensions.") {
							if tx.Statement.Schema.Name != "RequestErrorMonitorOccurrence" ||
								len(tx.Statement.Selects) != 1 || !strings.HasPrefix(tx.Statement.Selects[0], "fingerprint, channel_id, ") {
								return
							}
						} else if tx.Statement.Schema.Name != "RequestErrorMonitorState" {
							return
						}
						phaseAt := time.Now()
						deadline, hasDeadline := tx.Statement.Context.Deadline()
						remaining := time.Duration(0)
						if hasDeadline {
							remaining = deadline.Sub(phaseAt)
						}
						groupReadPhases = append(groupReadPhases, fmt.Sprintf(
							"phase=%s since_call_start=%s since_previous_phase=%s has_deadline=%t deadline=%s remaining=%s context_error=%v operation_error=%v",
							phase.name, phaseAt.Sub(groupReadStarted), phaseAt.Sub(lastPhaseAt), hasDeadline,
							deadline.Format(time.RFC3339Nano), remaining, tx.Statement.Context.Err(), tx.Error))
						lastPhaseAt = phaseAt
						if phase.name == "dimensions.row.after" {
							// GORM has returned from QueryContext; cursor iteration has not
							// started. This boundary is not the aggregate execution time.
							dimensionCursorReturnedAt = phaseAt
							dimensionSQL = tx.Statement.SQL.String()
							dimensionVars = append([]any(nil), tx.Statement.Vars...)
						}
					}))
					remove := sync.OnceFunc(func() { assert.NoError(t, phase.remove(name)) })
					t.Cleanup(remove)
					removeReadDiagnostics = append(removeReadDiagnostics, remove)
				}
				groupReadStarted = time.Now()
				lastPhaseAt = groupReadStarted
				groups, err := model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{})
				groupReadReturnedAt := time.Now()
				for _, remove := range removeReadDiagnostics {
					remove()
				}
				if err != nil {
					t.Logf("capacity grouped read: dialect=%s elapsed=%s error=%v", dialect, groupReadReturnedAt.Sub(groupReadStarted), err)
					for _, phase := range groupReadPhases {
						t.Log(phase)
					}
					if !dimensionCursorReturnedAt.IsZero() {
						t.Logf("dimension Row callback return to grouped read return (includes cursor iteration and transaction cleanup): %s", groupReadReturnedAt.Sub(dimensionCursorReturnedAt))
					}
				}
				var plan []struct {
					ID      int
					Parent  int
					NotUsed int `gorm:"column:notused"`
					Detail  string
				}
				var explainErr error
				if dialect == "sqlite" && dimensionSQL != "" {
					// Inspect the actual full-capacity statement on both success and
					// failure, after its transaction and deadline have finished.
					explainCtx, cancelExplain := context.WithTimeout(t.Context(), 5*time.Second)
					explainErr = db.WithContext(explainCtx).Raw("EXPLAIN QUERY PLAN "+dimensionSQL, dimensionVars...).Scan(&plan).Error
					cancelExplain()
					if err != nil {
						t.Logf("SQLite dimension SQL: %s; parameters: %#v", dimensionSQL, dimensionVars)
						t.Logf("SQLite dimension EXPLAIN QUERY PLAN: error=%v rows=%+v", explainErr, plan)
					}
				}
				require.NoError(t, err)
				if dialect == "sqlite" {
					require.NotEmpty(t, dimensionSQL, "inspect the production dimension query rather than a test-only substitute")
					require.NoError(t, explainErr)
					require.NotEmpty(t, plan)
					for _, step := range plan {
						assert.NotContains(t, strings.ToUpper(step.Detail), "TEMP B-TREE", "the full-capacity dimension read must stream without temporary sorting")
					}
				}
				assert.EqualValues(t, 2, groups.Total)
				require.Len(t, groups.Items, 2)
				var groupedCount int64
				for _, group := range groups.Items {
					groupedCount += group.Count
					switch group.Category {
					case "upstream":
						assert.EqualValues(t, model.RequestErrorMonitorCapacity-3, group.Count)
						assert.Equal(t, []int{17}, group.ChannelIDs)
						assert.Equal(t, []string{"capacity-model"}, group.ModelNames)
					case "transport":
						assert.EqualValues(t, 3, group.Count)
						assert.Equal(t, []int{1}, group.ChannelIDs)
						assert.Empty(t, group.ModelNames)
					default:
						assert.Fail(t, "unexpected retained error category", "%s", group.Category)
					}
					assert.False(t, group.ChannelIDsTruncated)
					assert.False(t, group.ModelNamesTruncated)
				}
				assert.EqualValues(t, model.RequestErrorMonitorCapacity, groupedCount, "dimension deduplication cannot change occurrence totals")
				assert.True(t, groups.WindowTruncated)
				assert.True(t, groups.Incomplete)
				assert.Greater(t, groups.TruncatedUntil, groups.ObservedAt)
				require.NoError(t, db.Model(&model.RequestErrorMonitorState{}).Where("id = ?", 1).Update("discarded_total", int64(1<<53-1)).Error)
				input.AttemptSequence = 4
				_, err = model.RecordRequestErrorMonitor(t.Context(), db, input)
				require.NoError(t, err)
				require.NoError(t, db.First(&state, 1).Error)
				assert.EqualValues(t, 1<<53-1, state.DiscardedTotal)
				assert.True(t, state.DiscardedTotalSaturated, "discard counters never wrap or claim an exact overflow count")
				beforeFailure := state
				var oldest model.RequestErrorMonitorOccurrence
				require.NoError(t, db.Order("occurred_at ASC").Order("id ASC").First(&oldest).Error)
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register("request_monitor_insert_failure", func(tx *gorm.DB) {
					if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "RequestErrorMonitorOccurrence" {
						tx.AddError(errors.New("controlled compact insert failure"))
					}
				}))
				removeInsertFailure := sync.OnceFunc(func() { assert.NoError(t, db.Callback().Create().Remove("request_monitor_insert_failure")) })
				t.Cleanup(removeInsertFailure)
				input.AttemptSequence = 5
				inserted, err := model.RecordRequestErrorMonitor(t.Context(), db, input)
				require.Error(t, err)
				assert.False(t, inserted)
				removeInsertFailure()
				require.NoError(t, db.First(&state, 1).Error)
				assert.Equal(t, beforeFailure, state, "failed insertion rolls back eviction and its metadata")
				require.NoError(t, db.First(&model.RequestErrorMonitorOccurrence{}, oldest.ID).Error)
			})

			t.Run("rolling expiry bounded cleanup and retained-only dedup", func(t *testing.T) {
				resetRequestErrorMonitor(t, db)
				input := model.RequestErrorMonitorInput{Correlation: common.NewRequestId(), Category: "upstream", StatusCode: 500, Code: "upstream", Phase: "attempt", Protocol: "openai"}
				_, err := model.RecordRequestErrorMonitor(t.Context(), db, input)
				require.NoError(t, err)
				now := time.Now().Unix()
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Where("1 = 1").Update("occurred_at", now-model.RequestErrorMonitorRetentionSeconds-1).Error)
				groups, err := model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{})
				require.NoError(t, err)
				assert.Empty(t, groups.Items, "reads exclude expired rows even before a scheduled physical delete")
				for i := range 2 {
					row := model.RequestErrorMonitorOccurrence{
						OccurrenceKey: fmt.Sprintf("%064x", i+1), Fingerprint: strings.Repeat("a", 64),
						OccurredAt: now - model.RequestErrorMonitorRetentionSeconds - 1,
					}
					require.NoError(t, db.Create(&row).Error)
				}
				require.NoError(t, db.Model(&model.RequestErrorMonitorState{}).Where("id = ?", 1).Update("retained_count", 3).Error)
				deleted, err := model.ExpireRequestErrorMonitor(t.Context(), db, 1)
				require.NoError(t, err)
				assert.EqualValues(t, 1, deleted)
				var remaining int64
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Count(&remaining).Error)
				assert.EqualValues(t, 2, remaining, "one cleanup transaction honors its requested batch limit")
				deleted, err = model.ExpireRequestErrorMonitor(t.Context(), peer, 500)
				require.NoError(t, err)
				assert.EqualValues(t, 2, deleted)
				deleted, err = model.ExpireRequestErrorMonitor(t.Context(), peer, 1)
				require.NoError(t, err)
				assert.Zero(t, deleted)
				inserted, err := model.RecordRequestErrorMonitor(t.Context(), peer, input)
				require.NoError(t, err)
				assert.True(t, inserted, "no historical exactly-once claim after evidence expiry")
				var state model.RequestErrorMonitorState
				require.NoError(t, db.First(&state, 1).Error)
				assert.EqualValues(t, 1, state.RetainedCount)
				assert.Zero(t, state.DiscardedTotal, "ordinary retention is not capacity loss")
				_, err = model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{StartTimestamp: now - model.RequestErrorMonitorRetentionSeconds - 1})
				assert.ErrorIs(t, err, model.ErrRequestErrorMonitorInput)
				_, err = model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{Category: "provider prose"})
				assert.ErrorIs(t, err, model.ErrRequestErrorMonitorInput)
				_, err = model.GetRequestErrorMonitorGroups(t.Context(), db, model.RequestErrorMonitorFilter{PageSize: 101})
				assert.ErrorIs(t, err, model.ErrRequestErrorMonitorInput)
				_, err = model.GetRequestErrorMonitorSamples(t.Context(), db, strings.Repeat("a", 64), model.RequestErrorMonitorFilter{PageSize: 21})
				assert.ErrorIs(t, err, model.ErrRequestErrorMonitorInput)
			})

			t.Run("real capture switch exclusions callback identity and safe GET", func(t *testing.T) {
				resetRequestErrorMonitor(t, db)
				previousCapture := constant.ErrorLogEnabled
				t.Cleanup(func() { constant.ErrorLogEnabled = previousCapture })
				constant.ErrorLogEnabled = false
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				apiErr := types.WithOpenAIError(types.OpenAIError{Message: "promotion https://secret.invalid sk-credential contact 1234", Code: "untrusted-code", Type: "untrusted-type"}, 403)
				require.NoError(t, service.CaptureRequestErrorMonitor(c, 0, apiErr, nil))
				constant.ErrorLogEnabled = true
				excluded := types.NewError(errors.New("not recorded"), types.ErrorCodeBadRequestBody, types.ErrOptionWithNoRecordErrorLog())
				require.NoError(t, service.CaptureRequestErrorMonitor(c, 0, excluded, nil))
				var count int64
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Count(&count).Error)
				assert.Zero(t, count)
				require.NoError(t, service.CaptureRequestErrorMonitor(c, 0, apiErr, nil))
				require.NoError(t, service.CaptureRequestErrorMonitor(c, 0, apiErr, nil))
				var rows []model.RequestErrorMonitorOccurrence
				require.NoError(t, db.Find(&rows).Error)
				require.Len(t, rows, 1)
				assert.True(t, strings.HasPrefix(rows[0].RequestID, "mon-"), "missing correlation is created and reused before callback replay")
				assert.Equal(t, "permission", rows[0].Category)
				assert.Equal(t, "permission", rows[0].Code)
				channel := model.Channel{Name: "monitor fixture", Key: "credential-must-not-be-copied", Models: "model-a,model-b", Status: 1, Type: 1}
				require.NoError(t, db.Create(&channel).Error)
				policy := service.RequestPolicy(c)
				policy.BeginAttempt(&channel, "default")
				info := &relaycommon.RelayInfo{RequestId: common.NewRequestId(), OriginModelName: "model-a", RelayFormat: types.RelayFormatOpenAI}
				require.NoError(t, service.CaptureRequestErrorMonitor(c, channel.Id, apiErr, info))
				require.NoError(t, service.CaptureRequestErrorMonitor(c, channel.Id, apiErr, info))
				policy.BeginAttempt(&channel, "default")
				info.RetryIndex = 1
				require.NoError(t, service.CaptureRequestErrorMonitor(c, channel.Id, apiErr, info))
				quota := types.WithOpenAIError(types.OpenAIError{Message: "never store this quota prose", Code: "insufficient_quota"}, 429)
				policy.BeginAttempt(&channel, "default")
				info.RetryIndex = 2
				require.NoError(t, service.CaptureRequestErrorMonitor(c, channel.Id, quota, info))
				require.NoError(t, db.Order("id").Find(&rows).Error)
				require.Len(t, rows, 4)
				assert.Equal(t, "model-a", rows[1].ModelName)
				assert.Equal(t, 1, rows[1].AttemptSequence)
				assert.Equal(t, 2, rows[2].AttemptSequence)
				assert.Equal(t, "quota", rows[3].Category)
				encoded, err := common.Marshal(rows)
				require.NoError(t, err)
				for _, secret := range []string{"promotion", "secret.invalid", "sk-credential", "contact", "untrusted-code", "untrusted-type", "never store", "credential-must-not-be-copied"} {
					assert.NotContains(t, string(encoded), secret)
				}
				cancelled, _ := gin.CreateTestContext(httptest.NewRecorder())
				cancelledContext, cancel := context.WithCancel(t.Context())
				cancel()
				cancelled.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(cancelledContext)
				originalError := *apiErr
				require.EqualError(t, service.CaptureRequestErrorMonitor(cancelled, channel.Id, apiErr, info), "request error monitor capture failed")
				assert.Equal(t, originalError, *apiErr, "monitor failure leaves retry, accounting and diagnostic error input untouched")
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Count(&count).Error)
				assert.EqualValues(t, 4, count, "a cancelled capture does not retain an occurrence")
				for _, test := range []struct {
					name        string
					query       string
					role        int
					token       bool
					noSession   bool
					status      int
					samples     bool
					fingerprint string
					wantSamples int
					wantTotal   int64
				}{
					{name: "admin session", role: common.RoleAdminUser, status: 200},
					{name: "ordinary user", role: common.RoleCommonUser, status: 403},
					{name: "PAT rejected", role: common.RoleAdminUser, token: true, status: 403},
					{name: "no session", role: common.RoleAdminUser, noSession: true, status: 403},
					{name: "negative page", query: "?page=-1", role: common.RoleAdminUser, status: 400},
					{name: "explicit zero", query: "?page_size=0", role: common.RoleAdminUser, status: 400},
					{name: "duplicate filter", query: "?status_code=403&status_code=429", role: common.RoleAdminUser, status: 400},
					{name: "unknown category", query: "?category=provider-text", role: common.RoleAdminUser, status: 400},
					{name: "bad status", query: "?status_code=600", role: common.RoleAdminUser, status: 400},
					{name: "zero channel", query: "?channel_id=0", role: common.RoleAdminUser, status: 400},
					{name: "secret model filter", query: "?model_name=sk-credential", role: common.RoleAdminUser, status: 400},
					{name: "unknown query", query: "?request_id=secret", role: common.RoleAdminUser, status: 400},
					{name: "empty filter", query: "?category=", role: common.RoleAdminUser, status: 400},
					{name: "overflow page", query: "?page=9223372036854775808", role: common.RoleAdminUser, status: 400},
					{name: "noncanonical page", query: "?page=01", role: common.RoleAdminUser, status: 400},
					{name: "expired window", query: "?start_timestamp=1", role: common.RoleAdminUser, status: 400},
					{name: "future window", query: "?end_timestamp=9223372036854775807", role: common.RoleAdminUser, status: 400},
					{name: "samples admin session", query: fmt.Sprintf("?page_size=1&channel_id=%d&model_name=model-a&status_code=403", channel.Id), role: common.RoleAdminUser, status: 200, samples: true, wantSamples: 1, wantTotal: 2},
					{name: "samples ordinary user", role: common.RoleCommonUser, status: 403, samples: true},
					{name: "samples PAT rejected", role: common.RoleAdminUser, token: true, status: 403, samples: true},
					{name: "samples no session", role: common.RoleAdminUser, noSession: true, status: 403, samples: true},
					{name: "samples invalid fingerprint", role: common.RoleAdminUser, status: 400, samples: true, fingerprint: "invalid"},
					{name: "samples uppercase fingerprint", role: common.RoleAdminUser, status: 400, samples: true, fingerprint: strings.Repeat("A", 64)},
					{name: "samples unknown fingerprint", role: common.RoleAdminUser, status: 200, samples: true, fingerprint: strings.Repeat("0", 64)},
					{name: "samples bounded page", query: "?page_size=21", role: common.RoleAdminUser, status: 400, samples: true},
					{name: "samples invalid category", query: "?category=provider-text", role: common.RoleAdminUser, status: 400, samples: true},
					{name: "samples duplicate filter", query: "?status_code=403&status_code=429", role: common.RoleAdminUser, status: 400, samples: true},
				} {
					t.Run(test.name, func(t *testing.T) {
						recorder := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(recorder)
						path := "/api/log/errors"
						if test.samples {
							fingerprint := test.fingerprint
							if fingerprint == "" {
								fingerprint = rows[1].Fingerprint
							}
							c.Params = gin.Params{{Key: "fingerprint", Value: fingerprint}}
							path += "/" + fingerprint
						}
						c.Request = httptest.NewRequest(http.MethodGet, path+test.query, nil)
						c.Set("id", 1)
						c.Set("role", test.role)
						if !test.noSession {
							c.Set("session_id", "test-session")
						}
						c.Set("auth_version", int64(1))
						c.Set("session_version", int64(1))
						c.Set("use_access_token", test.token)
						if test.samples {
							controller.GetRequestErrorMonitorSamples(c)
						} else {
							controller.GetRequestErrorMonitorGroups(c)
						}
						assert.Equal(t, test.status, recorder.Code)
						assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
						if test.status == 200 && test.samples {
							var response struct {
								Success bool                             `json:"success"`
								Data    model.RequestErrorMonitorSamples `json:"data"`
							}
							body := recorder.Body.Bytes()
							require.NoError(t, common.Unmarshal(body, &response))
							assert.True(t, response.Success)
							assert.Len(t, response.Data.Items, test.wantSamples)
							assert.Equal(t, test.wantTotal, response.Data.Total)
							assert.True(t, response.Data.CaptureEnabled)
							assert.NotContains(t, string(body), `"log_id"`, "samples contain correlation evidence rather than invented diagnostic rows")
							if len(response.Data.Items) > 0 {
								assert.Equal(t, rows[0].RequestID, response.Data.Items[0].RequestID, "attempts keep their initial frozen correlation")
								assert.Equal(t, "model-a", response.Data.Items[0].ModelName)
							}
						} else if test.status == 200 {
							var response struct {
								Success bool                            `json:"success"`
								Data    model.RequestErrorMonitorGroups `json:"data"`
							}
							require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
							assert.True(t, response.Success)
							assert.True(t, response.Data.CaptureEnabled)
							assert.EqualValues(t, 604800, response.Data.RetentionSeconds)
							assert.Equal(t, 50000, response.Data.Capacity)
						}
					})
				}
				t.Run("unavailable primary store", func(t *testing.T) {
					model.DB = nil
					defer func() { model.DB = db }()
					for _, samples := range []bool{false, true} {
						recorder := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(recorder)
						c.Request = httptest.NewRequest(http.MethodGet, "/api/log/errors", nil)
						c.Set("id", 1)
						c.Set("role", common.RoleAdminUser)
						c.Set("session_id", "test-session")
						c.Set("auth_version", int64(1))
						c.Set("session_version", int64(1))
						if samples {
							c.Params = gin.Params{{Key: "fingerprint", Value: rows[1].Fingerprint}}
							controller.GetRequestErrorMonitorSamples(c)
						} else {
							controller.GetRequestErrorMonitorGroups(c)
						}
						assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
						assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
					}
				})
				constant.ErrorLogEnabled = false
				recorder := httptest.NewRecorder()
				c, _ = gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodGet, "/api/log/errors", nil)
				c.Set("id", 1)
				c.Set("role", common.RoleAdminUser)
				c.Set("session_id", "test-session")
				c.Set("auth_version", int64(1))
				c.Set("session_version", int64(1))
				controller.GetRequestErrorMonitorGroups(c)
				require.Equal(t, 200, recorder.Code)
				var response struct {
					Data model.RequestErrorMonitorGroups `json:"data"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
				assert.False(t, response.Data.CaptureEnabled)
				assert.True(t, response.Data.Incomplete)
				assert.NotEmpty(t, response.Data.Items, "disabling capture does not erase retained evidence")
			})
		})
	}
}
