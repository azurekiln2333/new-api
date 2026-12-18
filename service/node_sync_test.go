package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// useNodeSync installs a database with the sync tables (TEST_TASK_DB_DIALECT
// selects it, see useProviderPluginDatabase) and an empty topic registry.
func useNodeSync(t *testing.T) *gorm.DB {
	t.Helper()
	database := useProviderPluginDatabase(t)
	tables := []any{&model.SystemTask{}, &model.SystemTaskLock{}, &model.SystemInstance{}, &model.SessionSigningKeyEpoch{}, &model.Option{}}
	require.NoError(t, database.AutoMigrate(tables...))
	t.Cleanup(func() { require.NoError(t, database.Migrator().DropTable(tables...)) })
	previousRegistry, previousNodeName := nodeSync, common.NodeName
	nodeSync = newNodeSyncRegistry()
	t.Cleanup(func() { nodeSync, common.NodeName = previousRegistry, previousNodeName })
	return database
}

// storedSyncTopics is the id of the newest sync task of each topic.
func storedSyncTopics(t *testing.T) map[string]int64 {
	t.Helper()
	revisions, err := model.GetLatestSyncRevisions()
	require.NoError(t, err)
	return revisions
}

// Every bump adds its own pending task, none of them deduplicated against
// the active ones, so no write is lost.
func TestBumpSyncTopicAddsAPendingTask(t *testing.T) {
	useNodeSync(t)
	common.NodeName = "node-a"
	model.BumpSyncTopic("alpha")
	model.BumpSyncTopic("beta")
	first := storedSyncTopics(t)
	require.Len(t, first, 2)

	common.NodeName = "node-b"
	model.BumpSyncTopic("alpha")
	second := storedSyncTopics(t)
	assert.Greater(t, second["alpha"], first["alpha"])
	assert.Equal(t, first["beta"], second["beta"])

	var tasks []model.SystemTask
	require.NoError(t, model.DB.Order("id").Find(&tasks).Error)
	require.Len(t, tasks, 3)
	for index, want := range []struct{ taskType, node string }{{"sync_alpha", "node-a"}, {"sync_beta", "node-a"}, {"sync_alpha", "node-b"}} {
		assert.Equal(t, want.taskType, tasks[index].Type)
		assert.Equal(t, model.SystemTaskStatusPending, tasks[index].Status)
		assert.Nil(t, tasks[index].ActiveKey)
		assert.JSONEq(t, `{"node":"`+want.node+`"}`, tasks[index].Payload)
	}
}

func TestNodeSyncReloadsTopicsWhoseRevisionChanged(t *testing.T) {
	useNodeSync(t)
	ctx := context.Background()
	reloads := map[string]int{}
	var betaErr error
	bumpDuringAlpha := false
	RegisterSyncTopic("alpha", func(context.Context) error {
		reloads["alpha"]++
		if bumpDuringAlpha {
			bumpDuringAlpha = false
			model.BumpSyncTopic("alpha")
		}
		return nil
	})
	RegisterSyncTopic("beta", func(context.Context) error {
		reloads["beta"]++
		return betaErr
	})

	// Topics never applied load on the first tick; then nothing changed.
	require.True(t, syncNodeTopics(ctx))
	require.False(t, syncNodeTopics(ctx))
	assert.Equal(t, map[string]int{"alpha": 1, "beta": 1}, reloads)

	model.BumpSyncTopic("alpha")
	require.True(t, syncNodeTopics(ctx))
	require.False(t, syncNodeTopics(ctx))
	assert.Equal(t, map[string]int{"alpha": 2, "beta": 1}, reloads)
	assert.Equal(t, storedSyncTopics(t)["alpha"], NodeSyncStates()["alpha"].Revision)

	// A failed reload keeps the revision applied before, records the error and
	// runs again on the next tick.
	applied := NodeSyncStates()["beta"]
	betaErr = errors.New("database is down")
	model.BumpSyncTopic("beta")
	require.True(t, syncNodeTopics(ctx))
	failed := NodeSyncStates()["beta"]
	assert.Equal(t, applied.Revision, failed.Revision)
	assert.Equal(t, applied.AppliedAt, failed.AppliedAt)
	assert.Equal(t, "database is down", failed.Error)
	require.True(t, syncNodeTopics(ctx))
	assert.Equal(t, 3, reloads["beta"])
	betaErr = nil
	require.True(t, syncNodeTopics(ctx))
	require.False(t, syncNodeTopics(ctx))
	recovered := NodeSyncStates()["beta"]
	assert.Equal(t, storedSyncTopics(t)["beta"], recovered.Revision)
	assert.Empty(t, recovered.Error)

	// A write during the reload runs it again on the next tick.
	bumpDuringAlpha = true
	model.BumpSyncTopic("alpha")
	require.True(t, syncNodeTopics(ctx))
	require.True(t, syncNodeTopics(ctx))
	require.False(t, syncNodeTopics(ctx))
	assert.Equal(t, 4, reloads["alpha"])
}

