package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRefreshChannelConcurrencyReturnsOnlySafeSummary(t *testing.T) {
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousEnabled, previousClient })

	response := requestConcurrencyRefresh(t)
	assert.Equal(t, map[string]any{
		"success": true, "message": "",
		"data": map[string]any{"expired_owners": float64(0), "retired_boot_owners": float64(0)},
	}, response, "no owner, node, boot or credential values are returned")
}

func TestRefreshChannelConcurrencyDoesNotReportRedisFailureAsZero(t *testing.T) {
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousEnabled, previousClient })

	response := requestConcurrencyRefresh(t)
	assert.Equal(t, false, response["success"])
	assert.NotEmpty(t, response["message"])
	assert.NotContains(t, response, "data", "failed reconciliation must not publish zero or partial counts")
}

func TestRefreshChannelConcurrencyReconcilesRecoverableIndexGaps(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			for _, damage := range []string{"missing index", "missing pool tuple", "missing marker tuple", "missing boots"} {
				t.Run(damage, func(t *testing.T) {
					t.Run("service", func(t *testing.T) {
						fixture := newConcurrencyRefreshFixture(t, backend)
						fixture.seedOwners(t, 1)
						damageConcurrencyRefreshFixture(t, fixture, damage)
						result, err := service.ReconcileChannelCapacity(t.Context())
						require.NoError(t, err, "real capacity-set scanning must recover and completely clean provable retired owners")
						assert.Equal(t, 1, result.RetiredBootOwners, "total owner counted once across total/pool/marker/index")
						assert.Equal(t, 1, result.ExpiredOwners, "expired total owner counted once across total/pool/marker/index")
						fixture.assertRetiredAndExpiredOwnersRemoved(t)
						fixture.assertHealthyNode(t)
						fixture.assertHealthyFence(t)
					})
					t.Run("POST", func(t *testing.T) {
						fixture := newConcurrencyRefreshFixture(t, backend)
						fixture.seedOwners(t, 1)
						damageConcurrencyRefreshFixture(t, fixture, damage)
						response := requestConcurrencyRefresh(t)
						assert.Equal(t, true, response["success"], response)
						assert.Equal(t, map[string]any{"expired_owners": float64(1), "retired_boot_owners": float64(1)}, response["data"])
						fixture.assertRetiredAndExpiredOwnersRemoved(t)
						fixture.assertHealthyNode(t)
						fixture.assertHealthyFence(t)
					})
				})
			}
		})
	}
}

func TestRefreshChannelConcurrencyFailsWhenOwnerStateCannotBeProven(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			for _, damage := range []string{"missing current fence", "malformed tuple", "capacity set wrong type"} {
				t.Run(damage, func(t *testing.T) {
					t.Run("service", func(t *testing.T) {
						fixture := newConcurrencyRefreshFixture(t, backend)
						fixture.seedOwners(t, 1)
						damageConcurrencyRefreshFixture(t, fixture, damage)
						_, err := service.ReconcileChannelCapacity(t.Context())
						assert.Error(t, err, "uncertain lease evidence must not be reported as a completed cleanup")
						fixture.assertHealthyNode(t)
						fixture.assertHealthyFence(t)
					})
					t.Run("POST", func(t *testing.T) {
						fixture := newConcurrencyRefreshFixture(t, backend)
						fixture.seedOwners(t, 1)
						damageConcurrencyRefreshFixture(t, fixture, damage)
						response := requestConcurrencyRefresh(t)
						assert.Equal(t, false, response["success"], response)
						assert.NotContains(t, response, "data", "partial cleanup counts are never success-shaped")
						fixture.assertHealthyNode(t)
						fixture.assertHealthyFence(t)
					})
				})
			}
		})
	}
}

