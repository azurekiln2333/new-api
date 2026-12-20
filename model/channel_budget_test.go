package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestChannelBudgetDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "budgets.db"))
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN missing")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN missing")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			require.NoError(t, err)
			connection, err := db.DB()
			require.NoError(t, err)
			connection.SetMaxOpenConns(12)
			oldDB, oldType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			initCol()
			t.Cleanup(func() {
				activatedChannelBudgetDatabases.Delete(db)
				DB = oldDB
				common.SetMainDatabaseType(oldType)
				initCol()
				require.NoError(t, connection.Close())
			})
			t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
			tables := []any{&ChannelBudgetReservationItem{}, &ChannelBudgetReservation{}, &ChannelBudgetOperation{}, &ChannelBudgetAccount{}, &ChannelKeyEntry{}, &ModelChannelPriority{}, &ModelKeyRoute{}, &ChannelModelFingerprint{}, &Channel{}, &Option{}, &User{}, &Task{}, &Token{}, &Ability{}}
			require.NoError(t, db.Migrator().DropTable(tables...))
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(tables...)) })
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("engine=%s version=%s", dialect, version)
			// Representative pre-ledger channel data is not imported as used budget.
			require.NoError(t, db.AutoMigrate(&Channel{}, &Option{}, &ChannelModelFingerprint{}))
			channel := Channel{Name: "budget-upgrade", Key: "upstream", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, Balance: 12.5, UsedQuota: 900}
			require.NoError(t, db.Create(&channel).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&ChannelKeyEntry{}))
				require.NoError(t, MigrateChannelBudgets(db))
			}
			t.Run("transaction activation uses its own connection and does not leak on rollback", func(t *testing.T) {
				connection.SetMaxOpenConns(1)
				defer connection.SetMaxOpenConns(12)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				rollback := errors.New("rollback activation fixture")
				err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					if err := tx.Create(&Option{Key: channelBudgetActivationKey, Value: "1"}).Error; err != nil {
						return err
					}
					view, err := SetChannelBudgetLimitTx(tx, BudgetScopeChannel, int64(channel.Id), 0, true, 50)
					if err != nil {
						return err
					}
					assert.True(t, view.LedgerEnabled)
					view, err = ResetChannelBudgetUsageTx(tx, BudgetResetRequest{
						Scope: BudgetScopeChannel, ScopeID: int64(channel.Id), ExpectedVersion: view.ConfigVersion,
						OperationID: dialect + ":rollback-activation-reset",
					})
					if err != nil {
						return err
					}
					assert.True(t, view.LedgerEnabled)
					return rollback
				})
				require.ErrorIs(t, err, rollback)
				active, err := ActiveChannelBudget(ctx)
				require.NoError(t, err)
				assert.False(t, active, "an uncommitted marker must not activate later requests")
			})
			var unchanged Channel
			require.NoError(t, db.First(&unchanged, channel.Id).Error)
			assert.Equal(t, 12.5, unchanged.Balance)
			assert.EqualValues(t, 900, unchanged.UsedQuota)
			first := ChannelKeyEntry{ChannelId: channel.Id, Key: "same-credential", Status: common.ChannelStatusEnabled, ConfigRevision: 1, ScopeMode: "all"}
			second := ChannelKeyEntry{ChannelId: channel.Id, Key: "same-credential", Status: common.ChannelStatusEnabled, ConfigRevision: 1, ScopeMode: "all", BoundUserId: 2, Position: 1}
			require.NoError(t, db.Create(&first).Error)
			require.NoError(t, db.Create(&second).Error)
			// Batching is a rollout prerequisite only for an activated ledger: an
			// inactive one keeps its existing behaviour and writes no marker.
			oldBatch := common.BatchUpdateEnabled
			t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
			common.BatchUpdateEnabled = true
			require.NoError(t, InitializeChannelBudgets(), "an inactive ledger does not require batching off")
			require.NoError(t, EnsureChannelBudgetRuntimePrerequisite(), "inactive admission is untouched by batching")
			var marker Option
			require.ErrorIs(t, db.Where(map[string]any{"key": channelBudgetActivationKey}).First(&marker).Error, gorm.ErrRecordNotFound)
			// Activation under batching is refused and writes no marker, because a
			// cache-hit pre-consume would only be queued for the database.
			t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
			require.ErrorContains(t, InitializeChannelBudgets(), "BATCH_UPDATE_ENABLED=false")
			require.ErrorIs(t, db.Where(map[string]any{"key": channelBudgetActivationKey}).First(&marker).Error, gorm.ErrRecordNotFound)
			// Activation can run before startup copies the environment into the
			// runtime flag, so the env value alone must refuse to write the marker.
			common.BatchUpdateEnabled = false
			t.Setenv("BATCH_UPDATE_ENABLED", "true")
			require.ErrorContains(t, InitializeChannelBudgets(), "BATCH_UPDATE_ENABLED=false")
			require.ErrorIs(t, db.Where(map[string]any{"key": channelBudgetActivationKey}).First(&marker).Error, gorm.ErrRecordNotFound)
			t.Setenv("BATCH_UPDATE_ENABLED", "false")
			require.NoError(t, InitializeChannelBudgets())
			require.NoError(t, InitializeChannelBudgets())
			require.NoError(t, EnsureChannelBudgetRuntimePrerequisite())
			require.NoError(t, db.Where(map[string]any{"key": channelBudgetActivationKey}).First(&marker).Error)
			assert.Equal(t, "1", marker.Value)
			// The runtime flag alone is still rejected, and cleared afterwards so the
			// remainder of the matrix does not observe batching as enabled.
			common.BatchUpdateEnabled = true
			assert.True(t, ChannelBudgetsEnabled(), "the durable marker still activates the ledger")
			require.ErrorContains(t, EnsureChannelBudgetRuntimePrerequisite(), "BATCH_UPDATE_ENABLED=false")
			common.BatchUpdateEnabled = false
			require.NoError(t, EnsureChannelBudgetRuntimePrerequisite())
			// An env-only batcher is rejected on the same path, and restored for the
			// remaining subtests.
			t.Setenv("BATCH_UPDATE_ENABLED", "true")
			require.ErrorContains(t, EnsureChannelBudgetRuntimePrerequisite(), "BATCH_UPDATE_ENABLED=false")
			t.Setenv("BATCH_UPDATE_ENABLED", "false")
			require.NoError(t, EnsureChannelBudgetRuntimePrerequisite())
			t.Run("durable activation cannot be disabled", func(t *testing.T) {
				t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
				require.ErrorContains(t, InitializeChannelBudgets(), "must remain enabled")
				assert.True(t, ChannelBudgetsEnabled())
				require.NoError(t, db.Migrator().DropTable(&ChannelBudgetOperation{}))
				require.Error(t, InitializeChannelBudgets())
				require.NoError(t, MigrateChannelBudgets(db))
			})
			t.Run("activation storage failure is never unlimited", func(t *testing.T) {
				activatedChannelBudgetDatabases.Delete(db)
				t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
				queries := db.Callback().Query()
				const hook = "test:channel_budget_marker_failure"
				require.NoError(t, queries.Before("gorm:query").Register(hook, func(tx *gorm.DB) {
					if tx.Statement.Table == "options" {
						tx.AddError(errors.New("activation store unavailable"))
					}
				}))
				t.Cleanup(func() { require.NoError(t, queries.Remove(hook)) })
				active, err := ActiveChannelBudget(context.Background())
				require.ErrorContains(t, err, "activation store unavailable")
				assert.False(t, active)
				assert.True(t, ChannelBudgetsEnabled(), "failure must enter fail-closed authoritative admission")
				require.Error(t, InitializeChannelBudgets())
				require.NoError(t, queries.Remove(hook))
			})
			ctx := context.Background()
			t.Run("user model catalog batches allocations and budgets without changing eligibility", func(t *testing.T) {
				const catalogSize = 201
				channels := make([]Channel, catalogSize)
				want := map[string]bool{}
				for i := range channels {
					name := fmt.Sprintf("catalog-public-%03d", i)
					channels[i] = Channel{
						Name: name, Key: "same-catalog-credential", Models: name, Group: "catalog-group",
						Status: common.ChannelStatusEnabled, Hidden: i == 0,
						ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeySize: 1, KeyEntryRevision: 1},
					}
					if i < 1 || i > 8 || i == 2 {
						want[name] = true
					}
				}
				channels[2].Group = "other-group"
				channels[7].OtherSettings = `{"group_models":{"catalog-group":["different-model"]}}`
				require.NoError(t, db.CreateInBatches(&channels, 100).Error)
				ids := make([]int, 0, len(channels))
				entries := make([]ChannelKeyEntry, len(channels))
				for i := range channels {
					ids = append(ids, channels[i].Id)
					entries[i] = ChannelKeyEntry{ChannelId: channels[i].Id, Key: "same-catalog-credential", ScopeMode: "all", Status: common.ChannelStatusEnabled, ConfigRevision: 1}
				}
				entries[1].BoundUserId = 8
				entries[2].BoundUserId = 7
				entries[3].ScopeMode, entries[3].Models = "allowlist", "[]"
				entries[4].Status = common.ChannelStatusManuallyDisabled
				entries[8].RetiredAt = 1
				require.NoError(t, db.CreateInBatches(&entries, 100).Error)
				accounts := []ChannelBudgetAccount{
					{ChannelId: channels[5].Id, ScopeType: BudgetScopeKey, ScopeId: entries[5].Id, Enabled: true, LimitQuota: 0},
					{ChannelId: channels[6].Id, ScopeType: BudgetScopeChannel, ScopeId: int64(channels[6].Id), Enabled: true, LimitQuota: 0},
				}
				require.NoError(t, db.Create(&accounts).Error)
				t.Cleanup(func() {
					require.NoError(t, db.Where("channel_id IN ?", ids).Delete(&ChannelBudgetAccount{}).Error)
					require.NoError(t, db.Where("channel_id IN ?", ids).Delete(&ChannelKeyEntry{}).Error)
					require.NoError(t, db.Where("id IN ?", ids).Delete(&Channel{}).Error)
				})
				reads := map[string]int{}
				const observe = "test:user_model_catalog_reads"
				require.NoError(t, db.Callback().Query().After("gorm:query").Register(observe, func(tx *gorm.DB) {
					reads[tx.Statement.Table]++
				}))
				t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(observe)) })
				available, err := ModelsAvailableToUserGroups(t.Context(), []string{"catalog-group"}, 7)
				require.NoError(t, err)
				assert.Equal(t, want, available, "hidden channels remain public model contributors; owner, scope, status and budget still apply")
				assert.LessOrEqual(t, reads["channels"], 3)
				assert.LessOrEqual(t, reads["channel_key_entries"], 2, "allocation reads scale by bounded batches, not channels")
				assert.LessOrEqual(t, reads["channel_budget_accounts"], 4, "channel and Key budgets are batched")
				t.Logf("catalog channels=%d queries=%v models=%d", catalogSize, reads, len(available))
				require.NoError(t, db.Callback().Query().Remove(observe))

				const fail = "test:user_model_catalog_storage_failure"
				t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(fail)) })
				for _, table := range []string{"channel_key_entries", "channel_budget_accounts"} {
					require.NoError(t, db.Callback().Query().Before("gorm:query").Register(fail, func(tx *gorm.DB) {
						if tx.Statement.Table == table {
							tx.AddError(errors.New("catalog storage unavailable"))
						}
					}))
					available, err := ModelsAvailableToUserGroups(t.Context(), []string{"catalog-group"}, 7)
					require.ErrorContains(t, err, "catalog storage unavailable")
					assert.Nil(t, available, "a failed later batch cannot return a partial successful catalog")
					require.NoError(t, db.Callback().Query().Remove(fail))
				}
				cancelled, cancel := context.WithCancel(t.Context())
				cancel()
				available, err = ModelsAvailableToUserGroups(cancelled, []string{"catalog-group"}, 7)
				require.ErrorIs(t, err, context.Canceled)
				assert.Nil(t, available)
			})
			reserve := func(name string, id int64, user int, amount int64) (*ChannelBudgetReservation, error) {
				return ReserveChannelBudgets(ctx, BudgetReserveRequest{AttemptKey: dialect + ":" + name, Selection: BudgetSelection{ChannelID: channel.Id, AllocationID: id, AllocationRevision: 1, UserID: user, Group: "default", ModelName: "m"}, ReserveQuota: amount})
			}
			channelView, err := SetChannelBudgetLimit(ctx, BudgetScopeChannel, int64(channel.Id), 0, true, 100)
			require.NoError(t, err)
			keyView, err := SetChannelBudgetLimit(ctx, BudgetScopeKey, first.Id, 0, true, 60)
			require.NoError(t, err)
			held, err := reserve("held", first.Id, 1, 40)
			require.NoError(t, err)
			_, err = reserve("reject-key", first.Id, 1, 30)
			require.ErrorIs(t, err, ErrBudgetExhausted)
			current, err := ReadChannelBudget(ctx, BudgetScopeChannel, int64(channel.Id))
			require.NoError(t, err)
			assert.EqualValues(t, 40, current.ReservedQuota)
			_, err = SetChannelBudgetLimit(ctx, BudgetScopeChannel, int64(channel.Id), 0, true, 500)
			require.ErrorIs(t, err, ErrBudgetStaleVersion)
			keyView, err = ResetChannelBudgetUsage(ctx, BudgetResetRequest{Scope: BudgetScopeKey, ScopeID: first.Id, ExpectedVersion: keyView.ConfigVersion, OperationID: dialect + ":reset"})
			require.NoError(t, err)
			assert.EqualValues(t, 40, keyView.ReservedQuota)
			again, err := ResetChannelBudgetUsage(ctx, BudgetResetRequest{Scope: BudgetScopeKey, ScopeID: first.Id, ExpectedVersion: 1, OperationID: dialect + ":reset"})
			require.NoError(t, err)
			assert.Equal(t, keyView, again)
			require.NoError(t, SettleChannelBudgets(ctx, BudgetSettleRequest{ReservationID: held.Id, Revision: 1, TotalActualQuota: 70, Final: true}))
			require.NoError(t, SettleChannelBudgets(ctx, BudgetSettleRequest{ReservationID: held.Id, Revision: 1, TotalActualQuota: 70, Final: true}))
			used, err := ReadChannelBudget(ctx, BudgetScopeKey, first.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 70, used.PeriodUsedQuota)
			assert.Zero(t, used.ReservedQuota)
			assert.True(t, used.Exhausted)
			_, err = reserve("zero-exhausted", first.Id, 1, 0)
			require.ErrorIs(t, err, ErrBudgetExhausted)
			_, err = ResetChannelBudgetUsage(ctx, BudgetResetRequest{Scope: BudgetScopeKey, ScopeID: first.Id, ExpectedVersion: used.ConfigVersion, OperationID: dialect + ":reset-after-settle"})
			require.NoError(t, err)
			require.NoError(t, RefundChannelBudgets(ctx, BudgetRefundRequest{ReservationID: held.Id, Revision: 2}))
			require.NoError(t, RefundChannelBudgets(ctx, BudgetRefundRequest{ReservationID: held.Id, Revision: 2}))
			used, err = ReadChannelBudget(ctx, BudgetScopeKey, first.Id)
			require.NoError(t, err)
			assert.Zero(t, used.PeriodUsedQuota)
			assert.Zero(t, used.LifetimeUsedQuota)
			_, err = reserve("wrong-owner", second.Id, 1, 1)
			require.ErrorIs(t, err, ErrBudgetAllocationInvalid)
			private, err := reserve("private", second.Id, 2, 10)
			require.NoError(t, err)
			require.NoError(t, SettleChannelBudgets(ctx, BudgetSettleRequest{ReservationID: private.Id, Revision: 1, TotalActualQuota: 20}))
			require.NoError(t, SettleChannelBudgets(ctx, BudgetSettleRequest{ReservationID: private.Id, Revision: 2, TotalActualQuota: 5, Final: true}))
			used, err = ReadChannelBudget(ctx, BudgetScopeKey, second.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 5, used.LifetimeUsedQuota)
			require.ErrorIs(t, SettleChannelBudgets(ctx, BudgetSettleRequest{ReservationID: private.Id, Revision: 1, TotalActualQuota: 20}), ErrBudgetStaleRevision)
			// Desired settlement survives retry independently from user funding.
			queued, err := reserve("reconcile", first.Id, 1, 5)
			require.NoError(t, err)
			require.NoError(t, QueueChannelBudgetSettlement(ctx, BudgetSettleRequest{ReservationID: queued.Id, Revision: 1, TotalActualQuota: 7, Final: true}, false))
			require.ErrorIs(t, QueueChannelBudgetSettlement(ctx, BudgetSettleRequest{ReservationID: queued.Id, Revision: 1, TotalActualQuota: 7}, false), ErrBudgetAttemptConflict)
			count, err := ReconcileChannelBudgets(ctx, 10)
			require.NoError(t, err)
			assert.Equal(t, 1, count)
			count, err = ReconcileChannelBudgets(ctx, 10)
			require.NoError(t, err)
			assert.Zero(t, count)
			pending, err := reserve("ambiguous", first.Id, 1, 4)
			require.NoError(t, err)
			require.NoError(t, MarkChannelBudgetForwarded(ctx, pending.Id))
			require.NoError(t, db.Model(pending).Update("expires_at", 1).Error)
			_, err = RecoverExpiredChannelBudgetReservations(ctx, time.Now().Unix(), 20)
			require.NoError(t, err)
			var retained ChannelBudgetReservation
			require.NoError(t, db.First(&retained, pending.Id).Error)
			assert.Equal(t, BudgetReservationPhasePending, retained.Phase)
			assert.True(t, retained.NeedsReconciliation)
			require.NoError(t, RefundChannelBudgets(ctx, BudgetRefundRequest{ReservationID: pending.Id, Revision: 1}))
			// Independent channel accounts still share capacity across both allocations.
			_, err = SetChannelBudgetLimit(ctx, BudgetScopeChannel, int64(channel.Id), channelView.ConfigVersion, true, 15)
			require.NoError(t, err)
			var wg sync.WaitGroup
			start := make(chan struct{})
			results := make(chan error, 2)
			for i := range 2 {
				wg.Go(func() { <-start; _, err := reserve(fmt.Sprintf("concurrent-%d", i), second.Id, 2, 10); results <- err })
			}
			close(start)
			wg.Wait()
			close(results)
			rejected := 0
			for err := range results {
				if errors.Is(err, ErrBudgetExhausted) {
					rejected++
				} else {
					require.NoError(t, err)
				}
			}
			assert.Equal(t, 2, rejected, "existing actual usage leaves less than ten; no overshoot")
			t.Run("task funding and recovery survive channel deletion", func(t *testing.T) {
				require.NoError(t, db.AutoMigrate(&User{}, &Task{}, &Token{}, &UserSubscription{}, &Ability{}, &ModelChannelPriority{}, &ModelKeyRoute{}, &ChannelModelFingerprint{}))
				user := User{Username: "settlement-owner", Quota: 80}
				require.NoError(t, db.Create(&user).Error)
				token := Token{UserId: user.Id, Key: "settlement-token", RemainQuota: 30, UsedQuota: 20}
				require.NoError(t, db.Create(&token).Error)
				channel := Channel{Name: "deleted-task-channel", Key: "upstream", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&channel).Error)
				entry := ChannelKeyEntry{ChannelId: channel.Id, Key: "upstream", Status: common.ChannelStatusEnabled, ScopeMode: "all", ConfigRevision: 1}
				require.NoError(t, db.Create(&entry).Error)
				reservation, err := ReserveChannelBudgets(ctx, BudgetReserveRequest{
					AttemptKey: dialect + ":task-refund", ReserveQuota: 20,
					Selection: BudgetSelection{ChannelID: channel.Id, AllocationID: entry.Id, AllocationRevision: 1, UserID: user.Id, Group: "default", ModelName: "m"},
				})
				require.NoError(t, err)
				task := Task{TaskID: "task-refund", ChannelId: channel.Id, UserId: user.Id, Quota: 20, Status: TaskStatusInProgress,
					PrivateData: TaskPrivateData{BudgetReservationId: reservation.Id, TokenId: token.Id}}
				creates := db.Callback().Create()
				const failTaskInsert = "test:fail_task_insert_after_budget_link"
				require.NoError(t, creates.Before("gorm:create").Register(failTaskInsert, func(tx *gorm.DB) {
					if tx.Statement.Table == "tasks" {
						tx.AddError(errors.New("task insert failed"))
					}
				}))
				t.Cleanup(func() { _ = creates.Remove(failTaskInsert) })
				require.ErrorContains(t, task.InsertWithContext(ctx), "task insert failed")
				unlinked, err := ReadChannelBudgetReservation(ctx, reservation.Id)
				require.NoError(t, err)
				assert.Empty(t, unlinked.TaskId)
				require.NoError(t, creates.Remove(failTaskInsert))
				require.NoError(t, task.InsertWithContext(ctx))
				linked, err := ReadChannelBudgetReservation(ctx, reservation.Id)
				require.NoError(t, err)
				assert.Equal(t, task.TaskID, linked.TaskId)
				require.NoError(t, SettleChannelBudgets(ctx, BudgetSettleRequest{ReservationID: reservation.Id, Revision: 1, TotalActualQuota: 20}))
				require.NoError(t, channel.Delete())
				require.NoError(t, channel.Delete(), "deletion remains idempotent")
				var retired ChannelKeyEntry
				require.NoError(t, db.First(&retired, entry.Id).Error)
				assert.Positive(t, retired.RetiredAt)
				task.Status = TaskStatusFailure
				replayed := task
				updates := db.Callback().Update()
				const failFunding = "test:fail_funding_after_terminal_cas"
				require.NoError(t, updates.Before("gorm:update").Register(failFunding, func(tx *gorm.DB) {
					if tx.Statement.Table == "users" {
						tx.AddError(errors.New("funding update failed"))
					}
				}))
				t.Cleanup(func() { _ = updates.Remove(failFunding) })
				_, won, err := CommitTaskBudgetTerminalTransition(ctx, &task, TaskStatusInProgress, 0, 0, true)
				require.ErrorContains(t, err, "funding update failed")
				assert.False(t, won)
				var persisted Task
				require.NoError(t, db.First(&persisted, task.ID).Error)
				assert.Equal(t, TaskStatus(TaskStatusInProgress), persisted.Status)
				assert.Equal(t, 20, persisted.Quota)
				require.NoError(t, updates.Remove(failFunding))
				const failToken = "test:fail_token_after_terminal_funding"
				require.NoError(t, updates.Before("gorm:update").Register(failToken, func(tx *gorm.DB) {
					if tx.Statement.Table == "tokens" {
						tx.AddError(errors.New("token update failed"))
					}
				}))
				t.Cleanup(func() { _ = updates.Remove(failToken) })
				_, won, err = CommitTaskBudgetTerminalTransition(ctx, &task, TaskStatusInProgress, 0, 0, true)
				require.ErrorContains(t, err, "token update failed")
				assert.False(t, won)
				require.NoError(t, db.First(&persisted, task.ID).Error)
				assert.Equal(t, TaskStatus(TaskStatusInProgress), persisted.Status)
				assert.Equal(t, 20, persisted.Quota)
				var storedUser User
				require.NoError(t, db.First(&storedUser, user.Id).Error)
				assert.Equal(t, 80, storedUser.Quota)
				var storedToken Token
				require.NoError(t, db.First(&storedToken, token.Id).Error)
				assert.Equal(t, 30, storedToken.RemainQuota)
				assert.Equal(t, 20, storedToken.UsedQuota)
				require.NoError(t, updates.Remove(failToken))
				delta, won, err := CommitTaskBudgetTerminalTransition(ctx, &task, TaskStatusInProgress, 0, 0, true)
				require.NoError(t, err)
				require.True(t, won)
				assert.Equal(t, -20, delta)
				require.NoError(t, db.First(&persisted, task.ID).Error)
				assert.Equal(t, TaskStatus(TaskStatusFailure), persisted.Status)
				assert.Zero(t, persisted.Quota)
				require.NoError(t, db.First(&storedUser, user.Id).Error)
				assert.Equal(t, 100, storedUser.Quota)

				// A failed ledger write leaves funding committed and a recoverable target.
				hook := "test:fail_task_budget_counter_update"
				require.NoError(t, updates.Before("gorm:update").Register(hook, func(tx *gorm.DB) {
					if tx.Statement.Table == "channel_budget_accounts" {
						tx.AddError(errors.New("ledger counter write failed"))
					}
				}))
				t.Cleanup(func() { _ = updates.Remove(hook) })
				require.ErrorContains(t, ApplyQueuedChannelBudgetSettlement(ctx, reservation.Id), "ledger counter write failed")
				delta, err = QueueTaskBudgetSettlement(ctx, &replayed, 0, 0, true)
				require.NoError(t, err)
				assert.Zero(t, delta)
				require.NoError(t, updates.Remove(hook))
				count, err := ReconcileChannelBudgets(ctx, 10)
				require.NoError(t, err)
				assert.Equal(t, 1, count)
				settled, err := ReadChannelBudgetReservation(ctx, reservation.Id)
				require.NoError(t, err)
				assert.Equal(t, BudgetReservationPhaseReleased, settled.Phase)
				assert.False(t, settled.ReconcilePending)
				require.NoError(t, db.First(&storedUser, user.Id).Error)
				assert.Equal(t, 100, storedUser.Quota)
				require.NoError(t, db.First(&storedToken, token.Id).Error)
				assert.Equal(t, 50, storedToken.RemainQuota)
				assert.Zero(t, storedToken.UsedQuota)

				// A subscription-funded terminal settlement caps the subscription at
				// its total while the task, token and budget keep the actual cost.
				// channel.Delete retired the channel and its allocation, so rebuild an
				// active channel and allocation and fund an independent token for the
				// second charge.
				subChannel := Channel{Name: "subscription-task-channel", Key: "upstream", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&subChannel).Error)
				subEntry := ChannelKeyEntry{ChannelId: subChannel.Id, Key: "upstream", Status: common.ChannelStatusEnabled, ScopeMode: "all", ConfigRevision: 1}
				require.NoError(t, db.Create(&subEntry).Error)
				sub := UserSubscription{UserId: user.Id, AmountTotal: 100, AmountUsed: 60, Status: "active"}
				require.NoError(t, db.Create(&sub).Error)
				subToken := Token{UserId: user.Id, Key: "subscription-task-token", RemainQuota: 100, UsedQuota: 0}
				require.NoError(t, db.Create(&subToken).Error)
				chargedReservation, err := ReserveChannelBudgets(ctx, BudgetReserveRequest{
					AttemptKey: dialect + ":task-subscription-cap", ReserveQuota: 40,
					Selection: BudgetSelection{ChannelID: subChannel.Id, AllocationID: subEntry.Id, AllocationRevision: 1, UserID: user.Id, Group: "default", ModelName: "m"},
				})
				require.NoError(t, err)
				require.NoError(t, MarkChannelBudgetForwarded(ctx, chargedReservation.Id))
				// Submission: the task row, its prepaid charge (40) and the open
				// ledger target commit together; the submission's initial
				// settlement then moves the hold into usage.
				chargedTask := Task{TaskID: "task-subscription-cap", ChannelId: subChannel.Id, UserId: user.Id, Quota: 40, Status: TaskStatusInProgress,
					PrivateData: TaskPrivateData{BudgetReservationId: chargedReservation.Id, TokenId: subToken.Id, BillingSource: "subscription", SubscriptionId: sub.Id,
						AllocationId: subEntry.Id, AllocationRevision: 1}}
				var committed *TaskBudgetInsertResult
				require.NoError(t, db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					var insertErr error
					committed, insertErr = InsertTaskWithBudgetSubmit(tx, &chargedTask, nil, TaskBudgetSubmit{
						Total: 40, Delta: 40, SubscriptionID: sub.Id, TokenID: subToken.Id,
					})
					return insertErr
				}))
				require.Equal(t, chargedReservation.Id, committed.ReservationID)
				require.NoError(t, ApplySubmissionChannelBudgetSettlement(ctx, committed.ReservationID, committed.DesiredRevision))
				openReservation, err := ReadChannelBudgetReservation(ctx, chargedReservation.Id)
				require.NoError(t, err)
				assert.Equal(t, BudgetReservationPhaseOpen, openReservation.Phase)
				assert.False(t, openReservation.ReconcilePending)
				assert.EqualValues(t, 40, openReservation.SettledQuota)
				var prepaid UserSubscription
				require.NoError(t, db.First(&prepaid, sub.Id).Error)
				assert.EqualValues(t, 100, prepaid.AmountUsed, "the prepaid 40 fills the plan from 60")
				var prepaidToken Token
				require.NoError(t, db.First(&prepaidToken, subToken.Id).Error)
				assert.Equal(t, 60, prepaidToken.RemainQuota)
				assert.Equal(t, 40, prepaidToken.UsedQuota)

				// Terminal settlement to 70: the task moves 40 -> 70 and charges
				// the remaining 30, while the subscription is already exhausted.
				chargedTask.Status = TaskStatusSuccess
				delta, won, err = CommitTaskBudgetTerminalTransition(ctx, &chargedTask, TaskStatusInProgress, 70, sub.Id, false)
				require.NoError(t, err)
				assert.True(t, won)
				assert.Equal(t, 30, delta)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, chargedReservation.Id))
				var capped UserSubscription
				require.NoError(t, db.First(&capped, sub.Id).Error)
				assert.EqualValues(t, 100, capped.AmountUsed, "settlement caps the subscription at its total")
				var settledTask Task
				require.NoError(t, db.First(&settledTask, chargedTask.ID).Error)
				assert.Equal(t, TaskStatus(TaskStatusSuccess), settledTask.Status)
				assert.Equal(t, 70, settledTask.Quota, "the task keeps the actual cost")
				var chargedToken Token
				require.NoError(t, db.First(&chargedToken, subToken.Id).Error)
				assert.Equal(t, 30, chargedToken.RemainQuota, "the token keeps the actual settled delta: 100 - 40 - 30")
				assert.Equal(t, 70, chargedToken.UsedQuota)
				require.NoError(t, db.First(&storedUser, user.Id).Error)
				assert.Equal(t, 100, storedUser.Quota, "a subscription settlement does not touch the wallet")
				settledReservation, err := ReadChannelBudgetReservation(ctx, chargedReservation.Id)
				require.NoError(t, err)
				assert.Equal(t, BudgetReservationPhaseSettled, settledReservation.Phase)
				assert.EqualValues(t, 70, settledReservation.SettledQuota)

				// Replaying the same terminal settlement is a no-op for every side.
				replayDelta, replayedWon, err := CommitTaskBudgetTerminalTransition(ctx, &chargedTask, TaskStatusInProgress, 70, sub.Id, false)
				require.NoError(t, err)
				assert.False(t, replayedWon)
				assert.Zero(t, replayDelta)
				require.NoError(t, db.First(&capped, sub.Id).Error)
				assert.EqualValues(t, 100, capped.AmountUsed)
				require.NoError(t, db.First(&chargedToken, subToken.Id).Error)
				assert.Equal(t, 30, chargedToken.RemainQuota)

				// Capped submission then failure: the task was pre-paid 40 and its
				// submission delta of 30 was capped away (the subscription was
				// already at its total). Refunding the book cost of 70 would take
				// 30 from other requests; the subscription only gets back the 40 it
				// was actually charged, so its used amount returns to 60.
				cappedChannel := Channel{Name: "subscription-refund-channel", Key: "upstream", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&cappedChannel).Error)
				cappedEntry := ChannelKeyEntry{ChannelId: cappedChannel.Id, Key: "upstream", Status: common.ChannelStatusEnabled, ScopeMode: "all", ConfigRevision: 1}
				require.NoError(t, db.Create(&cappedEntry).Error)
				refundSub := UserSubscription{UserId: user.Id, AmountTotal: 100, AmountUsed: 60, Status: "active"}
				require.NoError(t, db.Create(&refundSub).Error)
				refundToken := Token{UserId: user.Id, Key: "subscription-refund-token", RemainQuota: 60, UsedQuota: 40}
				require.NoError(t, db.Create(&refundToken).Error)
				// The request pre-paid 40 on the subscription before the task was
				// submitted (amount_used 60 -> 100).
				require.NoError(t, db.Model(&refundSub).Update("amount_used", 100).Error)
				refundReservation, err := ReserveChannelBudgets(ctx, BudgetReserveRequest{
					AttemptKey: dialect + ":task-subscription-refund", ReserveQuota: 40,
					Selection: BudgetSelection{ChannelID: cappedChannel.Id, AllocationID: cappedEntry.Id, AllocationRevision: 1, UserID: user.Id, Group: "default", ModelName: "m"},
				})
				require.NoError(t, err)
				require.NoError(t, MarkChannelBudgetForwarded(ctx, refundReservation.Id))
				refundTask := Task{TaskID: "task-subscription-refund", ChannelId: cappedChannel.Id, UserId: user.Id, Quota: 70, Status: TaskStatusInProgress,
					PrivateData: TaskPrivateData{BudgetReservationId: refundReservation.Id, TokenId: refundToken.Id, BillingSource: "subscription", SubscriptionId: refundSub.Id,
						AllocationId: cappedEntry.Id, AllocationRevision: 1}}
				refundCommitted, err := InsertTaskWithBudgetSubmit(db, &refundTask, nil, TaskBudgetSubmit{
					Total: 70, Delta: 30, SubscriptionID: refundSub.Id, TokenID: refundToken.Id,
				})
				require.NoError(t, err)
				assert.Zero(t, refundCommitted.SubscriptionDelta, "the capped submission delta is not charged to the subscription")
				require.NoError(t, ApplySubmissionChannelBudgetSettlement(ctx, refundCommitted.ReservationID, refundCommitted.DesiredRevision))
				var storedTask Task
				require.NoError(t, db.First(&storedTask, refundTask.ID).Error)
				assert.Equal(t, 70, storedTask.Quota)
				assert.EqualValues(t, 40, *storedTask.PrivateData.SubscriptionCharged, "the persisted charge is the prepaid 40")
				var afterSubmit UserSubscription
				require.NoError(t, db.First(&afterSubmit, refundSub.Id).Error)
				assert.EqualValues(t, 100, afterSubmit.AmountUsed)
				var afterSubmitToken Token
				require.NoError(t, db.First(&afterSubmitToken, refundToken.Id).Error)
				assert.Equal(t, 30, afterSubmitToken.RemainQuota, "the token is charged the full 30 submission delta: 60 - 30")

				storedTask.Status = TaskStatusFailure
				storedTask.FailReason = "Task timed out"
				refundDelta, refundWon, err := CommitTaskBudgetTerminalTransition(ctx, &storedTask, TaskStatusInProgress, 0, refundSub.Id, true)
				require.NoError(t, err)
				assert.True(t, refundWon)
				assert.Equal(t, -70, refundDelta, "the token and task refund the full book cost")
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, refundReservation.Id))
				var afterFailure UserSubscription
				require.NoError(t, db.First(&afterFailure, refundSub.Id).Error)
				assert.EqualValues(t, 60, afterFailure.AmountUsed, "the refund returns only the 40 the subscription was actually charged")
				var failedTask Task
				require.NoError(t, db.First(&failedTask, refundTask.ID).Error)
				assert.Equal(t, TaskStatus(TaskStatusFailure), failedTask.Status)
				assert.Zero(t, failedTask.Quota)
				assert.Zero(t, failedTask.PrivateData.SubscriptionChargedValue())
				var refundedToken Token
				require.NoError(t, db.First(&refundedToken, refundToken.Id).Error)
				assert.Equal(t, 100, refundedToken.RemainQuota)
				assert.Zero(t, refundedToken.UsedQuota)
				failedReservation, err := ReadChannelBudgetReservation(ctx, refundReservation.Id)
				require.NoError(t, err)
				assert.Equal(t, BudgetReservationPhaseReleased, failedReservation.Phase)
				assert.Zero(t, failedReservation.SettledQuota)
				require.NoError(t, db.First(&storedUser, user.Id).Error)
				assert.Equal(t, 100, storedUser.Quota, "the wallet is untouched by a subscription task")

				// Downward recalculation of a capped submission: the book cost
				// drops 70 -> 50 but the subscription was only charged 40, so the
				// freed 20 is not taken from other requests' usage either.
				recalcSub := UserSubscription{UserId: user.Id, AmountTotal: 100, AmountUsed: 100, Status: "active"}
				require.NoError(t, db.Create(&recalcSub).Error)
				recalcToken := Token{UserId: user.Id, Key: "subscription-recalc-token", RemainQuota: 60, UsedQuota: 40}
				require.NoError(t, db.Create(&recalcToken).Error)
				recalcReservation, err := ReserveChannelBudgets(ctx, BudgetReserveRequest{
					AttemptKey: dialect + ":task-subscription-recalc", ReserveQuota: 40,
					Selection: BudgetSelection{ChannelID: cappedChannel.Id, AllocationID: cappedEntry.Id, AllocationRevision: 1, UserID: user.Id, Group: "default", ModelName: "m"},
				})
				require.NoError(t, err)
				require.NoError(t, MarkChannelBudgetForwarded(ctx, recalcReservation.Id))
				recalcTask := Task{TaskID: "task-subscription-recalc", ChannelId: cappedChannel.Id, UserId: user.Id, Quota: 70, Status: TaskStatusInProgress,
					PrivateData: TaskPrivateData{BudgetReservationId: recalcReservation.Id, TokenId: recalcToken.Id, BillingSource: "subscription", SubscriptionId: recalcSub.Id,
						AllocationId: cappedEntry.Id, AllocationRevision: 1}}
				recalcCommitted, err := InsertTaskWithBudgetSubmit(db, &recalcTask, nil, TaskBudgetSubmit{
					Total: 70, Delta: 30, SubscriptionID: recalcSub.Id, TokenID: recalcToken.Id,
				})
				require.NoError(t, err)
				require.NoError(t, ApplySubmissionChannelBudgetSettlement(ctx, recalcCommitted.ReservationID, recalcCommitted.DesiredRevision))
				var recalced Task
				require.NoError(t, db.First(&recalced, recalcTask.ID).Error)
				assert.EqualValues(t, 40, *recalced.PrivateData.SubscriptionCharged)
				recalced.Status = TaskStatusSuccess
				recalcDelta, recalcWon, err := CommitTaskBudgetTerminalTransition(ctx, &recalced, TaskStatusInProgress, 50, recalcSub.Id, false)
				require.NoError(t, err)
				assert.True(t, recalcWon)
				assert.Equal(t, -20, recalcDelta)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, recalcReservation.Id))
				var afterRecalc UserSubscription
				require.NoError(t, db.First(&afterRecalc, recalcSub.Id).Error)
				assert.EqualValues(t, 100, afterRecalc.AmountUsed, "the recalculation does not refund quota the subscription never paid")
				var storedRecalc Task
				require.NoError(t, db.First(&storedRecalc, recalcTask.ID).Error)
				assert.Equal(t, 50, storedRecalc.Quota, "the task keeps the recalculated book cost")
				assert.EqualValues(t, 40, *storedRecalc.PrivateData.SubscriptionCharged)
				var recalcTokenRow Token
				require.NoError(t, db.First(&recalcTokenRow, recalcToken.Id).Error)
				assert.Equal(t, 50, recalcTokenRow.RemainQuota, "the token gets the full 20 book difference back: 30 + 20")
				assert.Equal(t, 50, recalcTokenRow.UsedQuota)
				recalcReservationView, err := ReadChannelBudgetReservation(ctx, recalcReservation.Id)
				require.NoError(t, err)
				assert.Equal(t, BudgetReservationPhaseSettled, recalcReservationView.Phase)
				assert.EqualValues(t, 50, recalcReservationView.SettledQuota)
				require.NoError(t, db.First(&storedUser, user.Id).Error)
				assert.Equal(t, 100, storedUser.Quota)
			})
			t.Run("legacy subscription task without recorded charge settles against its book quota", func(t *testing.T) {
				require.NoError(t, db.AutoMigrate(&User{}, &Task{}, &Token{}, &UserSubscription{}))
				user := User{Username: "legacy-subscription-owner", AffCode: "legacy-subscription-owner", Quota: 100}
				require.NoError(t, db.Create(&user).Error)
				channel := Channel{Name: "legacy-subscription-channel", Key: "upstream", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&channel).Error)
				entry := ChannelKeyEntry{ChannelId: channel.Id, Key: "upstream", Status: common.ChannelStatusEnabled, ScopeMode: "all", ConfigRevision: 1}
				require.NoError(t, db.Create(&entry).Error)

				// A row written before subscription_charged existed: the old code
				// charged the subscription and the token the book quota without
				// writing that field, so the stored JSON has no such key. Build
				// those bytes explicitly rather than marshalling the current
				// struct, which would write the key as null.
				seedLegacy := func(t *testing.T, name string, bookQuota int, used int64, tokenRemain int) (Task, UserSubscription, Token) {
					t.Helper()
					sub := UserSubscription{UserId: user.Id, AmountTotal: 100, AmountUsed: used, Status: "active"}
					require.NoError(t, db.Create(&sub).Error)
					token := Token{UserId: user.Id, Key: name + "-token", RemainQuota: tokenRemain, UsedQuota: bookQuota}
					require.NoError(t, db.Create(&token).Error)
					reservation, err := ReserveChannelBudgets(ctx, BudgetReserveRequest{
						AttemptKey: dialect + ":" + name, ReserveQuota: 40,
						Selection: BudgetSelection{ChannelID: channel.Id, AllocationID: entry.Id, AllocationRevision: 1, UserID: user.Id, Group: "default", ModelName: "m"},
					})
					require.NoError(t, err)
					require.NoError(t, MarkChannelBudgetForwarded(ctx, reservation.Id))
					task := Task{TaskID: "task-" + name, ChannelId: channel.Id, UserId: user.Id, Quota: bookQuota, Status: TaskStatusInProgress}
					require.NoError(t, db.Create(&task).Error)
					stored, err := common.Marshal(map[string]any{
						"budget_reservation_id": reservation.Id, "token_id": token.Id, "billing_source": "subscription", "subscription_id": sub.Id,
						"allocation_id": entry.Id, "allocation_revision": 1,
					})
					require.NoError(t, err)
					assert.NotContains(t, string(stored), "subscription_charged")
					require.NoError(t, db.Model(&ChannelBudgetReservation{}).Where("id = ?", reservation.Id).Updates(map[string]any{
						"task_id": task.TaskID, "expires_at": 0, "desired_quota": bookQuota, "desired_final": false, "reconcile_pending": true,
					}).Error)
					require.NoError(t, db.Model(&task).UpdateColumn("private_data", string(stored)).Error)
					require.NoError(t, db.First(&task, task.ID).Error)
					require.Nil(t, task.PrivateData.SubscriptionCharged)
					return task, sub, token
				}

				// Timeout after the upgrade: the subscription was charged 40 and
				// still sits at 100 because another request used 60. Refunding
				// only the recorded charge would leave the used amount at 100.
				failedTask, failedSub, failedToken := seedLegacy(t, "legacy-refund", 40, 100, 60)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, failedTask.PrivateData.BudgetReservationId))
				failedTask.Status = TaskStatusFailure
				delta, won, err := CommitTaskBudgetTerminalTransition(ctx, &failedTask, TaskStatusInProgress, 0, failedSub.Id, true)
				require.NoError(t, err)
				require.True(t, won)
				assert.Equal(t, -40, delta)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, failedTask.PrivateData.BudgetReservationId))
				var failedSubRow UserSubscription
				require.NoError(t, db.First(&failedSubRow, failedSub.Id).Error)
				assert.EqualValues(t, 60, failedSubRow.AmountUsed, "the legacy refund returns the whole book charge")
				var failedStored Task
				require.NoError(t, db.First(&failedStored, failedTask.ID).Error)
				assert.Zero(t, failedStored.Quota)
				require.NotNil(t, failedStored.PrivateData.SubscriptionCharged)
				assert.Zero(t, *failedStored.PrivateData.SubscriptionCharged)
				var failedTokenRow Token
				require.NoError(t, db.First(&failedTokenRow, failedToken.Id).Error)
				assert.Equal(t, 100, failedTokenRow.RemainQuota)
				// A repeated terminal transition is still a no-op.
				replayDelta, replayed, err := CommitTaskBudgetTerminalTransition(ctx, &failedStored, TaskStatusInProgress, 0, failedSub.Id, true)
				require.NoError(t, err)
				assert.False(t, replayed)
				assert.Zero(t, replayDelta)
				require.NoError(t, db.First(&failedSubRow, failedSub.Id).Error)
				assert.EqualValues(t, 60, failedSubRow.AmountUsed)

				// Downward recalculation while the plan still has room: the book
				// cost drops 40 -> 30 and the subscription was charged 40, so 10
				// goes back instead of charging another 30.
				recalcTask, recalcSub, recalcToken := seedLegacy(t, "legacy-recalc", 40, 60, 60)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, recalcTask.PrivateData.BudgetReservationId))
				recalcTask.Status = TaskStatusSuccess
				delta, won, err = CommitTaskBudgetTerminalTransition(ctx, &recalcTask, TaskStatusInProgress, 30, recalcSub.Id, false)
				require.NoError(t, err)
				require.True(t, won)
				assert.Equal(t, -10, delta)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, recalcTask.PrivateData.BudgetReservationId))
				var recalcSubRow UserSubscription
				require.NoError(t, db.First(&recalcSubRow, recalcSub.Id).Error)
				assert.EqualValues(t, 50, recalcSubRow.AmountUsed, "the recalculation refunds the difference of the legacy charge; other requests' 20 stay used")
				var recalcStored Task
				require.NoError(t, db.First(&recalcStored, recalcTask.ID).Error)
				assert.Equal(t, 30, recalcStored.Quota)
				require.NotNil(t, recalcStored.PrivateData.SubscriptionCharged)
				assert.Equal(t, 30, *recalcStored.PrivateData.SubscriptionCharged)
				var recalcTokenRow Token
				require.NoError(t, db.First(&recalcTokenRow, recalcToken.Id).Error)
				assert.Equal(t, 70, recalcTokenRow.RemainQuota)
				assert.Equal(t, 30, recalcTokenRow.UsedQuota)
				replayDelta, replayed, err = CommitTaskBudgetTerminalTransition(ctx, &recalcStored, TaskStatusInProgress, 30, recalcSub.Id, false)
				require.NoError(t, err)
				assert.False(t, replayed)
				assert.Zero(t, replayDelta)
				require.NoError(t, db.First(&recalcSubRow, recalcSub.Id).Error)
				assert.EqualValues(t, 50, recalcSubRow.AmountUsed)
			})

			// A null value and an explicit zero are both new-format rows: null
			// falls back to the book quota, an explicit zero is not charged back.
			t.Run("legacy subscription task with null or zero recorded charge", func(t *testing.T) {
				require.NoError(t, db.AutoMigrate(&User{}, &Task{}, &Token{}, &UserSubscription{}))
				user := User{Username: "recorded-subscription-owner", AffCode: "recorded-subscription-owner", Quota: 100}
				require.NoError(t, db.Create(&user).Error)
				channel := Channel{Name: "recorded-subscription-channel", Key: "upstream", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&channel).Error)
				entry := ChannelKeyEntry{ChannelId: channel.Id, Key: "upstream", Status: common.ChannelStatusEnabled, ScopeMode: "all", ConfigRevision: 1}
				require.NoError(t, db.Create(&entry).Error)
				seedRecorded := func(t *testing.T, name string, recorded any, bookQuota int, used int64, tokenRemain int) (Task, UserSubscription, Token) {
					t.Helper()
					sub := UserSubscription{UserId: user.Id, AmountTotal: 100, AmountUsed: used, Status: "active"}
					require.NoError(t, db.Create(&sub).Error)
					token := Token{UserId: user.Id, Key: name + "-token", RemainQuota: tokenRemain, UsedQuota: bookQuota}
					require.NoError(t, db.Create(&token).Error)
					reservation, err := ReserveChannelBudgets(ctx, BudgetReserveRequest{
						AttemptKey: dialect + ":" + name, ReserveQuota: 40,
						Selection: BudgetSelection{ChannelID: channel.Id, AllocationID: entry.Id, AllocationRevision: 1, UserID: user.Id, Group: "default", ModelName: "m"},
					})
					require.NoError(t, err)
					require.NoError(t, MarkChannelBudgetForwarded(ctx, reservation.Id))
					task := Task{TaskID: "task-" + name, ChannelId: channel.Id, UserId: user.Id, Quota: bookQuota, Status: TaskStatusInProgress}
					require.NoError(t, db.Create(&task).Error)
					private := map[string]any{
						"budget_reservation_id": reservation.Id, "token_id": token.Id, "billing_source": "subscription", "subscription_id": sub.Id,
						"allocation_id": entry.Id, "allocation_revision": 1,
					}
					if recorded != nil {
						private["subscription_charged"] = recorded
					}
					stored, err := common.Marshal(private)
					require.NoError(t, err)
					require.NoError(t, db.Model(&ChannelBudgetReservation{}).Where("id = ?", reservation.Id).Updates(map[string]any{
						"task_id": task.TaskID, "expires_at": 0, "desired_quota": bookQuota, "desired_final": false, "reconcile_pending": true,
					}).Error)
					require.NoError(t, db.Model(&task).UpdateColumn("private_data", string(stored)).Error)
					require.NoError(t, db.First(&task, task.ID).Error)
					return task, sub, token
				}

				nullTask, nullSub, _ := seedRecorded(t, "null-charge", nil, 40, 100, 60)
				require.Nil(t, nullTask.PrivateData.SubscriptionCharged)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, nullTask.PrivateData.BudgetReservationId))
				nullTask.Status = TaskStatusFailure
				delta, won, err := CommitTaskBudgetTerminalTransition(ctx, &nullTask, TaskStatusInProgress, 0, nullSub.Id, true)
				require.NoError(t, err)
				require.True(t, won)
				assert.Equal(t, -40, delta)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, nullTask.PrivateData.BudgetReservationId))
				var nullSubRow UserSubscription
				require.NoError(t, db.First(&nullSubRow, nullSub.Id).Error)
				assert.EqualValues(t, 60, nullSubRow.AmountUsed, "a null recorded charge refunds the whole book charge")

				zeroTask, zeroSub, _ := seedRecorded(t, "zero-charge", 0, 70, 100, 30)
				require.NotNil(t, zeroTask.PrivateData.SubscriptionCharged)
				require.Zero(t, *zeroTask.PrivateData.SubscriptionCharged)
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, zeroTask.PrivateData.BudgetReservationId))
				zeroTask.Status = TaskStatusFailure
				delta, won, err = CommitTaskBudgetTerminalTransition(ctx, &zeroTask, TaskStatusInProgress, 0, zeroSub.Id, true)
				require.NoError(t, err)
				require.True(t, won)
				assert.Equal(t, -70, delta, "the token and task refund the full book cost")
				require.NoError(t, ApplyQueuedChannelBudgetSettlement(ctx, zeroTask.PrivateData.BudgetReservationId))
				var zeroSubRow UserSubscription
				require.NoError(t, db.First(&zeroSubRow, zeroSub.Id).Error)
				assert.EqualValues(t, 100, zeroSubRow.AmountUsed, "an explicit zero recorded charge refunds nothing from the subscription")
				var zeroStored Task
				require.NoError(t, db.First(&zeroStored, zeroTask.ID).Error)
				require.NotNil(t, zeroStored.PrivateData.SubscriptionCharged)
				assert.Zero(t, *zeroStored.PrivateData.SubscriptionCharged)
			})
		})
	}
}
