package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestUpdateOptionTotalCapacityPublicationDatabaseMatrix proves the total
// capacity setting uses the same post-commit readback as the request content
// capacity: an older save that publishes late cannot regress the runtime
// snapshot after a newer committed value is durably stored.
func TestUpdateOptionTotalCapacityPublicationDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, writer := range []string{"single", "bulk", "batch"} {
			t.Run(dialect+"/"+writer, func(t *testing.T) {
				db := optionTestDB(t, dialect)
				settings := operation_setting.GetLogSetting()
				previous := *settings
				t.Cleanup(func() {
					common.OptionMapRWMutex.Lock()
					*settings = previous
					common.OptionMapRWMutex.Unlock()
				})
				const key = operation_setting.TotalCapacityBytesOptionKey
				require.NoError(t, UpdateOption(key, "100"))
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				sqlDB, err := db.DB()
				require.NoError(t, err)
				sqlDB.SetMaxOpenConns(4)
				pool := &optionPublicationCommitPool{DB: sqlDB, committed: make(chan struct{}), release: make(chan struct{}), ctx: ctx}
				wrapped := db.Session(&gorm.Session{NewDB: true, Initialized: true})
				wrapped.ConnPool, wrapped.Statement.ConnPool = pool, pool
				DB = wrapped.Session(&gorm.Session{NewDB: true, Context: ctx})
				pool.hold.Store(true)
				var workers sync.WaitGroup
				var releaseOnce sync.Once
				t.Cleanup(func() {
					releaseOnce.Do(func() { close(pool.release) })
					cancel()
					workers.Wait()
					DB = db
				})
				firstResult := make(chan error, 1)
				workers.Go(func() {
					switch writer {
					case "single":
						firstResult <- UpdateOption(key, "200")
					case "bulk":
						firstResult <- UpdateOptionsBulk(map[string]string{key: "200"})
					case "batch":
						firstResult <- UpdateOrdinaryOptionsBatch(ctx, []Option{{Key: key, Value: "200"}}, AuditEventDraft{EventId: common.NewRequestId(), Action: "option.batch.test"})
					}
				})
				select {
				case <-pool.committed:
				case <-ctx.Done():
					t.Fatal("earlier capacity operation did not reach its barrier")
				}
				committed := make(chan struct{})
				pool.onCommit = func() { close(committed) }
				latestResult := make(chan error, 1)
				workers.Go(func() {
					latestResult <- UpdateOrdinaryOptionsBatch(ctx, []Option{{Key: key, Value: "0"}}, AuditEventDraft{EventId: common.NewRequestId(), Action: "option.batch.test"})
				})
				select {
				case <-committed:
				case <-ctx.Done():
					t.Fatal("latest capacity value did not commit")
				}
				require.NoError(t, <-latestResult)
				releaseOnce.Do(func() { close(pool.release) })
				require.NoError(t, <-firstResult)
				workers.Wait()
				var stored Option
				require.NoError(t, db.Where(&Option{Key: key}).Take(&stored).Error)
				assert.Equal(t, "0", stored.Value)
				common.OptionMapRWMutex.RLock()
				assert.Equal(t, "0", common.OptionMap[key], "an older publisher cannot regress the committed total capacity")
				assert.EqualValues(t, 0, settings.TotalCapacityBytes)
				common.OptionMapRWMutex.RUnlock()
				assert.Zero(t, operation_setting.LogTotalCapacityBytes())
			})
		}
	}
}
