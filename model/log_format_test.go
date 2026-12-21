package model

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	sqlmysql "github.com/go-sql-driver/mysql"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/clickhouse"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

func TestLogRequestDetailStorageDatabaseMatrix(t *testing.T) {
	runRequestLogStorageMatrix(t, func(t *testing.T, db *gorm.DB, upgrade bool) {
		t.Setenv(requestContentCompressionEnv, "true")
		require.NoError(t, DB.AutoMigrate(&Task{}))
		versionQuery := "SELECT version()"
		if common.UsingLogDatabase(common.DatabaseTypeSQLite) {
			versionQuery = "SELECT sqlite_version()"
		}
		var version string
		require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
		t.Logf("log store: %s %s", common.LogDatabaseType(), version)

		// Log's schema/tags are unchanged from custom-20261118-9b21c12.
		// Upgrade fixtures use that schema and data before either new table.
		legacy := Log{UserId: logFilterTestUser, RequestId: common.NewRequestId(), CreatedAt: 1002, Type: LogTypeConsume, Other: `{"admin_info":{"legacy":true}}`}
		var originalIndexes []gorm.Index
		if upgrade {
			if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
			} else {
				require.NoError(t, db.AutoMigrate(&Log{}))
				var err error
				originalIndexes, err = db.Migrator().GetIndexes(&Log{})
				require.NoError(t, err)
			}
			require.NoError(t, db.Create(&legacy).Error)
		}
		require.NoError(t, migrateLOGDB())
		require.NoError(t, migrateLOGDB(), "fresh and upgrade migration must both be idempotent")
		if upgrade {
			var retained []Log
			require.NoError(t, db.Where("request_id = ?", legacy.RequestId).Find(&retained).Error)
			require.Len(t, retained, 1)
			assert.Equal(t, legacy.Other, retained[0].Other)
		}
		for _, index := range originalIndexes {
			assert.True(t, db.Migrator().HasIndex(&Log{}, index.Name()), "released log index %s must survive", index.Name())
		}
		ctx := t.Context()
		payload, err := common.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": strings.Repeat("original ", 10000)}}})
		require.NoError(t, err)
		snapshot := &common.RequestContentSnapshot{
			Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: logFilterTestUser,
			SubmitNodeName: "hk01", CreatedAt: 1000, Status: "recorded", Payload: payload, CapturedBytes: len(payload),
		}
		t.Cleanup(func() {
			if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				assert.NoError(t, db.Exec("ALTER TABLE log_request_details DELETE WHERE ref = ? SETTINGS mutations_sync = 1", snapshot.Ref).Error)
			} else {
				assert.NoError(t, db.Where("ref = ?", snapshot.Ref).Delete(&LogRequestDetail{}).Error)
			}
			assert.NoError(t, DB.Where("ref = ?", snapshot.Ref).Delete(&LogRequestContentProtection{}).Error)
		})

		writeLog := func(logType int) func(*gorm.DB, error) error {
			return func(logDB *gorm.DB, detailErr error) error {
				if !assert.NoError(t, detailErr) {
					return detailErr
				}
				log := Log{UserId: snapshot.UserID, RequestId: snapshot.RequestID, CreatedAt: 1001, Type: logType}
				linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
				other := NewLogOther()
				other.SetAdmin("request_content", requestContentLogLink{RequestContentMetadata: common.RequestContentMetadata{Ref: snapshot.Ref, Status: snapshot.Status}, LinkID: linkID})
				log.Other = other.JSONString()
				return logDB.Create(&log).Error
			}
		}
		require.NoError(t, WithLogRequestDetail(ctx, snapshot, writeLog(LogTypeError)))
		var persisted struct{ Payload string }
		require.NoError(t, db.Model(&LogRequestDetail{}).Where("ref = ?", snapshot.Ref).Take(&persisted).Error)
		assert.True(t, strings.HasPrefix(persisted.Payload, requestContentCompressionPrefix), "enabled writes must actually persist compressed content")
		assert.LessOrEqual(t, len(persisted.Payload), len(payload)-(len(payload)+7)/8, "include the marker and base64 overhead in the storage benefit")
		// Disabling new encoding must not break historical compressed reads.
		t.Setenv(requestContentCompressionEnv, "false")
		stored, err := GetLogRequestDetail(ctx, snapshot.Ref)
		require.NoError(t, err)
		assert.Equal(t, string(payload), string(stored.Payload))
		assert.Equal(t, len(payload), stored.CapturedBytes)
		assert.Equal(t, snapshot.Truncated, stored.Truncated)
		assert.Equal(t, "hk01", stored.SubmitNodeName)
		encoded, err := common.Marshal(stored)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, common.Unmarshal(encoded, &decoded))
		assert.IsType(t, map[string]any{}, decoded["payload"])

		t.Run("plaintext_history_and_disabled_writes", func(t *testing.T) {
			t.Setenv(requestContentCompressionEnv, "false")
			plain := *snapshot
			plain.Ref, plain.RequestID = common.GetUUID(), common.NewRequestId()
			plain.CreatedAt = 3000
			t.Cleanup(func() {
				assert.NoError(t, deleteRequestContentDetail(db, plain.Ref))
				assert.NoError(t, DB.Where("ref = ?", plain.Ref).Delete(&LogRequestContentProtection{}).Error)
			})
			require.NoError(t, WithLogRequestDetail(t.Context(), &plain, func(logDB *gorm.DB, detailErr error) error {
				if detailErr != nil {
					return detailErr
				}
				linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
				other := NewLogOther()
				other.SetAdmin("request_content", requestContentLogLink{
					RequestContentMetadata: common.RequestContentMetadata{Ref: plain.Ref, Status: plain.Status}, LinkID: linkID,
				})
				return logDB.Create(&Log{UserId: plain.UserID, RequestId: plain.RequestID,
					CreatedAt: 3001, Type: LogTypeConsume, Other: other.JSONString()}).Error
			}))
			var raw struct{ Payload string }
			require.NoError(t, db.Model(&LogRequestDetail{}).Where("ref = ?", plain.Ref).Take(&raw).Error)
			assert.Equal(t, string(payload), raw.Payload, "the false flag must persist the legacy JSON representation")
			t.Setenv(requestContentCompressionEnv, "true")
			// A smaller current capture budget must not invalidate historical rows.
			t.Setenv("REQUEST_CONTENT_LOG_MAX_BYTES", "256")
			legacy, err := GetLogRequestDetail(t.Context(), plain.Ref)
			require.NoError(t, err)
			assert.Equal(t, string(payload), string(legacy.Payload))
			assert.Equal(t, len(payload), legacy.CapturedBytes)
			encoded, err := common.Marshal(legacy)
			require.NoError(t, err)
			var response struct {
				Payload map[string]any `json:"payload"`
			}
			require.NoError(t, common.Unmarshal(encoded, &response))
			assert.Contains(t, response.Payload, "messages")
			stillCompressed, err := GetLogRequestDetail(t.Context(), snapshot.Ref)
			require.NoError(t, err, "the lower current capture limit must also preserve compressed history")
			assert.Equal(t, string(payload), string(stillCompressed.Payload))
		})

		// Later attempts and async settlement reuse the immutable original.
		restored := *snapshot
		restored.Payload = nil
		require.NoError(t, WithLogRequestDetail(ctx, &restored, writeLog(LogTypeConsume)))
		var copies int64
		require.NoError(t, db.Model(&LogRequestDetail{}).Where("ref = ?", snapshot.Ref).Count(&copies).Error)
		assert.Equal(t, int64(1), copies)
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			require.NoError(t, db.Exec("ALTER TABLE logs DELETE WHERE request_id = ? AND type = ? SETTINGS mutations_sync = 1", snapshot.RequestID, LogTypeError).Error)
		} else {
			require.NoError(t, db.Where("request_id = ? AND type = ?", snapshot.RequestID, LogTypeError).Delete(&Log{}).Error)
		}
		require.NoError(t, CleanupLogRequestDetails(ctx, 2000, 100))
		_, err = GetLogRequestDetail(ctx, snapshot.Ref)
		require.NoError(t, err, "the surviving success must keep retry content")

		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			require.NoError(t, db.Exec("ALTER TABLE logs DELETE WHERE request_id = ? SETTINGS mutations_sync = 1", snapshot.RequestID).Error)
		} else {
			require.NoError(t, db.Where("request_id = ?", snapshot.RequestID).Delete(&Log{}).Error)
		}
		_, err = GetLogRequestDetail(ctx, snapshot.Ref)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound, "unlinked content must not be served before physical cleanup")
		require.NoError(t, CleanupLogRequestDetails(ctx, 2000, 100))
		require.NoError(t, db.Model(&LogRequestDetail{}).Where("ref = ?", snapshot.Ref).Count(&copies).Error)
		assert.Zero(t, copies)
		called := false
		require.NoError(t, WithLogRequestDetail(ctx, &restored, func(logDB *gorm.DB, detailErr error) error {
			called = true
			assert.Error(t, detailErr, "a metadata-only task must not recreate a blank recorded body")
			return nil
		}))
		assert.True(t, called, "diagnostic failure cannot suppress the business-log callback")

		t.Run("cleanup_during_link_commit", func(t *testing.T) {
			// A second connection observes the committed pending intent while
			// the writer is paused before inserting its remote log. Shared-store
			// transactions expose neither payload nor link until their commit.
			pool, err := DB.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(2)
			defer pool.SetMaxOpenConns(1)
			inflight := *snapshot
			inflight.Ref, inflight.RequestID = common.GetUUID(), common.NewRequestId()
			entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			var releaseOnce sync.Once
			t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
			go func() {
				done <- WithLogRequestDetail(t.Context(), &inflight, func(logDB *gorm.DB, detailErr error) error {
					if detailErr != nil {
						return detailErr
					}
					close(entered)
					select {
					case <-release:
					case <-logDB.Statement.Context.Done():
						return logDB.Statement.Context.Err()
					}
					linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
					other := NewLogOther()
					other.SetAdmin("request_content", requestContentLogLink{
						RequestContentMetadata: common.RequestContentMetadata{Ref: inflight.Ref, Status: inflight.Status}, LinkID: linkID,
					})
					return logDB.Create(&Log{UserId: inflight.UserID, RequestId: inflight.RequestID,
						CreatedAt: 1001, Type: LogTypeConsume, Other: other.JSONString()}).Error
				})
			}()
			select {
			case <-entered:
			case err := <-done:
				require.NoError(t, err)
				t.Fatal("log callback was not reached")
			}
			err = CleanupLogRequestDetails(t.Context(), 2000, 100)
			releaseOnce.Do(func() { close(release) })
			require.NoError(t, <-done)
			require.NoError(t, err)
			require.NoError(t, CleanupLogRequestDetails(t.Context(), 2000, 100))
			stored, err := GetLogRequestDetail(t.Context(), inflight.Ref)
			require.NoError(t, err, "cleanup cannot delete content being linked or its later surviving log")
			assert.Equal(t, string(inflight.Payload), string(stored.Payload))
		})

		t.Run("metadata_only_task", func(t *testing.T) {
			snapshot := *snapshot
			snapshot.Ref, snapshot.RequestID = common.GetUUID(), common.NewRequestId()
			t.Cleanup(func() {
				assert.NoError(t, deleteRequestContentDetail(db, snapshot.Ref))
				assert.NoError(t, DB.Where("ref = ?", snapshot.Ref).Delete(&LogRequestContentProtection{}).Error)
			})
			require.NoError(t, WithLogRequestDetail(t.Context(), &snapshot, func(_ *gorm.DB, detailErr error) error { return detailErr }))
			metadataOnly := snapshot
			metadataOnly.Payload = nil
			task := Task{TaskID: common.GetUUID(), UserId: snapshot.UserID, Platform: "diagnostic_test", Status: TaskStatusSuccess,
				PrivateData: TaskPrivateData{BudgetPending: true}}
			t.Cleanup(func() { assert.NoError(t, DB.Where("task_id = ?", task.TaskID).Delete(&Task{}).Error) })
			require.NoError(t, InsertTaskWithRequestContent(t.Context(), &task, &metadataOnly))
			var stored Task
			require.NoError(t, DB.Where("task_id = ?", task.TaskID).Take(&stored).Error)
			require.NotNil(t, stored.PrivateData.RequestContent)
			assert.Equal(t, snapshot.Ref, stored.PrivateData.RequestContent.Ref)
			// The grace period has elapsed; a terminal task with durable
			// settlement intent still pins its original prompt.
			require.NoError(t, DB.Model(&task).UpdateColumn("updated_at", 1001).Error)
			require.NoError(t, CleanupLogRequestDetails(t.Context(), 2000, 100))
			var count int64
			require.NoError(t, db.Model(&LogRequestDetail{}).Where("ref = ?", snapshot.Ref).Count(&count).Error)
			assert.EqualValues(t, 1, count)
			task.PrivateData.BudgetPending = false
			require.NoError(t, DB.Model(&task).UpdateColumn("private_data", task.PrivateData).Error)
			require.NoError(t, CleanupLogRequestDetails(t.Context(), 2000, 100))
			require.NoError(t, db.Model(&LogRequestDetail{}).Where("ref = ?", snapshot.Ref).Count(&count).Error)
			assert.Zero(t, count)
		})
	})
}