func damageConcurrencyRefreshFixture(t *testing.T, fixture *concurrencyRefreshFixture, damage string) {
	t.Helper()
	ctx := t.Context()
	switch damage {
	case "missing index":
		require.NoError(t, fixture.client.Del(ctx, fixture.oldIndex).Err())
	case "missing pool tuple", "missing marker tuple":
		key := fixture.poolKeys[0]
		if damage == "missing marker tuple" {
			key = fixture.markerKeys[0]
		}
		require.NoError(t, fixture.client.ZRem(ctx, fixture.oldIndex, fixture.indexTuple(t, key, fixture.oldOwner)).Err())
	case "missing boots":
		require.NoError(t, fixture.client.Del(ctx, fixture.oldBoots).Err())
	case "missing current fence":
		current := "new-api:capacity:node:" + fixture.oldNode + ":current"
		fixture.keys = append(fixture.keys, current)
		require.NoError(t, fixture.client.Del(ctx, current).Err())
	case "malformed tuple":
		require.NoError(t, fixture.client.ZAdd(ctx, fixture.oldIndex, &redis.Z{Score: fixture.expiry, Member: "[invalid-index-tuple"}).Err())
	case "capacity set wrong type":
		key := fmt.Sprintf("new-api:channel-capacity:%d", time.Now().UnixNano()%1_000_000_000+1_000_000_000)
		fixture.keys = append(fixture.keys, key)
		require.NoError(t, fixture.client.Set(ctx, key, "not-a-zset", 0).Err())
	default:
		t.Fatalf("unsupported fixture damage %q", damage)
	}
}

func TestRefreshChannelConcurrencyCovers201ChannelsAndPreservesHealthyNode(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			fixture := newConcurrencyRefreshFixture(t, backend)
			fixture.seedOwners(t, 201)
			response := requestConcurrencyRefresh(t)
			require.Equal(t, true, response["success"], response)
			assert.Equal(t, map[string]any{"expired_owners": float64(201), "retired_boot_owners": float64(201)}, response["data"])
			ctx := t.Context()
			for _, keys := range [][]string{fixture.totalKeys, fixture.poolKeys, fixture.markerKeys} {
				for _, key := range keys {
					owners, err := fixture.client.ZRange(ctx, key, 0, -1).Result()
					require.NoError(t, err)
					assert.Equal(t, []string{fixture.healthyOwner}, owners, key)
				}
			}
			fixture.assertHealthyNode(t)
			fixture.assertHealthyFence(t)
			assert.Equal(t, int64(0), fixture.client.ZCard(ctx, fixture.oldIndex).Val())
			assert.Equal(t, int64(0), fixture.client.ZCard(ctx, fixture.expiredIndex).Val())
			again := requestConcurrencyRefresh(t)
			assert.Equal(t, map[string]any{"expired_owners": float64(0), "retired_boot_owners": float64(0)}, again["data"])
			fixture.assertHealthyNode(t)
			fixture.assertHealthyFence(t)
		})
	}
}

func TestRefreshChannelConcurrencyReportsEmptyDeletePageAsZero(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			fixture := newConcurrencyRefreshFixture(t, backend)
			fixture.seedOwners(t, 1)
			ctx := t.Context()
			// Healthy B keeps its three entities, all three index tuples and its
			// current fence. Only the retired and expired owners are removed so
			// the page holds nothing but healthy records.
			for _, key := range []string{fixture.totalKeys[0], fixture.poolKeys[0], fixture.markerKeys[0]} {
				require.NoError(t, fixture.client.ZRem(ctx, key, fixture.oldOwner, fixture.expiredOwner).Err())
			}
			require.NoError(t, fixture.client.Del(ctx, fixture.oldIndex, fixture.expiredIndex).Err())
			assert.Equal(t, int64(0), fixture.client.Exists(ctx, fixture.oldIndex).Val())
			assert.Equal(t, int64(0), fixture.client.Exists(ctx, fixture.expiredIndex).Val())
			first := requestConcurrencyRefresh(t)
			assert.Equal(t, true, first["success"], first)
			assert.Equal(t, map[string]any{"expired_owners": float64(0), "retired_boot_owners": float64(0)}, first["data"], "a healthy-only page must report zero owners without deleting B records")
			fixture.assertHealthyNode(t)
			fixture.assertHealthyFence(t)

			// No fixture writes between the two POSTs: both passes observe the
			// same healthy-only state and must each return the exact zero summary.
			second := requestConcurrencyRefresh(t)
			assert.Equal(t, true, second["success"], second)
			assert.Equal(t, map[string]any{"expired_owners": float64(0), "retired_boot_owners": float64(0)}, second["data"], "a repeated healthy-only pass must also report zero owners")
			fixture.assertHealthyNode(t)
			fixture.assertHealthyFence(t)
		})
	}
}

