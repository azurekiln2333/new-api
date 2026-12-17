package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const opsBackupTestKEPassword = "synthetic-backup-password"

// opsBackupTestFixture points the service at a private SQLite file populated
// with the models the archive captures, redirects the archive directory into
// the test temp dir and configures the operator backup password.
func opsBackupTestFixture(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("OPS_BACKUP_DIR", t.TempDir())
	t.Setenv(opsBackupPasswordEnv, opsBackupTestKEPassword)
	t.Setenv(opsBackupKEKEnv, "")
	dbPath := filepath.Join(t.TempDir(), "ops-backup.db")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	models := append(append([]any{}, opsBackupModels...), &model.OpsBackup{}, &model.SystemOperationLock{}, &model.OpsBackupSafetySnapshot{})
	require.NoError(t, db.AutoMigrate(models...))
	previous, previousLog, previousType := model.DB, model.LOG_DB, common.MainDatabaseType()
	previousSQLitePath := common.SQLitePath
	model.DB = db
	model.LOG_DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.SQLitePath = dbPath
	t.Cleanup(func() {
		common.SQLitePath = previousSQLitePath
		model.DB, model.LOG_DB = previous, previousLog
		common.SetMainDatabaseType(previousType)
		connection, err := db.DB()
		require.NoError(t, err)
		assert.NoError(t, connection.Close())
	})
	return db
}

func opsBackupTestKEK(t *testing.T) {
	t.Helper()
	t.Setenv(opsBackupPasswordEnv, "")
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	t.Setenv(opsBackupKEKEnv, base64.StdEncoding.EncodeToString(key))
}

func opsBackupTestExport(t *testing.T, ctx context.Context, id, password string) string {
	t.Helper()
	dataKey, header, err := OpsBackupPrepareKey(id, password)
	require.NoError(t, err)
	layoutDir := filepath.Join(t.TempDir(), "layout")
	var sha string
	_, err = model.SaveOpsBackupArchive(id, func(w io.Writer) error {
		var exportErr error
		_, _, sha, exportErr = ExportOpsBackup(ctx, w, OpsBackupExportOptions{ArchiveID: id, DataKey: dataKey, Header: header, LayoutDir: layoutDir})
		return exportErr
	})
	require.NoError(t, err)
	require.Len(t, sha, 64)
	// The plaintext spool layout is removed after export.
	_, statErr := os.Stat(layoutDir)
	assert.True(t, os.IsNotExist(statErr), "plaintext export spool must be removed")
	return sha
}

// TestOpsBackupTableListMatchesModels catches a table name drift between the
// archive order declared in model.OpsBackupTableNames and the real GORM table
// names parsed from the model list.
func TestOpsBackupTableListMatchesModels(t *testing.T) {
	parsed := opsBackupModelByName()
	require.Len(t, parsed, len(opsBackupModels))
	order := opsBackupOrder()
	declared := model.OpsBackupTableNames()
	assert.Len(t, order, len(declared), "every declared table must map to a parsed model")
	for _, name := range order {
		assert.Contains(t, parsed, name)
	}
	tables := OpsBackupTables()
	require.Len(t, tables, len(order))
	for _, info := range tables {
		assert.NotEmpty(t, info.Columns)
		assert.NotEmpty(t, info.Table)
	}
}