func TestLogRequestDetailRetentionDatabaseMatrix(t *testing.T) {
	runRequestLogStorageMatrix(t, func(t *testing.T, db *gorm.DB, upgrade bool) {
		require.NoError(t, DB.AutoMigrate(&Task{}))
		legacy := Log{UserId: logFilterTestUser, RequestId: common.NewRequestId(), CreatedAt: 1002, Type: LogTypeConsume, Other: `{"admin_info":{"legacy":true}}`}
		if upgrade {
			// Same unchanged Log schema as the existing released-upgrade
			// fixture; seed it before initializing request-content storage.
			if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
			} else {
				require.NoError(t, db.AutoMigrate(&Log{}))
			}
			require.NoError(t, db.Create(&legacy).Error)
		}
		require.NoError(t, migrateLOGDB())
		require.NoError(t, migrateLOGDB())
		var version string
		query := "SELECT version()"
		if common.UsingLogDatabase(common.DatabaseTypeSQLite) {
			query = "SELECT sqlite_version()"
		}
		require.NoError(t, db.Raw(query).Scan(&version).Error)
		t.Logf("retention log store: %s %s, upgrade=%t", common.LogDatabaseType(), version, upgrade)
		if upgrade {
			var retained []Log
			require.NoError(t, db.Where("request_id = ?", legacy.RequestId).Find(&retained).Error)
			require.Len(t, retained, 1)
			assert.Equal(t, legacy.Other, retained[0].Other)
		}
		for _, guard := range []string{"none", "writer", "task", "pending"} {
			t.Run(guard, func(t *testing.T) {
				snapshot := &common.RequestContentSnapshot{
					Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: logFilterTestUser,
					CreatedAt: 1000, Status: common.RequestContentStatusRecorded, Payload: []byte(`{"prompt":"retained original"}`),
				}
				require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
					if detailErr != nil {
						return detailErr
					}
					linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
					other := NewLogOther()
					other.SetAdmin("request_content", requestContentLogLink{RequestContentMetadata: common.RequestContentMetadata{Ref: snapshot.Ref, Status: snapshot.Status}, LinkID: linkID})
					return logDB.Create(&Log{UserId: snapshot.UserID, RequestId: snapshot.RequestID, CreatedAt: 1001, Type: LogTypeConsume, Other: other.JSONString()}).Error
				}))
				switch guard {
				case "writer":
					require.NoError(t, DB.Model(&LogRequestContentProtection{}).Where("ref = ?", snapshot.Ref).Update("writer_until", common.GetTimestamp()+300).Error)
				case "task":
					taskID := common.GetUUID()
					require.NoError(t, DB.Create(&Task{TaskID: taskID, UserId: snapshot.UserID, Platform: "retention", Status: TaskStatusSubmitted,
						PrivateData: TaskPrivateData{RequestContent: &TaskRequestContent{Ref: snapshot.Ref, RequestID: snapshot.RequestID}}}).Error)
					require.NoError(t, DB.Model(&LogRequestContentProtection{}).Where("ref = ?", snapshot.Ref).Updates(map[string]any{"task_id": taskID, "task_platform": "retention"}).Error)
				case "pending":
					require.NoError(t, DB.Model(&LogRequestContentProtection{}).Where("ref = ?", snapshot.Ref).Updates(map[string]any{"phase": requestContentPhaseLinkPending, "holder_id": "uncertain-link", "lease_until": 0}).Error)
				}
				require.NoError(t, ExpireLogRequestDetails(t.Context(), 1000, 1), "cutoff is exclusive")
				_, err := GetLogRequestDetail(t.Context(), snapshot.Ref)
				require.NoError(t, err)
				require.NoError(t, ExpireLogRequestDetails(t.Context(), 2000, 1))
				var logs, contents int64
				require.NoError(t, db.Model(&Log{}).Where("request_id = ?", snapshot.RequestID).Count(&logs).Error)
				require.NoError(t, db.Model(&LogRequestDetail{}).Where("ref = ?", snapshot.Ref).Count(&contents).Error)
				assert.EqualValues(t, 1, logs, "content retention must preserve the usage log")
				if guard != "none" {
					assert.EqualValues(t, 1, contents, "live writers, active tasks and uncertain operations pin content")
					return
				}
				assert.Zero(t, contents)
				_, err = GetLogRequestDetail(t.Context(), snapshot.Ref)
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
				require.NoError(t, ExpireLogRequestDetails(t.Context(), 2000, 1), "expiry is idempotent")
				require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(_ *gorm.DB, detailErr error) error {
					assert.Error(t, detailErr, "a delayed snapshot cannot resurrect expired content")
					return nil
				}))
			})
		}
		// Relational DELETE must respect its bound on PostgreSQL as well as
		// MySQL/SQLite; uncertified ClickHouse broad mutation remains paused.
		require.NoError(t, MigrateUsageStatistics(DB))
		require.NoError(t, MigrateUsageEventBackfill(DB))
		for range 5 {
			require.NoError(t, db.Create(&Log{UserId: logFilterTestUser, RequestId: common.NewRequestId(), CreatedAt: 500, Type: LogTypeError}).Error)
		}
		deletedTotal := int64(0)
		for range 6 {
			deleted, err := DeleteOldLogBatch(t.Context(), 600, 2)
			if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				require.ErrorIs(t, err, ErrUsageStatisticsNotReady, "broad cleanup stays paused without a no-late-write fence")
				assert.Zero(t, deleted)
				break
			}
			require.NoError(t, err)
			deletedTotal += deleted
			if deleted == 0 {
				break
			}
			assert.LessOrEqual(t, deleted, int64(2))
		}
		remaining, err := CountOldLog(t.Context(), 600)
		require.NoError(t, err)
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			assert.EqualValues(t, 5, remaining, "an application guard does not fence native TTL or external deletion")
		} else {
			assert.EqualValues(t, 5, deletedTotal)
			assert.Zero(t, remaining, "repeated bounded batches leave no old rows behind")
		}
		for _, table := range GetLogStorageTables(t.Context()) {
			if common.UsingLogDatabase(common.DatabaseTypeSQLite) {
				assert.Nil(t, table.Bytes, "SQLite without cheap per-table metadata reports unknown")
			} else if !IsMainDatabaseLogStorageTable(table.Name) {
				require.NotNil(t, table.Bytes, "metadata must be available with fixture privileges")
				assert.GreaterOrEqual(t, *table.Bytes, int64(0))
			}
		}
	})
}

// TestLogStorageTableStoreOnIndependentLogDatabase pins the store a table's
// metadata query runs on when the primary and log databases share a dialect.
// An independent deployment sets both Database fields to the same type, so only
// the table name can decide between the payload store and the primary.
func TestLogStorageTableStoreOnIndependentLogDatabase(t *testing.T) {
	main := openRequestLogSQLite(t)
	logs := openRequestLogSQLite(t)
	require.NoError(t, main.AutoMigrate(&LogRequestContentProtection{}, &UsageEventArchiveHour{}))
	require.NoError(t, logs.AutoMigrate(&Log{}, &LogRequestDetail{}, &LogRequestManifest{}, &LogRequestChunkRef{}, &LogRequestBlob{}))
	useRequestLogTestStores(t, main, logs, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)

	require.Equal(t, string(common.DatabaseTypeSQLite), string(common.MainDatabaseType()))
	require.Equal(t, string(common.DatabaseTypeSQLite), string(common.LogDatabaseType()))

	for _, name := range []string{"logs", "log_request_details", "log_request_manifests", "log_request_chunk_refs", "log_request_blobs"} {
		store, _ := logStorageTableStore(name)
		assert.Same(t, logs, store, "%s belongs to the log database even when both stores share a dialect", name)
	}
	for _, name := range []string{"log_request_content_protections", "usage_events", "usage_event_archive_hours", "usage_legacy_acknowledgements"} {
		store, _ := logStorageTableStore(name)
		assert.Same(t, main, store, "%s belongs to the primary database", name)
	}

	// The reported Database labels still describe each table's owning store,
	// so an independent deployment can tell them apart in the settings UI.
	for _, table := range GetLogStorageTables(t.Context()) {
		want := string(common.LogDatabaseType())
		if IsMainDatabaseLogStorageTable(table.Name) {
			want = string(common.MainDatabaseType())
		}
		assert.Equal(t, want, table.Database, "%s database label", table.Name)
		assert.Nil(t, table.Bytes, "SQLite reports unknown table sizes")
	}
}

func TestLogRequestDetailCapacityDatabaseMatrix(t *testing.T) {
	runRequestLogStorageMatrix(t, func(t *testing.T, db *gorm.DB, upgrade bool) {
		require.NoError(t, DB.AutoMigrate(&Task{}))
		if upgrade {
			legacy := Log{UserId: logFilterTestUser, RequestId: common.NewRequestId(), CreatedAt: 1000, Type: LogTypeError}
			if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				require.NoError(t, db.Exec(clickHouseLogCreateTableSQL(0)).Error)
			} else {
				require.NoError(t, db.AutoMigrate(&Log{}))
			}
			require.NoError(t, db.Create(&legacy).Error)
		}
		require.NoError(t, migrateLOGDB())
		require.NoError(t, migrateLOGDB())
		used, err := logRequestCapacityUsage(t.Context())
		require.NoError(t, err)
		assert.Zero(t, used, "an empty payload store measures zero, not unavailable")
		now := common.GetTimestamp()
		var details []LogRequestDetail
		var protections []LogRequestContentProtection
		for _, row := range []struct {
			ref    string
			at     int64
			writer int64
			phase  string
		}{
			{"00000000000000000000000000000001", 100, now + 300, requestContentPhaseReady},
			{"00000000000000000000000000000002", 200, 0, requestContentPhaseReady},
			{"00000000000000000000000000000003", 200, 0, requestContentPhaseReady},
			{"00000000000000000000000000000004", 300, 0, requestContentPhaseReady},
			{"00000000000000000000000000000005", 50, 0, requestContentPhaseLinkPending},
			{"00000000000000000000000000000006", 400, 0, requestContentPhaseReady},
		} {
			details = append(details, LogRequestDetail{Ref: row.ref, RequestID: "capacity-" + row.ref, UserID: logFilterTestUser,
				CreatedAt: row.at, Status: common.RequestContentStatusRecorded, CapturedBytes: 100,
				Payload: LogRequestPayload(`{"prompt":"` + strings.Repeat("x", 87) + `"}`)})
			protections = append(protections, LogRequestContentProtection{Ref: row.ref, RequestID: "capacity-" + row.ref, UserID: logFilterTestUser,
				CreatedAt: row.at, WriterUntil: row.writer, Phase: row.phase})
		}
		require.NoError(t, requestContentStore(db, t.Context()).Create(&details).Error)
		require.NoError(t, DB.Create(&protections).Error)
		task := Task{TaskID: "capacity-live-task", UserId: logFilterTestUser, Platform: "capacity", Status: TaskStatusSubmitted,
			PrivateData: TaskPrivateData{RequestContent: &TaskRequestContent{Ref: details[5].Ref, RequestID: details[5].RequestID}}}
		require.NoError(t, DB.Create(&task).Error)
		require.NoError(t, DB.Model(&LogRequestContentProtection{}).Where("ref = ?", details[5].Ref).
			Updates(map[string]any{"task_id": task.TaskID, "task_platform": "capacity"}).Error)
		other := NewLogOther()
		other.SetAdmin("request_content", common.RequestContentMetadata{Ref: details[1].Ref, Status: common.RequestContentStatusRecorded})
		linkedLog := Log{UserId: logFilterTestUser, RequestId: details[1].RequestID, CreatedAt: 201, Type: LogTypeError, Other: other.JSONString()}
		require.NoError(t, requestContentStore(db, t.Context()).Create(&linkedLog).Error)
		used, err = logRequestCapacityUsage(t.Context())
		require.NoError(t, err)
		assert.EqualValues(t, 600, used)
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 0, 100))
		status := GetLogRequestCapacityStatus()
		require.NotNil(t, status.UsedBytes)
		assert.EqualValues(t, 600, *status.UsedBytes, "zero capacity never expires content")
		// Suppress physical maintenance here: behavioral cases must not be
		// confused with the separate per-engine disk observations below.
		requestContentCapacity.Lock()
		requestContentCapacity.lastAttempt = now
		requestContentCapacity.status.ReclaimState = "pending"
		requestContentCapacity.Unlock()
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 500, 100))
		var remaining []string
		require.NoError(t, db.Model(&LogRequestDetail{}).Order("ref").Pluck("ref", &remaining).Error)
		assert.Equal(t, []string{details[0].Ref, details[2].Ref, details[3].Ref, details[4].Ref, details[5].Ref}, remaining,
			"a single equal-time eviction removes only the lexically oldest ref")
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 400, 100))
		remaining = nil
		require.NoError(t, db.Model(&LogRequestDetail{}).Order("ref").Pluck("ref", &remaining).Error)
		assert.Equal(t, []string{details[0].Ref, details[3].Ref, details[4].Ref, details[5].Ref}, remaining, "writer/task/pending fences survive; equal-time refs evict in exact order")
		var survivingLogs int64
		require.NoError(t, db.Model(&Log{}).Where("request_id = ?", linkedLog.RequestId).Count(&survivingLogs).Error)
		assert.EqualValues(t, 1, survivingLogs, "capacity removes original content independently of retained usage/error logs")
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 400, 100))
		status = GetLogRequestCapacityStatus()
		require.NotNil(t, status.UsedBytes)
		assert.EqualValues(t, 400, *status.UsedBytes, "a repeated sweep is idempotent")
		// Capacity does not keep a record which day retention expires, and
		// day retention does not remove either live or uncertain operations.
		require.NoError(t, ExpireLogRequestDetails(t.Context(), 500, 100))
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 400, 100))
		remaining = nil
		require.NoError(t, db.Model(&LogRequestDetail{}).Order("ref").Pluck("ref", &remaining).Error)
		assert.Equal(t, []string{details[0].Ref, details[4].Ref, details[5].Ref}, remaining)
		// Retirement keeps a delayed snapshot from recreating evicted bytes.
		require.NoError(t, WithLogRequestDetail(t.Context(), &common.RequestContentSnapshot{
			Ref: details[1].Ref, RequestID: details[1].RequestID, UserID: details[1].UserID,
			CreatedAt: details[1].CreatedAt, Status: common.RequestContentStatusRecorded, Payload: []byte(details[1].Payload),
		}, func(_ *gorm.DB, detailErr error) error {
			assert.Error(t, detailErr)
			return nil
		}))
		// Releasing an old fence between bounded passes must take priority
		// over a newer eligible row; no persisted scan position is authority.
		late := LogRequestDetail{Ref: "00000000000000000000000000000007", RequestID: "capacity-late", UserID: logFilterTestUser,
			CreatedAt: 500, Status: common.RequestContentStatusRecorded, CapturedBytes: 100, Payload: details[0].Payload}
		require.NoError(t, requestContentStore(db, t.Context()).Create(&late).Error)
		require.NoError(t, DB.Create(&LogRequestContentProtection{Ref: late.Ref, RequestID: late.RequestID, UserID: late.UserID,
			CreatedAt: late.CreatedAt, Phase: requestContentPhaseReady}).Error)
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 1, 1))
		newer := late
		newer.Ref, newer.RequestID, newer.CreatedAt = "00000000000000000000000000000008", "capacity-newer", 600
		require.NoError(t, requestContentStore(db, t.Context()).Create(&newer).Error)
		require.NoError(t, DB.Create(&LogRequestContentProtection{Ref: newer.Ref, RequestID: newer.RequestID,
			UserID: newer.UserID, CreatedAt: newer.CreatedAt, Phase: requestContentPhaseReady}).Error)
		require.NoError(t, DB.Model(&LogRequestContentProtection{}).Where("ref = ?", details[4].Ref).Update("phase", requestContentPhaseReady).Error)
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 1, 1))
		remaining = nil
		require.NoError(t, db.Model(&LogRequestDetail{}).Order("ref").Pluck("ref", &remaining).Error)
		assert.NotContains(t, remaining, details[4].Ref, "a released oldest pending ref must not be skipped by an earlier scan")
		assert.Contains(t, remaining, newer.Ref, "newer eligible content survives until the released older ref is evicted")
		assert.Contains(t, remaining, details[0].Ref, "the live writer stays protected")
		require.NoError(t, DB.Model(&LogRequestContentProtection{}).Where("ref = ?", details[0].Ref).Update("writer_until", 0).Error)
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 1, 1))
		remaining = nil
		require.NoError(t, db.Model(&LogRequestDetail{}).Order("ref").Pluck("ref", &remaining).Error)
		assert.NotContains(t, remaining, details[0].Ref, "the newly released old writer precedes newer content")
		assert.Contains(t, remaining, newer.Ref)
		for range 2 {
			require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 1, 1))
		}
		remaining = nil
		require.NoError(t, db.Model(&LogRequestDetail{}).Order("ref").Pluck("ref", &remaining).Error)
		assert.Equal(t, []string{details[5].Ref}, remaining, "bounded passes make progress past live tasks without deleting them")
		for _, active := range []struct {
			name    string
			status  TaskStatus
			updated int64
			quota   int
			pending bool
		}{
			{"pending settlement", TaskStatusSuccess, 1, 0, true},
			{"pending refund", TaskStatusFailure, 1, 1, false},
			{"terminal handoff", TaskStatusSuccess, now, 0, false},
		} {
			t.Run(active.name, func(t *testing.T) {
				task.Status, task.UpdatedAt, task.Quota = active.status, active.updated, active.quota
				task.PrivateData.BudgetPending = active.pending
				require.NoError(t, DB.Session(&gorm.Session{SkipHooks: true}).Model(&task).Select("status", "updated_at", "quota", "private_data").Updates(&task).Error)
				later := late
				later.Ref, later.RequestID = common.GetUUID(), common.NewRequestId()
				require.NoError(t, requestContentStore(db, t.Context()).Create(&later).Error)
				require.NoError(t, DB.Create(&LogRequestContentProtection{Ref: later.Ref, RequestID: later.RequestID,
					UserID: later.UserID, CreatedAt: later.CreatedAt, Phase: requestContentPhaseReady}).Error)
				require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 100, 1))
				var refs []string
				require.NoError(t, db.Model(&LogRequestDetail{}).Order("ref").Pluck("ref", &refs).Error)
				assert.Equal(t, []string{details[5].Ref}, refs, "live task filtering happens before the bounded oldest selection")
			})
		}
		task.Status, task.UpdatedAt, task.Quota = TaskStatusSuccess, 1, 0
		task.PrivateData.BudgetPending = false
		require.NoError(t, DB.Session(&gorm.Session{SkipHooks: true}).Model(&task).Select("status", "updated_at", "quota", "private_data").Updates(&task).Error)
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 1, 1))
		used, err = logRequestCapacityUsage(t.Context())
		require.NoError(t, err)
		assert.Zero(t, used, "a finished task no longer prevents capacity expiry")
	})
}

