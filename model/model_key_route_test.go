package model

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func newModelKeyRouteTestChannel(t *testing.T, name, modelName, group string, priority int64, weight uint, keyCount int) Channel {
	t.Helper()
	keys := make([]string, keyCount)
	for index := range keys {
		keys[index] = fmt.Sprintf("route-test-credential-%s-%d", name, index)
	}
	channel := Channel{
		Type: 1, Status: common.ChannelStatusEnabled, Name: name, Key: strings.Join(keys, "\n"),
		Models: modelName, Group: group, Priority: &priority, Weight: &weight,
		ChannelInfo: ChannelInfo{IsMultiKey: keyCount > 1},
	}
	require.NoError(t, channel.Insert())
	require.Len(t, channel.KeyEntryIDs, keyCount)
	return channel
}

func modelKeyRouteTestEntryIDs(order ModelKeyRouteOrder) []int64 {
	ids := make([]int64, len(order.Items))
	for index, item := range order.Items {
		ids[index] = item.EntryID
	}
	return ids
}

func TestModelKeyRouteDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "key_route_test_"}})
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			previousDB, previousType := DB, common.MainDatabaseType()
			previousMemory, previousRedis := common.MemoryCacheEnabled, common.RedisEnabled
			channelSyncLock.Lock()
			previousChannels, previousGroups, previousConfigs := channelsIDM, group2model2channels, channel2advancedCustomConfig
			previousPriorities, previousRoutes := modelChannelPriorityIndex, modelKeyRouteIndex
			userBoundChannelsLock.Lock()
			previousBindings := userBoundChannels
			userBoundChannels = nil
			userBoundChannelsLock.Unlock()
			channelsIDM, group2model2channels, channel2advancedCustomConfig = nil, nil, nil
			modelChannelPriorityIndex, modelKeyRouteIndex = nil, nil
			channelSyncLock.Unlock()
			previousAliases := taskAliasViewPtr.Load()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			common.MemoryCacheEnabled, common.RedisEnabled = false, false
			t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
			initCol()
			tables := []any{&ModelKeyRoute{}, &ModelChannelPriority{}, &ChannelKeyEntry{}, &ChannelModelFingerprint{}, &Ability{}, &Channel{}, &Option{}, &SystemTask{}, &Model{}}
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(tables...))
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				common.MemoryCacheEnabled, common.RedisEnabled = previousMemory, previousRedis
				initCol()
				channelSyncLock.Lock()
				channelsIDM, group2model2channels, channel2advancedCustomConfig = previousChannels, previousGroups, previousConfigs
				modelChannelPriorityIndex, modelKeyRouteIndex = previousPriorities, previousRoutes
				userBoundChannelsLock.Lock()
				userBoundChannels = previousBindings
				userBoundChannelsLock.Unlock()
				channelSyncLock.Unlock()
				taskAliasViewPtr.Store(previousAliases)
				require.NoError(t, pool.Close())
			})
			// Allocation and snapshot tables have fixed names outside the fixture prefix.
			require.NoError(t, db.Migrator().DropTable(tables...))
			for range 2 {
				require.NoError(t, db.AutoMigrate(tables...))
			}
			var version string
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("database=%s version=%s", dialect, version)

			t.Run("catalog requires a live public model source", func(t *testing.T) {
				const target = "removed-model"
				a := newModelKeyRouteTestChannel(t, "source-a", target+",kept-model", "default", 100, 1, 2)
				b := newModelKeyRouteTestChannel(t, "source-b", target+",kept-model", "default", 90, 1, 1)
				routeRow := ModelKeyRoute{
					ScopeKey: modelChannelPriorityScopeKey(target, "default"), Model: target,
					GroupName: "default", KeyEntryId: a.KeyEntryIDs[1], ChannelId: a.Id, Position: 0,
				}
				require.NoError(t, db.Create(&routeRow).Error)
				catalogCounts := func() map[string]int {
					t.Helper()
					catalog, err := GetModelChannelPriorityModels()
					require.NoError(t, err)
					counts := make(map[string]int)
					for _, item := range catalog {
						counts[item.Model] = item.ChannelCount
					}
					return counts
				}
				assert.Equal(t, 2, catalogCounts()[target])
				updated, err := MutateChannelKeyEntries(t.Context(), a.Id, a.ChannelInfo.KeyEntryRevision,
					func(_ *gorm.DB, _ *Channel, entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
						entries[0].Status = common.ChannelStatusManuallyDisabled
						require.NoError(t, entries[1].SetKeyModels([]string{"kept-model"}))
						return entries, nil, nil
					})
				require.NoError(t, err)
				assert.Equal(t, 1, catalogCounts()[target], "a disabled Key cannot supply the model")
				b.Status = common.ChannelStatusManuallyDisabled
				require.NoError(t, b.UpdateConfig())
				assert.NotContains(t, catalogCounts(), target, "no enabled source remains")
				b.Status = common.ChannelStatusEnabled
				b.Models = "kept-model"
				require.NoError(t, b.UpdateConfig())
				updated.Models = "kept-model"
				require.NoError(t, updated.UpdateConfig())
				assert.NotContains(t, catalogCounts(), target, "removed from all channels")
				// A stale ability must not resurrect a name missing from the channel catalog.
				require.NoError(t, db.Create(&Ability{ChannelId: b.Id, Model: target, Group: "default", Enabled: true}).Error)
				counts := catalogCounts()
				assert.NotContains(t, counts, target)
				assert.Equal(t, 2, counts["kept-model"])
				var savedRoutes []ModelKeyRoute
				require.NoError(t, db.Where("model = ?", target).Find(&savedRoutes).Error)
				assert.Equal(t, []ModelKeyRoute{routeRow}, savedRoutes, "catalog reads preserve saved route rows")
			})

			t.Run("default uses effective priorities weight channel identity and key position", func(t *testing.T) {
				a := newModelKeyRouteTestChannel(t, "default-a", "default-model", "default,second", 100, 1, 2)
				b := newModelKeyRouteTestChannel(t, "default-b", "default-model", "default,second", 90, 1, 2)
				c := newModelKeyRouteTestChannel(t, "default-c", "default-model", "default,second", 90, 3, 1)
				d := newModelKeyRouteTestChannel(t, "default-d", "default-model", "default,second", 90, 3, 1)
				e := newModelKeyRouteTestChannel(t, "default-e", "default-model", "default,second", 95, 1, 1)
				initial, err := GetModelKeyRouteOrder("default-model", "default")
				require.NoError(t, err)
				assert.False(t, initial.Custom)
				assert.Empty(t, initial.CustomScope)
				require.Len(t, initial.Items, 7)
				assert.Equal(t, []int64{a.KeyEntryIDs[0], a.KeyEntryIDs[1], e.KeyEntryIDs[0], c.KeyEntryIDs[0], d.KeyEntryIDs[0], b.KeyEntryIDs[0], b.KeyEntryIDs[1]}, modelKeyRouteTestEntryIDs(initial))
				assert.Equal(t, 0, initial.Items[0].KeyIndex)
				assert.Equal(t, 1, initial.Items[1].KeyIndex)
				require.NoError(t, db.Create(&[]ModelChannelPriority{
					{ScopeKey: modelChannelPriorityScopeKey("default-model", ""), Model: "default-model", ChannelId: b.Id, Priority: 150},
					{ScopeKey: modelChannelPriorityScopeKey("default-model", "default"), Model: "default-model", GroupName: "default", ChannelId: c.Id, Priority: 200},
				}).Error)
				groupOrder, err := GetModelKeyRouteOrder("default-model", "default")
				require.NoError(t, err)
				assert.Equal(t, []int64{c.KeyEntryIDs[0], b.KeyEntryIDs[0], b.KeyEntryIDs[1], a.KeyEntryIDs[0], a.KeyEntryIDs[1], e.KeyEntryIDs[0], d.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(groupOrder))
				assert.Equal(t, int64(200), groupOrder.Items[0].ChannelPriority)
				assert.NotEqual(t, initial.Revision, groupOrder.Revision)
				otherGroup, err := GetModelKeyRouteOrder("default-model", "second")
				require.NoError(t, err)
				assert.Equal(t, []int64{b.KeyEntryIDs[0], b.KeyEntryIDs[1], a.KeyEntryIDs[0], a.KeyEntryIDs[1], e.KeyEntryIDs[0], c.KeyEntryIDs[0], d.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(otherGroup))
			})

			t.Run("cross channel save revision permutation new key and reset", func(t *testing.T) {
				a := newModelKeyRouteTestChannel(t, "save-a", "save-model", "default", 100, 1, 2)
				b := newModelKeyRouteTestChannel(t, "save-b", "save-model", "default", 90, 1, 1)
				common.MemoryCacheEnabled = true
				defer func() { common.MemoryCacheEnabled = false }()
				require.NoError(t, ReloadChannelCache(context.Background()))
				initial, err := GetModelKeyRouteOrder("save-model", "default")
				require.NoError(t, err)
				ids := []int64{a.KeyEntryIDs[1], b.KeyEntryIDs[0], a.KeyEntryIDs[0]}
				saved, err := SaveModelKeyRouteOrder("save-model", "default", initial.Revision, ids)
				require.NoError(t, err)
				assert.True(t, saved.Custom)
				assert.Equal(t, "group", saved.CustomScope)
				assert.Equal(t, ids, modelKeyRouteTestEntryIDs(saved))
				persisted, err := GetModelKeyRouteOrder("save-model", "default")
				require.NoError(t, err)
				assert.Equal(t, saved, persisted)
				refs := []KeyRouteRef{{ChannelID: a.Id, EntryID: ids[0]}, {ChannelID: b.Id, EntryID: ids[1]}, {ChannelID: a.Id, EntryID: ids[2]}}
				assert.Equal(t, refs, ModelKeyRouteFor("default", "save-model"), "save publishes without a reload")
				copy := ModelKeyRouteFor("default", "save-model")
				require.Len(t, copy, len(refs))
				copy[0].EntryID = 0
				assert.Equal(t, refs, ModelKeyRouteFor("default", "save-model"), "callers cannot mutate the index")
				_, err = SaveModelKeyRouteOrder("save-model", "default", initial.Revision, ids)
				assert.ErrorIs(t, err, ErrModelKeyRouteConflict)
				_, err = ResetModelKeyRouteOrder("save-model", "default", initial.Revision)
				assert.ErrorIs(t, err, ErrModelKeyRouteConflict)
				for _, invalid := range [][]int64{nil, ids[:2], {ids[0], ids[0], ids[2]}, {ids[0], ids[1], -1}} {
					_, err := SaveModelKeyRouteOrder("save-model", "default", saved.Revision, invalid)
					assert.ErrorIs(t, err, ErrModelKeyRouteInvalid)
				}
				unchanged, err := GetModelKeyRouteOrder("save-model", "default")
				require.NoError(t, err)
				assert.Equal(t, saved, unchanged, "rejected writes leave every position intact")
				appended, err := UpdateChannelKeyAllocations(a.Id, a.ChannelInfo.KeyEntryRevision, func(entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
					return append(entries, ChannelKeyEntry{Key: "new-route-test-credential", Status: common.ChannelStatusEnabled}), nil, nil
				})
				require.NoError(t, err)
				newID := appended.KeyEntryIDs[2]
				withNew, err := GetModelKeyRouteOrder("save-model", "default")
				require.NoError(t, err)
				assert.Equal(t, append(slices.Clone(ids), newID), modelKeyRouteTestEntryIDs(withNew))
				for index, item := range withNew.Items {
					assert.Equal(t, index == len(ids), item.New)
				}
				_, err = SaveModelKeyRouteOrder("save-model", "default", saved.Revision, append(slices.Clone(ids), newID))
				assert.ErrorIs(t, err, ErrModelKeyRouteConflict, "candidate additions invalidate the editor revision")
				reset, err := ResetModelKeyRouteOrder("save-model", "default", withNew.Revision)
				require.NoError(t, err)
				assert.False(t, reset.Custom)
				assert.Empty(t, reset.CustomScope)
				assert.Equal(t, []int64{a.KeyEntryIDs[0], a.KeyEntryIDs[1], newID, b.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(reset))
				assert.Nil(t, ModelKeyRouteFor("default", "save-model"))
				var count int64
				require.NoError(t, db.Model(&ModelKeyRoute{}).Where("scope_key = ?", modelChannelPriorityScopeKey("save-model", "default")).Count(&count).Error)
				assert.Zero(t, count)
			})

			t.Run("keys added after a saved order are appended by priority then position", func(t *testing.T) {
				a := newModelKeyRouteTestChannel(t, "remainder-a", "remainder-model", "default", 100, 1, 1)
				b := newModelKeyRouteTestChannel(t, "remainder-b", "remainder-model", "default", 90, 1, 1)
				initial, err := GetModelKeyRouteOrder("remainder-model", "default")
				require.NoError(t, err)
				// A save must order every current candidate.
				savedIDs := []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[0]}
				saved, err := SaveModelKeyRouteOrder("remainder-model", "default", initial.Revision, savedIDs)
				require.NoError(t, err)
				assert.True(t, saved.Custom)
				// New channels are ordered by priority only after the complete saved
				// order, even when a new channel outranks every saved channel.
				c := newModelKeyRouteTestChannel(t, "remainder-c", "remainder-model", "default", 95, 2, 2)
				d := newModelKeyRouteTestChannel(t, "remainder-d", "remainder-model", "default", 300, 1, 1)
				order, err := GetModelKeyRouteOrder("remainder-model", "default")
				require.NoError(t, err)
				require.Len(t, order.Items, 5)
				assert.Equal(t, append(slices.Clone(savedIDs), d.KeyEntryIDs[0], c.KeyEntryIDs[0], c.KeyEntryIDs[1]), modelKeyRouteTestEntryIDs(order))
				assert.False(t, order.Items[0].New)
				assert.False(t, order.Items[1].New)
				assert.True(t, order.Items[2].New)
				assert.True(t, order.Items[3].New)
				assert.True(t, order.Items[4].New)
				// Routing keeps the saved order and appends exactly the New Keys, without storing rows.
				for _, memory := range []bool{false, true} {
					common.MemoryCacheEnabled = memory
					if memory {
						require.NoError(t, ReloadChannelCache(context.Background()))
					}
					assert.Equal(t, []KeyRouteRef{{ChannelID: b.Id, EntryID: savedIDs[0]}, {ChannelID: a.Id, EntryID: savedIDs[1]}}, ModelKeyRouteFor("default", "remainder-model"))
					assert.Equal(t, []KeyRouteRef{{ChannelID: d.Id, EntryID: d.KeyEntryIDs[0]}, {ChannelID: c.Id, EntryID: c.KeyEntryIDs[0]}, {ChannelID: c.Id, EntryID: c.KeyEntryIDs[1]}}, ModelKeyRouteRemainderFor("default", "remainder-model"))
				}
				common.MemoryCacheEnabled = false
				var count int64
				require.NoError(t, db.Model(&ModelKeyRoute{}).Where("scope_key = ?", modelChannelPriorityScopeKey("remainder-model", "default")).Count(&count).Error)
				assert.Equal(t, int64(len(savedIDs)), count, "appended Keys are not stored")
				// A disabled Key and a Key outside the model scope are not appended.
				updated, err := UpdateChannelKeyAllocations(c.Id, c.ChannelInfo.KeyEntryRevision, func(entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
					entries[1].Status = common.ChannelStatusManuallyDisabled
					require.NoError(t, entries[0].SetKeyModels([]string{"other-model"}))
					return entries, nil, nil
				})
				require.NoError(t, err)
				assert.Len(t, updated.KeyEntryIDs, 2)
				assert.Equal(t, []KeyRouteRef{{ChannelID: d.Id, EntryID: d.KeyEntryIDs[0]}}, ModelKeyRouteRemainderFor("default", "remainder-model"), "disabled and out-of-scope Keys are skipped without changing the remaining priority order")
				_, err = UpdateChannelKeyAllocations(d.Id, d.ChannelInfo.KeyEntryRevision, func(entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
					entries[0].Status = common.ChannelStatusManuallyDisabled
					return entries, nil, nil
				})
				require.NoError(t, err)
				assert.Empty(t, ModelKeyRouteRemainderFor("default", "remainder-model"))
				// Resetting the scope removes the saved order, so there is nothing to append.
				current, err := GetModelKeyRouteOrder("remainder-model", "default")
				require.NoError(t, err)
				reset, err := ResetModelKeyRouteOrder("remainder-model", "default", current.Revision)
				require.NoError(t, err)
				assert.False(t, reset.Custom)
				assert.Empty(t, ModelKeyRouteRemainderFor("default", "remainder-model"))
			})

			t.Run("custom order precedes higher priority channels after priority changes", func(t *testing.T) {
				const modelName = "custom-priority-model"
				a := newModelKeyRouteTestChannel(t, "custom-priority-a", modelName, "default", 20, 1, 1)
				b := newModelKeyRouteTestChannel(t, "custom-priority-b", modelName, "default", 10, 1, 1)
				initial, err := GetModelKeyRouteOrder(modelName, "default")
				require.NoError(t, err)
				savedIDs := []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[0]}
				_, err = SaveModelKeyRouteOrder(modelName, "default", initial.Revision, savedIDs)
				require.NoError(t, err)
				c := newModelKeyRouteTestChannel(t, "custom-priority-c", modelName, "default", 200, 1, 1)
				d := newModelKeyRouteTestChannel(t, "custom-priority-d", modelName, "default", 100, 1, 1)
				defer func() { common.MemoryCacheEnabled = false }()
				for _, changed := range []bool{false, true} {
					newRefs := []KeyRouteRef{{ChannelID: c.Id, EntryID: c.KeyEntryIDs[0]}, {ChannelID: d.Id, EntryID: d.KeyEntryIDs[0]}}
					if changed {
						common.MemoryCacheEnabled = false
						// Change priorities on saved and unsaved channels. Only the
						// unsaved tail may reorder; the explicit b,a prefix is fixed.
						for _, item := range []struct {
							id       int
							priority int64
						}{{a.Id, 500}, {b.Id, -100}, {c.Id, 1000}, {d.Id, 2000}} {
							require.NoError(t, db.Model(&Channel{}).Where("id = ?", item.id).Update("priority", item.priority).Error)
						}
						slices.Reverse(newRefs)
					}
					for _, memory := range []bool{false, true} {
						common.MemoryCacheEnabled = memory
						if memory {
							require.NoError(t, ReloadChannelCache(t.Context()))
						}
						savedRefs := []KeyRouteRef{{ChannelID: b.Id, EntryID: savedIDs[0]}, {ChannelID: a.Id, EntryID: savedIDs[1]}}
						assert.Equal(t, savedRefs, ModelKeyRouteFor("default", modelName), "custom order, changed=%t cache=%t", changed, memory)
						assert.Equal(t, newRefs, ModelKeyRouteRemainderFor("default", modelName), "only unsaved channels use priority, changed=%t cache=%t", changed, memory)
						order, err := GetModelKeyRouteOrder(modelName, "default")
						require.NoError(t, err)
						assert.Equal(t, []int64{savedIDs[0], savedIDs[1], newRefs[0].EntryID, newRefs[1].EntryID}, modelKeyRouteTestEntryIDs(order), "console matches routing, changed=%t cache=%t", changed, memory)
					}
				}
			})

			t.Run("model key route settings resolve overrides independently and survive reorder and reset", func(t *testing.T) {
				const modelName = "settings-route-model"
				a := newModelKeyRouteTestChannel(t, "settings-a", modelName, "default", 10, 1, 2)
				b := newModelKeyRouteTestChannel(t, "settings-b", modelName, "default", 10, 1, 2)
				defer func() { common.MemoryCacheEnabled = false }()
				common.MemoryCacheEnabled = true
				require.NoError(t, ReloadChannelCache(t.Context()))
				initial, err := GetModelKeyRouteOrder(modelName, "default")
				require.NoError(t, err)
				require.NoError(t, db.Model(&ChannelKeyEntry{}).Where("id = ?", a.KeyEntryIDs[0]).Updates(map[string]any{"priority": int64(5), "weight": uint(2)}).Error)
				require.NoError(t, db.Model(&ChannelKeyEntry{}).Where("id = ?", a.KeyEntryIDs[1]).Updates(map[string]any{"priority": int64(0), "weight": uint(0)}).Error)
				initial, err = GetModelKeyRouteOrder(modelName, "default")
				require.NoError(t, err)
				relayouted, err := SaveModelKeyRouteOrder(modelName, "default", initial.Revision, []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[1], b.KeyEntryIDs[1], a.KeyEntryIDs[0]})
				require.NoError(t, err)
				// Effective priority sorts the custom plan: a[0] (Key default 5) first,
				// then equal-priority zero entries keep saved position: b[0], a[1], b[1].
				assert.Equal(t, []int64{a.KeyEntryIDs[0], b.KeyEntryIDs[0], a.KeyEntryIDs[1], b.KeyEntryIDs[1]}, modelKeyRouteTestEntryIDs(relayouted))
				for _, memory := range []bool{false, true} {
					common.MemoryCacheEnabled = memory
					if memory {
						require.NoError(t, ReloadChannelCache(t.Context()))
					}
					order, err := GetModelKeyRouteOrder(modelName, "default")
					require.NoError(t, err)
					byID := map[int64]ModelKeyRouteItem{}
					for _, item := range order.Items {
						byID[item.EntryID] = item
					}
					first := byID[a.KeyEntryIDs[0]]
					assert.Nil(t, first.PriorityOverride)
					assert.Nil(t, first.WeightOverride)
					assert.Equal(t, int64(5), first.EffectivePriority)
					assert.Equal(t, uint(2), first.EffectiveWeight)
					require.NotNil(t, byID[a.KeyEntryIDs[0]].EntryPriority)
					require.NotNil(t, byID[a.KeyEntryIDs[0]].EntryWeight)
					require.NotNil(t, byID[a.KeyEntryIDs[1]].EntryPriority)
					assert.Equal(t, int64(0), *byID[a.KeyEntryIDs[1]].EntryPriority, "an explicit zero Key default is not null")
					assert.Equal(t, uint(0), *byID[a.KeyEntryIDs[1]].EntryWeight)
					assert.Equal(t, int64(0), byID[a.KeyEntryIDs[1]].EffectivePriority)
					assert.Equal(t, uint(0), byID[a.KeyEntryIDs[1]].EffectiveWeight)
					assert.Equal(t, int64(0), byID[b.KeyEntryIDs[0]].EffectivePriority)
					assert.Equal(t, uint(1), byID[b.KeyEntryIDs[0]].EffectiveWeight)
					assert.Equal(t, []int64{a.KeyEntryIDs[0], b.KeyEntryIDs[0], a.KeyEntryIDs[1], b.KeyEntryIDs[1]}, modelKeyRouteTestEntryIDs(order), "custom plans sort by effective priority, ties keep saved position")
				}
				// Explicit zero priority override on b's first Key replaces its inheriting default.
				priority := int64(0)
				weight := uint(7)
				saved, err := SaveModelKeyRouteSettings(modelName, "default", relayouted.Revision, b.KeyEntryIDs[0], &priority, &weight)
				require.NoError(t, err)
				assert.Equal(t, []int64{a.KeyEntryIDs[0], b.KeyEntryIDs[0], a.KeyEntryIDs[1], b.KeyEntryIDs[1]}, modelKeyRouteTestEntryIDs(saved), "settings keep saved position")
				var target ModelKeyRouteItem
				for _, item := range saved.Items {
					if item.EntryID == b.KeyEntryIDs[0] {
						target = item
					}
				}
				require.NotNil(t, target.PriorityOverride)
				assert.Equal(t, int64(0), *target.PriorityOverride)
				require.NotNil(t, target.WeightOverride)
				assert.Equal(t, uint(7), *target.WeightOverride)
				assert.Equal(t, int64(0), target.EffectivePriority, "explicit zero override replaces a Key default")
				assert.Equal(t, uint(7), target.EffectiveWeight)
				// A field left nil inherits; explicit zero is preserved as zero override.
				cleared, err := SaveModelKeyRouteSettings(modelName, "default", saved.Revision, b.KeyEntryIDs[0], nil, &weight)
				require.NoError(t, err)
				for _, item := range cleared.Items {
					if item.EntryID == b.KeyEntryIDs[0] {
						assert.Nil(t, item.PriorityOverride)
						assert.Equal(t, uint(7), item.EffectiveWeight)
					}
				}
				saved = cleared
				_, err = SaveModelKeyRouteSettings(modelName, "default", relayouted.Revision, b.KeyEntryIDs[0], &priority, nil)
				assert.ErrorIs(t, err, ErrModelKeyRouteConflict, "a stale revision is rejected")
				for _, invalid := range []*int64{common.GetPointer(int64(MaxKeyRoutingPriority + 1)), common.GetPointer(int64(-MaxKeyRoutingPriority - 1))} {
					_, err = SaveModelKeyRouteSettings(modelName, "default", saved.Revision, b.KeyEntryIDs[0], invalid, nil)
					assert.ErrorIs(t, err, ErrModelKeyRouteInvalid)
				}
				for _, invalid := range []*uint{common.GetPointer(uint(MaxKeyRoutingWeight + 1))} {
					_, err = SaveModelKeyRouteSettings(modelName, "default", saved.Revision, b.KeyEntryIDs[0], nil, invalid)
					assert.ErrorIs(t, err, ErrModelKeyRouteInvalid)
				}
				_, err = SaveModelKeyRouteSettings(modelName, "default", saved.Revision, 999999, &priority, nil)
				assert.ErrorIs(t, err, ErrModelKeyRouteInvalid)
				// Reordering keeps overrides with their allocation.
				reordered, err := SaveModelKeyRouteOrder(modelName, "default", saved.Revision, []int64{b.KeyEntryIDs[0], b.KeyEntryIDs[1], a.KeyEntryIDs[1], a.KeyEntryIDs[0]})
				require.NoError(t, err)
				for _, item := range reordered.Items {
					if item.EntryID == b.KeyEntryIDs[0] {
						assert.Nil(t, item.PriorityOverride, "the cleared priority stays cleared")
						require.NotNil(t, item.WeightOverride, "the weight override follows the allocation")
						assert.Equal(t, uint(7), *item.WeightOverride)
					}
					if item.EntryID == a.KeyEntryIDs[0] {
						assert.Nil(t, item.PriorityOverride)
						assert.Equal(t, int64(5), item.EffectivePriority)
					}
				}
				// Restore an explicit zero priority override and prove it survives reorder.
				saved, err = SaveModelKeyRouteSettings(modelName, "default", reordered.Revision, b.KeyEntryIDs[0], &priority, &weight)
				require.NoError(t, err)
				reordered, err = SaveModelKeyRouteOrder(modelName, "default", saved.Revision, []int64{b.KeyEntryIDs[0], b.KeyEntryIDs[1], a.KeyEntryIDs[1], a.KeyEntryIDs[0]})
				require.NoError(t, err)
				assert.Equal(t, []int64{a.KeyEntryIDs[0], b.KeyEntryIDs[0], b.KeyEntryIDs[1], a.KeyEntryIDs[1]}, modelKeyRouteTestEntryIDs(reordered), "effective priority sorts the saved plan, ties keep saved position")
				// Resetting the saved plan clears its model/group overrides and Key
				// defaults remain intact.
				reset, err := ResetModelKeyRouteOrder(modelName, "default", reordered.Revision)
				require.NoError(t, err)
				for _, item := range reset.Items {
					if item.EntryID == b.KeyEntryIDs[0] {
						assert.Nil(t, item.PriorityOverride, "reset clears saved model overrides")
						assert.Nil(t, item.WeightOverride)
					}
					if item.EntryID == a.KeyEntryIDs[0] {
						assert.Equal(t, int64(5), item.EffectivePriority, "Key defaults are untouched by reset")
						assert.Equal(t, uint(2), item.EffectiveWeight)
					}
				}
			})

			t.Run("model key route settings batch shares one priority and keeps weight", func(t *testing.T) {
				const modelName = "settings-batch-model"
				a := newModelKeyRouteTestChannel(t, "batch-a", modelName, "default", 10, 1, 2)
				b := newModelKeyRouteTestChannel(t, "batch-b", modelName, "default", 10, 1, 2)
				initial, err := GetModelKeyRouteOrder(modelName, "default")
				require.NoError(t, err)
				priority, weight := int64(-4), uint(3)
				saved, err := SaveModelKeyRouteSettingsBatch(modelName, "default", initial.Revision, []int64{a.KeyEntryIDs[0], b.KeyEntryIDs[1]}, &priority, &weight)
				require.NoError(t, err)
				byID := map[int64]ModelKeyRouteItem{}
				for _, item := range saved.Items {
					byID[item.EntryID] = item
				}
				assert.Equal(t, int64(-4), byID[a.KeyEntryIDs[0]].EffectivePriority)
				assert.Equal(t, uint(3), byID[a.KeyEntryIDs[0]].EffectiveWeight)
				assert.Equal(t, int64(-4), byID[b.KeyEntryIDs[1]].EffectivePriority)
				assert.Equal(t, uint(3), byID[b.KeyEntryIDs[1]].EffectiveWeight)
				require.NotNil(t, byID[a.KeyEntryIDs[1]].EffectivePriority)
				assert.Equal(t, int64(0), byID[a.KeyEntryIDs[1]].EffectivePriority, "unselected Keys keep their defaults")
				_, err = SaveModelKeyRouteSettingsBatch(modelName, "default", initial.Revision, []int64{a.KeyEntryIDs[0]}, &priority, &weight)
				assert.ErrorIs(t, err, ErrModelKeyRouteConflict, "a stale revision is rejected")
				_, err = SaveModelKeyRouteSettingsBatch(modelName, "default", saved.Revision, nil, &priority, &weight)
				assert.ErrorIs(t, err, ErrModelKeyRouteInvalid)
				_, err = SaveModelKeyRouteSettingsBatch(modelName, "default", saved.Revision, []int64{a.KeyEntryIDs[0], a.KeyEntryIDs[0]}, &priority, &weight)
				assert.ErrorIs(t, err, ErrModelKeyRouteInvalid)
				_, err = SaveModelKeyRouteSettingsBatch(modelName, "default", saved.Revision, []int64{999999}, &priority, &weight)
				assert.ErrorIs(t, err, ErrModelKeyRouteInvalid)
			})

			t.Run("drag saves order and priorities together", func(t *testing.T) {
				const name = "drag-priority-model"
				a := newModelKeyRouteTestChannel(t, "drag-a", name, "default", 10, 1, 3)
				hidden := newModelKeyRouteTestChannel(t, "drag-hidden", name, "default", 10, 7, 1)
				common.MemoryCacheEnabled = true
				defer func() { common.MemoryCacheEnabled = false }()
				require.NoError(t, ReloadChannelCache(t.Context()))
				initial, err := GetModelKeyRouteOrder(name, "default")
				require.NoError(t, err)
				first, second, third := a.KeyEntryIDs[0], a.KeyEntryIDs[1], a.KeyEntryIDs[2]
				weight := uint(3)
				seeded, err := SaveModelKeyRouteSettings(name, "default", initial.Revision, second, nil, &weight)
				require.NoError(t, err)
				require.Len(t, seeded.Items, 4)
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", hidden.Id).UpdateColumn("hidden", true).Error)
				visible, err := GetModelKeyRouteOrder(name, "default")
				require.NoError(t, err)
				priority := func(value int64) *int64 { return &value }
				order := []int64{third, second, first}
				priorities := map[int64]*int64{third: priority(10), second: priority(0)}
				moved, err := SaveModelKeyRouteOrderWithPriorities(name, "default", visible.Revision, order, priorities)
				require.NoError(t, err)
				require.Equal(t, order, modelKeyRouteTestEntryIDs(moved))
				assert.Equal(t, int64(10), moved.Items[0].EffectivePriority)
				assert.Equal(t, common.GetPointer(int64(0)), moved.Items[1].PriorityOverride)
				assert.Equal(t, &weight, moved.Items[1].WeightOverride)
				assert.Nil(t, moved.Items[2].PriorityOverride)
				saved, err := GetModelKeyRouteOrder(name, "default")
				require.NoError(t, err)
				assert.Equal(t, moved, saved)
				refs := ModelKeyRouteFor("default", name)
				require.Len(t, refs, 4)
				assert.Equal(t, hidden.KeyEntryIDs[0], refs[0].EntryID)
				assert.Equal(t, third, refs[1].EntryID)
				assert.Equal(t, common.GetPointer(int64(10)), refs[1].Priority)
				assert.Equal(t, &weight, refs[2].Weight)
				legacy, err := SaveModelKeyRouteOrder(name, "default", moved.Revision, []int64{third, first, second})
				require.NoError(t, err)
				require.Equal(t, []int64{third, first, second}, modelKeyRouteTestEntryIDs(legacy))
				assert.Equal(t, &weight, legacy.Items[2].WeightOverride)
				assert.Equal(t, int64(10), legacy.Items[0].EffectivePriority)
				for _, invalid := range []map[int64]*int64{{hidden.KeyEntryIDs[0]: priority(50)}, {999999: priority(50)}, {first: priority(MaxKeyRoutingPriority + 1)}, {second: priority(-MaxKeyRoutingPriority - 1)}} {
					_, err := SaveModelKeyRouteOrderWithPriorities(name, "default", legacy.Revision, order, invalid)
					assert.ErrorIs(t, err, ErrModelKeyRouteInvalid)
				}
				// An explicit null restores the inherited priority while keeping the
				// order, the other overrides and every weight.
				reverted, err := SaveModelKeyRouteOrderWithPriorities(name, "default", legacy.Revision, order, map[int64]*int64{third: nil})
				require.NoError(t, err)
				require.Equal(t, order, modelKeyRouteTestEntryIDs(reverted))
				assert.Nil(t, reverted.Items[0].PriorityOverride)
				assert.Equal(t, common.GetPointer(int64(0)), reverted.Items[1].PriorityOverride)
				assert.Equal(t, &weight, reverted.Items[1].WeightOverride)
				after, err := GetModelKeyRouteOrder(name, "default")
				require.NoError(t, err)
				assert.Equal(t, reverted, after)
			})

			t.Run("new Keys retain replacement mapping in console and routing", func(t *testing.T) {
				savedChannel := newModelKeyRouteTestChannel(t, "mapping-saved", "mapping-route-model", "default", 100, 1, 1)
				initial, err := GetModelKeyRouteOrder("mapping-route-model", "default")
				require.NoError(t, err)
				_, err = SaveModelKeyRouteOrder("mapping-route-model", "default", initial.Revision, savedChannel.KeyEntryIDs)
				require.NoError(t, err)

				replacement := newModelKeyRouteTestChannel(t, "mapping-replacement", "mapping-route-model", "default", 300, 1, 2)
				// These two maps are individually valid. Only an incorrect overlay
				// creates a cycle; replacement must never follow the inherited edge.
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", replacement.Id).
					Update("model_mapping", `{"Upstream-Route":"mapping-route-model"}`).Error)
				updated, err := MutateChannelKeyEntries(t.Context(), replacement.Id, replacement.ChannelInfo.KeyEntryRevision,
					func(_ *gorm.DB, current *Channel, entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
						require.NoError(t, entries[0].SetModelMapping(`{"mapping-route-model":"Upstream-Route"}`, current, KeyModelMappingReplace))
						require.NoError(t, entries[0].SetKeyModels([]string{"Upstream-Route"}))
						entries[1].ScopeMode, entries[1].Models = "allowlist", "[]"
						return entries, nil, nil
					})
				require.NoError(t, err)
				lower := newModelKeyRouteTestChannel(t, "mapping-lower", "mapping-route-model", "default", 200, 1, 1)
				defer func() { common.MemoryCacheEnabled = false }()
				for _, memory := range []bool{false, true} {
					common.MemoryCacheEnabled = memory
					if memory {
						require.NoError(t, ReloadChannelCache(t.Context()))
					}
					assert.Equal(t, []KeyRouteRef{
						{ChannelID: replacement.Id, EntryID: updated.KeyEntryIDs[0]},
						{ChannelID: lower.Id, EntryID: lower.KeyEntryIDs[0]},
					}, ModelKeyRouteRemainderFor("default", "mapping-route-model"), "replacement Key precedes lower-priority New Keys, cache=%t", memory)
					order, err := GetModelKeyRouteOrder("mapping-route-model", "default")
					require.NoError(t, err)
					assert.Equal(t, []int64{savedChannel.KeyEntryIDs[0], updated.KeyEntryIDs[0], lower.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(order))
					assert.True(t, order.Items[1].New)
					loaded, err := CacheGetChannel(replacement.Id)
					require.NoError(t, err)
					upstream, ok := loaded.RoutingUpstreamModelNameForKey(0, "mapping-route-model")
					require.True(t, ok)
					assert.Equal(t, "Upstream-Route", upstream)
				}
				var count int64
				require.NoError(t, db.Model(&ModelKeyRoute{}).Where("model = ?", "mapping-route-model").Count(&count).Error)
				assert.Equal(t, int64(1), count, "New Keys remain unstored")
			})

			t.Run("global application shares policy without granting access", func(t *testing.T) {
				const name = "global-route"
				a := newModelKeyRouteTestChannel(t, "global-shared", name+",global-control", "wide,narrow", 100, 1, 2)
				b := newModelKeyRouteTestChannel(t, "global-extra", name, "wide", 50, 1, 1)
				first, second, extra := a.KeyEntryIDs[0], a.KeyEntryIDs[1], b.KeyEntryIDs[0]
				read := func(group string) ModelKeyRouteOrder {
					t.Helper()
					order, err := GetModelKeyRouteOrder(name, group)
					require.NoError(t, err)
					return order
				}
				preview := func(group string) ModelKeyRouteOrder {
					t.Helper()
					order, err := PreviewGlobalModelKeyRoute(name, group)
					require.NoError(t, err)
					require.NotEmpty(t, order.GlobalRevision)
					assert.Equal(t, read(group).Revision, order.Revision)
					return order
				}
				control, err := GetModelKeyRouteOrder("global-control", "wide")
				require.NoError(t, err)
				control, err = SaveModelKeyRouteOrder("global-control", "wide", control.Revision, []int64{second, first})
				require.NoError(t, err)
				shared, err := SaveModelKeyRouteOrder(name, "", read("").Revision, []int64{first, extra, second})
				require.NoError(t, err)
				shared, err = SaveModelKeyRouteSettings(name, "", shared.Revision, extra, nil, common.GetPointer(uint(7)))
				require.NoError(t, err)
				narrow, err := SaveModelKeyRouteSettings(name, "narrow", read("narrow").Revision, second, common.GetPointer(int64(0)), common.GetPointer(uint(0)))
				require.NoError(t, err)
				assert.Equal(t, shared, read(""), "a local edit after inheritance must not overwrite shared rows")
				_, err = SaveModelKeyRouteOrder(name, "narrow", narrow.Revision, []int64{second, first})
				require.NoError(t, err)
				stale := preview("narrow")
				wide, err := SaveModelKeyRouteSettings(name, "wide", read("wide").Revision, first, common.GetPointer(int64(20)), nil)
				require.NoError(t, err)
				_, err = ApplyGlobalModelKeyRoute(name, "narrow", stale.Revision, stale.GlobalRevision)
				require.ErrorIs(t, err, ErrModelKeyRouteConflict)
				assert.Equal(t, wide, read("wide"))
				assert.Equal(t, shared, read(""))
				fresh := preview("narrow")
				result, err := ApplyGlobalModelKeyRoute(name, "narrow", fresh.Revision, fresh.GlobalRevision)
				require.NoError(t, err)
				assert.Equal(t, read("narrow"), result)
				assert.Equal(t, "all", result.CustomScope)
				require.Equal(t, []int64{second, first}, modelKeyRouteTestEntryIDs(result))
				assert.Equal(t, common.GetPointer(uint(0)), result.Items[0].WeightOverride)
				assert.Equal(t, common.GetPointer(int64(0)), result.Items[0].PriorityOverride)
				wide = read("wide")
				require.Equal(t, []int64{second, extra, first}, modelKeyRouteTestEntryIDs(wide))
				assert.Equal(t, uint(7), wide.Items[1].EffectiveWeight)
				assert.Equal(t, "all", wide.CustomScope)
				defer func() { common.MemoryCacheEnabled = false }()
				for _, memory := range []bool{true, false} {
					common.MemoryCacheEnabled = memory
					assert.Equal(t, ModelKeyRouteFor("wide", name), ModelKeyRouteFor("narrow", name))
					require.Len(t, ModelKeyRouteFor("wide", name), 3)
				}
				_, err = SaveModelKeyRouteSettings(name, "wide", wide.Revision, first, common.GetPointer(int64(12)), nil)
				require.NoError(t, err)
				all := preview("")
				_, err = ApplyGlobalModelKeyRoute(name, "", all.Revision, all.GlobalRevision)
				require.NoError(t, err)
				updated, err := SaveModelKeyRouteSettings(name, "", read("").Revision, first, common.GetPointer(int64(10)), nil)
				require.NoError(t, err)
				assert.Equal(t, updated.Items, read("wide").Items)
				assert.Equal(t, int64(10), read("narrow").Items[0].EffectivePriority)
				after, err := GetModelKeyRouteOrder("global-control", "wide")
				require.NoError(t, err)
				assert.Equal(t, control, after)
			})

			t.Run("global application distinguishes stale overrides from hidden slots", func(t *testing.T) {
				const name = "global-hidden-model"
				live := newModelKeyRouteTestChannel(t, "global-live", name, "wide,narrow", 50, 1, 2)
				old := newModelKeyRouteTestChannel(t, "global-old", "different-model", "wide", 40, 1, 1)
				hidden := newModelKeyRouteTestChannel(t, "global-hidden", name, "narrow", 30, 1, 1)
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", hidden.Id).UpdateColumn("hidden", true).Error)
				rows := []ModelKeyRoute{
					{ScopeKey: modelChannelPriorityScopeKey(name, "wide"), Model: name, GroupName: "wide", ChannelId: old.Id, KeyEntryId: old.KeyEntryIDs[0]},
					{ScopeKey: modelChannelPriorityScopeKey(name, "narrow"), Model: name, GroupName: "narrow", ChannelId: hidden.Id, KeyEntryId: hidden.KeyEntryIDs[0], Position: 1, Weight: common.GetPointer(uint(0))},
				}
				require.NoError(t, db.Create(&rows).Error)
				preview, err := PreviewGlobalModelKeyRoute(name, "")
				require.NoError(t, err)
				_, err = ApplyGlobalModelKeyRoute(name, "", preview.Revision, preview.GlobalRevision)
				require.NoError(t, err)
				wide, err := GetModelKeyRouteOrder(name, "wide")
				require.NoError(t, err)
				assert.Equal(t, "all", wide.CustomScope)
				var kept ModelKeyRoute
				require.NoError(t, db.Where("scope_key = ? AND key_entry_id = ?", rows[1].ScopeKey, rows[1].KeyEntryId).First(&kept).Error)
				assert.Equal(t, rows[1], kept)
				refs := ModelKeyRouteFor("narrow", name)
				require.Len(t, refs, 3)
				assert.Equal(t, []int64{live.KeyEntryIDs[0], hidden.KeyEntryIDs[0], live.KeyEntryIDs[1]}, []int64{refs[0].EntryID, refs[1].EntryID, refs[2].EntryID})
			})

			t.Run("group scope wins and reset restores all groups in both routing modes", func(t *testing.T) {
				a := newModelKeyRouteTestChannel(t, "scope-a", "scope-model", "default,second", 100, 1, 1)
				b := newModelKeyRouteTestChannel(t, "scope-b", "scope-model", "default,second", 90, 1, 1)
				initial, err := GetModelKeyRouteOrder("scope-model", "")
				require.NoError(t, err)
				_, err = SaveModelKeyRouteOrder("scope-model", "", initial.Revision, []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[0]})
				require.NoError(t, err)
				group, err := GetModelKeyRouteOrder("scope-model", "default")
				require.NoError(t, err)
				assert.Equal(t, "all", group.CustomScope)
				saved, err := SaveModelKeyRouteOrder("scope-model", "default", group.Revision, []int64{a.KeyEntryIDs[0], b.KeyEntryIDs[0]})
				require.NoError(t, err)
				assert.Equal(t, "group", saved.CustomScope)
				for _, memory := range []bool{false, true} {
					common.MemoryCacheEnabled = memory
					if memory {
						require.NoError(t, ReloadChannelCache(context.Background()))
					}
					assert.Equal(t, []KeyRouteRef{{ChannelID: a.Id, EntryID: a.KeyEntryIDs[0]}, {ChannelID: b.Id, EntryID: b.KeyEntryIDs[0]}}, ModelKeyRouteFor("default", "scope-model"))
					assert.Equal(t, []KeyRouteRef{{ChannelID: b.Id, EntryID: b.KeyEntryIDs[0]}, {ChannelID: a.Id, EntryID: a.KeyEntryIDs[0]}}, ModelKeyRouteFor("second", "scope-model"))
				}
				reset, err := ResetModelKeyRouteOrder("scope-model", "default", saved.Revision)
				require.NoError(t, err)
				assert.Equal(t, "all", reset.CustomScope)
				assert.Equal(t, []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(reset))
				assert.Equal(t, []KeyRouteRef{{ChannelID: b.Id, EntryID: b.KeyEntryIDs[0]}, {ChannelID: a.Id, EntryID: a.KeyEntryIDs[0]}}, ModelKeyRouteFor("default", "scope-model"))
				common.MemoryCacheEnabled = false
			})

			t.Run("model scopes retired keys disabled status remarks and string identity", func(t *testing.T) {
				channel := newModelKeyRouteTestChannel(t, "candidate-scopes", "candidate-model,other-model", "default", 100, 1, 5)
				updated, err := MutateChannelKeyEntries(context.Background(), channel.Id, channel.ChannelInfo.KeyEntryRevision, func(_ *gorm.DB, _ *Channel, entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
					entries[0].Status = common.ChannelStatusManuallyDisabled
					require.NoError(t, entries[0].SetRemark("route note 甲"))
					require.NoError(t, entries[1].SetKeyModels([]string{"other-model"}))
					entries[2].ScopeMode, entries[2].Models = "allowlist", "[]"
					entries[3].BoundUserId = 17
					require.NoError(t, entries[3].SetKeyModels([]string{"candidate-model"}))
					return entries[:4], entries[4:], nil
				})
				require.NoError(t, err)
				order, err := GetModelKeyRouteOrder("candidate-model", "default")
				require.NoError(t, err)
				require.Len(t, order.Items, 2)
				assert.Equal(t, []int64{updated.KeyEntryIDs[0], updated.KeyEntryIDs[3]}, modelKeyRouteTestEntryIDs(order))
				assert.Equal(t, common.ChannelStatusManuallyDisabled, order.Items[0].KeyStatus)
				assert.Equal(t, "route note 甲", order.Items[0].KeyName)
				assert.Empty(t, order.Items[1].KeyName)
				assert.Equal(t, 17, order.Items[1].BoundUserID)
				assert.Equal(t, 3, order.Items[1].KeyIndex)
				encoded, err := common.Marshal(order)
				require.NoError(t, err)
				assert.Contains(t, string(encoded), fmt.Sprintf(`"entry_id":"%d"`, updated.KeyEntryIDs[0]))
				largeID, err := common.Marshal(ModelKeyRouteItem{EntryID: 9007199254740993})
				require.NoError(t, err)
				assert.Contains(t, string(largeID), `"entry_id":"9007199254740993"`, "stable allocation IDs stay decimal strings beyond JavaScript's exact integer range")
				assert.NotContains(t, string(encoded), "route-test-credential")
				// Disabled channels remain visible with their actual status.
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", channel.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
				require.NoError(t, db.Model(&Ability{}).Where("channel_id = ?", channel.Id).Update("enabled", false).Error)
				disabled, err := GetModelKeyRouteOrder("candidate-model", "default")
				require.NoError(t, err)
				assert.Equal(t, modelKeyRouteTestEntryIDs(order), modelKeyRouteTestEntryIDs(disabled))
				assert.Equal(t, common.ChannelStatusManuallyDisabled, disabled.Items[0].ChannelStatus)
			})

			t.Run("Key labels prefer Name with exact Remark and empty fallbacks", func(t *testing.T) {
				latin, chinese := strings.Repeat("K", 255), strings.Repeat("键", 255)
				cases := []struct {
					label, name, remark, want string
				}{
					{"Name wins", "  Preferred 名称  ", "different remark", "  Preferred 名称  "},
					{"empty Name uses Remark", "", "  Fallback 备注  ", "  Fallback 备注  "},
					{"both empty for UI index", "", "", ""},
					{"255 Latin characters", latin, "not the fallback", latin},
					{"255 Chinese characters", chinese, "not the fallback", chinese},
					{"whitespace Name is nonempty", " \t ", "not the fallback", " \t "},
					{"whitespace Remark is nonempty", "", " \t ", " \t "},
				}
				channel := newModelKeyRouteTestChannel(t, "label-precedence", "label-precedence-model", "default", 100, 1, len(cases))
				updated, err := MutateChannelKeyEntries(t.Context(), channel.Id, channel.ChannelInfo.KeyEntryRevision,
					func(_ *gorm.DB, _ *Channel, entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
						require.Len(t, entries, len(cases))
						for i, tc := range cases {
							require.NoError(t, entries[i].SetName(tc.name))
							require.NoError(t, entries[i].SetRemark(tc.remark))
						}
						return entries, nil, nil
					})
				require.NoError(t, err)
				order, err := GetModelKeyRouteOrder("label-precedence-model", "default")
				require.NoError(t, err)
				require.Len(t, order.Items, len(cases))
				assert.Equal(t, updated.KeyEntryIDs, modelKeyRouteTestEntryIDs(order))
				for i, tc := range cases {
					assert.Equal(t, tc.want, order.Items[i].KeyName, tc.label)
				}
				encoded, err := common.Marshal(order)
				require.NoError(t, err)
				for _, secret := range channel.GetKeys() {
					assert.NotContains(t, string(encoded), secret, "routing labels never expose a credential")
				}
			})

			t.Run("exact model precedes normalized fallback and case scopes stay separate", func(t *testing.T) {
				a := newModelKeyRouteTestChannel(t, "fallback-a", "fallback-model", "default", 100, 1, 1)
				b := newModelKeyRouteTestChannel(t, "fallback-b", "fallback-model", "default", 90, 1, 1)
				alias := "fallback-model@effort:max"
				initial, err := GetModelKeyRouteOrder(alias, "default")
				require.NoError(t, err)
				assert.Equal(t, "fallback-model", initial.Model)
				_, err = SaveModelKeyRouteOrder(alias, "default", initial.Revision, []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[0]})
				require.NoError(t, err)
				for _, memory := range []bool{false, true} {
					common.MemoryCacheEnabled = memory
					if memory {
						require.NoError(t, ReloadChannelCache(context.Background()))
					}
					assert.Equal(t, []KeyRouteRef{{ChannelID: b.Id, EntryID: b.KeyEntryIDs[0]}, {ChannelID: a.Id, EntryID: a.KeyEntryIDs[0]}}, ModelKeyRouteFor("default", alias))
				}
				common.MemoryCacheEnabled = false
				exact := newModelKeyRouteTestChannel(t, "exact-alias", alias, "default", 50, 1, 1)
				upper := newModelKeyRouteTestChannel(t, "upper-alias", "Fallback-Model", "Default", 50, 1, 1)
				exactOrder, err := GetModelKeyRouteOrder(alias, "default")
				require.NoError(t, err)
				assert.False(t, exactOrder.Custom, "a real exact catalog model never inherits its stripped model's route")
				_, err = SaveModelKeyRouteOrder(alias, "default", exactOrder.Revision, []int64{exact.KeyEntryIDs[0]})
				require.NoError(t, err)
				upperOrder, err := GetModelKeyRouteOrder("Fallback-Model", "Default")
				require.NoError(t, err)
				_, err = SaveModelKeyRouteOrder("Fallback-Model", "Default", upperOrder.Revision, []int64{upper.KeyEntryIDs[0]})
				require.NoError(t, err)
				for _, memory := range []bool{false, true} {
					common.MemoryCacheEnabled = memory
					if memory {
						require.NoError(t, ReloadChannelCache(context.Background()))
					}
					assert.Equal(t, []KeyRouteRef{{ChannelID: exact.Id, EntryID: exact.KeyEntryIDs[0]}}, ModelKeyRouteFor("default", alias))
					assert.Equal(t, []KeyRouteRef{{ChannelID: b.Id, EntryID: b.KeyEntryIDs[0]}, {ChannelID: a.Id, EntryID: a.KeyEntryIDs[0]}}, ModelKeyRouteFor("default", "fallback-model"))
					assert.Equal(t, []KeyRouteRef{{ChannelID: upper.Id, EntryID: upper.KeyEntryIDs[0]}}, ModelKeyRouteFor("Default", "Fallback-Model"))
					assert.Nil(t, ModelKeyRouteFor("default", "Fallback-Model"))
				}
				common.MemoryCacheEnabled = false
			})

			t.Run("hidden route slots survive visible saves resets and unhide", func(t *testing.T) {
				for _, group := range []string{"", "default"} {
					t.Run("scope="+group, func(t *testing.T) {
						modelName := "visibility-route-" + group
						a := newModelKeyRouteTestChannel(t, modelName+"-a", modelName, "default", 100, 1, 1)
						b := newModelKeyRouteTestChannel(t, modelName+"-b", modelName, "default", 80, 1, 1)
						hidden := newModelKeyRouteTestChannel(t, modelName+"-hidden", modelName, "default", 90, 1, 2)
						initial, err := GetModelKeyRouteOrder(modelName, "")
						require.NoError(t, err)
						canonicalIDs := []int64{a.KeyEntryIDs[0], hidden.KeyEntryIDs[1], b.KeyEntryIDs[0], hidden.KeyEntryIDs[0]}
						_, err = SaveModelKeyRouteOrder(modelName, "", initial.Revision, canonicalIDs)
						require.NoError(t, err)
						beforeHide, err := GetModelKeyRouteOrder(modelName, group)
						require.NoError(t, err)
						var allBefore []ModelKeyRoute
						require.NoError(t, db.Where("scope_key = ?", modelChannelPriorityScopeKey(modelName, "")).Order("position").Find(&allBefore).Error)
						require.NoError(t, db.Model(&Channel{}).Where("id = ?", hidden.Id).UpdateColumn("hidden", true).Error)
						visible, err := GetModelKeyRouteOrder(modelName, group)
						require.NoError(t, err)
						assert.Equal(t, []int64{a.KeyEntryIDs[0], b.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(visible))
						assert.NotEqual(t, beforeHide.Revision, visible.Revision)
						_, err = SaveModelKeyRouteOrder(modelName, group, beforeHide.Revision, canonicalIDs)
						assert.ErrorIs(t, err, ErrModelKeyRouteConflict, "a hidden toggle invalidates the old complete editor too")
						_, err = ResetModelKeyRouteOrder(modelName, group, beforeHide.Revision)
						assert.ErrorIs(t, err, ErrModelKeyRouteConflict)
						saved, err := SaveModelKeyRouteOrder(modelName, group, visible.Revision, []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[0]})
						require.NoError(t, err, "a save is a permutation of the visible projection only")
						assert.Equal(t, []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(saved))
						persisted, err := GetModelKeyRouteOrder(modelName, group)
						require.NoError(t, err)
						assert.Equal(t, saved, persisted, "the save response revision is immediately reusable")
						var rows []ModelKeyRoute
						require.NoError(t, db.Where("scope_key = ?", modelChannelPriorityScopeKey(modelName, group)).Order("position").Find(&rows).Error)
						require.Len(t, rows, 4)
						assert.Equal(t, []int64{b.KeyEntryIDs[0], hidden.KeyEntryIDs[1], a.KeyEntryIDs[0], hidden.KeyEntryIDs[0]}, []int64{rows[0].KeyEntryId, rows[1].KeyEntryId, rows[2].KeyEntryId, rows[3].KeyEntryId})
						assert.Equal(t, 1, rows[1].Position)
						assert.Equal(t, 3, rows[3].Position)
						if group == "" {
							assert.Equal(t, allBefore[1], rows[1], "hidden persisted rows are not rewritten")
							assert.Equal(t, allBefore[3], rows[3])
						} else {
							var allAfter []ModelKeyRoute
							require.NoError(t, db.Where("scope_key = ?", modelChannelPriorityScopeKey(modelName, "")).Order("position").Find(&allAfter).Error)
							assert.Equal(t, allBefore, allAfter, "a visible group save overlays the inherited order without rewriting all groups")
						}
						for _, memory := range []bool{false, true} {
							common.MemoryCacheEnabled = memory
							if memory {
								require.NoError(t, ReloadChannelCache(t.Context()))
							}
							assert.Equal(t, []KeyRouteRef{{ChannelID: b.Id, EntryID: b.KeyEntryIDs[0]}, {ChannelID: hidden.Id, EntryID: hidden.KeyEntryIDs[1]}, {ChannelID: a.Id, EntryID: a.KeyEntryIDs[0]}, {ChannelID: hidden.Id, EntryID: hidden.KeyEntryIDs[0]}}, ModelKeyRouteFor("default", modelName), "runtime retains hidden slots, cache=%t", memory)
						}
						common.MemoryCacheEnabled = false
						reset, err := ResetModelKeyRouteOrder(modelName, group, saved.Revision)
						require.NoError(t, err)
						var kept []ModelKeyRoute
						require.NoError(t, db.Where("scope_key = ?", modelChannelPriorityScopeKey(modelName, group)).Order("position").Find(&kept).Error)
						assert.Equal(t, []ModelKeyRoute{rows[1], rows[3]}, kept, "reset removes visible rows only, keeping hidden positions and timestamps")
						assert.Equal(t, []int64{a.KeyEntryIDs[0], b.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(reset))
						require.NoError(t, db.Model(&Channel{}).Where("id = ?", hidden.Id).UpdateColumn("hidden", false).Error)
						unhidden, err := GetModelKeyRouteOrder(modelName, group)
						require.NoError(t, err)
						assert.Equal(t, []int64{hidden.KeyEntryIDs[1], hidden.KeyEntryIDs[0], a.KeyEntryIDs[0], b.KeyEntryIDs[0]}, modelKeyRouteTestEntryIDs(unhidden))
						_, err = ResetModelKeyRouteOrder(modelName, group, reset.Revision)
						assert.ErrorIs(t, err, ErrModelKeyRouteConflict, "unhide invalidates the visible editor")
					})
				}
			})

			t.Run("hidden-only and newly hidden Keys stay in runtime routes", func(t *testing.T) {
				channel := newModelKeyRouteTestChannel(t, "visibility-only", "visibility-only-model", "default", 100, 1, 1)
				initial, err := GetModelKeyRouteOrder("visibility-only-model", "default")
				require.NoError(t, err)
				_, err = SaveModelKeyRouteOrder("visibility-only-model", "default", initial.Revision, channel.KeyEntryIDs)
				require.NoError(t, err)
				late := newModelKeyRouteTestChannel(t, "visibility-late", "visibility-only-model", "default", 90, 1, 1)
				require.NoError(t, db.Model(&Channel{}).Where("id IN ?", []int{channel.Id, late.Id}).UpdateColumn("hidden", true).Error)
				for _, memory := range []bool{false, true} {
					common.MemoryCacheEnabled = memory
					if memory {
						require.NoError(t, ReloadChannelCache(t.Context()))
					}
					order, err := GetModelKeyRouteOrder("visibility-only-model", "default")
					require.NoError(t, err)
					assert.Equal(t, []ModelKeyRouteItem{}, order.Items, "hidden-only console reads are empty, not missing runtime candidates")
					assert.Equal(t, []KeyRouteRef{{ChannelID: channel.Id, EntryID: channel.KeyEntryIDs[0]}}, ModelKeyRouteFor("default", "visibility-only-model"))
					assert.Equal(t, []KeyRouteRef{{ChannelID: late.Id, EntryID: late.KeyEntryIDs[0]}}, ModelKeyRouteRemainderFor("default", "visibility-only-model"), "new hidden Keys remain eligible after saved routes")
				}
				common.MemoryCacheEnabled = false
			})

			t.Run("reset clears a persisted group scope after its abilities disappear", func(t *testing.T) {
				modelName := "stale-route-scope"
				channel := newModelKeyRouteTestChannel(t, "stale-route-channel", modelName, "default", 100, 1, 1)
				initial, err := GetModelKeyRouteOrder(modelName, "default")
				require.NoError(t, err)
				_, err = SaveModelKeyRouteOrder(modelName, "default", initial.Revision, channel.KeyEntryIDs)
				require.NoError(t, err)
				require.NoError(t, db.Where("model = ? AND "+commonGroupCol+" = ?", modelName, "default").Delete(&Ability{}).Error)

				stale, err := GetModelKeyRouteOrder(modelName, "default")
				require.NoError(t, err, "a persisted scope remains addressable after its ability disappears")
				assert.Empty(t, stale.Items)
				assert.True(t, stale.Custom)
				reset, err := ResetModelKeyRouteOrder(modelName, "default", stale.Revision)
				require.NoError(t, err, "reset must remove the now-visible stale scope")
				assert.Empty(t, reset.Items)
				var count int64
				require.NoError(t, db.Model(&ModelKeyRoute{}).Where("scope_key = ?", modelChannelPriorityScopeKey(modelName, "default")).Count(&count).Error)
				assert.Zero(t, count)
				_, err = GetModelKeyRouteOrder(modelName, "default")
				assert.ErrorIs(t, err, ErrModelKeyRouteInvalid, "an unknown scope remains rejected after reset")
			})

			t.Run("hide committed while save waits for a row rejects its old revision", func(t *testing.T) {
				if dialect == "sqlite" {
					t.Skip("SQLite writer serialization is covered by the public hidden API fixture")
				}
				a := newModelKeyRouteTestChannel(t, "visibility-cas-a", "visibility-cas", "default", 100, 1, 1)
				b := newModelKeyRouteTestChannel(t, "visibility-cas-b", "visibility-cas", "default", 90, 1, 1)
				initial, err := GetModelKeyRouteOrder("visibility-cas", "default")
				require.NoError(t, err)
				pool.SetMaxOpenConns(2)
				defer pool.SetMaxOpenConns(1)
				locked, release, reading := make(chan struct{}), make(chan struct{}), make(chan struct{})
				writer, saved := make(chan error, 1), make(chan error, 1)
				var releaseOnce, readingOnce sync.Once
				t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
				go func() {
					writer <- db.Transaction(func(tx *gorm.DB) error {
						var channel Channel
						if err := lockForUpdate(tx).Select("id").First(&channel, b.Id).Error; err != nil {
							return err
						}
						if err := tx.Model(&Channel{}).Where("id = ?", b.Id).UpdateColumn("hidden", true).Error; err != nil {
							return err
						}
						close(locked)
						<-release
						return nil
					})
				}()
				select {
				case <-locked:
				case err := <-writer:
					t.Fatalf("hidden writer failed before locking: %v", err)
				}
				const callback = "test:route-hidden-current-read"
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*[]*Channel); ok {
						readingOnce.Do(func() { close(reading) })
					}
				}))
				t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
				go func() {
					_, err := SaveModelKeyRouteOrder("visibility-cas", "default", initial.Revision, []int64{b.KeyEntryIDs[0], a.KeyEntryIDs[0]})
					saved <- err
				}()
				<-reading
				releaseOnce.Do(func() { close(release) })
				require.NoError(t, <-writer)
				assert.ErrorIs(t, <-saved, ErrModelKeyRouteConflict, "the locking current read sees hide after waiting, even under MySQL REPEATABLE READ")
				var rows []ModelKeyRoute
				require.NoError(t, db.Where("scope_key = ?", modelChannelPriorityScopeKey("visibility-cas", "default")).Find(&rows).Error)
				assert.Empty(t, rows, "the stale save cannot persist any visible or hidden position")
			})

			t.Run("all channel deletion paths prune both scopes", func(t *testing.T) {
				for _, path := range []string{"single", "batch", "status", "disabled"} {
					t.Run(path, func(t *testing.T) {
						modelName := "prune-" + path
						channel := newModelKeyRouteTestChannel(t, modelName, modelName, "default", 100, 1, 1)
						seedPublicFingerprint(t, &channel, modelName, 0.8)
						for _, group := range []string{"", "default"} {
							order, err := GetModelKeyRouteOrder(modelName, group)
							require.NoError(t, err)
							_, err = SaveModelKeyRouteOrder(modelName, group, order.Revision, channel.KeyEntryIDs)
							require.NoError(t, err)
						}
						common.MemoryCacheEnabled = true
						defer func() { common.MemoryCacheEnabled = false }()
						require.NoError(t, ReloadChannelCache(context.Background()))
						switch path {
						case "single":
							require.NoError(t, channel.Delete())
						case "batch":
							_, err := BatchDeleteChannels([]int{channel.Id})
							require.NoError(t, err)
						case "status":
							require.NoError(t, db.Model(&Channel{}).Where("id = ?", channel.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
							_, err := DeleteChannelByStatus(int64(common.ChannelStatusManuallyDisabled))
							require.NoError(t, err)
						case "disabled":
							require.NoError(t, db.Model(&Channel{}).Where("id = ?", channel.Id).Update("status", common.ChannelStatusAutoDisabled).Error)
							_, err := DeleteDisabledChannel()
							require.NoError(t, err)
						}
						_, err := GetChannelModelFingerprint(t.Context(), channel.Id, modelName)
						require.ErrorIs(t, err, ErrChannelModelFingerprintNotFound, "deletion must prune the stored measurement")
						var count int64
						require.NoError(t, db.Model(&ModelKeyRoute{}).Where("channel_id = ?", channel.Id).Count(&count).Error)
						assert.Zero(t, count)
						assert.Nil(t, ModelKeyRouteFor("default", modelName), "deletion publishes immediately")
						common.MemoryCacheEnabled = false
						assert.Nil(t, ModelKeyRouteFor("default", modelName))
					})
				}
			})
		})
	}
}