func TestRefreshChannelConcurrencyCleansCopyOnlyRetiredOwnersWithoutTotal(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			for _, copyType := range []string{"pool", "marker"} {
				t.Run(copyType, func(t *testing.T) {
					fixture := newConcurrencyRefreshFixture(t, backend)
					fixture.seedOwners(t, 1)
					ctx := t.Context()
					copyKey := fixture.poolKeys[0]
					otherKey := fixture.markerKeys[0]
					if copyType == "marker" {
						copyKey, otherKey = otherKey, copyKey
					}
					// A1 survives only on the selected pool/marker copy; remove its
					// complete owner index, total entry and non-target replica. B stays
					// indexed and present in all three entity keys.
					require.NoError(t, fixture.client.Del(ctx, fixture.oldIndex, fixture.expiredIndex).Err())
					for _, key := range []string{fixture.totalKeys[0], fixture.poolKeys[0], fixture.markerKeys[0]} {
						require.NoError(t, fixture.client.ZRem(ctx, key, fixture.expiredOwner).Err())
						if key != copyKey {
							require.NoError(t, fixture.client.ZRem(ctx, key, fixture.oldOwner).Err())
						}
					}

					selected, err := fixture.client.ZRange(ctx, copyKey, 0, -1).Result()
					require.NoError(t, err)
					assert.ElementsMatch(t, []string{fixture.healthyOwner, fixture.oldOwner}, selected, "the selected %s copy must hold the retired A1 and healthy B", copyType)
					other, err := fixture.client.ZRange(ctx, otherKey, 0, -1).Result()
					require.NoError(t, err)
					assert.ElementsMatch(t, []string{fixture.healthyOwner}, other, "the other copy key must hold healthy B only")
					assert.ElementsMatch(t, []string{fixture.healthyOwner}, fixture.client.ZRange(ctx, fixture.totalKeys[0], 0, -1).Val())
					assert.Equal(t, int64(0), fixture.client.Exists(ctx, fixture.oldIndex).Val(), "the retired boot index must be removed completely")
					fixture.assertHealthyNode(t)
					fixture.assertHealthyFence(t)

					response := requestConcurrencyRefresh(t)
					assert.Equal(t, true, response["success"], response)
					assert.Equal(t, map[string]any{"expired_owners": float64(0), "retired_boot_owners": float64(0)}, response["data"], "a copy-only record without a primary total must not be counted")
					assert.Equal(t, []string{fixture.healthyOwner}, fixture.client.ZRange(ctx, fixture.totalKeys[0], 0, -1).Val())
					cleaned, err := fixture.client.ZRange(ctx, copyKey, 0, -1).Result()
					require.NoError(t, err)
					assert.ElementsMatch(t, []string{fixture.healthyOwner}, cleaned, "the copy-only retired record must be removed from %s while B stays", copyType)
					assert.Equal(t, []string{fixture.healthyOwner}, fixture.client.ZRange(ctx, otherKey, 0, -1).Val())
					fixture.assertHealthyNode(t)
					fixture.assertHealthyFence(t)
				})
			}
		})
	}
}