func TestLogRequestDetailCapacityReclamationDatabaseMatrix(t *testing.T) {
	runRequestLogStorageMatrix(t, func(t *testing.T, db *gorm.DB, _ bool) {
		require.NoError(t, MigrateLogRequestDetails())
		require.NoError(t, MigrateLogRequestDetails())
		versionSQL := "SELECT version()"
		if common.UsingLogDatabase(common.DatabaseTypeSQLite) {
			versionSQL = "SELECT sqlite_version()"
		}
		var version string
		require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
		t.Logf("capacity maintenance engine=%s version=%s", common.LogDatabaseType(), version)
		// Explicit deterministic large text creates real free pages/TOAST/parts;
		// row counts alone are never the physical reclamation assertion.
		var payload strings.Builder
		payload.WriteString(`{"prompt":"`)
		for i := range 131072 {
			block := sha256.Sum256([]byte(fmt.Sprintf("capacity-fixture-%d", i)))
			payload.WriteString(base64.RawStdEncoding.EncodeToString(block[:]))
		}
		payload.WriteString(`"}`)
		detail := LogRequestDetail{Ref: "00000000000000000000000000000001", RequestID: "capacity-disk", UserID: logFilterTestUser,
			CreatedAt: 1000, Status: common.RequestContentStatusRecorded, CapturedBytes: payload.Len(), Payload: LogRequestPayload(payload.String())}
		require.NoError(t, requestContentStore(db, t.Context()).Create(&detail).Error)
		if common.UsingLogDatabase(common.DatabaseTypeMySQL) {
			require.NoError(t, db.Exec("ANALYZE TABLE log_request_details").Error)
		}
		var before, after int64
		readMySQLTablespaceBytes := func() int64 {
			metadataTable := "information_schema.INNODB_TABLESPACES"
			if strings.HasPrefix(version, "5.7.") {
				metadataTable = "information_schema.INNODB_SYS_TABLESPACES"
			}
			var allocatedBytes sql.NullInt64
			err := db.Raw("SELECT ALLOCATED_SIZE FROM " + metadataTable + " WHERE NAME = CONCAT(DATABASE(), '/log_request_details')").Scan(&allocatedBytes).Error
			require.NoError(t, err)
			require.True(t, allocatedBytes.Valid, "private InnoDB tablespace allocation must be available")
			return allocatedBytes.Int64
		}
		if common.UsingLogDatabase(common.DatabaseTypeSQLite) {
			require.NoError(t, db.Raw("PRAGMA page_count").Scan(&before).Error)
		} else if common.UsingLogDatabase(common.DatabaseTypeMySQL) {
			before = readMySQLTablespaceBytes()
		} else if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			require.NoError(t, db.Raw("SELECT coalesce(sum(bytes_on_disk), 0) FROM system.parts WHERE database = currentDatabase() AND table = 'log_request_details' AND active").Scan(&before).Error)
		} else {
			for _, table := range GetLogStorageTables(t.Context()) {
				if table.Name == "log_request_details" {
					require.NotNil(t, table.Bytes)
					before = *table.Bytes
				}
			}
		}
		require.Greater(t, before, int64(0))
		require.NoError(t, deleteRequestContentDetail(requestContentStore(db, t.Context()), detail.Ref))
		if common.UsingLogDatabase(common.DatabaseTypeSQLite) && requestContentSameStore() {
			guard := LogRequestContentProtection{Ref: detail.Ref, Phase: requestContentPhaseReady, WriterUntil: common.GetTimestamp() + 300}
			require.NoError(t, DB.Create(&guard).Error)
			state, err := reclaimLogRequestStore(t.Context(), common.GetTimestamp())
			require.NoError(t, err)
			assert.Equal(t, "deferred_writer", state, "shared SQLite must not vacuum while a relay writer owns its fence")
			require.NoError(t, DB.Model(&guard).Update("writer_until", 0).Error)
		}
		state, err := reclaimLogRequestStore(t.Context(), common.GetTimestamp())
		require.NoError(t, err)
		if common.UsingLogDatabase(common.DatabaseTypeSQLite) {
			require.Equal(t, "reclaimed", state)
			require.NoError(t, db.Raw("PRAGMA page_count").Scan(&after).Error)
			assert.Less(t, after, before, "VACUUM must shrink the actual file page allocation")
			// Also exercise existing incremental-auto-vacuum databases. The
			// PRAGMA yields after each page and must be drained to completion.
			require.NoError(t, db.Exec("PRAGMA auto_vacuum = INCREMENTAL").Error)
			require.NoError(t, db.Exec("VACUUM").Error)
			var mode int
			require.NoError(t, db.Raw("PRAGMA auto_vacuum").Scan(&mode).Error)
			require.Equal(t, 2, mode)
			require.NoError(t, requestContentStore(db, t.Context()).Create(&detail).Error)
			require.NoError(t, db.Raw("PRAGMA page_count").Scan(&before).Error)
			require.NoError(t, deleteRequestContentDetail(requestContentStore(db, t.Context()), detail.Ref))
			var freePages int64
			require.NoError(t, db.Raw("PRAGMA freelist_count").Scan(&freePages).Error)
			require.Greater(t, freePages, int64(1))
			state, err = reclaimLogRequestStore(t.Context(), common.GetTimestamp())
			require.NoError(t, err)
			require.Equal(t, "reclaimed", state)
			require.NoError(t, db.Raw("PRAGMA page_count").Scan(&after).Error)
			assert.Less(t, after, before, "incremental vacuum must shrink the actual file page allocation")
			require.NoError(t, db.Raw("PRAGMA freelist_count").Scan(&freePages).Error)
			assert.Zero(t, freePages, "incremental vacuum must finish rather than stopping after one page")
			return
		}
		if common.UsingLogDatabase(common.DatabaseTypeMySQL) {
			after = readMySQLTablespaceBytes()
		} else if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			require.NoError(t, db.Raw("SELECT coalesce(sum(bytes_on_disk), 0) FROM system.parts WHERE database = currentDatabase() AND table = 'log_request_details' AND active").Scan(&after).Error)
		} else {
			for _, table := range GetLogStorageTables(t.Context()) {
				if table.Name == "log_request_details" {
					require.NotNil(t, table.Bytes)
					after = *table.Bytes
				}
			}
		}
		if common.UsingLogDatabase(common.DatabaseTypePostgreSQL) {
			assert.Equal(t, "reusable", state, "plain VACUUM is not a promise of an OS-level rewrite")
			// Plain VACUUM can retain relation/TOAST allocation for reuse. Record
			// its physical size below without requiring opportunistic truncation.
			var remaining int64
			require.NoError(t, db.Model(&LogRequestDetail{}).Count(&remaining).Error)
			assert.Zero(t, remaining, "maintenance must preserve the committed payload deletion")
			used, err := logRequestCapacityUsage(t.Context())
			require.NoError(t, err)
			assert.Zero(t, used, "retained physical allocation must not count toward logical payload capacity")
		} else if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			assert.Equal(t, "pending_parts", state, "inactive parts have not been reported as reclaimed")
			assert.Less(t, after, before, "active parts must shrink while inactive physical parts remain pending")
			maintenanceCalls := 0
			const callbackName = "test:count_capacity_optimize"
			require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register(callbackName, func(tx *gorm.DB) {
				if tx.Statement.SQL.String() == "OPTIMIZE TABLE log_request_details FINAL" {
					maintenanceCalls++
				}
			}))
			t.Cleanup(func() { assert.NoError(t, db.Callback().Raw().Remove(callbackName)) })
			now := common.GetTimestamp()
			require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 1, 100))
			assert.Equal(t, "pending_parts", GetLogRequestCapacityStatus().ReclaimState)
			require.Equal(t, 1, maintenanceCalls)
			require.NoError(t, MaintainLogRequestCapacity(t.Context(), now+3601, 1, 100))
			assert.Equal(t, 1, maintenanceCalls, "inactive parts alone must not trigger another FINAL without a new deletion")
			assert.Equal(t, "pending_parts", GetLogRequestCapacityStatus().ReclaimState, "successful maintenance does not claim inactive files are gone")
		} else if state == "reclaimed" {
			assert.Less(t, after, before, "file-per-table OPTIMIZE must reduce table allocation")
		} else {
			assert.Equal(t, "reusable", state, "a shared MySQL tablespace is not reported as physically reclaimed")
		}
		if common.UsingLogDatabase(common.DatabaseTypeMySQL) {
			// The minimum-version CI engine remains 5.7.8. General tablespaces
			// are exercised on current MySQL; on 5.7 verify that an existing
			// private table remains reclaimable when the global creation default
			// is toggled, without relying on post-5.7 ALTER TABLE syntax.
			var globalDefault int
			require.NoError(t, db.Raw("SELECT @@GLOBAL.innodb_file_per_table").Scan(&globalDefault).Error)
			t.Cleanup(func() {
				assert.NoError(t, db.Exec("SET GLOBAL innodb_file_per_table = "+strconv.Itoa(globalDefault)).Error)
			})
			require.NoError(t, db.Exec("SET GLOBAL innodb_file_per_table = 1").Error)
			if strings.HasPrefix(version, "5.7.") {
				require.NoError(t, db.Exec("SET GLOBAL innodb_file_per_table = 0").Error)
				state, err = reclaimLogRequestStore(t.Context(), common.GetTimestamp())
				require.NoError(t, err)
				assert.Equal(t, "reclaimed", state, "a private table remains reclaimable when the minimum-version default changes")
				require.NoError(t, db.Exec("SET GLOBAL innodb_file_per_table = 1").Error)
			} else {
				// Exercise a real general tablespace and prove that the production
				// state never claims OS-level reclamation for shared storage.
				space := "capacity_" + common.GetUUID()
				require.NoError(t, db.Exec("CREATE TABLESPACE ? ADD DATAFILE ? ENGINE=InnoDB", clause.Table{Name: space}, clause.Expr{SQL: "'" + space + ".ibd'"}).Error)
				t.Cleanup(func() {
					assert.NoError(t, db.Exec("ALTER TABLE log_request_details TABLESPACE=innodb_file_per_table").Error)
					assert.NoError(t, db.Exec("DROP TABLESPACE "+space).Error)
				})
				require.NoError(t, db.Exec("ALTER TABLE log_request_details TABLESPACE=?", clause.Table{Name: space}).Error)
				state, err = reclaimLogRequestStore(t.Context(), common.GetTimestamp())
				require.NoError(t, err)
				assert.Equal(t, "reusable", state, "a shared table never claims OS reclamation based on the global default")
				require.NoError(t, db.Exec("ALTER TABLE log_request_details TABLESPACE=innodb_file_per_table").Error)
				require.NoError(t, requestContentStore(db, t.Context()).Create(&detail).Error)
				require.NoError(t, deleteRequestContentDetail(requestContentStore(db, t.Context()), detail.Ref))
				require.NoError(t, db.Exec("SET GLOBAL innodb_file_per_table = 0").Error)
				state, err = reclaimLogRequestStore(t.Context(), common.GetTimestamp())
				require.NoError(t, err)
				assert.Equal(t, "reclaimed", state, "an existing private table stays independently reclaimable when the global default changes")
				require.NoError(t, db.Exec("SET GLOBAL innodb_file_per_table = 1").Error)
			}
		}
		t.Logf("engine=%s maintenance=%s bytes_before=%d bytes_after=%d", common.LogDatabaseType(), state, before, after)
	})
}

func TestLogRequestDetailCapacityDeletePublicationDatabaseMatrix(t *testing.T) {
	runRequestLogStorageMatrix(t, func(t *testing.T, logs *gorm.DB, _ bool) {
		require.NoError(t, DB.AutoMigrate(&Task{}))
		require.NoError(t, migrateLOGDB())
		now := common.GetTimestamp()
		detail := LogRequestDetail{Ref: "00000000000000000000000000000001", RequestID: "capacity-rollback", UserID: 7,
			CreatedAt: 100, Status: common.RequestContentStatusRecorded, CapturedBytes: 20, Payload: `{"prompt":"retained"}`}
		protection := LogRequestContentProtection{Ref: detail.Ref, RequestID: detail.RequestID, UserID: detail.UserID,
			CreatedAt: detail.CreatedAt, Phase: requestContentPhaseReady}
		require.NoError(t, requestContentStore(logs, t.Context()).Create(&detail).Error)
		require.NoError(t, DB.Create(&protection).Error)
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now, 0, 100))
		requestContentCapacity.Lock()
		requestContentCapacity.dirty = false
		requestContentCapacity.lastAttempt = now
		requestContentCapacity.status.ReclaimState = "reusable"
		requestContentCapacity.Unlock()
		const callback = "test:reject_content_retirement"
		require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "LogRequestContentProtection" {
				return
			}
			updates, ok := tx.Statement.Dest.(map[string]any)
			if ok && updates["phase"] == requestContentPhaseRetired {
				tx.AddError(errors.New("retirement transaction rejected"))
			}
		}))
		t.Cleanup(func() { assert.NoError(t, DB.Callback().Update().Remove(callback)) })
		require.Error(t, reclaimRequestContent(t.Context(), &protection, false, now+1))
		var count int64
		require.NoError(t, logs.Model(&LogRequestDetail{}).Where("ref = ?", detail.Ref).Count(&count).Error)
		requestContentCapacity.Lock()
		dirty, state := requestContentCapacity.dirty, requestContentCapacity.status.ReclaimState
		requestContentCapacity.Unlock()
		var storedProtection LogRequestContentProtection
		require.NoError(t, DB.Where("ref = ?", detail.Ref).Take(&storedProtection).Error)
		if requestContentSameStore() {
			assert.Equal(t, requestContentPhaseReady, storedProtection.Phase)
			assert.EqualValues(t, 1, count, "the payload DELETE rolled back with the protection update")
			assert.False(t, dirty, "a rolled-back deletion cannot publish a maintenance obligation")
			assert.Equal(t, "reusable", state)
		} else {
			assert.Equal(t, requestContentPhaseExpirePending, storedProtection.Phase, "the uncertain primary completion keeps its durable fence")
			assert.Zero(t, count, "the independent log-store deletion really committed")
			assert.True(t, dirty, "a failed primary acknowledgement cannot lose committed remote maintenance")
			assert.Equal(t, "pending", state)
		}
		maintenanceCalls := 0
		const maintenanceCallback = "test:observe_retirement_maintenance"
		// Raw(...).Scan uses the Row processor, not Query or Raw. Count
		// SQLite's final checkpoint once, not its page-inspection PRAGMAs.
		require.NoError(t, logs.Callback().Row().After("gorm:row").Register(maintenanceCallback, func(tx *gorm.DB) {
			if tx.Statement.SQL.String() == "PRAGMA wal_checkpoint(TRUNCATE)" {
				maintenanceCalls++
			}
		}))
		t.Cleanup(func() { assert.NoError(t, logs.Callback().Row().Remove(maintenanceCallback)) })
		require.NoError(t, logs.Callback().Raw().Before("gorm:raw").Register(maintenanceCallback, func(tx *gorm.DB) {
			query := tx.Statement.SQL.String()
			if query == `VACUUM (ANALYZE) "log_request_details"` ||
				query == "OPTIMIZE TABLE log_request_details" ||
				query == "OPTIMIZE TABLE log_request_details FINAL" || query == "ALTER TABLE log_request_details TABLESPACE=innodb_file_per_table, FORCE" {
				maintenanceCalls++
			}
		}))
		t.Cleanup(func() { assert.NoError(t, logs.Callback().Raw().Remove(maintenanceCallback)) })
		require.NoError(t, MaintainLogRequestCapacity(t.Context(), now+3601, 1000, 1))
		if requestContentSameStore() {
			assert.Zero(t, maintenanceCalls, "a rolled-back DELETE must not schedule database maintenance")
		} else {
			assert.Equal(t, 1, maintenanceCalls, "remote committed bytes retain maintenance after primary failure")
		}
		require.NoError(t, DB.Callback().Update().Remove(callback))
		if requestContentSameStore() {
			// Fail the actual outer commit after DELETE and retirement both
			// executed. The transaction wrapper rolls SQL back, not a mock DB.
			pool, err := DB.DB()
			require.NoError(t, err)
			wrappedPool := &requestContentRollbackCommitPool{DB: pool}
			original := DB
			wrapped := DB.Session(&gorm.Session{NewDB: true, Initialized: true})
			wrapped.ConnPool, wrapped.Statement.ConnPool = wrappedPool, wrappedPool
			DB, LOG_DB = wrapped, wrapped
			requestContentCapacity.Lock()
			requestContentCapacity.store = wrapped
			requestContentCapacity.Unlock()
			err = reclaimRequestContent(t.Context(), &protection, false, now+1)
			DB, LOG_DB = original, logs
			requestContentCapacity.Lock()
			requestContentCapacity.store = logs
			requestContentCapacity.Unlock()
			require.Error(t, err)
			require.NoError(t, logs.Model(&LogRequestDetail{}).Where("ref = ?", detail.Ref).Count(&count).Error)
			assert.EqualValues(t, 1, count, "a rejected commit rolls back the actual payload delete")
			requestContentCapacity.Lock()
			assert.False(t, requestContentCapacity.dirty, "commit failure cannot publish deletion")
			requestContentCapacity.Unlock()
			require.NoError(t, MaintainLogRequestCapacity(t.Context(), now+7202, 1000, 1))
			assert.Zero(t, maintenanceCalls, "the failed outer commit cannot schedule another maintenance attempt")
		}
		if !requestContentSameStore() {
			requestContentCapacity.Lock()
			requestContentCapacity.dirty = false
			requestContentCapacity.Unlock()
			require.NoError(t, deleteRequestContentDetail(requestContentStore(logs, t.Context()), detail.Ref))
			requestContentCapacity.Lock()
			assert.False(t, requestContentCapacity.dirty, "an already absent ref does not manufacture another maintenance obligation")
			requestContentCapacity.Unlock()
		}
		require.NoError(t, RecoverLogRequestContentOperations(t.Context(), 100))
	})
}

