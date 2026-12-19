package model

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestStreamAuditLogsFillsChannelNameOnSharedSingleConnection exports an
// audit-filtered log carrying a channel id where the main and log databases
// share one connection, the pool is capped at one connection and the memory
// cache is off. The export reads the channel names before opening the ordered
// log cursor, so it completes and carries the channel name instead of waiting
// for the connection the cursor holds.
func TestStreamAuditLogsFillsChannelNameOnSharedSingleConnection(t *testing.T) {
	previousDB, previousLogDB := DB, LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMemory, previousRedis := common.MemoryCacheEnabled, common.RedisEnabled
	previousMaster := common.IsMasterNode
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.MemoryCacheEnabled, common.RedisEnabled = previousMemory, previousRedis
		common.IsMasterNode = previousMaster
	})
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	common.IsMasterNode = true
	// The fixture is built on its own connection; the export below runs on a pool
	// capped at one shared connection.
	fixture, err := gorm.Open(sqlite.Open(t.TempDir()+"/audit-export.db"), &gorm.Config{})
	require.NoError(t, err)
	fixturePool, err := fixture.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fixturePool.Close()) })
	DB, LOG_DB = fixture, fixture
	require.NoError(t, fixture.AutoMigrate(&Channel{}, &Log{}))

	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/audit-export-shared.db"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	DB, LOG_DB = db, db
	require.NoError(t, db.AutoMigrate(&Channel{}, &Log{}))

	require.NoError(t, db.Create(&Channel{Id: 77, Name: "primary"}).Error)
	now := time.Now().Unix()
	hit := Log{UserId: 1, Username: "u", CreatedAt: now, Type: LogTypeConsume, ModelName: "m", ChannelId: 77, RequestId: "export-with-channel",
		Other: `{"admin_info":{"request_plugins":[{"instance":"i1","plugin":"request-filter","stage":"ingress","action":"reject","hit_action":"reject","rule":"keywords"}]}}`}
	miss := Log{UserId: 1, Username: "u", CreatedAt: now - 1, Type: LogTypeConsume, ModelName: "m", ChannelId: 77, RequestId: "export-other-plugin",
		Other: `{"admin_info":{"request_plugins":[{"instance":"i1","plugin":"content-moderation","stage":"ingress","action":"reject","judgment":"confirmed"}]}}`}
	require.NoError(t, db.Create(&hit).Error)
	require.NoError(t, db.Create(&miss).Error)
	// A historical matching row outside the filter (another owner) whose
	// channel id is NULL, and a deleted channel outside the export: neither
	// may break the export or pull extra rows into it.
	require.NoError(t, db.Create(&Log{UserId: 2, Username: "v", CreatedAt: now - 2, Type: LogTypeConsume, ModelName: "m", ChannelId: 77, RequestId: "export-other-owner",
		Other: hit.Other}).Error)
	require.NoError(t, db.Exec("UPDATE logs SET channel_id = NULL WHERE request_id = ?", "export-other-owner").Error)
	var nullCount int64
	require.NoError(t, db.Model(&Log{}).Where("request_id = ? AND channel_id IS NULL", "export-other-owner").Count(&nullCount).Error)
	require.EqualValues(t, 1, nullCount, "the fixture keeps a NULL channel id row in the log table")

	done := make(chan error, 1)
	var streamed []*Log
	// The export is scoped to user 1, so the other owner's NULL-channel row is
	// outside the filter and must neither break the export nor be exported.
	go func() {
		done <- StreamAllLogs(context.Background(), LogFilter{AuditFilter: LogAuditFilterWordBlocked, AuditVisible: true, UserScope: LogUserScopeSelf, ScopeUserId: 1}, common.RoleAdminUser, func(log *Log) error {
			streamed = append(streamed, log)
			return nil
		})
	}()
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the audit-filtered export blocked on the connection held by its own log cursor")
	}
	require.Len(t, streamed, 1)
	assert.Equal(t, hit.RequestId, streamed[0].RequestId)
	assert.Equal(t, 77, streamed[0].ChannelId)
	assert.Equal(t, "primary", streamed[0].ChannelName)
	assert.NotContains(t, streamed[0].Other, "review")
}
