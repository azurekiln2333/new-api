package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// openUsageEventTestDatabase owns only the four foundation tables. It uses a
// file-backed SQLite database so separate connections exercise real locking.
func openUsageEventTestDatabase(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	previousPath := common.SQLitePath
	var dsn string
	switch dialect {
	case "sqlite":
		common.SQLitePath = filepath.Join(t.TempDir(), "usage-events.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
		dsn = "local"
	case "mysql":
		dsn = os.Getenv("TEST_MYSQL_DSN")
	case "postgres":
		dsn = os.Getenv("TEST_POSTGRES_DSN")
	default:
		t.Fatalf("unsupported usage-event test dialect %q", dialect)
	}
	if dsn == "" {
		t.Skip("test database DSN is not configured")
	}
	t.Setenv("USAGE_EVENT_TEST_DSN", dsn)
	db, databaseType, err := chooseDB("USAGE_EVENT_TEST_DSN", false)
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(4)
	previousDB, previousType := DB, common.MainDatabaseType()
	DB = db
	common.SetMainDatabaseType(databaseType)
	initCol()
	t.Cleanup(func() {
		DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.SQLitePath = previousPath
		initCol()
		require.NoError(t, connection.Close())
	})
	tables := []any{&UsageEvent{}, &UsageHour{}, &UsageChannelModel{}, &UsageChannel{}}
	require.NoError(t, db.Migrator().DropTable(tables...))
	t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(tables...)) })
	require.NoError(t, MigrateUsageStatistics(db))
	var version string
	query := "SELECT version()"
	if dialect == "sqlite" {
		query = "SELECT sqlite_version()"
	}
	require.NoError(t, db.Raw(query).Scan(&version).Error)
	t.Logf("engine=%s version=%s", dialect, version)
	return db
}

func clearUsageEventTestRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []any{&UsageEvent{}, &UsageHour{}, &UsageChannelModel{}, &UsageChannel{}} {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
	}
}

func usageEventTestInput(sequence int64) UsageEventInput {
	return UsageEventInput{
		Identity: UsageEventIdentity{
			SourceNamespace: strings.Repeat("a", 32), SourceKind: UsageEventSourceRelay,
			OccurrenceUID: fmt.Sprintf("%032x", sequence),
		},
		CollectionEpoch: strings.Repeat("b", 32), Kind: UsageEventKindConsume,
		Eligibility: UsageEventProjectHours | UsageEventProjectChannel,
		KnownMask: usageEventKnownAll,
		OccurredAt: 1700000123, UserID: 91230, TokenID: 91231, ChannelID: 91232,
		Username: "usage-owner", TokenName: "historical-token", ModelName: "model-α", GroupName: "group-甲",
		RequestID: "shared-request", UpstreamRequestID: "shared-upstream", WriterNode: "writer", ExportNode: "ingress",
		PromptTokens: 100, CompletionTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 5,
		ReportedInputTokens: 999, QuotaMagnitude: 7, UsageSemantic: UsageSemanticOpenAI,
	}
}

type usageEventProjectionSnapshot struct {
	Channels []UsageChannel
	Models   []UsageChannelModel
	Hours    []UsageHour
}

func readUsageEventProjections(t *testing.T, db *gorm.DB) usageEventProjectionSnapshot {
	t.Helper()
	var snapshot usageEventProjectionSnapshot
	require.NoError(t, db.Order("channel_id").Find(&snapshot.Channels).Error)
	require.NoError(t, db.Order("id").Find(&snapshot.Models).Error)
	require.NoError(t, db.Order("id").Find(&snapshot.Hours).Error)
	return snapshot
}

func TestUsageEventFoundationDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openUsageEventTestDatabase(t, dialect)

			t.Run("canonical_claim_replay_and_full_payload_conflict", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				input := usageEventTestInput(1)
				key, err := CanonicalUsageEventKey(input.Identity)
				require.NoError(t, err)
				input.EventKey = strings.Repeat("c", 64)
				_, err = PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
				require.ErrorIs(t, err, ErrUsageEventIdentityConflict)
				input.EventKey = key
				receipt, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
				require.NoError(t, err)
				var before UsageEvent
				require.NoError(t, db.Where("event_key = ?", key).Take(&before).Error)
				replayed, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
				require.NoError(t, err)
				assert.Equal(t, receipt, replayed)
				var after UsageEvent
				require.NoError(t, db.Where("event_key = ?", key).Take(&after).Error)
				assert.Equal(t, before, after, "duplicate claim cannot alter timestamps or immutable fields")
				require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
				require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
				snapshot := readUsageEventProjections(t, db)
				require.Len(t, snapshot.Channels, 1)
				require.Len(t, snapshot.Models, 1)
				require.Len(t, snapshot.Hours, 1)
				assert.EqualValues(t, 1, snapshot.Channels[0].ConsumeCount)
				assert.EqualValues(t, 7, snapshot.Channels[0].GrossQuota)
				assert.EqualValues(t, 100, snapshot.Channels[0].PromptTokens)
				assert.EqualValues(t, 20, snapshot.Channels[0].CompletionTokens)
				assert.EqualValues(t, input.OccurredAt, snapshot.Models[0].LastUsedAt)
				assert.EqualValues(t, 120, snapshot.Hours[0].RankingTokens)
				assert.EqualValues(t, 100, snapshot.Hours[0].InputDenominator, "explicit input total is not the established cache denominator")

				changed := input
				changed.ModelName = "MODEL-α"
				_, err = PrepareUsageEvent(t.Context(), changed, UsageEventSourceReady)
				require.ErrorIs(t, err, ErrUsageEventPayloadConflict)
				changed = input
				changed.KnownMask &^= UsageEventKnownReportedInputTokens
				changed.ReportedInputTokens = 0
				_, err = PrepareUsageEvent(t.Context(), changed, UsageEventSourceReady)
				require.ErrorIs(t, err, ErrUsageEventPayloadConflict)
				assert.Equal(t, snapshot, readUsageEventProjections(t, db))

				// Simulate a colliding digest supplied by storage: full typed
				// payload comparison still rejects a different immutable fact.
				changed = input
				changed.Username = "different-owner"
				forgedDigest := usageEventPayloadDigest(changed)
				require.NoError(t, db.Model(&UsageEvent{}).Where("event_key = ?", key).Update("payload_digest", forgedDigest).Error)
				_, err = PrepareUsageEvent(t.Context(), changed, UsageEventSourceReady)
				require.ErrorIs(t, err, ErrUsageEventPayloadConflict)
				require.NoError(t, db.Model(&UsageEvent{}).Where("event_key = ?", key).Update("payload_digest", receipt.PayloadDigest).Error)
				assert.Equal(t, snapshot, readUsageEventProjections(t, db))
			})

			t.Run("source_confirmation_never_promotes_on_prepare_or_recovery", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				input := usageEventTestInput(2)
				receipt, err := PrepareUsageEvent(t.Context(), input, UsageEventSourcePending)
				require.NoError(t, err)
				replayed, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
				require.NoError(t, err)
				assert.Equal(t, receipt, replayed)
				require.ErrorIs(t, ApplyUsageEvent(t.Context(), receipt), ErrUsageEventNotReady)
				count, err := RecoverUsageEventProjections(t.Context(), 10)
				require.NoError(t, err)
				assert.Zero(t, count)
				assert.Empty(t, readUsageEventProjections(t, db).Channels)
				require.NoError(t, ConfirmUsageEvent(t.Context(), receipt, UsageEventOutcome{State: UsageEventSourceUnknown}))
				require.ErrorIs(t, ConfirmUsageEvent(t.Context(), receipt, UsageEventOutcome{State: UsageEventSourceReady}), ErrUsageEventStateConflict)
				outcome := UsageEventOutcome{State: UsageEventSourceReady, EvidenceRef: "same-occurrence-evidence"}
				require.NoError(t, ConfirmUsageEvent(t.Context(), receipt, outcome))
				require.NoError(t, ConfirmUsageEvent(t.Context(), receipt, outcome))
				require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
				require.ErrorIs(t, ConfirmUsageEvent(t.Context(), receipt, UsageEventOutcome{State: UsageEventNotReported}), ErrUsageEventStateConflict)

				unreported, err := PrepareUsageEvent(t.Context(), usageEventTestInput(3), UsageEventSourcePending)
				require.NoError(t, err)
				require.NoError(t, ConfirmUsageEvent(t.Context(), unreported, UsageEventOutcome{State: UsageEventNotReported}))
				require.ErrorIs(t, ApplyUsageEvent(t.Context(), unreported), ErrUsageEventNotReady)
				count, err = RecoverUsageEventProjections(t.Context(), 10)
				require.NoError(t, err)
				assert.Zero(t, count)
				assert.EqualValues(t, 1, readUsageEventProjections(t, db).Channels[0].ConsumeCount)
			})

			t.Run("atomic_projection_rollback_and_delayed_recovery", func(t *testing.T) {
				for _, failedTable := range []string{"usage_channel_models", "usage_hours", "usage_events"} {
					t.Run(failedTable, func(t *testing.T) {
						clearUsageEventTestRows(t, db)
						receipt, err := PrepareUsageEvent(t.Context(), usageEventTestInput(4), UsageEventSourceReady)
						require.NoError(t, err)
						const callback = "test:usage_event_projection_failure"
						injected := errors.New("injected projection storage failure")
						require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
							if tx.Statement.Table == failedTable {
								tx.AddError(injected)
							}
						}))
						applyErr := ApplyUsageEvent(t.Context(), receipt)
						require.NoError(t, db.Callback().Update().Remove(callback))
						require.ErrorIs(t, applyErr, injected)
						snapshot := readUsageEventProjections(t, db)
						assert.Empty(t, snapshot.Channels)
						assert.Empty(t, snapshot.Models)
						assert.Empty(t, snapshot.Hours)
						var stored UsageEvent
						require.NoError(t, db.Where("event_key = ?", receipt.EventKey).Take(&stored).Error)
						assert.EqualValues(t, 0, stored.AppliedVersion)
						assert.Equal(t, receipt.PayloadDigest, normalizeFixedText(stored.PayloadDigest))

						// Recovery persists a due-time delay but never consumes or
						// discards the ready fact when projection fails again.
						require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
							if tx.Statement.Table == "usage_hours" {
								tx.AddError(injected)
							}
						}))
						count, recoverErr := RecoverUsageEventProjections(t.Context(), 1)
						require.NoError(t, db.Callback().Update().Remove(callback))
						require.ErrorIs(t, recoverErr, injected)
						assert.Zero(t, count)
						require.NoError(t, db.Where("event_key = ?", receipt.EventKey).Take(&stored).Error)
						assert.EqualValues(t, 1, stored.Attempts)
						assert.Greater(t, stored.NextAttemptAt, common.GetTimestamp())
						assert.Equal(t, "statistics_apply_failed", stored.ErrorCode)
						count, err = RecoverUsageEventProjections(t.Context(), 1)
						require.NoError(t, err)
						assert.Zero(t, count, "future retry is excluded from the due page")
						require.NoError(t, db.Model(&UsageEvent{}).Where("event_key = ?", receipt.EventKey).Update("next_attempt_at", int64(0)).Error)
						count, err = RecoverUsageEventProjections(t.Context(), 1)
						require.NoError(t, err)
						assert.Equal(t, 1, count)
						count, err = RecoverUsageEventProjections(t.Context(), 1)
						require.NoError(t, err)
						assert.Zero(t, count)
						snapshot = readUsageEventProjections(t, db)
						require.Len(t, snapshot.Channels, 1)
						assert.EqualValues(t, 1, snapshot.Channels[0].ConsumeCount)
						require.Len(t, snapshot.Models, 1)
						require.Len(t, snapshot.Hours, 1)
					})
				}
			})

			t.Run("overflow_does_not_commit_any_target_or_marker", func(t *testing.T) {
				for _, table := range []string{"usage_channels", "usage_channel_models", "usage_hours"} {
					t.Run(table, func(t *testing.T) {
						clearUsageEventTestRows(t, db)
						first, err := PrepareUsageEvent(t.Context(), usageEventTestInput(5), UsageEventSourceReady)
						require.NoError(t, err)
						require.NoError(t, ApplyUsageEvent(t.Context(), first))
						require.NoError(t, db.Table(table).Where("1 = 1").Update("consume_count", int64(math.MaxInt64)).Error)
						before := readUsageEventProjections(t, db)
						second, err := PrepareUsageEvent(t.Context(), usageEventTestInput(6), UsageEventSourceReady)
						require.NoError(t, err)
						require.ErrorIs(t, ApplyUsageEvent(t.Context(), second), ErrUsageEventOverflow)
						assert.Equal(t, before, readUsageEventProjections(t, db))
						var stored UsageEvent
						require.NoError(t, db.Where("event_key = ?", second.EventKey).Take(&stored).Error)
						assert.Zero(t, stored.AppliedVersion)
					})
				}
				clearUsageEventTestRows(t, db)
				input := usageEventTestInput(7)
				input.PromptTokens, input.CompletionTokens = math.MaxInt64, 1
				receipt, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
				require.NoError(t, err)
				require.ErrorIs(t, ApplyUsageEvent(t.Context(), receipt), ErrUsageEventOverflow)
				assert.Empty(t, readUsageEventProjections(t, db).Channels)
			})

			t.Run("explicit_semantics_unknownness_refunds_and_timestamp_max", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				first := usageEventTestInput(8)
				first.UsageSemantic = UsageSemanticAnthropic
				receipt, err := PrepareUsageEvent(t.Context(), first, UsageEventSourceReady)
				require.NoError(t, err)
				require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
				second := usageEventTestInput(9)
				second.OccurredAt -= 10
				second.UsageSemantic = UsageSemanticUnknown
				second.KnownMask &^= UsageEventKnownUsageSemantic | UsageEventKnownCacheReadTokens | UsageEventKnownCacheWriteTokens
				second.CacheReadTokens, second.CacheWriteTokens = 0, 0
				receipt, err = PrepareUsageEvent(t.Context(), second, UsageEventSourceReady)
				require.NoError(t, err)
				require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
				snapshot := readUsageEventProjections(t, db)
				require.Len(t, snapshot.Channels, 1)
				require.Len(t, snapshot.Models, 1)
				require.Len(t, snapshot.Hours, 1)
				assert.EqualValues(t, first.OccurredAt, snapshot.Channels[0].LastUsedAt)
				assert.EqualValues(t, first.OccurredAt, snapshot.Models[0].LastUsedAt)
				assert.EqualValues(t, 2, snapshot.Channels[0].ConsumeCount)
				assert.EqualValues(t, 275, snapshot.Hours[0].RankingTokens)
				assert.EqualValues(t, 235, snapshot.Hours[0].InputDenominator)
				assert.EqualValues(t, 1, snapshot.Hours[0].CacheUnknownCount)
				assert.EqualValues(t, 1, snapshot.Hours[0].SemanticUnknownCount)
				refund := usageEventTestInput(10)
				refund.Kind, refund.Eligibility = UsageEventKindRefund, 0
				receipt, err = PrepareUsageEvent(t.Context(), refund, UsageEventSourceReady)
				require.NoError(t, err)
				require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
				assert.Equal(t, snapshot, readUsageEventProjections(t, db), "refund is a positive fact, not a subtraction from gross consumption")
			})

			t.Run("two_connection_first_claim_and_apply_once", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				input := usageEventTestInput(11)
				connectionsReady := make(chan struct{}, 2)
				start := make(chan struct{})
				results := make(chan error, 2)
				var workers sync.WaitGroup
				for range 2 {
					workers.Go(func() {
						err := db.WithContext(t.Context()).Connection(func(connection *gorm.DB) error {
							connectionsReady <- struct{}{}
							<-start
							return connection.Transaction(func(tx *gorm.DB) error {
								receipt, err := PrepareUsageEventTx(tx, input, UsageEventSourceReady)
								if err != nil {
									return err
								}
								return ApplyUsageEventTx(tx, receipt)
							})
						})
						results <- err
					})
				}
				<-connectionsReady
				<-connectionsReady
				close(start)
				workers.Wait()
				close(results)
				for err := range results {
					require.NoError(t, err)
				}
				var facts int64
				require.NoError(t, db.Model(&UsageEvent{}).Count(&facts).Error)
				assert.EqualValues(t, 1, facts)
				snapshot := readUsageEventProjections(t, db)
				require.Len(t, snapshot.Channels, 1)
				assert.EqualValues(t, 1, snapshot.Channels[0].ConsumeCount)
				require.Len(t, snapshot.Models, 1)
				assert.EqualValues(t, 1, snapshot.Models[0].ConsumeCount)
				require.Len(t, snapshot.Hours, 1)
				assert.EqualValues(t, 1, snapshot.Hours[0].ConsumeCount)
			})

			t.Run("transaction_variants_use_only_the_caller_connection", func(t *testing.T) {
				clearUsageEventTestRows(t, db)
				rollback := errors.New("rollback source fixture")
				DB = nil
				err := db.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
					receipt, err := PrepareUsageEventTx(tx, usageEventTestInput(12), UsageEventSourcePending)
					if err != nil {
						return err
					}
					if err := ConfirmUsageEventTx(tx, receipt, UsageEventOutcome{State: UsageEventSourceReady}); err != nil {
						return err
					}
					if err := ApplyUsageEventTx(tx, receipt); err != nil {
						return err
					}
					return rollback
				})
				DB = db
				require.ErrorIs(t, err, rollback)
				var facts int64
				require.NoError(t, db.Model(&UsageEvent{}).Count(&facts).Error)
				assert.Zero(t, facts)
				assert.Empty(t, readUsageEventProjections(t, db).Channels)
				cancelled, cancel := context.WithCancel(t.Context())
				cancel()
				_, err = PrepareUsageEvent(cancelled, usageEventTestInput(13), UsageEventSourceReady)
				require.ErrorIs(t, err, context.Canceled)
			})
		})
	}
}