type requestContentRollbackCommitPool struct{ *sql.DB }

type requestContentRollbackCommitTx struct{ *sql.Tx }

func (pool *requestContentRollbackCommitPool) GetDBConn() (*sql.DB, error) { return pool.DB, nil }

func (pool *requestContentRollbackCommitPool) BeginTx(ctx context.Context, options *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := pool.DB.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &requestContentRollbackCommitTx{Tx: tx}, nil
}

func (tx *requestContentRollbackCommitTx) Commit() error {
	if err := tx.Tx.Rollback(); err != nil {
		return err
	}
	return errors.New("request content commit rejected")
}

func TestLogRequestDetailConfiguredSQLiteAlias(t *testing.T) {
	// LOG_SQL_DSN=local selects SQLitePath just like SQL_DSN=local. The two
	// configurations must not compete for the same file's writer lock.
	path := filepath.Join(t.TempDir(), "aliased.db")
	seed, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, seed.AutoMigrate(&Option{}))
	seedSQL, err := seed.DB()
	require.NoError(t, err)
	require.NoError(t, MigrateUsageStatistics(seed))
	require.NoError(t, MigrateUsageEventBackfill(seed))
	require.NoError(t, seedSQL.Close())
	previousMain, previousLogs := DB, LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousPath, previousMaster := common.SQLitePath, common.IsMasterNode
	common.SQLitePath, common.IsMasterNode = path, false
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "local")
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	t.Cleanup(func() {
		if LOG_DB != nil && LOG_DB != DB {
			pool, err := LOG_DB.DB()
			if assert.NoError(t, err) {
				assert.NoError(t, pool.Close())
			}
		}
		if DB != nil {
			pool, err := DB.DB()
			if assert.NoError(t, err) {
				assert.NoError(t, pool.Close())
			}
		}
		DB, LOG_DB = previousMain, previousLogs
		common.SQLitePath, common.IsMasterNode = previousPath, previousMaster
		common.SetDatabaseTypes(previousMainType, previousLogType)
		initCol()
	})
	require.NoError(t, InitDB())
	require.NoError(t, InitLogDB())
	require.NoError(t, migrateLOGDB())
	require.NoError(t, migrateLOGDB())
	snapshot := &common.RequestContentSnapshot{
		Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: 7,
		CreatedAt: 1000, Status: common.RequestContentStatusRecorded, Payload: common.RawMessage(`{"prompt":"local alias"}`),
	}
	other := NewLogOther()
	other.SetAdmin("request_content", common.RequestContentMetadata{Ref: snapshot.Ref, Status: snapshot.Status})
	require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(db *gorm.DB, detailErr error) error {
		if !assert.NoError(t, detailErr, "configured same-file aliases must persist the payload and log") {
			return detailErr
		}
		return db.Create(&Log{UserId: snapshot.UserID, RequestId: snapshot.RequestID, Type: LogTypeConsume, CreatedAt: 1001, Other: other.JSONString()}).Error
	}))
	detail, err := GetLogRequestDetail(t.Context(), snapshot.Ref)
	require.NoError(t, err)
	assert.Equal(t, string(snapshot.Payload), string(detail.Payload))
}

func TestWithLogRequestDetailFallbackDiagnosticRedactsErrors(t *testing.T) {
	for _, testCase := range []struct {
		name         string
		cause        error
		category     string
		sameStore    bool
		stage        string
		failurePoint string
		raw          bool
	}{
		{name: "deadline", cause: context.DeadlineExceeded, category: "deadline_exceeded", sameStore: true, stage: "acquire_protection", failurePoint: "create_protection"},
		{name: "sql", cause: errors.New("SQL INSERT secret_parameter request_body_secret"), category: "sql_error", sameStore: true, stage: "acquire_protection", failurePoint: "create_protection"},
		{name: "independent_sql", cause: errors.New("SQL INSERT secret_parameter request_body_secret"), category: "sql_error", sameStore: false, stage: "lock_write_protection", failurePoint: "create_protection"},
		{name: "independent_verify_deadline", cause: context.DeadlineExceeded, category: "deadline_exceeded", sameStore: false, stage: "verify_write_operation", failurePoint: "second_protection_read"},
		{name: "raw_db_time_deadline", cause: context.DeadlineExceeded, category: "deadline_exceeded", sameStore: true, stage: "queue_raw_pending", failurePoint: "raw_db_time", raw: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			main := openRequestLogSQLite(t)
			logs := main
			if !testCase.sameStore {
				logs = openRequestLogSQLite(t)
			}
			useRequestLogTestStores(t, main, logs, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
			require.NoError(t, main.AutoMigrate(&LogRequestContentProtection{}))
			require.NoError(t, logs.AutoMigrate(&LogRequestDetail{}, &Log{}))

			callbackName := "test:request_content_protection_failure"
			switch testCase.failurePoint {
			case "create_protection":
				require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
					if tx.Statement.Table == "log_request_content_protections" {
						tx.AddError(testCase.cause)
					}
				}))
				t.Cleanup(func() { assert.NoError(t, DB.Callback().Create().Remove(callbackName)) })
			case "second_protection_read":
				protectionReads := 0
				require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
					if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "LogRequestContentProtection" {
						protectionReads++
						if protectionReads == 2 {
							tx.AddError(testCase.cause)
						}
					}
				}))
				t.Cleanup(func() { assert.NoError(t, DB.Callback().Query().Remove(callbackName)) })
			case "raw_db_time":
				require.NoError(t, DB.Callback().Row().Before("gorm:row").Register(callbackName, func(tx *gorm.DB) {
					if strings.Contains(tx.Statement.SQL.String(), "strftime('%s','now')") {
						tx.AddError(testCase.cause)
					}
				}))
				t.Cleanup(func() { assert.NoError(t, DB.Callback().Row().Remove(callbackName)) })
			}

			previousWriter := gin.DefaultErrorWriter
			var diagnostic bytes.Buffer
			gin.DefaultErrorWriter = &diagnostic
			t.Cleanup(func() { gin.DefaultErrorWriter = previousWriter })

			snapshot := &common.RequestContentSnapshot{
				Ref: common.GetUUID(), RequestID: "request_id_secret", UserID: 7,
				Status: common.RequestContentStatusRecorded, Payload: []byte(`{"prompt":"request_body_secret"}`),
			}
			if testCase.raw {
				snapshot.Raw = &common.RequestContentRaw{Ref: snapshot.Ref, RequestID: snapshot.RequestID, UserID: snapshot.UserID}
			}
			fallbackCalls := 0
			require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
				fallbackCalls++
				assert.Equal(t, gormlogger.Discard, logDB.Config.Logger, "the fallback must keep GORM SQL logging discarded")
				if !assert.Error(t, detailErr) {
					return detailErr
				}
				return logDB.Create(&Log{UserId: snapshot.UserID, RequestId: snapshot.RequestID,
					CreatedAt: 1001, Type: LogTypeError}).Error
			}))
			assert.Equal(t, 1, fallbackCalls)
			var logCount int64
			require.NoError(t, logs.Model(&Log{}).Where("request_id = ?", snapshot.RequestID).Count(&logCount).Error)
			assert.EqualValues(t, 1, logCount, "the ordinary log must persist after its optional content write fails")
			if testCase.failurePoint == "second_protection_read" {
				var protection LogRequestContentProtection
				require.NoError(t, main.Where("ref = ?", snapshot.Ref).Take(&protection).Error)
				assert.Equal(t, requestContentPhaseWritePending, protection.Phase, "a verification timeout must not release the pending-write fence")
			}

			message := diagnostic.String()
			assert.Contains(t, message, "ref="+snapshot.Ref)
			assert.Equal(t, testCase.sameStore, strings.Contains(message, "same_store=true"))
			assert.Contains(t, message, "stage="+testCase.stage)
			assert.Contains(t, message, "error="+testCase.category)
			assert.Equal(t, 1, strings.Count(message, "request content protected write failed"))
			assert.Equal(t, 1, strings.Count(message, "ref="+snapshot.Ref))
			for _, secret := range []string{"SQL INSERT", "secret_parameter", "request_body_secret", "request_id_secret"} {
				assert.NotContains(t, message, secret)
			}
		})
	}
}

func TestLogRequestDetailIndependentStoreRecovery(t *testing.T) {
	// Two real, one-connection SQLite databases exercise separate-store
	// commits without depending on a driver mock or an elapsed wall clock.
	main, logs := openRequestLogSQLite(t), openRequestLogSQLite(t)
	useRequestLogTestStores(t, main, logs, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, DB.AutoMigrate(&Task{}))
	require.NoError(t, migrateLOGDB())
	require.NoError(t, migrateLOGDB())
	ctx := t.Context()
	snapshot := &common.RequestContentSnapshot{Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: 7,
		Status: common.RequestContentStatusRecorded, CreatedAt: 1000, Payload: common.RawMessage(`{"prompt":"retained"}`)}
	other := NewLogOther()
	other.SetAdmin("request_content", common.RequestContentMetadata{Ref: snapshot.Ref, Status: snapshot.Status})
	log := Log{UserId: snapshot.UserID, RequestId: snapshot.RequestID, CreatedAt: 1001, Type: LogTypeError, Other: other.JSONString()}
	var linkID string
	uncertain := errors.New("unknown external log outcome")
	require.ErrorIs(t, WithLogRequestDetail(ctx, snapshot, func(logDB *gorm.DB, detailErr error) error {
		require.NoError(t, detailErr)
		linkID, _ = logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
		// The remote insert has an uncertain outcome, simulated below by a
		// log landing only after recovery first observes no reference.
		return uncertain
	}), uncertain)
	require.NotEmpty(t, linkID)
	var pending LogRequestContentProtection
	require.NoError(t, DB.Take(&pending, "ref = ?", snapshot.Ref).Error)
	require.Equal(t, requestContentPhaseLinkPending, pending.Phase)
	metadataOnly := *snapshot
	metadataOnly.Payload = nil
	require.NoError(t, WithLogRequestDetail(ctx, &metadataOnly, func(_ *gorm.DB, detailErr error) error {
		assert.Error(t, detailErr, "a writer cannot displace a live holder")
		return nil
	}))
	var unchanged LogRequestContentProtection
	require.NoError(t, DB.Take(&unchanged, "ref = ?", snapshot.Ref).Error)
	assert.Equal(t, pending.HolderID, unchanged.HolderID)
	assert.Equal(t, pending.Generation, unchanged.Generation)
	require.NoError(t, DB.Model(&pending).UpdateColumn("lease_until", 1).Error)
	require.NoError(t, RecoverLogRequestContentOperations(ctx, 100))
	var detail LogRequestDetail
	require.NoError(t, logs.Take(&detail, "ref = ?", snapshot.Ref).Error, "an absent remote link is not proof of rollback")
	_, err := GetLogRequestDetail(ctx, snapshot.Ref)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, logs.Create(&log).Error)
	require.NoError(t, RecoverLogRequestContentOperations(ctx, 100))
	require.NoError(t, WithLogRequestDetail(ctx, &metadataOnly, func(_ *gorm.DB, detailErr error) error {
		assert.Error(t, detailErr, "an earlier retry's ref does not prove the uncertain write")
		return nil
	}))
	other.SetAdmin("request_content", requestContentLogLink{
		RequestContentMetadata: common.RequestContentMetadata{Ref: snapshot.Ref, Status: snapshot.Status}, LinkID: linkID,
	})
	late := Log{UserId: snapshot.UserID, RequestId: snapshot.RequestID, CreatedAt: 1002, Type: LogTypeConsume, Other: other.JSONString()}
	require.NoError(t, logs.Create(&late).Error)
	require.NoError(t, RecoverLogRequestContentOperations(ctx, 100))
	require.NoError(t, WithLogRequestDetail(ctx, &metadataOnly, func(_ *gorm.DB, detailErr error) error { return detailErr }))

	// A cleanup observation made before a new generation cannot remove it.
	require.NoError(t, reclaimRequestContent(ctx, &pending, true))
	result, err := GetLogRequestDetail(ctx, snapshot.Ref)
	require.NoError(t, err)
	assert.Equal(t, string(snapshot.Payload), string(result.Payload))

	t.Run("uncertain_delete_keeps_a_fence_and_sweeps_late_payloads", func(t *testing.T) {
		orphan := *snapshot
		orphan.Ref, orphan.RequestID = common.GetUUID(), common.NewRequestId()
		require.NoError(t, WithLogRequestDetail(ctx, &orphan, func(_ *gorm.DB, err error) error { return err }))
		// Execute the real remote delete but lose its acknowledgement. A
		// separate store cannot roll that SQL back with the primary fence.
		logs.Config.SkipDefaultTransaction = true
		t.Cleanup(func() { logs.Config.SkipDefaultTransaction = false })
		const hook = "request-content:lost-delete-ack"
		deleteErr := errors.New("remote delete acknowledgement lost")
		require.NoError(t, logs.Callback().Delete().After("gorm:delete").Register(hook, func(tx *gorm.DB) {
			if tx.Statement.Table == "log_request_details" {
				tx.AddError(deleteErr)
			}
		}))
		t.Cleanup(func() { assert.NoError(t, logs.Callback().Delete().Remove(hook)) })
		require.Error(t, CleanupLogRequestDetails(ctx, 2000, 100))
		require.NoError(t, logs.Callback().Delete().Remove(hook))
		var count int64
		require.NoError(t, logs.Model(&LogRequestDetail{}).Where("ref = ?", orphan.Ref).Count(&count).Error)
		assert.Zero(t, count, "the payload delete really executed despite the lost acknowledgement")
		var fence LogRequestContentProtection
		require.NoError(t, DB.Take(&fence, "ref = ?", orphan.Ref).Error)
		require.Equal(t, requestContentPhaseDeletePending, fence.Phase)
		require.NoError(t, WithLogRequestDetail(ctx, &orphan, func(_ *gorm.DB, err error) error {
			assert.Error(t, err, "a timed-out delete cannot be displaced by a writer")
			return nil
		}))
		require.NoError(t, DB.Model(&fence).UpdateColumn("lease_until", 1).Error)
		require.NoError(t, RecoverLogRequestContentOperations(ctx, 100))
		require.NoError(t, DB.Take(&fence, "ref = ?", orphan.Ref).Error)
		assert.Equal(t, requestContentPhaseRetired, fence.Phase)
		// An old server-side insert can finish after a timeout. A retired ref
		// is never reused, and bounded compensation removes its late bytes.
		require.NoError(t, logs.Create(&LogRequestDetail{Ref: orphan.Ref, RequestID: orphan.RequestID, UserID: orphan.UserID,
			CreatedAt: orphan.CreatedAt, Status: orphan.Status, Payload: LogRequestPayload(orphan.Payload)}).Error)
		require.NoError(t, CleanupLogRequestDetails(ctx, 2000, 100))
		require.NoError(t, logs.Model(&LogRequestDetail{}).Where("ref = ?", orphan.Ref).Count(&count).Error)
		assert.Zero(t, count)
		require.NoError(t, WithLogRequestDetail(ctx, &orphan, func(_ *gorm.DB, err error) error {
			assert.Error(t, err, "retired refs cannot acquire another payload or link")
			return nil
		}))
	})
}