func TestNodeSyncChannelReloadFailureKeepsRevisionUntilPublication(t *testing.T) {
	for _, tc := range []struct {
		name        string
		table       string
		memoryCache bool
		master      bool
	}{
		{name: "cached follower channel load", table: "channels", memoryCache: true},
		{name: "cached follower allocation projection", table: "channel_key_entries", memoryCache: true},
		{name: "cached follower ability load", table: "abilities", memoryCache: true},
		{name: "uncached follower channel load", table: "channels"},
		{name: "uncached follower allocation projection", table: "channel_key_entries"},
		{name: "cached master channel load", table: "channels", memoryCache: true, master: true},
		{name: "cached master allocation projection", table: "channel_key_entries", memoryCache: true, master: true},
		{name: "cached master ability load", table: "abilities", memoryCache: true, master: true},
		{name: "uncached master channel load", table: "channels", master: true},
		{name: "uncached master allocation projection", table: "channel_key_entries", master: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := useNodeSync(t)
			previousMaster := common.IsMasterNode
			common.IsMasterNode = tc.master
			t.Cleanup(func() { common.IsMasterNode = previousMaster })
			common.MemoryCacheEnabled = tc.memoryCache
			const oldUser, newUser = 4242, 4343
			channel := &model.Channel{
				Name:   t.Name(),
				Type:   1,
				Status: common.ChannelStatusEnabled,
				Key:    "sk-sync-public\nsk-sync-bound",
				Models: "old-model",
				Group:  "default",
				ChannelInfo: model.ChannelInfo{
					IsMultiKey:    true,
					MultiKeySize:  2,
					MultiKeyUsers: map[int]int{1: oldUser},
				},
			}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { model.CacheRemoveChannel(channel.Id) })
			reloads, pluginScans := 0, 0
			// Match main: every node reloads bindings, and only the master scans
			// scheduled plugins after the channel publication has succeeded.
			RegisterSyncTopic(model.SyncTopicChannels, func(ctx context.Context) error {
				reloads++
				if err := model.ReloadChannelCache(ctx); err != nil {
					return err
				}
				if common.IsMasterNode {
					pluginScans++
					return ScanScheduledPlugins(ctx)
				}
				return nil
			})
			ctx := t.Context()
			const callback = "test:channel-sync-load-failure"
			failQueries := true
			failures := 0
			require.NoError(t, database.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				if failQueries && tx.Statement.Table == tc.table {
					failures++
					_ = tx.AddError(gorm.ErrInvalidDB)
				}
			}))
			t.Cleanup(func() { assert.NoError(t, database.Callback().Query().Remove(callback)) })

			// Startup must load bindings even without the routing cache. Its
			// failure leaves the startup revision unapplied until a tick succeeds.
			ReadStartupSyncRevisions()
			startupErr := model.ReloadChannelCache(ctx)
			require.Error(t, startupErr)
			SyncTopicLoadFailed(model.SyncTopicChannels, startupErr)
			applyStartupSyncRevisions()
			startup := NodeSyncStates()[model.SyncTopicChannels]
			assert.Zero(t, startup.Revision)
			assert.Zero(t, startup.AppliedAt)
			assert.NotEmpty(t, startup.Error)
			require.True(t, syncNodeTopics(ctx))
			assert.Equal(t, startup, NodeSyncStates()[model.SyncTopicChannels])
			assert.Zero(t, pluginScans, "a failed publication must not reach the plugin scan")
			failQueries = false
			require.True(t, syncNodeTopics(ctx))
			applied := NodeSyncStates()[model.SyncTopicChannels]
			require.Positive(t, applied.Revision)
			require.NotZero(t, applied.AppliedAt)
			require.Empty(t, applied.Error)
			require.Equal(t, []int{channel.Id}, model.UserBoundChannelIDs(oldUser))
			assert.Equal(t, 2, failures, "startup and the first tick must both report the load failure")

			// Simulate another node's committed edit without publishing it locally.
			require.NoError(t, database.Model(&model.Channel{}).Where("id = ?", channel.Id).
				UpdateColumn("models", "new-model").Error)
			require.NoError(t, database.Model(&model.ChannelKeyEntry{}).
				Where("channel_id = ? AND position = ?", channel.Id, 1).
				UpdateColumn("bound_user_id", newUser).Error)
			model.BumpSyncTopic(model.SyncTopicChannels)
			pending := storedSyncTopics(t)[model.SyncTopicChannels]
			require.Greater(t, pending, applied.Revision)
			failQueries = true

			// Neither the failed load nor its retry may acknowledge the pending
			// revision or replace any part of the previous good snapshot.
			for range 2 {
				require.True(t, syncNodeTopics(ctx))
				failed := NodeSyncStates()[model.SyncTopicChannels]
				assert.Equal(t, applied.Revision, failed.Revision)
				assert.Equal(t, applied.AppliedAt, failed.AppliedAt)
				assert.NotEmpty(t, failed.Error)
				assert.Equal(t, []int{channel.Id}, model.UserBoundChannelIDs(oldUser))
				assert.Empty(t, model.UserBoundChannelIDs(newUser))
				if tc.memoryCache {
					cached, err := model.CacheGetChannel(channel.Id)
					require.NoError(t, err)
					assert.Equal(t, "old-model", cached.Models)
					selected, err := model.GetRandomSatisfiedChannel("default", "old-model", 0, nil)
					require.NoError(t, err)
					require.NotNil(t, selected)
					assert.Equal(t, channel.Id, selected.Id)
					selected, err = model.GetRandomSatisfiedChannel("default", "new-model", 0, nil)
					require.NoError(t, err)
					assert.Nil(t, selected)
				}
			}
			assert.Equal(t, 4, failures, "each failed startup or reload must reach the real load boundary")

			// Recovery needs no new topic bump: acknowledge only after publication.
			failQueries = false
			require.True(t, syncNodeTopics(ctx))
			recovered := NodeSyncStates()[model.SyncTopicChannels]
			assert.Equal(t, pending, recovered.Revision)
			assert.NotZero(t, recovered.AppliedAt)
			assert.Empty(t, recovered.Error)
			assert.Empty(t, model.UserBoundChannelIDs(oldUser))
			assert.Equal(t, []int{channel.Id}, model.UserBoundChannelIDs(newUser))
			if tc.memoryCache {
				cached, err := model.CacheGetChannel(channel.Id)
				require.NoError(t, err)
				assert.Equal(t, "new-model", cached.Models)
				selected, err := model.GetRandomSatisfiedChannel("default", "old-model", 0, nil)
				require.NoError(t, err)
				assert.Nil(t, selected)
				selected, err = model.GetRandomSatisfiedChannel("default", "new-model", 0, nil)
				require.NoError(t, err)
				require.NotNil(t, selected)
				assert.Equal(t, channel.Id, selected.Id)
			}
			require.False(t, syncNodeTopics(ctx))
			assert.Equal(t, 5, reloads)
			wantPluginScans := 0
			if tc.master {
				wantPluginScans = 2
			}
			assert.Equal(t, wantPluginScans, pluginScans, "only successful master reloads scan plugins")
		})
	}
}

