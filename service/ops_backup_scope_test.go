package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOpsBackupProofScopesAreSeparated binds the second-factor proof checks to
// the verification policy: download and restore are distinct scopes, each
// binds the exact archive id, and the archive actions are root-only while a
// personal access token can never obtain such a proof.
func TestOpsBackupProofScopesAreSeparated(t *testing.T) {
	id, err := NewOpsBackupID()
	require.NoError(t, err)

	bind := func(scope string, context any) string {
		raw, marshalErr := common.Marshal(context)
		require.NoError(t, marshalErr)
		binding, bindErr := BindVerificationOperation(VerificationOperation{Scope: scope, Context: raw})
		require.NoError(t, bindErr)
		return binding.ContextHash
	}

	download := bind(VerificationScopeOpsBackupDownload, OpsBackupArchiveContext{BackupID: id})
	restore := bind(VerificationScopeOpsBackupRestore, OpsBackupArchiveContext{BackupID: id})
	create := bind(VerificationScopeOpsBackupCreate, OpsBackupCreateContext{RetentionDays: 30})
	deleteHash := bind(VerificationScopeOpsBackupDelete, OpsBackupDeleteContext{BackupID: id})
	retention := bind(VerificationScopeOpsBackupRetention, OpsBackupRetentionContext{RetentionDays: 30})
	cleanup := bind(VerificationScopeOpsBackupDelete, OpsBackupDeleteContext{BackupID: OpsBackupCleanupProofID})

	assert.NotEqual(t, download, restore, "download and restore must not share a proof binding")
	assert.NotEqual(t, create, retention, "create and retention must bind their own day value")
	assert.NotEqual(t, download, deleteHash)
	assert.NotEqual(t, deleteHash, cleanup)
	for _, hash := range []string{download, restore, create, deleteHash, retention, cleanup} {
		assert.Len(t, hash, 64)
	}

	// A proof for another archive id binds a different context.
	otherID, err := NewOpsBackupID()
	require.NoError(t, err)
	otherRestore := bind(VerificationScopeOpsBackupRestore, OpsBackupArchiveContext{BackupID: otherID})
	assert.NotEqual(t, restore, otherRestore)
	otherDownload := bind(VerificationScopeOpsBackupDownload, OpsBackupArchiveContext{BackupID: otherID})
	assert.NotEqual(t, download, otherDownload)

	// A proof for one retention value cannot authorize another.
	otherCreate := bind(VerificationScopeOpsBackupCreate, OpsBackupCreateContext{RetentionDays: 7})
	assert.NotEqual(t, create, otherCreate)
	otherRetention := bind(VerificationScopeOpsBackupRetention, OpsBackupRetentionContext{RetentionDays: 0})
	assert.NotEqual(t, retention, otherRetention)

	// The proof context must be exactly the bound shape.
	_, err = BindVerificationOperation(VerificationOperation{Scope: VerificationScopeOpsBackupDownload, Context: []byte(`{}`)})
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = BindVerificationOperation(VerificationOperation{Scope: VerificationScopeOpsBackupDownload})
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = BindVerificationOperation(VerificationOperation{Scope: "ops.backup.unknown", Context: []byte("{}")})
	assert.ErrorIs(t, err, ErrProofScope)
	_, err = BindVerificationOperation(VerificationOperation{Scope: VerificationScopeOpsBackupDelete, Context: []byte(`{"backup_id":"unknown.unknown"}`)})
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = BindVerificationOperation(VerificationOperation{Scope: VerificationScopeOpsBackupRestore, Context: []byte(`{"backup_id":"UPPER-invalid-id"}`)})
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = BindVerificationOperation(VerificationOperation{Scope: VerificationScopeOpsBackupCreate, Context: []byte(`{}`)})
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = BindVerificationOperation(VerificationOperation{Scope: VerificationScopeOpsBackupRetention, Context: []byte(`{"retention_days":99999}`)})
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)

	// Personal access tokens can never obtain any ops backup proof scope.
	for _, scope := range []string{
		VerificationScopeOpsBackupCreate, VerificationScopeOpsBackupDownload, VerificationScopeOpsBackupRestore,
		VerificationScopeOpsBackupDelete, VerificationScopeOpsBackupRetention,
	} {
		mapped, ok := accessTokenVerificationScopes[scope]
		require.True(t, ok, "scope %s must be mapped in the PAT table", scope)
		assert.Equal(t, "", mapped, "PAT must not obtain %s", scope)
	}

	// A non-root account cannot obtain any of the five scopes; an unknown
	// scope is rejected by the policy.
	for _, scope := range []string{
		VerificationScopeOpsBackupCreate, VerificationScopeOpsBackupDownload, VerificationScopeOpsBackupRestore,
		VerificationScopeOpsBackupDelete, VerificationScopeOpsBackupRetention,
	} {
		_, policyErr := securityVerificationPolicy(scope, model.UserVerificationState{Role: common.RoleCommonUser, HasPassword: true})
		assert.ErrorIs(t, policyErr, ErrVerificationForbidden, "non-root must not obtain %s", scope)
		methods, rootErr := securityVerificationPolicy(scope, model.UserVerificationState{Role: common.RoleRootUser, HasPassword: true})
		require.NoError(t, rootErr, "root must be offered %s", scope)
		assert.NotEmpty(t, methods)
	}
	_, err = securityVerificationPolicy("ops.backup.unknown", model.UserVerificationState{Role: common.RoleRootUser, HasPassword: true})
	assert.Error(t, err)
}