func TestLogRequestDetailWriterLeaseAndTaskFallback(t *testing.T) {
	main, logs := openRequestLogSQLite(t), openRequestLogSQLite(t)
	useRequestLogTestStores(t, main, logs, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, DB.AutoMigrate(&Task{}))
	require.NoError(t, migrateLOGDB())
	snapshot := &common.RequestContentSnapshot{Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: 7,
		Status: common.RequestContentStatusRecorded, CreatedAt: 1000, Payload: common.RawMessage(`{"prompt":"original"}`), SubmitNodeName: "hk01"}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	release := TrackRequestContentWrites(c)
	t.Cleanup(release)
	require.NoError(t, WithLogRequestDetail(c.Request.Context(), snapshot, func(_ *gorm.DB, err error) error { return err }))
	require.NoError(t, CleanupLogRequestDetails(t.Context(), 2000, 100))
	var count int64
	require.NoError(t, logs.Model(&LogRequestDetail{}).Count(&count).Error)
	assert.EqualValues(t, 1, count, "the live request keeps its body between two attempts")
	release()
	require.NoError(t, CleanupLogRequestDetails(t.Context(), 2000, 100))
	require.NoError(t, logs.Model(&LogRequestDetail{}).Count(&count).Error)
	assert.Zero(t, count)

	// The main store can still accept tasks while an independent detail store
	// cannot write. Exercise an actual SQL error, not just a bad parameter.
	require.NoError(t, logs.Migrator().DropTable(&LogRequestDetail{}))
	task := Task{TaskID: "accepted-without-diagnostics", UserId: snapshot.UserID, Status: TaskStatusSubmitted}
	require.NoError(t, InsertTaskWithRequestContent(t.Context(), &task, snapshot))
	var stored []Task
	require.NoError(t, DB.Where("task_id = ?", task.TaskID).Find(&stored).Error)
	require.Len(t, stored, 1)
	require.NotNil(t, stored[0].PrivateData.RequestContent)
	assert.Empty(t, stored[0].PrivateData.RequestContent.Ref)
	assert.Equal(t, common.RequestContentStatusStorageFail, stored[0].PrivateData.RequestContent.Status)
	assert.Equal(t, "hk01", stored[0].PrivateData.RequestContent.SubmitNodeName)

	// Failure of the authoritative insert must still be returned rather than
	// being mistaken for an optional diagnostic failure.
	require.NoError(t, MigrateLogRequestDetails())
	snapshot.Ref = common.GetUUID()
	task = stored[0]
	task.TaskID = "failed-authoritative-insert"
	require.Error(t, InsertTaskWithRequestContent(t.Context(), &task, snapshot))
	require.NoError(t, DB.Model(&Task{}).Where("task_id = ?", task.TaskID).Count(&count).Error)
	assert.Zero(t, count)
}

func TestLogRequestDetailPayloadCodec(t *testing.T) {
	// Empty configuration uses the default-on policy, just like an absent env.
	t.Setenv(requestContentCompressionEnv, "")
	payload, err := common.Marshal(map[string]any{"prompt": strings.Repeat("original 你好 ", 1000)})
	require.NoError(t, err)
	encoded := encodeLogRequestPayload(payload)
	require.True(t, strings.HasPrefix(string(encoded), requestContentCompressionPrefix))
	assert.LessOrEqual(t, len(encoded), len(payload)-(len(payload)+7)/8)
	decoded, err := decodeLogRequestPayload(encoded, len(payload))
	require.NoError(t, err)
	assert.Equal(t, string(payload), string(decoded))

	t.Run("disabled_writes_keep_both_historical_formats_readable", func(t *testing.T) {
		t.Setenv(requestContentCompressionEnv, "false")
		assert.Equal(t, LogRequestPayload(payload), encodeLogRequestPayload(payload))
		for _, stored := range []LogRequestPayload{LogRequestPayload(payload), encoded} {
			decoded, err := decodeLogRequestPayload(stored, len(payload))
			require.NoError(t, err)
			assert.Equal(t, string(payload), string(decoded))
		}
		legacy, err := decodeLogRequestPayload(LogRequestPayload(payload), 0)
		require.NoError(t, err, "legacy JSON does not require the envelope's length metadata")
		assert.Equal(t, string(payload), string(legacy))
	})

	t.Run("small_or_no_benefit_stays_plaintext", func(t *testing.T) {
		t.Setenv(requestContentCompressionEnv, "true")
		small := []byte(`{"prompt":"small original"}`)
		assert.Equal(t, LogRequestPayload(small), encodeLogRequestPayload(small))
		// A fixed digest sequence supplies a reproducible high-entropy fixture,
		// not random input. Its base64 overhead must defeat application encoding.
		var content strings.Builder
		for i := range 128 {
			digest := sha256.Sum256([]byte{byte(i)})
			content.WriteString(base64.RawStdEncoding.EncodeToString(digest[:]))
		}
		plain, err := common.Marshal(map[string]any{"prompt": content.String()})
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(plain), requestContentCompressionMin)
		assert.Equal(t, LogRequestPayload(plain), encodeLogRequestPayload(plain), "never persist a larger base64 envelope")
	})

	packed, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(string(encoded), requestContentCompressionPrefix))
	require.NoError(t, err)
	corrupt := append([]byte{}, packed...)
	corrupt[len(corrupt)-8] ^= 1 // Damage the gzip checksum, not the captured JSON.
	var invalidJSON bytes.Buffer
	invalidWriter, err := gzip.NewWriterLevel(&invalidJSON, gzip.BestSpeed)
	require.NoError(t, err)
	malformed := []byte(`{"prompt":"` + strings.Repeat("incomplete original ", 1000) + `"`)
	_, err = invalidWriter.Write(malformed)
	require.NoError(t, err)
	require.NoError(t, invalidWriter.Close())
	nonObject := []byte(`[` + strings.Repeat(`"value",`, 1000) + `"last"]`)
	nonObjectEncoded := encodeLogRequestPayload(nonObject)
	require.True(t, strings.HasPrefix(string(nonObjectEncoded), requestContentCompressionPrefix))
	for _, tc := range []struct {
		name    string
		payload LogRequestPayload
		bytes   int
	}{
		{name: "bad base64", payload: requestContentCompressionPrefix + "%", bytes: len(payload)},
		{name: "bad gzip header", payload: LogRequestPayload(requestContentCompressionPrefix + base64.StdEncoding.EncodeToString([]byte("not gzip"))), bytes: len(payload)},
		{name: "checksum", payload: LogRequestPayload(requestContentCompressionPrefix + base64.StdEncoding.EncodeToString(corrupt)), bytes: len(payload)},
		{name: "truncated stream", payload: LogRequestPayload(requestContentCompressionPrefix + base64.StdEncoding.EncodeToString(packed[:len(packed)-1])), bytes: len(payload)},
		{name: "trailing bytes", payload: LogRequestPayload(requestContentCompressionPrefix + base64.StdEncoding.EncodeToString(append(append([]byte{}, packed...), 1))), bytes: len(payload)},
		{name: "second gzip member", payload: LogRequestPayload(requestContentCompressionPrefix + base64.StdEncoding.EncodeToString(append(append([]byte{}, packed...), packed...))), bytes: len(payload)},
		{name: "unknown version", payload: LogRequestPayload(strings.Replace(string(encoded), ":v1:", ":v2:", 1)), bytes: len(payload)},
		{name: "missing original size", payload: encoded, bytes: 0},
		{name: "original exceeds hard cap", payload: encoded, bytes: common.RequestContentMaxMaxBytes + 1},
		{name: "encoded exceeds original size", payload: encoded, bytes: len(encoded) - 1},
		{name: "expansion beyond recorded size", payload: encoded, bytes: len(payload) / 2},
		{name: "shorter than recorded size", payload: encoded, bytes: len(payload) + 1},
		{name: "compressed non-object JSON", payload: nonObjectEncoded, bytes: len(nonObject)},
		{name: "compressed malformed JSON", payload: LogRequestPayload(requestContentCompressionPrefix + base64.StdEncoding.EncodeToString(invalidJSON.Bytes())), bytes: len(malformed)},
		{name: "malformed legacy JSON", payload: `{"prompt":`, bytes: 10},
		{name: "non-object legacy JSON", payload: `[]`, bytes: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decoded, err := decodeLogRequestPayload(tc.payload, tc.bytes)
			require.ErrorIs(t, err, errRequestContentStorage)
			assert.Empty(t, decoded, "invalid storage must not expose an envelope or partial prompt")
			assert.Equal(t, "request content storage failed", err.Error(), "codec errors must not contain payload data")
		})
	}
}

func TestLogRequestPayloadIsAStringDriverValue(t *testing.T) {
	// ClickHouse's String column converter accepts driver.Valuer, fmt.Stringer,
	// []byte or a plain string and rejects any other named string type. Its
	// stdDriver.CheckNamedValue returns nil without converting, so database/sql
	// skips the default named-value conversion and the driver receives the
	// payload type as is. The contract is asserted here without a server.
	t.Setenv(requestContentCompressionEnv, "true")
	original := []byte(`{"prompt":"` + strings.Repeat("driver original 你好 ", 1000) + `"}`)
	compressed := encodeLogRequestPayload(original)
	require.True(t, strings.HasPrefix(string(compressed), requestContentCompressionPrefix))
	var payloadColumn column.String
	for _, payload := range []LogRequestPayload{
		"",
		`{"messages":[{"role":"user","content":"hi"}]}`,
		`{"messages":[{"role":"user","content":"你好，世界"}]}`,
		compressed,
	} {
		value, err := payload.Value()
		require.NoError(t, err)
		assert.IsType(t, "", value)
		assert.Equal(t, string(payload), value)
		require.NoError(t, payloadColumn.AppendRow(payload))
		assert.Equal(t, string(payload), payloadColumn.Row(payloadColumn.Rows()-1, false))
	}
	for _, test := range []struct {
		value any
		want  LogRequestPayload
	}{
		{value: "x", want: "x"},
		{value: []byte("y"), want: "y"},
		{value: nil, want: ""},
		{value: string(compressed), want: compressed},
		{value: []byte(compressed), want: compressed},
	} {
		var payload LogRequestPayload
		require.NoError(t, payload.Scan(test.value))
		assert.Equal(t, test.want, payload, "scan of %T", test.value)
	}
	var payload LogRequestPayload
	assert.Error(t, payload.Scan(int64(1)))
}

func TestRequestSessionCursorBindsSessionAndPosition(t *testing.T) {
	cursor := encodeRequestSessionCursor("session-a", 42, 7)
	seq, turn, err := DecodeRequestSessionCursor(cursor, "session-a")
	require.NoError(t, err)
	assert.EqualValues(t, 42, seq)
	assert.Equal(t, 7, turn)
	for _, tc := range []struct {
		name, cursor, session string
	}{
		{"foreign session", cursor, "session-b"},
		{"malformed base64", "not-a-cursor", "session-a"},
		{"truncated position", base64.RawURLEncoding.EncodeToString([]byte("short")), "session-a"},
		{"zero sequence", encodeRequestSessionCursor("session-a", 0, 7), "session-a"},
		{"negative sequence", encodeRequestSessionCursor("session-a", -1, 7), "session-a"},
		{"zero turn", encodeRequestSessionCursor("session-a", 42, 0), "session-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := DecodeRequestSessionCursor(tc.cursor, tc.session)
			require.Error(t, err)
		})
	}
}