func TestNodeSyncAppliesAnOptionAnotherNodeWrote(t *testing.T) {
	database := useNodeSync(t)
	originalOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	originalInstances, err := common.Marshal(request_plugin_setting.GetInstances())
	require.NoError(t, err)
	t.Cleanup(func() {
		common.OptionMap = originalOptions
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("request_plugin_setting"), map[string]string{"instances": string(originalInstances)}))
	})
	RegisterSyncTopic(model.SyncTopicOptions, func(context.Context) error { return model.LoadOptionsFromDatabase() })
	require.True(t, syncNodeTopics(context.Background()))

	// Another node saves a request plugin instance and bumps the topic.
	instances := `[{"id":"rp_remote","name":"Remote","plugin":"request-filter","enabled":true,"global":true,"groups":[],"models":[],"config":{}}]`
	require.NoError(t, database.Create(&model.Option{Key: request_plugin_setting.InstancesOption, Value: instances}).Error)
	model.BumpSyncTopic(model.SyncTopicOptions)

	require.True(t, syncNodeTopics(context.Background()))
	applied := request_plugin_setting.GetInstances()
	require.Len(t, applied, 1)
	assert.Equal(t, "rp_remote", applied[0].ID)
	assert.Equal(t, instances, common.OptionMap[request_plugin_setting.InstancesOption])
}

// Each node is judged by the topics it keeps: the status lists those of this
// node and of every online node, and a node that reports other topics but not
// one reads that data straight from the database, so it is synced.
func TestNodeSyncStatusComparesEveryNodeWithTheLatestRevision(t *testing.T) {
	useNodeSync(t)
	noop := func(context.Context) error { return nil }
	RegisterSyncTopic("beta", noop)
	RegisterSyncTopic("alpha", noop)
	require.NoError(t, model.DB.Create(&[]model.SystemTask{
		{ID: 10, TaskID: "alpha-old", Type: "sync_alpha", Status: model.SystemTaskStatusSucceeded, Payload: `{"node":"node-b"}`, CreatedAt: 90},
		{ID: 20, TaskID: "alpha", Type: "sync_alpha", Status: model.SystemTaskStatusPending, Payload: `{"node":"node-a"}`, CreatedAt: 100},
		{ID: 30, TaskID: "gamma", Type: "sync_gamma", Status: model.SystemTaskStatusPending, Payload: `{"node":"node-b"}`, CreatedAt: 110},
	}).Error)
	now := common.GetTimestamp()
	require.NoError(t, model.UpsertSystemInstance("node-b", map[string]any{"sync": map[string]NodeSyncTopicState{
		"alpha": {Revision: 20, AppliedAt: 50},
		"beta":  {Revision: 0, AppliedAt: 60},
		"gamma": {Revision: 10, AppliedAt: 70},
	}}, now, now))
	require.NoError(t, model.UpsertSystemInstance("node-a", map[string]any{"sync": map[string]NodeSyncTopicState{
		"alpha": {Revision: 10, AppliedAt: 40, Error: "reload failed", Errors: map[string]string{"incho": "compile error"}},
	}}, now, now))
	require.NoError(t, model.UpsertSystemInstance("node-c", map[string]any{"schema_version": 1}, now-200, now-model.SystemInstanceStaleAfterSeconds-1))
	// An offline node's topics are not listed.
	require.NoError(t, model.UpsertSystemInstance("node-d", map[string]any{"sync": map[string]NodeSyncTopicState{
		"delta": {Revision: 40, AppliedAt: 80},
	}}, now-200, now-model.SystemInstanceStaleAfterSeconds-1))

	status, err := GetNodeSyncStatus()
	require.NoError(t, err)
	assert.Equal(t, []NodeSyncTopic{
		{Topic: "alpha", Revision: 20, UpdatedAt: 100, UpdatedBy: "node-a"},
		{Topic: "beta"},
		{Topic: "gamma", Revision: 30, UpdatedAt: 110, UpdatedBy: "node-b"},
	}, status.Topics)
	none := map[string]string{}
	assert.Equal(t, []NodeSyncNode{
		{NodeName: "node-a", Online: true, Topics: map[string]NodeSyncNodeTopic{
			"alpha": {AppliedAt: 40, Error: "reload failed", Errors: map[string]string{"incho": "compile error"}},
			"beta":  {Synced: true, Errors: none},
			"gamma": {Synced: true, Errors: none},
		}},
		{NodeName: "node-b", Online: true, Topics: map[string]NodeSyncNodeTopic{
			"alpha": {Synced: true, AppliedAt: 50, Errors: none},
			"beta":  {Synced: true, AppliedAt: 60, Errors: none},
			"gamma": {AppliedAt: 70, Errors: none},
		}},
		{NodeName: "node-c", Online: false, Topics: map[string]NodeSyncNodeTopic{
			"alpha": {Errors: none},
			"beta":  {Errors: none},
			"gamma": {Errors: none},
		}},
		{NodeName: "node-d", Online: false, Topics: map[string]NodeSyncNodeTopic{
			"alpha": {Synced: true, Errors: none},
			"beta":  {Synced: true, Errors: none},
			"gamma": {Synced: true, Errors: none},
		}},
	}, status.Nodes)
	encoded, err := common.Marshal(status.Nodes[2].Topics["beta"])
	require.NoError(t, err)
	assert.JSONEq(t, `{"synced":false,"applied_at":0,"error":"","errors":{}}`, string(encoded))
}