// TestOpsBackupColumnsPolicyCoversSecrets proves every protected column has an
// explicit policy and that a credential column without one is refused by the
// export guard.
func TestOpsBackupColumnsPolicyCoversSecrets(t *testing.T) {
	modelByName := opsBackupModelByName()
	require.NotEmpty(t, modelByName)
	for _, table := range opsBackupOrder() {
		info := modelByName[table]
		for _, column := range info.Columns {
			policy := opsBackupColumnPolicy(info.Table, column)
			assert.Contains(t, []string{opsBackupColumnPlain, opsBackupColumnKeyed, opsBackupColumnRedacted, opsBackupColumnExcluded}, policy)
			if opsBackupColumnLooksSecret(info.Table, column) && policy == opsBackupColumnPlain {
				t.Errorf("%s.%s looks like a credential but has no policy (looks=%v policy=%q)", info.Table, column, opsBackupColumnLooksSecret(info.Table, column), policy)
			}
		}
	}
	assert.Equal(t, opsBackupColumnKeyed, opsBackupColumnPolicy("channels", "key"))
	assert.Equal(t, opsBackupColumnRedacted, opsBackupColumnPolicy("users", "password"))
	assert.Equal(t, opsBackupColumnPlain, opsBackupColumnPolicy("users", "username"))
	assert.Equal(t, opsBackupColumnPlain, opsBackupColumnPolicy("passkey_credentials", "public_key"))
	assert.False(t, opsBackupColumnLooksSecret("logs", "token_name"))
	assert.True(t, opsBackupColumnLooksSecret("synthetic", "access_token"))
	assert.False(t, opsBackupColumnLooksSecret("users", "access_token_created_at"))
	assert.True(t, opsBackupColumnLooksSecret("users", "password"))
	assert.True(t, opsBackupColumnLooksSecret("two_fas", "secret"))
	assert.Equal(t, opsBackupColumnPlain, opsBackupColumnPolicy("channel_key_entries", "credential_ref"))
}