func TestRequestRawManifestRoundTripDatabaseMatrix(t *testing.T) {
	runRequestLogStorageMatrix(t, func(t *testing.T, logs *gorm.DB, upgrade bool) {
		legacy := Log{UserId: logFilterTestUser, RequestId: common.NewRequestId(), CreatedAt: 1000,
			Type: LogTypeConsume, Other: `{"admin_info":{"legacy":true}}`}
		var originalIndexes []gorm.Index
		if upgrade {
			// Log's released schema is unchanged; create and seed it before
			// the additive raw-content tables, just like the existing matrix.
			if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				require.NoError(t, logs.Exec(clickHouseLogCreateTableSQL(0)).Error)
			} else {
				require.NoError(t, logs.AutoMigrate(&Log{}))
				var err error
				originalIndexes, err = logs.Migrator().GetIndexes(&Log{})
				require.NoError(t, err)
			}
			require.NoError(t, logs.Create(&legacy).Error)
		}
		// The detail-only migration does not create logs, which both the
		// write callback and surviving-link authorization below require.
		require.NoError(t, migrateLOGDB())
		require.NoError(t, migrateLOGDB(), "fresh and upgrade startup must be idempotent")
		if upgrade {
			var retained []Log
			require.NoError(t, logs.Where("request_id = ?", legacy.RequestId).Find(&retained).Error)
			require.Len(t, retained, 1)
			assert.Equal(t, legacy.Other, retained[0].Other)
		}
		for _, index := range originalIndexes {
			assert.True(t, logs.Migrator().HasIndex(&Log{}, index.Name()), "released log index %s must survive", index.Name())
		}
		versionQuery := "SELECT version()"
		if common.UsingLogDatabase(common.DatabaseTypeSQLite) {
			versionQuery = "SELECT sqlite_version()"
		}
		var version string
		require.NoError(t, logs.Raw(versionQuery).Scan(&version).Error)
		t.Logf("raw log store: %s %s, shared=%t upgrade=%t", common.LogDatabaseType(), version, requestContentSameStore(), upgrade)

		writeRequest := func(body []byte, sessionKey string) (*common.RequestContentRaw, *LogRequestManifest) {
			scan, err := common.GetRequestMessageScan(nil, body)
			require.NoError(t, err)
			segments := make([]common.RequestContentSegment, 0, len(scan.Segments))
			for _, segment := range scan.Segments {
				segments = append(segments, common.RequestContentSegment{Index: segment.Index, Start: segment.Start, End: segment.End,
					Role: segment.Role, RawSHA256: hex.EncodeToString(segment.RawSHA256[:]),
					CanonSHA256: hex.EncodeToString(segment.CanonSHA256[:]), Canonical: segment.Canonical})
			}
			bodyHash := sha256.Sum256(body)
			raw := &common.RequestContentRaw{Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: logFilterTestUser, TokenID: 17,
				CreatedAt: 1000, TotalBytes: int64(len(body)), SHA256: hex.EncodeToString(bodyHash[:]),
				ExplicitSessionKey: sessionKey, Segments: segments}
			snapshot := &common.RequestContentSnapshot{Ref: raw.Ref, RequestID: raw.RequestID, UserID: raw.UserID, TokenID: raw.TokenID,
				CreatedAt: 1000, Status: common.RequestContentStatusRecorded, Payload: []byte(`{"messages":[]}`), CapturedBytes: 15}
			require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
				if detailErr != nil {
					return detailErr
				}
				linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
				other := NewLogOther()
				other.SetAdmin("request_content", requestContentLogLink{
					RequestContentMetadata: common.RequestContentMetadata{Ref: raw.Ref, Status: snapshot.Status}, LinkID: linkID,
				})
				return logDB.Create(&Log{UserId: raw.UserID, TokenId: raw.TokenID, RequestId: raw.RequestID,
					CreatedAt: 1001, Type: LogTypeConsume, Other: other.JSONString()}).Error
			}))
			require.NoError(t, storeRequestRaw(t.Context(), raw, bytes.NewReader(body)))
			manifest, err := loadRequestContentManifest(requestContentStore(logs, t.Context()), raw.Ref)
			require.NoError(t, err)
			return raw, manifest
		}
		body := []byte(`{"before":1,"messages":[ { "role":"user", "content":"hello\\u0021" },{"role":"assistant","content":"world"}],"after":true}`)
		raw, first := writeRequest(body, "matrix-session-a")
		firstDetail, err := GetLogRequestDetail(t.Context(), raw.Ref)
		require.NoError(t, err)
		assert.Equal(t, string(body), string(firstDetail.Payload), "materialized reads preserve original whitespace, escapes and unknown members")
		assert.Equal(t, raw.SHA256, firstDetail.BodySHA256)
		assert.Equal(t, len(body), firstDetail.CapturedBytes)
		_, other := writeRequest(body, "matrix-session-b")
		continuedBody := bytes.Replace(body, []byte(`"after":true`), []byte(`"after":false`), 1)
		_, latest := writeRequest(continuedBody, "matrix-session-a")
		require.NotEmpty(t, first.SessionID)
		assert.NotEqual(t, first.SessionID, other.SessionID, "interleaved explicit sessions stay separate despite identical messages")
		assert.Equal(t, first.SessionID, latest.SessionID)
		assert.EqualValues(t, 1, first.TurnSeq)
		assert.EqualValues(t, 1, other.TurnSeq)
		assert.EqualValues(t, 2, latest.TurnSeq)
		var reconstructed bytes.Buffer
		written, digest, err := WriteLogRequestRaw(t.Context(), raw.Ref, &reconstructed)
		require.NoError(t, err)
		assert.Equal(t, int64(len(body)), written)
		assert.Equal(t, raw.SHA256, digest)
		assert.Equal(t, body, reconstructed.Bytes(), "splice reconstruction preserves whitespace, escapes, field order and surrounding fields")
		latestDetail, err := GetLogRequestDetail(t.Context(), latest.Ref)
		require.NoError(t, err)
		assert.Equal(t, string(continuedBody), string(latestDetail.Payload))
		assert.Equal(t, latest.BodySHA256, latestDetail.BodySHA256)
		assert.Equal(t, len(continuedBody), latestDetail.CapturedBytes)
		assert.Equal(t, string(body), string(firstDetail.Payload), "a later reconstruction must not overwrite an earlier detail's owned payload")
		assert.Equal(t, raw.Ref, firstDetail.Ref)
		assert.Equal(t, raw.SHA256, firstDetail.BodySHA256)

		window, err := ReadRequestSession(t.Context(), first.SessionID, SessionReadOptions{
			UserID: raw.UserID, TokenID: raw.TokenID, Direction: "forward", Limit: 1,
		})
		require.NoError(t, err)
		require.Len(t, window.Turns, 1)
		assert.True(t, window.HasMore)
		assert.Equal(t, first.Ref, window.Turns[0].Ref)
		require.Len(t, window.Turns[0].Messages, 2)
		assert.Equal(t, "user", window.Turns[0].Messages[0].Role)
		assert.Equal(t, raw.Segments[1].CanonSHA256, window.Turns[0].Messages[1].CanonSHA256)
		assert.False(t, window.Turns[0].Messages[0].Reused)
		assert.Empty(t, window.Context.Turns)
		seq, turn, err := DecodeRequestSessionCursor(window.NextCursor, first.SessionID)
		require.NoError(t, err)
		assert.Equal(t, first.TurnSeq, seq)
		assert.Equal(t, first.Turn, turn)
		next, err := ReadRequestSession(t.Context(), first.SessionID, SessionReadOptions{
			UserID: raw.UserID, TokenID: raw.TokenID, Direction: "forward", AfterTurnSeq: seq, Limit: 1, ContextTurns: 1,
		})
		require.NoError(t, err)
		require.Len(t, next.Turns, 1)
		assert.False(t, next.HasMore)
		assert.Equal(t, latest.Ref, next.Turns[0].Ref)
		require.Len(t, next.Turns[0].Messages, 2)
		assert.True(t, next.Turns[0].Messages[0].Reused)
		require.Len(t, next.Context.Turns, 1)
		assert.Equal(t, first.Ref, next.Context.Turns[0].Ref)
		for _, scope := range []SessionReadOptions{
			{UserID: raw.UserID + 1, TokenID: raw.TokenID, Direction: "forward"},
			{UserID: raw.UserID, TokenID: raw.TokenID + 1, Direction: "forward"},
		} {
			foreign, err := ReadRequestSession(t.Context(), first.SessionID, scope)
			require.NoError(t, err)
			assert.Empty(t, foreign.Turns)
		}

		// Remove the two older turns; the latest turn still needs both chunks.
		for _, manifest := range []*LogRequestManifest{first, other} {
			require.NoError(t, deleteRequestContentDetail(requestContentStore(logs, t.Context()), manifest.Ref))
		}
		gcTime := common.GetTimestamp() + requestBlobOrphanGrace + 60
		require.NoError(t, CollectOrphanRequestContentBlobs(t.Context(), gcTime, 10))
		var chunks int64
		require.NoError(t, logs.Model(&LogRequestBlob{}).Count(&chunks).Error)
		assert.EqualValues(t, 2, chunks, "shared chunks survive expiry of the older turns")
		reconstructed.Reset()
		_, _, err = WriteLogRequestRaw(t.Context(), latest.Ref, &reconstructed)
		require.NoError(t, err)
		assert.Equal(t, continuedBody, reconstructed.Bytes())
		require.NoError(t, deleteRequestContentDetail(requestContentStore(logs, t.Context()), latest.Ref))
		for range 2 {
			require.NoError(t, CollectOrphanRequestContentBlobs(t.Context(), gcTime, 10))
		}
		require.NoError(t, logs.Model(&LogRequestBlob{}).Count(&chunks).Error)
		assert.Zero(t, chunks, "unreferenced chunks are reclaimed idempotently after the grace period")

		t.Run("bounded_chunk_reads", func(t *testing.T) {
			messages := make([]string, 0, 132)
			for i := range 130 {
				messages = append(messages, fmt.Sprintf(`{"role":"user","content":"message-%03d with \u0021"}`, i))
			}
			messages = append(messages, messages[0], messages[0])
			body := []byte(`{ "unknown":true, "messages":[` + strings.Join(messages, ", ") + `],"tail":0 }`)
			raw, _ := writeRequest(body, "bounded-read-session")
			reads := 0
			callback := "test:raw_chunk_read_budget"
			require.NoError(t, logs.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "LogRequestBlob" {
					reads++
				}
			}))
			t.Cleanup(func() { assert.NoError(t, logs.Callback().Query().Remove(callback)) })
			var output bytes.Buffer
			n, digest, err := WriteLogRequestRaw(t.Context(), raw.Ref, &output)
			require.NoError(t, err)
			assert.Equal(t, body, output.Bytes())
			assert.EqualValues(t, len(body), n)
			assert.Equal(t, raw.SHA256, digest)
			assert.LessOrEqual(t, reads, 4, "chunk reads scale by bounded groups, not by message count")
			stream, _, _, err := OpenLogRequestRaw(t.Context(), raw.Ref)
			require.NoError(t, err)
			_, err = stream.Read(make([]byte, 1))
			require.NoError(t, err)
			require.NoError(t, stream.Close(), "closing a partial stream joins the blocked producer")
		})
	})
}

func TestRequestContentManifestDecompressionBounds(t *testing.T) {
	items := []ManifestItem{{Kind: "l", Src: "literals", Len: 1}}
	encoded := mustMarshalManifestItems(items)
	packed := requestBlobEncoder().EncodeAll(encoded, nil)
	decoded, err := decompressRequestContentBytes(packed, common.RequestContentMaxMaxBytes)
	require.NoError(t, err)
	assert.Equal(t, encoded, decoded)
	assert.LessOrEqual(t, cap(decoded), 64<<10, "tiny manifest metadata must not reserve a fixed megabyte")
	manifest := &LogRequestManifest{Items: LogRequestPayload(requestManifestItemsPrefix + "z:" + base64.StdEncoding.EncodeToString(packed))}
	restored, err := requestManifestItems(manifest)
	require.NoError(t, err)
	assert.Equal(t, items, restored)

	large := bytes.Repeat([]byte("historical manifest metadata "), 40000)
	largePacked := requestBlobEncoder().EncodeAll(large, nil)
	decoded, err = decompressRequestContentBytes(largePacked, int64(len(large)))
	require.NoError(t, err, "initial capacity must not become a smaller historical decode limit")
	assert.Equal(t, large, decoded)
	_, err = decompressRequestContentBytes(largePacked, int64(len(large)-1))
	require.ErrorIs(t, err, errRequestContentStorage)

	emptyPacked := requestBlobEncoder().EncodeAll([]byte{}, nil)
	decoded, err = decompressRequestContentBytes(emptyPacked, 1)
	require.NoError(t, err)
	assert.NotNil(t, decoded)
	assert.Empty(t, decoded)
	for _, tc := range []struct {
		name   string
		packed []byte
		limit  int64
	}{
		{"invalid_frame", []byte("not zstd"), 64},
		{"truncated_frame", packed[:len(packed)-1], 64},
		{"zero_limit", packed, 0},
		{"over_hard_limit", packed, common.RequestContentMaxMaxBytes + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decoded, err := decompressRequestContentBytes(tc.packed, tc.limit)
			require.ErrorIs(t, err, errRequestContentStorage)
			assert.Nil(t, decoded)
		})
	}
}

