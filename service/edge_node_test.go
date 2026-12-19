package service

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const edgeNodeTestSecret = "edge-node-test-session-secret"

func newEdgeNodeServiceTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	database, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "edge-node.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	connection, err := database.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)

	oldDB, oldType := model.DB, common.MainDatabaseType()
	oldRedisEnabled, oldClient := common.RedisEnabled, common.RDB
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	t.Cleanup(func() {
		resetEdgeNodeLeasesForTest()
		resetEdgeNodeConsumedChallengesForTest()
		model.DB = oldDB
		common.SetMainDatabaseType(oldType)
		common.RedisEnabled, common.RDB = oldRedisEnabled, oldClient
		require.NoError(t, connection.Close())
	})
	for range 2 {
		require.NoError(t, database.AutoMigrate(
			&model.SystemInstance{}, &model.EdgeNodeSyncState{}, &model.EdgeNodeSyncItem{}, &model.EdgeNodeIngestRecord{},
			&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{},
			&model.User{}, &model.Token{}, &model.Log{},
		))
	}
	return database
}

// handshakeProofForTest builds a valid SESSION_SECRET HMAC proof for a fresh
// challenge, the same shape the worker client sends.
func handshakeProofForTest(t *testing.T, nodeName string) (challenge, proof []byte, issuedAt int64) {
	t.Helper()
	challenge = make([]byte, sha256.Size)
	seed := time.Now().UnixNano()
	for i := range challenge {
		challenge[i] = byte(len(nodeName) + i + int(seed>>uint(i%8*8)))
	}
	issuedAt = time.Now().Unix()
	proof = common.EdgeNodeHandshakeMAC(edgeNodeTestSecret, nodeName, challenge, issuedAt)
	require.NotNil(t, proof)
	return challenge, proof, issuedAt
}

func TestEdgeNodeHandshakeAndTokenAuthority(t *testing.T) {
	newEdgeNodeServiceTestDB(t)
	t.Setenv("SESSION_SECRET", edgeNodeTestSecret)
	resetEdgeNodeConsumedChallengesForTest()

	// A tampered proof is refused and creates no instance entry.
	challenge, proof, issuedAt := handshakeProofForTest(t, "edge-a")
	tampered := append([]byte(nil), proof...)
	tampered[0] ^= 0xff
	_, _, err := EdgeNodeHandshake(challenge, issuedAt, tampered, "edge-a")
	var authErr *EdgeNodeAuthError
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, 401, authErr.Status)
	exists, _, readErr := model.ReadSystemInstanceDisabled("edge-a")
	require.NoError(t, readErr)
	assert.False(t, exists)

	// A stale issue time is refused.
	_, staleProof, _ := handshakeProofForTest(t, "edge-a")
	_, _, err = EdgeNodeHandshake(challenge, issuedAt-int64((common.EdgeNodeHandshakeWindow+time.Minute)/time.Second), staleProof, "edge-a")
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, 401, authErr.Status)

	// The first valid handshake creates the instance entry and issues a
	// short-lived token bound to that name.
	token, expiresAt, err := EdgeNodeHandshake(challenge, issuedAt, proof, "edge-a")
	require.NoError(t, err)
	assert.NotEmpty(t, token)
	assert.Equal(t, time.Unix(issuedAt, 0).Add(common.EdgeNodeTokenTTL).Unix(), expiresAt)
	exists, disabled, err := model.ReadSystemInstanceDisabled("edge-a")
	require.NoError(t, err)
	assert.True(t, exists)
	assert.False(t, disabled)

	// The same challenge cannot mint a second token (single use).
	_, _, err = EdgeNodeHandshake(challenge, issuedAt, proof, "edge-a")
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, 401, authErr.Status)

	// A token presented with another instance's name is refused.
	_, err = EdgeNodeAuthenticate(token, "edge-b")
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, 403, authErr.Status)
	assert.Equal(t, EdgeNodeCodeScopeMismatch, authErr.Code)

	verification, err := EdgeNodeAuthenticate(token, "edge-a")
	require.NoError(t, err)
	assert.Equal(t, "edge-a", verification.NodeName)

	// Disabling the instance in the list revokes the still-valid token on the
	// very next call.
	found, err := model.SetSystemInstanceDisabled("edge-a", true)
	require.NoError(t, err)
	require.True(t, found)
	_, err = EdgeNodeAuthenticate(token, "edge-a")
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, 403, authErr.Status)
	assert.Equal(t, EdgeNodeCodeInstanceBlocked, authErr.Code)

	// A disabled instance also cannot re-register itself by handshake.
	challenge, proof, issuedAt = handshakeProofForTest(t, "edge-a")
	_, _, err = EdgeNodeHandshake(challenge, issuedAt, proof, "edge-a")
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, 403, authErr.Status)

	// Re-enabling restores the still-valid token; an expired token is refused.
	_, err = model.SetSystemInstanceDisabled("edge-a", false)
	require.NoError(t, err)
	_, err = EdgeNodeAuthenticate(token, "edge-a")
	require.NoError(t, err)

	expiredSecretToken, _, err := common.IssueEdgeNodeToken(edgeNodeTestSecret, "edge-a", time.Now().Add(-2*common.EdgeNodeTokenTTL), common.EdgeNodeTokenTTL)
	require.NoError(t, err)
	_, err = EdgeNodeAuthenticate(expiredSecretToken, "")
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, 401, authErr.Status)
	assert.Equal(t, EdgeNodeCodeTokenExpired, authErr.Code)

	_, err = EdgeNodeAuthenticate("garbage", "")
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, EdgeNodeCodeTokenInvalid, authErr.Code)
}