// The master marks a topic's sync tasks done once every online node that
// keeps the topic has applied them. The newest waiting task shows how many
// have, and the error of a node whose reload fails; a topic no online node
// keeps waits for nobody.
func TestMasterFinishesSyncTasksEveryOnlineNodeApplied(t *testing.T) {
	useNodeSync(t)
	for _, topic := range []string{"alpha", "alpha", "alpha", "beta", "gamma"} {
		model.BumpSyncTopic(topic)
	}
	_, err := model.CreateSystemTask(model.SystemTaskTypeChannelTest, nil, nil)
	require.NoError(t, err)
	var created []model.SystemTask
	require.NoError(t, model.DB.Order("id").Find(&created).Error)
	require.Len(t, created, 6)
	alpha, gamma := []int64{created[0].ID, created[1].ID, created[2].ID}, created[4].ID
	now := common.GetTimestamp()
	report := func(node string, lastSeen int64, sync map[string]NodeSyncTopicState) {
		require.NoError(t, model.UpsertSystemInstance(node, map[string]any{"sync": sync}, now, lastSeen))
	}
	report("node-a", now, map[string]NodeSyncTopicState{"alpha": {Revision: alpha[2], AppliedAt: now}})
	report("node-b", now, map[string]NodeSyncTopicState{"alpha": {Revision: alpha[1], AppliedAt: now}, "gamma": {Error: "database is down"}})
	// An offline node waits for nothing.
	report("node-c", now-model.SystemInstanceStaleAfterSeconds-1, map[string]NodeSyncTopicState{"alpha": {AppliedAt: now}, "beta": {AppliedAt: now}})
	type view struct {
		status model.SystemTaskStatus
		state  string
		error  string
	}
	requireTasks := func(want []view) {
		t.Helper()
		var tasks []model.SystemTask
		require.NoError(t, model.DB.Order("id").Find(&tasks).Error)
		require.Len(t, tasks, len(want))
		for index, task := range tasks {
			assert.Equal(t, want[index].status, task.Status, task.Type)
			assert.Equal(t, want[index].error, task.Error, task.Type)
			if want[index].state == "" {
				assert.Empty(t, task.State, task.Type)
			} else {
				assert.JSONEq(t, want[index].state, task.State, task.Type)
			}
		}
	}

	finishAppliedSyncTasks()
	requireTasks([]view{
		{model.SystemTaskStatusSucceeded, `{"total":2,"processed":2,"progress":100}`, ""},
		{model.SystemTaskStatusSucceeded, `{"total":2,"processed":2,"progress":100}`, ""},
		{model.SystemTaskStatusPending, `{"total":2,"processed":1,"progress":50}`, ""},
		{model.SystemTaskStatusSucceeded, `{"total":0,"processed":0,"progress":100}`, ""},
		{model.SystemTaskStatusPending, `{"total":1,"processed":0,"progress":0}`, "node-b: database is down"},
		{model.SystemTaskStatusPending, "", ""},
	})

	report("node-b", now, map[string]NodeSyncTopicState{"alpha": {Revision: alpha[2], AppliedAt: now}, "gamma": {Revision: gamma, AppliedAt: now}})
	finishAppliedSyncTasks()
	requireTasks([]view{
		{model.SystemTaskStatusSucceeded, `{"total":2,"processed":2,"progress":100}`, ""},
		{model.SystemTaskStatusSucceeded, `{"total":2,"processed":2,"progress":100}`, ""},
		{model.SystemTaskStatusSucceeded, `{"total":2,"processed":2,"progress":100}`, ""},
		{model.SystemTaskStatusSucceeded, `{"total":0,"processed":0,"progress":100}`, ""},
		{model.SystemTaskStatusSucceeded, `{"total":1,"processed":1,"progress":100}`, ""},
		{model.SystemTaskStatusPending, "", ""},
	})
}

// A topic whose startup load failed is not marked applied at startup: the
// node reports the error and the first tick loads the topic again.
func TestNodeSyncReloadsATopicWhoseStartupLoadFailed(t *testing.T) {
	useNodeSync(t)
	reloads := map[string]int{}
	for _, topic := range []string{"alpha", "beta"} {
		RegisterSyncTopic(topic, func(context.Context) error {
			reloads[topic]++
			return nil
		})
		model.BumpSyncTopic(topic)
	}
	ReadStartupSyncRevisions()
	SyncTopicLoadFailed("beta", errors.New("database is down"))
	applyStartupSyncRevisions()

	states := NodeSyncStates()
	stored := storedSyncTopics(t)
	assert.Equal(t, stored["alpha"], states["alpha"].Revision)
	assert.NotZero(t, states["alpha"].AppliedAt)
	assert.Zero(t, states["beta"].AppliedAt)
	assert.Equal(t, "database is down", states["beta"].Error)

	require.True(t, syncNodeTopics(context.Background()))
	assert.Equal(t, map[string]int{"beta": 1}, reloads)
	recovered := NodeSyncStates()["beta"]
	assert.Equal(t, stored["beta"], recovered.Revision)
	assert.NotZero(t, recovered.AppliedAt)
	assert.Empty(t, recovered.Error)
}

// Without the startup revisions every registered topic stays unapplied, and
// the node reports each one as not synced until the first tick loads it.
func TestNodeSyncWithoutStartupRevisionsReportsEveryTopicUnapplied(t *testing.T) {
	useNodeSync(t)
	RegisterSyncTopic("alpha", func(context.Context) error { return nil })
	applyStartupSyncRevisions()

	state, ok := NodeSyncStates()["alpha"]
	require.True(t, ok)
	assert.Zero(t, state.AppliedAt)
	require.True(t, syncNodeTopics(context.Background()))
	assert.NotZero(t, NodeSyncStates()["alpha"].AppliedAt)
}