func TestRequestContentReadWindowsAndFailures(t *testing.T) {
	db := openRequestLogSQLite(t)
	useRequestLogTestStores(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&LogRequestBlob{}))
	makeManifest := func(parts ...[]byte) *LogRequestManifest {
		items := make([]ManifestItem, 0, len(parts))
		digest := sha256.New()
		var size int64
		for _, data := range parts {
			sum := sha256.Sum256(data)
			hash := hex.EncodeToString(sum[:])
			payload, codec, stored := encodeRequestBlobPayload(data)
			require.NoError(t, db.Clauses(clause.OnConflict{DoNothing: true}).Create(&LogRequestBlob{
				Hash: hash, Codec: codec, RawBytes: int64(len(data)), StoredBytes: stored, Payload: payload,
			}).Error)
			items = append(items, ManifestItem{Kind: "c", Hash: hash, Len: len(data)})
			digest.Write(data)
			size += int64(len(data))
		}
		payload, _ := encodeRequestContentField(requestManifestItemsPrefix, mustMarshalManifestItems(items))
		return &LogRequestManifest{TotalBytes: size, BodySHA256: hex.EncodeToString(digest.Sum(nil)), Items: payload}
	}
	t.Run("multiple_windows_and_oversize_chunk", func(t *testing.T) {
		first := bytes.Repeat([]byte("a"), 1536<<10)
		second := bytes.Repeat([]byte("b"), 1536<<10)
		third := bytes.Repeat([]byte("c"), 1536<<10)
		large := bytes.Repeat([]byte("d"), (4<<20)+1)
		raw := []byte("raw bytes across windows\x00")
		manifest := makeManifest(raw, first, second, raw, third, first, large, raw, second)
		written, err := reconstructRequestContent(t.Context(), db, manifest, io.Discard)
		require.NoError(t, err)
		assert.Equal(t, manifest.TotalBytes, written)
		materialized, err := loadRequestContentBody(t.Context(), db, manifest)
		require.NoError(t, err)
		assert.Equal(t, manifest.TotalBytes, int64(len(materialized)))
		digest := sha256.Sum256([]byte(materialized))
		assert.Equal(t, manifest.BodySHA256, hex.EncodeToString(digest[:]), "the materialized multi-window body must preserve every byte")
	})
	t.Run("mixed_codecs_keep_owned_bytes", func(t *testing.T) {
		raw := []byte("raw\x00bytes")
		compressed := bytes.Repeat([]byte("compressible message "), 256)
		larger := bytes.Repeat([]byte("a different compressed message "), 1024)
		parts := [][]byte{raw, compressed, raw, larger, compressed, raw}
		manifest := makeManifest(parts...)
		var output bytes.Buffer
		written, err := reconstructRequestContent(t.Context(), db, manifest, &output)
		require.NoError(t, err)
		assert.Equal(t, bytes.Join(parts, nil), output.Bytes(), "decode scratch cannot overwrite raw or earlier compressed chunks")
		assert.Equal(t, manifest.TotalBytes, written)
		materialized, err := loadRequestContentBody(t.Context(), db, manifest)
		require.NoError(t, err)
		assert.Equal(t, string(bytes.Join(parts, nil)), string(materialized))
		nextParts := [][]byte{larger, raw, compressed}
		next := makeManifest(nextParts...)
		nextBody, err := loadRequestContentBody(t.Context(), db, next)
		require.NoError(t, err)
		assert.Equal(t, string(bytes.Join(nextParts, nil)), string(nextBody))
		assert.Equal(t, string(bytes.Join(parts, nil)), string(materialized), "materialized payloads must outlive subsequent decoder and destination reuse")
	})
	t.Run("corrupt_storage", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mutate func(*LogRequestBlob)
		}{
			{"codec", func(b *LogRequestBlob) { b.Codec = "unknown" }},
			{"base64", func(b *LogRequestBlob) { b.Payload = "%" }},
			{"zstd", func(b *LogRequestBlob) {
				b.Codec = requestBlobCodecZstd
				b.Payload = LogRequestPayload(requestBlobZstdPrefix + "bm90LXpzdGQ=")
			}},
			{"raw_length", func(b *LogRequestBlob) { b.RawBytes++ }},
			{"encoded_length", func(b *LogRequestBlob) {
				b.Payload = LogRequestPayload(strings.Repeat("A", 4096))
				b.StoredBytes = 4096
			}},
			{"unicode_payload", func(b *LogRequestBlob) { b.Payload = LogRequestPayload(strings.Repeat("界", 40)) }},
			{"nul_payload", func(b *LogRequestBlob) { b.Payload = LogRequestPayload("A\x00" + strings.Repeat("A", 4096)) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				manifest := makeManifest([]byte("corrupt-" + tc.name))
				items, err := requestManifestItems(manifest)
				require.NoError(t, err)
				var blob LogRequestBlob
				require.NoError(t, db.Where("hash = ?", items[0].Hash).Take(&blob).Error)
				tc.mutate(&blob)
				require.NoError(t, db.Save(&blob).Error)
				if tc.name == "unicode_payload" || tc.name == "nul_payload" || tc.name == "encoded_length" {
					callback := "test:raw_chunk_reject_before_materialization"
					require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
						if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "LogRequestBlob" {
							assert.Zero(t, tx.RowsAffected, "oversized stored bytes must be rejected before payload materialization")
						}
					}))
					t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove(callback)) })
				}
				_, err = reconstructRequestContent(t.Context(), db, manifest, io.Discard)
				require.ErrorIs(t, err, errRequestContentStorage)
				materialized, err := loadRequestContentBody(t.Context(), db, manifest)
				require.ErrorIs(t, err, errRequestContentStorage)
				assert.Empty(t, materialized, "corrupt storage must not return materialized content")
			})
		}
	})
	t.Run("manifest_and_output_failures", func(t *testing.T) {
		manifest := makeManifest([]byte("one"), []byte("two"))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := reconstructRequestContent(ctx, db, manifest, io.Discard)
		require.ErrorIs(t, err, context.Canceled)
		materialized, err := loadRequestContentBody(ctx, db, manifest)
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, materialized)
		for _, output := range []struct {
			name string
			err  error
		}{
			{"writer_error", io.ErrClosedPipe}, {"short_write", nil},
		} {
			t.Run(output.name, func(t *testing.T) {
				_, err := reconstructRequestContent(t.Context(), db, manifest, requestContentTestWriter{err: output.err})
				if output.err != nil {
					require.ErrorIs(t, err, output.err)
				} else {
					require.ErrorIs(t, err, io.ErrShortWrite)
				}
			})
		}
		badSize := *manifest
		badSize.TotalBytes--
		_, err = reconstructRequestContent(t.Context(), db, &badSize, io.Discard)
		require.ErrorIs(t, err, errRequestContentStorage)
		badDigest := *manifest
		badDigest.BodySHA256 = strings.Repeat("0", 64)
		_, err = reconstructRequestContent(t.Context(), db, &badDigest, io.Discard)
		require.ErrorIs(t, err, errRequestContentStorage)
		for _, invalid := range []*LogRequestManifest{
			&badSize, &badDigest,
			{TotalBytes: 0}, {TotalBytes: -1}, {TotalBytes: common.RequestContentMaxMaxBytes + 1},
		} {
			materialized, err := loadRequestContentBody(t.Context(), db, invalid)
			require.ErrorIs(t, err, errRequestContentStorage)
			assert.Empty(t, materialized, "bounds, size and final digest failures must discard the materialized body")
		}
		for _, item := range []ManifestItem{
			{Kind: "unknown", Len: int(manifest.TotalBytes)},
			{Kind: "l", Off: 1 << 62, Len: int(manifest.TotalBytes)},
		} {
			malformed := *manifest
			malformed.Items, _ = encodeRequestContentField(requestManifestItemsPrefix, mustMarshalManifestItems([]ManifestItem{item}))
			_, err = reconstructRequestContent(t.Context(), db, &malformed, io.Discard)
			require.ErrorIs(t, err, errRequestContentStorage)
		}
		callback := "test:raw_chunk_query_failure"
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
			tx.AddError(errors.New("raw chunk lookup failed"))
		}))
		_, err = reconstructRequestContent(t.Context(), db, manifest, io.Discard)
		require.ErrorIs(t, err, errRequestContentStorage)
		materialized, err = loadRequestContentBody(t.Context(), db, manifest)
		require.ErrorIs(t, err, errRequestContentStorage)
		assert.Empty(t, materialized, "a failed query cannot produce a materialized body")
		require.NoError(t, db.Callback().Query().Remove(callback))
		items, err := requestManifestItems(manifest)
		require.NoError(t, err)
		require.NoError(t, db.Where("hash = ?", items[0].Hash).Delete(&LogRequestBlob{}).Error)
		_, err = reconstructRequestContent(t.Context(), db, manifest, io.Discard)
		require.ErrorIs(t, err, errRequestContentStorage)
		materialized, err = loadRequestContentBody(t.Context(), db, manifest)
		require.ErrorIs(t, err, errRequestContentStorage)
		assert.Empty(t, materialized, "a missing chunk cannot produce a materialized body")
	})
}

type requestContentTestWriter struct {
	err error
}

func (w requestContentTestWriter) Write(p []byte) (int, error) { return 0, w.err }

func runRequestLogStorageMatrix(t *testing.T, test func(*testing.T, *gorm.DB, bool)) {
	t.Helper()
	for _, engine := range []struct{ kind, env string }{
		{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}, {"clickhouse", "TEST_CLICKHOUSE_DSN"},
	} {
		t.Run(engine.kind, func(t *testing.T) {
			dsn := os.Getenv(engine.env)
			if engine.env != "" && dsn == "" {
				t.Skip("set " + engine.env + " to run this database")
			}
			for _, independent := range []bool{false, true} {
				if engine.kind == "clickhouse" && !independent {
					continue
				}
				for _, upgrade := range []bool{false, true} {
					name := "shared/fresh"
					if independent {
						name = "independent/fresh"
					}
					if upgrade {
						name = strings.TrimSuffix(name, "fresh") + "released_upgrade"
					}
					t.Run(name, func(t *testing.T) {
						logs := openRequestLogStore(t, engine.kind, dsn)
						main, mainType := logs, common.DatabaseType(engine.kind)
						if independent {
							if engine.kind == "clickhouse" {
								main, mainType = openRequestLogSQLite(t), common.DatabaseTypeSQLite
							} else {
								main = openRequestLogStore(t, engine.kind, dsn)
							}
						}
						useRequestLogTestStores(t, main, logs, mainType, common.DatabaseType(engine.kind))
						test(t, logs, upgrade)
					})
				}
			}
		})
	}
}

// openRequestLogStore gives each migration case actual isolated stores. No
// table in the shared TEST_* database is dropped or reused by these cases.
func openRequestLogStore(t *testing.T, kind, dsn string) *gorm.DB {
	t.Helper()
	if kind == "sqlite" {
		return openRequestLogSQLite(t)
	}
	name := "newapi_request_log_" + common.GetUUID()
	var source, isolated gorm.Dialector
	if kind == "mysql" {
		config, err := sqlmysql.ParseDSN(dsn)
		require.NoError(t, err)
		host, _, err := net.SplitHostPort(config.Addr)
		require.NoError(t, err)
		require.True(t, net.ParseIP(host).IsLoopback(), "destructive database fixtures require loopback")
		source = mysql.Open(dsn)
		config.DBName = name
		isolated = mysql.Open(config.FormatDSN())
	} else {
		parsed, err := url.Parse(normalizeClickHouseDSN(dsn))
		require.NoError(t, err)
		host := parsed.Hostname()
		require.True(t, host == "localhost" || net.ParseIP(host).IsLoopback(), "destructive database fixtures require loopback")
		parsed.Path = "/" + name
		if kind == "clickhouse" {
			source, isolated = clickhouse.Open(normalizeClickHouseDSN(dsn)), clickhouse.Open(parsed.String())
		} else {
			source, isolated = postgres.Open(dsn), postgres.Open(parsed.String())
		}
	}
	admin, err := gorm.Open(source, &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
	create := "CREATE DATABASE ?"
	if kind == "mysql" {
		create += " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
	}
	require.NoError(t, admin.Exec(create, clause.Table{Name: name}).Error)
	t.Logf("isolated %s database: %s", kind, name)
	t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP DATABASE ?", clause.Table{Name: name}).Error) })
	db, err := gorm.Open(isolated, &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	return db
}

func openRequestLogSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "request-logs.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	return db
}

func useRequestLogTestStores(t *testing.T, main, logs *gorm.DB, mainType, logType common.DatabaseType) {
	t.Helper()
	previousMain, previousLogs := DB, LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	DB, LOG_DB = main, logs
	common.SetDatabaseTypes(mainType, logType)
	initCol()
	t.Cleanup(func() {
		DB, LOG_DB = previousMain, previousLogs
		common.SetDatabaseTypes(previousMainType, previousLogType)
		initCol()
	})
}

func TestRequestFilterHistoricalLogReaders(t *testing.T) {
	const publicRecord = `[{"plugin":"request-filter","stage":"ingress","hit_action":"observe","findings":[{"rule":"keywords","category":"Project Falcon","count":1}],"rejected":{"code":"request_filtered"}},{"plugin":"request-redact","stage":"ingress","findings":[{"category":"email","count":1}],"changes":[{"op":"replace","path":"messages[0].content","value":"[REDACTED]"}]}]`
	const publicWant = `[{"plugin":"request-filter","stage":"ingress","rejected":{"code":"request_filtered"}},{"plugin":"request-redact","stage":"ingress","findings":[{"category":"email","count":1}],"changes":[{"op":"replace","path":"messages[0].content","value":"[REDACTED]"}]}]`
	const adminSteps = `[{"instance":"rp_filter","stage":"ingress","hit_action":"reject","findings":[{"rule":"keywords","category":"Project Falcon","count":1}]}]`
	runLogDatabaseMatrix(t, func(t *testing.T, db *gorm.DB) {
		rows := []Log{
			{UserId: logFilterTestUser, TokenId: 900109, CreatedAt: 1000, Type: LogTypeError, RequestId: "r9-historical-public", Other: `{"request_plugins":` + publicRecord + `,"public_id":9007199254740993}`},
			{UserId: logFilterTestUser, TokenId: 900109, CreatedAt: 1001, Type: LogTypeError, RequestId: "r9-historical-admin", Other: `{"request_plugins":` + publicRecord + `,"admin_info":{"request_plugins":` + adminSteps + `},"public_id":9007199254740993}`},
		}
		for i := range rows {
			require.NoError(t, db.Create(&rows[i]).Error)
		}
		for _, reader := range []struct {
			name string
			read func() ([]*Log, error)
		}{
			{"self list", func() ([]*Log, error) {
				logs, total, err := GetUserLogs(logFilterTestUser, LogFilter{}, 0, 10)
				assert.Equal(t, int64(2), total)
				return logs, err
			}},
			{"token list", func() ([]*Log, error) { return GetLogByTokenId(900109) }},
			{"self export", func() ([]*Log, error) {
				var logs []*Log
				err := StreamUserLogs(t.Context(), logFilterTestUser, LogFilter{}, func(row *Log) error {
					copy := *row
					logs = append(logs, &copy)
					return nil
				})
				return logs, err
			}},
		} {
			t.Run(reader.name, func(t *testing.T) {
				logs, err := reader.read()
				require.NoError(t, err)
				require.Len(t, logs, 2)
				for _, row := range logs {
					var other map[string]json.RawMessage
					require.NoError(t, common.UnmarshalJsonStr(row.Other, &other))
					assert.JSONEq(t, publicWant, string(other["request_plugins"]))
					assert.Equal(t, "9007199254740993", string(other["public_id"]))
					assert.NotContains(t, row.Other, "Project Falcon")
					assert.NotContains(t, other, "admin_info")
				}
			})
		}
		var retained []Log
		require.NoError(t, db.Where("user_id = ?", logFilterTestUser).Order("created_at").Find(&retained).Error)
		require.Len(t, retained, len(rows))
		for i := range rows {
			assert.Equal(t, rows[i].Other, retained[i].Other, "reader projection never rewrites retained source")
		}
		admin := []*Log{&retained[0], &retained[1]}
		FormatAdminLogs(admin)
		assert.Equal(t, rows[0].Other, admin[0].Other)
		assert.Equal(t, rows[1].Other, admin[1].Other, "administrator steps retain their original rule/category/count")
	})
}

// TestFormatUserLogsStripsQuotaSaturation verifies the admin-only quota
// saturation marker (nested under other.admin_info) is removed for non-admin
// log views, since formatUserLogs strips the whole admin_info object.
func TestFormatUserLogsStripsQuotaSaturation(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"model_price": 0.004,
		"admin_info": map[string]any{
			"quota_saturation": map[string]any{
				"op":      "QuotaFromDecimal",
				"kind":    "overflow",
				"clamped": common.MaxQuota,
			},
		},
	})
	logs := []*Log{{Other: other}}

	formatUserLogs(logs, 0)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	_, hasAdminInfo := parsed["admin_info"]
	require.False(t, hasAdminInfo, "admin_info (and nested quota_saturation) must be stripped for non-admin views")
	// Non-admin billing fields remain visible.
	require.Contains(t, parsed, "model_price")
}

func TestLogKeyLabelSnapshotVisibility(t *testing.T) {
	for _, tc := range []struct {
		name  string
		admin map[string]any
	}{
		{
			name: "selected allocation snapshot",
			admin: map[string]any{
				"is_multi_key": true, "multi_key_index": float64(3),
				"key_entry_id": "9007199254740993", "key_name": "  Primary\naccount  ", "key_remark": "Independent note",
			},
		},
		{
			name:  "legacy index only",
			admin: map[string]any{"is_multi_key": true, "multi_key_index": float64(3)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := NewLogOther()
			other.SetPublic("request_path", "/v1/chat/completions")
			other.MergeAdmin(tc.admin)
			stored := other.JSONString()
			for _, viewer := range []struct {
				name   string
				format func([]*Log)
				admin  bool
			}{
				{name: "ordinary self or token", format: func(logs []*Log) { formatUserLogs(logs, 0) }},
				{name: "administrator including self row scope", format: FormatAdminLogs, admin: true},
				{name: "root", format: FormatRootLogs, admin: true},
			} {
				t.Run(viewer.name, func(t *testing.T) {
					logs := []*Log{{ChannelName: "Administrative channel", Other: stored}}
					viewer.format(logs)
					var projected map[string]any
					require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &projected))
					assert.Equal(t, "/v1/chat/completions", projected["request_path"])
					if viewer.admin {
						assert.Equal(t, tc.admin, projected["admin_info"], "projection must not rename, backfill or reinterpret historical Key metadata")
					} else {
						assert.NotContains(t, projected, "admin_info")
						assert.Empty(t, logs[0].ChannelName)
						for _, value := range []string{"9007199254740993", "Primary", "Independent note", "multi_key_index"} {
							assert.NotContains(t, logs[0].Other, value)
						}
					}
					for _, key := range []string{"key_entry_id", "key_name", "key_remark"} {
						assert.NotContains(t, projected, key)
					}
					assert.Equal(t, stored, other.JSONString(), "a viewer projection cannot rewrite the stored snapshot")
				})
			}
		})
	}
}