func TestRefreshChannelConcurrencyRejectsInvalidHealthyFenceAndKeepsRecords(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			for _, fence := range []string{"", "not-a-boot-id"} {
				name := "empty"
				if fence != "" {
					name = "malformed"
				}
				t.Run(name, func(t *testing.T) {
					fixture := newConcurrencyRefreshFixture(t, backend)
					fixture.seedOwners(t, 1)
					ctx := t.Context()
					fixture.keys = append(fixture.keys, fixture.healthyCurrent)
					require.NoError(t, fixture.client.Set(ctx, fixture.healthyCurrent, fence, 0).Err())
					response := requestConcurrencyRefresh(t)
					assert.Equal(t, false, response["success"], response)
					assert.NotContains(t, response, "data", "an invalid fence must not return counts or a success-shaped zero")
					stored, err := fixture.client.Get(ctx, fixture.healthyCurrent).Result()
					require.NoError(t, err)
					assert.Equal(t, fence, stored, "the original fence value must stay unchanged")
					for _, key := range []string{fixture.totalKeys[0], fixture.poolKeys[0], fixture.markerKeys[0]} {
						score, err := fixture.client.ZScore(ctx, key, fixture.healthyOwner).Result()
						require.NoError(t, err, "healthy B owner must survive an invalid fence in %s", key)
						assert.Equal(t, fixture.expiry, score, key)
					}
					fixture.assertHealthyNode(t)
				})
			}
		})
	}
}

func TestRefreshChannelConcurrencyPOSTFailureHasNoDataAndKeepsHealthyRecord(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			fixture := newConcurrencyRefreshFixture(t, backend)
			fixture.seedOwners(t, 1)
			ctx := t.Context()
			// B lacks a current fence. Missing evidence is not proof of death,
			// so the POST fails without data; SCAN order may already have
			// removed A's and the expired records, but B's own score and index
			// tuples must stay exactly as seeded and the fence must stay absent.
			fixture.keys = append(fixture.keys, fixture.healthyCurrent)
			require.NoError(t, fixture.client.Del(ctx, fixture.healthyCurrent).Err())
			response := requestConcurrencyRefresh(t)
			assert.Equal(t, false, response["success"], response)
			assert.NotContains(t, response, "data", "an unprovable POST must not return counts or a success-shaped zero")
			for _, key := range []string{fixture.totalKeys[0], fixture.poolKeys[0], fixture.markerKeys[0]} {
				score, err := fixture.client.ZScore(ctx, key, fixture.healthyOwner).Result()
				require.NoError(t, err, "healthy B owner must survive an unprovable refresh in %s", key)
				assert.Equal(t, fixture.expiry, score, key)
				indexed, err := fixture.client.ZScore(ctx, fixture.healthyIndex, fixture.indexTuple(t, key, fixture.healthyOwner)).Result()
				require.NoError(t, err, "healthy B index tuple must survive in %s", key)
				assert.Equal(t, fixture.expiry, indexed, key)
			}
			assert.Equal(t, int64(3), fixture.client.ZCard(ctx, fixture.healthyIndex).Val())
			exists, err := fixture.client.Exists(ctx, fixture.healthyCurrent).Result()
			require.NoError(t, err)
			assert.Equal(t, int64(0), exists, "the failed pass must not write a replacement fence")
			_, err = fixture.client.Get(ctx, fixture.healthyCurrent).Result()
			assert.ErrorIs(t, err, redis.Nil, "the failed pass must leave the fence absent")
		})
	}
}

func requestConcurrencyRefresh(t *testing.T) map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/concurrency/refresh", nil).WithContext(t.Context())
	RefreshChannelConcurrency(c)
	var response map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response
}

type concurrencyRefreshFixture struct {
	client                               *redis.Client
	oldNode, healthyNode, expiredNode    string
	oldIndex, oldBoots, expiredIndex     string
	healthyIndex, healthyCurrent         string
	oldOwner, expiredOwner, healthyOwner string
	oldOwners, expiredOwners             []string
	expiry, expired                      float64
	totalKeys, poolKeys, markerKeys      []string
	keys                                 []string
}