// An OAuth provider write and its topic bump share a transaction, as nothing
// else reloads the providers on other nodes: a write whose bump fails is not
// stored.
func TestOAuthProviderWritesBumpTheirTopicInTheSameTransaction(t *testing.T) {
	database := useNodeSync(t)
	tables := []any{&model.CustomOAuthProvider{}, &model.UserOAuthBinding{}}
	require.NoError(t, database.AutoMigrate(tables...))
	t.Cleanup(func() { require.NoError(t, database.Migrator().DropTable(tables...)) })
	revision := func() int64 { return storedSyncTopics(t)[model.SyncTopicOAuthProviders] }
	provider := &model.CustomOAuthProvider{
		Name: "Example", Slug: "example", ClientId: "client", ClientSecret: "secret",
		AuthorizationEndpoint: "https://id.example.com/authorize", TokenEndpoint: "https://id.example.com/token",
		UserInfoEndpoint: "https://id.example.com/userinfo",
	}

	require.NoError(t, model.CreateCustomOAuthProvider(provider))
	created := revision()
	assert.NotZero(t, created)
	provider.Name = "Renamed"
	require.NoError(t, model.UpdateCustomOAuthProvider(provider))
	updated := revision()
	assert.NotEqual(t, created, updated)
	require.NoError(t, model.DeleteCustomOAuthProvider(provider.Id))
	assert.NotEqual(t, updated, revision())

	require.NoError(t, database.Migrator().DropTable(&model.SystemTask{}))
	failing := &model.CustomOAuthProvider{
		Name: "Lost", Slug: "lost", ClientId: "client", ClientSecret: "secret",
		AuthorizationEndpoint: "https://id.example.com/authorize", TokenEndpoint: "https://id.example.com/token",
		UserInfoEndpoint: "https://id.example.com/userinfo",
	}
	require.Error(t, model.CreateCustomOAuthProvider(failing))
	require.NoError(t, database.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
	var count int64
	require.NoError(t, database.Model(&model.CustomOAuthProvider{}).Where("slug = ?", "lost").Count(&count).Error)
	assert.Zero(t, count, "a provider whose bump failed is not stored")
}

func TestNodeSyncReportsSecretBoxKeyDifferences(t *testing.T) {
	useNodeSync(t)
	common.NodeName = "node-current"
	t.Setenv("CRYPTO_SECRET", "synthetic-node-current-key")
	t.Setenv("SESSION_SECRET", "")
	t.Setenv("CRYPTO_SECRET_PREVIOUS", "synthetic-node-previous-key")
	keys, err := common.SecretBoxKeyFingerprints()
	require.NoError(t, err)
	require.NoError(t, ReportCurrentSystemInstance())
	instances, err := model.ListSystemInstances()
	require.NoError(t, err)
	require.Len(t, instances, 1)
	assert.Contains(t, instances[0].Info, keys.Current)
	assert.NotContains(t, instances[0].Info, keys.Previous[0])
	assert.NotContains(t, instances[0].Info, "synthetic-node-")
	publicInfo, err := common.Marshal(instances[0].ToResponse(instances[0].LastSeenAt))
	require.NoError(t, err)
	assert.NotContains(t, string(publicInfo), keys.Current, "the instance list does not expose its comparison fingerprint")
	assert.NotContains(t, string(publicInfo), "secret_box_fingerprint")

	now := instances[0].LastSeenAt
	require.NoError(t, model.UpsertSystemInstance("node-different", map[string]string{
		"secret_box_fingerprint": keys.Previous[0],
	}, now-200, now))
	require.NoError(t, model.UpsertSystemInstance("node-offline", map[string]string{
		"secret_box_fingerprint": keys.Previous[0],
	}, now-200, now-model.SystemInstanceStaleAfterSeconds-1))
	require.NoError(t, model.UpsertSystemInstance("node-legacy", map[string]int{"schema_version": 1}, now-200, now))
	require.NoError(t, model.UpsertSystemInstance("node-malformed", "not-json", now-200, now))
	status, err := GetSecretBoxNodeStatus(keys.Current, now)
	require.NoError(t, err)
	assert.Equal(t, []string{"node-different"}, status.Mismatched)
	assert.Equal(t, []string{"node-legacy", "node-malformed"}, status.Unreported)

	status, err = GetSecretBoxNodeStatus(keys.Previous[0], now)
	require.NoError(t, err)
	assert.Equal(t, []string{"node-current"}, status.Mismatched)
}

func TestNodeSyncCapsWhatTheRegistryRowCarries(t *testing.T) {
	useNodeSync(t)
	common.NodeName = "node-caps"
	long := strings.Repeat("é", 400)
	loadErrors := map[string]string{}
	for i := range 60 {
		loadErrors[fmt.Sprintf("plugin-%02d", i)] = long
	}
	SetSyncTopicErrors(model.SyncTopicPlugins, loadErrors)
	RegisterSyncTopic(model.SyncTopicPlugins, func(context.Context) error { return errors.New(long) })
	require.True(t, syncNodeTopics(context.Background()))
	require.NoError(t, ReportCurrentSystemInstance())

	instances, err := model.ListSystemInstances()
	require.NoError(t, err)
	require.Len(t, instances, 1)
	var info SystemInstanceInfo
	require.NoError(t, common.UnmarshalJsonStr(instances[0].Info, &info))
	state := info.Sync[model.SyncTopicPlugins]
	assert.Zero(t, state.AppliedAt)
	assert.Equal(t, 300, utf8.RuneCountInString(state.Error))
	require.Len(t, state.Errors, 50)
	assert.Contains(t, state.Errors, "plugin-49")
	assert.NotContains(t, state.Errors, "plugin-50")
	for _, message := range state.Errors {
		assert.Equal(t, 300, utf8.RuneCountInString(message))
	}
}

func TestInstanceDNSDiscoveryAndHeartbeat(t *testing.T) {
	t.Setenv("INSTANCE_PUBLIC_IP", "")
	settings := model.InstanceDNSSettings{TraceURL: model.DefaultTraceURL}
	assert.Empty(t, discoverInstanceAddress(t.Context(), settings, nil))
	t.Run("configured address without rotation", func(t *testing.T) {
		useNodeSync(t)
		common.NodeName = "worker-static"
		previous := instanceRotationEnabled.Swap(false)
		cached := reportedAddress.Swap(nil)
		t.Cleanup(func() {
			instanceRotationEnabled.Store(previous)
			reportedAddress.Store(cached)
		})
		t.Setenv("INSTANCE_PUBLIC_IP", " 8.8.4.4 ")
		assert.Equal(t, instanceAddress{IP: "8.8.4.4", Source: "env"}, discoverInstanceAddress(t.Context(), settings, nil))
		require.NoError(t, ReportCurrentSystemInstance())
		instances, err := model.ListSystemInstances()
		require.NoError(t, err)
		require.Len(t, instances, 1)
		output, err := common.Marshal(instances[0].ToResponse(1))
		require.NoError(t, err)
		assert.Contains(t, string(output), `"public_ip":"8.8.4.4"`)
		assert.Contains(t, string(output), `"ip_source":"env"`)
		assert.False(t, instanceRotationEnabled.Load())
		// The heartbeat carries the process boot identity for capacity ownership,
		// while the public instance list keeps it out of its decoded Info.
		assert.Contains(t, instances[0].Info, `"boot_id":`)
		assert.NotContains(t, string(output), instanceBootID)
		assert.NotContains(t, string(output), `"boot_id"`)
		reportedAddress.Store(&instanceAddress{IP: "8.8.8.8", Source: "trace"})
		t.Setenv("INSTANCE_PUBLIC_IP", "1.1.1.1")
		require.NoError(t, ReportCurrentSystemInstance())
		instances, err = model.ListSystemInstances()
		require.NoError(t, err)
		require.Len(t, instances, 1)
		assert.Contains(t, instances[0].Info, `"public_ip":"1.1.1.1"`)
		assert.NotContains(t, instances[0].Info, "8.8.4.4")
		for _, override := range []string{"", "10.100.3.7"} {
			t.Setenv("INSTANCE_PUBLIC_IP", override)
			require.NoError(t, ReportCurrentSystemInstance())
			instances, err = model.ListSystemInstances()
			require.NoError(t, err)
			require.Len(t, instances, 1)
			assert.NotContains(t, instances[0].Info, `"public_ip"`)
		}
	})
	settings.Enabled = true
	for _, value := range []string{"::1", "::ffff:8.8.8.8", "127.0.0.1", "172.16.1.1", "100.64.0.1", "169.254.1.1", "192.0.2.1", "invalid"} {
		t.Setenv("INSTANCE_PUBLIC_IP", value)
		assert.Equal(t, instanceAddress{Source: "invalid_override"}, discoverInstanceAddress(t.Context(), settings, nil))
	}
	t.Setenv("INSTANCE_PUBLIC_IP", "8.8.4.4")
	assert.Equal(t, instanceAddress{IP: "8.8.4.4", Source: "env"}, discoverInstanceAddress(t.Context(), settings, nil))
	t.Setenv("INSTANCE_PUBLIC_IP", "")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "other_ip=1.1.1.1\nip=8.8.8.8\n")
	}))
	defer server.Close()
	settings.TraceURL = server.URL
	address := discoverInstanceAddress(t.Context(), settings, server.Client())
	require.Equal(t, instanceAddress{IP: "8.8.8.8", Source: "trace"}, address)
	info, err := common.Marshal(SystemInstanceInfo{BootID: "hidden-test-id", Host: SystemInstanceHostInfo{instanceAddress: address}})
	require.NoError(t, err)
	instance := model.SystemInstance{Info: string(info)}
	output, err := common.Marshal(instance.ToResponse(1))
	require.NoError(t, err)
	assert.NotContains(t, string(output), "hidden-test-id")
	assert.Contains(t, string(output), `"public_ip":"8.8.8.8"`)
}