func TestTaskPluginLogVisibilityIsRoleSeparated(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"model_price": 1.25,
		"admin_info": map[string]any{
			"task_plugin": map[string]any{
				"key":     "document-parser",
				"name":    "Document Parser",
				"version": "1.2.3",
			},
		},
		"root_info": map[string]any{
			"upstream_task_id": "upstream-private",
			"task_plugin": map[string]any{
				"generation": 42,
			},
		},
	})

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		formatUserLogs(logs, 0)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.NotContains(t, parsed, "admin_info")
		assert.NotContains(t, parsed, "root_info")
		assert.Equal(t, 1.25, parsed["model_price"])
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		FormatAdminLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Contains(t, parsed, "admin_info")
		assert.NotContains(t, parsed, "root_info")
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		FormatRootLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Contains(t, parsed, "admin_info")
		assert.Contains(t, parsed, "root_info")
	})
}

func TestLegacyLogOtherVisibilityIsRoleSeparated(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"request_path":  "/v1/chat/completions",
		"channel_id":    202,
		"channel_name":  "legacy-secret-channel",
		"channel_type":  1,
		"reject_reason": "legacy-policy-rejection",
		"admin_info": map[string]any{
			"existing_admin_field": "preserved",
		},
		"root_info": map[string]any{
			"upstream_request_id": "upstream-private",
		},
		"audit_info": map[string]any{
			"method": "POST",
		},
	})

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{
			Id:          99,
			ChannelId:   77,
			ChannelName: "resolved-secret-channel",
			Other:       other,
		}}

		formatUserLogs(logs, 10)

		assert.Equal(t, 11, logs[0].Id)
		assert.Equal(t, 77, logs[0].ChannelId)
		assert.Empty(t, logs[0].ChannelName)
		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "/v1/chat/completions", parsed["request_path"])
		for _, key := range []string{
			"channel_id",
			"channel_name",
			"channel_type",
			"reject_reason",
			"admin_info",
			"root_info",
			"audit_info",
		} {
			assert.NotContains(t, parsed, key)
		}
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatAdminLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "legacy-secret-channel", parsed["channel_name"])
		assert.NotContains(t, parsed, "reject_reason")
		assert.NotContains(t, parsed, "root_info")
		assert.Contains(t, parsed, "audit_info")
		adminInfo, ok := parsed["admin_info"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "preserved", adminInfo["existing_admin_field"])
		assert.Equal(t, "legacy-policy-rejection", adminInfo["reject_reason"])
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatRootLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "legacy-secret-channel", parsed["channel_name"])
		assert.NotContains(t, parsed, "reject_reason")
		assert.Contains(t, parsed, "root_info")
		assert.Contains(t, parsed, "audit_info")
		adminInfo, ok := parsed["admin_info"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "preserved", adminInfo["existing_admin_field"])
		assert.Equal(t, "legacy-policy-rejection", adminInfo["reject_reason"])
	})
}

func TestLegacyRejectReasonDoesNotOverrideScopedValue(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"reject_reason": "legacy-value",
		"admin_info": map[string]any{
			"reject_reason": "scoped-value",
		},
	})
	logs := []*Log{{Other: other}}

	FormatRootLogs(logs)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, parsed, "reject_reason")
	adminInfo, ok := parsed["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "scoped-value", adminInfo["reject_reason"])
}

func TestLegacyRejectReasonHandlesNullAdminInfo(t *testing.T) {
	logs := []*Log{{Other: `{"reject_reason":"legacy-value","admin_info":null}`}}

	FormatAdminLogs(logs)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, parsed, "reject_reason")
	adminInfo, ok := parsed["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "legacy-value", adminInfo["reject_reason"])
}

func TestLogFormattingPreservesLargeIntegerLexemes(t *testing.T) {
	const other = `{"public_id":9007199254740993,"admin_info":{"admin_id":9007199254740995},"root_info":{"generation":18446744073709551615}}`

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		formatUserLogs(logs, 0)

		assert.Contains(t, logs[0].Other, `"public_id":9007199254740993`)
		assert.NotContains(t, logs[0].Other, "admin_id")
		assert.NotContains(t, logs[0].Other, "generation")
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatAdminLogs(logs)

		assert.Contains(t, logs[0].Other, `"public_id":9007199254740993`)
		assert.Contains(t, logs[0].Other, `"admin_id":9007199254740995`)
		assert.NotContains(t, logs[0].Other, "generation")
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatRootLogs(logs)

		assert.Equal(t, other, logs[0].Other)
	})

	t.Run("unprivileged", func(t *testing.T) {
		const unprivileged = `{"public_id":9007199254740993,"model_price":0.004}`

		userLogs := []*Log{{Other: unprivileged}}
		formatUserLogs(userLogs, 0)
		assert.Equal(t, unprivileged, userLogs[0].Other)

		adminLogs := []*Log{{Other: unprivileged}}
		FormatAdminLogs(adminLogs)
		assert.Equal(t, unprivileged, adminLogs[0].Other)
	})
}

type requestRawFlushLease struct {
	*bytes.Reader
	readPanic bool
	closed    chan struct{}
	release   chan struct{}
}

func (r *requestRawFlushLease) Read(p []byte) (int, error) {
	if r.readPanic {
		panic("raw flush read failure")
	}
	return r.Reader.Read(p)
}

func (r *requestRawFlushLease) Close() error {
	close(r.closed)
	<-r.release
	return nil
}

func TestFlushLogRequestRawWriter(t *testing.T) {
	for _, tc := range []struct {
		name                string
		readPanic, rejected bool
	}{
		{name: "accepted"},
		{name: "read panic", readPanic: true},
		{name: "rejected size", rejected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			t.Cleanup(stop)
			main, logs := openRequestLogSQLite(t), openRequestLogSQLite(t)
			useRequestLogTestStores(t, main, logs, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
			require.NoError(t, migrateLOGDB())
			body := []byte(`{"messages":[{"role":"user","content":"flush keeps raw capture live"}]}`)
			snapshot := newLinkedRequestSessionCapture(t, body, 7, 11, 1000, "flush-lifecycle")
			lease := &requestRawFlushLease{Reader: bytes.NewReader(body), readPanic: tc.readPanic, closed: make(chan struct{}), release: make(chan struct{})}
			snapshot.Raw.Source = &common.RequestContentRawSource{Size: int64(len(body)), Reader: lease}
			if tc.rejected {
				snapshot.Raw.Source.Size++
			}
			tailEntered, tailRelease := make(chan struct{}), make(chan struct{})
			callback := "test:raw_flush_drop_tail"
			require.NoError(t, main.Callback().Delete().Before("gorm:delete").Register(callback, func(tx *gorm.DB) {
				if (tc.readPanic || tc.rejected) && tx.Statement.Schema != nil && tx.Statement.Schema.Name == "LogRequestRawPending" {
					close(tailEntered)
					<-tailRelease
				}
			}))
			var releaseOnce, tailOnce sync.Once
			releaseLease := func() { releaseOnce.Do(func() { close(lease.release) }) }
			releaseTail := func() { tailOnce.Do(func() { close(tailRelease) }) }
			enqueued := make(chan struct{})
			t.Cleanup(func() {
				releaseLease()
				releaseTail()
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
				defer cancel()
				select {
				case <-enqueued:
				case <-cleanupCtx.Done():
					t.Error("raw enqueue did not finish before fixture cleanup")
				}
				assert.NoError(t, FlushLogRequestRawWriter(cleanupCtx))
				assert.NoError(t, main.Callback().Delete().Remove(callback))
			})
			go func() {
				enqueueRequestRaw(snapshot)
				close(enqueued)
			}()
			select {
			case <-lease.closed:
			case <-ctx.Done():
				t.Fatal("raw source lease was not closed")
			}
			if !tc.rejected {
				cancelCtx, cancel := context.WithCancel(t.Context())
				cancel()
				assert.ErrorIs(t, FlushLogRequestRawWriter(cancelCtx), context.Canceled, "dequeued work still owns its source lease")
			}
			releaseLease()
			select {
			case <-enqueued:
			case <-ctx.Done():
				t.Fatal("raw enqueue did not finish")
			}
			if tc.readPanic || tc.rejected {
				select {
				case <-tailEntered:
				case <-ctx.Done():
					t.Fatal("raw writer did not reach its final pending-marker SQL")
				}
				cancelCtx, cancel := context.WithCancel(t.Context())
				cancel()
				assert.ErrorIs(t, FlushLogRequestRawWriter(cancelCtx), context.Canceled, "tail SQL remains pending after the source lease closes")
			}
			releaseTail()
			require.NoError(t, FlushLogRequestRawWriter(ctx))
			require.NoError(t, main.Callback().Delete().Remove(callback))
			var manifest LogRequestManifest
			require.NoError(t, logs.Where("ref = ?", snapshot.Ref).Take(&manifest).Error)
			wantStatus := common.RequestContentStatusRecorded
			if tc.readPanic || tc.rejected {
				wantStatus = "dropped"
			}
			assert.Equal(t, wantStatus, manifest.Status)

			// Flush leaves the writer running for the next request.
			next := newLinkedRequestSessionCapture(t, body, 7, 11, 1001, "flush-lifecycle")
			next.Raw.Source = &common.RequestContentRawSource{Size: int64(len(body)), Reader: io.NopCloser(bytes.NewReader(body))}
			enqueueRequestRaw(next)
			require.NoError(t, FlushLogRequestRawWriter(ctx))
			manifest = LogRequestManifest{}
			require.NoError(t, logs.Where("ref = ?", next.Ref).Take(&manifest).Error)
			assert.Equal(t, common.RequestContentStatusRecorded, manifest.Status)
		})
	}
}

func TestRequestContentCapacityHardLimitBackpressure(t *testing.T) {
	assert.EqualValues(t, operation_setting.DefaultRequestContentCapacityBytes, operation_setting.DefaultLogSetting().RequestContentCapacityBytes)
	assert.EqualValues(t, int64(2_000_000_000), operation_setting.DefaultRequestContentCapacityBytes)

	settings := operation_setting.GetLogSetting()
	common.OptionMapRWMutex.RLock()
	previous := *settings
	common.OptionMapRWMutex.RUnlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*settings = previous
		common.OptionMapRWMutex.Unlock()
	})

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	previousDB, previousLogs := DB, LOG_DB
	DB, LOG_DB = db, db
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogs
		requestContentCapacity.Lock()
		requestContentCapacity.store = nil
		requestContentCapacity.status = LogRequestCapacityStatus{}
		requestContentCapacity.approxDelta = 0
		requestContentCapacity.Unlock()
	})

	// Drain any prior signal.
	select {
	case <-LogRequestCapacityPressureNotify():
	default:
	}

	const capBytes int64 = 2 << 20 // 2 MiB -> high watermark 1.8 MiB, hard limit 2.2 MiB
	common.OptionMapRWMutex.Lock()
	settings.RequestContentCapacityBytes = capBytes
	common.OptionMapRWMutex.Unlock()

	used := int64(1900 << 10) // 1.9 MiB: above 90% high watermark, below 2.2 MiB hard limit
	requestContentCapacity.Lock()
	requestContentCapacity.store = LOG_DB
	requestContentCapacity.status = LogRequestCapacityStatus{UsedBytes: &used}
	requestContentCapacity.approxDelta = 0
	requestContentCapacity.Unlock()

	assert.False(t, requestContentShouldDropForCapacity(64<<10), "above high watermark wakes sweeper without dropping yet")
	select {
	case <-LogRequestCapacityPressureNotify():
	default:
		t.Fatal("expected pressure notification above 90% high watermark")
	}

	// Pushing live delta past hard limit (2.2 MiB) trips write-side protection
	// so bursts drop raw capture cleanly instead of filling disk.
	recordRequestContentWriteBytes(400 << 10)
	assert.True(t, requestContentShouldDropForCapacity(1024))
	raw := &common.RequestContentRaw{Ref: "0000000000000000000000000000cafe", TotalBytes: 1024}
	err = storeRequestRaw(t.Context(), raw, bytes.NewReader(make([]byte, 1024)))
	assert.ErrorIs(t, err, errRequestContentCapacityExceeded)

	// Explicit 0 disables backpressure.
	common.OptionMapRWMutex.Lock()
	settings.RequestContentCapacityBytes = 0
	common.OptionMapRWMutex.Unlock()
	assert.False(t, requestContentShouldDropForCapacity(1024))
}

// TestFormatLogOtherJSONSkipsUnnecessaryWork covers the fast paths in the role
// projection: an empty payload stays empty, a row without a privileged scope
// keeps its stored text byte for byte, and the projection still strips what it
// must when a privileged scope is present.
func TestFormatLogOtherJSONSkipsUnnecessaryWork(t *testing.T) {
	assert.Equal(t, "", formatLogOtherJSON("", logOtherVisibilityUser))
	assert.Equal(t, "", formatLogOtherJSON("", logOtherVisibilityAdmin))
	assert.Equal(t, "", formatLogOtherJSON("", logOtherVisibilityRoot))

	const plain = `{"public_id":9007199254740993,"model_price":0.004}`
	for _, visibility := range []logOtherVisibility{logOtherVisibilityUser, logOtherVisibilityAdmin, logOtherVisibilityRoot} {
		assert.Equal(t, plain, formatLogOtherJSON(plain, visibility), "a row without a privileged scope keeps its stored text untouched")
	}

	const legacyKeys = `{"public_id":9007199254740993,"channel_id":7,"channel_name":"legacy-channel"}`
	assert.Equal(t, `{"public_id":9007199254740993}`, formatLogOtherJSON(legacyKeys, logOtherVisibilityUser),
		"the historical private keys are still stripped for a regular user")
	assert.Equal(t, legacyKeys, formatLogOtherJSON(legacyKeys, logOtherVisibilityAdmin),
		"the administrator projection keeps the historical channel keys")

	const scoped = `{"public_id":9007199254740993,"admin_info":{"admin_id":9007199254740995},"root_info":{"generation":18446744073709551615}}`
	assert.NotContains(t, formatLogOtherJSON(scoped, logOtherVisibilityUser), "admin_id")
	assert.Contains(t, formatLogOtherJSON(scoped, logOtherVisibilityAdmin), "admin_id")
	assert.NotContains(t, formatLogOtherJSON(scoped, logOtherVisibilityAdmin), "generation")
	assert.Equal(t, scoped, formatLogOtherJSON(scoped, logOtherVisibilityRoot))

	const rejectOnly = `{"public_id":9007199254740993,"reject_reason":"legacy-value"}`
	var adminParsed map[string]json.RawMessage
	adminReject := formatLogOtherJSON(rejectOnly, logOtherVisibilityAdmin)
	require.NoError(t, common.UnmarshalJsonStr(adminReject, &adminParsed))
	assert.NotContains(t, adminParsed, "reject_reason", "the legacy key never stays top level")
	assert.Contains(t, string(adminParsed["admin_info"]), "legacy-value", "it moves into admin_info")

	const malformed = `not-json`
	assert.Equal(t, "{}", formatLogOtherJSON(malformed, logOtherVisibilityUser))
	assert.Equal(t, "{}", formatLogOtherJSON(malformed, logOtherVisibilityAdmin))
	assert.Equal(t, malformed, formatLogOtherJSON(malformed, logOtherVisibilityRoot))
	assert.Equal(t, "{}", formatLogOtherJSON(`{"public_id":9007199254740993`, logOtherVisibilityUser),
		"a truncated object is malformed and must not reach a regular user")

	// A key spelled with a unicode escape must not slip past the plain-text
	// membership checks: the slow path decodes it and still strips the scope.
	const escapedKey = `{"public_id":9007199254740993,"\u0061dmin_info":{"admin_id":9007199254740995}}`
	assert.NotContains(t, formatLogOtherJSON(escapedKey, logOtherVisibilityUser), "admin_id")
	assert.NotContains(t, formatLogOtherJSON(escapedKey, logOtherVisibilityUser), `\u0061`)
}