func TestEdgeNodeSnapshotIncrementalCursor(t *testing.T) {
	database := newEdgeNodeServiceTestDB(t)
	t.Setenv("SESSION_SECRET", edgeNodeTestSecret)
	require.NoError(t, database.Create(&model.User{Username: "edge-u", Quota: 10, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, database.Create(&model.Token{UserId: 1, Key: "edge-token-secret", Name: "edge-t", Status: common.TokenStatusEnabled}).Error)

	channel := model.Channel{Id: 91001, Key: "upstream-key-1\nupstream-key-2", Models: "m1,m2", Group: "default", Status: common.ChannelStatusEnabled, Name: "edge-channel", ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	require.NoError(t, channel.Insert())
	require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[1]).Update("max_concurrent_requests", 2).Error)

	// Initial snapshot publishes every row and seals the upstream keys.
	snapshot, err := EdgeNodeSnapshot(t.Context(), "edge-a", model.EdgeNodeEntityChannel, 0)
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.False(t, snapshot.Items[0].Deleted)
	cursor := snapshot.Cursor
	assert.Positive(t, cursor)
	payload := string(snapshot.Items[0].Data)
	assert.NotContains(t, payload, "upstream-key-1", "upstream keys must be sealed in the snapshot")
	assert.NotContains(t, payload, "upstream-key-2")
	assert.Contains(t, payload, "e1:")

	// Re-syncing from the returned cursor with no changes yields no rows.
	again, err := EdgeNodeSnapshot(t.Context(), "edge-a", model.EdgeNodeEntityChannel, cursor)
	require.NoError(t, err)
	assert.Empty(t, again.Items)
	assert.Equal(t, cursor, again.Cursor)

	// Updating one channel re-publishes only that row under a newer revision.
	require.NoError(t, database.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("name", "edge-channel-renamed").Error)
	updated, err := EdgeNodeSnapshot(t.Context(), "edge-a", model.EdgeNodeEntityChannel, cursor)
	require.NoError(t, err)
	require.Len(t, updated.Items, 1)
	assert.Equal(t, "91001", updated.Items[0].ID)
	assert.Greater(t, updated.Items[0].Revision, cursor)
	assert.Contains(t, string(updated.Items[0].Data), "edge-channel-renamed")
	require.NoError(t, database.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("name", "edge-channel").Error)

	// A node whose cursor has not advanced past the revision still receives
	// the row; the node with the latest cursor does not.
	older, err := EdgeNodeSnapshot(t.Context(), "edge-a", model.EdgeNodeEntityChannel, cursor)
	require.NoError(t, err)
	require.Len(t, older.Items, 1)
	fresh, err := EdgeNodeSnapshot(t.Context(), "edge-a", model.EdgeNodeEntityChannel, updated.Cursor)
	require.NoError(t, err)
	assert.Empty(t, fresh.Items)

	// Token snapshot seals the token key and carries its hash for validation.
	tokens, err := EdgeNodeSnapshot(t.Context(), "edge-a", model.EdgeNodeEntityToken, 0)
	require.NoError(t, err)
	require.Len(t, tokens.Items, 1)
	tokenPayload := string(tokens.Items[0].Data)
	assert.NotContains(t, tokenPayload, "edge-token-secret")
	keyHash := sha256.Sum256([]byte("edge-token-secret"))
	assert.Contains(t, tokenPayload, hex.EncodeToString(keyHash[:]))

	// Removing the channel publishes a deletion.
	require.NoError(t, database.Where("channel_id = ?", channel.Id).Delete(&model.ChannelKeyEntry{}).Error)
	require.NoError(t, database.Delete(&model.Channel{}, channel.Id).Error)
	deleted, err := EdgeNodeSnapshot(t.Context(), "edge-a", model.EdgeNodeEntityChannel, fresh.Cursor)
	require.NoError(t, err)
	require.Len(t, deleted.Items, 1)
	assert.True(t, deleted.Items[0].Deleted)
	assert.Equal(t, "91001", deleted.Items[0].ID)

	_, err = EdgeNodeSnapshot(t.Context(), "edge-a", "unknown", 0)
	var nodeErr *EdgeNodeError
	require.ErrorAs(t, err, &nodeErr)
	assert.Equal(t, 400, nodeErr.Status)
}

func TestEdgeNodeLeaseSingleLeaseForLimitedPoolsOnly(t *testing.T) {
	database := newEdgeNodeServiceTestDB(t)
	t.Setenv("SESSION_SECRET", edgeNodeTestSecret)

	channel := model.Channel{Id: 91002, Key: "limited-key\nunlimited-key", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, Name: "edge-lease", ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	settings := `{"max_concurrent_requests":1}`
	channel.Setting = &settings
	require.NoError(t, channel.Insert())
	t.Cleanup(func() {
		resetEdgeNodeLeasesForTest()
		_ = database.Where("channel_id = ?", channel.Id).Delete(&model.ChannelCapacityParticipant{}).Error
		_ = database.Where("channel_id = ?", channel.Id).Delete(&model.ChannelCapacityPolicy{}).Error
		_ = database.Where("channel_id = ?", channel.Id).Delete(&model.ChannelKeyEntry{}).Error
		_ = database.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error
		_ = database.Delete(&model.Channel{}, channel.Id).Error
	})
	// First Key inherits the channel's shared limit of 1; second Key is the
	// channel's other key inheriting too. Make a third explicit-zero Key.
	require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[1]).Update("max_concurrent_requests", 0).Error)
	require.NoError(t, database.First(&channel, channel.Id).Error)
	limited, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	unlimited, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok)
	require.NotNil(t, unlimited.MaxConcurrentRequests)
	assert.Zero(t, *unlimited.MaxConcurrentRequests)

	// Unlimited pools never take leases; the API refuses a lease request for
	// them as a protocol error so the worker admits them locally.
	_, err := EdgeNodeLeaseAcquire(t.Context(), "edge-a", unlimited)
	var nodeErr *EdgeNodeError
	require.ErrorAs(t, err, &nodeErr)
	assert.Equal(t, 400, nodeErr.Status)
	assert.Equal(t, "edge_lease_unlimited", nodeErr.Code)

	first, err := EdgeNodeLeaseAcquire(t.Context(), "edge-a", limited)
	require.NoError(t, err)
	assert.NotEmpty(t, first.LeaseID)

	// A second lease for the saturated pool is refused with 429.
	_, err = EdgeNodeLeaseAcquire(t.Context(), "edge-a", limited)
	require.ErrorAs(t, err, &nodeErr)
	assert.Equal(t, 429, nodeErr.Status)
	assert.Equal(t, "edge_lease_saturated", nodeErr.Code)

	// A lease belongs to the node that acquired it.
	_, err = EdgeNodeLeaseRenew("edge-b", first.LeaseID)
	require.ErrorAs(t, err, &nodeErr)
	assert.Equal(t, 403, nodeErr.Status)
	err = EdgeNodeLeaseRelease("edge-b", first.LeaseID)
	require.ErrorAs(t, err, &nodeErr)
	assert.Equal(t, 403, nodeErr.Status)

	renewed, err := EdgeNodeLeaseRenew("edge-a", first.LeaseID)
	require.NoError(t, err)
	assert.Equal(t, first.LeaseID, renewed.LeaseID)

	// Releasing frees the slot; a repeated release is idempotent and the
	// next acquire succeeds again.
	require.NoError(t, EdgeNodeLeaseRelease("edge-a", first.LeaseID))
	require.NoError(t, EdgeNodeLeaseRelease("edge-a", first.LeaseID))
	again, err := EdgeNodeLeaseAcquire(t.Context(), "edge-a", limited)
	require.NoError(t, err)
	require.NoError(t, EdgeNodeLeaseRelease("edge-a", again.LeaseID))

	// A lease that is never released expires and frees the slot.
	expiring, err := EdgeNodeLeaseAcquire(t.Context(), "edge-a", limited)
	require.NoError(t, err)
	edgeNodeLeases.Lock()
	entry := edgeNodeLeases.byID[expiring.LeaseID]
	entry.expiresAt = time.Now().Add(-time.Second)
	edgeNodeLeases.Unlock()
	expireEdgeNodeLease(expiring.LeaseID)
	third, err := EdgeNodeLeaseAcquire(t.Context(), "edge-a", limited)
	require.NoError(t, err)
	require.NoError(t, EdgeNodeLeaseRelease("edge-a", third.LeaseID))

	// Pool sharing is visible through the existing concurrency snapshot.
	read := ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
	require.NotNil(t, read.Current)
	assert.Zero(t, *read.Current)
}