func TestInstanceDNSChallengeBinding(t *testing.T) {
	previous := common.NodeName
	common.NodeName = "worker-a"
	t.Cleanup(func() { common.NodeName = previous })
	original := instanceRotationEnabled.Swap(true)
	t.Cleanup(func() { instanceRotationEnabled.Store(original) })
	t.Setenv("SESSION_SECRET", "")
	challenge := make([]byte, 32)
	_, ok := InstanceHealthResponse(challenge)
	require.False(t, ok)
	t.Setenv("SESSION_SECRET", "test-only")
	proof, ok := InstanceHealthResponse(challenge)
	require.True(t, ok)
	node := common.GetNodeIdentity().Name
	assert.Equal(t, proof, hex.EncodeToString(instanceHealthMAC(common.SessionSecret, challenge, instanceBootID, node)))
	assert.NotEqual(t, proof, hex.EncodeToString(instanceHealthMAC(common.SessionSecret, challenge, "previous-boot", node)))
	assert.NotEqual(t, proof, hex.EncodeToString(instanceHealthMAC(common.SessionSecret, challenge, instanceBootID, node+"-other")))
	challenge[1]++
	next, ok := InstanceHealthResponse(challenge)
	require.True(t, ok)
	assert.NotEqual(t, proof, next)
}

