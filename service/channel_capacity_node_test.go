package service

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelCapacityRedisNodeIsolation(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			address := os.Getenv("TEST_REDIS_ADDR")
			if backend == "miniredis" {
				address = miniredis.RunT(t).Addr()
			} else if address == "" {
				t.Skip("TEST_REDIS_ADDR is required for real Redis node isolation")
			}
			// Global reconciliation inspects the whole database. Isolate corrupt
			// fixtures from the other suites using the same Redis server.
			client := redis.NewClient(&redis.Options{Addr: address, DB: 13, MaxRetries: -1})
			t.Cleanup(func() { require.NoError(t, client.Close()) })
			require.NoError(t, client.Ping(t.Context()).Err())
			oldEnabled, oldClient, oldName := common.RedisEnabled, common.RDB, common.NodeName
			common.RedisEnabled, common.RDB = true, client
			channelCapacityNodeRuntime.Lock()
			ready, previous := channelCapacityNodeRuntime.ready, channelCapacityNodeRuntime.client
			node, boot := channelCapacityNodeRuntime.nodeHex, channelCapacityNodeRuntime.bootID
			channelCapacityNodeRuntime.Unlock()
			t.Cleanup(func() {
				common.RedisEnabled, common.RDB, common.NodeName = oldEnabled, oldClient, oldName
				channelCapacityNodeRuntime.Lock()
				channelCapacityNodeRuntime.ready, channelCapacityNodeRuntime.client = ready, previous
				channelCapacityNodeRuntime.nodeHex, channelCapacityNodeRuntime.bootID = node, boot
				channelCapacityNodeRuntime.Unlock()
			})

			for _, damage := range []string{"empty", "text", "invalid UUID", "invalid stop", "B pool", "A pool", "A index only", "valid stop"} {
				t.Run(damage, func(t *testing.T) {
					ctx := t.Context()
					common.NodeName = "isolation-" + uuid.NewString()
					a, b := channelCapacityNodeHex(), fmt.Sprintf("%x", common.NodeName+"-B")
					a1, a2, b1 := uuid.NewString(), channelPoolPolicies.bootID, uuid.NewString()
					id := int(time.Now().UnixNano())
					keys := []string{channelCapacityKey(id), channelCapacityPoolKey(id, 42), channelCapacityMarkerKey(id)}
					bad := channelCapacityPoolKey(id, 43)
					allKeys := append([]string{bad}, keys...)
					for _, n := range []string{a, b} {
						current, boots, seen, _ := channelCapacityNodeKeys(n, "")
						owned := []string{current, boots, seen, channelCapacityNodeSetsKey(n)}
						for _, key := range allKeys {
							owned = append(owned, channelCapacityNodePrefix+n+":set:"+key+":owners")
						}
						for _, gen := range []string{a1, a2, b1} {
							_, _, _, index := channelCapacityNodeKeys(n, gen)
							owned = append(owned, index)
						}
						t.Cleanup(func() {
							cleanup := context.Background()
							assert.NoError(t, client.Del(cleanup, owned...).Err())
							assert.NoError(t, client.SRem(cleanup, channelCapacityNodesKey, n).Err())
						})
					}
					t.Cleanup(func() {
						cleanup := context.Background()
						assert.NoError(t, client.Del(cleanup, allKeys...).Err())
						for _, key := range allKeys {
							assert.NoError(t, client.SRem(cleanup, channelCapacitySetsKey, key).Err())
						}
					})

					seed := func(node, gen string, sets []string) string {
						owner := "c1:" + node + ":" + gen + ":" + uuid.NewString() + "|42"
						for _, key := range sets {
							ok, err := channelCapacityCountAdmitScript.Run(ctx, client, []string{key}, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
							require.NoError(t, err)
							require.Equal(t, 1, ok)
						}
						return owner
					}
					aCurrent, _, _, _ := channelCapacityNodeKeys(a, a1)
					bCurrent, _, _, bIndex := channelCapacityNodeKeys(b, b1)
					require.NoError(t, client.Set(ctx, aCurrent, a1, 0).Err())
					require.NoError(t, client.Set(ctx, bCurrent, b1, 0).Err())
					old := seed(a, a1, keys)
					live := seed(b, b1, keys)
					fence := b1
					switch damage {
					case "empty":
						fence = ""
					case "text":
						fence = "unavailable"
					case "invalid UUID":
						fence = b1[:35] + "z"
					case "invalid stop":
						fence = "stopped:" + b1 + "!"
					case "valid stop":
						fence = "stopped:" + b1
					case "A pool", "A index only", "B pool":
						if damage == "B pool" {
							seed(b, b1, []string{bad})
						} else {
							seed(a, a1, []string{bad})
						}
						if damage == "A index only" {
							require.NoError(t, client.Del(ctx, channelCapacityNodeSetsKey(a), channelCapacityNodePrefix+a+":set:"+bad+":owners").Err())
						}
						require.NoError(t, client.Set(ctx, bad, "corrupt pool", 0).Err())
					}
					require.NoError(t, client.Set(ctx, bCurrent, fence, 0).Err())
					before, err := client.ZRangeWithScores(ctx, bIndex, 0, -1).Result()
					require.NoError(t, err)
					require.GreaterOrEqual(t, len(before), len(keys))
					scores := make(map[string]float64)
					for _, key := range keys {
						scores[key], err = client.ZScore(ctx, key, live).Result()
						require.NoError(t, err)
					}
					checkB := func() {
						t.Helper()
						got, err := client.Get(ctx, bCurrent).Result()
						require.NoError(t, err)
						assert.Equal(t, fence, got)
						after, err := client.ZRangeWithScores(ctx, bIndex, 0, -1).Result()
						require.NoError(t, err)
						assert.Equal(t, before, after)
						for key, score := range scores {
							got, err := client.ZScore(ctx, key, live).Result()
							require.NoError(t, err, key)
							assert.Equal(t, score, got, key)
						}
						if damage == "B pool" {
							assert.Equal(t, "corrupt pool", client.Get(ctx, bad).Val())
						}
					}

					err = InitChannelCapacityNode(ctx)
					if damage == "A pool" || damage == "A index only" {
						require.Error(t, err, "A must account for its own damaged pool")
						checkB()
						return
					}
					require.NoError(t, err, "B must not block A2 startup")
					require.Equal(t, a2, client.Get(ctx, aCurrent).Val())
					for _, key := range keys {
						assert.ErrorIs(t, client.ZScore(ctx, key, old).Err(), redis.Nil, key)
					}
					checkB()
					next := seed(a, a2, keys)
					require.NoError(t, ShutdownChannelCapacityNode(ctx))
					for _, key := range keys {
						assert.ErrorIs(t, client.ZScore(ctx, key, next).Err(), redis.Nil, key)
					}
					checkB()
					result, err := ReconcileChannelCapacity(ctx)
					if damage == "valid stop" {
						require.NoError(t, err)
						assert.Equal(t, ChannelCapacityReconcileResult{RetiredBootOwners: 1}, result)
						for _, key := range append([]string{bIndex}, keys...) {
							assert.Zero(t, client.Exists(ctx, key).Val(), key)
						}
						return
					}
					assert.Error(t, err, "global refresh must reject unprovable owner state")
					assert.Zero(t, result)
					checkB()
				})
			}
		})
	}
}