func newConcurrencyRefreshFixture(t *testing.T, backend string) *concurrencyRefreshFixture {
	t.Helper()
	address := os.Getenv("TEST_REDIS_ADDR")
	if backend == "miniredis" {
		address = miniredis.RunT(t).Addr()
	} else if address == "" {
		t.Skip("TEST_REDIS_ADDR is required for real Redis refresh verification")
	}
	client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	clock, err := client.Time(t.Context()).Result()
	require.NoError(t, err)
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousEnabled, previousClient })
	// Test identity only: the production owner codec and purge implementation
	// remain in Team 5. No global flush or unrelated node cleanup is used here.
	namespace := fmt.Sprintf("refresh-%d", time.Now().UnixNano())
	oldNode := fmt.Sprintf("%x", []byte(namespace+"-A"))
	healthyNode := fmt.Sprintf("%x", []byte(namespace+"-B"))
	oldBoot := "11111111-1111-4111-8111-111111111111"
	newBoot := "22222222-2222-4222-8222-222222222222"
	healthyBoot := "33333333-3333-4333-8333-333333333333"
	expiredBoot := "44444444-4444-4444-8444-444444444444"
	expiredNode := fmt.Sprintf("%x", []byte(namespace+"-expired"))
	oldPrefix := "new-api:capacity:node:" + oldNode
	healthyPrefix := "new-api:capacity:node:" + healthyNode
	expiredPrefix := "new-api:capacity:node:" + expiredNode
	fixture := &concurrencyRefreshFixture{
		client: client, oldNode: oldNode, healthyNode: healthyNode, expiredNode: expiredNode,
		oldIndex: oldPrefix + ":boot:" + oldBoot + ":owners", oldBoots: oldPrefix + ":boots",
		expiredIndex: expiredPrefix + ":boot:" + expiredBoot + ":owners",
		healthyIndex: healthyPrefix + ":boot:" + healthyBoot + ":owners", healthyCurrent: healthyPrefix + ":current",
		oldOwner: "c1:" + oldNode + ":" + oldBoot + ":aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa|101",
		// The expired owner uses a separate expired boot so its physical index can
		// be asserted independently from the healthy peer's preserved records.
		expiredOwner: "c1:" + expiredNode + ":" + expiredBoot + ":cccccccc-cccc-4ccc-8ccc-cccccccccccc|101",
		healthyOwner: "c1:" + healthyNode + ":" + healthyBoot + ":bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb|202",
		expiry:       float64(clock.Add(time.Minute).UnixMilli()), expired: float64(clock.UnixMilli() - 1),
	}
	fixture.keys = []string{
		oldPrefix + ":current", oldPrefix + ":seen", oldPrefix + ":sets", fixture.oldBoots, fixture.oldIndex,
		healthyPrefix + ":current", healthyPrefix + ":seen", healthyPrefix + ":sets", healthyPrefix + ":boots", fixture.healthyIndex,
		expiredPrefix + ":current", expiredPrefix + ":seen", expiredPrefix + ":sets", expiredPrefix + ":boots", fixture.expiredIndex,
	}
	t.Cleanup(func() {
		ctx := context.Background()
		require.NoError(t, client.Del(ctx, fixture.keys...).Err())
		require.NoError(t, client.SRem(ctx, "new-api:capacity:nodes", oldNode, healthyNode, expiredNode).Err())
		require.NoError(t, client.SRem(ctx, "new-api:capacity:sets", fixture.capacitySetKeys()...).Err())
	})
	for _, node := range []struct {
		node, prefix, current string
		boots                 []any
	}{
		{oldNode, oldPrefix, newBoot, []any{oldBoot, newBoot}},
		{healthyNode, healthyPrefix, healthyBoot, []any{healthyBoot}},
		{expiredNode, expiredPrefix, expiredBoot, []any{expiredBoot}},
	} {
		require.NoError(t, client.SAdd(t.Context(), "new-api:capacity:nodes", node.node).Err())
		require.NoError(t, client.Set(t.Context(), node.prefix+":current", node.current, 0).Err())
		require.NoError(t, client.SAdd(t.Context(), node.prefix+":boots", node.boots...).Err())
	}
	return fixture
}

func (f *concurrencyRefreshFixture) oldPrefix() string {
	return "new-api:capacity:node:" + f.oldNode
}

func (f *concurrencyRefreshFixture) healthyPrefix() string {
	return "new-api:capacity:node:" + f.healthyNode
}

func (f *concurrencyRefreshFixture) expiredPrefix() string {
	return "new-api:capacity:node:" + f.expiredNode
}

func (f *concurrencyRefreshFixture) capacitySetKeys() []any {
	keys := make([]any, 0, 3*len(f.totalKeys))
	for i := range f.totalKeys {
		keys = append(keys, f.totalKeys[i], f.poolKeys[i], f.markerKeys[i])
	}
	return keys
}