func TestInstanceDNSSettingsAndProof(t *testing.T) {
	t.Setenv("SESSION_SECRET", "")
	t.Setenv("CRYPTO_SECRET", "")
	value := "dummy-token-for-test"
	input := InstanceDNSInput{InstanceDNSSettings: model.InstanceDNSSettings{ZoneID: strings.Repeat("b", 32), RecordName: "Api.Example.COM."}, Token: &value}
	_, err := input.Settings()
	require.Error(t, err)
	t.Setenv("CRYPTO_SECRET", "test-only")
	settings, err := input.Settings()
	require.NoError(t, err)
	assert.Equal(t, "api.example.com", settings.RecordName)
	assert.Equal(t, "origin_ca", settings.ProbeMode)
	assert.Equal(t, 443, settings.Port)
	encoded, err := common.Marshal(settings)
	require.NoError(t, err)
	require.NotEmpty(t, settings.SealedToken)
	assert.NotContains(t, string(encoded), value)
	assert.NotContains(t, string(encoded), settings.SealedToken)
	for _, scope := range []string{VerificationScopeInstanceDNSUpdate, VerificationScopeInstanceDNSTest, VerificationScopeInstanceDNSRotation} {
		_, err = securityVerificationPolicy(scope, model.UserVerificationState{Role: common.RoleAdminUser, HasPassword: true})
		require.ErrorIs(t, err, ErrVerificationForbidden)
		_, err = BindVerificationOperation(VerificationOperation{Scope: scope, Context: []byte(`{"digest":"invalid"}`)})
		require.ErrorIs(t, err, ErrVerificationContextInvalid)
		a, err := BindVerificationOperation(VerificationOperation{Scope: scope, Context: []byte(`{"digest":"` + strings.Repeat("a", 64) + `"}`)})
		require.NoError(t, err)
		b, err := BindVerificationOperation(VerificationOperation{Scope: scope, Context: []byte(`{"digest":"` + strings.Repeat("b", 64) + `"}`)})
		require.NoError(t, err)
		assert.NotEqual(t, a.ContextHash, b.ContextHash)
	}
}

func TestInstanceDNSRecordPagination(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "test-only")
	sealed, err := common.SealSecret([]byte("test-token"), model.CloudflareTokenPurpose)
	require.NoError(t, err)
	cf := newCloudflareDNS(model.InstanceDNSSettings{SealedToken: sealed, ZoneID: strings.Repeat("a", 32), RecordName: "api.example.org"})
	calls := 0
	cf.client.Transport = officialStatusTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		assert.Equal(t, "api.cloudflare.com", req.URL.Host)
		assert.Equal(t, "Bearer test-token", req.Header.Get("Authorization"))
		assert.Equal(t, "api.example.org", req.URL.Query().Get("name.exact"))
		page := req.URL.Query().Get("page")
		reply := fmt.Sprintf(`{"success":true,"result":[{"id":"r%s","type":"A","name":"api.example.org"}],"result_info":{"count":1,"page":%s,"total_pages":2,"total_count":2}}`, page, page)
		if calls == 4 {
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"600"}}, Body: io.NopCloser(strings.NewReader("test-token"))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	rows, err := cf.records(t.Context())
	require.NoError(t, err)
	assert.Len(t, rows, 2)
	rows, err = cf.records(t.Context())
	require.Error(t, err)
	assert.Nil(t, rows)
	assert.NotContains(t, err.Error(), "test-token")
	assert.Greater(t, cf.retryAfter, time.Now().Unix()+500)
	_, err = cf.records(t.Context())
	require.Error(t, err)
	assert.Equal(t, 4, calls)
}

func TestInstanceDNSHealthStreaks(t *testing.T) {
	var state model.InstanceDNSState
	check := func(now int64, health string, successes, failures int) {
		t.Helper()
		observeInstance(&state, "8.8.8.8", "boot", health, now)
		assert.Equal(t, successes, state.Successes)
		assert.Equal(t, failures, state.Failures)
	}
	check(60, "unreachable", 0, 1)
	check(120, "unreachable", 0, 2)
	check(125, "healthy", 1, 0)
	check(130, "healthy", 1, 0)
	check(180, "healthy", 1, 0)
	check(185, "healthy", 2, 0)
	check(190, "identity_failed", 0, 0)
	check(195, "healthy", 1, 0)
	check(200, "unreachable", 0, 1)
	check(205, "stale", 0, 1)
	check(260, "stale", 0, 2)
	observeInstance(&state, "8.8.8.8", "restarted", "unhealthy", 266)
	assert.Equal(t, 1, state.Failures)
}