func TestEdgeNodeIngestBatchIsIdempotent(t *testing.T) {
	database := newEdgeNodeServiceTestDB(t)
	user := model.User{Username: "edge-batch", Quota: 500, Status: common.UserStatusEnabled}
	require.NoError(t, database.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "edge-batch-key", Status: common.TokenStatusEnabled, RemainQuota: 200}
	require.NoError(t, database.Create(&token).Error)

	batch := []model.EdgeNodeUsageInput{
		{RequestId: "batch-1", UserId: user.Id, TokenId: token.Id, Quota: 10, ModelName: "m"},
		{RequestId: "batch-2", UserId: user.Id, TokenId: token.Id, Quota: 15, ModelName: "m"},
	}
	first, err := EdgeNodeIngest("edge-a", batch)
	require.NoError(t, err)
	assert.Equal(t, 2, first.Applied)
	assert.Zero(t, first.Duplicates)

	// Replaying the same batch (all-duplicate), plus one new record, applies
	// only the new record.
	replay := append(append([]model.EdgeNodeUsageInput(nil), batch...), model.EdgeNodeUsageInput{RequestId: "batch-3", UserId: user.Id, TokenId: token.Id, Quota: 5})
	second, err := EdgeNodeIngest("edge-a", replay)
	require.NoError(t, err)
	assert.Equal(t, 1, second.Applied)
	assert.Equal(t, 2, second.Duplicates)

	var charged model.User
	require.NoError(t, database.First(&charged, user.Id).Error)
	assert.Equal(t, 470, charged.Quota)
	assert.Equal(t, 30, charged.UsedQuota)

	// Records without a request_id are rejected, never applied.
	result, err := EdgeNodeIngest("edge-a", []model.EdgeNodeUsageInput{{UserId: user.Id, Quota: 5}})
	require.NoError(t, err)
	assert.Zero(t, result.Applied)
	assert.Len(t, result.Rejected, 1)

	var typedErr *EdgeNodeError
	_, err = EdgeNodeSnapshot(t.Context(), "edge-a", "", 0)
	require.ErrorAs(t, err, &typedErr)
	assert.Equal(t, 400, typedErr.Status)
}
