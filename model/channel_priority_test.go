package model

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestChannelPriorityPlan(t *testing.T) {
	for _, tc := range []struct {
		name       string
		values     []int64
		id, target int
		position   string
		want       map[int]int64
	}{
		{"midpoint", []int64{100, 80, 0}, 3, 2, "before", map[int]int64{3: 90}},
		{"top preserves peers", []int64{0, 0, 0}, 3, 1, "before", map[int]int64{3: 10}},
		{"bottom", []int64{0, 0, 0}, 1, 3, "after", map[int]int64{1: -10}},
		{"same tier", []int64{100, 80, 0}, 3, 2, "same", map[int]int64{3: 80}},
		{"same slot", []int64{100, 80, 0}, 2, 1, "after", map[int]int64{}},
		{"same tier no op", []int64{0, 0}, 1, 2, "same", map[int]int64{}},
		{"shift smaller upper tier", []int64{100, 99, 99, 0}, 4, 2, "before", map[int]int64{1: 101, 4: 100}},
		{"shift smaller lower tier", []int64{100, 100, 99, 0}, 4, 3, "before", map[int]int64{3: 98, 4: 99}},
		{"shift complete adjacent tiers", []int64{102, 101, 100, 99, 0}, 5, 3, "after", map[int]int64{4: 98, 5: 99}},
		{"upper safe bound", []int64{maxSortablePriority, 0}, 2, 1, "before", map[int]int64{1: maxSortablePriority - 1, 2: maxSortablePriority}},
		{"lower safe bound", []int64{-maxSortablePriority, 0}, 2, 1, "after", map[int]int64{1: -maxSortablePriority + 1, 2: -maxSortablePriority}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]ChannelPriority, len(tc.values))
			for i, value := range tc.values {
				items[i] = ChannelPriority{ID: i + 1, Priority: &value}
			}
			changes, err := planChannelPriorityMove(items, ChannelPriorityMove{ID: tc.id, TargetID: tc.target, Position: tc.position})
			require.NoError(t, err)
			got := map[int]int64{}
			for _, change := range changes {
				require.NotNil(t, change.Priority)
				got[change.ID] = *change.Priority
			}
			assert.Equal(t, tc.want, got)
		})
	}
	_, err := planChannelPriorityMove([]ChannelPriority{{ID: 1}, {ID: 2}}, ChannelPriorityMove{ID: 1, TargetID: 2, Position: "invalid"})
	assert.ErrorIs(t, err, ErrChannelPriorityInvalid)
}

func int64Value(value int64) *int64 { return &value }