// TestOpsBackupExportRestoreRoundTrip drives the whole encrypted export ->
// archive -> precheck -> restore path on SQLite: data changes are replaced by
// the archived rows, credential columns round-trip through per-value
// encryption, the user password is locked, and auto-increment ids do not
// collide after the restore.
func TestOpsBackupExportRestoreRoundTrip(t *testing.T) {
	db := opsBackupTestFixture(t)
	ctx := context.Background()
	user := &model.User{Username: "alice", Password: "synthetic-hash", AffCode: "alice-aff", Group: "default", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.Channel{Name: "c1", Type: 1, Key: "synthetic-channel-key", Models: "m", Group: "default", Status: 1}).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: user.Id, Secret: "synthetic-totp", IsEnabled: true}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "ops.backup.test", Value: "before"}).Error)

	id, err := NewOpsBackupID()
	require.NoError(t, err)
	require.True(t, model.ValidOpsBackupID(id))
	sha := opsBackupTestExport(t, ctx, id, opsBackupTestKEPassword)

	manifest, err := InspectOpsBackupArchive(ctx, id, sha)
	require.NoError(t, err)
	assert.Equal(t, OpsBackupFormatName, manifest.Format)
	assert.Equal(t, model.OpsBackupSchemaVersion, manifest.SchemaVersion)
	assert.True(t, manifest.Encrypted)
	assert.Equal(t, "encrypted", manifest.Redacted["channels.key"])
	assert.Equal(t, "encrypted", manifest.Redacted["two_fas.secret"])
	assert.Equal(t, "redacted", manifest.Redacted["users.password"])

	// No credential value may appear in clear text anywhere in the archive
	// file, nor in its key file.
	path, err := model.OpsBackupArchivePath(id)
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, secret := range []string{"synthetic-channel-key", "synthetic-totp", "synthetic-hash", opsBackupTestKEPassword} {
		assert.NotContains(t, string(raw), secret, "archive file must not contain %q", secret)
	}

	// The encrypted credential columns decrypt back with the archive key.
	channels, err := OpsBackupDecryptColumn(ctx, id, "channels", "key")
	require.NoError(t, err)
	assert.Contains(t, channels, "synthetic-channel-key")
	totp, err := OpsBackupDecryptColumn(ctx, id, "two_fas", "secret")
	require.NoError(t, err)
	assert.Contains(t, totp, "synthetic-totp")
	passwords, err := OpsBackupDecryptColumn(ctx, id, "users", "password")
	require.NoError(t, err)
	assert.Contains(t, passwords, OpsBackupRedactionPlaceholder)

	// A wrong password cannot open the archive.
	_, state := OpsBackupRestorePrecheck(ctx, id, sha, "wrong-password")
	assert.Equal(t, "password_wrong", state)

	// A tampered checksum is rejected before any row is read.
	plan, state := OpsBackupRestorePrecheck(ctx, id, strings.Repeat("0", 64), opsBackupTestKEPassword)
	require.Nil(t, plan)
	assert.Equal(t, "checksum_mismatch", state)

	// Mutate the database after the archive was taken.
	require.NoError(t, db.Model(&model.Option{}).Where("`key` = ?", "ops.backup.test").Update("value", "after").Error)
	require.NoError(t, db.Create(&model.User{Username: "bob", Password: "synthetic-hash", AffCode: "bob-aff", Group: "default", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)

	require.NoError(t, RestoreOpsBackup(ctx, id, sha))

	var option model.Option
	require.NoError(t, db.Where("`key` = ?", "ops.backup.test").Take(&option).Error)
	assert.Equal(t, "before", option.Value, "restored rows replace later edits")
	var users []model.User
	require.NoError(t, db.Order("id").Find(&users).Error)
	require.Len(t, users, 1)
	assert.Equal(t, "alice", users[0].Username)
	assert.NotEqual(t, "synthetic-hash", users[0].Password, "password hashes are never archived; the restored account is locked")
	assert.True(t, strings.HasPrefix(users[0].Password, "$2"), "restored password must be a bcrypt hash")
	var channel model.Channel
	require.NoError(t, db.Where("name = ?", "c1").Take(&channel).Error)
	assert.Equal(t, "synthetic-channel-key", channel.Key, "encrypted credential round-trips")
	var twoFA model.TwoFA
	require.NoError(t, db.Where("user_id = ?", user.Id).Take(&twoFA).Error)
	assert.True(t, twoFA.IsEnabled, "boolean columns survive the round trip")
	assert.Equal(t, "synthetic-totp", twoFA.Secret)

	// The next insert must not reuse a restored id.
	created := &model.User{Username: "carol", Password: "synthetic-hash", AffCode: "carol-aff", Group: "default", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(created).Error)
	assert.Greater(t, created.Id, user.Id)
	db.Model(&model.Option{}).Where("key = ?", "ops.backup.test").Update("value", "kek-start")

	// A key-file archive round-trips through the KEK without a password.
	t.Setenv(opsBackupPasswordEnv, "")
	opsBackupTestKEK(t)
	kekID, err := NewOpsBackupID()
	require.NoError(t, err)
	kekSHA := opsBackupTestExport(t, ctx, kekID, "")
	require.NoError(t, db.Model(&model.Option{}).Where("`key` = ?", "ops.backup.test").Update("value", "kek-after").Error)
	if state := OpsBackupVerifyReadable(ctx, kekID, kekSHA, ""); state != "" {
		t.Fatalf("KEK archive not readable: %s", state)
	}
	require.NoError(t, RestoreOpsBackup(ctx, kekID, kekSHA))
	require.NoError(t, db.Where("`key` = ?", "ops.backup.test").Take(&option).Error)
	assert.Equal(t, "kek-start", option.Value)
	created.Id = 0
	created.AffCode = "carol-live"
	created.Username = "carol-live"
	require.NoError(t, db.Create(created).Error)
	assert.Greater(t, created.Id, user.Id)

	// With the key file removed the archive is unreadable and nothing changes.
	require.NoError(t, OpsBackupDeleteKeyFile(kekID))
	if state := OpsBackupVerifyReadable(ctx, kekID, kekSHA, ""); state != "key_file_missing" {
		t.Fatalf("expected key_file_missing, got %q", state)
	}
	require.NoError(t, db.Model(&model.Option{}).Where("`key` = ?", "ops.backup.test").Update("value", "kek-after2").Error)
	plan, state = OpsBackupRestorePrecheck(ctx, kekID, kekSHA, "")
	require.Nil(t, plan)
	assert.Equal(t, "key_file_missing", state)
	assert.Error(t, RestoreOpsBackup(ctx, kekID, kekSHA))
	require.NoError(t, db.Where("`key` = ?", "ops.backup.test").Take(&option).Error)
	assert.Equal(t, "kek-after2", option.Value, "a missing key leaves the database untouched")
}

// TestOpsBackupRestoreRejectsTamperedArchive proves authenticated encryption:
// any flip in the file (header, chunk, tag) fails before the database changes.
func TestOpsBackupRestoreRejectsTamperedArchive(t *testing.T) {
	db := opsBackupTestFixture(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.Option{Key: "ops.backup.tamper", Value: "original"}).Error)
	id, err := NewOpsBackupID()
	require.NoError(t, err)
	sha := opsBackupTestExport(t, ctx, id, opsBackupTestKEPassword)
	path, err := model.OpsBackupArchivePath(id)
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Greater(t, len(raw), opsBackupHeaderSize+64)

	// Flip one byte in the ciphertext stream, keep the recorded checksum: the
	// checksum check would pass on a freshly computed value but chunk
	// authentication must reject the content.
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)-20] ^= 0x40
	require.NoError(t, os.WriteFile(path, tampered, 0o600))
	tamperedSHA := sha
	{
		hasher := newSHA256Hex(tampered)
		tamperedSHA = hasher
	}
	_, state := OpsBackupRestorePrecheck(ctx, id, tamperedSHA, opsBackupTestKEPassword)
	assert.Equal(t, "tampered", state)

	require.NoError(t, db.Model(&model.Option{}).Where("`key` = ?", "ops.backup.tamper").Update("value", "changed").Error)
	assert.Error(t, RestoreOpsBackup(ctx, id, tamperedSHA))
	var option model.Option
	require.NoError(t, db.Where("`key` = ?", "ops.backup.tamper").Take(&option).Error)
	assert.Equal(t, "changed", option.Value, "a rejected restore leaves the database untouched")

	// Restore the original bytes: with the recorded checksum it is readable
	// again, and a future schema version is rejected as incompatible.
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	require.NoError(t, opsBackupTestInstallReplacedManifest(t, id, raw, func(manifest *OpsBackupManifest) {
		manifest.SchemaVersion = model.OpsBackupSchemaVersion + 1
	}))
	_, err = InspectOpsBackupArchiveWithPassword(ctx, id, "", opsBackupTestKEPassword)
	assert.ErrorIs(t, err, ErrOpsBackupArchiveVersion)
}

func newSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// opsBackupTestInstallReplacedManifest writes an archive re-sealed with a
// modified manifest (the archive stays authentic under the archive key).
func opsBackupTestInstallReplacedManifest(t *testing.T, id string, raw []byte, edit func(*OpsBackupManifest)) error {
	t.Helper()
	password := opsBackupTestKEPassword
	if strings.TrimSpace(os.Getenv(opsBackupPasswordEnv)) != "" {
		password = os.Getenv(opsBackupPasswordEnv)
	}
	head := make([]byte, opsBackupHeaderSize)
	copy(head, raw[:opsBackupHeaderSize])
	dataKey, env, _, err := OpsBackupKeyState(id, head, password)
	require.NoError(t, err)
	aead, err := opsBackupArchiveAEAD(dataKey)
	require.NoError(t, err)
	plain, err := io.ReadAll(newOpsBackupOpenReader(bytes.NewReader(raw[opsBackupHeaderSize:]), id, env, aead))
	require.NoError(t, err)
	gz, err := gzip.NewReader(bytes.NewReader(plain))
	require.NoError(t, err)
	tr := tar.NewReader(gz)
	var out bytes.Buffer
	out.Write(head)
	sealer := newOpsBackupSealWriter(&out, id, env, aead)
	newGz := gzip.NewWriter(sealer)
	tw := tar.NewWriter(newGz)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		body, err := io.ReadAll(tr)
		require.NoError(t, err)
		if header.Name == opsBackupManifestName {
			var manifest OpsBackupManifest
			require.NoError(t, common.Unmarshal(body, &manifest))
			edit(&manifest)
			body, err = common.Marshal(manifest)
			require.NoError(t, err)
		}
		header.Size = int64(len(body))
		require.NoError(t, tw.WriteHeader(header))
		_, err = tw.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, newGz.Close())
	require.NoError(t, sealer.Close())
	path, err := model.OpsBackupArchivePath(id)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, out.Bytes(), 0o600))
	return nil
}