// Every c1 owner carries an optional |entryID suffix. Parsing it must not break
// the identity, or every Key-attributed admission fails closed.
func TestChannelCapacityOwnerSuffixKeepsIdentity(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	ctx := t.Context()
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	previousName, previousNode, previousReady := common.NodeName, channelCapacityNodeRuntime.nodeHex, channelCapacityNodeRuntime.ready
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB, common.NodeName = previousRedis, previousClient, previousName
		channelCapacityNodeRuntime.Lock()
		channelCapacityNodeRuntime.nodeHex, channelCapacityNodeRuntime.ready = previousNode, previousReady
		channelCapacityNodeRuntime.Unlock()
	})
	common.NodeName = "suffix-" + uuid.NewString()
	owner := channelCapacityOwner(42)
	key := channelCapacityKey(int(time.Now().UnixNano()))

	// Without a claimed boot fence the owner must not be admitted.
	missing, err := channelCapacityCountAdmitScript.Run(ctx, client, []string{key}, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
	require.NoError(t, err)
	assert.Equal(t, -1, missing, "an unclaimed boot fails closed instead of counting an unattributable owner")

	require.NoError(t, ensureChannelCapacityNodeClaimed(ctx, client))
	counted, err := channelCapacityCountAdmitScript.Run(ctx, client, []string{key}, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
	require.NoError(t, err)
	assert.Equal(t, 1, counted, "a |entryID suffix keeps the owner identity recognizable")
	assert.Equal(t, int64(1), client.ZCard(ctx, key).Val())

	// A superseded boot never re-claims and its owners stay unusable.
	node, _ := channelCapacityNodeHex(), channelPoolPolicies.bootID
	current, _, _, _ := channelCapacityNodeKeys(node, "")
	require.NoError(t, client.Set(ctx, current, uuid.NewString(), 0).Err())
	channelCapacityNodeRuntime.Lock()
	channelCapacityNodeRuntime.ready = false
	channelCapacityNodeRuntime.Unlock()
	assert.Error(t, ensureChannelCapacityNodeClaimed(ctx, client), "a superseded boot is not re-claimed")
}