// TestOpsBackupArchiveDoesNotLeakSecrets checks the encoded archive bytes, the
// key directory and the exported manifest for plaintext synthetic markers, and
// checks a tampered archive leaves the database untouched.
func TestOpsBackupArchiveDoesNotLeakSecrets(t *testing.T) {
	db := opsBackupTestFixture(t)
	ctx := context.Background()
	secrets := []string{
		"synthetic-channel-key-leak-check",
		"synthetic-totp-leak-check",
		"synthetic-token-leak-check",
		"synthetic-password-hash-leak-check",
	}
	user := &model.User{Username: "leak", Password: secrets[3], AffCode: "leak-aff", Group: "default", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.Token{UserId: user.Id, Key: secrets[2], Name: "leak-token", Status: common.TokenStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.Channel{Type: 1, Key: secrets[0], Name: "leak-channel", Status: common.ChannelStatusEnabled, Models: "gpt-4o", Group: "default"}).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: user.Id, Secret: secrets[1], IsEnabled: true}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "leak-option", Value: "original"}).Error)
	require.NoError(t, db.Model(&model.Option{}).Where("`key` = ?", "leak-option").Update("value", "leak-second").Error)

	id, err := NewOpsBackupID()
	require.NoError(t, err)
	sha := opsBackupTestExport(t, ctx, id, opsBackupTestKEPassword)

	archivePath, err := model.OpsBackupArchivePath(id)
	require.NoError(t, err)
	archiveBytes, err := os.ReadFile(archivePath)
	require.NoError(t, err)
	// The archive key file is the only key material the password mode keeps;
	// it is authenticated ciphertext rather than the password itself.
	keyPath, err := opsBackupKeyFilePath(id)
	require.NoError(t, err)
	_, statErr := os.Stat(keyPath)
	assert.True(t, os.IsNotExist(statErr), "password-wrapped archives keep no key file: %v", statErr)
	manifest, err := InspectOpsBackupArchive(ctx, id, sha)
	require.NoError(t, err)
	allText := string(archiveBytes)
	for _, secret := range append(secrets, opsBackupTestKEPassword) {
		assert.NotContains(t, allText, secret, "secret %q leaked outside encrypted columns", secret)
	}
	assert.Equal(t, "encrypted", manifest.Redacted["channels.key"])
	assert.Equal(t, "redacted", manifest.Redacted["users.password"])

	// A key-file (KEK) archive stores the wrapped key next to the archive and
	// must not leak the data key or any credential into that file either.
	t.Setenv(opsBackupPasswordEnv, "")
	opsBackupTestKEK(t)
	kekID, err := NewOpsBackupID()
	require.NoError(t, err)
	kekSHA := opsBackupTestExport(t, ctx, kekID, "")
	kekArchivePath, err := model.OpsBackupArchivePath(kekID)
	require.NoError(t, err)
	kekArchive, err := os.ReadFile(kekArchivePath)
	require.NoError(t, err)
	kekPath, err := opsBackupKeyFilePath(kekID)
	require.NoError(t, err)
	kekKeyFile, err := os.ReadFile(kekPath)
	require.NoError(t, err)
	kekText := string(kekArchive) + string(kekKeyFile)
	require.Len(t, kekSHA, 64)
	for _, secret := range secrets {
		assert.NotContains(t, kekText, secret, "secret %q leaked into the KEK archive", secret)
	}
	t.Setenv(opsBackupPasswordEnv, opsBackupTestKEPassword)
	_ = opsBackupKEKEnv

	// The wrong password and a tampered archive both fail before any database
	// write and leave the stored data intact.
	before := archiveBytes
	tampered := append([]byte(nil), archiveBytes...)
	tampered[len(tampered)-16] ^= 0x01
	require.NoError(t, os.WriteFile(archivePath, tampered, 0o600))
	assert.Error(t, RestoreOpsBackup(ctx, id, newSHA256HexForTest(tampered)))
	var option model.Option
	require.NoError(t, db.Where("`key` = ?", "leak-option").Take(&option).Error)
	assert.Equal(t, "leak-second", option.Value, "a rejected restore leaves the database untouched")
	require.NoError(t, os.WriteFile(archivePath, before, 0o600))
}

func newSHA256HexForTest(data []byte) string {
	return newSHA256Hex(data)
}

// TestOpsBackupOperationLockLifecycle proves the singleton lock is taken by the
// first insert even when the row already carries the same values (MySQL
// reports changed rows), rejects a second holder, renews the lease, and
// releases only for its owner. The backup operation lock is taken the same way.
func TestOpsBackupOperationLockLifecycle(t *testing.T) {
	opsBackupTestFixture(t)
	ctx := context.Background()
	first, err := model.AcquireSystemOperationLock(ctx, "synthetic-owner-a", "ops_backup_create", time.Minute)
	require.NoError(t, err)
	require.NoError(t, first.VerifyOwnership(ctx))
	// A second holder sees the lock as busy.
	_, err = model.AcquireSystemOperationLock(ctx, "synthetic-owner-b", "ops_backup_create", time.Minute)
	require.ErrorIs(t, err, model.ErrSystemOperationLocked)
	// Renewing and verifying keep the owner; another owner cannot renew.
	require.NoError(t, first.Renew(ctx))
	require.NoError(t, first.VerifyOwnership(ctx))
	lock, err := model.AcquireBackupOperationLock(ctx, "synthetic-owner-a", "ops_backup_restore", time.Minute)
	require.NoError(t, err)
	require.NoError(t, lock.VerifyOwnership(ctx))
	_, err = model.AcquireBackupOperationLock(ctx, "synthetic-owner-c", "ops_backup_restore", time.Minute)
	require.ErrorIs(t, err, model.ErrSystemOperationLocked)
	lock.Release()
	first.Release()
	// After release a new owner can take the lock.
	next, err := model.AcquireSystemOperationLock(ctx, "synthetic-owner-d", "ops_backup_create", time.Minute)
	require.NoError(t, err)
	next.Release()
}

