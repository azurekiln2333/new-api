package model

import (
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newEdgeNodeModelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "edge-node.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	previousDB := DB
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		require.NoError(t, pool.Close())
	})
	for range 2 {
		require.NoError(t, db.AutoMigrate(&SystemInstance{}, &EdgeNodeSyncState{}, &EdgeNodeSyncItem{}, &EdgeNodeIngestRecord{}, &User{}, &Token{}, &Log{}))
	}
	return db
}

func TestEdgeNodeInstanceDisableAndRemovalRule(t *testing.T) {
	db := newEdgeNodeModelTestDB(t)
	now := common.GetTimestamp()
	require.NoError(t, UpsertSystemInstance("edge-a", map[string]any{"source": "edge-node"}, now, now))

	exists, disabled, err := ReadSystemInstanceDisabled("edge-a")
	require.NoError(t, err)
	assert.True(t, exists)
	assert.False(t, disabled)
	exists, _, err = ReadSystemInstanceDisabled("edge-missing")
	require.NoError(t, err)
	assert.False(t, exists)

	found, err := SetSystemInstanceDisabled("edge-a", true)
	require.NoError(t, err)
	assert.True(t, found)
	found, err = SetSystemInstanceDisabled("edge-missing", true)
	require.NoError(t, err)
	assert.False(t, found)

	// The disabled flag is re-read on every node API call, so revoking takes
	// effect on the next call with a still-valid token.
	_, disabled, err = ReadSystemInstanceDisabled("edge-a")
	require.NoError(t, err)
	assert.True(t, disabled)

	// A live, enabled entry cannot be removed; a disabled or offline one can.
	var instance SystemInstance
	require.NoError(t, db.Where("node_name = ?", "edge-a").Take(&instance).Error)
	assert.True(t, CanRemoveSystemInstance(&instance, now), "disabled entry is removable")
	require.NoError(t, db.Model(&SystemInstance{}).Where("node_name = ?", "edge-a").Update("disabled", false).Error)
	require.NoError(t, db.Where("node_name = ?", "edge-a").Take(&instance).Error)
	assert.False(t, CanRemoveSystemInstance(&instance, now), "live enabled entry is kept")
	assert.True(t, CanRemoveSystemInstance(&instance, now+SystemInstanceStaleAfterSeconds+1), "offline entry is removable")

	// The instance list response carries the disabled flag for the admin UI.
	listed, err := ListSystemInstances()
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.False(t, listed[0].Disabled)
	found, err = SetSystemInstanceDisabled("edge-a", true)
	require.NoError(t, err)
	require.True(t, found)
	listed, err = ListSystemInstances()
	require.NoError(t, err)
	assert.True(t, listed[0].Disabled)
}

func TestEdgeNodeSyncStateRevisionAndItems(t *testing.T) {
	db := newEdgeNodeModelTestDB(t)

	state, err := EnsureEdgeNodeSyncState("edge-a")
	require.NoError(t, err)
	assert.Zero(t, state.Revision)

	revision, err := AdvanceEdgeNodeSyncRevision(db, "edge-a")
	require.NoError(t, err)
	assert.EqualValues(t, 1, revision)
	revision, err = AdvanceEdgeNodeSyncRevision(db, "edge-a")
	require.NoError(t, err)
	assert.EqualValues(t, 2, revision)

	require.NoError(t, UpsertEdgeNodeSyncItem(db, EdgeNodeSyncItem{NodeName: "edge-a", Entity: EdgeNodeEntityChannel, ItemID: "1", Hash: "h1", Revision: 2}))
	// A second publish of the same item updates its hash and revision.
	require.NoError(t, UpsertEdgeNodeSyncItem(db, EdgeNodeSyncItem{NodeName: "edge-a", Entity: EdgeNodeEntityChannel, ItemID: "1", Hash: "h2", Revision: 3}))
	require.NoError(t, UpsertEdgeNodeSyncItem(db, EdgeNodeSyncItem{NodeName: "edge-b", Entity: EdgeNodeEntityChannel, ItemID: "1", Hash: "other-node", Revision: 1}))

	items, err := ListEdgeNodeSyncItems(db, "edge-a", EdgeNodeEntityChannel)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "h2", items["1"].Hash)
	assert.EqualValues(t, 3, items["1"].Revision)

	require.NoError(t, DeleteEdgeNodeSyncItem(db, "edge-a", EdgeNodeEntityChannel, "1"))
	items, err = ListEdgeNodeSyncItems(db, "edge-a", EdgeNodeEntityChannel)
	require.NoError(t, err)
	assert.Empty(t, items, "deleting one node's item leaves other nodes untouched")
	other, err := ListEdgeNodeSyncItems(db, "edge-b", EdgeNodeEntityChannel)
	require.NoError(t, err)
	assert.Len(t, other, 1)
}