func TestInstanceDNSRotation(t *testing.T) {
	db := useNodeSync(t)
	t.Setenv("CRYPTO_SECRET", "test-only")
	ctx := t.Context()
	tables := []any{&model.InstanceDNSSettings{}, &model.InstanceDNSState{}, &model.AuditEventOutbox{}}
	require.NoError(t, db.AutoMigrate(tables...))
	secret, err := common.SealSecret([]byte("test-token"), model.CloudflareTokenPurpose)
	require.NoError(t, err)
	settings := model.InstanceDNSSettings{ID: 1, Enabled: true, ZoneID: strings.Repeat("e", 32), RecordName: "api.example.org", Revision: "revision", BindingID: "binding", SealedToken: secret}
	require.NoError(t, db.Create(&settings).Error)
	require.NoError(t, db.AutoMigrate(tables...))
	lease := model.InstanceDNSLease{TaskID: "task", RunnerID: "runner", Revision: settings.Revision}
	require.NoError(t, db.Create(&model.SystemTaskLock{TaskID: lease.TaskID, Type: InstanceDNSTaskType, LockedBy: lease.RunnerID, LockedUntil: common.GetTimestamp() + 600}).Error)
	remote := map[string]cloudflareRecord{}
	var changes []string
	client := newCloudflareDNS(settings)
	client.client.Transport = officialStatusTransport(func(req *http.Request) (*http.Response, error) {
		response := map[string]any{"success": true}
		switch req.Method {
		case http.MethodGet:
			records := make([]cloudflareRecord, 0, len(remote))
			for _, record := range remote {
				records = append(records, record)
			}
			response["result"] = records
			response["result_info"] = map[string]int{"count": len(records), "total_count": len(records), "page": 1, "total_pages": 1}
		case http.MethodPost:
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			assert.NotContains(t, string(body), `"tags"`)
			var record cloudflareRecord
			require.NoError(t, common.Unmarshal(body, &record))
			require.True(t, record.Proxied)
			require.NotEmpty(t, record.Comment)
			assert.LessOrEqual(t, len(record.Comment), 100)
			changes = append(changes, "add "+record.Content)
			record.ID = fmt.Sprintf("%032x", len(changes))
			remote[record.ID] = record
			if len(changes) == 1 {
				return nil, context.DeadlineExceeded
			}
			response["result"] = record
		case http.MethodDelete:
			id := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
			require.Contains(t, remote, id)
			changes = append(changes, "remove "+remote[id].Content)
			delete(remote, id)
			response["result"] = map[string]string{"id": id}
			if len(changes) == 3 {
				// A successful delete can lack an echoed record ID. Confirm the
				// retirement from a new inventory before reporting the outcome.
				response["result"] = nil
			}
		default:
			t.Fatalf("unexpected method %s", req.Method)
		}
		data, err := common.Marshal(response)
		require.NoError(t, err)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})
	now := int64(10000)
	addresses := map[string]string{"one": "8.8.8.8"}
	health := map[string]string{"one": "healthy", "two": "healthy"}
	run := func() error {
		now += 60
		for node, ip := range addresses {
			info := SystemInstanceInfo{BootID: "boot-" + node, Host: SystemInstanceHostInfo{instanceAddress: instanceAddress{IP: ip}}}
			require.NoError(t, model.UpsertSystemInstance(node, info, 1, now))
		}
		s, states, err := model.InstanceDNSOverview(ctx)
		require.NoError(t, err)
		require.Equal(t, settings.SealedToken, s.SealedToken)
		cycle := instanceDNSCycle{cloudflareDNS: client, lease: lease, states: states}
		return cycle.run(ctx, now, func(_ context.Context, _ model.InstanceDNSSettings, node, _, _ string) string { return health[node] })
	}
	require.NoError(t, run())
	assert.Empty(t, changes)
	require.ErrorIs(t, run(), errCloudflare)
	require.NoError(t, run())
	require.Equal(t, []string{"add 8.8.8.8"}, changes)
	addresses["one"] = "8.8.4.4"
	require.NoError(t, run())
	require.NoError(t, run())
	require.Equal(t, []string{"add 8.8.8.8", "add 8.8.4.4", "remove 8.8.8.8"}, changes)
	_, moved, err := model.InstanceDNSOverview(ctx)
	require.NoError(t, err)
	assert.Empty(t, moved["one"].RetiredID)
	assert.Equal(t, "active", moved["one"].DNS)
	addresses["two"] = "1.1.1.1"
	require.NoError(t, run())
	require.NoError(t, run())
	require.Len(t, remote, 2)
	health["two"] = "unreachable"
	require.NoError(t, run())
	require.NoError(t, run())
	require.Len(t, remote, 2)
	require.NoError(t, run())
	require.Len(t, remote, 1)
	assert.Equal(t, "remove 1.1.1.1", changes[4])
	_, states, err := model.InstanceDNSOverview(ctx)
	require.NoError(t, err)
	state := states["one"]
	stale := state
	state.ManualOut = true
	require.NoError(t, lease.Commit(ctx, &state, nil, 0))
	require.ErrorIs(t, lease.Commit(ctx, &stale, nil, 0), model.ErrDNSConflict)
	require.NoError(t, run())
	require.Len(t, remote, 1)
	_, states, err = model.InstanceDNSOverview(ctx)
	require.NoError(t, err)
	assert.Equal(t, "last_healthy", states["one"].DNS)
	// The audit must remain intelligible after instance cleanup and unbinding.
	for _, source := range []any{&model.SystemInstance{}, &model.InstanceDNSState{}, &model.InstanceDNSSettings{}} {
		require.NoError(t, db.Where("1 = 1").Delete(source).Error)
	}
	t.Setenv("CRYPTO_SECRET", "changed")
	var audits []model.AuditEventOutbox
	require.NoError(t, db.Order("id").Find(&audits).Error)
	require.Len(t, audits, 6)
	for i, audit := range audits {
		assert.NotContains(t, audit.ParamsJson, "test-token")
		assert.NotContains(t, audit.ParamsJson, secret)
		var params map[string]any
		require.NoError(t, common.UnmarshalJsonStr(audit.ParamsJson, &params))
		assert.Equal(t, settings.ZoneID, params["zone_id"])
		assert.Equal(t, settings.RecordName, params["record_name"])
		assert.Equal(t, audit.RequestId, params["operation_id"])
		assert.NotEmpty(t, params["node_name"])
		assert.NotEmpty(t, params["target_ip"])
		if i == 0 {
			assert.Equal(t, "uncertain", params["outcome"])
			assert.Equal(t, audits[1].RequestId, audit.RequestId)
		} else {
			assert.Equal(t, "applied", params["outcome"])
			assert.NotEmpty(t, params["record_id"])
		}
		if i == 3 {
			assert.Equal(t, "8.8.8.8", params["target_ip"])
			assert.Equal(t, "8.8.4.4", params["remaining_ip"])
		}
	}
}
