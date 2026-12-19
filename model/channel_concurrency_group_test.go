package model

import (
	"context"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	structdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestChannelConcurrencyGroupAllocationAndValidation(t *testing.T) {
	groupLimit := 20
	keyLimit := 5
	channel := &Channel{Id: 41, KeyEntryIDs: []int64{11, 22, 33}}
	channel.ChannelInfo.KeyConcurrencyGroups = map[string]int64{"11": 7}
	channel.ChannelInfo.ConcurrencyGroups = []ChannelConcurrencyGroup{{ID: 7, Name: "Shared", MaxConcurrentRequests: groupLimit}}
	channel.ChannelInfo.ConcurrencyGroupSequence = 7

	// A group member shares one named pool (-groupID) with the group's limit.
	allocation := ChannelAllocation{EntryID: 11, ConcurrencyGroupID: 7, ConcurrencyGroupLimit: &groupLimit}
	assert.Equal(t, int64(-7), allocation.CapacityPoolID())
	assert.Equal(t, &groupLimit, allocation.CapacityLimit(&keyLimit))
	// An independent Key keeps its positive pool identity.
	independent := ChannelAllocation{EntryID: 22, MaxConcurrentRequests: &keyLimit}
	assert.Equal(t, int64(22), independent.CapacityPoolID())
	assert.Equal(t, &keyLimit, independent.CapacityLimit(nil))
	// An inherited allocation resolves to pool 0 and the channel limit.
	inherited := ChannelAllocation{EntryID: 33}
	assert.Equal(t, int64(0), inherited.CapacityPoolID())
	assert.Nil(t, inherited.CapacityLimit(nil))

	valid := &Channel{
		KeyEntryIDs: []int64{11, 22},
		ChannelInfo: ChannelInfo{
			ConcurrencyGroupSequence: 2,
			ConcurrencyGroups: []ChannelConcurrencyGroup{
				{ID: 1, Name: "A", MaxConcurrentRequests: 1},
				{ID: 2, Name: "B", MaxConcurrentRequests: structdto.MaxChannelConcurrentRequests},
			},
			KeyConcurrencyGroups: map[string]int64{"11": 2},
		},
	}
	require.NoError(t, valid.ValidateConcurrencyGroups())

	invalid := []struct {
		name  string
		build func() *Channel
	}{
		{"duplicate id", func() *Channel {
			c := valid
			c.ChannelInfo.ConcurrencyGroups = []ChannelConcurrencyGroup{{ID: 1, Name: "A", MaxConcurrentRequests: 1}, {ID: 1, Name: "B", MaxConcurrentRequests: 1}}
			return c
		}},
		{"duplicate name", func() *Channel {
			c := valid
			c.ChannelInfo.ConcurrencyGroups = []ChannelConcurrencyGroup{{ID: 1, Name: "Same", MaxConcurrentRequests: 1}, {ID: 2, Name: "Same", MaxConcurrentRequests: 1}}
			return c
		}},
		{"padded name", func() *Channel {
			c := valid
			c.ChannelInfo.ConcurrencyGroups = []ChannelConcurrencyGroup{{ID: 1, Name: " A ", MaxConcurrentRequests: 1}}
			c.ChannelInfo.KeyConcurrencyGroups = nil
			return c
		}},
		{"zero limit", func() *Channel {
			c := valid
			c.ChannelInfo.ConcurrencyGroups = []ChannelConcurrencyGroup{{ID: 1, Name: "A", MaxConcurrentRequests: 0}}
			c.ChannelInfo.KeyConcurrencyGroups = nil
			return c
		}},
		{"over max limit", func() *Channel {
			c := valid
			c.ChannelInfo.ConcurrencyGroups = []ChannelConcurrencyGroup{{ID: 1, Name: "A", MaxConcurrentRequests: structdto.MaxChannelConcurrentRequests + 1}}
			c.ChannelInfo.KeyConcurrencyGroups = nil
			return c
		}},
		{"id above sequence", func() *Channel {
			c := valid
			c.ChannelInfo.ConcurrencyGroups = []ChannelConcurrencyGroup{{ID: 3, Name: "A", MaxConcurrentRequests: 1}}
			c.ChannelInfo.KeyConcurrencyGroups = nil
			return c
		}},
		{"membership to missing group", func() *Channel {
			c := valid
			c.ChannelInfo.KeyConcurrencyGroups = map[string]int64{"11": 99}
			return c
		}},
		{"membership to unknown entry", func() *Channel {
			c := valid
			c.ChannelInfo.KeyConcurrencyGroups = map[string]int64{"99": 1}
			return c
		}},
		{"membership non-canonical id", func() *Channel {
			c := valid
			c.ChannelInfo.KeyConcurrencyGroups = map[string]int64{"011": 1}
			return c
		}},
		{"too many groups", func() *Channel {
			c := &Channel{}
			c.ChannelInfo.ConcurrencyGroupSequence = MaxChannelConcurrencyGroups + 1
			for id := int64(1); id <= MaxChannelConcurrencyGroups+1; id++ {
				c.ChannelInfo.ConcurrencyGroups = append(c.ChannelInfo.ConcurrencyGroups, ChannelConcurrencyGroup{ID: id, Name: "g" + strconv.FormatInt(id, 10), MaxConcurrentRequests: 1})
			}
			return c
		}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, tc.build().ValidateConcurrencyGroups())
		})
	}
}