func TestApplyEdgeNodeUsageIsIdempotentByRequestID(t *testing.T) {
	db := newEdgeNodeModelTestDB(t)
	previousLogEnabled := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogEnabled })

	user := User{Username: "edge-user", Quota: 1000, UsedQuota: 0, Group: "default", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := Token{UserId: user.Id, Key: "edge-token-key", Name: "edge-token", Status: common.TokenStatusEnabled, RemainQuota: 500, UsedQuota: 0, Group: "default"}
	require.NoError(t, db.Create(&token).Error)

	record := EdgeNodeUsageInput{
		RequestId: "req-edge-1", NodeName: "edge-a", UserId: user.Id, TokenId: token.Id, Quota: 30,
		Username: user.Username, TokenName: token.Name, ModelName: "gpt-test", Content: "edge settle",
		PromptTokens: 10, CompletionTokens: 20, UseTimeSeconds: 2, Group: "default",
	}
	duplicate, err := ApplyEdgeNodeUsage(record)
	require.NoError(t, err)
	assert.False(t, duplicate)

	var chargedUser User
	require.NoError(t, db.First(&chargedUser, user.Id).Error)
	assert.Equal(t, 970, chargedUser.Quota)
	assert.Equal(t, 30, chargedUser.UsedQuota)
	assert.Equal(t, 1, chargedUser.RequestCount)
	var chargedToken Token
	require.NoError(t, db.First(&chargedToken, token.Id).Error)
	assert.Equal(t, 470, chargedToken.RemainQuota)
	assert.Equal(t, 30, chargedToken.UsedQuota)

	// Replaying the same request_id (a lost reply resends the queued record)
	// is a no-op: no second charge, no second log.
	duplicate, err = ApplyEdgeNodeUsage(record)
	require.NoError(t, err)
	assert.True(t, duplicate)
	require.NoError(t, db.First(&chargedUser, user.Id).Error)
	assert.Equal(t, 970, chargedUser.Quota)
	assert.Equal(t, 1, chargedUser.RequestCount)
	require.NoError(t, db.First(&chargedToken, token.Id).Error)
	assert.Equal(t, 470, chargedToken.RemainQuota)

	var logs []Log
	require.NoError(t, db.Where("request_id = ?", "req-edge-1").Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, 30, logs[0].Quota)
	assert.Equal(t, LogTypeConsume, logs[0].Type)

	exists, err := EdgeNodeIngestRecordExists("req-edge-1")
	require.NoError(t, err)
	assert.True(t, exists)
	exists, err = EdgeNodeIngestRecordExists("req-edge-2")
	require.NoError(t, err)
	assert.False(t, exists)

	_, err = ApplyEdgeNodeUsage(EdgeNodeUsageInput{RequestId: "", NodeName: "edge-a", UserId: user.Id})
	assert.ErrorIs(t, err, ErrEdgeNodeIngestInvalid)
	_, err = ApplyEdgeNodeUsage(EdgeNodeUsageInput{RequestId: "req-edge-3", NodeName: "edge-a", UserId: 0})
	assert.ErrorIs(t, err, ErrEdgeNodeIngestInvalid)
}