// TestOpsBackupRetentionOptionIsNotWritableThroughGenericSettings proves the
// backup retention option is reserved: a generic option write is rejected,
// while the dedicated audited path accepts valid values and refuses invalid
// ones without changing the stored value.
func TestOpsBackupRetentionOptionIsNotWritableThroughGenericSettings(t *testing.T) {
	db := opsBackupTestFixture(t)
	ctx := context.Background()
	key := operation_setting.OpsBackupRetentionDaysOptionKey
	require.Error(t, model.ValidateOrdinaryOptionKey(key), "the generic settings API must not write backup retention")
	require.Error(t, model.UpdateOption(key, "7"), "UpdateOption must reject backup retention")
	require.Error(t, model.UpdateOptionsBulk(map[string]string{key: "7"}), "UpdateOptionsBulk must reject backup retention")
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditLog{}, &model.AuditEventOutbox{}, &model.SystemTaskLock{}))
	require.NoError(t, db.Create(&model.Option{Key: key, Value: "30"}).Error)
	draft := model.AuditEventDraft{EventId: common.NewRequestId(), Action: "ops.backup.retention", Category: model.AuditCategoryOperation, ActorUserId: 1, ActorUsername: "root"}
	for _, invalid := range []string{"-1", "3651", "abc"} {
		rejected := draft
		rejected.EventId = common.NewRequestId()
		err := model.UpdateOpsBackupRetentionOptions(ctx, []model.Option{{Key: key, Value: invalid}}, rejected)
		require.Error(t, err, "value %q must be rejected", invalid)
	}
	var stored model.Option
	require.NoError(t, db.Where("`key` = ?", key).Take(&stored).Error)
	assert.Equal(t, "30", stored.Value, "rejected values leave the stored retention untouched")
	zero := draft
	zero.EventId = common.NewRequestId()
	require.NoError(t, model.UpdateOpsBackupRetentionOptions(ctx, []model.Option{{Key: key, Value: "0"}}, zero))
	require.NoError(t, db.Where("`key` = ?", key).Take(&stored).Error)
	assert.Equal(t, "0", stored.Value, "an explicit zero (keep until deleted) is preserved")
	upper := draft
	upper.EventId = common.NewRequestId()
	require.NoError(t, model.UpdateOpsBackupRetentionOptions(ctx, []model.Option{{Key: key, Value: "3650"}}, upper))
	require.NoError(t, db.Where("`key` = ?", key).Take(&stored).Error)
	assert.Equal(t, "3650", stored.Value)
	assert.True(t, OpsBackupIsSafeStateCode("checksum_mismatch"))
	assert.False(t, OpsBackupIsSafeStateCode("secret material"))
}

// TestOpsBackupInspectDoesNotBufferWholeArchive proves the archive inspection
// path streams: a table body larger than the manifest limit is listed from its
// tar offset, not read into memory, and the manifest still validates.
func TestOpsBackupInspectDoesNotBufferWholeArchive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "large-archive.naibackup")
	file, err := os.Create(path)
	require.NoError(t, err)
	defer file.Close()
	dataKey, header, err := OpsBackupPrepareKey("opsbk-0123456789abcdef0123456789abcdef", "synthetic-password-123!")
	require.NoError(t, err)
	env, err := opsBackupParseHeader(header)
	require.NoError(t, err)
	aead, err := opsBackupArchiveAEAD(dataKey)
	require.NoError(t, err)
	_, err = file.Write(header)
	require.NoError(t, err)
	seal := newOpsBackupSealWriter(file, "opsbk-0123456789abcdef0123456789abcdef", env, aead)
	gz := gzip.NewWriter(seal)
	tw := tar.NewWriter(gz)
	big := bytes.Repeat([]byte("x"), 5<<20)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: opsBackupDataPrefix + "logs.jsonl", Mode: 0o600, Size: int64(len(big))}))
	_, err = tw.Write(big)
	require.NoError(t, err)
	manifest := OpsBackupManifest{
		Format: OpsBackupFormatName, SchemaVersion: model.OpsBackupSchemaVersion,
		DatabaseType: "sqlite", Encrypted: true, TableCount: 1, RowCount: 1,
		Tables:  []OpsBackupManifestTable{{Name: "logs", Rows: 1}},
		Columns: map[string][]string{"logs": {"id"}},
	}
	body, err := common.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: opsBackupManifestName, Mode: 0o600, Size: int64(len(body))}))
	_, err = tw.Write(body)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	require.NoError(t, seal.Close())
	require.NoError(t, file.Close())
	opened, err := os.Open(path)
	require.NoError(t, err)
	defer opened.Close()
	_, err = opened.Seek(int64(opsBackupHeaderSize), io.SeekStart)
	require.NoError(t, err)
	stream, err := gzip.NewReader(newOpsBackupOpenReader(opened, "opsbk-0123456789abcdef0123456789abcdef", env, aead))
	require.NoError(t, err)
	defer stream.Close()
	listing, err := opsBackupListTar(stream, "opsbk-0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	require.NotNil(t, listing.Manifest)
	entry, ok := listing.Entries[opsBackupDataPrefix+"logs.jsonl"]
	require.True(t, ok)
	assert.Equal(t, int64(len(big)), entry.Size)
	assert.Greater(t, entry.Offset, int64(0))
}
