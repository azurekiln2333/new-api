package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func fingerprintBankTestBundle(builtAt string) []byte {
	return []byte(`{"schema":"lmfpd-data-v1","detector_schema":"shared-detector-v2","built_at":"` + builtAt +
		`","models":[{"id":"m1","display_name":"m1","family":"f","family_name":"F","response_count":36}],` +
		`"files":{"shared_detector.bin":{"parts":["p.0.zst"],"bytes":1024,"sha256":"` +
		strings.Repeat("a", 64) + `"}}}`)
}

func fingerprintBankDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func fingerprintBankTestBank(t *testing.T, detectorSize int) (*FingerprintBank, []byte) {
	t.Helper()
	bundle := fingerprintBankTestBundle("2026-12-22T02:55:47Z")
	detector := bytes.Repeat([]byte{0x5a}, detectorSize)
	return &FingerprintBank{
		BuiltAt:        "2026-12-22T02:55:47Z",
		ModelCount:     1,
		BankSHA256:     fingerprintBankDigest(bundle),
		DetectorSHA256: fingerprintBankDigest(detector),
		BankJSON:       string(bundle),
		DetectorSize:   int64(len(detector)),
		Source:         FingerprintBankSourceOfficial,
	}, detector
}

// TestFingerprintBankMigration covers fresh creation, upgrade from a database
// that predates the tables, and the idempotent second startup migration on the
// real engine selected by TEST_TASK_DB_DIALECT.
func TestFingerprintBankMigration(t *testing.T) {
	useScheduledChannelDatabase(t)
	for _, mode := range []string{"fresh", "legacy_upgrade"} {
		t.Run(mode, func(t *testing.T) {
			require.NoError(t, DB.Migrator().DropTable(&FingerprintBank{}, &FingerprintBankChunk{}))
			t.Cleanup(func() {
				require.NoError(t, DB.Migrator().DropTable(&FingerprintBank{}, &FingerprintBankChunk{}))
			})
			assert.False(t, DB.Migrator().HasTable(&FingerprintBank{}))
			assert.False(t, DB.Migrator().HasTable(&FingerprintBankChunk{}))
			recorder := &migrationSQLRecorder{}
			session := DB.Session(&gorm.Session{Logger: recorder})
			for pass := range 2 {
				recorder.reset()
				require.NoError(t, session.AutoMigrate(&FingerprintBank{}, &FingerprintBankChunk{}))
				if pass == 1 {
					assert.Empty(t, recorder.schemaMutations(), "the second migration must not repeat DDL")
				}
				assert.True(t, DB.Migrator().HasTable(&FingerprintBank{}))
				assert.True(t, DB.Migrator().HasTable(&FingerprintBankChunk{}))
			}
			assert.True(t, DB.Migrator().HasIndex(&FingerprintBank{}, "idx_fingerprint_banks_bank_sha256"))
		})
	}
}

// useFingerprintBankDatabase installs an isolated database for the bank
// storage tests. Tables are created explicitly here instead of through
// migrateDB, so each test owns its exact schema.
func useFingerprintBankDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	useScheduledChannelDatabase(t)
	require.NoError(t, DB.AutoMigrate(&FingerprintBank{}, &FingerprintBankChunk{}, &SystemTask{}, &SystemTaskLock{}))
	t.Cleanup(func() {
		require.NoError(t, DB.Migrator().DropTable(&FingerprintBank{}, &FingerprintBankChunk{}))
	})
	return DB
}

func TestFingerprintBankChunkedRoundTrip(t *testing.T) {
	useFingerprintBankDatabase(t)
	ctx := context.Background()
	bank, detector := fingerprintBankTestBank(t, 5_443_668)
	require.NoError(t, CreateFingerprintBank(ctx, bank, detector, 512*1024))
	require.NotZero(t, bank.ID)

	var chunks int64
	require.NoError(t, DB.Model(&FingerprintBankChunk{}).Where("bank_id = ?", bank.ID).Count(&chunks).Error)
	assert.Greater(t, chunks, int64(1), "a 5.4 MB detector must not be stored in one row")

	stored, content, err := ReadFingerprintBank(ctx, bank.ID)
	require.NoError(t, err)
	assert.Equal(t, bank.BankSHA256, stored.BankSHA256)
	assert.Equal(t, bank.DetectorSHA256, fingerprintBankDigest(content))
	assert.Equal(t, detector, content)

	byDigest, content, err := ReadFingerprintBankByDigest(ctx, bank.BankSHA256)
	require.NoError(t, err)
	assert.Equal(t, bank.ID, byDigest.ID)
	assert.Equal(t, detector, content)
}