func TestChannelAllocationConcurrencyGroupFollowsMemberAndDelete(t *testing.T) {
	useScheduledChannelDatabase(t)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	channel := Channel{Type: constant.ChannelTypeOpenAI, Name: t.Name(), Key: "member-a\nindependent-b\nmember-c", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeySize: 3}}
	require.NoError(t, channel.Insert())
	limit := 5
	require.NoError(t, DB.Model(&ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[1]).Update("max_concurrent_requests", limit).Error)
	channel.ChannelInfo.ConcurrencyGroups = []ChannelConcurrencyGroup{{ID: 1, Name: "Shared", MaxConcurrentRequests: 20}}
	channel.ChannelInfo.ConcurrencyGroupSequence = 1
	channel.ChannelInfo.KeyConcurrencyGroups = map[string]int64{
		strconv.FormatInt(channel.KeyEntryIDs[0], 10): 1,
		strconv.FormatInt(channel.KeyEntryIDs[2], 10): 1,
	}
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channel.Id).Update("channel_info", channel.ChannelInfo).Error)

	loaded, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)
	member, ok := loaded.ChannelAllocationByPosition(0)
	require.True(t, ok)
	assert.Equal(t, int64(1), member.ConcurrencyGroupID)
	require.NotNil(t, member.ConcurrencyGroupLimit)
	assert.Equal(t, 20, *member.ConcurrencyGroupLimit)
	assert.Equal(t, int64(-1), member.CapacityPoolID())
	// The independent Key keeps its own positive pool despite a group existing.
	independent, ok := loaded.ChannelAllocationByPosition(1)
	require.True(t, ok)
	assert.Zero(t, independent.ConcurrencyGroupID)
	assert.Equal(t, int64(channel.KeyEntryIDs[1]), independent.CapacityPoolID())
	assert.Equal(t, &limit, independent.CapacityLimit(nil))
	// Third member shares the same pool identity as the first.
	otherMember, ok := loaded.ChannelAllocationByPosition(2)
	require.True(t, ok)
	assert.Equal(t, member.CapacityPoolID(), otherMember.CapacityPoolID())

	// Deleting a member removes its assignment from the document in the same
	// transaction; the surviving member keeps the shared pool.
	_, err = MutateChannelKeyEntries(context.Background(), channel.Id, loaded.ChannelInfo.KeyEntryRevision,
		func(_ *gorm.DB, current *Channel, entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
			return append(entries[:0], entries[1], entries[2]), []ChannelKeyEntry{entries[0]}, nil
		})
	require.NoError(t, err)
	loaded, err = GetChannelById(channel.Id, true)
	require.NoError(t, err)
	removedID := strconv.FormatInt(channel.KeyEntryIDs[0], 10)
	_, stillAssigned := loaded.ChannelInfo.KeyConcurrencyGroups[removedID]
	assert.False(t, stillAssigned, "a retired allocation cannot stay in a concurrency group")
	assert.Equal(t, int64(1), loaded.ChannelInfo.KeyConcurrencyGroups[strconv.FormatInt(channel.KeyEntryIDs[2], 10)])
}