func TestUsageEventInputBoundsAndIdentity(t *testing.T) {
	for _, test := range []struct {
		name   string
		modify func(*UsageEventInput)
	}{
		{"oversize_model", func(input *UsageEventInput) { input.ModelName = strings.Repeat("界", 5462) }},
		{"invalid_utf8", func(input *UsageEventInput) { input.Username = string([]byte{0xff}) }},
		{"nul", func(input *UsageEventInput) { input.TokenName = "bad\x00name" }},
		{"negative_quantity", func(input *UsageEventInput) { input.PromptTokens = -1 }},
		{"unknown_nonzero_cache", func(input *UsageEventInput) { input.KnownMask &^= UsageEventKnownCacheReadTokens }},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := usageEventTestInput(1)
			test.modify(&input)
			_, _, _, err := validateUsageEventInput(input, UsageEventSourceReady)
			require.ErrorIs(t, err, ErrUsageEventInvalid)
		})
	}
	identity := UsageEventIdentity{SourceNamespace: strings.Repeat("a", 32), SourceKind: UsageEventSourceLegacyRelational, SourceRowID: 42}
	key, err := CanonicalUsageEventKey(identity)
	require.NoError(t, err)
	identity.SourceRowID++
	otherKey, err := CanonicalUsageEventKey(identity)
	require.NoError(t, err)
	assert.NotEqual(t, key, otherKey)
	identity.SourceKind, identity.SourceRowID = UsageEventSourceLegacyClickHouse, 0
	identity.SourceTupleDigest, identity.SourceOrdinal = strings.Repeat("b", 64), 1
	key, err = CanonicalUsageEventKey(identity)
	require.NoError(t, err)
	identity.SourceOrdinal++
	otherKey, err = CanonicalUsageEventKey(identity)
	require.NoError(t, err)
	assert.NotEqual(t, key, otherKey, "identical physical tuples retain multiplicity")
}