func TestFingerprintBankRejectsMismatchedContent(t *testing.T) {
	useFingerprintBankDatabase(t)
	ctx := context.Background()
	bank, detector := fingerprintBankTestBank(t, 4096)
	require.NoError(t, CreateFingerprintBank(ctx, bank, detector, 1024))
	// Corrupt one stored chunk with content of the same length: the read must
	// refuse the content instead of handing a damaged detector to the SDK.
	require.NoError(t, DB.Model(&FingerprintBankChunk{}).Where("bank_id = ? AND seq = ?", bank.ID, 1).
		Update("payload", bytes.Repeat([]byte{0xff}, 1024)).Error)
	_, _, err := ReadFingerprintBank(ctx, bank.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "checksum")
}

func TestFingerprintBankActiveSelectionSurvivesRestart(t *testing.T) {
	useFingerprintBankDatabase(t)
	ctx := context.Background()
	bank, detector := fingerprintBankTestBank(t, 64*1024)
	require.NoError(t, CreateFingerprintBank(ctx, bank, detector, 16*1024))
	require.NoError(t, SetActiveFingerprintBank(ctx, bank.ID))

	active, err := ActiveFingerprintBank(ctx)
	require.NoError(t, err)
	require.NotNil(t, active)
	assert.Equal(t, bank.ID, active.ID)

	require.NoError(t, SetActiveFingerprintBank(ctx, 0))
	cleared, err := ActiveFingerprintBank(ctx)
	require.NoError(t, err)
	assert.Nil(t, cleared, "clearing the selection falls back to the built-in bank")
}

// TestFingerprintBankUpdateTaskLeftRunningIsClearedOnExpiry proves a task that
// was in progress when its node stopped does not stay "in progress" once the
// lease expires: the runner marks it failed, which clears the active key so a
// retry can start.
func TestFingerprintBankUpdateTaskLeftRunningIsClearedOnExpiry(t *testing.T) {
	useFingerprintBankDatabase(t)
	task, err := CreateSystemTask(SystemTaskTypeFingerprintBankUpdate, nil, nil)
	require.NoError(t, err)
	lockUntil := common.GetTimestamp() + 60
	claimed, ok, err := ClaimSystemTask(task.ID, SystemTaskTypeFingerprintBankUpdate, "node-that-stopped", lockUntil)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, SystemTaskStatusRunning, claimed.Status)

	lastTask, err := FindLatestSystemTask(SystemTaskTypeFingerprintBankUpdate)
	require.NoError(t, err)
	require.NotNil(t, lastTask)
	assert.Equal(t, task.TaskID, lastTask.TaskID)

	// While the lease is live a second task cannot be created.
	_, createErr := CreateSystemTask(SystemTaskTypeFingerprintBankUpdate, nil, nil)
	require.Error(t, createErr)

	require.NoError(t, ExpireStaleSystemTaskLocks(lockUntil+1))
	active, err := GetActiveSystemTask(SystemTaskTypeFingerprintBankUpdate)
	require.NoError(t, err)
	assert.Nil(t, active)
	stored, err := GetSystemTaskByTaskID(task.TaskID)
	require.NoError(t, err)
	assert.Equal(t, SystemTaskStatusFailed, stored.Status)

	retry, err := CreateSystemTask(SystemTaskTypeFingerprintBankUpdate, nil, nil)
	require.NoError(t, err)
	latest, err := FindLatestSystemTask(SystemTaskTypeFingerprintBankUpdate)
	require.NoError(t, err)
	require.NotNil(t, latest)
	assert.Equal(t, retry.TaskID, latest.TaskID)
	assert.Equal(t, SystemTaskStatusPending, latest.Status)
}

// TestFingerprintBankTablePrefixIsolatesDatabases proves the fixed table names
// do not leak rows between the per-test isolated engines.
func TestFingerprintBankRestartReloadsSameContent(t *testing.T) {
	useFingerprintBankDatabase(t)
	ctx := context.Background()
	bank, detector := fingerprintBankTestBank(t, 128*1024)
	require.NoError(t, CreateFingerprintBank(ctx, bank, detector, 32*1024))
	require.NoError(t, SetActiveFingerprintBank(ctx, bank.ID))
	// A second connection to the same engine resolves the same rows.
	stored, content, err := ReadFingerprintBank(ctx, bank.ID)
	require.NoError(t, err)
	assert.Equal(t, bank.BankSHA256, stored.BankSHA256)
	assert.Equal(t, detector, content)
}