// TestModelChannelPriorityRouting covers the routing resolution rule in memory
// mode: group override, then all-groups override, then channel priority, with
// unchanged tiers, weights, retries and untried exclusions.
func TestModelChannelPriorityRouting(t *testing.T) {
	useScheduledChannelDatabase(t)
	// The shared fixture migrates only the ordinary routing tables.
	require.NoError(t, DB.AutoMigrate(&ModelChannelPriority{}, &ModelKeyRoute{}))
	t.Cleanup(func() { _ = DB.Migrator().DropTable(&ModelKeyRoute{}, &ModelChannelPriority{}) })
	common.MemoryCacheEnabled = true

	weight := uint(1)
	makeChannel := func(name, group, models string, priority int64) *Channel {
		channel := &Channel{
			Type: 1, Status: common.ChannelStatusEnabled, Name: name, Key: "sk-" + name,
			Models: models, Group: group, Priority: int64Value(priority), Weight: &weight,
		}
		require.NoError(t, channel.Insert())
		return channel
	}
	// Distinct channel priorities keep the no-override case deterministic.
	channelA := makeChannel("priority-a", "g1,g2", "model-one,model-two", 100)
	channelB := makeChannel("priority-b", "g1,g2", "model-one,model-two", 50)
	// Mirror the channel priorities that Insert writes into the routing rows too,
	// so the abilities and the channel snapshot always agree.
	require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ?", channelA.Id).Update("priority", 100).Error)
	require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ?", channelB.Id).Update("priority", 50).Error)
	for _, override := range []ModelChannelPriority{
		{ScopeKey: modelChannelPriorityScopeKey("model-two", ""), Model: "model-two", GroupName: "", ChannelId: channelA.Id, Priority: 200},
		{ScopeKey: modelChannelPriorityScopeKey("model-two", "g2"), Model: "model-two", GroupName: "g2", ChannelId: channelB.Id, Priority: 300},
	} {
		require.NoError(t, DB.Create(&override).Error)
	}
	InitChannelCache()

	for _, tc := range []struct {
		name  string
		group string
		model string
		want  int
	}{
		{"exact model group override", "g2", "model-two", channelB.Id},
		{"all groups override in another group", "g1", "model-two", channelA.Id},
		{"no override keeps channel priority", "g1", "model-one", channelA.Id},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, err := GetRandomSatisfiedChannel(tc.group, tc.model, 0, nil)
			require.NoError(t, err)
			require.NotNil(t, selected)
			assert.Equal(t, tc.want, selected.Id)
		})
	}

	t.Run("retry tiers walk effective priorities", func(t *testing.T) {
		first, err := GetRandomSatisfiedChannel("g2", "model-two", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, first)
		assert.Equal(t, channelB.Id, first.Id)
		second, err := GetRandomSatisfiedChannel("g2", "model-two", 1, nil)
		require.NoError(t, err)
		require.NotNil(t, second)
		assert.Equal(t, channelA.Id, second.Id, "the retry reaches the remaining effective tier")
		third, err := GetRandomSatisfiedChannel("g2", "model-two", 2, nil)
		require.NoError(t, err)
		require.NotNil(t, third)
		assert.Equal(t, channelA.Id, third.Id, "a retry past the last tier stays on the lowest effective tier")
		clamped, err := GetRandomSatisfiedChannel("g2", "model-two", 9, nil)
		require.NoError(t, err)
		require.NotNil(t, clamped)
		assert.Equal(t, channelA.Id, clamped.Id, "a large retry index clamps to the same tier")

		untried, err := GetUntriedSatisfiedChannel("g2", "model-two", []int{channelB.Id}, nil)
		require.NoError(t, err)
		require.NotNil(t, untried)
		assert.Equal(t, channelA.Id, untried.Id, "the highest remaining effective tier wins")
		untried, err = GetUntriedSatisfiedChannel("g1", "model-two", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, untried)
		assert.Equal(t, channelA.Id, untried.Id)
		untried, err = GetUntriedSatisfiedChannel("g2", "model-two", []int{channelA.Id, channelB.Id}, nil)
		require.NoError(t, err)
		assert.Nil(t, untried, "tried channels stay excluded")
		firstTier, err := GetRandomSatisfiedChannel("g2", "model-two", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, firstTier)
		assert.Equal(t, channelB.Id, firstTier.Id, "excluding tried channels does not change the first tier")
	})

	t.Run("normalized name fallback uses the routed key", func(t *testing.T) {
		alias := *channelA
		alias.Id = 0
		alias.ChannelInfo = ChannelInfo{}
		alias.Name = "priority-alias"
		alias.Key = "sk-priority-alias"
		alias.Models = "deepseek-v4.1-flash"
		alias.Priority = int64Value(50)
		require.NoError(t, alias.Insert())
		plain := *channelB
		plain.Id = 0
		plain.ChannelInfo = ChannelInfo{}
		plain.Name = "priority-plain"
		plain.Key = "sk-priority-plain"
		plain.Models = "deepseek-v4.1-flash"
		plain.Priority = int64Value(100)
		require.NoError(t, plain.Insert())
		for _, override := range []ModelChannelPriority{
			{ScopeKey: modelChannelPriorityScopeKey("deepseek-v4.1-flash", ""), Model: "deepseek-v4.1-flash", GroupName: "", ChannelId: plain.Id, Priority: 70},
			{ScopeKey: modelChannelPriorityScopeKey("deepseek-v4.1-flash", "g1"), Model: "deepseek-v4.1-flash", GroupName: "g1", ChannelId: alias.Id, Priority: 80},
		} {
			require.NoError(t, DB.Create(&override).Error)
		}
		InitChannelCache()
		selected, err := GetRandomSatisfiedChannel("g1", "deepseek-v4.1-flash", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, selected)
		assert.Equal(t, alias.Id, selected.Id, "the exact name keeps using its own scope")
		selected, err = GetRandomSatisfiedChannel("g1", "deepseek-v4.1-flash@effort:max", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, selected)
		assert.Equal(t, alias.Id, selected.Id, "the fallback name applies the routed model's group override")
		selected, err = GetRandomSatisfiedChannel("g2", "deepseek-v4.1-flash@effort:max", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, selected)
		assert.Equal(t, plain.Id, selected.Id, "the fallback name applies the routed model's all-groups override")
	})

	t.Run("missing override storage keeps ordinary channels", func(t *testing.T) {
		require.NoError(t, DB.Migrator().DropTable(&ModelChannelPriority{}))
		channelSyncLock.Lock()
		modelChannelPriorityIndex = map[string]map[string]map[int]int64{
			"model-two": {"": {channelA.Id: 5}},
		}
		channelSyncLock.Unlock()
		InitChannelCache()
		channelSyncLock.RLock()
		_, published := group2model2channels["g1"]["model-two"]
		previous, previousExists := modelChannelPriorityIndex["model-two"][""][channelA.Id]
		channelSyncLock.RUnlock()
		assert.True(t, published, "a failed override load still publishes channels")
		assert.True(t, previousExists, "a failed override load keeps the previous index")
		assert.Equal(t, int64(5), previous)
		selected, err := GetRandomSatisfiedChannel("g1", "model-one", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, selected)
		assert.Equal(t, channelA.Id, selected.Id)
		assert.Equal(t, int64(100), selected.GetPriority(), "the ordinary channel priority is untouched")

		channelSyncLock.Lock()
		modelChannelPriorityIndex = nil
		channelSyncLock.Unlock()
		InitChannelCache()
		channelSyncLock.RLock()
		empty := modelChannelPriorityIndex
		_, published = group2model2channels["g1"]["model-two"]
		_, routedDuplicate := modelChannelPriorityIndex["model-two@effort:max"]
		channelSyncLock.RUnlock()
		assert.False(t, routedDuplicate, "the normalized fallback looks up the offered model name only")
		assert.NotNil(t, empty, "the first failed load publishes an empty index")
		assert.Empty(t, empty)
		assert.True(t, published)
		selected, err = GetRandomSatisfiedChannel("g1", "model-two", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, selected)
		assert.Equal(t, channelA.Id, selected.Id, "without override rows routing falls back to channel priority")
	})

	t.Run("memory index keeps case variants apart", func(t *testing.T) {
		// The routing index is an exact Go-string map: the same channel may hold a
		// different priority for spellings that differ only in case.
		channelSyncLock.Lock()
		modelChannelPriorityIndex = map[string]map[string]map[int]int64{
			"model-two": {"g1": {channelA.Id: 900}},
			"Model-Two": {"g1": {channelA.Id: 100}},
		}
		channelSyncLock.Unlock()
		defer func() {
			channelSyncLock.Lock()
			modelChannelPriorityIndex = nil
			channelSyncLock.Unlock()
		}()
		channelSyncLock.RLock()
		assert.Equal(t, int64(900), effectiveChannelPriorityLocked("g1", "model-two", channelA))
		assert.Equal(t, int64(100), effectiveChannelPriorityLocked("g1", "Model-Two", channelA))
		assert.Equal(t, int64(100), effectiveChannelPriorityLocked("g1", "model-one", channelA), "an unlisted model keeps channel priority")
		assert.Equal(t, int64(100), effectiveChannelPriorityLocked("g2", "model-two", channelA), "a listed group only applies to itself")
		channelSyncLock.RUnlock()
	})
}
func TestChannelPriorityDatabaseMatrix(t *testing.T) {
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
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "priority_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			previousDB, previousType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			initCol()
			t.Cleanup(func() {
				require.NoError(t, db.Migrator().DropTable(&Ability{}, &Channel{}))
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				initCol()
				require.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("database version: %s", version)
			high, low, zero := int64(100), int64(99), int64(0)
			w1, w2, w3, w4 := uint(11), uint(22), uint(33), uint(44)
			channels := []Channel{
				{Name: "high", Priority: &high, Weight: &w1, Key: "preserved", Status: 1},
				{Name: "low", Priority: &low, Weight: &w2, Status: 1},
				{Name: "peer", Priority: &low, Weight: &w3, Status: 1},
				{Name: "moving", Priority: &zero, Weight: &w4, Status: 1},
			}
			require.NoError(t, db.Create(&channels).Error)
			for _, channel := range channels {
				for _, group := range []string{"default", "second"} {
					require.NoError(t, db.Create(&Ability{Group: group, Model: "test", ChannelId: channel.Id, Priority: channel.Priority, Weight: uint(*channel.Weight), Enabled: true}).Error)
				}
			}
			// Exercise the live routing snapshot, not only persisted ability rows.
			channelSyncLock.Lock()
			previousChannels, previousRoutes, previousConfigs := channelsIDM, group2model2channels, channel2advancedCustomConfig
			previousCacheEnabled := common.MemoryCacheEnabled
			common.MemoryCacheEnabled = true
			channelsIDM, group2model2channels, channel2advancedCustomConfig = nil, nil, nil
			for i := range channels {
				publishChannelLocked(&channels[i])
			}
			channelSyncLock.Unlock()
			t.Cleanup(func() {
				channelSyncLock.Lock()
				channelsIDM, group2model2channels, channel2advancedCustomConfig = previousChannels, previousRoutes, previousConfigs
				common.MemoryCacheEnabled = previousCacheEnabled
				channelSyncLock.Unlock()
			})
			initial, err := GetChannelPriorityOrder()
			require.NoError(t, err)
			move := ChannelPriorityMove{Revision: initial.Revision, ID: channels[3].Id, TargetID: channels[1].Id, Position: "before", Preview: true}
			preview, err := ReorderChannelPriority(move)
			require.NoError(t, err)
			require.Len(t, preview.Changes, 2)
			unchanged, err := GetChannelPriorityOrder()
			require.NoError(t, err)
			assert.Equal(t, initial, unchanged, "preview does not persist")
			move.Preview = false
			applied, err := ReorderChannelPriority(move)
			require.NoError(t, err)
			assert.Equal(t, preview, applied)
			for _, change := range applied.Changes {
				cached, cacheErr := CacheGetChannel(change.ID)
				require.NoError(t, cacheErr)
				require.NotNil(t, change.Priority)
				assert.Equal(t, *change.Priority, cached.GetPriority(), "routing sees the committed priority before return")
				var abilities []Ability
				require.NoError(t, db.Where("channel_id = ?", change.ID).Find(&abilities).Error)
				require.Len(t, abilities, 2)
				for _, ability := range abilities {
					assert.Equal(t, change.Priority, ability.Priority)
					assert.True(t, ability.Enabled)
				}
			}
			var saved Channel
			require.NoError(t, db.First(&saved, channels[0].Id).Error)
			assert.Equal(t, "preserved", saved.Key)
			assert.Equal(t, channels[0].Weight, saved.Weight)
			_, err = ReorderChannelPriority(move)
			assert.ErrorIs(t, err, ErrChannelPriorityConflict)
			undo := ChannelPriorityMove{Revision: applied.Revision}
			for _, change := range applied.Changes {
				undo.Restore = append(undo.Restore, ChannelPriorityChange{ID: change.ID, Previous: change.Priority, Priority: change.Previous})
			}
			restored, err := ReorderChannelPriority(undo)
			require.NoError(t, err)
			assert.Equal(t, initial.Items, restored.Items)
			assert.Equal(t, initial.Revision, restored.Revision)
			if dialect != "sqlite" {
				sqlDB.SetMaxOpenConns(2)
			}
			start := make(chan struct{})
			errorsCh := make(chan error, 2)
			var workers sync.WaitGroup
			for range 2 {
				workers.Go(func() { <-start; _, moveErr := ReorderChannelPriority(move); errorsCh <- moveErr })
			}
			close(start)
			workers.Wait()
			close(errorsCh)
			succeeded, conflicted := 0, 0
			for moveErr := range errorsCh {
				if moveErr == nil {
					succeeded++
				} else {
					require.ErrorIs(t, moveErr, ErrChannelPriorityConflict)
					conflicted++
				}
			}
			assert.Equal(t, 1, succeeded)
			assert.Equal(t, 1, conflicted)
			committed, err := GetChannelPriorityOrder()
			require.NoError(t, err)
			for _, item := range committed.Items {
				cached, cacheErr := CacheGetChannel(item.ID)
				require.NoError(t, cacheErr)
				assert.Equal(t, item.value(), cached.GetPriority(), "concurrent reorder cannot leave an older routing priority")
			}
			_, err = ReorderChannelPriority(undo)
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			// An ability write failure must roll back every channel change too.
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("priority_test_failure", func(tx *gorm.DB) {
				if tx.Statement.Table == "priority_test_abilities" {
					tx.AddError(errors.New("forced routing write failure"))
				}
			}))
			_, err = ReorderChannelPriority(move)
			require.ErrorContains(t, err, "forced routing write failure")
			require.NoError(t, db.Callback().Update().Remove("priority_test_failure"))
			unchanged, err = GetChannelPriorityOrder()
			require.NoError(t, err)
			assert.Equal(t, initial, unchanged)
			// Null priority is an effective zero and undo must restore the null itself.
			require.NoError(t, db.Model(&Channel{}).Where("id = ?", channels[3].Id).Update("priority", nil).Error)
			nullable, err := GetChannelPriorityOrder()
			require.NoError(t, err)
			var sorted []ChannelPriority
			require.NoError(t, NewChannelSortOptions("priority", "asc", false).Apply(db.Model(&Channel{}).Select("id", "priority")).Find(&sorted).Error)
			assert.Equal(t, []int{channels[3].Id, channels[2].Id, channels[1].Id, channels[0].Id}, []int{sorted[0].ID, sorted[1].ID, sorted[2].ID, sorted[3].ID})
			move.Revision = nullable.Revision
			applied, err = ReorderChannelPriority(move)
			require.NoError(t, err)
			undo = ChannelPriorityMove{Revision: applied.Revision}
			for _, change := range applied.Changes {
				undo.Restore = append(undo.Restore, ChannelPriorityChange{ID: change.ID, Previous: change.Priority, Priority: change.Previous})
			}
			restored, err = ReorderChannelPriority(undo)
			require.NoError(t, err)
			assert.Equal(t, nullable.Items, restored.Items)
		})
	}
}