func (f *concurrencyRefreshFixture) indexTuple(t *testing.T, key, owner string) string {
	t.Helper()
	encoded, err := common.Marshal([]string{key, owner})
	require.NoError(t, err)
	return string(encoded)
}

func (f *concurrencyRefreshFixture) seedOwners(t *testing.T, count int) {
	t.Helper()
	base := time.Now().UnixNano() % 1_000_000_000
	for i := range count {
		id := base + int64(i)
		total := fmt.Sprintf("new-api:channel-capacity:%d", id)
		pool := fmt.Sprintf("new-api:channel-capacity-pool:%d:0", id)
		marker := fmt.Sprintf("new-api:channel-capacity-incomplete:%d", id)
		oldOwner := fmt.Sprintf("c1:%s:11111111-1111-4111-8111-111111111111:%08x-aaaa-4aaa-8aaa-%012x|101", f.oldNode, i+1, i+1)
		expiredOwner := fmt.Sprintf("c1:%s:44444444-4444-4444-8444-444444444444:%08x-cccc-4ccc-8ccc-%012x|101", f.expiredNode, i+1, i+1)
		if i == 0 {
			f.oldOwner = oldOwner
			f.expiredOwner = expiredOwner
		}
		f.oldOwners = append(f.oldOwners, oldOwner)
		f.expiredOwners = append(f.expiredOwners, expiredOwner)
		f.totalKeys = append(f.totalKeys, total)
		f.poolKeys = append(f.poolKeys, pool)
		f.markerKeys = append(f.markerKeys, marker)
		f.keys = append(f.keys, total, pool, marker)
		for _, key := range []string{total, pool, marker} {
			f.keys = append(f.keys,
				f.oldPrefix()+":set:"+key+":owners",
				f.healthyPrefix()+":set:"+key+":owners",
				f.expiredPrefix()+":set:"+key+":owners",
			)
			for _, owner := range []struct {
				member, index string
				score         float64
			}{
				{oldOwner, f.oldIndex, f.expiry},
				{expiredOwner, f.expiredIndex, f.expired},
				{f.healthyOwner, f.healthyIndex, f.expiry},
			} {
				require.NoError(t, f.client.ZAdd(t.Context(), key, &redis.Z{Score: owner.score, Member: owner.member}).Err())
				require.NoError(t, f.client.ZAdd(t.Context(), owner.index, &redis.Z{Score: owner.score, Member: f.indexTuple(t, key, owner.member)}).Err())
			}
		}
	}
}

func (f *concurrencyRefreshFixture) assertRetiredAndExpiredOwnersRemoved(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	for i := range f.totalKeys {
		for _, key := range []string{f.totalKeys[i], f.poolKeys[i], f.markerKeys[i]} {
			members, err := f.client.ZRange(ctx, key, 0, -1).Result()
			require.NoError(t, err)
			assert.Equal(t, []string{f.healthyOwner}, members, key)
		}
	}
}

func (f *concurrencyRefreshFixture) assertHealthyNode(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	for _, keys := range [][]string{f.totalKeys, f.poolKeys, f.markerKeys} {
		for _, key := range keys {
			score, err := f.client.ZScore(ctx, key, f.healthyOwner).Result()
			require.NoError(t, err, "healthy B owner must remain in %s", key)
			assert.Equal(t, f.expiry, score, key)
			indexedScore, err := f.client.ZScore(ctx, f.healthyIndex, f.indexTuple(t, key, f.healthyOwner)).Result()
			require.NoError(t, err)
			assert.Equal(t, f.expiry, indexedScore)
		}
	}
	assert.Equal(t, int64(3*len(f.totalKeys)), f.client.ZCard(ctx, f.healthyIndex).Val())
}

func (f *concurrencyRefreshFixture) assertHealthyFence(t *testing.T) {
	t.Helper()
	assert.Equal(t, "33333333-3333-4333-8333-333333333333", f.client.Get(t.Context(), f.healthyCurrent).Val())
}