func TestModelChannelPriorityDatabaseMatrix(t *testing.T) {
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
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "model_priority_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			previousDB, previousType, previousMemory := DB, common.MainDatabaseType(), common.MemoryCacheEnabled
			previousGroups := ratio_setting.GroupRatio2JSONString()
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"old-group":1,"new-group":1,"visible-group":1,"hidden-group":1,"legacy-group":1}`))
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			common.MemoryCacheEnabled = false
			initCol()
			t.Cleanup(func() {
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
				require.NoError(t, db.Migrator().DropTable(&ChannelModelFingerprint{}, &ModelKeyRoute{}, &ModelChannelPriority{}, &Ability{}, &Channel{}, &Option{}, &Model{}))
				channelSyncLock.Lock()
				modelChannelPriorityIndex = nil
				channelSyncLock.Unlock()
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				common.MemoryCacheEnabled = previousMemory
				initCol()
				require.NoError(t, sqlDB.Close())
			})
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("database version: %s", version)

			// The snapshot table has a fixed name outside the fixture prefix.
			require.NoError(t, db.Migrator().DropTable(&ChannelModelFingerprint{}))
			tables := []any{&Channel{}, &Ability{}, &ModelChannelPriority{}, &ModelKeyRoute{}, &Option{}, &Model{}, &ChannelModelFingerprint{}}
			// Startup runs the additive migration on every boot; both passes must succeed.
			require.NoError(t, db.AutoMigrate(tables...))
			require.NoError(t, db.AutoMigrate(tables...))
			assert.True(t, db.Migrator().HasTable("model_priority_test_model_channel_priorities"))

			addCandidates := func(modelName, group string, priorities ...int64) []Channel {
				t.Helper()
				channels := make([]Channel, 0, len(priorities))
				for i, priority := range priorities {
					weight := uint(i + 1)
					channel := Channel{
						Type: 1, Status: common.ChannelStatusEnabled, Name: fmt.Sprintf("%s-%d", modelName, i+1),
						Key: fmt.Sprintf("sk-%s-%d", modelName, i+1), Models: modelName, Group: group,
						Priority: int64Value(priority), Weight: &weight,
					}
					require.NoError(t, channel.Insert())
					channels = append(channels, channel)
				}
				return channels
			}
			storedRows := func(modelName, group string) []ModelChannelPriority {
				t.Helper()
				var rows []ModelChannelPriority
				require.NoError(t, DB.Where("scope_key = ?", modelChannelPriorityScopeKey(modelName, group)).Find(&rows).Error)
				return rows
			}
			priorityOf := func(order ModelChannelPriorityOrder, id int) ModelChannelPriorityItem {
				t.Helper()
				for _, item := range order.Items {
					if item.ID == id {
						return item
					}
				}
				t.Fatalf("channel %d is not in the order", id)
				return ModelChannelPriorityItem{}
			}

			t.Run("materialize and later added candidate", func(t *testing.T) {
				channels := addCandidates("materialize-model", "default", 100, 90, 80)
				initial, err := GetModelChannelPriorityOrder("materialize-model", "default")
				require.NoError(t, err)
				require.Len(t, initial.Items, 3)
				for _, item := range initial.Items {
					assert.Nil(t, item.GroupPriority)
					assert.Nil(t, item.AllGroupsPriority)
					assert.Equal(t, "channel", item.Source)
				}
				move := ModelChannelPriorityMove{
					Model: "materialize-model", Group: "default", Revision: initial.Revision,
					ID: channels[2].Id, TargetID: channels[0].Id, Position: "before", Preview: true,
				}
				preview, err := ReorderModelChannelPriority(move)
				require.NoError(t, err)
				assert.Len(t, preview.Changes, 3, "a preview reports every materialized row")
				assert.Empty(t, storedRows("materialize-model", "default"), "a preview writes nothing")
				move.Preview = false
				applied, err := ReorderModelChannelPriority(move)
				require.NoError(t, err)
				assert.Equal(t, preview.Items, applied.Items)
				rows := storedRows("materialize-model", "default")
				require.Len(t, rows, 3, "every candidate gets an explicit value")
				for _, row := range rows {
					assert.Equal(t, "materialize-model", row.Model)
					assert.Equal(t, "default", row.GroupName)
					assert.Equal(t, modelChannelPriorityScopeKey(row.Model, row.GroupName), row.ScopeKey)
				}
				for _, item := range applied.Items {
					require.NotNil(t, item.GroupPriority, "materialized rows freeze the scope")
					assert.Equal(t, "group", item.Source)
				}
				// A channel added afterwards has no row and follows its channel priority.
				late := addCandidates("materialize-model", "default", 500)[0]
				afterAdd, err := GetModelChannelPriorityOrder("materialize-model", "default")
				require.NoError(t, err)
				lateItem := priorityOf(afterAdd, late.Id)
				assert.Nil(t, lateItem.GroupPriority)
				assert.Equal(t, int64(500), lateItem.ChannelPriority)
				assert.Equal(t, int64(500), lateItem.EffectivePriority)
				assert.Equal(t, "channel", lateItem.Source)
				assert.NotEqual(t, applied.Revision, afterAdd.Revision, "candidate channel priority is part of the revision")
				rematerialize := ModelChannelPriorityMove{
					Model: "materialize-model", Group: "default", Revision: afterAdd.Revision,
					ID: late.Id, TargetID: applied.Items[0].ID, Position: "after",
				}
				final, err := ReorderModelChannelPriority(rematerialize)
				require.NoError(t, err)
				assert.Len(t, storedRows("materialize-model", "default"), 4)
				require.NotNil(t, priorityOf(final, late.Id).GroupPriority, "the next scope edit freezes the new candidate too")
			})

			t.Run("stale revision conflict and nil to value restore", func(t *testing.T) {
				channels := addCandidates("restore-model", "default", 100, 90)
				initial, err := GetModelChannelPriorityOrder("restore-model", "default")
				require.NoError(t, err)
				move := ModelChannelPriorityMove{
					Model: "restore-model", Group: "default", Revision: initial.Revision,
					ID: channels[1].Id, TargetID: channels[0].Id, Position: "before",
				}
				applied, err := ReorderModelChannelPriority(move)
				require.NoError(t, err)
				assert.Equal(t, channels[1].Id, applied.Items[0].ID)
				for _, change := range applied.Changes {
					assert.Nil(t, change.Previous, "the first edit materializes from no override")
					require.NotNil(t, change.Priority)
				}
				_, err = ReorderModelChannelPriority(move)
				assert.ErrorIs(t, err, ErrModelPriorityConflict, "a stale revision conflicts")
				unchanged, err := GetModelChannelPriorityOrder("restore-model", "default")
				require.NoError(t, err)
				assert.Equal(t, applied.Items, unchanged.Items, "a conflict writes nothing")
				assert.Equal(t, applied.Revision, unchanged.Revision)
				// Materialization writes rows whose effective priority stayed the same;
				// undo still has to report and remove them.
				steady := 0
				for _, item := range applied.Items {
					if item.GroupPriority != nil && *item.GroupPriority == item.ChannelPriority {
						steady++
					}
				}
				assert.Greater(t, steady, 0, "a materialized row keeps its effective priority")
				undo := ModelChannelPriorityMove{Model: "restore-model", Group: "default", Revision: applied.Revision}
				for _, change := range applied.Changes {
					undo.Restore = append(undo.Restore, ModelChannelPriorityChange{ID: change.ID, Previous: change.Priority, Priority: change.Previous})
				}
				restored, err := ReorderModelChannelPriority(undo)
				require.NoError(t, err)
				assert.Len(t, restored.Changes, len(applied.Changes))
				for _, change := range restored.Changes {
					assert.Nil(t, change.Priority)
					assert.NotNil(t, change.Previous, "undo reports the stored value it removes, including unchanged effective values")
				}
				assert.Empty(t, storedRows("restore-model", "default"), "restore deletes nil overrides instead of rematerializing")
				assert.Equal(t, initial.Revision, restored.Revision)
				assert.Equal(t, initial.Items, restored.Items)
				// Testing the restore path defensively: a restore that names a channel
				// outside the scope is rejected instead of inserting a row.
				_, err = ReorderModelChannelPriority(ModelChannelPriorityMove{
					Model: "restore-model", Group: "default", Revision: initial.Revision,
					Restore: []ModelChannelPriorityChange{{ID: channels[0].Id + 1000, Priority: int64Value(1)}},
				})
				assert.ErrorIs(t, err, ErrModelPriorityInvalid)
			})

			t.Run("reset scope isolation", func(t *testing.T) {
				channels := addCandidates("reset-model", "default,second", 100, 90)
				allGroups := ModelChannelPriority{ScopeKey: modelChannelPriorityScopeKey("reset-model", ""), Model: "reset-model", GroupName: "", ChannelId: channels[0].Id, Priority: 300}
				groupScope := ModelChannelPriority{ScopeKey: modelChannelPriorityScopeKey("reset-model", "default"), Model: "reset-model", GroupName: "default", ChannelId: channels[1].Id, Priority: 400}
				require.NoError(t, DB.Create(&[]ModelChannelPriority{allGroups, groupScope}).Error)
				groupOrder, err := GetModelChannelPriorityOrder("reset-model", "default")
				require.NoError(t, err)
				allOrder, err := GetModelChannelPriorityOrder("reset-model", "")
				require.NoError(t, err)
				assert.Equal(t, channels[1].Id, groupOrder.Items[0].ID, "the group override wins")
				assert.Equal(t, channels[0].Id, allOrder.Items[0].ID, "the all-groups scope ignores group rows")
				reset, err := ResetModelChannelPriority("reset-model", "default", groupOrder.Revision)
				require.NoError(t, err)
				assert.Empty(t, storedRows("reset-model", "default"))
				assert.Len(t, storedRows("reset-model", ""), 1, "the empty-group scope keeps its row")
				assert.Equal(t, channels[0].Id, reset.Items[0].ID, "the group falls back to the all-groups override")
				second, err := GetModelChannelPriorityOrder("reset-model", "second")
				require.NoError(t, err)
				assert.Equal(t, channels[0].Id, second.Items[0].ID, "an untouched group is unaffected")
				_, err = ResetModelChannelPriority("reset-model", "default", groupOrder.Revision)
				assert.ErrorIs(t, err, ErrModelPriorityConflict, "a stale reset conflicts")
				unchanged, err := GetModelChannelPriorityOrder("reset-model", "")
				require.NoError(t, err)
				assert.Equal(t, allOrder, unchanged, "the stale reset wrote nothing")
				resetAll, err := ResetModelChannelPriority("reset-model", "", unchanged.Revision)
				require.NoError(t, err)
				assert.Empty(t, storedRows("reset-model", ""))
				assert.Len(t, resetAll.Items, 2)
			})

			t.Run("scope keys and case variants", func(t *testing.T) {
				seen := make(map[string][2]string)
				for _, pair := range [][2]string{
					{"model-a", "bc"}, {"model-ab", "c"}, {"model", "a-bc"},
					{"model-a", "bc "}, {"model-a", "BC"}, {"", "model-a-bc"}, {"model-a", ""},
				} {
					key := modelChannelPriorityScopeKey(pair[0], pair[1])
					assert.Len(t, key, 64)
					if previous, ok := seen[key]; ok {
						t.Fatalf("scopes %q and %q collide", previous, pair)
					}
					seen[key] = pair
				}

				// The override table keeps exact spellings distinct on every engine.
				// Only model spellings are populated with abilities; a group spelling
				// that differs only in case cannot exist in a case-insensitive
				// abilities composite key, so group variants are exercised as
				// persisted-only scopes above.
				lower := addCandidates("case-model", "default", 100)
				upper := addCandidates("Case-Model", "default", 100)
				require.NoError(t, DB.Create(&[]ModelChannelPriority{
					{ScopeKey: modelChannelPriorityScopeKey("case-model", "default"), Model: "case-model", GroupName: "default", ChannelId: lower[0].Id, Priority: 210},
					{ScopeKey: modelChannelPriorityScopeKey("Case-Model", "default"), Model: "Case-Model", GroupName: "default", ChannelId: upper[0].Id, Priority: 220},
					{ScopeKey: modelChannelPriorityScopeKey("case-model", "Default"), Model: "case-model", GroupName: "Default", ChannelId: lower[0].Id, Priority: 230},
				}).Error)
				lowerOrder, err := GetModelChannelPriorityOrder("case-model", "default")
				require.NoError(t, err)
				require.Len(t, lowerOrder.Items, 1)
				assert.Equal(t, lower[0].Id, lowerOrder.Items[0].ID)
				assert.Equal(t, int64(210), lowerOrder.Items[0].EffectivePriority)
				upperOrder, err := GetModelChannelPriorityOrder("Case-Model", "default")
				require.NoError(t, err)
				require.Len(t, upperOrder.Items, 1)
				assert.Equal(t, upper[0].Id, upperOrder.Items[0].ID)
				assert.Equal(t, int64(220), upperOrder.Items[0].EffectivePriority)
				caseGroup, err := GetModelChannelPriorityOrder("case-model", "Default")
				require.NoError(t, err)
				assert.Empty(t, caseGroup.Items, "a group spelling with no abilities is only a persisted scope")
				assert.NotEmpty(t, caseGroup.Revision)
				assert.Len(t, storedRows("case-model", "default"), 1)
				assert.Len(t, storedRows("Case-Model", "default"), 1)
				assert.Len(t, storedRows("case-model", "Default"), 1)
				_, err = ResetModelChannelPriority("case-model", "Default", caseGroup.Revision)
				require.NoError(t, err)
				assert.Empty(t, storedRows("case-model", "Default"))
				assert.Len(t, storedRows("case-model", "default"), 1, "case-distinct scopes reset independently")
				assert.Len(t, storedRows("Case-Model", "default"), 1)
				_, err = ResetModelChannelPriority("case-model", "default", lowerOrder.Revision)
				require.NoError(t, err)
				assert.Empty(t, storedRows("case-model", "default"))
				assert.Len(t, storedRows("Case-Model", "default"), 1, "the other model keeps its own scope")
			})

			t.Run("recognized scope whose abilities disappeared", func(t *testing.T) {
				channels := addCandidates("stale-model", "old-group,new-group", 100, 90)
				vendor := Model{ModelName: "stale-model", VendorID: 31}
				require.NoError(t, DB.Create(&vendor).Error)
				defer func() { assert.NoError(t, DB.Unscoped().Delete(&vendor).Error) }()
				vendorID := vendor.VendorID
				require.NoError(t, DB.Create(&[]ModelChannelPriority{
					{ScopeKey: modelChannelPriorityScopeKey("stale-model", "old-group"), Model: "stale-model", GroupName: "old-group", ChannelId: channels[0].Id, Priority: 210},
					{ScopeKey: modelChannelPriorityScopeKey("stale-model", "old-group"), Model: "stale-model", GroupName: "old-group", ChannelId: channels[1].Id, Priority: 205},
				}).Error)
				before, err := GetModelChannelPriorityOrder("stale-model", "old-group")
				require.NoError(t, err)
				require.Len(t, before.Items, 2)

				// The model still exists, but its last ability in old-group is gone.
				require.NoError(t, DB.Where("model = ? AND "+commonGroupCol+" = ?", "stale-model", "old-group").Delete(&Ability{}).Error)
				after, err := GetModelChannelPriorityOrder("stale-model", "old-group")
				require.NoError(t, err, "a persisted scope stays addressable after its candidates disappear")
				assert.Empty(t, after.Items)
				assert.NotEmpty(t, after.Revision)
				assert.NotEqual(t, before.Revision, after.Revision)
				assert.Len(t, storedRows("stale-model", "old-group"), 2, "reading keeps the stale rows for reset")

				catalog, err := GetModelChannelPriorityModels()
				require.NoError(t, err)
				listed := false
				for _, entry := range catalog {
					if entry.Model != "stale-model" {
						continue
					}
					listed = true
					assert.Equal(t, []string{"new-group"}, entry.Groups, "the catalog stays abilities-derived")
					assert.Contains(t, entry.OverrideScopes, "old-group", "the stale scope stays in the group picker")
					assert.Equal(t, vendorID, entry.VendorID, "the catalog carries the model's supplier for the routing filter")
				}
				assert.True(t, listed, "a model with remaining abilities stays listed")

				_, err = ResetModelChannelPriority("stale-model", "old-group", before.Revision)
				assert.ErrorIs(t, err, ErrModelPriorityConflict, "the previous revision is stale")
				assert.Len(t, storedRows("stale-model", "old-group"), 2, "a stale reset writes nothing")
				_, err = ReorderModelChannelPriority(ModelChannelPriorityMove{
					Model: "stale-model", Group: "old-group", Revision: after.Revision,
					ID: channels[0].Id, TargetID: channels[1].Id, Position: "before",
				})
				assert.ErrorIs(t, err, ErrModelPriorityInvalid, "reorder needs current candidates")
				assert.Len(t, storedRows("stale-model", "old-group"), 2)

				reset, err := ResetModelChannelPriority("stale-model", "old-group", after.Revision)
				require.NoError(t, err)
				assert.Empty(t, reset.Items)
				assert.Empty(t, storedRows("stale-model", "old-group"), "a fresh reset clears exactly that scope")
				remaining, err := GetModelChannelPriorityOrder("stale-model", "new-group")
				require.NoError(t, err)
				assert.Len(t, remaining.Items, 2, "the other group keeps routing")

				_, err = GetModelChannelPriorityOrder("stale-model", "never-group")
				assert.ErrorIs(t, err, ErrModelPriorityInvalid, "an arbitrary unknown group is rejected")
				var count int64
				require.NoError(t, DB.Model(&ModelChannelPriority{}).Count(&count).Error)
				_, err = ResetModelChannelPriority("stale-model", "never-group", after.Revision)
				assert.ErrorIs(t, err, ErrModelPriorityInvalid)
				var countAfter int64
				require.NoError(t, DB.Model(&ModelChannelPriority{}).Count(&countAfter).Error)
				assert.Equal(t, count, countAfter, "rejecting an unknown scope writes nothing")
			})

			t.Run("routing catalog hides deleted groups without changing saved scopes", func(t *testing.T) {
				previousGroups := ratio_setting.GroupRatio2JSONString()
				t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups)) })
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":0,"":1,"auto":1}`))
				channels := addCandidates("configured-group-model", "default,vip,deleted,VIP,auto", 100, 90)
				scopes := []ModelChannelPriority{
					{ScopeKey: modelChannelPriorityScopeKey("configured-group-model", ""), Model: "configured-group-model", ChannelId: channels[0].Id, Priority: 200},
					{ScopeKey: modelChannelPriorityScopeKey("configured-group-model", "vip"), Model: "configured-group-model", GroupName: "vip", ChannelId: channels[1].Id, Priority: 300},
					{ScopeKey: modelChannelPriorityScopeKey("configured-group-model", "deleted"), Model: "configured-group-model", GroupName: "deleted", ChannelId: channels[1].Id, Priority: 400},
				}
				require.NoError(t, db.Create(&scopes).Error)
				before, err := GetModelChannelPriorityOrder("configured-group-model", "deleted")
				require.NoError(t, err)
				var originalAbilities []Ability
				require.NoError(t, db.Where("model = ?", "configured-group-model").Order("channel_id, model, "+commonGroupCol).Find(&originalAbilities).Error)

				for _, tc := range []struct {
					name, configured string
					groups, scopes   []string
				}{
					{"zero-price group remains configured", `{"default":1,"vip":0,"":1,"auto":1}`, []string{"default", "vip"}, []string{"", "vip"}},
					{"deletion takes effect on next read", `{"default":1}`, []string{"default"}, []string{""}},
					{"empty settings expose no concrete groups", `{}`, []string{}, []string{""}},
					{"restored group becomes visible again", `{"default":1,"vip":0,"deleted":1}`, []string{"default", "deleted", "vip"}, []string{"", "deleted", "vip"}},
				} {
					t.Run(tc.name, func(t *testing.T) {
						require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(tc.configured))
						catalog, err := GetModelChannelPriorityModels()
						require.NoError(t, err)
						var found *ModelChannelPriorityModel
						for i := range catalog {
							if catalog[i].Model == "configured-group-model" {
								found = &catalog[i]
								break
							}
						}
						require.NotNil(t, found)
						assert.Equal(t, tc.groups, found.Groups)
						assert.Equal(t, tc.scopes, found.OverrideScopes)
						assert.Equal(t, 2, found.ChannelCount, "group projection does not change model/channel identity")
					})
				}

				after, err := GetModelChannelPriorityOrder("configured-group-model", "deleted")
				require.NoError(t, err)
				assert.Equal(t, before, after, "saved scopes remain addressable and unchanged")
				var afterAbilities []Ability
				require.NoError(t, db.Where("model = ?", "configured-group-model").Order("channel_id, model, "+commonGroupCol).Find(&afterAbilities).Error)
				assert.Equal(t, originalAbilities, afterAbilities, "catalog reads never change forwarding abilities")
				for _, scope := range scopes {
					assert.Equal(t, []ModelChannelPriority{scope}, storedRows(scope.Model, scope.GroupName))
				}
			})

			t.Run("supplier metadata uses exact prefix suffix and contains precedence", func(t *testing.T) {
				for _, name := range []string{
					"supplier-prefix-exact", "supplier-prefix-tail", "supplier-prefix-only",
					"supplier-middle-tail", "supplier-middle-only", "supplier-unassigned",
				} {
					addCandidates(name, "default", 100)
				}
				metadata := []Model{
					{ModelName: "supplier-prefix-", NameRule: NameRulePrefix, VendorID: 11},
					{ModelName: "tail", NameRule: NameRuleSuffix, VendorID: 22},
					{ModelName: "middle", NameRule: NameRuleContains, VendorID: 33},
					{ModelName: "supplier-prefix-exact", NameRule: NameRuleExact, VendorID: 0},
				}
				require.NoError(t, db.Create(&metadata).Error)
				t.Cleanup(func() { assert.NoError(t, db.Unscoped().Delete(&metadata).Error) })
				catalog, err := GetModelChannelPriorityModels()
				require.NoError(t, err)
				vendors := make(map[string]int, len(catalog))
				for _, item := range catalog {
					vendors[item.Model] = item.VendorID
				}
				for name, want := range map[string]int{
					"supplier-prefix-exact": 0,
					"supplier-prefix-tail":  11,
					"supplier-prefix-only":  11,
					"supplier-middle-tail":  22,
					"supplier-middle-only":  33,
					"supplier-unassigned":   0,
				} {
					assert.Contains(t, vendors, name)
					assert.Equal(t, want, vendors[name], name)
				}
				assert.NotContains(t, vendors, "supplier-prefix-", "metadata rules do not add routing models")
			})

			t.Run("revision covers channel priority and applicable levels", func(t *testing.T) {
				channels := addCandidates("revision-model", "default,other", 100, 90)
				allInitial, err := GetModelChannelPriorityOrder("revision-model", "")
				require.NoError(t, err)
				groupInitial, err := GetModelChannelPriorityOrder("revision-model", "default")
				require.NoError(t, err)
				require.NoError(t, DB.Create(&ModelChannelPriority{
					ScopeKey: modelChannelPriorityScopeKey("revision-model", "default"), Model: "revision-model", GroupName: "default", ChannelId: channels[0].Id, Priority: 250,
				}).Error)
				allAfterGroup, err := GetModelChannelPriorityOrder("revision-model", "")
				require.NoError(t, err)
				groupAfterGroup, err := GetModelChannelPriorityOrder("revision-model", "default")
				require.NoError(t, err)
				assert.Equal(t, allInitial.Revision, allAfterGroup.Revision, "a concrete-group override is not in the all-groups revision")
				assert.NotEqual(t, groupInitial.Revision, groupAfterGroup.Revision)
				require.NoError(t, DB.Create(&ModelChannelPriority{
					ScopeKey: modelChannelPriorityScopeKey("revision-model", ""), Model: "revision-model", GroupName: "", ChannelId: channels[1].Id, Priority: 260,
				}).Error)
				allAfterAll, err := GetModelChannelPriorityOrder("revision-model", "")
				require.NoError(t, err)
				groupAfterAll, err := GetModelChannelPriorityOrder("revision-model", "default")
				require.NoError(t, err)
				assert.NotEqual(t, allAfterGroup.Revision, allAfterAll.Revision)
				assert.NotEqual(t, groupAfterGroup.Revision, groupAfterAll.Revision, "the all-groups override is in the group revision")
				require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channels[1].Id).Update("priority", 50).Error)
				allAfterChannel, err := GetModelChannelPriorityOrder("revision-model", "")
				require.NoError(t, err)
				groupAfterChannel, err := GetModelChannelPriorityOrder("revision-model", "default")
				require.NoError(t, err)
				assert.NotEqual(t, allAfterAll.Revision, allAfterChannel.Revision, "channel priority is always part of the revision")
				assert.NotEqual(t, groupAfterAll.Revision, groupAfterChannel.Revision)
			})

			t.Run("hidden-only models disappear and shared catalogs retain visible sources", func(t *testing.T) {
				visible := addCandidates("visibility-catalog-shared", "visible-group", 100)[0]
				hidden := addCandidates("visibility-catalog-shared", "hidden-group", 500)[0]
				only := addCandidates("visibility-catalog-only", "hidden-group", 500)[0]
				legacy := addCandidates("visibility-catalog-legacy", "legacy-group", 90)[0]
				require.NoError(t, db.Model(&Channel{}).Where("id IN ?", []int{hidden.Id, only.Id}).UpdateColumn("hidden", true).Error)
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", legacy.Id).UpdateColumn("hidden", nil).Error)
				require.NoError(t, db.Create(&[]ModelChannelPriority{
					{ScopeKey: modelChannelPriorityScopeKey("visibility-catalog-shared", "visible-group"), Model: "visibility-catalog-shared", GroupName: "visible-group", ChannelId: visible.Id, Priority: 120},
					{ScopeKey: modelChannelPriorityScopeKey("visibility-catalog-shared", "hidden-group"), Model: "visibility-catalog-shared", GroupName: "hidden-group", ChannelId: hidden.Id, Priority: 600},
				}).Error)
				catalog, err := GetModelChannelPriorityModels()
				require.NoError(t, err)
				byName := make(map[string]ModelChannelPriorityModel, len(catalog))
				for _, item := range catalog {
					byName[item.Model] = item
				}
				assert.NotContains(t, byName, "visibility-catalog-only")
				assert.Equal(t, ModelChannelPriorityModel{Model: "visibility-catalog-shared", ChannelCount: 1, Groups: []string{"visible-group"}, OverrideScopes: []string{"visible-group"}}, byName["visibility-catalog-shared"])
				assert.Equal(t, ModelChannelPriorityModel{Model: "visibility-catalog-legacy", ChannelCount: 1, Groups: []string{"legacy-group"}, OverrideScopes: []string{}}, byName["visibility-catalog-legacy"], "legacy NULL means visible")
				hiddenOrder, err := GetModelChannelPriorityOrder("visibility-catalog-shared", "hidden-group")
				require.NoError(t, err)
				assert.Equal(t, []ModelChannelPriorityItem{}, hiddenOrder.Items)
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", hidden.Id).UpdateColumn("hidden", false).Error)
				unhidden, err := GetModelChannelPriorityModels()
				require.NoError(t, err)
				for _, item := range unhidden {
					if item.Model == "visibility-catalog-shared" {
						assert.Equal(t, 2, item.ChannelCount)
						assert.Equal(t, []string{"hidden-group", "visible-group"}, item.Groups)
						assert.Equal(t, []string{"hidden-group", "visible-group"}, item.OverrideScopes)
					}
				}
			})

			t.Run("visible priority mutations and resets retain hidden overrides", func(t *testing.T) {
				channels := addCandidates("visibility-priority", "default,second", 100, 90, 80)
				for _, group := range []string{"", "default"} {
					for index, value := range []int64{300, 200, 100} {
						require.NoError(t, db.Create(&ModelChannelPriority{ScopeKey: modelChannelPriorityScopeKey("visibility-priority", group), Model: "visibility-priority", GroupName: group, ChannelId: channels[index].Id, Priority: value}).Error)
					}
				}
				initial, err := GetModelChannelPriorityOrder("visibility-priority", "default")
				require.NoError(t, err)
				hiddenBefore := storedRows("visibility-priority", "default")[1]
				for _, row := range storedRows("visibility-priority", "default") {
					if row.ChannelId == channels[1].Id {
						hiddenBefore = row
					}
				}
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", channels[1].Id).UpdateColumn("hidden", true).Error)
				visible, err := GetModelChannelPriorityOrder("visibility-priority", "default")
				require.NoError(t, err)
				assert.NotEqual(t, initial.Revision, visible.Revision)
				require.Len(t, visible.Items, 2)
				assert.Equal(t, channels[0].Id, visible.Items[0].ID)
				assert.Equal(t, channels[2].Id, visible.Items[1].ID)
				move := ModelChannelPriorityMove{Model: "visibility-priority", Group: "default", Revision: initial.Revision, ID: channels[2].Id, TargetID: channels[0].Id, Position: "before"}
				_, err = ReorderModelChannelPriority(move)
				assert.ErrorIs(t, err, ErrModelPriorityConflict)
				_, err = ResetModelChannelPriority("visibility-priority", "default", initial.Revision)
				assert.ErrorIs(t, err, ErrModelPriorityConflict)
				move.Revision = visible.Revision
				applied, err := ReorderModelChannelPriority(move)
				require.NoError(t, err)
				assert.Equal(t, channels[2].Id, applied.Items[0].ID)
				for _, change := range applied.Changes {
					assert.NotEqual(t, channels[1].Id, change.ID, "hidden priorities never materialize in a visible move")
				}
				reloaded, err := GetModelChannelPriorityOrder("visibility-priority", "default")
				require.NoError(t, err)
				assert.Equal(t, applied.Revision, reloaded.Revision)
				_, err = UpdateChannelOtherInfoLocked(t.Context(), channels[0].Id, func(current *Channel) (map[string]any, error) {
					info := current.GetOtherInfo()
					info["balance_note"] = "unrelated balance refresh"
					current.SetOtherInfo(info)
					return map[string]any{}, nil
				})
				require.NoError(t, err)
				afterBalance, err := GetModelChannelPriorityOrder("visibility-priority", "default")
				require.NoError(t, err)
				assert.Equal(t, applied.Revision, afterBalance.Revision, "unrelated metadata must not invalidate Undo")
				undo := ModelChannelPriorityMove{Model: "visibility-priority", Group: "default", Revision: applied.Revision}
				for _, change := range applied.Changes {
					undo.Restore = append(undo.Restore, ModelChannelPriorityChange{ID: change.ID, Previous: change.Priority, Priority: change.Previous})
				}
				restored, err := ReorderModelChannelPriority(undo)
				require.NoError(t, err, "the committed response revision supports Undo")
				assert.Equal(t, visible.Items, restored.Items)
				for _, group := range []string{"default", ""} {
					order, err := GetModelChannelPriorityOrder("visibility-priority", group)
					require.NoError(t, err)
					reset, err := ResetModelChannelPriority("visibility-priority", group, order.Revision)
					require.NoError(t, err)
					for _, change := range reset.Changes {
						assert.NotEqual(t, channels[1].Id, change.ID)
					}
					rows := storedRows("visibility-priority", group)
					require.Len(t, rows, 1)
					assert.Equal(t, channels[1].Id, rows[0].ChannelId)
					assert.Equal(t, int64(200), rows[0].Priority)
					if group == "default" {
						assert.Equal(t, hiddenBefore, rows[0])
					}
				}
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", channels[1].Id).UpdateColumn("hidden", false).Error)
				unhidden, err := GetModelChannelPriorityOrder("visibility-priority", "default")
				require.NoError(t, err)
				require.Len(t, unhidden.Items, 3)
				assert.Equal(t, channels[1].Id, unhidden.Items[0].ID)
				assert.Equal(t, int64(200), unhidden.Items[0].EffectivePriority)
				assert.Equal(t, "group", unhidden.Items[0].Source)
			})

			t.Run("channel delete paths prune override rows", func(t *testing.T) {
				priority, weight := int64(100), uint(1)
				addChannel := func(name string, status int) Channel {
					t.Helper()
					channel := Channel{Type: 1, Status: status, Name: name, Key: "sk-" + name, Models: "prune-model", Group: "default", Priority: &priority, Weight: &weight}
					require.NoError(t, channel.Insert())
					return channel
				}
				deleteSingle := addChannel("prune-single", common.ChannelStatusEnabled)
				batchOne := addChannel("prune-batch-one", common.ChannelStatusEnabled)
				batchTwo := addChannel("prune-batch-two", common.ChannelStatusEnabled)
				byStatus := addChannel("prune-by-status", common.ChannelStatusManuallyDisabled)
				disabledChannel := addChannel("prune-disabled", common.ChannelStatusAutoDisabled)
				deletedIDs := []int{deleteSingle.Id, batchOne.Id, batchTwo.Id, byStatus.Id, disabledChannel.Id}
				for _, id := range deletedIDs {
					require.NoError(t, DB.Create(&[]ModelChannelPriority{
						{ScopeKey: modelChannelPriorityScopeKey("prune-model", ""), Model: "prune-model", GroupName: "", ChannelId: id, Priority: 200},
						{ScopeKey: modelChannelPriorityScopeKey("prune-model", "default"), Model: "prune-model", GroupName: "default", ChannelId: id, Priority: 210},
					}).Error)
				}
				overrideRows := func(ids ...int) int64 {
					t.Helper()
					var count int64
					require.NoError(t, DB.Model(&ModelChannelPriority{}).Where("channel_id IN ?", ids).Count(&count).Error)
					return count
				}
				require.Equal(t, int64(len(deletedIDs)*2), overrideRows(deletedIDs...))

				require.NoError(t, deleteSingle.Delete())
				assert.Zero(t, overrideRows(deleteSingle.Id), "the single delete removes both scopes")

				deleted, err := BatchDeleteChannels([]int{batchOne.Id, batchTwo.Id})
				require.NoError(t, err)
				assert.Equal(t, int64(2), deleted)
				assert.Zero(t, overrideRows(batchOne.Id, batchTwo.Id), "the batch delete removes every listed id")

				deleted, err = DeleteChannelByStatus(int64(common.ChannelStatusManuallyDisabled))
				require.NoError(t, err)
				assert.Equal(t, int64(1), deleted)
				assert.Zero(t, overrideRows(byStatus.Id), "the status delete uses the locked id set")

				deleted, err = DeleteDisabledChannel()
				require.NoError(t, err)
				assert.Equal(t, int64(1), deleted)
				assert.Zero(t, overrideRows(disabledChannel.Id), "the disabled delete uses the locked id set")
				assert.Zero(t, overrideRows(deletedIDs...), "no delete path leaves an override row for a reused id")
			})

			t.Run("database routing fallback", func(t *testing.T) {
				channels := addCandidates("db-model", "default", 100, 90)
				selected, err := GetChannel("default", "db-model", 0, nil)
				require.NoError(t, err)
				require.NotNil(t, selected)
				assert.Equal(t, channels[0].Id, selected.Id, "no override rows keep channel priority")
				selected, err = GetChannel("default", "db-model", 1, nil)
				require.NoError(t, err)
				require.NotNil(t, selected)
				assert.Equal(t, channels[1].Id, selected.Id, "the second tier is unchanged")
				untried, err := GetUntriedSatisfiedChannel("default", "db-model", []int{channels[0].Id}, nil)
				require.NoError(t, err)
				require.NotNil(t, untried)
				assert.Equal(t, channels[1].Id, untried.Id)

				// Sibling abilities are already present; an extra insert would trip the
				// abilities primary key on every engine.
				aliased, err := GetChannel("default", "db-model@effort:max", 0, nil)
				require.NoError(t, err)
				require.NotNil(t, aliased)
				assert.Equal(t, channels[0].Id, aliased.Id, "the normalized name keeps the highest channel priority")
				aliasUntried, err := GetUntriedSatisfiedChannel("default", "db-model@effort:max", []int{channels[0].Id}, nil)
				require.NoError(t, err)
				require.NotNil(t, aliasUntried)
				assert.Equal(t, channels[1].Id, aliasUntried.Id)

				require.NoError(t, DB.Migrator().DropTable(&ModelChannelPriority{}))
				selected, err = GetChannel("default", "db-model", 0, nil)
				require.NoError(t, err, "a missing override table does not fail routing")
				require.NotNil(t, selected)
				assert.Equal(t, channels[0].Id, selected.Id)
				untried, err = GetUntriedSatisfiedChannel("default", "db-model", []int{channels[0].Id}, nil)
				require.NoError(t, err)
				require.NotNil(t, untried)
				assert.Equal(t, channels[1].Id, untried.Id)
				// Restore the additive table for the remaining subtests.
				require.NoError(t, DB.AutoMigrate(&ModelChannelPriority{}, &ModelKeyRoute{}))
			})

			t.Run("mysql repeatable read snapshot conflicts", func(t *testing.T) {
				if dialect != "mysql" {
					t.Skip("the REPEATABLE READ snapshot check is MySQL specific")
				}
				channels := addCandidates("snapshot-model", "default", 100, 90)
				base, err := GetModelChannelPriorityOrder("snapshot-model", "default")
				require.NoError(t, err)
				// This probe is MySQL-only; set the pool size there and restore it after.
				sqlDB.SetMaxOpenConns(2)
				defer sqlDB.SetMaxOpenConns(1)

				snapshotTaken := make(chan struct{})
				releaseSnapshot := make(chan struct{})
				var planner sync.WaitGroup
				var planningRevision, snapshotRevision, lockedRevision string
				var plannerErr error
				planner.Go(func() {
					plannerErr = DB.Transaction(func(tx *gorm.DB) error {
						// This non-locking read is the planning snapshot the editor loaded.
						planned, _, _, _, _, err := readModelChannelPriorityOrder(tx, "snapshot-model", "default", false)
						if err != nil {
							return err
						}
						planningRevision = planned.Revision
						close(snapshotTaken)
						<-releaseSnapshot
						again, _, _, _, _, err := readModelChannelPriorityOrder(tx, "snapshot-model", "default", false)
						if err != nil {
							return err
						}
						snapshotRevision = again.Revision
						locked, _, _, _, _, err := readModelChannelPriorityOrder(tx, "snapshot-model", "default", true)
						if err != nil {
							return err
						}
						lockedRevision = locked.Revision
						return nil
					})
				})
				<-snapshotTaken
				assert.Equal(t, base.Revision, planningRevision)
				competing, competingErr := ReorderModelChannelPriority(ModelChannelPriorityMove{
					Model: "snapshot-model", Group: "default", Revision: base.Revision,
					ID: channels[1].Id, TargetID: channels[0].Id, Position: "before",
				})
				close(releaseSnapshot)
				planner.Wait()
				require.NoError(t, competingErr)
				require.NoError(t, plannerErr)
				require.Equal(t, base.Revision, snapshotRevision, "the earlier snapshot stays stale inside its transaction")
				assert.Equal(t, competing.Revision, lockedRevision, "the locking current read sees the competing commit")
				assert.NotEqual(t, snapshotRevision, lockedRevision, "a snapshot-only revision check would overwrite blindly")
				// The same stale revision through the real editor conflicts and writes nothing.
				_, err = ReorderModelChannelPriority(ModelChannelPriorityMove{
					Model: "snapshot-model", Group: "default", Revision: base.Revision,
					ID: channels[0].Id, TargetID: channels[1].Id, Position: "before",
				})
				assert.ErrorIs(t, err, ErrModelPriorityConflict)
				committed, orderErr := GetModelChannelPriorityOrder("snapshot-model", "default")
				require.NoError(t, orderErr)
				assert.Equal(t, competing.Items, committed.Items, "the stale edit never overwrites the committed one")
			})
		})
	}
}
