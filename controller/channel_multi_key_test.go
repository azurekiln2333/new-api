package controller

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/lmfp"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPinnedChannelTestKeyUsesKeyMappingForUnavailableEvidence(t *testing.T) {
	channelMapping := `{"alias":"channel-upstream"}`
	keyMapping := `{"alias":"key-upstream"}`
	for _, multiKey := range []bool{false, true} {
		t.Run(fmt.Sprintf("multi-key=%t", multiKey), func(t *testing.T) {
			channel := &model.Channel{
				Key:          "sk-key",
				Models:       "alias",
				Status:       common.ChannelStatusEnabled,
				ModelMapping: &channelMapping,
				ChannelInfo: model.ChannelInfo{
					IsMultiKey:            multiKey,
					MultiKeySize:          1,
					MultiKeyModelMappings: map[int]string{0: keyMapping},
					ModelUnavailable: []model.ChannelModelUnavailability{{
						UpstreamModel:  "key-upstream",
						KeyFingerprint: model.ChannelKeyFingerprint("sk-key"),
					}},
				},
			}
			index := -1
			if multiKey {
				index = 0
			}
			pinned := &pinnedChannelTestKey{index: index, value: "sk-key"}
			assert.False(t, pinned.stillServes(channel, "alias", false))
		})
	}
}

func TestDuplicateKeyModelUnavailabilityUsesSelectedAllocation(t *testing.T) {
	setupChannelCreateTest(t)
	// Duplicate allocations are supported by the existing ledger rollout in
	// this release tree. The observation itself never mutates accounting.
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.InitializeChannelBudgets())
	common.MemoryCacheEnabled = true
	const credential = "sk-duplicate-mapping-observation"
	const firstMapping = `{"alias":"first-upstream"}`
	const secondMapping = `{"alias":"second-upstream"}`
	channel := &model.Channel{
		Name: "duplicate-mapping-observation", Type: constant.ChannelTypeOpenAI,
		Key: credential + "\n" + credential, Models: "alias", Group: "default",
		Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
			MultiKeyModelMappings: map[int]string{0: firstMapping, 1: secondMapping}},
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	selected, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok)
	missing := types.WithOpenAIError(types.OpenAIError{Code: "model_not_found", Type: "invalid_request_error"}, http.StatusNotFound)

	for _, tc := range []struct {
		name       string
		identity   bool
		id         int64
		revision   int64
		mapping    string
		upstream   string
		wantMarker bool
	}{
		{name: "ambiguous legacy credential", mapping: firstMapping, upstream: "first-upstream"},
		{name: "stale allocation revision", identity: true, id: selected.EntryID, revision: selected.Revision + 1, mapping: secondMapping, upstream: "second-upstream"},
		{name: "incomplete allocation identity", identity: true, id: selected.EntryID, mapping: secondMapping, upstream: "second-upstream"},
		{name: "missing allocation", identity: true, id: 9223372036854775807, revision: selected.Revision, mapping: secondMapping, upstream: "second-upstream"},
		{name: "wrong effective mapping", identity: true, id: selected.EntryID, revision: selected.Revision, mapping: firstMapping, upstream: "first-upstream"},
		{name: "wrong attempted target", identity: true, id: selected.EntryID, revision: selected.Revision, mapping: secondMapping, upstream: "first-upstream"},
		{name: "selected second duplicate", identity: true, id: selected.EntryID, revision: selected.Revision, mapping: secondMapping, upstream: "second-upstream", wantMarker: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("model_mapping", tc.mapping)
			if tc.wantMarker {
				require.Nil(t, middleware.SetupChannelTestContext(c, channel, "alias", credential, 1))
			} else if tc.identity {
				service.SetSelectedChannelAllocation(c, tc.id, tc.revision)
			}
			service.RecordUpstreamModelUnavailability(c, types.ChannelError{ChannelId: channel.Id, UsingKey: credential}, missing,
				&relaycommon.RelayInfo{OriginModelName: "alias", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: tc.upstream}})
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			if !tc.wantMarker {
				assert.Empty(t, stored.ChannelInfo.ModelUnavailable)
				return
			}
			require.Len(t, stored.ChannelInfo.ModelUnavailable, 1)
			marker := stored.ChannelInfo.ModelUnavailable[0]
			assert.Equal(t, "second-upstream", marker.UpstreamModel)
			assert.Equal(t, 1, marker.KeyIndex)
			assert.Equal(t, model.ChannelKeyFingerprint(credential), marker.KeyFingerprint)
			encoded, err := common.Marshal(marker)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), credential)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			_, index, apiErr := cached.GetNextEnabledKeyFor("alias", 0)
			require.Nil(t, apiErr)
			assert.Zero(t, index, "only the second duplicate's mapped target is unavailable")
		})
	}

	_, err := model.RestoreChannelModelUnavailability(channel.Id, "", "")
	require.NoError(t, err)
	current, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	_, err = model.UpdateChannelKeyAllocations(channel.Id, current.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		entries[0], entries[1] = entries[1], entries[0]
		return entries, nil, nil
	})
	require.NoError(t, err)
	written, err := model.RecordChannelModelUnavailability(channel.Id, "alias", credential, secondMapping, "second-upstream", http.StatusNotFound, model.ChannelModelUnavailableEvidenceCode,
		model.ChannelAllocation{ChannelID: channel.Id, EntryID: selected.EntryID, Revision: selected.Revision})
	require.NoError(t, err)
	require.True(t, written, "an unchanged stable allocation follows its new position")
	current, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, current.ChannelInfo.ModelUnavailable, 1)
	assert.Zero(t, current.ChannelInfo.ModelUnavailable[0].KeyIndex)
	assert.Equal(t, selected.EntryID, current.KeyEntryIDs[0])

	_, err = model.RestoreChannelModelUnavailability(channel.Id, "", "")
	require.NoError(t, err)
	current, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	_, err = model.UpdateChannelKeyAllocations(channel.Id, current.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		entries[0].ConfigRevision++
		return entries, nil, nil
	})
	require.NoError(t, err)
	written, err = model.RecordChannelModelUnavailability(channel.Id, "alias", credential, secondMapping, "second-upstream", http.StatusNotFound, model.ChannelModelUnavailableEvidenceCode,
		model.ChannelAllocation{ChannelID: channel.Id, EntryID: selected.EntryID, Revision: selected.Revision})
	require.NoError(t, err)
	assert.False(t, written, "even an unchanged mapping cannot accept a stale allocation revision")
}

func TestSingleKeyDiagnosticBusyRetryPreservesMappingAndAllocation(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	requests := make(chan channelDiagnosticWire, 4)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"concurrency_limit_exceeded","message":"Concurrency limit exceeded"}}`))
			return
		}
		_, _ = w.Write([]byte(channelDiagnosticResponsesReply))
	}))
	t.Cleanup(upstream.Close)
	selected := &model.Channel{
		Name: "single-key-mapped-busy-retry", Type: constant.ChannelTypeOpenAI,
		Key: "sk-single-key-busy-retry", Models: "gpt-4.1", Group: "default",
		Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		Setting:      common.GetPointer(`{"supported_endpoints":["responses"]}`),
		ModelMapping: common.GetPointer(`{"gpt-4.1":"channel-upstream"}`),
		ChannelInfo:  model.ChannelInfo{MultiKeyModelMappings: map[int]string{0: `{"gpt-4.1":"gpt-5.1"}`}},
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := testChannel(ctx, selected, userID, "gpt-4.1", "openai-response", false, -1)
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	assert.EqualValues(t, 2, calls.Load(), "the actual busy refusal is retried once")
	for range 2 {
		wire := takeChannelDiagnostic(t, requests)
		assert.Equal(t, "/v1/responses", wire.path)
		assert.Equal(t, "Bearer "+selected.Key, wire.headers.Get("Authorization"))
		var outgoing struct {
			Model string `json:"model"`
		}
		require.NoError(t, common.Unmarshal(wire.body, &outgoing))
		assert.Equal(t, "gpt-5.1", outgoing.Model, "both actual attempts retain the position-zero Key override")
	}
	assert.Empty(t, requests)
	allocation, ok := common.GetContextKeyType[model.ChannelAllocation](result.context, constant.ContextKeyChannelAllocation)
	require.True(t, ok)
	assert.Equal(t, selected.KeyEntryIDs[0], allocation.EntryID)
	assert.Equal(t, selected.KeyEntryRevisions[0], allocation.Revision)
	assert.Zero(t, allocation.Position)
	assert.Equal(t, "gpt-4.1", common.GetContextKeyString(result.context, constant.ContextKeyOriginalModel))

	for _, tc := range []struct {
		name  string
		multi bool
		index int
		key   string
	}{
		{name: "invalid single sentinel", index: -2, key: selected.Key},
		{name: "single positive index", index: 1, key: selected.Key},
		{name: "single replacement credential", index: -1, key: "different-key"},
		{name: "multi sentinel", multi: true, index: -1, key: selected.Key},
		{name: "multi out of range", multi: true, index: 1, key: selected.Key},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := *selected
			candidate.ChannelInfo.IsMultiKey = tc.multi
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			apiErr := middleware.SetupChannelTestContext(c, &candidate, "gpt-4.1", tc.key, tc.index)
			require.NotNil(t, apiErr)
			assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
		})
	}
}

func TestManagedKeyStatusPublishesOnlyChangedChannel(t *testing.T) {
	setupChannelCreateTest(t)
	for _, cacheEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cacheEnabled), func(t *testing.T) {
			previous := common.MemoryCacheEnabled
			common.MemoryCacheEnabled = cacheEnabled
			t.Cleanup(func() { common.MemoryCacheEnabled = previous })
			channel := &model.Channel{Name: t.Name(), Type: 1, Key: "first\nsecond", Models: "managed-model", Group: "default", Status: common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
			require.NoError(t, channel.Insert())
			model.InitChannelCache()
			const callback = "test:managed-status-no-full-reload"
			database := model.DB
			fullReads := 0
			require.NoError(t, database.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table != "channels" {
					return
				}
				if _, bounded := tx.Statement.Clauses["WHERE"]; !bounded {
					fullReads++
				}
			}))
			t.Cleanup(func() { require.NoError(t, database.Callback().Query().Remove(callback)) })
			require.NoError(t, saveManagedKeyStatus(channel.Id, func(stored *model.Channel) error {
				stored.ChannelInfo.MultiKeyStatusList = map[int]int{0: common.ChannelStatusManuallyDisabled, 1: common.ChannelStatusManuallyDisabled}
				disableMultiKeyChannelIfUnavailable(stored)
				return nil
			}))
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, common.ChannelStatusManuallyDisabled, cached.Status)
			assert.Equal(t, common.ChannelStatusManuallyDisabled, cached.ChannelInfo.MultiKeyStatusList[0])
			require.NoError(t, saveManagedKeyStatus(channel.Id, func(stored *model.Channel) error {
				delete(stored.ChannelInfo.MultiKeyStatusList, 0)
				restoreMultiKeyChannelIfAvailable(stored)
				return nil
			}))
			cached, err = model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, common.ChannelStatusEnabled, cached.Status)
			assert.Equal(t, common.ChannelStatusManuallyDisabled, cached.ChannelInfo.MultiKeyStatusList[1])
			assert.Zero(t, fullReads, "status saves must publish one channel without a full channel reload")
		})
	}
}

func TestMultiKeyAllocationPublishesOnlyChangedChannel(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	for _, cacheEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cacheEnabled), func(t *testing.T) {
			previous := common.MemoryCacheEnabled
			common.MemoryCacheEnabled = cacheEnabled
			t.Cleanup(func() { common.MemoryCacheEnabled = previous })
			channel := &model.Channel{Name: t.Name(), Type: 1, Key: "allocation-first", Models: "allocation-model", Group: "default", Status: common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1}}
			require.NoError(t, channel.Insert())
			model.InitChannelCache()
			const callback = "test:managed-allocation-no-full-reload"
			database := model.DB
			fullReads := 0
			require.NoError(t, database.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table != "channels" {
					return
				}
				if _, bounded := tx.Statement.Clauses["WHERE"]; !bounded {
					fullReads++
				}
			}))
			t.Cleanup(func() { require.NoError(t, database.Callback().Query().Remove(callback)) })

			current, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			entryID := strconv.FormatInt(current.KeyEntryIDs[0], 10)
			revision := current.KeyEntryRevisions[0]
			recorder := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_models", KeyEntryID: entryID, ExpectedRev: &revision, ScopeMode: common.GetPointer("allowlist")})
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
			require.True(t, result.Success, recorder.Body.String())
			assert.Zero(t, fullReads, "allocation mutations must publish one channel without a full channel reload")

			published, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, "allowlist", published.ChannelInfo.MultiKeyScopeModes[0])
			assert.False(t, model.IsChannelEnabledForGroupModel("default", "allocation-model", channel.Id), "the newly empty allowlist must remove the local public route")
			revision = published.KeyEntryRevisions[0]
			recorder = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_protocol", KeyEntryID: entryID, ExpectedRev: &revision, UpstreamProtocol: common.GetPointer("responses")})
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
			require.True(t, result.Success, recorder.Body.String())
			assert.Zero(t, fullReads, "protocol mutation must use the same targeted publisher")
			published, err = model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, "responses", published.KeyUpstreamProtocol(0))
			assert.Equal(t, "allowlist", published.ChannelInfo.MultiKeyScopeModes[0])
		})
	}
}

func TestMultiKeyEnableRestoresOnlyExhaustedChannels(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	database := model.DB
	// Allocation rows own the status list, so this fixture keeps the legacy
	// projection the test drives through the management actions.
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	tag := ""

	// The follower-style fixture above proves the activation marker prerequisite
	// without enabling enforcement, so the status transitions stay the same.
	for _, cacheEnabled := range []bool{false, true} {
		for _, action := range []string{"enable_key", "enable_all_keys"} {
			for _, tc := range []struct {
				name           string
				initialStatus  int
				autoExhaust    bool
				manualOverride string
				wantStatus     int
			}{
				{name: "key exhaustion restores", initialStatus: common.ChannelStatusEnabled, wantStatus: common.ChannelStatusEnabled},
				{name: "manual disable is preserved", initialStatus: common.ChannelStatusManuallyDisabled, wantStatus: common.ChannelStatusManuallyDisabled},
				{name: "manual disable after exhaustion is preserved", initialStatus: common.ChannelStatusEnabled, manualOverride: "status", wantStatus: common.ChannelStatusManuallyDisabled},
				{name: "tag disable after exhaustion is preserved", initialStatus: common.ChannelStatusEnabled, manualOverride: "tag", wantStatus: common.ChannelStatusManuallyDisabled},
				{name: "auto key exhaustion restores", initialStatus: common.ChannelStatusEnabled, autoExhaust: true, wantStatus: common.ChannelStatusEnabled},
				{name: "auto disable for another reason is preserved", initialStatus: common.ChannelStatusAutoDisabled, wantStatus: common.ChannelStatusAutoDisabled},
				{name: "manual disable after auto exhaustion is preserved", initialStatus: common.ChannelStatusEnabled, autoExhaust: true, manualOverride: "status", wantStatus: common.ChannelStatusManuallyDisabled},
				{name: "tag disable after auto exhaustion is preserved", initialStatus: common.ChannelStatusEnabled, autoExhaust: true, manualOverride: "tag", wantStatus: common.ChannelStatusManuallyDisabled},
			} {
				t.Run(fmt.Sprintf("cache=%t/%s/%s", cacheEnabled, action, tc.name), func(t *testing.T) {
					common.MemoryCacheEnabled = cacheEnabled
					tag = t.Name()
					channel := &model.Channel{Name: t.Name(), Type: 1, Key: "key-one\nkey-two", Status: tc.initialStatus, Models: "test-model", Group: "default", Tag: &tag,
						ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}},
					}
					require.NoError(t, channel.Insert())
					t.Cleanup(func() {
						require.NoError(t, channel.Delete())
						model.InitChannelCache()
					})
					operations := []string{"disable_key", action}
					if tc.autoExhaust {
						// Key two is already disabled, so a request failure on key
						// one disables the whole channel automatically.
						model.InitChannelCache()
						require.True(t, model.UpdateChannelStatus(channel.Id, "key-one", common.ChannelStatusAutoDisabled, "provider rejected key"))
						exhausted, err := model.GetChannelById(channel.Id, true)
						require.NoError(t, err)
						require.Equal(t, common.ChannelStatusAutoDisabled, exhausted.Status)
						operations = []string{action}
					}
					for _, operation := range operations {
						if operation == action {
							if tc.manualOverride == "status" {
								model.UpdateChannelStatus(channel.Id, "", common.ChannelStatusManuallyDisabled, "manual operation")
							} else if tc.manualOverride == "tag" {
								require.NoError(t, model.DisableChannelByTag(tag))
							}
						}
						current, err := model.GetChannelById(channel.Id, true)
						require.NoError(t, err)
						revision := current.ChannelInfo.KeyEntryRevision
						payload, err := common.Marshal(MultiKeyManageRequest{ChannelId: channel.Id, Action: operation, KeyIndex: common.GetPointer(0), ExpectedRevision: &revision})
						require.NoError(t, err)
						recorder := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(recorder)
						c.Set("id", rootID)
						c.Set("role", common.RoleRootUser)
						c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key", bytes.NewReader(payload))
						c.Request.Header.Set("Content-Type", "application/json")
						ManageMultiKeys(c)
						var result struct {
							Success bool `json:"success"`
						}
						require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
						require.True(t, result.Success, recorder.Body.String())
					}
					loaded, err := model.GetChannelById(channel.Id, true)
					require.NoError(t, err)
					assert.Equal(t, tc.wantStatus, loaded.Status)
					if tc.wantStatus == common.ChannelStatusEnabled {
						assert.Equal(t, "", loaded.GetOtherInfo()["status_reason"])
					}
					assert.NotContains(t, loaded.ChannelInfo.MultiKeyStatusList, 0)
					assert.NotContains(t, loaded.ChannelInfo.MultiKeyDisabledReason, 0)
					assert.NotContains(t, loaded.ChannelInfo.MultiKeyDisabledTime, 0)
					var ability model.Ability
					require.NoError(t, database.Where("channel_id = ?", channel.Id).First(&ability).Error)
					assert.Equal(t, tc.wantStatus == common.ChannelStatusEnabled, ability.Enabled)
				})
			}
		}
	}
}

// TestMultiKeyKeyScopeSelection pins the key chosen for one request: a per-key
// model scope and a user-bound key decide which key serves it, and a request
// that no enabled key can serve stays retryable instead of disabling the channel.
func TestMultiKeyKeyScopeSelection(t *testing.T) {
	setupChannelCreateTest(t)
	// Pure selection: no allocation row, so the feature stays off for the
	// in-memory channels below.
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousAutoDisable })
	common.AutomaticDisableChannelEnabled = true

	newChannel := func(info model.ChannelInfo) *model.Channel {
		return &model.Channel{Id: 1, Key: "sk-first\nsk-second", Models: "model-a,model-b", ChannelInfo: info}
	}

	t.Run("each model is only served by the keys scoped to it", func(t *testing.T) {
		channel := newChannel(model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyModels: map[int][]string{0: {"model-a"}, 1: {"model-b"}}})
		for modelName, wantIndex := range map[string]int{"model-a": 0, "model-b": 1} {
			key, index, apiErr := channel.GetNextEnabledKeyFor(modelName, 0)
			require.Nil(t, apiErr)
			assert.Equal(t, wantIndex, index, modelName)
			assert.Equal(t, channel.GetKeys()[wantIndex], key, modelName)
		}
		assert.ElementsMatch(t, []string{"model-a", "model-b"}, channel.PublicModels())
	})

	t.Run("a nonempty saved list stays scoped even when every original channel model was selected", func(t *testing.T) {
		for _, scopeMode := range []string{"all", "allowlist", ""} {
			t.Run("mode="+scopeMode, func(t *testing.T) {
				channel := newChannel(model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
					MultiKeyScopeModes: map[int]string{0: scopeMode},
					MultiKeyModels:     map[int][]string{0: {"model-a", "model-b", "key-only"}}})
				channel.Models = "model-a,model-b,channel-only"
				for _, name := range []string{"model-a", "model-b", "key-only"} {
					assert.True(t, channel.KeyServesModel(0, name), name)
				}
				assert.False(t, channel.KeyServesModel(0, "channel-only"), "growing the channel catalog never expands a saved Key list")
			})
		}
	})

	t.Run("key capability accepts the exact mapped target while visibility keeps the request alias", func(t *testing.T) {
		const alias = "deepseek-r1"
		const target = "DeepSeek-R1"
		for _, tc := range []struct {
			name    string
			mapping string
			scope   []string
			allowed bool
		}{
			{name: "direct alias", mapping: `{"deepseek-r1":"DeepSeek-R1"}`, scope: []string{alias}, allowed: true},
			{name: "mapped target", mapping: `{"deepseek-r1":"DeepSeek-R1"}`, scope: []string{target}, allowed: true},
			{name: "chained target", mapping: `{"deepseek-r1":"intermediate","intermediate":"DeepSeek-R1"}`, scope: []string{target}, allowed: true},
			{name: "intermediate is not the dispatched target", mapping: `{"deepseek-r1":"intermediate","intermediate":"DeepSeek-R1"}`, scope: []string{"intermediate"}},
			{name: "unrelated scope", mapping: `{"deepseek-r1":"DeepSeek-R1"}`, scope: []string{"other-model"}},
			{name: "explicit empty scope", mapping: `{"deepseek-r1":"DeepSeek-R1"}`},
			{name: "case alone does not authorize", scope: []string{target}},
			{name: "malformed mapping", mapping: `{`, scope: []string{target}},
			{name: "cyclic mapping", mapping: `{"deepseek-r1":"DeepSeek-R1","DeepSeek-R1":"deepseek-r1"}`, scope: []string{target}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				channel := &model.Channel{Id: 1, Key: "mapped-key", Models: alias, ModelMapping: &tc.mapping,
					ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1, MultiKeyMode: constant.MultiKeyModeRandom,
						MultiKeyScopeModes: map[int]string{0: "allowlist"}, MultiKeyModels: map[int][]string{0: tc.scope}}}
				assert.Equal(t, tc.allowed, channel.KeyServesModel(0, alias))
				key, index, apiErr := channel.GetNextEnabledKeyFor(alias, 7)
				if tc.allowed {
					require.Nil(t, apiErr)
					assert.Equal(t, "mapped-key", key)
					assert.Zero(t, index)
					assert.Equal(t, []string{alias}, channel.PublicModels())
				} else {
					require.NotNil(t, apiErr)
					assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
					assert.Empty(t, channel.PublicModels())
				}
				assert.NotContains(t, channel.PublicModels(), target, "mapping does not add upstream names to the client catalog")
				channel.ChannelInfo.MultiKeyUsers = map[int]int{0: 7}
				assert.Empty(t, channel.PublicModels())
				if tc.allowed {
					assert.Equal(t, []string{alias}, channel.UserBoundModels(7))
				} else {
					assert.Empty(t, channel.UserBoundModels(7))
				}
				assert.Empty(t, channel.UserBoundModels(8))
				_, _, apiErr = channel.GetNextEnabledKeyFor(alias, 8)
				require.NotNil(t, apiErr, "mapping must not bypass the allocation owner")
			})
		}
	})

	t.Run("a bound key is exclusive to its user and preferred for it", func(t *testing.T) {
		channel := newChannel(model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyUsers: map[int]int{1: 7}})
		for range 5 {
			_, index, apiErr := channel.GetNextEnabledKeyFor("model-a", 7)
			require.Nil(t, apiErr)
			assert.Equal(t, 1, index, "the user must always get the key bound to them")
			_, index, apiErr = channel.GetNextEnabledKeyFor("model-a", 8)
			require.Nil(t, apiErr)
			assert.Equal(t, 0, index, "another user must never get the bound key")
		}
		assert.ElementsMatch(t, []string{"model-a", "model-b"}, channel.UserBoundModels(7))
		assert.Nil(t, channel.UserBoundModels(8))
		assert.ElementsMatch(t, []string{"model-a", "model-b"}, channel.PublicModels())
	})

	t.Run("a bound key wins over a public key serving the same model", func(t *testing.T) {
		channel := newChannel(model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyModels: map[int][]string{0: {"model-a"}}, MultiKeyUsers: map[int]int{1: 7}})
		key, index, apiErr := channel.GetNextEnabledKeyFor("model-a", 7)
		require.Nil(t, apiErr)
		assert.Equal(t, 1, index)
		assert.Equal(t, "sk-second", key)
	})

	t.Run("a channel whose keys are all bound has no public models", func(t *testing.T) {
		channel := newChannel(model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyUsers: map[int]int{0: 7, 1: 8}})
		assert.Empty(t, channel.PublicModels())
		assert.ElementsMatch(t, []string{"model-a", "model-b"}, channel.UserBoundModels(8))
	})

	t.Run("no eligible key is retryable and does not disable the channel", func(t *testing.T) {
		channel := newChannel(model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyModels:     map[int][]string{0: {"model-a"}, 1: {"model-b"}},
			MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}})
		_, _, apiErr := channel.GetNextEnabledKeyFor("model-b", 0)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
		assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
		assert.False(t, types.IsChannelError(apiErr), "a healthy channel must not look like a channel error")
		assert.False(t, service.ShouldDisableChannel(apiErr), "the channel must not be disabled automatically")

		// Every key disabled keeps the previous error and its consequences.
		exhausted := newChannel(model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled, 1: common.ChannelStatusManuallyDisabled}})
		_, _, apiErr = exhausted.GetNextEnabledKeyFor("model-a", 0)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeChannelNoAvailableKey, apiErr.GetErrorCode())
		assert.True(t, service.ShouldDisableChannel(apiErr))
	})

	t.Run("a channel without the new configuration behaves as before", func(t *testing.T) {
		channel := newChannel(model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}})
		key, index, apiErr := channel.GetNextEnabledKeyFor("model-a", 0)
		require.Nil(t, apiErr)
		assert.Equal(t, 0, index)
		assert.Equal(t, "sk-first", key)
		key, index, apiErr = channel.GetNextEnabledKey()
		require.Nil(t, apiErr)
		assert.Equal(t, 0, index)
		assert.Equal(t, "sk-first", key)
		assert.Equal(t, channel.GetModels(), channel.PublicModels())
		assert.Nil(t, channel.UserBoundModels(1))

		singleKey := &model.Channel{Id: 2, Key: "sk-single", Models: "model-a"}
		key, index, apiErr = singleKey.GetNextEnabledKeyFor("model-a", 5)
		require.Nil(t, apiErr)
		assert.Equal(t, "sk-single", key)
		assert.Equal(t, 0, index)
		assert.Equal(t, singleKey.GetModels(), singleKey.PublicModels())
		assert.Nil(t, singleKey.UserBoundModels(5))
	})
}

func postMultiKeyManage(t *testing.T, userID int, request MultiKeyManageRequest, secret ...string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	payload, err := common.Marshal(request)
	require.NoError(t, err)
	if request.Action == "set_key_configuration" {
		var body map[string]any
		require.NoError(t, common.Unmarshal(payload, &body))
		if request.Models != nil {
			body["models"] = request.Models
		}
		if len(secret) > 0 {
			body["secret"] = secret[0]
		}
		payload, err = common.Marshal(body)
		require.NoError(t, err)
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set("id", userID)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	ManageMultiKeys(c)
	return recorder
}

func TestChannelAllocationsConfigurationSaveIsAtomicAndUsesStableIdentity(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI,
		Key: "config-duplicate-secret\nconfig-duplicate-secret", Models: "model-a,model-b",
		Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
			ConcurrencyGroups:        []model.ChannelConcurrencyGroup{{ID: 1, Name: "shared pool", MaxConcurrentRequests: 7}},
			ConcurrencyGroupSequence: 1}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	model.InitChannelCache()
	targetID := loaded.KeyEntryIDs[1]
	entryID := strconv.FormatInt(targetID, 10)
	staleListRevision := loaded.ChannelInfo.KeyEntryRevision
	reordered := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "reorder_keys",
		ExpectedRevision: &staleListRevision, KeyEntryIDs: []string{entryID, loaded.KeyEntryIDStrings[0]}})
	var reorderResult struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(reordered.Body.Bytes(), &reorderResult))
	require.True(t, reorderResult.Success, reordered.Body.String())
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	revision := loaded.KeyEntryRevisions[0]
	listRevision := loaded.ChannelInfo.KeyEntryRevision
	models := []string{" model-b ", "model-c", "model-c"}
	request := MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_configuration",
		KeyEntryID: entryID, ExpectedRev: &revision, ExpectedRevision: &listRevision,
		Name: common.GetPointer("second key"), Remark: common.GetPointer("independent note"),
		UpstreamProtocol:      common.GetPointer("responses"),
		MaxConcurrentRequests: json.RawMessage(`0`), Models: models, ScopeMode: common.GetPointer("allowlist"),
		ConcurrencyGroupID: common.GetPointer("")}
	response := postMultiKeyManage(t, rootID, request, "replacement-secret")
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			Revision   int64  `json:"revision"`
			KeyEntryID string `json:"key_entry_id"`
			Rev        int64  `json:"rev"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.Equal(t, entryID, result.Data.KeyEntryID)
	assert.Equal(t, revision+1, result.Data.Rev)
	assert.Equal(t, listRevision+1, result.Data.Revision)
	assert.NotContains(t, response.Body.String(), "replacement-secret")
	assert.NotContains(t, response.Body.String(), "config-duplicate-secret")
	updated, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	position := slices.Index(updated.KeyEntryIDs, targetID)
	require.Equal(t, 0, position)
	entry, err := model.ChannelKeyEntryByID(channel.Id, targetID)
	require.NoError(t, err)
	assert.Equal(t, "replacement-secret", entry.Key)
	assert.Equal(t, "second key", entry.Name)
	assert.Equal(t, "independent note", entry.Remark)
	assert.Equal(t, "responses", entry.UpstreamProtocol)
	require.NotNil(t, entry.MaxConcurrentRequests)
	assert.Zero(t, *entry.MaxConcurrentRequests, "explicit zero is unlimited")
	assert.Equal(t, []string{"model-b", "model-c"}, entry.KeyModels())
	assert.Equal(t, "allowlist", entry.ScopeMode)
	assert.NotContains(t, updated.ChannelInfo.KeyConcurrencyGroups, entryID)
	neighbor, err := model.ChannelKeyEntryByID(channel.Id, updated.KeyEntryIDs[1])
	require.NoError(t, err)
	assert.Equal(t, "config-duplicate-secret", neighbor.Key)
	assert.Nil(t, neighbor.MaxConcurrentRequests)
	assert.Equal(t, "model-a,model-b,model-c", updated.Models)
	cached, err := model.CacheGetChannel(channel.Id)
	require.NoError(t, err)
	assert.Equal(t, updated.Key, cached.Key)
	assert.Equal(t, updated.ChannelInfo, cached.ChannelInfo)
	assert.Equal(t, updated.KeyEntryNames, cached.KeyEntryNames)
	assert.Equal(t, updated.KeyEntryRemarks, cached.KeyEntryRemarks)
	var successAudits []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Find(&successAudits).Error)
	for _, audit := range successAudits {
		encoded, err := common.Marshal(audit)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), "replacement-secret")
		assert.NotContains(t, string(encoded), "second key")
		assert.NotContains(t, string(encoded), "independent note")
	}

	// A failed multi-field save after the selected row is found must roll back
	// every field and its audit obligation.
	before := *entry
	beforeRevision := updated.ChannelInfo.KeyEntryRevision
	beforeKeyRevision := entry.ConfigRevision
	const callback = "test:key-configuration-audit-failure"
	database := model.DB
	injected := false
	require.NoError(t, database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			injected = true
			_ = tx.AddError(gorm.ErrInvalidDB)
		}
	}))
	t.Cleanup(func() { require.NoError(t, database.Callback().Create().Remove(callback)) })
	newName := "must roll back"
	newSecret := "must-not-save-secret"
	newProtocol := "chat"
	nextRevision := entry.ConfigRevision
	nextListRevision := updated.ChannelInfo.KeyEntryRevision
	failed := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_configuration",
		KeyEntryID: entryID, ExpectedRev: &nextRevision, ExpectedRevision: &nextListRevision,
		Name: &newName, UpstreamProtocol: &newProtocol,
		MaxConcurrentRequests: json.RawMessage(`12`), Models: []string{"model-a"}, ScopeMode: common.GetPointer("allowlist"),
		ConcurrencyGroupID: common.GetPointer("1")}, newSecret)
	var failedResult struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(failed.Body.Bytes(), &failedResult))
	assert.False(t, failedResult.Success, failed.Body.String())
	assert.True(t, injected)
	rolledBack, err := model.ChannelKeyEntryByID(channel.Id, targetID)
	require.NoError(t, err)
	assert.Equal(t, before, *rolledBack)
	unchanged, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, beforeRevision, unchanged.ChannelInfo.KeyEntryRevision)
	assert.Equal(t, beforeKeyRevision, unchanged.KeyEntryRevisions[position])
}

func TestChannelAllocationsConfigurationPreservesFallbackAndReason(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "config-fallback-secret", Models: "model-a,model-b",
		Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled}, MultiKeyDisabledReason: map[int]string{0: "original reason"},
			ConcurrencyGroups: []model.ChannelConcurrencyGroup{{ID: 1, Name: "pool", MaxConcurrentRequests: 9}}, ConcurrencyGroupSequence: 1}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	loaded, err := model.MutateChannelKeyEntries(t.Context(), channel.Id, channel.ChannelInfo.KeyEntryRevision, func(_ *gorm.DB, current *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		entries[0].MaxConcurrentRequests = common.GetPointer(4)
		current.ChannelInfo.KeyConcurrencyGroups = map[string]int64{strconv.FormatInt(entries[0].Id, 10): 1}
		entries[0].ConfigRevision++
		return entries, nil, nil
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name       string
		limit      json.RawMessage
		group      *string
		models     []string
		scope      *string
		reason     *string
		wantLimit  *int
		wantGroup  int64
		wantScope  string
		wantReason string
	}{
		{name: "metadata preserves assigned pool and fallback", wantLimit: common.GetPointer(4), wantGroup: 1, wantScope: "all", wantReason: "original reason"},
		{name: "submitted group preserves fallback", group: common.GetPointer("1"), limit: json.RawMessage(`4`), wantLimit: common.GetPointer(4), wantGroup: 1, wantScope: "all", wantReason: "original reason"},
		{name: "empty explicit allowlist denies all", models: []string{}, scope: common.GetPointer("allowlist"), reason: common.GetPointer("new reason"), wantLimit: common.GetPointer(4), wantGroup: 1, wantScope: "allowlist", wantReason: "new reason"},
		{name: "unbind restores saved independent fallback", group: common.GetPointer(""), wantLimit: common.GetPointer(4), wantScope: "allowlist", wantReason: "new reason"},
		{name: "null restores inherited channel limit", limit: json.RawMessage(`null`), models: []string{}, scope: common.GetPointer("all"), reason: common.GetPointer(""), wantScope: "all"},
		{name: "zero selects unlimited", limit: json.RawMessage(`0`), wantLimit: common.GetPointer(0), wantScope: "all"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[0])
			require.NoError(t, err)
			request := MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_configuration", KeyEntryID: loaded.KeyEntryIDStrings[0],
				ExpectedRev: &loaded.KeyEntryRevisions[0], ExpectedRevision: &loaded.ChannelInfo.KeyEntryRevision, Name: common.GetPointer(tc.name),
				ConcurrencyGroupID: tc.group, MaxConcurrentRequests: tc.limit, Models: tc.models, ScopeMode: tc.scope, Reason: tc.reason}
			response := postMultiKeyManage(t, rootID, request, "")
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			entry, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[0])
			require.NoError(t, err)
			assert.Equal(t, "config-fallback-secret", entry.Key, "blank secret preserves the credential")
			assert.Equal(t, tc.wantLimit, entry.MaxConcurrentRequests)
			assert.Equal(t, tc.wantScope, entry.ScopeMode)
			assert.Equal(t, tc.wantReason, entry.DisabledReason)
			assert.Equal(t, before.ConfigRevision+1, entry.ConfigRevision)
			loaded, err = model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, tc.wantGroup, loaded.ChannelInfo.KeyConcurrencyGroups[request.KeyEntryID])
			assert.Equal(t, "model-a,model-b", loaded.Models)
			assert.Empty(t, entry.KeyModels())
		})
	}
	var audits []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Find(&audits).Error)
	require.Len(t, audits, 6)
	for _, audit := range audits {
		encoded, err := common.Marshal(audit)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), "config-fallback-secret")
		assert.NotContains(t, string(encoded), "new reason")
		assert.NotContains(t, string(encoded), "original reason")
	}
}

func TestChannelAllocationsConfigurationRejectsInvalidAndRollsBack(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "configuration-old-secret", Models: "model-a", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	for _, tc := range []struct {
		name, field, table string
		secret             *string
		edit               func(*MultiKeyManageRequest)
		conflict           bool
	}{
		{name: "missing ID", field: "key_entry_id", edit: func(r *MultiKeyManageRequest) { r.KeyEntryID = ""; r.KeyIndex = common.GetPointer(0) }},
		{name: "noncanonical ID", field: "key_entry_id", edit: func(r *MultiKeyManageRequest) { r.KeyEntryID = "0" + r.KeyEntryID }},
		{name: "missing row revision", field: "expected_rev", edit: func(r *MultiKeyManageRequest) { r.ExpectedRev = nil }},
		{name: "zero row revision", field: "expected_rev", edit: func(r *MultiKeyManageRequest) { r.ExpectedRev = common.GetPointer(int64(0)) }},
		{name: "missing channel revision", field: "expected_revision", edit: func(r *MultiKeyManageRequest) { r.ExpectedRevision = nil }},
		{name: "zero channel revision", field: "expected_revision", edit: func(r *MultiKeyManageRequest) { r.ExpectedRevision = common.GetPointer(int64(0)) }},
		{name: "stale row revision", conflict: true, edit: func(r *MultiKeyManageRequest) { r.ExpectedRev = common.GetPointer(int64(99)) }},
		{name: "stale channel revision", conflict: true, edit: func(r *MultiKeyManageRequest) { r.ExpectedRevision = common.GetPointer(int64(99)) }},
		{name: "mismatched position", conflict: true, edit: func(r *MultiKeyManageRequest) { r.KeyIndex = common.GetPointer(1) }},
		{name: "long name", field: "name", edit: func(r *MultiKeyManageRequest) { r.Name = common.GetPointer(strings.Repeat("界", 256)) }},
		{name: "NUL remark", field: "remark", edit: func(r *MultiKeyManageRequest) { r.Remark = common.GetPointer("bad\x00remark") }},
		{name: "enabled disabled reason", field: "reason", edit: func(r *MultiKeyManageRequest) { r.Reason = common.GetPointer("disable first") }},
		{name: "long reason", field: "reason", edit: func(r *MultiKeyManageRequest) { r.Reason = common.GetPointer(strings.Repeat("x", 65536)) }},
		{name: "unknown protocol", field: "upstream_protocol", edit: func(r *MultiKeyManageRequest) { r.UpstreamProtocol = common.GetPointer("realtime") }},
		{name: "negative concurrency", field: "max_concurrent_requests", edit: func(r *MultiKeyManageRequest) { r.MaxConcurrentRequests = json.RawMessage(`-1`) }},
		{name: "excessive concurrency", field: "max_concurrent_requests", edit: func(r *MultiKeyManageRequest) { r.MaxConcurrentRequests = json.RawMessage(`1000001`) }},
		{name: "fractional concurrency", field: "max_concurrent_requests", edit: func(r *MultiKeyManageRequest) { r.MaxConcurrentRequests = json.RawMessage(`1.5`) }},
		{name: "unknown pool", field: "concurrency_group_id", edit: func(r *MultiKeyManageRequest) { r.ConcurrencyGroupID = common.GetPointer("99") }},
		{name: "noncanonical pool", field: "concurrency_group_id", edit: func(r *MultiKeyManageRequest) { r.ConcurrencyGroupID = common.GetPointer("01") }},
		{name: "bad scope", field: "scope_mode", edit: func(r *MultiKeyManageRequest) { r.ScopeMode = common.GetPointer("wildcard") }},
		{name: "NUL model", field: "models", edit: func(r *MultiKeyManageRequest) { r.Models = []string{"bad\x00model"} }},
		{name: "multiple secrets", field: "secret", secret: common.GetPointer("one\ntwo")},
		{name: "blank replacement", field: "secret", secret: common.GetPointer("   ")},
		{name: "manufactured plugin credential", field: "secret", secret: common.GetPointer(`{"type":"plugin_credential","plugin":"other","data":{"token":"new-token"}}`)},
		{name: "audit write", table: "audit_event_outbox"},
		{name: "entry write", table: "channel_key_entries"},
		{name: "channel write", table: "channels"},
		{name: "ability write", table: "abilities"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			entryBefore, err := model.ChannelKeyEntryByID(channel.Id, before.KeyEntryIDs[0])
			require.NoError(t, err)
			var abilitiesBefore []model.Ability
			require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("model").Find(&abilitiesBefore).Error)
			request := MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_configuration", KeyEntryID: before.KeyEntryIDStrings[0],
				ExpectedRev: &before.KeyEntryRevisions[0], ExpectedRevision: &before.ChannelInfo.KeyEntryRevision,
				Name: common.GetPointer("changed name"), Remark: common.GetPointer("changed remark"),
				UpstreamProtocol: common.GetPointer("responses"), Models: []string{"new-model"}, ScopeMode: common.GetPointer("allowlist"),
				MaxConcurrentRequests: json.RawMessage(`3`), ConcurrencyGroupID: common.GetPointer("")}
			if tc.edit != nil {
				tc.edit(&request)
			}
			injected := false
			if tc.table != "" {
				const callback = "test:key-configuration-persistence-failure"
				database := model.DB
				fail := func(tx *gorm.DB) {
					if tx.Statement.Table == tc.table {
						injected = true
						_ = tx.AddError(gorm.ErrInvalidDB)
					}
				}
				require.NoError(t, database.Callback().Create().Before("gorm:create").Register(callback, fail))
				require.NoError(t, database.Callback().Update().Before("gorm:update").Register(callback, fail))
				t.Cleanup(func() {
					require.NoError(t, database.Callback().Create().Remove(callback))
					require.NoError(t, database.Callback().Update().Remove(callback))
				})
			}
			secret := "new-configuration-secret"
			if tc.secret != nil {
				secret = *tc.secret
			}
			response := postMultiKeyManage(t, rootID, request, secret)
			var result struct {
				Success bool   `json:"success"`
				Field   string `json:"error_field"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			assert.Equal(t, tc.field, result.Field)
			if tc.conflict {
				assert.Equal(t, http.StatusConflict, response.Code)
			}
			assert.Equal(t, tc.table != "", injected)
			assert.NotContains(t, response.Body.String(), "new-configuration-secret")
			after, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			entryAfter, err := model.ChannelKeyEntryByID(channel.Id, before.KeyEntryIDs[0])
			require.NoError(t, err)
			assert.Equal(t, *entryBefore, *entryAfter)
			assert.Equal(t, before.ChannelInfo, after.ChannelInfo)
			assert.Equal(t, before.Models, after.Models)
			var abilitiesAfter []model.Ability
			require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("model").Find(&abilitiesAfter).Error)
			assert.Equal(t, abilitiesBefore, abilitiesAfter)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, before.Key, cached.Key)
			assert.Equal(t, before.ChannelInfo, cached.ChannelInfo)
			var audits int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
			assert.Zero(t, audits)
		})
	}
}

// TestMultiKeyManageKeepsKeyScopesOnTheirKey proves that deleting a key in the
// middle does not move a model scope or a user binding onto a neighbour, and
// that the management actions read and write both of them (AC7).
func TestMultiKeyManageKeepsKeyScopesOnTheirKey(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	channel := &model.Channel{Name: "multi-key-scope", Type: 1, Key: "sk-one\nsk-two\nsk-three", Models: "manual-model,model-a,model-b,model-c", Group: "default",
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyModels: map[int][]string{0: {"model-a"}, 1: {"model-b"}, 2: {"model-c"}},
			MultiKeyUsers:  map[int]int{2: rootID}},
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })

	require.True(t, postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "delete_key", KeyIndex: common.GetPointer(1)}).Code == http.StatusOK)
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Equal(t, "sk-one\nsk-three", loaded.Key)
	require.Equal(t, 2, loaded.ChannelInfo.MultiKeySize)
	assert.Equal(t, map[int][]string{0: {"model-a"}, 1: {"model-c"}}, loaded.ChannelInfo.MultiKeyModels,
		"the scope must follow the key it was set on, not the old index")
	assert.Equal(t, map[int]int{1: rootID}, loaded.ChannelInfo.MultiKeyUsers)

	// The moved scope really decides the key used for that model.
	key, index, apiErr := loaded.GetNextEnabledKeyFor("model-c", 0)
	require.Nil(t, apiErr)
	assert.Equal(t, 1, index)
	assert.Equal(t, "sk-three", key)

	recorder := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status", Page: 1, PageSize: 50})
	var listResult struct {
		Success bool `json:"success"`
		Data    struct {
			Keys []KeyStatus `json:"keys"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &listResult))
	require.True(t, listResult.Success, recorder.Body.String())
	require.Len(t, listResult.Data.Keys, 2)
	assert.Equal(t, []string{"model-a"}, listResult.Data.Keys[0].Models)
	assert.Equal(t, 0, listResult.Data.Keys[0].UserId)
	assert.Empty(t, listResult.Data.Keys[0].Username)
	assert.Equal(t, []string{"model-c"}, listResult.Data.Keys[1].Models)
	assert.Equal(t, rootID, listResult.Data.Keys[1].UserId)
	assert.Equal(t, "channel-create-review-root", listResult.Data.Keys[1].Username)

	added := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_models", KeyIndex: common.GetPointer(0), Models: []string{"model-a", " model-new ", "model-new", " "}})
	require.Equal(t, http.StatusOK, added.Code, added.Body.String())
	var addedResult struct {
		Success bool `json:"success"`
		Data    struct {
			ChannelModels []string `json:"channel_models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(added.Body.Bytes(), &addedResult))
	require.True(t, addedResult.Success, added.Body.String())
	assert.Equal(t, []string{"manual-model", "model-a", "model-b", "model-c", "model-new"}, addedResult.Data.ChannelModels)
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "manual-model,model-a,model-b,model-c,model-new", loaded.Models, "saving one key adds normalized models without deleting or reordering the manual catalog")
	assert.Equal(t, map[int][]string{0: {"model-a", "model-new"}, 1: {"model-c"}}, loaded.ChannelInfo.MultiKeyModels)
	assert.Equal(t, map[int]int{1: rootID}, loaded.ChannelInfo.MultiKeyUsers)

	require.True(t, postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_models", KeyIndex: common.GetPointer(1), Models: []string{"model-a", "model-b"}}).Code == http.StatusOK)
	require.True(t, postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_user", KeyIndex: common.GetPointer(0), UserId: common.GetPointer(rootID)}).Code == http.StatusOK)
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, map[int][]string{0: {"model-a", "model-new"}, 1: {"model-a", "model-b"}}, loaded.ChannelInfo.MultiKeyModels)
	assert.Equal(t, map[int]int{0: rootID, 1: rootID}, loaded.ChannelInfo.MultiKeyUsers)

	require.True(t, postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_models", KeyIndex: common.GetPointer(1), Models: []string{}}).Code == http.StatusOK)
	require.True(t, postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_user", KeyIndex: common.GetPointer(1), UserId: common.GetPointer(0)}).Code == http.StatusOK)
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, map[int][]string{0: {"model-a", "model-new"}}, loaded.ChannelInfo.MultiKeyModels)
	assert.Equal(t, map[int]int{0: rootID}, loaded.ChannelInfo.MultiKeyUsers)
	assert.Equal(t, "manual-model,model-a,model-b,model-c,model-new", loaded.Models, "clearing a key scope never shrinks the channel catalog")
}

// Raw JSON keeps the R36 regression executable before the new request fields exist.
func postKeyConcurrencyGroupAction(t *testing.T, userID int, request map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := common.Marshal(request)
	require.NoError(t, err)
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Set("id", userID)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	ManageMultiKeys(c)
	return response
}

// setupKeyGroupRedis is an explicit telemetry/admission fixture, independent
// of channel-create's cache-disabled SQL fixture. CI additionally uses real Redis.
func setupKeyGroupRedis(t *testing.T) {
	t.Helper()
	address := ""
	server := miniredis.RunT(t)
	address = server.Addr()
	client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	require.NoError(t, client.HSet(t.Context(), "new-api:capacity:{leases}:epoch:v3", "run_id", "", "ready_at", 0).Err())
	t.Cleanup(func() { common.RDB, common.RedisEnabled = oldClient, oldEnabled; assert.NoError(t, client.Close()) })
}

func TestMultiKeyConcurrencyGroupsManageStableAssignments(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	setupKeyGroupRedis(t)
	common.MemoryCacheEnabled = true
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "duplicate\nduplicate\nthird\nfourth\nfifth\nsixth", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 6}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	type groupView struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Limit    int    `json:"max_concurrent_requests"`
		Assigned int    `json:"assigned_keys"`
		Current  *int   `json:"current"`
	}
	type keyView struct {
		ID      string `json:"id"`
		Rev     int64  `json:"rev"`
		GroupID string `json:"concurrency_group_id"`
		Limit   *int   `json:"max_concurrent_requests"`
	}
	type snapshot struct {
		Revision int64       `json:"revision"`
		Keys     []keyView   `json:"keys"`
		Groups   []groupView `json:"concurrency_groups"`
	}
	read := func() snapshot {
		t.Helper()
		response := postKeyConcurrencyGroupAction(t, rootID, map[string]any{"channel_id": channel.Id, "action": "get_key_status"})
		var result struct {
			Success bool
			Data    snapshot
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		return result.Data
	}
	before := read()
	for index, limit := range map[int]int{0: 0, 5: 3} {
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_concurrency", KeyEntryID: before.Keys[index].ID, ExpectedRev: &before.Keys[index].Rev, MaxConcurrentRequests: []byte(strconv.Itoa(limit))})
		var result struct{ Success bool }
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
	}
	groupIDs := make([]string, 0, 2)
	for _, name := range []string{"A", "B"} {
		current := read()
		request := map[string]any{"channel_id": channel.Id, "action": "create_concurrency_group", "expected_revision": current.Revision, "name": name, "max_concurrent_requests": 10}
		response := postKeyConcurrencyGroupAction(t, rootID, request)
		var result struct {
			Success bool
			Data    struct {
				GroupID string `json:"group_id"`
			}
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		require.NotEmpty(t, result.Data.GroupID)
		groupIDs = append(groupIDs, result.Data.GroupID)
		stale := postKeyConcurrencyGroupAction(t, rootID, request)
		assert.Equal(t, http.StatusConflict, stale.Code, "group creation uses the allocation-set revision")
	}
	for index := range 5 {
		current := read()
		groupIndex := 0
		if index >= 2 {
			groupIndex = 1
		}
		response := postKeyConcurrencyGroupAction(t, rootID, map[string]any{"channel_id": channel.Id, "action": "set_key_concurrency_group", "expected_revision": current.Revision, "key_entry_id": current.Keys[index].ID, "expected_rev": current.Keys[index].Rev, "concurrency_group_id": groupIDs[groupIndex]})
		var result struct{ Success bool }
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
	}
	assigned := read()
	require.Len(t, assigned.Groups, 2)
	assert.Equal(t, 2, assigned.Groups[0].Assigned)
	assert.Equal(t, 3, assigned.Groups[1].Assigned)
	assert.Equal(t, common.GetPointer(0), assigned.Keys[0].Limit, "group membership preserves explicit unlimited fallback")
	assert.Equal(t, common.GetPointer(3), assigned.Keys[5].Limit)
	assert.Empty(t, assigned.Keys[5].GroupID)
	loadedForCapacity, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	var held []*service.ChannelCapacityLease
	t.Cleanup(func() {
		for _, lease := range held {
			lease.Release()
		}
		require.NoError(t, service.FlushChannelCapacityDrains(context.Background()))
	})
	for _, position := range []int{0, 1, 2} {
		allocation, ok := loadedForCapacity.ChannelAllocationByPosition(position)
		require.True(t, ok)
		lease, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
		require.Nil(t, apiErr)
		held = append(held, lease)
	}
	live := read()
	require.NotNil(t, live.Groups[0].Current)
	require.NotNil(t, live.Groups[1].Current)
	assert.Equal(t, 2, *live.Groups[0].Current, "the group sample includes both stable Keys")
	assert.Equal(t, 1, *live.Groups[1].Current)
	for _, lease := range held {
		lease.Release()
	}
	require.NoError(t, service.FlushChannelCapacityDrains(t.Context()))
	for _, group := range read().Groups {
		require.NotNil(t, group.Current)
		assert.Zero(t, *group.Current)
	}
	// Stable membership follows the second equal credential through reordering.
	order := slices.Clone(channel.KeyEntryIDStrings)
	order[0], order[1] = order[1], order[0]
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "reorder_keys", ExpectedRevision: &assigned.Revision, KeyEntryIDs: order})
	var result struct{ Success bool }
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	current := read()
	assert.Equal(t, order[0], current.Keys[0].ID)
	assert.Equal(t, groupIDs[0], current.Keys[0].GroupID)
	request := map[string]any{"channel_id": channel.Id, "action": "update_concurrency_group", "group_id": groupIDs[0], "expected_revision": current.Revision, "name": "Renamed A", "max_concurrent_requests": 4}
	response = postKeyConcurrencyGroupAction(t, rootID, request)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.Equal(t, http.StatusConflict, postKeyConcurrencyGroupAction(t, rootID, request).Code)
	current = read()
	assert.Equal(t, "Renamed A", current.Groups[0].Name)
	assert.Equal(t, 4, current.Groups[0].Limit)
	deleteRequest := map[string]any{"channel_id": channel.Id, "action": "delete_concurrency_group", "group_id": groupIDs[0], "expected_revision": current.Revision}
	response = postKeyConcurrencyGroupAction(t, rootID, deleteRequest)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.False(t, result.Success, "assigned Keys require explicit deletion confirmation")
	assert.Equal(t, current, read())
	deleteRequest["confirm_assigned"] = true
	response = postKeyConcurrencyGroupAction(t, rootID, deleteRequest)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	after := read()
	require.Len(t, after.Groups, 1)
	assert.Equal(t, groupIDs[1], after.Groups[0].ID)
	assert.Empty(t, after.Keys[0].GroupID)
	assert.Empty(t, after.Keys[1].GroupID)
	assert.Greater(t, after.Keys[0].Rev, current.Keys[0].Rev)
	assert.Equal(t, common.GetPointer(0), after.Keys[1].Limit)
	assert.Nil(t, after.Keys[0].Limit)
	assert.Equal(t, 3, after.Groups[0].Assigned)
	assert.False(t, model.ChannelBudgetsEnabled())
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	cached, err := model.CacheGetChannel(channel.Id)
	require.NoError(t, err)
	assert.Equal(t, stored.ChannelInfo, cached.ChannelInfo)
	// An explicit ordinary policy edit leaves the named pool, while retaining
	// the same allocation identity and the sibling's group.
	selectedKey := after.Keys[2]
	ordinary := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_concurrency", KeyEntryID: selectedKey.ID, ExpectedRev: &selectedKey.Rev, MaxConcurrentRequests: []byte("0")})
	require.NoError(t, common.Unmarshal(ordinary.Body.Bytes(), &result))
	require.True(t, result.Success, ordinary.Body.String())
	after = read()
	assert.Empty(t, after.Keys[2].GroupID)
	assert.Equal(t, common.GetPointer(0), after.Keys[2].Limit)
	assert.Equal(t, groupIDs[1], after.Keys[3].GroupID)
	assert.Equal(t, 2, after.Groups[0].Assigned)
	stored, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	// The existing channel copy assigns new stable Key IDs and keeps group
	// membership with those new allocations, without joining the source pools.
	copyResponse := httptest.NewRecorder()
	copyContext, _ := gin.CreateTestContext(copyResponse)
	copyContext.Set("id", rootID)
	copyContext.Set("role", common.RoleRootUser)
	copyContext.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
	copyContext.Request = httptest.NewRequest(http.MethodPost, "/api/channel/copy/"+strconv.Itoa(channel.Id), nil)
	CopyChannel(copyContext)
	var copied struct {
		Success bool
		Data    struct {
			ID int `json:"id"`
		}
	}
	require.NoError(t, common.Unmarshal(copyResponse.Body.Bytes(), &copied))
	require.True(t, copied.Success, copyResponse.Body.String())
	clone, err := model.GetChannelById(copied.Data.ID, true)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, clone.Delete()) })
	for position, id := range clone.KeyEntryIDs {
		assert.NotContains(t, stored.KeyEntryIDs, id)
		allocation, ok := clone.ChannelAllocationByPosition(position)
		require.True(t, ok)
		metadata, err := common.Marshal(clone.ChannelInfo)
		require.NoError(t, err)
		var projected struct {
			Membership map[string]int64 `json:"key_concurrency_groups"`
		}
		require.NoError(t, common.Unmarshal(metadata, &projected))
		wantGroup := after.Keys[position].GroupID
		actual := projected.Membership[strconv.FormatInt(allocation.EntryID, 10)]
		if wantGroup == "" {
			assert.Zero(t, actual)
		} else {
			assert.Equal(t, wantGroup, strconv.FormatInt(actual, 10))
		}
	}
	var audits []model.AuditEventOutbox
	require.NoError(t, model.DB.Find(&audits).Error)
	for _, audit := range audits {
		assert.NotContains(t, audit.ParamsJson, "duplicate")
		assert.NotContains(t, audit.ParamsJson, "Renamed A", "audit records identifiers and changed fields only")
	}
}

func TestMultiKeyConcurrencyGroupsEnforceRelayAndDiagnostics(t *testing.T) {
	rootID := setupChannelDiagnosticRequests(t)
	setupKeyGroupRedis(t)
	common.MemoryCacheEnabled = true
	var allocations []model.ChannelAllocation
	requests := make(chan channelDiagnosticWire, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Nine owners are held below. The real diagnostic owns the tenth slot;
		// another Key in that same group must still be refused here.
		extra, apiErr := service.AcquireAllocationChannelCapacity(r.Context(), allocations[0])
		if extra != nil {
			extra.Release()
		}
		assert.NotNil(t, apiErr)
		if apiErr != nil {
			assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
		}
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(channelDiagnosticChatReply))
	}))
	t.Cleanup(upstream.Close)
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "group-a-first\ngroup-a-second\ngroup-b-first", Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	for _, name := range []string{"A", "B"} {
		current, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		response := postKeyConcurrencyGroupAction(t, rootID, map[string]any{"channel_id": channel.Id, "action": "create_concurrency_group", "expected_revision": current.ChannelInfo.KeyEntryRevision, "name": name, "max_concurrent_requests": 10})
		var result struct {
			Success bool
			Data    struct {
				GroupID string `json:"group_id"`
			}
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		positions := []int{0, 1}
		if name == "B" {
			positions = []int{2}
		}
		for _, position := range positions {
			current, err = model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assigned := postKeyConcurrencyGroupAction(t, rootID, map[string]any{"channel_id": channel.Id, "action": "set_key_concurrency_group", "expected_revision": current.ChannelInfo.KeyEntryRevision, "key_entry_id": current.KeyEntryIDStrings[position], "expected_rev": current.KeyEntryRevisions[position], "concurrency_group_id": result.Data.GroupID})
			var success struct{ Success bool }
			require.NoError(t, common.Unmarshal(assigned.Body.Bytes(), &success))
			require.True(t, success.Success, assigned.Body.String())
		}
	}
	current, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	for position := range 3 {
		allocation, ok := current.ChannelAllocationByPosition(position)
		require.True(t, ok)
		allocations = append(allocations, allocation)
	}
	var held []*service.ChannelCapacityLease
	t.Cleanup(func() {
		for _, lease := range held {
			lease.Release()
		}
		require.NoError(t, service.FlushChannelCapacityDrains(context.Background()))
	})
	for index := range 10 {
		lease, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocations[index%2])
		require.Nil(t, apiErr)
		held = append(held, lease)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set("id", rootID)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	require.Nil(t, middleware.SetupContextForSelectedChannelExcluding(c, current, "gpt-4.1", current.KeyEntryIDs[1:]))
	_, sessionErr := service.AcquireSelectedChannelCapacity(t.Context(), c, channel.Id, current.GetSetting())
	require.NotNil(t, sessionErr, "selected WebSocket admission shares the same full group")
	assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, sessionErr.GetErrorCode())
	info := &relaycommon.RelayInfo{TokenGroup: "default", UsingGroup: "default", UserGroup: "default", OriginModelName: "gpt-4.1"}
	retry := &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "gpt-4.1", Retry: common.GetPointer(0)}
	selected, lease, apiErr := getChannelWithCapacity(c, info, retry)
	require.Nil(t, apiErr)
	require.NotNil(t, lease)
	held = append(held, lease)
	assert.Equal(t, channel.Id, selected.Id)
	allocation, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	require.True(t, ok)
	assert.Equal(t, allocations[2].EntryID, allocation.EntryID, "relay tries another group without retrying its full sibling")
	assert.Zero(t, retry.GetRetry())
	lease.Release()
	held[0].Release()
	result := testChannel(t.Context(), current, rootID, "gpt-4.1", "openai", false, 1)
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	wire := takeChannelDiagnostic(t, requests)
	assert.Equal(t, "Bearer group-a-second", wire.headers.Get("Authorization"))
	probe, err := runFingerprintProbe(t.Context(), current, rootID, "gpt-4.1", "openai", lmfp.Challenge{Prompt: "group capacity challenge", ExpectedCount: 3}, 300,
		service.FingerprintKeySelection{EntryID: allocations[1].EntryID, Revision: allocations[1].Revision})
	require.NoError(t, err)
	assert.Equal(t, "12 34 56", probe.Text)
	wire = takeChannelDiagnostic(t, requests)
	assert.Equal(t, "Bearer group-a-second", wire.headers.Get("Authorization"))
	assert.Empty(t, requests)
	sample := service.ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
	require.NotNil(t, sample.Current)
	assert.Equal(t, 9, *sample.Current, "both diagnostics release their one group owner")
}

func TestMultiKeyConcurrencyGroupsRejectInvalidAndRollBack(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "one\ntwo", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	for _, action := range []string{"create_concurrency_group", "update_concurrency_group", "delete_concurrency_group", "set_key_concurrency_group"} {
		assert.True(t, multiKeyActionRequiresSensitiveWrite(action), action)
	}
	for _, tc := range []struct {
		name      string
		limit     any
		omitLimit bool
	}{
		{name: "", limit: 10}, {name: "   ", limit: 10}, {name: "nul\x00", limit: 10}, {name: strings.Repeat("界", 65), limit: 10},
		{name: "zero", limit: 0}, {name: "negative", limit: -1}, {name: "oversize", limit: 1000001}, {name: "fraction", limit: 1.5}, {name: "null", limit: nil}, {name: "missing", omitLimit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := map[string]any{"channel_id": channel.Id, "action": "create_concurrency_group", "expected_revision": channel.ChannelInfo.KeyEntryRevision, "name": tc.name}
			if !tc.omitLimit {
				request["max_concurrent_requests"] = tc.limit
			}
			response := postKeyConcurrencyGroupAction(t, rootID, request)
			var result struct{ Success bool }
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, channel.ChannelInfo, stored.ChannelInfo)
		})
	}
	const callback = "test:r36-group-audit-failure"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(gorm.ErrInvalidDB)
		}
	}))
	response := postKeyConcurrencyGroupAction(t, rootID, map[string]any{"channel_id": channel.Id, "action": "create_concurrency_group", "expected_revision": channel.ChannelInfo.KeyEntryRevision, "name": "Rollback", "max_concurrent_requests": 10})
	require.NoError(t, model.DB.Callback().Create().Remove(callback))
	var result struct{ Success bool }
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.False(t, result.Success)
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, channel.ChannelInfo, stored.ChannelInfo)
	var audits int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
	assert.Zero(t, audits)
	// Create one real group, then exercise unknown/duplicate/stale identities
	// and server-side permission enforcement against an unchanged snapshot.
	created := postKeyConcurrencyGroupAction(t, rootID, map[string]any{"channel_id": channel.Id, "action": "create_concurrency_group", "expected_revision": channel.ChannelInfo.KeyEntryRevision, "name": "A", "max_concurrent_requests": 10})
	var creation struct {
		Success bool
		Data    struct {
			GroupID string `json:"group_id"`
		}
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &creation))
	require.True(t, creation.Success, created.Body.String())
	baseline, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	for _, request := range []map[string]any{
		{"action": "create_concurrency_group", "name": "A", "max_concurrent_requests": 10},
		{"action": "update_concurrency_group", "group_id": "99999", "name": "Unknown", "max_concurrent_requests": 10},
		{"action": "delete_concurrency_group", "group_id": "01"},
		{"action": "set_key_concurrency_group", "key_entry_id": baseline.KeyEntryIDStrings[0], "expected_rev": baseline.KeyEntryRevisions[0]},
		{"action": "set_key_concurrency_group", "key_entry_id": baseline.KeyEntryIDStrings[0], "expected_rev": baseline.KeyEntryRevisions[0], "concurrency_group_id": nil},
		{"action": "set_key_concurrency_group", "key_entry_id": baseline.KeyEntryIDStrings[0], "expected_rev": baseline.KeyEntryRevisions[0], "concurrency_group_id": "99999"},
		{"action": "set_key_concurrency_group", "key_entry_id": "0" + baseline.KeyEntryIDStrings[0], "expected_rev": baseline.KeyEntryRevisions[0], "concurrency_group_id": creation.Data.GroupID},
		{"action": "set_key_concurrency_group", "key_entry_id": baseline.KeyEntryIDStrings[0], "expected_rev": baseline.KeyEntryRevisions[0] + 1, "concurrency_group_id": creation.Data.GroupID},
		{"action": "set_key_concurrency_group", "key_entry_id": baseline.KeyEntryIDStrings[0], "expected_rev": baseline.KeyEntryRevisions[0], "key_index": 1, "concurrency_group_id": creation.Data.GroupID},
	} {
		request["channel_id"], request["expected_revision"] = channel.Id, baseline.ChannelInfo.KeyEntryRevision
		response := postKeyConcurrencyGroupAction(t, rootID, request)
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.False(t, result.Success, response.Body.String())
		unchanged, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, baseline.ChannelInfo, unchanged.ChannelInfo)
		assert.Equal(t, baseline.KeyEntryRevisions, unchanged.KeyEntryRevisions)
	}
	for _, action := range []string{"create_concurrency_group", "update_concurrency_group", "delete_concurrency_group", "set_key_concurrency_group"} {
		payload, err := common.Marshal(map[string]any{"channel_id": channel.Id, "action": action, "expected_revision": baseline.ChannelInfo.KeyEntryRevision, "name": "Forbidden", "max_concurrent_requests": 10, "group_id": creation.Data.GroupID, "concurrency_group_id": creation.Data.GroupID, "key_entry_id": baseline.KeyEntryIDStrings[0], "expected_rev": baseline.KeyEntryRevisions[0], "confirm_assigned": true})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(response)
		c.Set("id", rootID)
		c.Set("role", common.RoleRootUser)
		c.Set("access_token_id", 1)
		c.Set("access_token_scopes", []string{service.AccessTokenScopeOf(authz.ChannelOperate)})
		c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		ManageMultiKeys(c)
		assert.Equal(t, http.StatusForbidden, response.Code)
		unchanged, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, baseline.ChannelInfo, unchanged.ChannelInfo)
	}
}

func TestMultiKeyCapacityRevisionCannotBridgeAuthorizationABA(t *testing.T) {
	for _, change := range []string{"credential", "key status", "key models", "key owner", "key protocol", "channel status", "tag status", "channel models", "channel mapping", "channel group", "channel setting", "tag models"} {
		t.Run(change, func(t *testing.T) {
			rootID := setupChannelCreateTest(t)
			setupKeyGroupRedis(t)
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "capacity-aba-key", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, Tag: common.GetPointer(t.Name()),
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1}}
			channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			write := func(request map[string]any) {
				t.Helper()
				current, err := model.GetChannelById(channel.Id, true)
				require.NoError(t, err)
				request["channel_id"], request["expected_revision"] = current.Id, current.ChannelInfo.KeyEntryRevision
				request["key_entry_id"], request["expected_rev"] = current.KeyEntryIDStrings[0], current.KeyEntryRevisions[0]
				response := postKeyConcurrencyGroupAction(t, rootID, request)
				var result struct{ Success bool }
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				require.True(t, result.Success, response.Body.String())
			}
			write(map[string]any{"action": "set_key_concurrency", "max_concurrent_requests": 1})
			snapshot, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			original, ok := snapshot.ChannelAllocationByPosition(0)
			require.True(t, ok)
			// The capacity fence is a run of pin-compatible revisions. Capture the
			// attested interval before the ABA edit and prove it is live, otherwise
			// this fixture would be asserting a fence it never established.
			require.Equal(t, snapshot.ChannelInfo.CapacityRevisions[strconv.FormatInt(original.EntryID, 10)].Last, original.Revision,
				"the fixture needs one attested capacity interval before the ABA edit")
			write(map[string]any{"action": "set_key_concurrency", "max_concurrent_requests": 2})
			lease, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), original)
			require.Nil(t, apiErr, "an uninterrupted capacity interval accepts its base revision")
			lease.Release()
			healthSnapshot, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			healthSelection, ok := healthSnapshot.ChannelAllocationByPosition(0)
			require.True(t, ok)
			patch := func(field string, value any) {
				t.Helper()
				body, err := common.Marshal(map[string]any{"id": channel.Id, field: value})
				require.NoError(t, err)
				response := putUpdateChannel(t, rootID, common.RoleRootUser, string(body))
				var result struct{ Success bool }
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				require.True(t, result.Success, response.Body.String())
			}
			switch change {
			case "credential":
				for _, key := range []string{"capacity-aba-replacement", original.Key} {
					_, err := model.UpdateChannelLocked(channel.Id, func(current *model.Channel) error { current.Key = key; return nil })
					require.NoError(t, err)
				}
			case "key status":
				write(map[string]any{"action": "disable_key"})
				write(map[string]any{"action": "enable_key"})
			case "key models":
				write(map[string]any{"action": "set_key_models", "scope_mode": "allowlist", "models": []string{"m"}})
				write(map[string]any{"action": "set_key_models", "scope_mode": "all", "models": []string{}})
			case "key owner":
				write(map[string]any{"action": "set_key_user", "user_id": rootID})
				write(map[string]any{"action": "set_key_user", "user_id": 0})
			case "key protocol":
				write(map[string]any{"action": "set_key_protocol", "upstream_protocol": "responses"})
				write(map[string]any{"action": "set_key_protocol", "upstream_protocol": "inherit"})
			case "channel status":
				for _, status := range []int{common.ChannelStatusManuallyDisabled, common.ChannelStatusEnabled} {
					payload, err := common.Marshal(map[string]int{"status": status})
					require.NoError(t, err)
					response := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(response)
					c.Set("id", rootID)
					c.Set("role", common.RoleRootUser)
					c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
					c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/"+strconv.Itoa(channel.Id)+"/status", bytes.NewReader(payload))
					UpdateChannelStatus(c)
					var result struct{ Success bool }
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
					require.True(t, result.Success, response.Body.String())
				}
			case "tag status":
				require.NoError(t, model.DisableChannelByTag(channel.GetTag()))
				require.NoError(t, model.EnableChannelByTag(channel.GetTag()))
			case "channel models":
				patch("models", "other")
				patch("models", "m")
			case "channel mapping":
				patch("model_mapping", `{"m":"other"}`)
				patch("model_mapping", "")
			case "channel group":
				patch("group", "other")
				patch("group", "default")
			case "channel setting":
				patch("setting", `{"max_concurrent_requests":1,"supported_endpoints":["responses"]}`)
				patch("setting", `{"max_concurrent_requests":1}`)
			case "tag models":
				for _, models := range []string{"other", "m"} {
					require.NoError(t, model.EditChannelByTag(channel.GetTag(), nil, nil, &models, nil, nil, nil, nil, nil))
				}
			}
			beforeHealth, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			if strings.HasPrefix(change, "channel ") || strings.HasPrefix(change, "tag ") {
				assert.Equal(t, healthSelection.Revision, beforeHealth.KeyEntryRevisions[0], "channel ABA leaves the row CAS unchanged, so the health write needs its channel fence")
			}
			require.False(t, model.UpdateChannelAllocationStatus(t.Context(), healthSelection, common.ChannelStatusAutoDisabled, "delayed pre-ABA health failure"), "old health evidence cannot disable a currently reauthorized Key")
			afterHealth, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			assert.Equal(t, beforeHealth.ChannelInfo, afterHealth.ChannelInfo)
			assert.Equal(t, beforeHealth.KeyEntryRevisions, afterHealth.KeyEntryRevisions)
			assert.Equal(t, common.ChannelStatusEnabled, afterHealth.Status)
			write(map[string]any{"action": "set_key_concurrency", "max_concurrent_requests": 3})
			stale, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), original)
			if stale != nil {
				stale.Release()
			}
			require.NotNil(t, apiErr, "restoring the old authorization values cannot bridge the intervening edit")
			assert.ErrorIs(t, apiErr, model.ErrChannelKeyEntryRevisionStale)
			conflict := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_concurrency", KeyEntryID: snapshot.KeyEntryIDStrings[0], ExpectedRev: &original.Revision, MaxConcurrentRequests: []byte("4")})
			assert.Equal(t, http.StatusConflict, conflict.Code, "capacity compatibility never relaxes administrator CAS")
			current, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			allocation, ok := current.ChannelAllocationByPosition(0)
			require.True(t, ok)
			fresh, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.Nil(t, apiErr, "a fresh authorized selection remains usable")
			fresh.Release()
			require.True(t, model.UpdateChannelAllocationStatus(t.Context(), allocation, common.ChannelStatusAutoDisabled, "fresh health failure"), "fresh health evidence keeps its existing status transition")
			disabled, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			recovery, ok := disabled.ChannelAllocationByPosition(0)
			require.True(t, ok)
			require.True(t, model.UpdateChannelAllocationStatus(t.Context(), recovery, common.ChannelStatusEnabled, ""))
			recovered, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			assert.Equal(t, common.ChannelStatusEnabled, recovered.Status)
		})
	}
}

func TestMultiKeyHealthCallbackRejectsChannelAuthorizationABA(t *testing.T) {
	for _, field := range []string{"models", "group", "proxy", "status"} {
		t.Run(field, func(t *testing.T) {
			setupChannelCreateTest(t)
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "health-aba-key", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1}}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			old, ok := channel.ChannelAllocationByPosition(0)
			require.True(t, ok)
			for _, restore := range []bool{false, true} {
				_, err := model.UpdateChannelConfigAtomic(channel.Id, model.ChannelConfigEdit{Apply: func(_ *model.Channel, current *model.Channel) error {
					switch field {
					case "models":
						current.Models = "other"
						if restore {
							current.Models = "m"
						}
					case "group":
						current.Group = "other"
						if restore {
							current.Group = "default"
						}
					case "proxy":
						settings := current.GetSetting()
						settings.Proxy = "http://127.0.0.1:1"
						if restore {
							settings.Proxy = ""
						}
						current.SetSetting(settings)
					case "status":
						current.Status = common.ChannelStatusManuallyDisabled
						if restore {
							current.Status = common.ChannelStatusEnabled
						}
					}
					return nil
				}})
				require.NoError(t, err)
			}
			current, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			assert.Equal(t, old.Revision, current.KeyEntryRevisions[0])
			require.False(t, model.UpdateChannelAllocationStatus(t.Context(), old, common.ChannelStatusAutoDisabled, "delayed health failure"), "channel authorization ABA fences delayed health even with an unchanged row revision")
			after, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			assert.Equal(t, current.ChannelInfo, after.ChannelInfo)
			assert.Equal(t, common.ChannelStatusEnabled, after.Status)
			fresh, ok := after.ChannelAllocationByPosition(0)
			require.True(t, ok)
			require.True(t, model.UpdateChannelAllocationStatus(t.Context(), fresh, common.ChannelStatusAutoDisabled, "fresh health failure"))
			stored, err := model.ChannelKeyEntryByID(channel.Id, old.EntryID)
			require.NoError(t, err)
			assert.Equal(t, common.ChannelStatusAutoDisabled, stored.Status)
			assert.Equal(t, "fresh health failure", stored.DisabledReason)
		})
	}
}

func readChannelPinStateForTest(t *testing.T, channelID int) (int64, map[string][2]int64) {
	t.Helper()
	var raw string
	require.NoError(t, model.DB.Model(&model.Channel{}).Select("channel_info").Where("id = ?", channelID).Row().Scan(&raw))
	var document struct {
		Epoch  int64 `json:"authorization_epoch,string"`
		Ranges map[string]struct {
			Base int64 `json:"base,string"`
			Last int64 `json:"last,string"`
		} `json:"capacity_revisions"`
	}
	require.NoError(t, common.UnmarshalJsonStr(raw, &document))
	ranges := make(map[string][2]int64, len(document.Ranges))
	for id, interval := range document.Ranges {
		ranges[id] = [2]int64{interval.Base, interval.Last}
	}
	return document.Epoch, ranges
}

func TestMultiKeyPinStateIsServerOwnedAndCopiesStartFresh(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	payload := `{"mode":"multi_to_single","multi_key_mode":"random","channel":{"name":"server-owned-pin","type":1,"key":"pin-one\npin-two","models":"m","group":"default","channel_info":{"authorization_epoch":"9223372036854775807","capacity_revisions":{"1":{"base":"1","last":"9223372036854775807"}}}}}`
	created := postAddChannel(t, rootID, common.RoleRootUser, payload)
	var result struct {
		Success bool
		Data    struct {
			ID int `json:"id"`
		}
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &result))
	require.True(t, result.Success, created.Body.String())
	channelID := result.Data.ID
	t.Cleanup(func() { require.NoError(t, (&model.Channel{Id: channelID}).Delete()) })
	epoch, ranges := readChannelPinStateForTest(t, channelID)
	assert.Zero(t, epoch, "client creation metadata cannot author an authorization fence")
	assert.Empty(t, ranges)
	for _, models := range []string{"other", "m"} {
		response := putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"models":%q}`, channelID, models))
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
	}
	current, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channelID)
	require.NoError(t, err)
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channelID, Action: "set_key_concurrency", KeyEntryID: current.KeyEntryIDStrings[0], ExpectedRev: &current.KeyEntryRevisions[0], MaxConcurrentRequests: []byte("2")})
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	beforeEpoch, beforeRanges := readChannelPinStateForTest(t, channelID)
	assert.EqualValues(t, 2, beforeEpoch)
	require.NotEmpty(t, beforeRanges)
	response = putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"name":"safe display edit","channel_info":{"authorization_epoch":"0","capacity_revisions":{"%s":{"base":"1","last":"9223372036854775807"}}}}`, channelID, current.KeyEntryIDStrings[0]))
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	epoch, ranges = readChannelPinStateForTest(t, channelID)
	assert.Equal(t, beforeEpoch, epoch, "a client cannot roll back the locked server epoch")
	assert.Equal(t, beforeRanges, ranges, "a client cannot manufacture a pin-compatible interval")
	copied := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(copied)
	c.Set("id", rootID)
	c.Set("role", common.RoleRootUser)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channelID)}}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/copy/"+strconv.Itoa(channelID), nil)
	CopyChannel(c)
	require.NoError(t, common.Unmarshal(copied.Body.Bytes(), &result))
	require.True(t, result.Success, copied.Body.String())
	copyID := result.Data.ID
	t.Cleanup(func() { require.NoError(t, (&model.Channel{Id: copyID}).Delete()) })
	clone, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), copyID)
	require.NoError(t, err)
	epoch, ranges = readChannelPinStateForTest(t, copyID)
	assert.Zero(t, epoch)
	assert.Empty(t, ranges)
	assert.NotEqual(t, channelID, copyID)
	for _, id := range clone.KeyEntryIDs {
		assert.NotContains(t, current.KeyEntryIDs, id)
	}
	epoch, ranges = readChannelPinStateForTest(t, channelID)
	assert.Equal(t, beforeEpoch, epoch)
	assert.Equal(t, beforeRanges, ranges, "copying never mutates the source's pin state")
	current, err = model.ReadChannelKeyEntriesSnapshot(t.Context(), channelID)
	require.NoError(t, err)
	order := slices.Clone(current.KeyEntryIDStrings)
	slices.Reverse(order)
	response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channelID, Action: "reorder_keys", ExpectedRevision: &current.ChannelInfo.KeyEntryRevision, KeyEntryIDs: order})
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	_, ranges = readChannelPinStateForTest(t, channelID)
	assert.Equal(t, beforeRanges, ranges, "pin continuity follows stable identities through reordering")
	current, err = model.ReadChannelKeyEntriesSnapshot(t.Context(), channelID)
	require.NoError(t, err)
	position := slices.Index(current.KeyEntryIDStrings, order[1])
	response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channelID, Action: "delete_key", KeyEntryID: order[1], ExpectedRev: &current.KeyEntryRevisions[position]})
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	_, ranges = readChannelPinStateForTest(t, channelID)
	assert.NotContains(t, ranges, order[1], "retired allocation continuity cannot be reused by a new identity")
}

func TestMultiKeyPinRevisionOverflowRollsBackStateAndAudit(t *testing.T) {
	for _, overflow := range []string{"authorization", "allocation", "list"} {
		t.Run(overflow, func(t *testing.T) {
			rootID := setupChannelCreateTest(t)
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "overflow-key", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1}}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() {
				if overflow == "allocation" {
					assert.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("channel_id = ?", channel.Id).UpdateColumn("config_revision", 1).Error)
				}
				require.NoError(t, channel.Delete())
			})
			if overflow == "authorization" || overflow == "list" {
				raw, err := common.Marshal(channel.ChannelInfo)
				require.NoError(t, err)
				var document map[string]any
				require.NoError(t, common.Unmarshal(raw, &document))
				if overflow == "authorization" {
					document["authorization_epoch"] = "9223372036854775807"
				} else {
					document["key_entry_revision"] = int64(9223372036854775807)
				}
				raw, err = common.Marshal(document)
				require.NoError(t, err)
				require.NoError(t, model.DB.Model(channel).UpdateColumn("channel_info", string(raw)).Error)
			} else {
				require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[0]).UpdateColumn("config_revision", int64(9223372036854775807)).Error)
			}
			before, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			var auditsBefore int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&auditsBefore).Error)
			if overflow == "allocation" {
				for _, action := range []string{"disable_key", "set_key_name"} {
					response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: action, KeyEntryID: before.KeyEntryIDStrings[0], ExpectedRev: &before.KeyEntryRevisions[0], Name: common.GetPointer("must roll back")})
					var result struct{ Success bool }
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
					assert.False(t, result.Success, "both security and pin-compatible revisions fail closed on overflow")
				}
			}
			var response *httptest.ResponseRecorder
			if overflow == "authorization" {
				response = putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"models":"changed"}`, channel.Id))
			} else {
				response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_name", KeyEntryID: before.KeyEntryIDStrings[0], ExpectedRev: &before.KeyEntryRevisions[0], Name: common.GetPointer("must roll back")})
			}
			var rejected struct{ Success bool }
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rejected))
			assert.False(t, rejected.Success, response.Body.String())
			after, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
			require.NoError(t, err)
			assert.Equal(t, before.ChannelInfo, after.ChannelInfo)
			assert.Equal(t, before.Models, after.Models)
			assert.Equal(t, before.KeyEntryRevisions, after.KeyEntryRevisions)
			assert.Equal(t, before.KeyEntryNames, after.KeyEntryNames)
			var auditsAfter int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&auditsAfter).Error)
			assert.Equal(t, auditsBefore, auditsAfter, "overflow cannot commit a success audit or a partial edit")
		})
	}
}

// channelPinWriterPool gives competing writers distinct real connections while
// observing their transaction entry. It does not replace SQL or row locking.
type channelPinWriterPool struct {
	*sql.DB
	connections chan *sql.Conn
	started     atomic.Int32
}

type channelPinWriterTx struct {
	*sql.Tx
	connection *sql.Conn
}

func (p *channelPinWriterPool) BeginTx(ctx context.Context, options *sql.TxOptions) (gorm.ConnPool, error) {
	connection, err := p.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if p.started.Add(1) <= 2 {
		select {
		case p.connections <- connection:
		case <-ctx.Done():
			connection.Close()
			return nil, ctx.Err()
		}
	}
	tx, err := connection.BeginTx(ctx, options)
	if err != nil {
		connection.Close()
		return nil, err
	}
	return &channelPinWriterTx{Tx: tx, connection: connection}, nil
}

func (tx *channelPinWriterTx) Commit() error   { defer tx.connection.Close(); return tx.Tx.Commit() }
func (tx *channelPinWriterTx) Rollback() error { defer tx.connection.Close(); return tx.Tx.Rollback() }

func TestMultiKeyAuthorizationEpochSerializesDifferentConnectionWriters(t *testing.T) {
	setupChannelCreateTest(t)
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "concurrent-pin-key", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	sqlDB, err := model.DB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(4)
	pool := &channelPinWriterPool{DB: sqlDB, connections: make(chan *sql.Conn, 2)}
	originalDB := model.DB
	wrapped := originalDB.Session(&gorm.Session{NewDB: true, Initialized: true})
	wrapped.ConnPool, wrapped.Statement.ConnPool = pool, pool
	model.DB = wrapped.Session(&gorm.Session{NewDB: true})
	t.Cleanup(func() { model.DB = originalDB })
	entered, release := make(chan struct{}), make(chan struct{})
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	firstExited, secondExited := make(chan struct{}), make(chan struct{})
	secondStarted := false
	var released atomic.Bool
	t.Cleanup(func() {
		if released.CompareAndSwap(false, true) {
			close(release)
		}
		select {
		case <-firstExited:
		case <-time.After(3 * time.Second):
			t.Error("configuration writer cleanup did not finish")
		}
		if secondStarted {
			select {
			case <-secondExited:
			case <-time.After(3 * time.Second):
				t.Error("status writer cleanup did not finish")
			}
		}
	})
	go func() {
		defer close(firstExited)
		_, err := model.UpdateChannelConfigAtomic(channel.Id, model.ChannelConfigEdit{Apply: func(_ *model.Channel, current *model.Channel) error {
			close(entered)
			<-release
			current.Models = "m,other"
			return nil
		}})
		firstDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		require.FailNow(t, "first writer did not acquire its configuration snapshot")
	}
	secondStarted = true
	go func() {
		defer close(secondExited)
		_, err := model.UpdateChannelLocked(channel.Id, func(current *model.Channel) error { current.Status = common.ChannelStatusAutoDisabled; return nil })
		secondDone <- err
	}()
	var connections [2]*sql.Conn
	for i := range connections {
		select {
		case connections[i] = <-pool.connections:
		case <-time.After(3 * time.Second):
			require.FailNow(t, "competing writer did not acquire its independent SQL connection")
		}
	}
	assert.NotSame(t, connections[0], connections[1])
	if released.CompareAndSwap(false, true) {
		close(release)
	}
	select {
	case err := <-firstDone:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		require.FailNow(t, "configuration writer did not finish")
	}
	select {
	case err := <-secondDone:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		require.FailNow(t, "status writer did not finish")
	}
	model.DB = originalDB
	current, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
	require.NoError(t, err)
	assert.Equal(t, "m,other", current.Models)
	assert.Equal(t, common.ChannelStatusAutoDisabled, current.Status)
	epoch, _ := readChannelPinStateForTest(t, channel.Id)
	assert.EqualValues(t, 2, epoch, "each locked writer advances the freshly committed epoch without losing the other change")
}

func TestMultiKeyCapacityQueueRefreshesAfterRaiseMoveAndAuthorizationChange(t *testing.T) {
	for _, mutation := range []string{"raise", "move", "authorization ABA"} {
		t.Run(mutation, func(t *testing.T) {
			rootID := setupChannelCreateTest(t)
			setupKeyGroupRedis(t)
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "queued-config", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1}}
			channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			allocation, ok := channel.ChannelAllocationByPosition(0)
			require.True(t, ok)
			held, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.Nil(t, apiErr)
			t.Cleanup(held.Release)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			waiter := service.NewChannelWaiter(ctx, rootID)
			defer waiter.Close()
			type result struct {
				grant *service.ChannelWaitGrant
				err   *types.NewAPIError
			}
			// A pinned waiter owns no detached goroutine after its fixture ends,
			// including when a management/assertion boundary fails early.
			done := make(chan result, 1)
			exited := make(chan struct{})
			go func() {
				defer close(exited)
				grant, err := waiter.Wait(ctx, []service.ChannelWaitCandidate{{ChannelID: channel.Id, Settings: channel.GetSetting(), Allocation: allocation}})
				done <- result{grant: grant, err: err}
			}()
			t.Cleanup(func() {
				cancel()
				waiter.Close()
				select {
				case <-exited:
				case <-time.After(3 * time.Second):
					t.Error("queued configuration fixture did not finish its waiter")
				}
				select {
				case outcome := <-done:
					if outcome.grant != nil {
						outcome.grant.Lease.Release()
					}
				default:
				}
			})
			oldQueue := fmt.Sprintf("new-api:capacity:{leases}:queue:channel:%d:0", channel.Id)
			require.Eventually(t, func() bool { return common.RDB.ZCard(ctx, oldQueue).Val() == 1 }, 3*time.Second, 10*time.Millisecond, "the real request must queue before the management commit")
			members, err := common.RDB.ZRangeWithScores(ctx, oldQueue, 0, -1).Result()
			require.NoError(t, err)
			require.Len(t, members, 1)
			ticket := members[0].Member.(string)
			beforeDeadline, err := common.RDB.ZScore(ctx, "new-api:capacity:{leases}:wait:active", ticket).Result()
			require.NoError(t, err)
			if mutation == "authorization ABA" {
				for _, models := range []string{"other", "m"} {
					body, err := common.Marshal(map[string]any{"id": channel.Id, "models": models})
					require.NoError(t, err)
					response := putUpdateChannel(t, rootID, common.RoleRootUser, string(body))
					var saved struct{ Success bool }
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
					require.True(t, saved.Success, response.Body.String())
				}
			}
			current, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			request := map[string]any{"channel_id": channel.Id, "action": "set_key_concurrency", "expected_revision": current.ChannelInfo.KeyEntryRevision, "key_entry_id": current.KeyEntryIDStrings[0], "expected_rev": current.KeyEntryRevisions[0], "max_concurrent_requests": 2}
			if mutation == "raise" {
				// Keep the current default pool and raise its channel setting.
				body, err := common.Marshal(map[string]any{"id": channel.Id, "setting": `{"max_concurrent_requests":2}`})
				require.NoError(t, err)
				response := putUpdateChannel(t, rootID, common.RoleRootUser, string(body))
				var saved struct{ Success bool }
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
				require.True(t, saved.Success, response.Body.String())
			} else {
				response := postKeyConcurrencyGroupAction(t, rootID, request)
				var saved struct{ Success bool }
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
				require.True(t, saved.Success, response.Body.String())
			}
			select {
			case outcome := <-done:
				if outcome.grant != nil {
					t.Cleanup(outcome.grant.Lease.Release)
				}
				if mutation == "authorization ABA" {
					require.NotNil(t, outcome.err, "a stale FIFO head exits instead of renewing until 300 seconds")
					assert.ErrorIs(t, outcome.err, model.ErrChannelKeyEntryRevisionStale)
					assert.Nil(t, outcome.grant)
				} else {
					require.Nil(t, outcome.err, "queued capacity-only snapshots refresh before grant")
					require.NotNil(t, outcome.grant)
					assert.Equal(t, allocation.EntryID, outcome.grant.Allocation.EntryID)
					assert.NoError(t, held.Context().Err(), "old-pool work is not canceled")
					outcome.grant.Lease.Release()
				}
			case <-time.After(3 * time.Second):
				require.FailNow(t, "a configuration commit stranded the live FIFO head")
			}
			require.Eventually(t, func() bool {
				_, err := common.RDB.ZScore(ctx, "new-api:capacity:{leases}:wait:active", ticket).Result()
				return err == redis.Nil
			}, time.Second, 10*time.Millisecond)
			assert.Zero(t, common.RDB.ZCard(ctx, oldQueue).Val())
			assert.LessOrEqual(t, time.UnixMilli(int64(beforeDeadline)).Sub(time.Now()), 10*time.Second, "registration liveness is bounded by the original request deadline")
		})
	}
}

func TestMultiKeyConcurrencyFollowsStableAllocation(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "duplicate-concurrency\nduplicate-concurrency", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	target := channel.KeyEntryIDs[1]
	entryID := channel.KeyEntryIDStrings[1]
	loaded := channel
	for _, value := range []string{"3", "0", "null", "2"} {
		rev := loaded.KeyEntryRevisions[slices.Index(loaded.KeyEntryIDs, target)]
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_concurrency", KeyEntryID: entryID, ExpectedRev: &rev, MaxConcurrentRequests: []byte(value)})
		var result map[string]any
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.Equal(t, true, result["success"], response.Body.String())
		data := result["data"].(map[string]any)
		assert.Equal(t, entryID, data["key_entry_id"])
		assert.Equal(t, float64(rev+1), data["rev"])
		var err error
		loaded, err = model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		entry, err := model.ChannelKeyEntryByID(channel.Id, target)
		require.NoError(t, err)
		if value == "null" {
			assert.Nil(t, entry.MaxConcurrentRequests)
			assert.Nil(t, data["max_concurrent_requests"])
		} else {
			expected, err := strconv.Atoi(value)
			require.NoError(t, err)
			require.NotNil(t, entry.MaxConcurrentRequests)
			assert.Equal(t, expected, *entry.MaxConcurrentRequests)
			assert.Equal(t, float64(expected), data["max_concurrent_requests"])
		}
		assert.Equal(t, entry.MaxConcurrentRequests, loaded.KeyEntryConcurrentRequests[target])
		neighbor, err := model.ChannelKeyEntryByID(channel.Id, channel.KeyEntryIDs[0])
		require.NoError(t, err)
		assert.Nil(t, neighbor.MaxConcurrentRequests, "equal credential text never identifies the pool")
		stale := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_concurrency", KeyEntryID: entryID, ExpectedRev: &rev, MaxConcurrentRequests: []byte("7")})
		assert.Equal(t, http.StatusConflict, stale.Code)
	}
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "reorder_keys", ExpectedRevision: &loaded.ChannelInfo.KeyEntryRevision, KeyEntryIDs: []string{entryID, loaded.KeyEntryIDStrings[0]}})
	var result map[string]any
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.Equal(t, true, result["success"], response.Body.String())
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, target, loaded.KeyEntryIDs[0])
	assert.Equal(t, common.GetPointer(2), loaded.KeyEntryConcurrentRequests[target])
	selected := newSingleKeyChannel(loaded, loaded.GetKeys()[0], 0)
	allocation, ok := selected.ChannelAllocationByPosition(0)
	require.True(t, ok)
	assert.Equal(t, target, allocation.EntryID)
	assert.Equal(t, common.GetPointer(2), allocation.MaxConcurrentRequests)
	assert.Empty(t, newSingleKeyChannel(loaded, "ad-hoc").KeyEntryConcurrentRequests)
	list := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status"})
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &result))
	require.Equal(t, true, result["success"], list.Body.String())
	keys := result["data"].(map[string]any)["keys"].([]any)
	assert.Equal(t, float64(2), keys[0].(map[string]any)["max_concurrent_requests"])
	assert.Nil(t, keys[1].(map[string]any)["max_concurrent_requests"])
	cached, err := model.CacheGetChannel(channel.Id)
	require.NoError(t, err)
	assert.Equal(t, loaded.KeyEntryConcurrentRequests, cached.KeyEntryConcurrentRequests)
}

func TestMultiKeyConcurrencyRejectsInvalidAndRollsBack(t *testing.T) {
	assert.True(t, multiKeyActionRequiresSensitiveWrite("set_key_concurrency"))
	rootID := setupChannelCreateTest(t)
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "concurrency-one\nconcurrency-two", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	entryID := channel.KeyEntryIDStrings[0]
	rev := channel.KeyEntryRevisions[0]
	for _, invalid := range []string{"", "-1", "1000001", "1.5", "true", "[]", "{}", "\"3\""} {
		t.Run("value="+invalid, func(t *testing.T) {
			response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_concurrency", KeyEntryID: entryID, ExpectedRev: &rev, MaxConcurrentRequests: []byte(invalid)})
			var result map[string]any
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, false, result["success"], response.Body.String())
			entry, err := model.ChannelKeyEntryByID(channel.Id, channel.KeyEntryIDs[0])
			require.NoError(t, err)
			assert.Nil(t, entry.MaxConcurrentRequests)
			assert.Equal(t, rev, entry.ConfigRevision)
		})
	}
	const callback = "test:concurrency-audit-failure"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(gorm.ErrInvalidDB)
		}
	}))
	t.Cleanup(func() { require.NoError(t, model.DB.Callback().Create().Remove(callback)) })
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_concurrency", KeyEntryID: entryID, ExpectedRev: &rev, MaxConcurrentRequests: []byte("3")})
	var result map[string]any
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.Equal(t, false, result["success"])
	entry, err := model.ChannelKeyEntryByID(channel.Id, channel.KeyEntryIDs[0])
	require.NoError(t, err)
	assert.Nil(t, entry.MaxConcurrentRequests)
	assert.Equal(t, rev, entry.ConfigRevision)
}

func TestRetireChannelCapacityBootRequiresRootConfirmationAndFreshGeneration(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "retirement-key", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	const boot = "11111111-1111-4111-8111-111111111111"
	generation := int64(7)
	require.NoError(t, model.DB.Create(&model.ChannelCapacityPolicy{ChannelID: channel.Id, Generation: generation, Fingerprint: "old", PendingFingerprint: "new"}).Error)
	require.NoError(t, model.DB.Create(&model.ChannelCapacityParticipant{ChannelID: channel.Id, BootID: boot, Active: true}).Error)
	request := MultiKeyManageRequest{ChannelId: channel.Id, Action: "retire_capacity_boot", CapacityBootID: boot, ExpectedCapacityGeneration: &generation, ConfirmBootStopped: true}
	for _, tc := range []struct {
		name    string
		role    int
		scoped  bool
		request MultiKeyManageRequest
	}{
		{name: "ordinary user", role: common.RoleCommonUser, request: request},
		{name: "administrator is not root", role: common.RoleAdminUser, request: request},
		{name: "root PAT lacks sensitive scope", role: common.RoleRootUser, scoped: true, request: request},
		{name: "missing stopped confirmation", role: common.RoleRootUser, request: MultiKeyManageRequest{ChannelId: channel.Id, Action: request.Action, CapacityBootID: boot, ExpectedCapacityGeneration: &generation}},
		{name: "missing generation", role: common.RoleRootUser, request: MultiKeyManageRequest{ChannelId: channel.Id, Action: request.Action, CapacityBootID: boot, ConfirmBootStopped: true}},
		{name: "stale generation", role: common.RoleRootUser, request: MultiKeyManageRequest{ChannelId: channel.Id, Action: request.Action, CapacityBootID: boot, ExpectedCapacityGeneration: common.GetPointer(generation + 1), ConfirmBootStopped: true}},
		{name: "invalid boot", role: common.RoleRootUser, request: MultiKeyManageRequest{ChannelId: channel.Id, Action: request.Action, CapacityBootID: "invalid", ExpectedCapacityGeneration: &generation, ConfirmBootStopped: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := common.Marshal(tc.request)
			require.NoError(t, err)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Set("id", rootID)
			c.Set("role", tc.role)
			if tc.scoped {
				c.Set("access_token_id", 1)
				c.Set("access_token_scopes", []string{service.AccessTokenScopeOf(authz.ChannelOperate)})
			}
			c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			ManageMultiKeys(c)
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			var participant model.ChannelCapacityParticipant
			require.NoError(t, model.DB.Where("channel_id = ? AND boot_id = ?", channel.Id, boot).First(&participant).Error)
			assert.True(t, participant.Active)
			assert.False(t, participant.Retired)
			var audits int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
			assert.Zero(t, audits, "rejection must not create a successful retirement audit")
		})
	}
	const callback = "test:retirement-audit-failure"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(gorm.ErrInvalidDB)
		}
	}))
	failed := postMultiKeyManage(t, rootID, request)
	require.NoError(t, model.DB.Callback().Create().Remove(callback))
	var failedResult struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(failed.Body.Bytes(), &failedResult))
	assert.False(t, failedResult.Success)
	var participant model.ChannelCapacityParticipant
	require.NoError(t, model.DB.Where("channel_id = ? AND boot_id = ?", channel.Id, boot).First(&participant).Error)
	assert.True(t, participant.Active, "audit failure must roll back the retirement")
	assert.False(t, participant.Retired)
	response := postMultiKeyManage(t, rootID, request)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	require.NoError(t, model.DB.Where("channel_id = ? AND boot_id = ?", channel.Id, boot).First(&participant).Error)
	assert.False(t, participant.Active)
	assert.True(t, participant.Retired)
	replay := postMultiKeyManage(t, rootID, request)
	assert.Equal(t, http.StatusConflict, replay.Code)
	var audits int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
	assert.EqualValues(t, 1, audits, "only the committed retirement has a successful audit")
}

func TestMultiKeyNameFollowsStableAllocation(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	const credential = "name-duplicate-secret"
	const name = "  第二个凭据 🗝️\n保留空白  "
	const remark = "Independent allocation remark"
	for _, invalid := range []string{string([]byte{0xff}), strings.Repeat("界", 256), "nul\x00name"} {
		entry := model.ChannelKeyEntry{Name: "unchanged", Remark: remark}
		require.Error(t, entry.SetName(invalid))
		assert.Equal(t, "unchanged", entry.Name)
		assert.Equal(t, remark, entry.Remark)
	}
	for _, multi := range []bool{false, true} {
		t.Run(fmt.Sprintf("multi=%t", multi), func(t *testing.T) {
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI,
				Key: credential, Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
			if multi {
				channel.Key += "\n" + credential
				channel.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}
			}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			loaded, err := model.MutateChannelKeyEntries(t.Context(), channel.Id, channel.ChannelInfo.KeyEntryRevision, func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
				if err := entries[0].SetRemark(remark); err != nil {
					return nil, nil, err
				}
				entries[0].ConfigRevision++
				return entries, nil, nil
			})
			require.NoError(t, err)
			model.InitChannelCache()
			target := loaded.KeyEntryIDs[0]
			entryID := strconv.FormatInt(target, 10)
			staleRev := loaded.KeyEntryRevisions[0]
			for _, tc := range []struct {
				name         string
				action       string
				value        *string
				stale        bool
				missingID    bool
				missingRev   bool
				zeroRev      bool
				badID        bool
				mismatch     bool
				rejected     bool
				failureTable string
			}{
				{name: "set independent name", action: "set_key_name", value: common.GetPointer(name)},
				{name: "reorder keeps name", action: "reorder_keys"},
				{name: "clone keeps name with fresh allocation IDs", action: "copy_channel"},
				{name: "unrelated channel edit keeps name", action: "update_channel"},
				{name: "stale revision rejected", action: "set_key_name", value: common.GetPointer("stale"), stale: true, rejected: true},
				{name: "missing name rejected", action: "set_key_name", rejected: true},
				{name: "missing stable ID rejected", action: "set_key_name", value: common.GetPointer("missing ID"), missingID: true, rejected: true},
				{name: "missing revision rejected", action: "set_key_name", value: common.GetPointer("missing revision"), missingRev: true, rejected: true},
				{name: "nonpositive revision rejected", action: "set_key_name", value: common.GetPointer("zero revision"), zeroRev: true, rejected: true},
				{name: "noncanonical ID rejected", action: "set_key_name", value: common.GetPointer("invalid ID"), badID: true, rejected: true},
				{name: "mismatched index rejected", action: "set_key_name", value: common.GetPointer("wrong index"), mismatch: true, rejected: true},
				{name: "too long rejected", action: "set_key_name", value: common.GetPointer(strings.Repeat("界", 256)), rejected: true},
				{name: "NUL rejected", action: "set_key_name", value: common.GetPointer("nul\x00name"), rejected: true},
				{name: "audit failure rolls back", action: "set_key_name", value: common.GetPointer("audit rollback"), rejected: true, failureTable: "audit_event_outbox"},
				{name: "entry write failure rolls back", action: "set_key_name", value: common.GetPointer("entry rollback"), rejected: true, failureTable: "channel_key_entries"},
				{name: "255 Unicode characters preserved", action: "set_key_name", value: common.GetPointer(strings.Repeat("🗝", 255))},
				{name: "clear name", action: "set_key_name", value: common.GetPointer("")},
			} {
				if tc.action == "reorder_keys" && !multi {
					continue
				}
				t.Run(tc.name, func(t *testing.T) {
					position := slices.Index(loaded.KeyEntryIDs, target)
					require.GreaterOrEqual(t, position, 0)
					if tc.action == "copy_channel" {
						response := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(response)
						c.Set("id", rootID)
						c.Set("role", common.RoleRootUser)
						c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
						c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/copy/"+strconv.Itoa(channel.Id), nil)
						CopyChannel(c)
						var copied struct {
							Success bool `json:"success"`
							Data    struct {
								ID int `json:"id"`
							} `json:"data"`
						}
						require.NoError(t, common.Unmarshal(response.Body.Bytes(), &copied))
						require.True(t, copied.Success, response.Body.String())
						clone, err := model.GetChannelById(copied.Data.ID, true)
						require.NoError(t, err)
						t.Cleanup(func() { require.NoError(t, clone.Delete()) })
						require.Len(t, clone.KeyEntryIDs, len(loaded.KeyEntryIDs))
						for i, id := range clone.KeyEntryIDs {
							assert.NotContains(t, loaded.KeyEntryIDs, id)
							assert.Equal(t, loaded.KeyEntryNames[loaded.KeyEntryIDs[i]], clone.KeyEntryNames[id])
						}
						assert.Equal(t, name, clone.KeyEntryNames[clone.KeyEntryIDs[position]])
						assert.NotContains(t, response.Body.String(), credential)
						return
					}
					if tc.action == "update_channel" {
						response := putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"name":"renamed-channel"}`, channel.Id))
						var result struct {
							Success bool `json:"success"`
						}
						require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
						require.True(t, result.Success, response.Body.String())
						next, err := model.GetChannelById(channel.Id, true)
						require.NoError(t, err)
						assert.Equal(t, loaded.KeyEntryNames, next.KeyEntryNames)
						assert.Equal(t, loaded.KeyEntryRemarks, next.KeyEntryRemarks)
						assert.Equal(t, loaded.KeyEntryRevisions, next.KeyEntryRevisions)
						model.InitChannelCache()
						cached, err := model.CacheGetChannel(channel.Id)
						require.NoError(t, err)
						assert.Equal(t, name, cached.KeyEntryNames[target])
						loaded = next
						return
					}
					beforeName := loaded.KeyEntryNames[target]
					revision := loaded.KeyEntryRevisions[position]
					request := MultiKeyManageRequest{ChannelId: channel.Id, Action: tc.action, KeyEntryID: entryID, ExpectedRev: &revision, Name: tc.value}
					if tc.stale {
						request.ExpectedRev = &staleRev
					}
					if tc.missingID {
						request.KeyEntryID = ""
						request.KeyIndex = &position
					}
					if tc.missingRev {
						request.ExpectedRev = nil
					}
					if tc.zeroRev {
						request.ExpectedRev = common.GetPointer(int64(0))
					}
					if tc.badID {
						request.KeyEntryID = "0" + entryID
					}
					if tc.mismatch {
						request.KeyIndex = common.GetPointer(position + 1)
					}
					if tc.action == "reorder_keys" {
						request.ExpectedRevision = &loaded.ChannelInfo.KeyEntryRevision
						request.KeyEntryIDs = []string{loaded.KeyEntryIDStrings[1], entryID}
					}
					injected := false
					if tc.failureTable != "" {
						const callback = "test:name-save-failure"
						fail := func(tx *gorm.DB) {
							if tx.Statement.Table == tc.failureTable {
								injected = true
								_ = tx.AddError(gorm.ErrInvalidDB)
							}
						}
						require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, fail))
						require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, fail))
						t.Cleanup(func() {
							require.NoError(t, model.DB.Callback().Create().Remove(callback))
							require.NoError(t, model.DB.Callback().Update().Remove(callback))
						})
					}
					response := postMultiKeyManage(t, rootID, request)
					assert.Equal(t, tc.failureTable != "", injected)
					var result struct {
						Success bool `json:"success"`
						Data    struct {
							ID       string `json:"key_entry_id"`
							Rev      int64  `json:"rev"`
							Revision int64  `json:"revision"`
							Name     string `json:"name"`
						} `json:"data"`
					}
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
					if tc.action == "reorder_keys" {
						assert.Equal(t, http.StatusOK, response.Code)
					}
					require.Equal(t, !tc.rejected, result.Success, response.Body.String())
					assert.NotContains(t, response.Body.String(), credential)
					if tc.stale {
						assert.Equal(t, http.StatusConflict, response.Code)
					}
					next, err := model.GetChannelById(channel.Id, true)
					require.NoError(t, err)
					wantName := beforeName
					if tc.rejected {
						assert.Equal(t, loaded.KeyEntryRevisions, next.KeyEntryRevisions)
						assert.Equal(t, loaded.ChannelInfo.KeyEntryRevision, next.ChannelInfo.KeyEntryRevision)
					} else if tc.action == "set_key_name" {
						wantName = *tc.value
						assert.Equal(t, entryID, result.Data.ID)
						assert.Equal(t, revision+1, result.Data.Rev)
						assert.Equal(t, loaded.ChannelInfo.KeyEntryRevision+1, result.Data.Revision)
						assert.Equal(t, wantName, result.Data.Name)
					} else {
						assert.Equal(t, target, next.KeyEntryIDs[1])
					}
					assert.Equal(t, wantName, next.KeyEntryNames[target])
					assert.Equal(t, remark, next.KeyEntryRemarks[target])
					entry, err := model.ChannelKeyEntryByID(channel.Id, target)
					require.NoError(t, err)
					assert.Equal(t, wantName, entry.Name)
					assert.Equal(t, remark, entry.Remark)
					cached, err := model.CacheGetChannel(channel.Id)
					require.NoError(t, err)
					assert.Equal(t, next.KeyEntryNames, cached.KeyEntryNames)
					list := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status"})
					var status struct {
						Success bool                   `json:"success"`
						Data    MultiKeyStatusResponse `json:"data"`
					}
					require.NoError(t, common.Unmarshal(list.Body.Bytes(), &status))
					require.True(t, status.Success, list.Body.String())
					position = slices.Index(next.KeyEntryIDs, target)
					require.Len(t, status.Data.Keys, len(next.KeyEntryIDs))
					assert.Equal(t, entryID, status.Data.Keys[position].Id)
					assert.Equal(t, wantName, status.Data.Keys[position].Name)
					assert.Equal(t, remark, status.Data.Keys[position].Remark)
					selected := newSingleKeyChannel(next, credential, position)
					assert.Equal(t, map[int64]string{target: wantName}, selected.KeyEntryNames)
					assert.Empty(t, newSingleKeyChannel(next, "ad-hoc-credential").KeyEntryNames)
					if multi {
						neighbor := next.KeyEntryIDs[1-position]
						assert.Empty(t, next.KeyEntryNames[neighbor], "equal credentials retain independent names")
					}
					loaded = next
				})
			}
			var audits []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Find(&audits).Error)
			count := 0
			for _, audit := range audits {
				var params map[string]any
				require.NoError(t, common.UnmarshalJsonStr(audit.ParamsJson, &params))
				if params["action"] != "set_key_name" || params["entry_id"] != entryID {
					continue
				}
				count++
				assert.True(t, audit.Success)
				assert.Equal(t, []any{"name"}, params["fields"])
				assert.Contains(t, params, "rev")
				assert.Contains(t, params, "revision")
				assert.NotContains(t, params, "name", "audit records the field, not the submitted name")
				assert.NotContains(t, audit.ParamsJson, credential)
				assert.NotContains(t, audit.ParamsJson, name)
			}
			assert.Equal(t, 3, count, "only committed name changes enqueue success audits")
			assert.False(t, model.ChannelBudgetsEnabled(), "name edits do not require the quota ledger")
		})
	}
}

func TestMultiKeyRemarkFollowsStableAllocation(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	const credential = "remark-duplicate-secret"
	const mapping = `{"alias":"Mapped-Upstream"}`
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI,
		Key: credential + "\n" + credential + "\nremark-third-secret", Models: "alias,other", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3,
			MultiKeyModels: map[int][]string{1: {"Mapped-Upstream"}}, MultiKeyUsers: map[int]int{1: rootID},
			MultiKeyModelMappings: map[int]string{1: mapping}, MultiKeyUpstreamProtocols: map[int]string{1: "messages"}}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	target := channel.KeyEntryIDs[1]
	entryID := strconv.FormatInt(target, 10)
	revision := channel.KeyEntryRevisions[1]
	const remark = "  第二个相同凭据\n保留空白  "
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_remark", KeyEntryID: entryID, ExpectedRev: &revision, Remark: common.GetPointer(remark)})
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			ID       string `json:"key_entry_id"`
			Rev      int64  `json:"rev"`
			Revision int64  `json:"revision"`
			Remark   string `json:"remark"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.Equal(t, entryID, result.Data.ID)
	assert.Equal(t, revision+1, result.Data.Rev)
	assert.Equal(t, channel.ChannelInfo.KeyEntryRevision+1, result.Data.Revision)
	assert.Equal(t, remark, result.Data.Remark)
	assert.NotContains(t, response.Body.String(), credential)
	entry, err := model.ChannelKeyEntryByID(channel.Id, target)
	require.NoError(t, err)
	assert.Equal(t, remark, entry.Remark)
	assert.Equal(t, mapping, entry.ModelMapping)
	assert.Equal(t, "messages", entry.UpstreamProtocol)
	assert.Equal(t, rootID, entry.BoundUserId)
	assert.Equal(t, []string{"Mapped-Upstream"}, entry.KeyModels())
	neighbor, err := model.ChannelKeyEntryByID(channel.Id, channel.KeyEntryIDs[0])
	require.NoError(t, err)
	assert.Empty(t, neighbor.Remark, "equal credential text never identifies the remarked allocation")
	stale := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_remark", KeyEntryID: entryID, ExpectedRev: &revision, Remark: common.GetPointer("stale")})
	assert.Equal(t, http.StatusConflict, stale.Code)

	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	order := []string{entryID, loaded.KeyEntryIDStrings[2], loaded.KeyEntryIDStrings[0]}
	response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "reorder_keys", ExpectedRevision: &loaded.ChannelInfo.KeyEntryRevision, KeyEntryIDs: order})
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, target, loaded.KeyEntryIDs[0])
	assert.Equal(t, remark, loaded.KeyEntryRemarks[target])
	response = putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"name":"remark-renamed"}`, channel.Id))
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	cached, err := model.CacheGetChannel(channel.Id)
	require.NoError(t, err)
	assert.Equal(t, loaded.KeyEntryRemarks, cached.KeyEntryRemarks)
	assert.Equal(t, remark, cached.KeyEntryRemarks[target], "unrelated save and cache refresh preserve the stable remark")
	list := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status"})
	var status struct {
		Success bool                   `json:"success"`
		Data    MultiKeyStatusResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &status))
	require.True(t, status.Success, list.Body.String())
	require.Len(t, status.Data.Keys, 3)
	assert.Equal(t, entryID, status.Data.Keys[0].Id)
	assert.Equal(t, remark, status.Data.Keys[0].Remark)
	assert.Empty(t, status.Data.Keys[2].Remark)
	selected := newSingleKeyChannel(loaded, credential, 0)
	assert.Equal(t, map[int64]string{target: remark}, selected.KeyEntryRemarks)
	ephemeral := newSingleKeyChannel(loaded, "ad-hoc-credential")
	assert.Empty(t, ephemeral.KeyEntryRemarks)
	assert.Empty(t, ephemeral.KeyEntryIDs)

	for _, value := range []string{strings.Repeat("界", 255), ""} {
		revision = loaded.KeyEntryRevisions[0]
		response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_remark", KeyEntryID: entryID, ExpectedRev: &revision, Remark: &value})
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		assert.Equal(t, value, result.Data.Remark)
		assert.Equal(t, revision+1, result.Data.Rev)
		loaded, err = model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		entry, err = model.ChannelKeyEntryByID(channel.Id, target)
		require.NoError(t, err)
		assert.Equal(t, value, entry.Remark)
		assert.Equal(t, value, loaded.KeyEntryRemarks[target])
	}
	assert.False(t, model.ChannelBudgetsEnabled(), "remark edits do not require the quota ledger")
	var audits []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Find(&audits).Error)
	count := 0
	for _, audit := range audits {
		var params map[string]any
		require.NoError(t, common.UnmarshalJsonStr(audit.ParamsJson, &params))
		if params["action"] != "set_key_remark" {
			continue
		}
		count++
		assert.True(t, audit.Success)
		assert.Equal(t, entryID, params["entry_id"])
		assert.Equal(t, []any{"remark"}, params["fields"])
		assert.NotContains(t, params, "remark", "audit records the changed field, never its content")
		assert.NotContains(t, audit.ParamsJson, credential)
		assert.NotContains(t, audit.ParamsJson, remark)
	}
	assert.Equal(t, 3, count)
	t.Run("disabled reason metadata", testMultiKeyRemarkReasonPreservesStatusAndStableIdentity)
}

func testMultiKeyRemarkReasonPreservesStatusAndStableIdentity(t *testing.T) {
	for _, status := range []int{common.ChannelStatusEnabled, common.ChannelStatusManuallyDisabled, common.ChannelStatusAutoDisabled} {
		t.Run(fmt.Sprintf("status=%d", status), func(t *testing.T) {
			rootID := setupChannelCreateTest(t)
			common.MemoryCacheEnabled = true
			const credential = "r35-same-static-key"
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI,
				Key: credential + "\n" + credential, Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			targetID := channel.KeyEntryIDs[1]
			_, err := model.UpdateChannelKeyAllocations(channel.Id, channel.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
				entries[0].Status = common.ChannelStatusAutoDisabled
				entries[0].Remark = "sibling note"
				entries[0].DisabledReason = "sibling reason"
				entries[1].Status = status
				entries[1].Remark = "old note"
				if status != common.ChannelStatusEnabled {
					entries[1].DisabledReason = "old reason"
					entries[1].DisabledTime = 123
				}
				return entries, nil, nil
			})
			require.NoError(t, err)
			model.InitChannelCache()
			before, err := model.ChannelKeyEntryByID(channel.Id, targetID)
			require.NoError(t, err)
			neighbor, err := model.ChannelKeyEntryByID(channel.Id, channel.KeyEntryIDs[0])
			require.NoError(t, err)
			entryID := strconv.FormatInt(targetID, 10)
			// Raw JSON keeps the new contract executable on the baseline: an
			// ignored reason must fail its value assertion, not Go compilation.
			sendRemark := func(revision int64, note string, reason *string) *httptest.ResponseRecorder {
				t.Helper()
				request := map[string]any{"channel_id": channel.Id, "action": "set_key_remark", "key_entry_id": entryID, "expected_rev": revision, "remark": note}
				if reason != nil {
					request["reason"] = *reason
				}
				payload, err := common.Marshal(request)
				require.NoError(t, err)
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Set("id", rootID)
				c.Set("role", common.RoleRootUser)
				c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
				c.Request.Header.Set("Content-Type", "application/json")
				ManageMultiKeys(c)
				return recorder
			}
			const note = "R35 independent remark"
			reason := "R35 waiting for manual review " + strings.Repeat("界🗝", 256)
			response := sendRemark(before.ConfigRevision, note, common.GetPointer(reason))
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					ID     string `json:"key_entry_id"`
					Rev    int64  `json:"rev"`
					Remark string `json:"remark"`
					Reason string `json:"reason"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			if status == common.ChannelStatusEnabled {
				require.False(t, result.Success, "enabled Keys must reject a reason rather than discard it on projection")
				unchanged, err := model.ChannelKeyEntryByID(channel.Id, targetID)
				require.NoError(t, err)
				assert.Equal(t, before, unchanged, "the paired remark must not partially save")
				var audits int64
				require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
				assert.Zero(t, audits)
				response = sendRemark(before.ConfigRevision, note, common.GetPointer(""))
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				require.True(t, result.Success, response.Body.String())
				stored, err := model.ChannelKeyEntryByID(channel.Id, targetID)
				require.NoError(t, err)
				assert.Equal(t, note, stored.Remark)
				assert.Empty(t, stored.DisabledReason)
				assert.Equal(t, status, stored.Status)
				assert.Equal(t, before.DisabledTime, stored.DisabledTime)
				return
			}
			require.True(t, result.Success, response.Body.String())
			assert.Equal(t, entryID, result.Data.ID)
			assert.Equal(t, before.ConfigRevision+1, result.Data.Rev)
			assert.Equal(t, note, result.Data.Remark)
			assert.Equal(t, reason, result.Data.Reason, "the remark response returns the saved disable reason")
			stored, err := model.ChannelKeyEntryByID(channel.Id, targetID)
			require.NoError(t, err)
			assert.Equal(t, reason, stored.DisabledReason)
			assert.Equal(t, note, stored.Remark)
			assert.Equal(t, status, stored.Status, "reason metadata never enables or disables a Key")
			assert.Equal(t, before.DisabledTime, stored.DisabledTime)
			afterNeighbor, err := model.ChannelKeyEntryByID(channel.Id, neighbor.Id)
			require.NoError(t, err)
			assert.Equal(t, neighbor.Id, afterNeighbor.Id)
			assert.Equal(t, neighbor.ConfigRevision, afterNeighbor.ConfigRevision)
			assert.Equal(t, neighbor.Remark, afterNeighbor.Remark)
			assert.Equal(t, neighbor.DisabledReason, afterNeighbor.DisabledReason)
			assert.Equal(t, neighbor.Status, afterNeighbor.Status)
			assert.Equal(t, neighbor.DisabledTime, afterNeighbor.DisabledTime)
			loaded, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, common.ChannelStatusEnabled, loaded.Status)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, reason, cached.ChannelInfo.MultiKeyDisabledReason[1])
			list := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status"})
			var listing struct {
				Success bool                   `json:"success"`
				Data    MultiKeyStatusResponse `json:"data"`
			}
			require.NoError(t, common.Unmarshal(list.Body.Bytes(), &listing))
			require.True(t, listing.Success, list.Body.String())
			require.Len(t, listing.Data.Keys, 2)
			assert.Equal(t, status, listing.Data.Keys[1].Status)
			assert.Equal(t, reason, listing.Data.Keys[1].Reason)

			stale := sendRemark(before.ConfigRevision, "stale note", common.GetPointer("stale reason"))
			assert.Equal(t, http.StatusConflict, stale.Code)
			unchanged, err := model.ChannelKeyEntryByID(channel.Id, targetID)
			require.NoError(t, err)
			assert.Equal(t, stored, unchanged, "a stale paired edit cannot partially overwrite either field")
			response = sendRemark(stored.ConfigRevision, "remark-only update", nil)
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			stored, err = model.ChannelKeyEntryByID(channel.Id, targetID)
			require.NoError(t, err)
			assert.Equal(t, reason, stored.DisabledReason, "omitting reason preserves compatibility with existing clients")
			longReason := strings.Repeat("界", 21845)
			rejected := sendRemark(stored.ConfigRevision, "oversized paired note", common.GetPointer(longReason+"a"))
			require.NoError(t, common.Unmarshal(rejected.Body.Bytes(), &result))
			require.False(t, result.Success, rejected.Body.String())
			unchanged, err = model.ChannelKeyEntryByID(channel.Id, targetID)
			require.NoError(t, err)
			assert.Equal(t, stored, unchanged, "oversized reasons cannot partially save the remark")
			response = sendRemark(stored.ConfigRevision, "remark-only update", &longReason)
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			stored, err = model.ChannelKeyEntryByID(channel.Id, targetID)
			require.NoError(t, err)
			assert.Equal(t, longReason, stored.DisabledReason, "65,535 UTF-8 bytes must round-trip on every supported TEXT column")
			assert.Equal(t, status, stored.Status)
			response = sendRemark(stored.ConfigRevision, "remark-only update", common.GetPointer(""))
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			stored, err = model.ChannelKeyEntryByID(channel.Id, targetID)
			require.NoError(t, err)
			assert.Empty(t, stored.DisabledReason, "explicit empty reason clears only that field")
			assert.Equal(t, "remark-only update", stored.Remark)
			assert.Equal(t, status, stored.Status)
			assert.Equal(t, before.DisabledTime, stored.DisabledTime)

			var audits []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Order("id").Find(&audits).Error)
			count := 0
			for _, audit := range audits {
				var params map[string]any
				require.NoError(t, common.UnmarshalJsonStr(audit.ParamsJson, &params))
				if params["action"] != "set_key_remark" {
					continue
				}
				count++
				assert.Equal(t, entryID, params["entry_id"])
				assert.True(t, audit.Success)
				if count == 1 {
					assert.ElementsMatch(t, []any{"remark", "reason"}, params["fields"], "paired metadata edits audit both field names")
				}
				assert.NotContains(t, audit.ParamsJson, credential)
				assert.NotContains(t, audit.ParamsJson, note)
				assert.NotContains(t, audit.ParamsJson, reason)
				assert.NotContains(t, audit.ParamsJson, longReason)
				assert.NotContains(t, audit.ParamsJson, "stale reason")
			}
			assert.Equal(t, 4, count, "only committed metadata edits create success audits")
		})
	}
}

func TestMultiKeyRemarkRejectsInvalidAndRollsBack(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "remark-one\nremark-two", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled}}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	entryID := channel.KeyEntryIDStrings[0]
	rev := channel.KeyEntryRevisions[0]
	for _, invalid := range []string{string([]byte{0xff}), strings.Repeat("界", 256), "nul\x00remark"} {
		entry := model.ChannelKeyEntry{Remark: "unchanged"}
		require.Error(t, entry.SetRemark(invalid))
		assert.Equal(t, "unchanged", entry.Remark)
	}
	for _, tc := range []struct {
		name         string
		id           string
		rev          *int64
		remark       *string
		reason       *string
		index        *int
		failureTable string
	}{
		{name: "index only", rev: &rev, index: common.GetPointer(0), remark: common.GetPointer("note")},
		{name: "missing revision", id: entryID, remark: common.GetPointer("note")},
		{name: "zero revision", id: entryID, rev: common.GetPointer(int64(0)), remark: common.GetPointer("note")},
		{name: "stale revision", id: entryID, rev: common.GetPointer(rev + 1), remark: common.GetPointer("note")},
		{name: "noncanonical ID", id: "0" + entryID, rev: &rev, remark: common.GetPointer("note")},
		{name: "missing remark", id: entryID, rev: &rev},
		{name: "too long", id: entryID, rev: &rev, remark: common.GetPointer(strings.Repeat("界", 256))},
		{name: "NUL", id: entryID, rev: &rev, remark: common.GetPointer("nul\x00remark")},
		{name: "NUL reason", id: entryID, rev: &rev, remark: common.GetPointer("note"), reason: common.GetPointer("nul\x00reason")},
		{name: "enabled Key reason", id: channel.KeyEntryIDStrings[1], rev: &rev, remark: common.GetPointer("note"), reason: common.GetPointer("cannot be retained while enabled")},
		{name: "mismatched index", id: entryID, rev: &rev, index: common.GetPointer(1), remark: common.GetPointer("note")},
		{name: "audit failure", id: entryID, rev: &rev, remark: common.GetPointer("note"), reason: common.GetPointer("paired audit rollback"), failureTable: "audit_event_outbox"},
		{name: "entry write failure", id: entryID, rev: &rev, remark: common.GetPointer("note"), reason: common.GetPointer("paired entry rollback"), failureTable: "channel_key_entries"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			injected := false
			const callback = "test:remark-save-failure"
			if tc.failureTable != "" {
				fail := func(tx *gorm.DB) {
					if tx.Statement.Table == tc.failureTable {
						injected = true
						_ = tx.AddError(gorm.ErrInvalidDB)
					}
				}
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, fail))
				require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, fail))
				t.Cleanup(func() {
					require.NoError(t, model.DB.Callback().Create().Remove(callback))
					require.NoError(t, model.DB.Callback().Update().Remove(callback))
				})
			}
			request := map[string]any{"channel_id": channel.Id, "action": "set_key_remark", "key_entry_id": tc.id, "expected_rev": tc.rev, "key_index": tc.index, "remark": tc.remark}
			if tc.reason != nil {
				request["reason"] = *tc.reason
			}
			payload, err := common.Marshal(request)
			require.NoError(t, err)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Set("id", rootID)
			c.Set("role", common.RoleRootUser)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			ManageMultiKeys(c)
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			assert.Equal(t, tc.failureTable != "", injected)
			loaded, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, channel.ChannelInfo.KeyEntryRevision, loaded.ChannelInfo.KeyEntryRevision)
			assert.Equal(t, channel.KeyEntryRevisions, loaded.KeyEntryRevisions)
			assert.Equal(t, channel.KeyEntryRemarks, loaded.KeyEntryRemarks)
			assert.Equal(t, channel.ChannelInfo.MultiKeyDisabledReason, loaded.ChannelInfo.MultiKeyDisabledReason)
			assert.Equal(t, channel.ChannelInfo.MultiKeyStatusList, loaded.ChannelInfo.MultiKeyStatusList)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, channel.KeyEntryRemarks, cached.KeyEntryRemarks)
			assert.Equal(t, channel.ChannelInfo.MultiKeyDisabledReason, cached.ChannelInfo.MultiKeyDisabledReason)
			var audits int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
			assert.Zero(t, audits, "a failed persisted remark never leaves a success audit")
		})
	}
	ordinary := &model.User{Username: "remark-denied", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "remark-denied"}
	require.NoError(t, model.DB.Create(ordinary).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(ordinary).Error) })
	for _, action := range []string{"set_key_remark", "set_key_name"} {
		for _, tc := range []struct {
			name   string
			role   int
			scoped bool
		}{
			{name: "ordinary user", role: common.RoleCommonUser},
			{name: "root PAT without sensitive scope", role: common.RoleRootUser, scoped: true},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				request := map[string]any{"channel_id": channel.Id, "action": action, "key_entry_id": entryID, "expected_rev": rev, "name": "forbidden", "remark": "forbidden", "reason": "forbidden reason"}
				payload, err := common.Marshal(request)
				require.NoError(t, err)
				response := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(response)
				userID := rootID
				if !tc.scoped {
					userID = ordinary.Id
				}
				c.Set("id", userID)
				c.Set("role", tc.role)
				if tc.scoped {
					c.Set("access_token_id", 1)
					c.Set("access_token_scopes", []string{service.AccessTokenScopeOf(authz.ChannelOperate)})
				}
				c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
				c.Request.Header.Set("Content-Type", "application/json")
				ManageMultiKeys(c)
				var result struct {
					Success bool `json:"success"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				assert.False(t, result.Success)
				if tc.scoped {
					assert.Equal(t, http.StatusForbidden, response.Code)
				}
				entry, err := model.ChannelKeyEntryByID(channel.Id, channel.KeyEntryIDs[0])
				require.NoError(t, err)
				assert.Empty(t, entry.Name)
				assert.Empty(t, entry.Remark)
				assert.Empty(t, entry.DisabledReason)
				assert.Equal(t, common.ChannelStatusManuallyDisabled, entry.Status)
				assert.Equal(t, rev, entry.ConfigRevision)
				var audits int64
				require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
				assert.Zero(t, audits)
			})
		}
	}
}

func TestKeyModelMappingExplicitModesAndLegacyMutations(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	for _, multi := range []bool{false, true} {
		t.Run(fmt.Sprintf("multi=%v", multi), func(t *testing.T) {
			channelMapping := `{"alias":"Channel-Upstream","shared":"Shared-Upstream"}`
			channel := &model.Channel{Name: "mapping-modes", Type: constant.ChannelTypeOpenAI,
				Key: "selected-key", Models: "alias,shared", Group: "default", Status: common.ChannelStatusEnabled,
				ModelMapping: &channelMapping}
			if multi {
				channel.Key += "\nsibling-key"
				channel.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}
			}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			model.InitChannelCache()
			loaded, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			entryID := loaded.KeyEntryIDStrings[0]
			for _, tc := range []struct {
				name       string
				mapping    string
				mode       *string
				wantMode   string
				wantAlias  string
				wantShared string
			}{
				{name: "omitted keeps overlay", mapping: `{"alias":"Key-Upstream"}`, wantMode: "overlay", wantAlias: "Key-Upstream", wantShared: "Shared-Upstream"},
				{name: "replace ignores inherited cycle", mapping: `{"Channel-Upstream":"alias"}`, mode: common.GetPointer("replace"), wantMode: "replace", wantAlias: "alias", wantShared: "shared"},
				{name: "copy channel then replace", mapping: channelMapping, mode: common.GetPointer("replace"), wantMode: "replace", wantAlias: "Channel-Upstream", wantShared: "Shared-Upstream"},
				{name: "replace empty disables mapping", mapping: "", mode: common.GetPointer("replace"), wantMode: "replace", wantAlias: "alias", wantShared: "shared"},
				{name: "restore inheritance", mapping: "", mode: common.GetPointer("inherit"), wantMode: "inherit", wantAlias: "Channel-Upstream", wantShared: "Shared-Upstream"},
				{name: "legacy clear restores inheritance", mapping: "{}", wantMode: "inherit", wantAlias: "Channel-Upstream", wantShared: "Shared-Upstream"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					revision := loaded.KeyEntryRevisions[0]
					response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
						ChannelId: channel.Id, Action: "set_key_model_mapping", KeyEntryID: entryID,
						ExpectedRev: &revision, ModelMapping: &tc.mapping, ModelMappingMode: tc.mode,
					})
					var result struct {
						Success bool `json:"success"`
						Data    struct {
							Mode      string `json:"model_mapping_mode"`
							Effective string `json:"effective_model_mapping"`
						} `json:"data"`
					}
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
					require.True(t, result.Success, response.Body.String())
					assert.Equal(t, tc.wantMode, result.Data.Mode)
					loaded, err = model.GetChannelById(channel.Id, true)
					require.NoError(t, err)
					entry, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[0])
					require.NoError(t, err)
					assert.Equal(t, tc.wantMode, entry.ModelMappingMode)
					assert.Equal(t, entryID, loaded.KeyEntryIDStrings[0])
					effective, err := loaded.GetModelMappingForKey(0)
					require.NoError(t, err)
					assert.Equal(t, effective, result.Data.Effective)
					upstream, ok := loaded.RoutingUpstreamModelNameForKey(0, "shared")
					require.True(t, ok)
					assert.Equal(t, tc.wantShared, upstream)
					cached, err := model.CacheGetChannel(channel.Id)
					require.NoError(t, err)
					assert.Equal(t, loaded.ChannelInfo, cached.ChannelInfo)
					ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
					require.Nil(t, middleware.SetupChannelTestContext(ctx, loaded, "alias", "selected-key", 0))
					request := &dto.GeneralOpenAIRequest{Model: "alias"}
					info := &relaycommon.RelayInfo{OriginModelName: "alias", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "alias"}}
					require.NoError(t, helper.ModelMappedHelper(ctx, info, request))
					assert.Equal(t, tc.wantAlias, request.Model)
					assert.Equal(t, "alias", info.OriginModelName)
					if multi {
						assert.Equal(t, "inherit", loaded.ChannelInfo.MultiKeyModelMappingModes[1])
						assert.Empty(t, loaded.ChannelInfo.MultiKeyModelMappings[1])
					}
				})
			}
			for _, invalidMode := range []string{"", "unknown", "REPLACE"} {
				revision := loaded.KeyEntryRevisions[0]
				value := ""
				response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
					ChannelId: channel.Id, Action: "set_key_model_mapping", KeyEntryID: entryID,
					ExpectedRev: &revision, ModelMapping: &value, ModelMappingMode: &invalidMode,
				})
				var result struct {
					Success bool `json:"success"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				assert.False(t, result.Success)
				unchanged, err := model.GetChannelById(channel.Id, true)
				require.NoError(t, err)
				assert.Equal(t, loaded.ChannelInfo, unchanged.ChannelInfo)
			}
		})
	}
}

func TestMultiKeyModelMappingFollowsStableKeyAndInheritsChannelRules(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	channelMapping := `{"alias":"channel-upstream","shared":"channel-shared"}`
	keyMapping := `{"alias":"Key-Upstream"}`
	channel := &model.Channel{
		Name:         "multi-key-model-mapping",
		Type:         constant.ChannelTypeOpenAI,
		Key:          "mapping-one\nmapping-two\nmapping-three",
		Models:       "alias,shared",
		Group:        "default",
		Status:       common.ChannelStatusEnabled,
		ModelMapping: &channelMapping,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey:            true,
			MultiKeySize:          3,
			MultiKeyMode:          constant.MultiKeyModeRandom,
			MultiKeyModelMappings: map[int]string{1: " { \n \"alias\": \"Key-Upstream\" \n } "},
			MultiKeyModels:        map[int][]string{1: {"Key-Upstream", "channel-shared"}},
			MultiKeyUsers:         map[int]int{2: rootID},
		},
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()

	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Equal(t, map[int]string{1: keyMapping}, loaded.ChannelInfo.MultiKeyModelMappings)
	entryMapping, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[1])
	require.NoError(t, err)
	assert.Equal(t, keyMapping, entryMapping.ModelMapping, "persistence must use the normalized mapping, not only validate it")
	resolved, ok := loaded.RoutingUpstreamModelNameForKey(0, "alias")
	require.True(t, ok)
	assert.Equal(t, "channel-upstream", resolved)
	resolved, ok = loaded.RoutingUpstreamModelNameForKey(1, "alias")
	require.True(t, ok)
	assert.Equal(t, "Key-Upstream", resolved)
	resolved, ok = loaded.RoutingUpstreamModelNameForKey(1, "shared")
	require.True(t, ok)
	assert.Equal(t, "channel-shared", resolved, "unmatched source rules inherit from the channel")
	assert.True(t, loaded.KeyServesModel(1, "alias"), "scope matching uses the selected Key's upstream target")
	assert.NotContains(t, loaded.PublicModels(), "Key-Upstream", "mapping must not expose an upstream-only model identity")
	for _, tc := range []struct {
		index     int
		want      string
		automatic bool
	}{
		{index: 0, want: "channel-upstream"},
		{index: 1, want: "Key-Upstream"},
		{index: 1, want: "Key-Upstream", automatic: true},
	} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		if tc.automatic {
			require.Nil(t, middleware.SetupContextForSelectedChannelExcluding(ctx, loaded, "alias", []int64{loaded.KeyEntryIDs[0], loaded.KeyEntryIDs[2]}))
			assert.Equal(t, "mapping-two", common.GetContextKeyString(ctx, constant.ContextKeyChannelKey))
		} else {
			require.Nil(t, middleware.SetupChannelTestContext(ctx, loaded, "alias", loaded.GetKeys()[tc.index], tc.index))
		}
		request := &dto.GeneralOpenAIRequest{Model: "alias"}
		info := &relaycommon.RelayInfo{OriginModelName: "alias", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "alias"}}
		require.NoError(t, helper.ModelMappedHelper(ctx, info, request))
		assert.Equal(t, tc.want, request.Model, "the selected-key context must send the exact effective upstream spelling")
		assert.Equal(t, "alias", info.OriginModelName, "the public authorization and billing identity stays unchanged")
	}

	list := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status"})
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	var status struct {
		Success bool                   `json:"success"`
		Data    MultiKeyStatusResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &status))
	require.True(t, status.Success, list.Body.String())
	require.Len(t, status.Data.Keys, 3)
	assert.Empty(t, status.Data.Keys[0].ModelMapping)
	assert.Equal(t, keyMapping, status.Data.Keys[1].ModelMapping)
	for _, key := range status.Data.Keys {
		require.NotNil(t, key.TestableModels)
		wantModels := []string{"alias", "shared"}
		if key.Index == 1 {
			wantModels = []string{"Key-Upstream", "channel-shared"}
		}
		assert.Equal(t, wantModels, *key.TestableModels,
			"Key diagnostics retain saved names instead of substituting mapped channel aliases")
	}

	entryID := strconv.FormatInt(loaded.KeyEntryIDs[1], 10)
	revision := loaded.KeyEntryRevisions[1]
	originalModels := slices.Clone(loaded.ChannelInfo.MultiKeyModels[1])
	originalCatalog := loaded.Models
	var originalEntries []model.ChannelKeyEntry
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("id").Find(&originalEntries).Error)
	for _, invalid := range []string{`[]`, `{"alias":1}`, `{"new-invalid":"target","alias":1}`, `{" alias":"target"}`, `{"channel-upstream":"alias"}`} {
		rejected := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
			ChannelId: channel.Id, Action: "set_key_model_mapping", KeyEntryID: entryID,
			ExpectedRev: &revision, ModelMapping: &invalid,
		})
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(rejected.Body.Bytes(), &result))
		assert.False(t, result.Success, "invalid objects and cycles through inherited rules must not save")
		unchanged, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, revision, unchanged.KeyEntryRevisions[1])
		assert.Equal(t, keyMapping, unchanged.ChannelInfo.MultiKeyModelMappings[1])
		assert.Equal(t, originalModels, unchanged.ChannelInfo.MultiKeyModels[1])
		assert.Equal(t, originalCatalog, unchanged.Models)
		assert.Equal(t, loaded.ChannelInfo, unchanged.ChannelInfo)
	}
	for _, failureTable := range []string{"audit_event_outbox", "channel_key_entries", "channels"} {
		t.Run("mapping and aliases roll back on "+failureTable, func(t *testing.T) {
			const callback = "test:mapping-alias-save-failure"
			injected := false
			fail := func(tx *gorm.DB) {
				if tx.Statement.Table != failureTable {
					return
				}
				if failureTable == "channels" {
					values, ok := tx.Statement.Dest.(map[string]any)
					if !ok {
						return
					}
					if _, updatingCatalog := values["models"]; !updatingCatalog {
						return // Preserve SQLite's initial no-row writer reservation.
					}
				}
				injected = true
				_ = tx.AddError(gorm.ErrInvalidDB)
			}
			require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, fail))
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, fail))
			t.Cleanup(func() {
				require.NoError(t, model.DB.Callback().Create().Remove(callback))
				require.NoError(t, model.DB.Callback().Update().Remove(callback))
			})
			mapping := `{"rollback-only":"rollback-target"}`
			response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
				ChannelId: channel.Id, Action: "set_key_model_mapping", KeyEntryID: entryID,
				ExpectedRev: &revision, ModelMapping: &mapping,
			})
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			assert.True(t, injected)
			unchanged, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, loaded.ChannelInfo, unchanged.ChannelInfo)
			assert.Equal(t, originalCatalog, unchanged.Models)
			var entries []model.ChannelKeyEntry
			require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("id").Find(&entries).Error)
			assert.Equal(t, originalEntries, entries)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, loaded.ChannelInfo, cached.ChannelInfo)
			assert.Equal(t, originalCatalog, cached.Models)
			var audits int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
			assert.Zero(t, audits, "failed mapping persistence must not leave a success audit")
		})
	}
	updatedMapping := `{"New-Alias":"Case-Upstream","alias":"key-updated","z-new":"z-upstream"}`
	submittedMapping := " \n" + updatedMapping + " \n "
	saved := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "set_key_model_mapping", KeyEntryID: entryID,
		ExpectedRev: &revision, ModelMapping: &submittedMapping,
	})
	require.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
	var savedResult struct {
		Success bool `json:"success"`
		Data    struct {
			Revision      int64    `json:"revision"`
			KeyEntryID    string   `json:"key_entry_id"`
			Rev           int64    `json:"rev"`
			ModelMapping  string   `json:"model_mapping"`
			Models        []string `json:"models"`
			ScopeMode     string   `json:"scope_mode"`
			ChannelModels []string `json:"channel_models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(saved.Body.Bytes(), &savedResult))
	require.True(t, savedResult.Success, saved.Body.String())
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	wantModels := append(slices.Clone(originalModels), "New-Alias", "alias", "z-new")
	wantCatalog := []string{"alias", "shared", "New-Alias", "z-new"}
	assert.Equal(t, map[int]string{1: updatedMapping}, loaded.ChannelInfo.MultiKeyModelMappings)
	assert.Equal(t, wantModels, loaded.ChannelInfo.MultiKeyModels[1], "mapping Save adds only exact source IDs after existing models")
	assert.Equal(t, wantCatalog, loaded.GetModels())
	assert.Equal(t, loaded.ChannelInfo.KeyEntryRevision, savedResult.Data.Revision)
	assert.Equal(t, entryID, savedResult.Data.KeyEntryID)
	assert.Equal(t, revision+1, savedResult.Data.Rev)
	assert.Equal(t, updatedMapping, savedResult.Data.ModelMapping)
	assert.Equal(t, wantModels, savedResult.Data.Models)
	assert.Equal(t, "allowlist", savedResult.Data.ScopeMode)
	assert.Equal(t, wantCatalog, savedResult.Data.ChannelModels)
	var savedEntries []model.ChannelKeyEntry
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("id").Find(&savedEntries).Error)
	require.Len(t, savedEntries, len(originalEntries))
	for _, index := range []int{0, 2} {
		expected := originalEntries[index]
		expected.UpdatedTime = savedEntries[index].UpdatedTime // Existing persistence refreshes every row's write timestamp.
		assert.Equal(t, expected, savedEntries[index], "mapping Save preserves sibling allocation data")
	}
	assert.Equal(t, "allowlist", savedEntries[1].ScopeMode)
	assert.Equal(t, wantModels, savedEntries[1].KeyModels())
	var audits []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Find(&audits).Error)
	require.Len(t, audits, 1, "one mapping Save commits one audit with its aliases and catalog")
	var auditParams map[string]any
	require.NoError(t, common.UnmarshalJsonStr(audits[0].ParamsJson, &auditParams))
	assert.Equal(t, "set_key_model_mapping", auditParams["action"])
	assert.Equal(t, entryID, auditParams["entry_id"])
	assert.NotContains(t, audits[0].ParamsJson, "mapping-two")
	assert.NotContains(t, audits[0].ParamsJson, "Case-Upstream")
	savedCache, err := model.CacheGetChannel(channel.Id)
	require.NoError(t, err)
	assert.Equal(t, loaded.ChannelInfo, savedCache.ChannelInfo)
	assert.Equal(t, loaded.Models, savedCache.Models)
	staleMapping := `{"stale-only":"stale-target"}`
	stale := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "set_key_model_mapping", KeyEntryID: entryID,
		ExpectedRev: &revision, ModelMapping: &staleMapping,
	})
	assert.Equal(t, http.StatusConflict, stale.Code, stale.Body.String())
	afterStale, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, loaded.ChannelInfo, afterStale.ChannelInfo)
	assert.Equal(t, loaded.Models, afterStale.Models)

	listRevision := loaded.ChannelInfo.KeyEntryRevision
	reordered := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "reorder_keys", ExpectedRevision: &listRevision,
		KeyEntryIDs: []string{loaded.KeyEntryIDStrings[1], loaded.KeyEntryIDStrings[2], loaded.KeyEntryIDStrings[0]},
	})
	require.Equal(t, http.StatusOK, reordered.Code, reordered.Body.String())
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "mapping-two\nmapping-three\nmapping-one", loaded.Key)
	assert.Equal(t, entryID, loaded.KeyEntryIDStrings[0])
	assert.Equal(t, map[int]string{0: updatedMapping}, loaded.ChannelInfo.MultiKeyModelMappings)
	cached, err := model.CacheGetChannel(channel.Id)
	require.NoError(t, err)
	assert.Equal(t, loaded.ChannelInfo.MultiKeyModelMappings, cached.ChannelInfo.MultiKeyModelMappings)

	deleteID := strconv.FormatInt(loaded.KeyEntryIDs[2], 10)
	deleteRevision := loaded.KeyEntryRevisions[2]
	deleted := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "delete_key", KeyEntryID: deleteID,
		ExpectedRev: &deleteRevision,
	})
	require.Equal(t, http.StatusOK, deleted.Code, deleted.Body.String())
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "mapping-two\nmapping-three", loaded.Key)
	assert.Equal(t, map[int]string{0: updatedMapping}, loaded.ChannelInfo.MultiKeyModelMappings)
	resolved, ok = loaded.RoutingUpstreamModelNameForKey(0, "alias")
	require.True(t, ok)
	assert.Equal(t, "key-updated", resolved)

	for _, clearValue := range []string{"{}", ""} {
		for _, value := range []string{keyMapping, clearValue} {
			revision := loaded.KeyEntryRevisions[0]
			response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
				ChannelId: channel.Id, Action: "set_key_model_mapping", KeyEntryID: entryID,
				ExpectedRev: &revision, ModelMapping: &value,
			})
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					KeyEntryID    string   `json:"key_entry_id"`
					Rev           int64    `json:"rev"`
					ModelMapping  string   `json:"model_mapping"`
					Models        []string `json:"models"`
					ScopeMode     string   `json:"scope_mode"`
					ChannelModels []string `json:"channel_models"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Equal(t, entryID, result.Data.KeyEntryID)
			loaded, err = model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, loaded.KeyEntryRevisions[0], result.Data.Rev)
			assert.Equal(t, loaded.ChannelInfo.MultiKeyModelMappings[0], result.Data.ModelMapping)
			assert.Equal(t, wantModels, loaded.ChannelInfo.MultiKeyModels[0], "clearing mapping must not delete previously added source IDs")
			assert.Equal(t, wantModels, result.Data.Models)
			assert.Equal(t, "allowlist", result.Data.ScopeMode)
			assert.Equal(t, wantCatalog, loaded.GetModels())
			assert.Equal(t, wantCatalog, result.Data.ChannelModels)
		}
		assert.Empty(t, loaded.ChannelInfo.MultiKeyModelMappings, "clearing the list restores channel inheritance")
		entry, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[0])
		require.NoError(t, err)
		assert.Empty(t, entry.ModelMapping)
		cached, err := model.CacheGetChannel(channel.Id)
		require.NoError(t, err)
		resolved, ok := cached.RoutingUpstreamModelNameForKey(0, "alias")
		require.True(t, ok)
		assert.Equal(t, "channel-upstream", resolved)
		assert.Equal(t, channelMapping, cached.GetModelMapping())
		assert.Equal(t, rootID, loaded.ChannelInfo.MultiKeyUsers[1], "the neighboring allocation keeps its owner")
	}

	t.Run("all scope remains routable after mapping Save and cache reconstruction", func(t *testing.T) {
		id := loaded.KeyEntryIDStrings[1]
		rev := loaded.KeyEntryRevisions[1]
		mapping := `{"All-Alias":"All-Upstream"}`
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
			ChannelId: channel.Id, Action: "set_key_model_mapping", KeyEntryID: id,
			ExpectedRev: &rev, ModelMapping: &mapping,
		})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &savedResult))
		require.True(t, savedResult.Success, response.Body.String())
		assert.Equal(t, "all", savedResult.Data.ScopeMode)
		assert.Empty(t, savedResult.Data.Models, "a mapping Save must not write aliases into an all-mode Key")
		assert.Equal(t, append(slices.Clone(wantCatalog), "All-Alias"), savedResult.Data.ChannelModels)
		entry, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[1])
		require.NoError(t, err)
		assert.Equal(t, "all", entry.ScopeMode)
		assert.Empty(t, entry.KeyModels())
		assert.Equal(t, rootID, entry.BoundUserId)
		persisted, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		cached, err := model.CacheGetChannel(channel.Id)
		require.NoError(t, err)
		model.InitChannelCache()
		reconstructed, err := model.CacheGetChannel(channel.Id)
		require.NoError(t, err)
		for _, snapshot := range []*model.Channel{persisted, cached, reconstructed} {
			assert.Empty(t, snapshot.ChannelInfo.MultiKeyModels[1], "the all-mode Key keeps no saved list")
			assert.True(t, snapshot.KeyServesModel(1, "shared"), "adding aliases must not narrow an all-scope Key to its stored names")
			assert.True(t, snapshot.KeyServesModel(1, "All-Alias"))
			key, index, apiErr := snapshot.GetNextEnabledKeyFor("shared", rootID)
			require.Nil(t, apiErr)
			assert.Equal(t, "mapping-three", key)
			assert.Equal(t, 1, index, "the unrelated model remains routable through its bound all-scope Key")
			assert.Equal(t, wantModels, snapshot.ChannelInfo.MultiKeyModels[0])
			assert.NotContains(t, snapshot.GetModels(), "All-Upstream")
		}
	})

	t.Run("prefix draft replaces only the selected Key models atomically and retained mappings survive model edits", func(t *testing.T) {
		channelMap := `{"unused":"Channel-Upstream"}`
		prefix := &model.Channel{Name: "prefix-draft", Type: constant.ChannelTypeOpenAI, Key: "prefix-selected\nprefix-sibling", Models: "google/gemma-3-12b-it,manual,sibling", Group: "default", Status: common.ChannelStatusEnabled, ModelMapping: &channelMap,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyModels: map[int][]string{1: {"google/gemma-3-12b-it", "sibling"}}}}
		require.NoError(t, prefix.Insert())
		t.Cleanup(func() { require.NoError(t, prefix.Delete()) })
		before, err := model.GetChannelById(prefix.Id, true)
		require.NoError(t, err)
		mapping := `{"gemma-2":"vendor/gemma-2","gemma-10":"vendor/gemma-10","unused":"Channel-Upstream","gemma-3-12b-it":"google/gemma-3-12b-it"}`
		mode := "replace"
		models := []string{"gemma-3-12b-it", "manual"}
		request := MultiKeyManageRequest{ChannelId: prefix.Id, Action: "set_key_model_mapping", KeyEntryID: before.KeyEntryIDStrings[0], ExpectedRev: &before.KeyEntryRevisions[0], ModelMapping: &mapping, ModelMappingMode: &mode, Models: models}
		response := postMultiKeyManage(t, rootID, request)
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		after, err := model.GetChannelById(prefix.Id, true)
		require.NoError(t, err)
		assert.Equal(t, models, after.ChannelInfo.MultiKeyModels[0], "an explicit prefix draft must not retain upstream IDs or publish unrelated old rules")
		assert.Equal(t, "allowlist", after.ChannelInfo.MultiKeyScopeModes[0], "the explicit prefix action materializes All models into its previewed allowlist")
		assert.Equal(t, mapping, after.ChannelInfo.MultiKeyModelMappings[0], "normal Save retains the mapping row order")
		assert.Equal(t, before.ChannelInfo.MultiKeyModels[1], after.ChannelInfo.MultiKeyModels[1])
		assert.Equal(t, before.KeyEntryRevisions[1], after.KeyEntryRevisions[1])
		assert.Equal(t, []string{"google/gemma-3-12b-it", "manual", "sibling", "gemma-3-12b-it"}, after.GetModels(), "siblings keep the original catalog and only the explicit selected draft adds aliases")
		assert.Equal(t, channelMap, after.GetModelMapping())
		for _, failureTable := range []string{"channel_key_entries", "audit_event_outbox"} {
			t.Run("prefix draft rolls back on "+failureTable, func(t *testing.T) {
				const callback = "test:prefix-draft-failure"
				injected := false
				fail := func(tx *gorm.DB) {
					if tx.Statement.Table == failureTable {
						injected = true
						_ = tx.AddError(gorm.ErrInvalidDB)
					}
				}
				require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, fail))
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, fail))
				t.Cleanup(func() {
					require.NoError(t, model.DB.Callback().Update().Remove(callback))
					require.NoError(t, model.DB.Callback().Create().Remove(callback))
				})
				rollback := request
				rollback.ExpectedRev = &after.KeyEntryRevisions[0]
				response := postMultiKeyManage(t, rootID, rollback)
				var failed struct {
					Success bool `json:"success"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &failed))
				assert.False(t, failed.Success)
				assert.True(t, injected)
				unchanged, err := model.GetChannelById(prefix.Id, true)
				require.NoError(t, err)
				assert.Equal(t, after.ChannelInfo, unchanged.ChannelInfo)
				assert.Equal(t, after.Models, unchanged.Models)
			})
		}
		stale := postMultiKeyManage(t, rootID, request)
		assert.Equal(t, http.StatusConflict, stale.Code)
		request.ExpectedRev = &after.KeyEntryRevisions[0]
		invalid := `{"gemma-3-12b-it":1}`
		request.ModelMapping = &invalid
		request.Models = []string{"must-not-commit"}
		response = postMultiKeyManage(t, rootID, request)
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.False(t, result.Success)
		unchanged, err := model.GetChannelById(prefix.Id, true)
		require.NoError(t, err)
		assert.Equal(t, after.ChannelInfo, unchanged.ChannelInfo)
		assert.Equal(t, after.Models, unchanged.Models)
		response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: prefix.Id, Action: "set_key_models", KeyEntryID: after.KeyEntryIDStrings[0], ExpectedRev: &after.KeyEntryRevisions[0], Models: []string{"renamed", "manual"}})
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		retained, err := model.GetChannelById(prefix.Id, true)
		require.NoError(t, err)
		assert.Equal(t, mapping, retained.ChannelInfo.MultiKeyModelMappings[0])
		assert.Equal(t, "replace", retained.ChannelInfo.MultiKeyModelMappingModes[0])
		patch, err := common.Marshal(map[string]any{"id": prefix.Id, "models": "renamed,manual"})
		require.NoError(t, err)
		response = putUpdateChannel(t, rootID, common.RoleRootUser, string(patch))
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		retained, err = model.GetChannelById(prefix.Id, true)
		require.NoError(t, err)
		assert.Equal(t, "renamed,manual", retained.Models)
		assert.Equal(t, channelMap, retained.GetModelMapping(), "ordinary channel model edits never prune its mapping")
		assert.Equal(t, mapping, retained.ChannelInfo.MultiKeyModelMappings[0])
		cached, err := model.CacheGetChannel(prefix.Id)
		require.NoError(t, err)
		assert.Equal(t, channelMap, cached.GetModelMapping())
		assert.Equal(t, mapping, cached.ChannelInfo.MultiKeyModelMappings[0])
	})

	t.Run("row-only mapping saves retain model scope, catalog and submitted natural order", func(t *testing.T) {
		for _, scope := range []string{"all", "allowlist"} {
			rowOnly := &model.Channel{Name: "mapping-sort-" + scope, Type: constant.ChannelTypeOpenAI, Key: "sort-key", Models: "manual", Group: "default", Status: common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{MultiKeyModels: map[int][]string{0: {"manual"}}, MultiKeyScopeModes: map[int]string{0: scope}}}
			require.NoError(t, rowOnly.Insert())
			t.Cleanup(func() { require.NoError(t, rowOnly.Delete()) })
			loaded, err := model.GetChannelById(rowOnly.Id, true)
			require.NoError(t, err)
			mapping := `{"gemma-2":"Second","Gemma-2":"Case-Second","gemma-10":"Tenth"}`
			payload, err := common.Marshal(map[string]any{
				"channel_id": rowOnly.Id, "action": "set_key_model_mapping", "key_entry_id": loaded.KeyEntryIDStrings[0],
				"expected_rev": loaded.KeyEntryRevisions[0], "model_mapping": mapping, "mode": "replace", "preserve_models": true,
			})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(response)
			ctx.Set("id", rootID)
			ctx.Set("role", common.RoleRootUser)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
			ctx.Request.Header.Set("Content-Type", "application/json")
			ManageMultiKeys(ctx)
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			saved, err := model.GetChannelById(rowOnly.Id, true)
			require.NoError(t, err)
			assert.Equal(t, loaded.Models, saved.Models)
			assert.Equal(t, loaded.ChannelInfo.MultiKeyModels, saved.ChannelInfo.MultiKeyModels)
			assert.Equal(t, scope, saved.ChannelInfo.MultiKeyScopeModes[0])
			assert.Equal(t, mapping, saved.ChannelInfo.MultiKeyModelMappings[0])
		}
	})

	t.Run("empty inheritance response uses arrays", func(t *testing.T) {
		empty := &model.Channel{Name: "empty-mapping-models", Type: constant.ChannelTypeOpenAI, Key: "empty-mapping-key", Group: "default", Status: common.ChannelStatusEnabled,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1}}
		require.NoError(t, empty.Insert())
		t.Cleanup(func() { require.NoError(t, empty.Delete()) })
		mapping := "{}"
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
			ChannelId: empty.Id, Action: "set_key_model_mapping", KeyEntryID: empty.KeyEntryIDStrings[0],
			ExpectedRev: &empty.KeyEntryRevisions[0], ModelMapping: &mapping,
		})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var result struct {
			Success bool `json:"success"`
			Data    struct {
				Models        []string `json:"models"`
				ScopeMode     string   `json:"scope_mode"`
				ChannelModels []string `json:"channel_models"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		assert.Equal(t, []string{}, result.Data.Models)
		assert.Equal(t, []string{}, result.Data.ChannelModels)
		assert.Equal(t, "all", result.Data.ScopeMode)
	})
}

func TestAppendStaticCredentialsRequiresAllocationIdentityForDuplicates(t *testing.T) {
	const credential = "sk-static-legacy-append"
	for _, tc := range []struct {
		name             string
		appendKey        string
		allocationSchema bool
		wantSuccess      bool
		wantSize         int
	}{
		{name: "missing schema rejects duplicate", appendKey: credential, wantSize: 1},
		{name: "missing schema permits distinct", appendKey: "sk-static-distinct-legacy-append", wantSuccess: true, wantSize: 2},
		{name: "available schema migrates legacy duplicate", appendKey: credential, allocationSchema: true, wantSuccess: true, wantSize: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootID := setupChannelCreateTest(t)
			require.False(t, model.ChannelBudgetsEnabled())
			channel := &model.Channel{
				Name: "legacy-static-append", Type: constant.ChannelTypeOpenAI,
				Key: credential, Models: "model-a", Group: "default", Status: common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1},
			}
			if tc.allocationSchema {
				// Seed a legacy row; Insert would already create its allocations.
				require.NoError(t, model.DB.Create(channel).Error)
			} else {
				require.NoError(t, model.DB.Migrator().DropTable(&model.ChannelKeyEntry{}))
				require.NoError(t, channel.Insert())
			}
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			require.Zero(t, channel.ChannelInfo.KeyEntryRevision)
			require.Empty(t, channel.KeyEntryIDs)
			payload := map[string]any{
				"id": channel.Id, "key": tc.appendKey, "key_mode": "append",
			}
			if !tc.allocationSchema {
				payload["expected_revision"] = channel.ChannelInfo.KeyEntryRevision
			}
			encoded, err := common.Marshal(payload)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(encoded))
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var result struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, tc.wantSuccess, result.Success, response.Body.String())
			assert.NotContains(t, response.Body.String(), credential)
			assert.NotContains(t, response.Body.String(), tc.appendKey)
			updated, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			wantKey := credential
			if tc.wantSuccess {
				wantKey += "\n" + tc.appendKey
			}
			assert.Equal(t, wantKey, updated.Key)
			assert.Equal(t, tc.wantSize, updated.ChannelInfo.MultiKeySize)
			assert.Equal(t, channel.Status, updated.Status)
			if tc.allocationSchema {
				require.Len(t, updated.KeyEntryIDs, 2)
				assert.NotEqual(t, updated.KeyEntryIDs[0], updated.KeyEntryIDs[1])
				assert.Positive(t, updated.ChannelInfo.KeyEntryRevision)
			} else {
				assert.Equal(t, channel.ChannelInfo.KeyEntryRevision, updated.ChannelInfo.KeyEntryRevision)
				assert.Equal(t, channel.KeyEntryIDs, updated.KeyEntryIDs)
			}
			var audits int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.update").Count(&audits).Error)
			if tc.wantSuccess {
				assert.EqualValues(t, 1, audits)
			} else {
				assert.Equal(t, "channel allocation schema is unavailable", result.Message)
				assert.Equal(t, channel.ChannelInfo, updated.ChannelInfo)
				assert.Zero(t, audits, "a rejected append must not leave a success audit")
			}
		})
	}
}

func TestAppendKeyMetadataIsAtomic(t *testing.T) {
	for _, tc := range []struct {
		name      string
		multi     bool
		vertex    bool
		invalid   bool
		failTable string
	}{
		{name: "multi duplicate allocations", multi: true},
		{name: "single conversion"},
		{name: "structured Vertex credential", multi: true, vertex: true},
		{name: "invalid second metadata rolls back", multi: true, invalid: true},
		{name: "allocation persistence rolls back", multi: true, failTable: "channel_key_entries"},
		{name: "audit persistence rolls back", multi: true, failTable: "audit_event_outbox"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootID := setupChannelCreateTest(t)
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "keep-secret", Models: "model-a", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: tc.multi, MultiKeySize: 1}}
			key := "keep-secret"
			if tc.vertex {
				channel.Type = constant.ChannelTypeVertexAi
				channel.Other = `{"default":"us-central1"}`
				channel.Key = `{"project_id":"existing"}`
				key = "{\n  \"project_id\": \"new-project\",\n  \"private_key\": \"secret-value\"\n}"
			}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			var before []model.ChannelKeyEntry
			require.NoError(t, model.DB.Where("channel_id = ? AND retired_at = 0", channel.Id).Order("position").Find(&before).Error)
			require.Len(t, before, 1)
			originalRevision := channel.ChannelInfo.KeyEntryRevision
			additions := []ChannelKeyAppend{{Key: key, Name: "first 🗝️", Remark: "first note"}, {Key: key, Name: "second", Remark: "second note"}}
			if tc.vertex {
				additions = additions[:1]
			}
			if tc.invalid {
				additions[1].Remark = strings.Repeat("界", 256)
			}
			failed := false
			if tc.failTable != "" {
				callback := "append-metadata-failure"
				creates := 0
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table != tc.failTable {
						return
					}
					creates++
					if tc.failTable == "audit_event_outbox" || creates == 2 {
						failed = true
						tx.AddError(fmt.Errorf("injected append failure"))
					}
				}))
				t.Cleanup(func() { require.NoError(t, model.DB.Callback().Create().Remove(callback)) })
			}
			request := MultiKeyManageRequest{ChannelId: channel.Id, Action: "append_keys", ExpectedRevision: &originalRevision, AppendKeys: additions}
			response := postMultiKeyManage(t, rootID, request)
			var result map[string]any
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			rejected := tc.invalid || tc.failTable != ""
			require.Equal(t, !rejected, result["success"], response.Body.String())
			if tc.failTable != "" {
				assert.True(t, failed, "the actual write boundary was reached")
			}
			for _, secret := range []string{key, "secret-value", "first note", "first 🗝️"} {
				assert.NotContains(t, response.Body.String(), secret)
			}
			loaded, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			var after []model.ChannelKeyEntry
			require.NoError(t, model.DB.Where("channel_id = ? AND retired_at = 0", channel.Id).Order("position").Find(&after).Error)
			require.NotEmpty(t, after)
			assert.Equal(t, before[0].Id, after[0].Id)
			assert.Equal(t, before[0].ConfigRevision, after[0].ConfigRevision)
			assert.Equal(t, before[0].Key, after[0].Key)
			assert.Equal(t, before[0].Name, after[0].Name)
			assert.Equal(t, before[0].Remark, after[0].Remark)
			var audits []model.AuditEventOutbox
			require.NoError(t, model.DB.Find(&audits).Error)
			if rejected {
				assert.Equal(t, before, after)
				assert.Equal(t, originalRevision, loaded.ChannelInfo.KeyEntryRevision)
				assert.Equal(t, tc.multi, loaded.ChannelInfo.IsMultiKey)
				assert.Empty(t, audits)
				return
			}
			require.Len(t, after, len(additions)+1)
			assert.True(t, loaded.ChannelInfo.IsMultiKey)
			assert.Equal(t, originalRevision+1, loaded.ChannelInfo.KeyEntryRevision)
			for i, addition := range additions {
				assert.NotEqual(t, before[0].Id, after[i+1].Id)
				assert.Equal(t, addition.Name, after[i+1].Name)
				assert.Equal(t, addition.Remark, after[i+1].Remark)
				assert.EqualValues(t, 1, after[i+1].ConfigRevision)
				assert.Equal(t, "all", after[i+1].ScopeMode)
				assert.Zero(t, after[i+1].BoundUserId)
			}
			require.Len(t, audits, 1)
			auditJSON, err := common.Marshal(audits)
			require.NoError(t, err)
			assert.NotContains(t, string(auditJSON), "secret")
			assert.NotContains(t, string(auditJSON), "first note")
			assert.NotContains(t, string(auditJSON), "first 🗝️")
			stale := postMultiKeyManage(t, rootID, request)
			assert.Equal(t, http.StatusConflict, stale.Code, "a concurrent append using the same revision cannot duplicate the batch")
			var final []model.ChannelKeyEntry
			require.NoError(t, model.DB.Where("channel_id = ? AND retired_at = 0", channel.Id).Order("position").Find(&final).Error)
			assert.Equal(t, after, final)
		})
	}
}

func TestAppendKeyMetadataGuards(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "guard-existing", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	revision := channel.ChannelInfo.KeyEntryRevision
	for _, tc := range []struct {
		name     string
		keys     []ChannelKeyAppend
		revision *int64
		scopes   []string
		provider int
	}{
		{name: "missing revision", keys: []ChannelKeyAppend{{Key: "guard-new"}}},
		{name: "empty batch", revision: &revision},
		{name: "empty credential", revision: &revision, keys: []ChannelKeyAppend{{Key: " "}}},
		{name: "multiline scalar is not one allocation", revision: &revision, keys: []ChannelKeyAppend{{Key: "one\ntwo"}}},
		{name: "NUL metadata", revision: &revision, keys: []ChannelKeyAppend{{Key: "guard-new", Name: "name\x00"}}},
		{name: "scoped token lacks sensitive write", revision: &revision, keys: []ChannelKeyAppend{{Key: "guard-new"}}, scopes: []string{service.AccessTokenScopeOf(authz.ChannelOperate), service.AccessTokenScopeOf(authz.ChannelWrite)}},
		{name: "scoped token lacks channel write", revision: &revision, keys: []ChannelKeyAppend{{Key: "guard-new"}}, scopes: []string{service.AccessTokenScopeOf(authz.ChannelOperate), service.AccessTokenScopeOf(authz.ChannelSensitiveWrite)}},
		{name: "single-only provider", revision: &revision, keys: []ChannelKeyAppend{{Key: "guard-new"}}, provider: constant.ChannelTypeCodex},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.provider != 0 {
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).UpdateColumn("type", tc.provider).Error)
				defer func() {
					require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).UpdateColumn("type", constant.ChannelTypeOpenAI).Error)
				}()
			}
			payload, err := common.Marshal(MultiKeyManageRequest{ChannelId: channel.Id, Action: "append_keys", ExpectedRevision: tc.revision, AppendKeys: tc.keys})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Set("id", rootID)
			c.Set("role", common.RoleRootUser)
			if tc.scopes != nil {
				c.Set("access_token_id", 1)
				c.Set("access_token_scopes", tc.scopes)
			}
			c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			ManageMultiKeys(c)
			var result map[string]any
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.NotEqual(t, true, result["success"], response.Body.String())
			if tc.scopes != nil {
				assert.Equal(t, http.StatusForbidden, response.Code)
			}
			loaded, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, revision, loaded.ChannelInfo.KeyEntryRevision)
			assert.Equal(t, channel.KeyEntryIDs, loaded.KeyEntryIDs)
			assert.Equal(t, "guard-existing", loaded.Key)
			var audits int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&audits).Error)
			assert.Zero(t, audits)
		})
	}
}

func TestAppendDuplicateStaticCredentialWithoutLedgerKeepsAllocationIdentity(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	const credential = "sk-static-duplicate-append"
	channel := &model.Channel{
		Name: "duplicate-static-append", Type: constant.ChannelTypeOpenAI,
		Key: credential + "\n" + credential, Models: "model-a,model-b", Group: "default",
		Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
			MultiKeyModels: map[int][]string{0: {"model-a"}, 1: {"model-b"}},
			MultiKeyUsers:  map[int]int{1: rootID}},
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	require.Len(t, channel.KeyEntryIDs, 2)
	accounts := []model.ChannelBudgetAccount{
		{ScopeType: model.BudgetScopeKey, ScopeId: channel.KeyEntryIDs[0], ChannelId: channel.Id, Enabled: true, LimitQuota: 100, PeriodUsedQuota: 25, LifetimeUsedQuota: 40, ReservedQuota: 5, ConfigVersion: 2},
		{ScopeType: model.BudgetScopeKey, ScopeId: channel.KeyEntryIDs[1], ChannelId: channel.Id, Enabled: true, LimitQuota: 250, PeriodUsedQuota: 40, LifetimeUsedQuota: 70, ReservedQuota: 10, ConfigVersion: 3},
	}
	require.NoError(t, model.DB.Create(&accounts).Error)
	payload, err := common.Marshal(map[string]any{
		"id": channel.Id, "key": credential, "key_mode": "append",
		"expected_revision": channel.ChannelInfo.KeyEntryRevision,
	})
	require.NoError(t, err)
	response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
	require.Equal(t, http.StatusOK, response.Code)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.NotContains(t, response.Body.String(), credential)

	updated, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, updated.KeyEntryIDs, 3)
	assert.Equal(t, channel.KeyEntryIDs, updated.KeyEntryIDs[:2], "append retains both existing allocation identities")
	assert.NotContains(t, channel.KeyEntryIDs, updated.KeyEntryIDs[2], "the new duplicate receives a separate allocation")
	assert.Equal(t, channel.KeyEntryRevisions, updated.KeyEntryRevisions[:2])
	assert.EqualValues(t, 1, updated.KeyEntryRevisions[2])
	assert.Equal(t, channel.ChannelInfo.MultiKeyModels, updated.ChannelInfo.MultiKeyModels)
	assert.Equal(t, channel.ChannelInfo.MultiKeyUsers, updated.ChannelInfo.MultiKeyUsers)
	assert.Equal(t, credential+"\n"+credential+"\n"+credential, updated.Key)
	assert.False(t, model.ChannelBudgetsEnabled(), "static allocation identity is independent of local budgeting")
	var storedAccounts []model.ChannelBudgetAccount
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("scope_id").Find(&storedAccounts).Error)
	assert.Equal(t, accounts, storedAccounts, "append must neither transfer nor reset existing budgets, usage or holds")

	stale := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
	assert.Equal(t, http.StatusConflict, stale.Code, "a stale append must not create another allocation")
	after, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, updated.KeyEntryIDs, after.KeyEntryIDs)
	assert.Equal(t, updated.KeyEntryRevisions, after.KeyEntryRevisions)
	assert.Equal(t, updated.ChannelInfo, after.ChannelInfo)
	ambiguous := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_models", KeyIndex: common.GetPointer(0), Models: []string{"model-b"}})
	assert.Equal(t, http.StatusConflict, ambiguous.Code, "duplicate allocations still require stable identity for scope mutations")
}

// TestChannelAllocationsIdentityAndBudgetRouting exercises the authoritative
// allocation API with three equal credentials and distinct permissions.
func TestChannelAllocationsIdentityAndBudgetRouting(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.InitializeChannelBudgets())
	bob := &model.User{Username: "allocation-bob", Group: "other", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "allocbob"}
	require.NoError(t, model.DB.Create(bob).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(bob).Error) })
	selected := &model.Channel{Name: "allocation-equal-keys", Type: constant.ChannelTypeOpenAI, Key: "allocation-secret-shared\nallocation-secret-shared\nallocation-secret-shared", Models: "public-model,alice-model,bob-model", Group: "public", Status: common.ChannelStatusEnabled, AutoBan: common.GetPointer(1), ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3, MultiKeyMode: constant.MultiKeyModeRandom, MultiKeyUsers: map[int]int{1: rootID, 2: bob.Id}, MultiKeyModels: map[int][]string{0: {"public-model"}, 1: {"alice-model"}, 2: {"bob-model"}}}}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	readStatus := func() MultiKeyStatusResponse {
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "get_key_status"})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var decoded struct {
			Success bool                   `json:"success"`
			Data    MultiKeyStatusResponse `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &decoded))
		require.True(t, decoded.Success, response.Body.String())
		assert.NotContains(t, response.Body.String(), "allocation-secret-shared")
		return decoded.Data
	}
	list := readStatus()
	require.Len(t, list.Keys, 3)
	ids := []string{list.Keys[0].Id, list.Keys[1].Id, list.Keys[2].Id}
	assert.NotEqual(t, ids[0], ids[1])
	assert.NotEqual(t, ids[1], ids[2])
	for _, id := range ids {
		parsed, err := strconv.ParseInt(id, 10, 64)
		require.NoError(t, err)
		assert.Positive(t, parsed)
	}
	model.InitChannelCache()
	assert.Contains(t, model.GetUserBoundModels(rootID), "alice-model")
	assert.NotContains(t, model.GetUserBoundModels(bob.Id), "alice-model")
	_, index, apiErr := selected.GetNextEnabledKeyFor("alice-model", rootID)
	require.Nil(t, apiErr)
	assert.Equal(t, 1, index)
	_, _, apiErr = selected.GetNextEnabledKeyFor("alice-model", bob.Id)
	require.NotNil(t, apiErr)
	// Index-only and stale revisions cannot modify one of the equal rows.
	rejected := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "delete_key", KeyIndex: common.GetPointer(0)})
	require.Equal(t, http.StatusConflict, rejected.Code)
	order := []string{ids[2], ids[0], ids[1]}
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "reorder_keys", KeyEntryIDs: order, ExpectedRevision: &list.Revision})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	list = readStatus()
	require.Equal(t, order, []string{list.Keys[0].Id, list.Keys[1].Id, list.Keys[2].Id})
	assert.Equal(t, bob.Id, list.Keys[0].UserId)
	assert.Equal(t, rootID, list.Keys[2].UserId)
	loaded, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	aliceAllocation, ok := loaded.ChannelAllocationByPosition(2)
	require.True(t, ok)
	// A delayed observation follows the chosen stable ID, not the first equal key.
	require.True(t, model.UpdateChannelAllocationStatus(t.Context(), aliceAllocation, common.ChannelStatusAutoDisabled, "provider rejection"))
	list = readStatus()
	assert.Equal(t, common.ChannelStatusEnabled, list.Keys[0].Status)
	assert.Equal(t, common.ChannelStatusEnabled, list.Keys[1].Status)
	assert.Equal(t, common.ChannelStatusAutoDisabled, list.Keys[2].Status)
	stale := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_user", KeyEntryID: ids[1], ExpectedRev: &aliceAllocation.Revision, UserId: common.GetPointer(0)})
	require.Equal(t, http.StatusConflict, stale.Code)
	assert.False(t, model.UpdateChannelAllocationStatus(t.Context(), aliceAllocation, common.ChannelStatusEnabled, ""), "an old callback cannot undo newer state")
	// Recovery uses a current row revision and does not change sibling rows.
	response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "enable_key", KeyEntryID: ids[1], ExpectedRev: &list.Keys[2].Rev})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	list = readStatus()
	alice := list.Keys[2]
	response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_quota", KeyEntryID: alice.Id, ExpectedRev: &alice.Rev, ExpectedConfigVersion: common.GetPointer(int64(0)), Enabled: common.GetPointer(true), LimitQuota: common.GetPointer(int64(10))})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	loaded, err = model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	allocation, ok := loaded.ChannelAllocationByPosition(2)
	require.True(t, ok)
	hold, err := model.ReserveChannelBudgets(t.Context(), model.BudgetReserveRequest{AttemptKey: "allocation-identity-charge", Selection: model.BudgetSelection{ChannelID: selected.Id, AllocationID: allocation.EntryID, AllocationRevision: allocation.Revision, UserID: rootID, Group: "other", ModelName: "alice-model"}, ReserveQuota: 6})
	require.NoError(t, err)
	require.NoError(t, model.SettleChannelBudgets(t.Context(), model.BudgetSettleRequest{ReservationID: hold.Id, Revision: 1, TotalActualQuota: 12, Final: true}))
	model.InitChannelCache()
	assert.NotContains(t, model.GetUserBoundModels(rootID), "alice-model")
	visible, err := model.ModelsAvailableToUserGroups(t.Context(), []string{"other"}, rootID)
	require.NoError(t, err)
	assert.False(t, visible["alice-model"])
	loaded, err = model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	_, _, apiErr = loaded.GetNextEnabledKeyFor("alice-model", rootID)
	require.NotNil(t, apiErr)
	// Reset only this entry. Used is zero, lifetime remains, old refunds cannot
	// make this new period negative and do not touch a sibling allocation.
	list = readStatus()
	alice = list.Keys[2]
	require.NotNil(t, alice.Quota)
	assert.EqualValues(t, 12, alice.Quota.PeriodUsedQuota)
	response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "reset_key_quota", KeyEntryID: alice.Id, ExpectedRev: &alice.Rev, ExpectedConfigVersion: &alice.Quota.ConfigVersion, OperationID: "allocation-test-reset"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	list = readStatus()
	assert.Zero(t, list.Keys[2].Quota.PeriodUsedQuota)
	assert.EqualValues(t, 12, list.Keys[2].Quota.LifetimeUsedQuota)
	model.InitChannelCache()
	assert.Contains(t, model.GetUserBoundModels(rootID), "alice-model")
	response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "delete_key", KeyEntryID: ids[0], ExpectedRev: &list.Keys[1].Rev})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	list = readStatus()
	require.Len(t, list.Keys, 2)
	assert.Equal(t, ids[2], list.Keys[0].Id)
	assert.Equal(t, ids[1], list.Keys[1].Id)
	var retired model.ChannelKeyEntry
	id, _ := strconv.ParseInt(ids[0], 10, 64)
	require.NoError(t, model.DB.First(&retired, id).Error)
	assert.Positive(t, retired.RetiredAt)
}

func TestChannelAllocationsDedupConservesUsageAndConflicts(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.InitializeChannelBudgets())
	selected := &model.Channel{Name: "allocation-dedup", Type: 1, Key: "shared-allocation\nshared-allocation\nshared-allocation", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeyMode: constant.MultiKeyModeRandom, MultiKeyUsers: map[int]int{2: rootID}, MultiKeyModelMappings: map[int]string{0: `{"gemma-10":"Ten","gemma-2":"Two"}`, 1: `{"gemma-2":"Two","gemma-10":"Ten"}`}}}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	for i, id := range selected.KeyEntryIDs {
		if i == 2 {
			continue
		}
		_, err := model.SetChannelBudgetLimit(t.Context(), model.BudgetScopeKey, id, 0, true, 100)
		require.NoError(t, err)
		r, err := model.ReserveChannelBudgets(t.Context(), model.BudgetReserveRequest{AttemptKey: fmt.Sprintf("dedup-charge-%d", id), Selection: model.BudgetSelection{ChannelID: selected.Id, AllocationID: id, AllocationRevision: selected.KeyEntryRevisions[i], UserID: rootID, Group: "default", ModelName: "m"}, ReserveQuota: 10})
		require.NoError(t, err)
		require.NoError(t, model.SettleChannelBudgets(t.Context(), model.BudgetSettleRequest{ReservationID: r.Id, Revision: 1, TotalActualQuota: int64(10 + i), Final: true}))
	}
	// Equal credentials with different upstream policies are not duplicates.
	protocolRev := selected.KeyEntryRevisions[1]
	protocolResponse := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_protocol", KeyEntryID: strconv.FormatInt(selected.KeyEntryIDs[1], 10), ExpectedRev: &protocolRev, UpstreamProtocol: common.GetPointer("chat")})
	var protocolResult struct {
		Success bool `json:"success"`
		Data    struct {
			Rev int64 `json:"rev"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(protocolResponse.Body.Bytes(), &protocolResult))
	require.True(t, protocolResult.Success, protocolResponse.Body.String())
	differentPolicies := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys"})
	var distinct struct {
		Success bool                `json:"success"`
		Data    channelKeyDedupPlan `json:"data"`
	}
	require.NoError(t, common.Unmarshal(differentPolicies.Body.Bytes(), &distinct))
	require.True(t, distinct.Success, differentPolicies.Body.String())
	assert.Empty(t, distinct.Data.Groups)
	protocolRev = protocolResult.Data.Rev
	protocolResponse = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_protocol", KeyEntryID: strconv.FormatInt(selected.KeyEntryIDs[1], 10), ExpectedRev: &protocolRev, UpstreamProtocol: common.GetPointer("inherit")})
	require.NoError(t, common.Unmarshal(protocolResponse.Body.Bytes(), &protocolResult))
	require.True(t, protocolResult.Success, protocolResponse.Body.String())
	// Names are independent policy too: unequal names prevent a merge, and
	// equal names survive on the stable survivor rather than being erased.
	const sharedName = "Named duplicate allocation"
	for i := range 2 {
		entry, err := model.ChannelKeyEntryByID(selected.Id, selected.KeyEntryIDs[i])
		require.NoError(t, err)
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_name", KeyEntryID: strconv.FormatInt(entry.Id, 10), ExpectedRev: &entry.ConfigRevision, Name: common.GetPointer(sharedName)})
		var saved struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
		require.True(t, saved.Success, response.Body.String())
		if i == 0 {
			differentNames := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys"})
			require.NoError(t, common.Unmarshal(differentNames.Body.Bytes(), &distinct))
			require.True(t, distinct.Success, differentNames.Body.String())
			assert.Empty(t, distinct.Data.Groups, "equal credential text cannot erase an independent name")
		}
	}
	previewResponse := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys"})
	var decoded struct {
		Success bool                `json:"success"`
		Data    channelKeyDedupPlan `json:"data"`
	}
	require.NoError(t, common.Unmarshal(previewResponse.Body.Bytes(), &decoded))
	require.True(t, decoded.Success, previewResponse.Body.String())
	require.Len(t, decoded.Data.Groups, 1, "row ordering does not change equal mapping policy for deduplication")
	plan := decoded.Data
	assert.EqualValues(t, 21, plan.Groups[0].MergedPeriodUsed)
	require.Len(t, plan.Groups[0].EntryIDs, 2)
	stale := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys", Apply: true, ExpectedRevision: &plan.Revision, PreviewToken: "wrong"})
	assert.Equal(t, http.StatusConflict, stale.Code)
	applied := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys", Apply: true, ExpectedRevision: &plan.Revision, PreviewToken: plan.PreviewToken})
	require.Equal(t, http.StatusOK, applied.Code, applied.Body.String())
	require.Contains(t, applied.Body.String(), `"retired_entries":1`)
	loaded, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.KeyEntryIDs, 2)
	assert.Equal(t, selected.KeyEntryIDs[0], loaded.KeyEntryIDs[0])
	assert.Equal(t, sharedName, loaded.KeyEntryNames[loaded.KeyEntryIDs[0]])
	assert.Equal(t, rootID, loaded.ChannelInfo.MultiKeyUsers[1])
	view, err := model.ReadChannelBudget(context.Background(), model.BudgetScopeKey, loaded.KeyEntryIDs[0])
	require.NoError(t, err)
	assert.EqualValues(t, 100, view.LimitQuota)
	assert.EqualValues(t, 21, view.PeriodUsedQuota)
	assert.EqualValues(t, 21, view.LifetimeUsedQuota)
	// Generic duplicate replacement must conflict instead of guessing survivor identity.
	_, err = model.UpdateChannelLocked(selected.Id, func(current *model.Channel) error { current.Key = "shared-allocation"; return nil })
	require.ErrorIs(t, err, model.ErrChannelKeyEntriesAmbiguous)
}

// A legacy task that persisted only credential text cannot prove which of two
// identical allocations it used, so every live allocation storing that text is
// skipped by deduplication until the task is terminal. A task holding a stable
// allocation id keeps its own allocation busy even though the ledger settled
// the reservation at submission.
func TestChannelAllocationsDedupSkipsRunningTasksWithoutAllocationId(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.InitializeChannelBudgets())
	const credential = "dedup-running-task-credential"
	selected := &model.Channel{Name: "allocation-dedup-tasks", Type: constant.ChannelTypeOpenAI, Key: credential + "\n" + credential, Models: "m", Group: "default", Status: common.ChannelStatusEnabled, Setting: common.GetPointer(`{"allow_duplicate_keys":true}`), ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom, MultiKeyUsers: map[int]int{0: rootID, 1: rootID}}}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	require.Len(t, selected.KeyEntryIDs, 2)
	first, second := selected.KeyEntryIDs[0], selected.KeyEntryIDs[1]
	// The task is persisted while its reservation is still pending, exactly as
	// the async submit path does, and only then does the ledger finalize the
	// charge; the task outlives both stages.
	reservation, err := model.ReserveChannelBudgets(t.Context(), model.BudgetReserveRequest{
		AttemptKey: fmt.Sprintf("dedup-running-task-%d", second), ReserveQuota: 4,
		Selection: model.BudgetSelection{ChannelID: selected.Id, AllocationID: second, AllocationRevision: selected.KeyEntryRevisions[1], UserID: rootID, Group: "default", ModelName: "m"},
	})
	require.NoError(t, err)
	stored, err := model.ReadChannelBudgetReservation(t.Context(), reservation.Id)
	require.NoError(t, err)
	require.Equal(t, model.BudgetReservationPhasePending, stored.Phase)
	task := model.Task{TaskID: "dedup-running-task", ChannelId: selected.Id, UserId: rootID, Quota: 4, Status: model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{Key: credential, BudgetReservationId: reservation.Id, AllocationId: second}}
	require.NoError(t, task.InsertWithContext(t.Context()))
	t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(&task).Error) })
	require.NoError(t, model.SettleChannelBudgets(t.Context(), model.BudgetSettleRequest{ReservationID: reservation.Id, Revision: 1, TotalActualQuota: 4, Final: true, TaskID: task.TaskID}))
	stored, err = model.ReadChannelBudgetReservation(t.Context(), reservation.Id)
	require.NoError(t, err)
	require.Equal(t, model.BudgetReservationPhaseSettled, stored.Phase)
	require.Equal(t, task.TaskID, stored.TaskId)
	var budget model.ChannelBudgetAccount
	require.NoError(t, model.DB.Where("scope_type = ? AND scope_id = ?", model.BudgetScopeKey, second).First(&budget).Error)
	assert.EqualValues(t, 4, budget.PeriodUsedQuota)
	assert.Zero(t, budget.ReservedQuota)

	readStatus := func() MultiKeyStatusResponse {
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "get_key_status"})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var decoded struct {
			Success bool                   `json:"success"`
			Data    MultiKeyStatusResponse `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &decoded))
		require.True(t, decoded.Success, response.Body.String())
		return decoded.Data
	}
	// assertSkipped proves through the management API that live allocations stay
	// protected while a legacy task could still be running on them, and that
	// applying a preview never retires a protected row.
	assertSkipped := func(t *testing.T, ambiguousAllocationIDs ...int64) channelKeyDedupPlan {
		t.Helper()
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys"})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var decoded struct {
			Success bool                `json:"success"`
			Data    channelKeyDedupPlan `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &decoded))
		require.True(t, decoded.Success, response.Body.String())
		assert.NotContains(t, response.Body.String(), credential)
		require.Len(t, decoded.Data.Groups, 1, "equal credentials still compare as one dedup group")
		skipped := map[string]bool{}
		for _, entry := range decoded.Data.Groups[0].Skipped {
			skipped[entry.ID] = true
		}
		for _, id := range ambiguousAllocationIDs {
			assert.True(t, skipped[strconv.FormatInt(id, 10)], "allocation %d may still hold a running task; got %+v", id, decoded.Data.Groups[0].Skipped)
		}
		before := readStatus()
		applied := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys", Apply: true, ExpectedRevision: &decoded.Data.Revision, PreviewToken: decoded.Data.PreviewToken})
		require.Equal(t, http.StatusOK, applied.Code, applied.Body.String())
		loaded, err := model.GetChannelById(selected.Id, true)
		require.NoError(t, err)
		after := readStatus()
		assert.Len(t, after.Keys, len(before.Keys), "apply never shrinks the list below the protected rows")
		for _, id := range ambiguousAllocationIDs {
			assert.Contains(t, loaded.KeyEntryIDs, id, "protected allocation %d survives", id)
		}
		return decoded.Data
	}

	// The stable allocation id keeps only its own allocation busy; the settled
	// reservation no longer holds quota but the running task still protects it.
	assertSkipped(t, second)

	// A legacy task without an allocation id cannot be attributed: every live
	// allocation with the identical credential stays protected.
	task.PrivateData.AllocationId = 0
	require.NoError(t, model.DB.Model(&task).Update("private_data", task.PrivateData).Error)
	assertSkipped(t, first, second)

	// Reordering does not let the ambiguity resolve itself; the apply above
	// advanced the channel revision, so the next actions read a fresh one.
	list := readStatus()
	require.Len(t, list.Keys, 2)
	assertSkipped(t, first, second)

	// Appending a third identical credential must not transfer attribution to
	// the newest row. The append is proven by the third row itself: the
	// management actions above leave `key` unchanged, so a lost or duplicated
	// append can never be mistaken for the expected three rows.
	list = readStatus()
	appended := putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"type":%d,"name":%q,"key":%q,"models":"m","group":"default","key_mode":"append","multi_key_mode":"random"}`, selected.Id, selected.Type, selected.Name, credential))
	require.Equal(t, http.StatusOK, appended.Code, appended.Body.String())
	var appendedResult struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(appended.Body.Bytes(), &appendedResult))
	require.True(t, appendedResult.Success, appended.Body.String())
	afterAppend := readStatus()
	require.Len(t, afterAppend.Keys, 3, "the append adds exactly one allocation")
	newest, err := strconv.ParseInt(afterAppend.Keys[2].Id, 10, 64)
	require.NoError(t, err, "rows: %+v", afterAppend.Keys)
	assert.NotContains(t, []int64{first, second}, newest)
	// Deduplication compares the owner too: an appended row is public, so bind it
	// to the same user as its identical siblings with a fresh row revision before
	// the group can be expected to hold three entries.
	assert.Zero(t, afterAppend.Keys[2].UserId)
	bind := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_user", KeyEntryID: afterAppend.Keys[2].Id, ExpectedRev: &afterAppend.Keys[2].Rev, UserId: common.GetPointer(rootID)})
	require.Equal(t, http.StatusOK, bind.Code, bind.Body.String())
	afterAppend = readStatus()
	require.Len(t, afterAppend.Keys, 3)
	assert.Equal(t, rootID, afterAppend.Keys[2].UserId)
	assertSkipped(t, first, second, newest)

	// Only a terminal task releases the ambiguity.
	require.NoError(t, model.DB.Model(&task).Update("status", model.TaskStatusSuccess).Error)
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var resolved struct {
		Success bool                `json:"success"`
		Data    channelKeyDedupPlan `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &resolved))
	require.True(t, resolved.Success, response.Body.String())
	require.Len(t, resolved.Data.Groups, 1)
	assert.Empty(t, resolved.Data.Groups[0].Skipped)
	require.Len(t, resolved.Data.Groups[0].EntryIDs, 3)
	applied := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "deduplicate_keys", Apply: true, ExpectedRevision: &resolved.Data.Revision, PreviewToken: resolved.Data.PreviewToken})
	require.Equal(t, http.StatusOK, applied.Code, applied.Body.String())
	loaded, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.KeyEntryIDs, 1, "only the survivor keeps the credential")
	assert.Equal(t, first, loaded.KeyEntryIDs[0], "the smallest id survives across reorders and appends")
	view, err := model.ReadChannelBudget(context.Background(), model.BudgetScopeKey, first)
	require.NoError(t, err)
	assert.EqualValues(t, 4, view.PeriodUsedQuota, "the settled usage is conserved on the survivor")
}

// Routing eligibility accepts the routing alias of a requested model in the
// channel list, a key allowlist and a group whitelist, while an unrestricted
// key keeps serving every channel model. The alias resolution itself is proven
// against ratio_setting.RoutingMatchModelName, never assumed.
func TestChannelAllocationsRoutingAliasScope(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.InitializeChannelBudgets())
	const aliased = "qwen3-max@thinking:on@temperature:0.2"
	const normalized = "qwen3-max"
	require.Equal(t, normalized, ratio_setting.RoutingMatchModelName(aliased))
	// The group whitelist holds both the normalized name and the plain model, so
	// neither case below can pass merely because the group filter was skipped.
	const plainModel = "plain-model"
	otherSettings, err := common.Marshal(&dto.ChannelOtherSettings{GroupModels: map[string][]string{"default": {normalized, plainModel}}})
	require.NoError(t, err)
	// Both storage styles must admit the request alias: a channel that lists the
	// normalized name and a channel that lists the alias itself. The Key
	// allowlist stores the normalized name in both cases, and the group whitelist
	// holds the normalized name as well.
	for _, listedModels := range []string{normalized + ",plain-model", aliased + ",plain-model"} {
		t.Run(listedModels, func(t *testing.T) {
			selected := &model.Channel{Name: "allocation-routing-alias " + listedModels, Type: constant.ChannelTypeOpenAI, Key: "alias-one\nalias-two", Models: listedModels, Group: "default", Status: common.ChannelStatusEnabled, OtherSettings: string(otherSettings),
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom, MultiKeyModels: map[int][]string{0: {normalized}}}}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			require.Len(t, selected.KeyEntryIDs, 2)
			reserve := func(name string, position int, modelName string) error {
				_, err := model.ReserveChannelBudgets(t.Context(), model.BudgetReserveRequest{
					AttemptKey: fmt.Sprintf("alias-%s-%d-%d", name, selected.Id, position), ReserveQuota: 1,
					Selection: model.BudgetSelection{ChannelID: selected.Id, AllocationID: selected.KeyEntryIDs[position], AllocationRevision: selected.KeyEntryRevisions[position], UserID: rootID, Group: "default", ModelName: modelName},
				})
				return err
			}
			assert.Equal(t, strings.Contains(listedModels, aliased), slices.Contains(selected.GetModels(), aliased))
			// The aliased request is admitted in both storage styles: a channel that
			// lists the normalized name resolves it through RoutingMatchModelName, and
			// a channel that lists the alias matches it exactly. The same request is
			// then admitted by the unrestricted Key, by the Key allowlist that stores
			// the normalized name, and by the group whitelist holding that name.
			require.NoError(t, reserve("channel-scope-alias", 1, aliased), "channel models %q", listedModels)
			require.NoError(t, reserve("allowlist-alias", 0, aliased))
			// Outside every scope: a model the channel does not list is refused.
			require.ErrorIs(t, reserve("unknown-model", 1, "unlisted-model"), model.ErrBudgetAllocationInvalid)
			// A channel model outside the Key allowlist is refused for that Key.
			require.ErrorIs(t, reserve("allowlist-plain", 0, plainModel), model.ErrBudgetAllocationInvalid)
			// An unrestricted Key serves every channel model the group also allows.
			require.NoError(t, reserve("all-plain", 1, plainModel))
		})
	}
}

func TestChannelAllocationsMappedModelScope(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	previousBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() { common.BatchUpdateEnabled = previousBatch })
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	t.Setenv("BATCH_UPDATE_ENABLED", "false")
	require.NoError(t, model.InitializeChannelBudgets())
	const alias = "deepseek-r1"
	const target = "DeepSeek-R1"
	const unrelated = "other-channel-model"
	for _, cacheEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cacheEnabled), func(t *testing.T) {
			common.MemoryCacheEnabled = cacheEnabled
			group := fmt.Sprintf("mapped-scope-%t", cacheEnabled)
			upstreamGroup := group + "-upstream"
			settings, err := common.Marshal(&dto.ChannelOtherSettings{GroupModels: map[string][]string{group: {alias, unrelated}, upstreamGroup: {target}}})
			require.NoError(t, err)
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "denied-key\nmapped-key", Models: alias + "," + unrelated, Group: group + "," + upstreamGroup,
				Status: common.ChannelStatusEnabled, ModelMapping: common.GetPointer(`{"deepseek-r1":"DeepSeek-R1"}`), OtherSettings: string(settings),
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
					MultiKeyScopeModes: map[int]string{0: "allowlist", 1: "allowlist"}, MultiKeyModels: map[int][]string{1: {target}}}}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			model.InitChannelCache()
			routed, err := model.GetRandomSatisfiedChannel(group, alias, 0, nil)
			require.NoError(t, err)
			require.NotNil(t, routed, "the mapped request alias must retain its public route")
			assert.Equal(t, channel.Id, routed.Id)
			visible, err := model.ModelsAvailableToUserGroups(t.Context(), []string{group}, rootID)
			require.NoError(t, err)
			assert.True(t, visible[alias])
			assert.False(t, visible[target], "the upstream target is not a client-facing channel model")
			assert.False(t, visible[unrelated], "the mapped Key still cannot serve an unrelated channel model")
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Set("id", rootID)
			require.Nil(t, middleware.SetupContextForSelectedChannel(c, routed, alias))
			assert.Equal(t, "mapped-key", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
			assert.Equal(t, alias, common.GetContextKeyString(c, constant.ContextKeyOriginalModel))
			allocation, ok := routed.ChannelAllocationByPosition(1)
			require.True(t, ok)
			selection := model.BudgetSelection{ChannelID: routed.Id, AllocationID: allocation.EntryID, AllocationRevision: allocation.Revision,
				UserID: rootID, Group: group, ModelName: alias}
			hold, err := model.ReserveChannelBudgets(t.Context(), model.BudgetReserveRequest{
				AttemptKey: fmt.Sprintf("mapped-scope-%d", routed.Id), Selection: selection, ReserveQuota: 1,
			})
			require.NoError(t, err, "authoritative budget admission must accept the same mapped Key capability")
			require.NotNil(t, hold)
			request := &dto.GeneralOpenAIRequest{Model: alias}
			info := &relaycommon.RelayInfo{OriginModelName: alias, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: alias}}
			require.NoError(t, helper.ModelMappedHelper(c, info, request))
			encoded, err := common.Marshal(request)
			require.NoError(t, err)
			var outgoing struct {
				Model string `json:"model"`
			}
			require.NoError(t, common.Unmarshal(encoded, &outgoing))
			assert.Equal(t, target, outgoing.Model)
			assert.Equal(t, alias, info.OriginModelName, "authorization and billing retain the requested identity")
			require.NoError(t, model.SettleChannelBudgets(t.Context(), model.BudgetSettleRequest{ReservationID: hold.Id, Revision: 1, Final: true}))

			for _, denied := range []string{"empty allowlist", "upstream-only model", "unrelated model", "different group", "group allows only upstream name"} {
				t.Run(denied, func(t *testing.T) {
					invalid := selection
					switch denied {
					case "empty allowlist":
						invalid.AllocationID = routed.KeyEntryIDs[0]
						invalid.AllocationRevision = routed.KeyEntryRevisions[0]
					case "upstream-only model":
						invalid.ModelName = target
					case "unrelated model":
						invalid.ModelName = unrelated
					case "different group":
						invalid.Group = "not-authorized"
					case "group allows only upstream name":
						invalid.Group = upstreamGroup
					}
					_, err := model.ReserveChannelBudgets(t.Context(), model.BudgetReserveRequest{
						AttemptKey: fmt.Sprintf("mapped-denied-%d-%s", routed.Id, denied), Selection: invalid, ReserveQuota: 1,
					})
					require.ErrorIs(t, err, model.ErrBudgetAllocationInvalid)
				})
			}
			t.Run("owned list with stale all mode stays fenced at budget admission", func(t *testing.T) {
				updated, err := model.MutateChannelKeyEntries(t.Context(), channel.Id, 0, func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
					entries[1].ScopeMode = "all"
					entries[1].ConfigRevision++
					return entries, nil, nil
				})
				require.NoError(t, err)
				assert.True(t, updated.KeyServesModel(1, alias), "the exact mapped target remains eligible")
				assert.False(t, updated.KeyServesModel(1, unrelated))
				for _, name := range []string{alias, unrelated} {
					attempt := selection
					attempt.AllocationRevision = updated.KeyEntryRevisions[1]
					attempt.ModelName = name
					hold, err := model.ReserveChannelBudgets(t.Context(), model.BudgetReserveRequest{
						AttemptKey: fmt.Sprintf("stale-all-scope-%d-%s", channel.Id, name), Selection: attempt, ReserveQuota: 1,
					})
					if name == unrelated {
						require.ErrorIs(t, err, model.ErrBudgetAllocationInvalid, "all mode cannot bypass a saved list in authoritative admission")
						assert.Nil(t, hold)
						continue
					}
					require.NoError(t, err)
					require.NotNil(t, hold)
					require.NoError(t, model.SettleChannelBudgets(t.Context(), model.BudgetSettleRequest{ReservationID: hold.Id, Revision: 1, Final: true}))
				}
			})
		})
	}
}

func TestChannelKeyProtocolMutationPreservesAllocationIdentity(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.InitializeChannelBudgets())
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic} {
		for _, cacheEnabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("type=%d/cache=%t", channelType, cacheEnabled), func(t *testing.T) {
				previousCache := common.MemoryCacheEnabled
				common.MemoryCacheEnabled = cacheEnabled
				t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
				const credential = "protocol-allocation-secret"
				channel := &model.Channel{Name: t.Name(), Type: channelType, Key: credential + "\n" + credential + "\nthird-protocol-secret", Models: "model-a,model-b", Group: "default", Status: common.ChannelStatusEnabled,
					ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3, MultiKeyModels: map[int][]string{1: {"model-b"}}, MultiKeyUsers: map[int]int{1: rootID}, MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}}}
				require.NoError(t, channel.Insert())
				t.Cleanup(func() { require.NoError(t, channel.Delete()) })
				require.Len(t, channel.KeyEntryIDs, 3)
				accounts := []model.ChannelBudgetAccount{{ScopeType: model.BudgetScopeKey, ScopeId: channel.KeyEntryIDs[1], ChannelId: channel.Id, Enabled: true, LimitQuota: 100, PeriodUsedQuota: 25, ReservedQuota: 5, ConfigVersion: 2}}
				require.NoError(t, model.DB.Create(&accounts).Error)
				model.InitChannelCache()
				targetID := strconv.FormatInt(channel.KeyEntryIDs[1], 10)
				revision := channel.KeyEntryRevisions[1]
				listRevision := channel.ChannelInfo.KeyEntryRevision
				response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_protocol", KeyEntryID: targetID, ExpectedRev: &revision, UpstreamProtocol: common.GetPointer("messages")})
				var result struct {
					Success bool `json:"success"`
					Data    struct {
						Revision int64  `json:"revision"`
						ID       string `json:"key_entry_id"`
						Rev      int64  `json:"rev"`
						Protocol string `json:"upstream_protocol"`
					} `json:"data"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				require.True(t, result.Success, response.Body.String())
				assert.Equal(t, targetID, result.Data.ID)
				assert.Equal(t, revision+1, result.Data.Rev)
				assert.Equal(t, listRevision+1, result.Data.Revision)
				assert.Equal(t, "messages", result.Data.Protocol)
				assert.NotContains(t, response.Body.String(), credential)
				loaded, err := model.GetChannelById(channel.Id, true)
				require.NoError(t, err)
				assert.Equal(t, map[int]string{1: "messages"}, loaded.ChannelInfo.MultiKeyUpstreamProtocols)
				assert.Equal(t, channel.KeyEntryIDs, loaded.KeyEntryIDs)
				assert.Equal(t, []int64{1, 2, 1}, loaded.KeyEntryRevisions)
				assert.Equal(t, channel.Key, loaded.Key)
				assert.Equal(t, channel.ChannelInfo.MultiKeyModels, loaded.ChannelInfo.MultiKeyModels)
				assert.Equal(t, channel.ChannelInfo.MultiKeyUsers, loaded.ChannelInfo.MultiKeyUsers)
				assert.Equal(t, channel.ChannelInfo.MultiKeyStatusList, loaded.ChannelInfo.MultiKeyStatusList)
				var storedAccounts []model.ChannelBudgetAccount
				require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&storedAccounts).Error)
				assert.Equal(t, accounts, storedAccounts)
				cached, err := model.CacheGetChannel(channel.Id)
				require.NoError(t, err)
				assert.Equal(t, loaded.ChannelInfo, cached.ChannelInfo)
				allocation, ok := cached.ChannelAllocationByPosition(1)
				require.True(t, ok)
				assert.Equal(t, "messages", allocation.UpstreamProtocol)
				assert.Equal(t, loaded.KeyEntryIDs[1], allocation.EntryID)

				stale := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_protocol", KeyEntryID: targetID, ExpectedRev: &revision, UpstreamProtocol: common.GetPointer("chat")})
				assert.Equal(t, http.StatusConflict, stale.Code)
				assert.Contains(t, stale.Body.String(), "channel_key_revision_conflict")
				order := []string{strconv.FormatInt(loaded.KeyEntryIDs[2], 10), targetID, strconv.FormatInt(loaded.KeyEntryIDs[0], 10)}
				// Move the selected allocation from index 1 to 0, despite equal credentials.
				order[0], order[1] = order[1], order[0]
				response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "reorder_keys", KeyEntryIDs: order, ExpectedRevision: &loaded.ChannelInfo.KeyEntryRevision})
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				loaded, err = model.GetChannelById(channel.Id, true)
				require.NoError(t, err)
				assert.Equal(t, channel.KeyEntryIDs[1], loaded.KeyEntryIDs[0])
				assert.Equal(t, "messages", loaded.KeyUpstreamProtocol(0))
				assert.Equal(t, "inherit", loaded.KeyUpstreamProtocol(2))
				list := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status"})
				var status struct {
					Success bool                   `json:"success"`
					Data    MultiKeyStatusResponse `json:"data"`
				}
				require.NoError(t, common.Unmarshal(list.Body.Bytes(), &status))
				require.True(t, status.Success, list.Body.String())
				require.Len(t, status.Data.Keys, 3)
				assert.Equal(t, targetID, status.Data.Keys[0].Id)
				assert.Equal(t, "messages", status.Data.Keys[0].UpstreamProtocol)
				assert.Equal(t, "inherit", status.Data.Keys[2].UpstreamProtocol)
				assert.NotContains(t, list.Body.String(), credential)
				// A stale general editor cannot write the derived projection.
				patch, err := common.Marshal(map[string]any{"id": channel.Id, "name": "protocol-renamed", "channel_info": map[string]any{"multi_key_upstream_protocols": map[int]string{0: "chat", 2: "responses"}}})
				require.NoError(t, err)
				response = putUpdateChannel(t, rootID, common.RoleRootUser, string(patch))
				var saved struct {
					Success bool `json:"success"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
				require.True(t, saved.Success, response.Body.String())
				loaded, err = model.GetChannelById(channel.Id, true)
				require.NoError(t, err)
				assert.Equal(t, map[int]string{0: "messages"}, loaded.ChannelInfo.MultiKeyUpstreamProtocols)
				rowRevision := loaded.KeyEntryRevisions[0]
				response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_protocol", KeyEntryID: targetID, ExpectedRev: &rowRevision, UpstreamProtocol: common.GetPointer("")})
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				require.True(t, result.Success, response.Body.String())
				assert.Equal(t, "inherit", result.Data.Protocol)
				entry, err := model.ChannelKeyEntryByID(channel.Id, channel.KeyEntryIDs[1])
				require.NoError(t, err)
				assert.Equal(t, "inherit", entry.UpstreamProtocol)
				assert.Equal(t, rowRevision+1, entry.ConfigRevision)
				var audits []model.AuditEventOutbox
				require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Find(&audits).Error)
				protocolAudits := 0
				for _, audit := range audits {
					var params map[string]any
					require.NoError(t, common.UnmarshalJsonStr(audit.ParamsJson, &params))
					if params["action"] != "set_key_protocol" || params["entry_id"] != targetID {
						continue
					}
					protocolAudits++
					assert.True(t, audit.Success)
					assert.Equal(t, rootID, audit.ActorUserId)
					assert.Contains(t, params, "rev")
					assert.Contains(t, params, "revision")
					assert.Contains(t, params, "upstream_protocol")
					encoded, err := common.Marshal(audit)
					require.NoError(t, err)
					assert.NotContains(t, string(encoded), credential)
				}
				assert.Equal(t, 2, protocolAudits, "only committed protocol saves enqueue success audits")
			})
		}
	}
}

func TestChannelKeyProtocolRejectsInvalidAndRollsBack(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "protocol-rollback-secret", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	entryID := strconv.FormatInt(channel.KeyEntryIDs[0], 10)
	rev := channel.KeyEntryRevisions[0]
	for _, tc := range []struct {
		name         string
		id           string
		rev          *int64
		protocol     *string
		index        *int
		listRevision *int64
		table        string
	}{
		{name: "index only", rev: &rev, index: common.GetPointer(0), protocol: common.GetPointer("chat")},
		{name: "missing revision", id: entryID, protocol: common.GetPointer("chat")},
		{name: "zero revision", id: entryID, rev: common.GetPointer(int64(0)), protocol: common.GetPointer("chat")},
		{name: "negative revision", id: entryID, rev: common.GetPointer(int64(-1)), protocol: common.GetPointer("chat")},
		{name: "stale row revision", id: entryID, rev: common.GetPointer(int64(99)), protocol: common.GetPointer("chat")},
		{name: "stale list revision", id: entryID, rev: &rev, listRevision: common.GetPointer(int64(99)), protocol: common.GetPointer("chat")},
		{name: "invalid list revision", id: entryID, rev: &rev, listRevision: common.GetPointer(int64(0)), protocol: common.GetPointer("chat")},
		{name: "missing protocol", id: entryID, rev: &rev},
		{name: "noncanonical id", id: "0" + entryID, rev: &rev, protocol: common.GetPointer("chat")},
		{name: "unknown id", id: "9223372036854775807", rev: &rev, protocol: common.GetPointer("chat")},
		{name: "invalid enum", id: entryID, rev: &rev, protocol: common.GetPointer("realtime")},
		{name: "mismatched index", id: entryID, rev: &rev, index: common.GetPointer(1), protocol: common.GetPointer("chat")},
		{name: "audit failure", id: entryID, rev: &rev, protocol: common.GetPointer("chat"), table: "audit_event_outbox"},
		{name: "ability failure", id: entryID, rev: &rev, protocol: common.GetPointer("responses"), table: "abilities"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			injected := false
			if tc.table != "" {
				const callback = "test:key-protocol-save-failure"
				database := model.DB
				require.NoError(t, database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == tc.table {
						injected = true
						_ = tx.AddError(gorm.ErrInvalidDB)
					}
				}))
				t.Cleanup(func() { require.NoError(t, database.Callback().Create().Remove(callback)) })
			}
			response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_protocol", KeyEntryID: tc.id, ExpectedRev: tc.rev, ExpectedRevision: tc.listRevision, KeyIndex: tc.index, UpstreamProtocol: tc.protocol})
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			require.Equal(t, tc.table != "", injected)
			loaded, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, channel.ChannelInfo, loaded.ChannelInfo)
			assert.Equal(t, channel.KeyEntryRevisions, loaded.KeyEntryRevisions)
			assert.Equal(t, "inherit", loaded.KeyUpstreamProtocol(0))
			var count int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Count(&count).Error)
			assert.Zero(t, count)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, channel.ChannelInfo, cached.ChannelInfo)
		})
	}
	// Legacy empty column values normalize on read, and single-key metadata
	// exposes the stable ID/revision needed for the same management action.
	require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[0]).Update("upstream_protocol", "").Error)
	list := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status"})
	var status struct {
		Success bool                   `json:"success"`
		Data    MultiKeyStatusResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &status))
	require.True(t, status.Success, list.Body.String())
	require.Len(t, status.Data.Keys, 1)
	assert.Equal(t, entryID, status.Data.Keys[0].Id)
	assert.Equal(t, "inherit", status.Data.Keys[0].UpstreamProtocol)
	for _, protocol := range []string{"chat", "responses", "messages", "inherit"} {
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_protocol", KeyEntryID: entryID, ExpectedRev: &rev, UpstreamProtocol: &protocol})
		var result struct {
			Success bool `json:"success"`
			Data    struct {
				Rev int64 `json:"rev"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		rev = result.Data.Rev
		loaded, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, protocol, loaded.KeyUpstreamProtocol(0))
	}
	// Ordinary credential rotation keeps the one provable allocation and policy.
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_protocol", KeyEntryID: entryID, ExpectedRev: &rev, UpstreamProtocol: common.GetPointer("responses")})
	var saved struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
	require.True(t, saved.Success, response.Body.String())
	patch := fmt.Sprintf(`{"id":%d,"key":"rotated-protocol-secret","key_mode":"replace"}`, channel.Id)
	response = putUpdateChannel(t, rootID, common.RoleRootUser, patch)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
	require.True(t, saved.Success, response.Body.String())
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, channel.KeyEntryIDs, loaded.KeyEntryIDs)
	assert.Equal(t, "responses", loaded.KeyUpstreamProtocol(0))
	assert.Greater(t, loaded.KeyEntryRevisions[0], rev)
	// Unsupported provider changes cannot retain an explicit dispatch policy.
	response = putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"type":%d}`, channel.Id, constant.ChannelTypeAzure))
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
	assert.False(t, saved.Success, response.Body.String())
	unsupported := &model.Channel{Name: "protocol-unsupported", Type: constant.ChannelTypeAzure, Key: "azure-secret", Models: "m", Group: "default"}
	require.NoError(t, unsupported.Insert())
	t.Cleanup(func() { require.NoError(t, unsupported.Delete()) })
	response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: unsupported.Id, Action: "set_key_protocol", KeyEntryID: strconv.FormatInt(unsupported.KeyEntryIDs[0], 10), ExpectedRev: &unsupported.KeyEntryRevisions[0], UpstreamProtocol: common.GetPointer("chat")})
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
	assert.False(t, saved.Success, response.Body.String())
}

func TestMultiKeyThreeRowModelScopeEditUsesFreshRevisions(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
	selected := &model.Channel{Name: "multi-key-three-row-scope", Type: constant.ChannelTypeOpenAI, Key: "scope-one\nscope-two\nscope-three", Models: "manual-model,model-b,model-a,model-c", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyModels: map[int][]string{1: {"model-b"}}, MultiKeyUsers: map[int]int{1: rootID},
			MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}}}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	require.Len(t, selected.KeyEntryIDs, 3)
	accounts := []model.ChannelBudgetAccount{
		{ScopeType: model.BudgetScopeKey, ScopeId: selected.KeyEntryIDs[1], ChannelId: selected.Id, Enabled: true, LimitQuota: 100, PeriodUsedQuota: 25, ReservedQuota: 5, ConfigVersion: 2},
		{ScopeType: model.BudgetScopeKey, ScopeId: selected.KeyEntryIDs[2], ChannelId: selected.Id, Enabled: true, LimitQuota: 250, PeriodUsedQuota: 40, ReservedQuota: 10, ConfigVersion: 3},
	}
	require.NoError(t, model.DB.Create(&accounts).Error)
	model.InitChannelCache()

	list := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "get_key_status"})
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	var decoded struct {
		Success bool                   `json:"success"`
		Data    MultiKeyStatusResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &decoded))
	require.True(t, decoded.Success, list.Body.String())
	require.Len(t, decoded.Data.Keys, 3)
	originalList := decoded.Data
	third := originalList.Keys[2]
	assert.EqualValues(t, 1, third.Rev)

	allow := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_models", KeyEntryID: third.Id, ExpectedRev: &third.Rev, ExpectedRevision: &originalList.Revision, Models: []string{"model-c", " model-new-a ", "model-new-z", "model-new-a", " "}, ScopeMode: common.GetPointer("allowlist")})
	require.Equal(t, http.StatusOK, allow.Code, allow.Body.String())
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			Revision      int64    `json:"revision"`
			ChannelModels []string `json:"channel_models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(allow.Body.Bytes(), &result))
	require.True(t, result.Success, allow.Body.String())
	wantModels := []string{"manual-model", "model-b", "model-a", "model-c", "model-new-a", "model-new-z"}
	assert.Equal(t, wantModels, result.Data.ChannelModels)
	loaded, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	assert.Equal(t, strings.Join(wantModels, ","), loaded.Models)
	assert.Equal(t, map[int][]string{1: {"model-b"}, 2: {"model-c", "model-new-a", "model-new-z"}}, loaded.ChannelInfo.MultiKeyModels)
	assert.Equal(t, "allowlist", loaded.ChannelInfo.MultiKeyScopeModes[2])
	assert.Equal(t, map[int]int{1: rootID}, loaded.ChannelInfo.MultiKeyUsers)
	assert.Equal(t, map[int]int{1: common.ChannelStatusManuallyDisabled}, loaded.ChannelInfo.MultiKeyStatusList)
	assert.Equal(t, selected.KeyEntryIDs, loaded.KeyEntryIDs)
	assert.Equal(t, []int64{originalList.Keys[0].Rev, originalList.Keys[1].Rev, third.Rev + 1}, loaded.KeyEntryRevisions)
	assert.Equal(t, originalList.Revision+1, loaded.ChannelInfo.KeyEntryRevision)
	assert.Equal(t, loaded.ChannelInfo.KeyEntryRevision, result.Data.Revision)
	assert.True(t, loaded.KeyServesModel(0, "model-new-a"), "an unchanged all-model key inherits the expanded catalog")
	assert.False(t, loaded.KeyServesModel(1, "model-new-a"), "a sibling allowlist must not expand")

	var entries []model.ChannelKeyEntry
	require.NoError(t, model.DB.Where("channel_id = ? AND retired_at = 0", selected.Id).Order("position").Find(&entries).Error)
	require.Len(t, entries, 3)
	assert.Equal(t, []string{"model-c", "model-new-a", "model-new-z"}, entries[2].KeyModels())
	var storedAccounts []model.ChannelBudgetAccount
	require.NoError(t, model.DB.Where("channel_id = ?", selected.Id).Order("scope_id").Find(&storedAccounts).Error)
	assert.Equal(t, accounts, storedAccounts, "a model scope edit preserves selected and sibling quota state")
	var abilities []model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", selected.Id).Order("model").Find(&abilities).Error)
	abilityModels := make([]string, len(abilities))
	for i, ability := range abilities {
		abilityModels[i] = ability.Model
		assert.True(t, ability.Enabled)
		assert.Equal(t, "default", ability.Group)
	}
	assert.ElementsMatch(t, wantModels, abilityModels)
	cached, err := model.CacheGetChannel(selected.Id)
	require.NoError(t, err)
	assert.Equal(t, loaded.Models, cached.Models)
	assert.Equal(t, loaded.ChannelInfo, cached.ChannelInfo)
	assert.True(t, model.IsChannelEnabledForGroupModel("default", "model-new-a", selected.Id), "the committed catalog must be routable without a full reload")

	var audits []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Order("id").Find(&audits).Error)
	require.Len(t, audits, 1, "one successful scope save enqueues exactly one audit")
	assert.True(t, audits[0].Success)
	assert.Equal(t, rootID, audits[0].ActorUserId)
	var auditParams struct {
		ID       int    `json:"id"`
		Action   string `json:"action"`
		EntryID  string `json:"entry_id"`
		Revision int64  `json:"revision"`
	}
	require.NoError(t, common.UnmarshalJsonStr(audits[0].ParamsJson, &auditParams))
	assert.Equal(t, selected.Id, auditParams.ID)
	assert.Equal(t, "set_key_models", auditParams.Action)
	assert.Equal(t, third.Id, auditParams.EntryID)
	assert.Equal(t, loaded.ChannelInfo.KeyEntryRevision, auditParams.Revision)

	list = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "get_key_status"})
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &decoded))
	require.True(t, decoded.Success, list.Body.String())
	require.Len(t, decoded.Data.Keys, 3)
	fresh := decoded.Data.Keys[2]
	assert.Equal(t, third.Rev+1, fresh.Rev)
	assert.Equal(t, originalList.Revision+1, decoded.Data.Revision)

	for _, tc := range []struct {
		name         string
		entryRev     int64
		listRev      int64
		scope        string
		failureTable string
		status       int
	}{
		{name: "stale selected key", entryRev: third.Rev, listRev: decoded.Data.Revision, scope: "allowlist", status: http.StatusConflict},
		{name: "stale channel list", entryRev: fresh.Rev, listRev: originalList.Revision, scope: "allowlist", status: http.StatusConflict},
		{name: "invalid scope", entryRev: fresh.Rev, listRev: decoded.Data.Revision, scope: "invalid", status: http.StatusOK},
		{name: "audit enqueue failure", entryRev: fresh.Rev, listRev: decoded.Data.Revision, scope: "allowlist", failureTable: "audit_event_outbox", status: http.StatusOK},
		{name: "ability write failure", entryRev: fresh.Rev, listRev: decoded.Data.Revision, scope: "allowlist", failureTable: "abilities", status: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			injected := false
			if tc.failureTable != "" {
				const callback = "test:key-model-save-failure"
				database := model.DB
				require.NoError(t, database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == tc.failureTable {
						injected = true
						_ = tx.AddError(gorm.ErrInvalidDB)
					}
				}))
				t.Cleanup(func() { require.NoError(t, database.Callback().Create().Remove(callback)) })
			}
			rejected := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_models", KeyEntryID: third.Id, ExpectedRev: &tc.entryRev, ExpectedRevision: &tc.listRev, Models: []string{"model-rejected-addition"}, ScopeMode: &tc.scope})
			require.Equal(t, tc.status, rejected.Code, rejected.Body.String())
			var failure struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(rejected.Body.Bytes(), &failure))
			assert.False(t, failure.Success, rejected.Body.String())
			assert.Equal(t, tc.failureTable != "", injected, "the requested persistence boundary must reject the write")
			stored, err := model.GetChannelById(selected.Id, true)
			require.NoError(t, err)
			assert.Equal(t, loaded.Models, stored.Models, "a rejected save cannot append to the catalog")
			assert.Equal(t, loaded.ChannelInfo, stored.ChannelInfo)
			assert.Equal(t, loaded.KeyEntryRevisions, stored.KeyEntryRevisions)
			var storedEntries []model.ChannelKeyEntry
			require.NoError(t, model.DB.Where("channel_id = ? AND retired_at = 0", selected.Id).Order("position").Find(&storedEntries).Error)
			assert.Equal(t, entries, storedEntries)
			var storedAccounts []model.ChannelBudgetAccount
			require.NoError(t, model.DB.Where("channel_id = ?", selected.Id).Order("scope_id").Find(&storedAccounts).Error)
			assert.Equal(t, accounts, storedAccounts)
			var storedAbilities []model.Ability
			require.NoError(t, model.DB.Where("channel_id = ?", selected.Id).Order("model").Find(&storedAbilities).Error)
			assert.Equal(t, abilities, storedAbilities)
			var storedAudits []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Order("id").Find(&storedAudits).Error)
			assert.Equal(t, audits, storedAudits, "rejected writes leave no new successful audit, including after a later ability failure")
			cached, err := model.CacheGetChannel(selected.Id)
			require.NoError(t, err)
			assert.Equal(t, loaded.Models, cached.Models)
			assert.Equal(t, loaded.ChannelInfo, cached.ChannelInfo)
			assert.False(t, model.IsChannelEnabledForGroupModel("default", "model-rejected-addition", selected.Id))
		})
	}

	deny := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "set_key_models", KeyEntryID: fresh.Id, ExpectedRev: &fresh.Rev, ExpectedRevision: &decoded.Data.Revision, Models: []string{}, ScopeMode: common.GetPointer("allowlist")})
	require.Equal(t, http.StatusOK, deny.Code, deny.Body.String())
	result.Success = false
	require.NoError(t, common.Unmarshal(deny.Body.Bytes(), &result))
	require.True(t, result.Success, deny.Body.String())
	assert.Equal(t, wantModels, result.Data.ChannelModels)
	stored, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	assert.Equal(t, loaded.Models, stored.Models, "an empty explicit allowlist must not shrink the catalog")
	assert.Equal(t, "allowlist", stored.ChannelInfo.MultiKeyScopeModes[2])
	assert.Empty(t, stored.ChannelInfo.MultiKeyModels[2])
	assert.True(t, stored.KeyServesModel(0, "model-new-a"))
	assert.False(t, stored.KeyServesModel(2, "model-new-a"))
	assert.Equal(t, fresh.Rev+1, stored.KeyEntryRevisions[2])
	assert.Equal(t, loaded.KeyEntryRevisions[:2], stored.KeyEntryRevisions[:2])
	assert.Equal(t, loaded.ChannelInfo.MultiKeyUsers, stored.ChannelInfo.MultiKeyUsers)
	assert.Equal(t, loaded.ChannelInfo.MultiKeyStatusList, stored.ChannelInfo.MultiKeyStatusList)
	assert.Equal(t, decoded.Data.Revision+1, result.Data.Revision)
	assert.Equal(t, result.Data.Revision, stored.ChannelInfo.KeyEntryRevision)
	storedAccounts = nil
	require.NoError(t, model.DB.Where("channel_id = ?", selected.Id).Order("scope_id").Find(&storedAccounts).Error)
	assert.Equal(t, accounts, storedAccounts)
	cached, err = model.CacheGetChannel(selected.Id)
	require.NoError(t, err)
	assert.Equal(t, stored.Models, cached.Models)
	assert.False(t, cached.KeyServesModel(2, "model-new-a"))
	audits = nil
	require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Order("id").Find(&audits).Error)
	require.Len(t, audits, 2, "only the additive save and empty-allowlist save enqueue audits")
	for _, audit := range audits {
		assert.True(t, audit.Success)
		encoded, err := common.Marshal(audit)
		require.NoError(t, err)
		for _, credential := range selected.GetKeys() {
			assert.NotContains(t, string(encoded), credential)
		}
	}
}

func TestUpdateChannelKeepsCurrentKeyState(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	for _, tc := range []struct {
		name       string
		reorder    bool
		changeMode bool
		concurrent bool
	}{
		{name: "reordered keys retain scopes and bindings", reorder: true},
		{name: "configuration preserves a concurrent metadata edit", concurrent: true},
		{name: "explicit mode preserves a concurrent metadata edit", changeMode: true, concurrent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &model.Channel{Name: "key-state-edit", Type: constant.ChannelTypeOpenAI,
				Key: "sk-first\nsk-second", Models: "model-a,model-b", Group: "default",
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
					MultiKeyModels: map[int][]string{0: {"model-a"}, 1: {"model-b"}}, MultiKeyUsers: map[int]int{1: rootID}},
			}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			body := map[string]any{"id": channel.Id, "name": "renamed-key-state", "type": channel.Type,
				"models": channel.Models, "group": channel.Group}
			if tc.reorder {
				body["key"], body["key_mode"] = "sk-second\nsk-first", "replace"
			}
			if tc.changeMode {
				body["multi_key_mode"] = "polling"
			}
			injected := false
			if tc.concurrent {
				// Commit another writer's metadata after the handler captures its
				// original projected row, before the atomic edit acquires its lock.
				// Injecting inside the edit's UPDATE would open a second transaction
				// while the first already owns the row (or SQLite's writer lock).
				const callback = "test:channel-edit-current-key-state"
				require.NoError(t, model.DB.Callback().Query().After("gorm:after_query").Register(callback, func(tx *gorm.DB) {
					editing, ok := tx.Statement.Dest.(*model.Channel)
					if !ok || editing.Id != channel.Id || injected {
						return
					}
					injected = true
					_, err := model.UpdateChannelLocked(channel.Id, func(stored *model.Channel) error {
						stored.ChannelInfo.MultiKeyModels = map[int][]string{1: {"model-a"}}
						stored.ChannelInfo.MultiKeyUsers = map[int]int{0: rootID}
						stored.ChannelInfo.MultiKeyStatusList = map[int]int{0: common.ChannelStatusManuallyDisabled}
						stored.ChannelInfo.MultiKeyPollingIndex = 1
						return nil
					})
					if err != nil {
						tx.AddError(err)
					}
				}))
				t.Cleanup(func() { require.NoError(t, model.DB.Callback().Query().Remove(callback)) })
			}
			payload, err := common.Marshal(body)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
			var result struct {
				Success bool          `json:"success"`
				Data    model.Channel `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			loaded, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, "renamed-key-state", loaded.Name)
			assert.Equal(t, 2, loaded.ChannelInfo.MultiKeySize)
			if tc.reorder {
				assert.Equal(t, "sk-second\nsk-first", loaded.Key)
				assert.Equal(t, map[int][]string{0: {"model-b"}, 1: {"model-a"}}, loaded.ChannelInfo.MultiKeyModels)
				assert.Equal(t, map[int]int{0: rootID}, loaded.ChannelInfo.MultiKeyUsers)
				key, index, apiErr := loaded.GetNextEnabledKeyFor("model-b", rootID)
				require.Nil(t, apiErr)
				assert.Equal(t, "sk-second", key)
				assert.Zero(t, index)
			}
			if tc.concurrent {
				require.True(t, injected)
				assert.Equal(t, map[int][]string{1: {"model-a"}}, loaded.ChannelInfo.MultiKeyModels)
				assert.Equal(t, map[int]int{0: rootID}, loaded.ChannelInfo.MultiKeyUsers)
				assert.Equal(t, map[int]int{0: common.ChannelStatusManuallyDisabled}, loaded.ChannelInfo.MultiKeyStatusList)
				assert.Equal(t, 1, loaded.ChannelInfo.MultiKeyPollingIndex)
			}
			mode := constant.MultiKeyModeRandom
			if tc.changeMode {
				mode = constant.MultiKeyModePolling
			}
			assert.Equal(t, mode, loaded.ChannelInfo.MultiKeyMode)
			assert.Equal(t, loaded.ChannelInfo, result.Data.ChannelInfo)
		})
	}
}

// TestUpdateChannelConvertsSingleKeyChannel pins the single-key to multi-key
// conversion: the existing key stays the first key and later keys are appended.
func TestUpdateChannelConvertsSingleKeyChannel(t *testing.T) {
	rootID := setupChannelCreateTest(t)

	for _, tc := range []struct {
		name     string
		request  map[string]any
		wantKeys string
		wantMode constant.MultiKeyMode
	}{
		{
			name:     "append submitted keys",
			request:  map[string]any{"to_multi_key": true, "multi_key_mode": "polling", "key": "sk-second\nsk-third", "key_mode": "append"},
			wantKeys: "sk-first\nsk-second\nsk-third",
			wantMode: constant.MultiKeyModePolling,
		},
		{
			name:     "keep only the existing key",
			request:  map[string]any{"to_multi_key": true},
			wantKeys: "sk-first",
			wantMode: constant.MultiKeyModeRandom,
		},
		{
			name:     "replace with submitted keys",
			request:  map[string]any{"to_multi_key": true, "key": "sk-second", "key_mode": "replace"},
			wantKeys: "sk-second",
			wantMode: constant.MultiKeyModeRandom,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &model.Channel{Name: "single-to-multi-" + tc.name, Type: 1, Key: "sk-first", Models: "model-a", Group: "default"}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })

			body := map[string]any{"id": channel.Id, "name": channel.Name, "type": 1, "models": "model-a", "group": "default"}
			for field, value := range tc.request {
				body[field] = value
			}
			payload, err := common.Marshal(body)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
			var result struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())

			loaded, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.True(t, loaded.ChannelInfo.IsMultiKey)
			assert.Equal(t, tc.wantKeys, loaded.Key)
			assert.Equal(t, tc.wantMode, loaded.ChannelInfo.MultiKeyMode)
			assert.Equal(t, len(loaded.GetKeys()), loaded.ChannelInfo.MultiKeySize)

			// Every key is usable, so the channel still routes the model.
			_, _, apiErr := loaded.GetNextEnabledKeyFor("model-a", 0)
			assert.Nil(t, apiErr)
			assert.Equal(t, []string{"model-a"}, loaded.PublicModels())
		})
	}

	t.Run("a JSON key channel keeps refusing the conversion", func(t *testing.T) {
		channel := &model.Channel{Name: "codex-single-to-multi", Type: constant.ChannelTypeCodex, Models: "model-a", Group: "default",
			Key: `{"access_token":"token","account_id":"account"}`}
		require.NoError(t, channel.Insert())
		t.Cleanup(func() { require.NoError(t, channel.Delete()) })
		payload, err := common.Marshal(map[string]any{"id": channel.Id, "name": channel.Name, "type": constant.ChannelTypeCodex, "models": "model-a", "group": "default", "to_multi_key": true})
		require.NoError(t, err)
		response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
		var result struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.False(t, result.Success)
		assert.NotEmpty(t, result.Message)
		loaded, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.False(t, loaded.ChannelInfo.IsMultiKey)
	})
}

// TestDistributeRoutesBoundKeyAndFallsBackWhenNoKeyServes walks the HTTP
// distribution middleware: a key bound to the user routes that user to the
// channel even outside the user's group with the very key scoped to the model
// (AC1, AC2, AC6), no other user reaches it, and a channel whose remaining keys
// cannot serve the model hands the request to another channel instead of
// forwarding it without a key (AC8).
func TestDistributeRoutesBoundKeyAndFallsBackWhenNoKeyServes(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupChannelCreateTest(t)
	database := model.DB
	// Distribution reads the channel cache, so the fixture keeps it enabled.
	common.MemoryCacheEnabled = true

	const boundUserId, otherUserId = 9301, 9302
	highPriority, lowPriority := int64(50), int64(1)
	channels := []*model.Channel{
		{Id: 9401, Name: "bound", Type: constant.ChannelTypeOpenAI, Key: "sk-public\nsk-bound", Status: common.ChannelStatusEnabled,
			Models: "shared-model,bound-model", Group: "vip", Priority: &highPriority,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
				MultiKeyModels: map[int][]string{0: {"shared-model"}, 1: {"bound-model"}},
				MultiKeyUsers:  map[int]int{1: boundUserId}}},
		{Id: 9402, Name: "gap", Type: constant.ChannelTypeOpenAI, Key: "sk-gap\nsk-other", Status: common.ChannelStatusEnabled,
			Models: "flaky-model", Group: "default", Priority: &highPriority,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
				MultiKeyModels:     map[int][]string{0: {"flaky-model"}, 1: {"other-model"}},
				MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled}}},
		{Id: 9403, Name: "fallback", Type: constant.ChannelTypeOpenAI, Key: "sk-fallback", Status: common.ChannelStatusEnabled,
			Models: "flaky-model", Group: "default", Priority: &lowPriority},
	}
	// The shared fixture reuses one database, so a row left by an earlier
	// interrupted run must not decide this test's channel ids.
	for _, channel := range channels {
		require.NoError(t, channel.Delete())
		require.NoError(t, database.Create(channel).Error)
		require.NoError(t, channel.AddAbilities(database))
		t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	}
	model.InitChannelCache()

	distribute := func(userId int, modelName string) *gin.Context {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"`+modelName+`"}`)))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", userId)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		middleware.Distribute()(c)
		return c
	}

	// AC1/AC2/AC6: the bound user reaches the vip channel outside their group,
	// and the key scoped to the requested model is the one used.
	boundRequest := distribute(boundUserId, "bound-model")
	require.Equal(t, 9401, common.GetContextKeyInt(boundRequest, constant.ContextKeyChannelId), boundRequest.Writer.Header())
	assert.Equal(t, "sk-bound", common.GetContextKeyString(boundRequest, constant.ContextKeyChannelKey))
	assert.True(t, service.UserBoundChannelRouted(boundRequest))

	// AC1: another user never reaches the bound key; no channel serves the model
	// publicly, so the request is rejected instead of being forwarded.
	otherRequest := distribute(otherUserId, "bound-model")
	require.Equal(t, http.StatusServiceUnavailable, otherRequest.Writer.Status())
	assert.True(t, otherRequest.IsAborted())
	assert.Empty(t, common.GetContextKeyString(otherRequest, constant.ContextKeyChannelKey))

	// AC8: the highest-priority channel has no enabled key serving the model, so
	// the request switches to the next channel and that channel stays enabled.
	fallbackRequest := distribute(otherUserId, "flaky-model")
	assert.False(t, fallbackRequest.IsAborted(), "the request reaches the relay handler instead of failing")
	assert.Equal(t, 9403, common.GetContextKeyInt(fallbackRequest, constant.ContextKeyChannelId))
	assert.Equal(t, "sk-fallback", common.GetContextKeyString(fallbackRequest, constant.ContextKeyChannelKey))
	gapChannel, err := model.GetChannelById(9402, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusEnabled, gapChannel.Status, "a channel without an eligible key is not disabled")
}

// TestMultiKeyStatusKeyPreview pins the masked preview of every key: a short key
// keeps at most its tail, long keys show an identifying prefix and suffix, and
// structured credentials expose only approved identifiers, never secret fields.
func TestMultiKeyStatusKeyPreview(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	cases := []struct {
		name string
		key  string
		want string
	}{
		{name: "short", key: "sk1234567", want: "…67"},
		{name: "short auth in compound", key: "abc|integration-app-id", want: "…"},
		{name: "baidu client credentials", key: "client-id|client-secret", want: "…"},
		{name: "one character", key: "x", want: "…"},
		{name: "two characters", key: "yz", want: "…"},
		{name: "three characters", key: "qrs", want: "…rs"},
		{name: "sk threshold", key: "sk-abcdefghijklmnop", want: "sk-abcd…mnop"},
		{name: "sk below threshold", key: "sk-abcdefghijklmno", want: "…no"},
		{name: "plain threshold", key: "abcd12345678wxyz", want: "abcd…wxyz"},
		{name: "plain below threshold", key: "abcd1234567wxyz", want: "…yz"},
		{name: "unicode threshold", key: "甲乙丙丁一二三四五六七八天地玄黄", want: "甲乙丙丁…天地玄黄"},
		{name: "email", key: `{"type":"service_account","client_email":"svc@example.iam.gserviceaccount.com","private_key":"private-key-secret"}`, want: "svc@example.iam.gserviceaccount.com"},
		{name: "project", key: `{"type":"service_account","project_id":"vertex-project","private_key":"private-key-secret"}`, want: "vertex-project"},
		{name: "unknown object", key: `{"access_token":"unknown-object-secret"}`, want: "…"},
		{name: "malformed object", key: `{"access_token":"malformed-secret"`, want: "…"},
		{name: "array", key: `["array-secret"]`, want: "…"},
		{name: "quoted string", key: `"quoted-secret"`, want: "…"},
		{name: "plugin label", key: `{"type":"plugin_credential","plugin":"preview-fixture","label":"demo account","account_id":"account-1","data":{"token":"plugin-data-secret"},"headers":{"Authorization":"Bearer plugin-header-secret"},"query":{"token":"plugin-query-secret"}}`, want: "demo account"},
		{name: "plugin account", key: `{"type":"plugin_credential","plugin":"preview-fixture","account_id":"account-2","data":{"token":"plugin-data-secret"}}`, want: "account-2"},
	}
	keys := make([]string, len(cases))
	for i, tc := range cases {
		keys[i] = tc.key
	}
	channel := &model.Channel{Name: "multi-key-preview", Type: constant.ChannelTypeVertexAi, Other: `{"default":"us-central1"}`,
		Models: "model-a", Group: "default",
		Key:         strings.Join(keys, "\n"),
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: len(keys), MultiKeyMode: constant.MultiKeyModeRandom},
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })

	recorder := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_key_status", Page: 1, PageSize: 50})
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			Keys []KeyStatus `json:"keys"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	require.True(t, result.Success, recorder.Body.String())
	require.Len(t, result.Data.Keys, len(cases))
	for i, tc := range cases {
		preview := result.Data.Keys[i].KeyPreview
		assert.Equal(t, tc.want, preview, tc.name)
		assert.NotContains(t, preview, tc.key, "the preview must never expose a complete credential: %s", tc.name)
		assert.LessOrEqual(t, len([]rune(preview)), 40)
	}
	body := recorder.Body.String()
	for _, secret := range []string{"sk1234567", "sk-abcdefghijklmnop", "abc|integration-app-id", "client-id|client-secret", "private_key", "private-key-secret", "unknown-object-secret", "malformed-secret", "array-secret", "quoted-secret", "plugin-data-secret", "plugin-header-secret", "plugin-query-secret"} {
		assert.NotContains(t, body, secret, "the response must not carry credentials or structured secret fields")
	}
	assert.NotContains(t, result.Data.Keys[1].KeyPreview, "abc", "the complete short authentication component must remain hidden")
	assert.Equal(t, "…", maskKeyPreview("-----BEGIN PRIVATE KEY-----\nprivate-key-secret\n-----END PRIVATE KEY-----"), "a multiline credential must not expose raw fragments")
}

// TestChannelTestKeySelection pins how a channel test chooses its key: an
// unnamed test keeps the automatic selection, a named key is validated against
// the channel and the tested model, and a failure is attributed to the tested
// key only, so it never disables the channel or another key.
func TestChannelTestKeySelection(t *testing.T) {
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousAutoDisable })
	common.AutomaticDisableChannelEnabled = true

	multiKey := &model.Channel{Id: 11, Type: constant.ChannelTypeOpenAI, Key: "sk-first\nsk-second", Models: "model-a,model-b", Group: "default",
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyModels:     map[int][]string{1: {"model-b"}},
			MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}}}
	singleKey := &model.Channel{Id: 12, Type: constant.ChannelTypeOpenAI, Key: "sk-single", Models: "model-a", Group: "default"}

	t.Run("no key index keeps the automatic selection", func(t *testing.T) {
		require.NoError(t, checkChannelTestKey(multiKey, -1, "model-a"))
		require.NoError(t, checkChannelTestKey(singleKey, -1, "model-a"))
	})

	t.Run("a covered key is accepted even while it is disabled", func(t *testing.T) {
		// Key #2 is disabled and scoped to model-b; an operator may still test it
		// to learn whether it recovered.
		require.NoError(t, checkChannelTestKey(multiKey, 1, "model-b"))
	})

	t.Run("an unknown or out-of-range key is rejected", func(t *testing.T) {
		for _, keyIndex := range []int{2, 9} {
			err := checkChannelTestKey(multiKey, keyIndex, "model-a")
			var keyErr *channelTestKeyError
			require.ErrorAs(t, err, &keyErr)
			assert.Equal(t, types.ErrorCodeInvalidRequest, keyErr.code)
			assert.Contains(t, keyErr.Error(), "does not exist")
		}
		err := checkChannelTestKey(singleKey, 0, "model-a")
		var keyErr *channelTestKeyError
		require.ErrorAs(t, err, &keyErr)
		assert.Equal(t, types.ErrorCodeInvalidRequest, keyErr.code)
		assert.Contains(t, keyErr.Error(), "multi-key mode")
	})

	t.Run("a key outside its model scope is rejected with the model named", func(t *testing.T) {
		err := checkChannelTestKey(multiKey, 1, "model-a")
		var keyErr *channelTestKeyError
		require.ErrorAs(t, err, &keyErr)
		assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, keyErr.code)
		assert.Contains(t, keyErr.Error(), "key #2")
		assert.Contains(t, keyErr.Error(), "model-a")
	})

	t.Run("a rejected test never reaches the relay or the disable path", func(t *testing.T) {
		result := testChannel(t.Context(), multiKey, 0, "model-a", "", false, 9)
		var keyErr *channelTestKeyError
		require.ErrorAs(t, result.localErr, &keyErr)
		require.Nil(t, result.newAPIError, "a rejected key is reported as a local failure only")
		require.Equal(t, 9, result.keyIndex)
	})

	t.Run("a failure is attributed to the key that served the test", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		require.Nil(t, middleware.SetupChannelTestContext(ctx, multiKey, "model-b", "sk-second", 1))
		assert.Equal(t, 1, servedTestKeyIndex(ctx, multiKey))

		require.Nil(t, middleware.SetupChannelTestContext(ctx, singleKey, "model-a", "sk-single", 0))
		assert.Equal(t, -1, servedTestKeyIndex(ctx, singleKey), "a single-key channel has no key index")
	})
}

// TestChannelTestNamedKeyFailureOnlyDisablesThatKey proves the consequence of a
// named-key test: the tested key can be auto-disabled, while the channel and the
// other keys stay usable.
func TestChannelTestNamedKeyFailureOnlyDisablesThatKey(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupChannelCreateTest(t)
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousAutoDisable })
	common.AutomaticDisableChannelEnabled = true

	autoBan := 1
	channel := &model.Channel{Name: "multi-key-test-failure", Type: constant.ChannelTypeOpenAI, Key: "sk-first\nsk-second",
		Models: "model-a", Group: "default", Status: common.ChannelStatusEnabled, AutoBan: &autoBan,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.Nil(t, middleware.SetupChannelTestContext(ctx, channel, "model-a", "sk-first", 0))
	usingKey := common.GetContextKeyString(ctx, constant.ContextKeyChannelKey)
	require.Equal(t, "sk-first", usingKey)

	processChannelError(ctx, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, usingKey, channel.GetAutoBan()),
		types.NewError(fmt.Errorf("upstream rejected the key"), types.ErrorCodeChannelInvalidKey), nil)

	// The disable runs in the background; the notice path also has to finish.
	var loaded *model.Channel
	require.Eventually(t, func() bool {
		var err error
		loaded, err = model.GetChannelById(channel.Id, true)
		return err == nil && len(loaded.ChannelInfo.MultiKeyStatusList) == 1
	}, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, common.ChannelStatusEnabled, loaded.Status, "the channel stays enabled while another key works")
	assert.Equal(t, map[int]int{0: common.ChannelStatusAutoDisabled}, loaded.ChannelInfo.MultiKeyStatusList,
		"only the tested key is disabled")

	// The healthy key still serves requests, and the channel is not lost.
	key, index, apiErr := loaded.GetNextEnabledKeyFor("model-a", 0)
	require.Nil(t, apiErr)
	assert.Equal(t, 1, index)
	assert.Equal(t, "sk-second", key)
}

// newMultiKeyModelServer serves an OpenAI-compatible /v1/models whose answer
// depends on the bearer key, so a test can prove which key reached the upstream.
func newMultiKeyModelServer(t *testing.T, modelsByKey map[string][]string, failingKeys ...string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/models", r.URL.Path)
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		for _, failingKey := range failingKeys {
			if key == failingKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		models, ok := modelsByKey[key]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		data := make([]map[string]string, 0, len(models))
		for _, modelName := range models {
			data = append(data, map[string]string{"id": modelName})
		}
		body, err := common.Marshal(map[string]any{"object": "list", "data": data})
		require.NoError(t, err)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestChannelEditDiscoveryKeepsAllKeyResultsAndExistingModels(t *testing.T) {
	setupChannelCreateTest(t)
	server := newMultiKeyModelServer(t, map[string][]string{
		"first-key":    {"shared", "first"},
		"disabled-key": {"second", "shared"},
	}, "failed-key")
	channel := &model.Channel{Name: "all-key-discovery", Type: constant.ChannelTypeOpenAI, Key: "first-key\nfailed-key\ndisabled-key", BaseURL: &server.URL,
		Models: "manual,previous", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3, MultiKeyModels: map[int][]string{1: {"previous"}}, MultiKeyStatusList: map[int]int{2: common.ChannelStatusManuallyDisabled}}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	for _, preview := range []bool{false, true} {
		t.Run(fmt.Sprintf("preview=%t", preview), func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			if preview {
				body, err := common.Marshal(fetchModelsRequest{ChannelID: channel.Id})
				require.NoError(t, err)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				FetchModels(c)
			} else {
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/fetch_models/"+strconv.Itoa(channel.Id), nil)
				c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
				FetchUpstreamModels(c)
			}
			var result struct {
				Success bool                   `json:"success"`
				Partial bool                   `json:"partial"`
				Data    []string               `json:"data"`
				Results []MultiKeyModelsResult `json:"results"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
			require.True(t, result.Success, w.Body.String())
			assert.True(t, result.Partial)
			assert.Equal(t, []string{"shared", "first", "second"}, result.Data)
			require.Len(t, result.Results, 3)
			assert.NotEmpty(t, result.Results[1].Error)
			assert.Equal(t, []string{"second", "shared"}, result.Results[2].Models)
			assert.False(t, result.Results[2].Skipped)
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, "manual,previous", stored.Models)
			assert.Equal(t, []string{"previous"}, stored.ChannelInfo.MultiKeyModels[1])
		})
	}
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	_, _, err = collectPendingUpstreamModelChanges(t.Context(), stored, stored.GetOtherSettings())
	require.Error(t, err, "an incomplete union must not become automatic removal evidence")
}

func TestKeyDiscoveryAdditionsPreserveMappingAndSiblingScope(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	originalMapping := `{"public":"upstream-original"}`
	channel := &model.Channel{Name: "key-mapping-save", Type: constant.ChannelTypeOpenAI, Key: "selected-key\nsibling-key", Models: "manual,public,sibling-model", ModelMapping: &originalMapping, Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyModels: map[int][]string{0: {"public"}, 1: {"sibling-model"}}, MultiKeyUsers: map[int]int{1: rootID}}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	entryID, rev := strconv.FormatInt(stored.KeyEntryIDs[0], 10), stored.KeyEntryRevisions[0]
	request := MultiKeyManageRequest{ChannelId: channel.Id, Action: "set_key_models", KeyEntryID: entryID, ExpectedRev: &rev,
		Models: []string{"new-model"}, AddModels: true}
	response := postMultiKeyManage(t, rootID, request)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	updated, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "manual,public,sibling-model,new-model", updated.Models)
	assert.ElementsMatch(t, []string{"public", "new-model"}, updated.ChannelInfo.MultiKeyModels[0])
	assert.Equal(t, []string{"sibling-model"}, updated.ChannelInfo.MultiKeyModels[1])
	assert.Equal(t, rootID, updated.ChannelInfo.MultiKeyUsers[1])
	require.NotNil(t, updated.ModelMapping)
	assert.JSONEq(t, originalMapping, *updated.ModelMapping)
	assert.Equal(t, stored.KeyEntryRevisions[1], updated.KeyEntryRevisions[1])
	request.Models = []string{"must-not-be-added"}
	conflict := postMultiKeyManage(t, rootID, request)
	assert.Equal(t, http.StatusConflict, conflict.Code, conflict.Body.String())
	after, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, updated.Models, after.Models)
	assert.Equal(t, updated.ChannelInfo, after.ChannelInfo)
	assert.Equal(t, *updated.ModelMapping, *after.ModelMapping)

	for _, tc := range []struct {
		name  string
		mode  string
		scope []string
		want  []string
	}{
		{name: "list-free all scope", mode: "all", want: []string{}},
		{name: "owned list with stale all mode", mode: "all", scope: []string{"public"}, want: []string{"new-model", "public"}},
		{name: "empty explicit allowlist", mode: "allowlist", want: []string{"new-model"}},
	} {
		t.Run("add models preserves "+tc.name, func(t *testing.T) {
			source := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "selected-key\nsibling-key", Models: "manual,public", Group: "default", Status: common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
					MultiKeyScopeModes: map[int]string{0: tc.mode}, MultiKeyModels: map[int][]string{0: tc.scope}}}
			require.NoError(t, source.Insert())
			t.Cleanup(func() { require.NoError(t, source.Delete()) })
			response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: source.Id, Action: "set_key_models",
				KeyEntryID: source.KeyEntryIDStrings[0], ExpectedRev: &source.KeyEntryRevisions[0], Models: []string{"new-model"}, AddModels: true})
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			stored, err := model.GetChannelById(source.Id, true)
			require.NoError(t, err)
			entry, err := model.ChannelKeyEntryByID(source.Id, source.KeyEntryIDs[0])
			require.NoError(t, err)
			assert.Equal(t, tc.mode, entry.ScopeMode)
			assert.Equal(t, tc.want, entry.KeyModels())
			assert.Equal(t, "manual,public,new-model", stored.Models)
			assert.True(t, stored.KeyServesModel(0, "new-model"))
			assert.Equal(t, tc.mode == "all" && len(tc.scope) == 0, stored.KeyServesModel(0, "manual"))
			assert.Equal(t, source.KeyEntryIDs, stored.KeyEntryIDs)
			assert.Equal(t, source.KeyEntryRevisions[1], stored.KeyEntryRevisions[1])
			assert.Equal(t, source.KeyEntryRevisions[0]+1, stored.KeyEntryRevisions[0])
		})
	}
}

func TestManualAllModelModePinsKeyAndPreservesRoutingScope(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	t.Setenv("BATCH_UPDATE_ENABLED", "false")
	previousBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() { common.BatchUpdateEnabled = previousBatch })
	require.NoError(t, model.InitializeChannelBudgets())
	oldPrices := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-4.1":0.001}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices)) })
	requests := make(chan channelDiagnosticWire, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var hold model.ChannelBudgetReservation
		err := model.DB.Where("model_name = ? AND phase = ?", "gpt-4.1", model.BudgetReservationPhasePending).Order("id desc").First(&hold).Error
		assert.NoError(t, err)
		assert.Positive(t, hold.ReservedQuota, "upstream dispatch requires a real priced hold")
		assert.Positive(t, hold.ForwardedAt, "the transport marks the held attempt forwarded")
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(channelDiagnosticChatReply))
	}))
	t.Cleanup(upstream.Close)
	for _, tc := range []struct {
		name, scope, endpoint                       string
		role                                        int
		stable, disabled, exhausted, stale, success bool
	}{
		{name: "explicit stable all-mode", scope: "all", stable: true, role: common.RoleRootUser, success: true},
		{name: "ordinary manual scope fence", stable: true, role: common.RoleRootUser},
		{name: "index-only cannot opt out", scope: "all", role: common.RoleRootUser},
		{name: "non-admin cannot opt out", scope: "all", stable: true, role: common.RoleCommonUser},
		{name: "disabled key cannot opt out", scope: "all", stable: true, disabled: true, role: common.RoleRootUser},
		{name: "exhausted budget cannot opt out", scope: "all", stable: true, exhausted: true, role: common.RoleRootUser},
		{name: "stale revision cannot opt out", scope: "all", stable: true, stale: true, role: common.RoleRootUser},
		{name: "unsupported endpoint cannot opt out", scope: "all", endpoint: "openai-response-compact", stable: true, role: common.RoleRootUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &model.Channel{Name: tc.name, Type: constant.ChannelTypeOpenAI, Key: "selected-key\nsibling-key", Models: "gpt-4.1,gpt-5.1", BaseURL: &upstream.URL, Group: "default", Status: common.ChannelStatusEnabled,
				Setting:     common.GetPointer(`{"supported_endpoints":["chat"],"max_concurrent_requests":1}`),
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyModels: map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}}}}
			if tc.disabled {
				channel.ChannelInfo.MultiKeyStatusList = map[int]int{0: common.ChannelStatusManuallyDisabled}
			}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			if tc.exhausted {
				_, err := model.SetChannelBudgetLimit(t.Context(), model.BudgetScopeKey, stored.KeyEntryIDs[0], 0, true, 1)
				require.NoError(t, err)
			}
			query := "model=gpt-4.1&key_index=0&endpoint_type=openai"
			if tc.endpoint != "" {
				query = "model=gpt-4.1&key_index=0&endpoint_type=" + tc.endpoint
			}
			if tc.scope != "" {
				query += "&model_scope=" + tc.scope
			}
			if tc.stable {
				rev := stored.KeyEntryRevisions[0]
				if tc.stale {
					rev++
				}
				query += "&key_entry_id=" + strconv.FormatInt(stored.KeyEntryIDs[0], 10) + "&expected_rev=" + strconv.FormatInt(rev, 10)
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+strconv.Itoa(channel.Id)+"?"+query, nil)
			c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
			c.Set("id", userID)
			c.Set("role", tc.role)
			TestChannel(c)
			var response struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			require.Equal(t, tc.success, response.Success, w.Body.String())
			if tc.success {
				wire := takeChannelDiagnostic(t, requests)
				assert.Equal(t, "Bearer selected-key", wire.headers.Get("Authorization"))
				assert.Equal(t, "/v1/chat/completions", wire.path)
				var hold model.ChannelBudgetReservation
				require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).First(&hold).Error)
				assert.Equal(t, model.BudgetReservationPhaseSettled, hold.Phase)
				assert.Positive(t, hold.SettledQuota)
				budget, err := model.ReadChannelBudget(t.Context(), model.BudgetScopeKey, stored.KeyEntryIDs[0])
				require.NoError(t, err)
				assert.Zero(t, budget.ReservedQuota)
			}
			assert.Empty(t, requests, "a refusal must not fall back to another Key")
			after, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, stored.ChannelInfo, after.ChannelInfo, "test success alone never saves scope")
			_, index, apiErr := after.GetNextEnabledKeyFor("gpt-4.1", 0)
			require.Nil(t, apiErr)
			assert.Equal(t, 1, index, "ordinary routing still obeys the allowlist")
		})
	}
}

// TestMultiKeyModelDiscoveryUsesOneKey pins the per-key discovery actions: the
// models of one key are read with that key only, and the channel keeps its own
// model scope / status out of the upstream request.
func TestMultiKeyModelDiscoveryUsesOneKey(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	var modelListCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelListCalls.Add(1)
		assert.Equal(t, "/discovery/v1/models", r.URL.Path)
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		modelsByKey := map[string][]string{
			"sk-alpha": {"model-a", "model-shared"},
			"sk-beta":  {"model-b", "model-shared"},
		}
		models, ok := modelsByKey[key]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		data := make([]map[string]string, 0, len(models))
		for _, modelName := range models {
			data = append(data, map[string]string{"id": modelName})
		}
		body, err := common.Marshal(map[string]any{"object": "list", "data": data})
		require.NoError(t, err)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	var legacyCalls atomic.Int32
	legacyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(legacyServer.Close)
	baseURL := legacyServer.URL
	channel := &model.Channel{Name: "multi-key-fetch", Type: constant.ChannelTypeOpenAI, Key: "sk-alpha\nsk-beta", Models: "model-a", Group: "default", BaseURL: &baseURL,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyModels: map[int][]string{1: {"model-a"}}},
	}
	channel.SetSetting(dto.ChannelSettings{BaseURLs: []string{server.URL + "/discovery/"}})
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })

	selectedID := strconv.FormatInt(channel.KeyEntryIDs[1], 10)
	selectedRevision := channel.KeyEntryRevisions[1]
	// The second key is scoped to model-a, which must not narrow what its
	// upstream account reports. Discovery still reports the exact allocation
	// identity that was checked before upstream dispatch.
	recorder := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "fetch_key_models", KeyEntryID: selectedID,
		ExpectedRev: &selectedRevision,
	})
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Models     []string `json:"models"`
			KeyEntryID string   `json:"key_entry_id"`
			Rev        int64    `json:"rev"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	assert.Equal(t, []string{"model-b", "model-shared"}, response.Data.Models)
	assert.Equal(t, selectedID, response.Data.KeyEntryID)
	assert.Equal(t, selectedRevision, response.Data.Rev)
	assert.EqualValues(t, 1, modelListCalls.Load())

	staleRevision := selectedRevision + 1
	stale := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "fetch_key_models", KeyEntryID: selectedID,
		ExpectedRev: &staleRevision,
	})
	var staleResponse struct {
		Success   bool   `json:"success"`
		ErrorCode string `json:"error_code"`
	}
	require.NoError(t, common.Unmarshal(stale.Body.Bytes(), &staleResponse))
	assert.False(t, staleResponse.Success)
	assert.Equal(t, "channel_key_revision_conflict", staleResponse.ErrorCode)
	assert.EqualValues(t, 1, modelListCalls.Load(), "a stale stable identity must be rejected before an upstream fetch")

	legacy := postMultiKeyManage(t, rootID, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "fetch_key_models", KeyIndex: common.GetPointer(1),
	})
	var legacyResponse struct {
		Success bool `json:"success"`
		Data    struct {
			Models []string `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(legacy.Body.Bytes(), &legacyResponse))
	assert.True(t, legacyResponse.Success, legacy.Body.String())
	assert.Equal(t, response.Data.Models, legacyResponse.Data.Models)
	assert.EqualValues(t, 2, modelListCalls.Load(), "unambiguous legacy index-only discovery remains compatible")
	assert.Zero(t, legacyCalls.Load(), "discovery uses the admitted channel pool instead of its legacy scalar")

	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "model-a", loaded.Models, "a read-only discovery never changes the channel")
	assert.Equal(t, map[int][]string{1: {"model-a"}}, loaded.ChannelInfo.MultiKeyModels)

	for _, request := range []MultiKeyManageRequest{
		{ChannelId: channel.Id, Action: "fetch_key_models"},
		{ChannelId: channel.Id, Action: "fetch_key_models", KeyIndex: common.GetPointer(2)},
	} {
		recorder := postMultiKeyManage(t, rootID, request)
		var rejected struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &rejected))
		assert.False(t, rejected.Success)
		assert.NotEmpty(t, rejected.Message)
	}

	t.Run("a refreshed nonzero plugin key keeps its index on retry", func(t *testing.T) {
		const pluginKey = "multikey-discovery-refresh"
		_, err := jsplugin.DefaultRegistry.Register(`
export const meta = {apiVersion: 1, key: "multikey-discovery-refresh", name: "Discovery refresh",
  version: "1.0.0", author: {name: "Test"}, relay: [{incoming_path: "/v1/models", upstream_path: "/v1/models"}]};
export function refresh(ctx) {
  const token = ctx.credential.token + "-next";
  return {credential: {token}, headers: {Authorization: "Bearer " + token}, expiresAt: utils.unixNow() + 3600};
}`, jsplugin.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(pluginKey) })
		requests := make(chan string, 4)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get("Authorization")
			requests <- key
			assert.Equal(t, "/v1/models", r.URL.Path)
			if key == "Bearer second-next" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if key != "Bearer second-next-next" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"second-model"}]}`))
		}))
		t.Cleanup(upstream.Close)
		first, err := (jsplugin.Credential{Plugin: pluginKey, Data: []byte(`{"token":"first"}`),
			Headers: map[string]string{"Authorization": "Bearer first"}}).Line()
		require.NoError(t, err)
		second, err := (jsplugin.Credential{Plugin: pluginKey, Data: []byte(`{"token":"second"}`),
			Headers: map[string]string{"Authorization": "Bearer second"}, ExpiresAt: time.Now().Add(-time.Minute).Unix()}).Line()
		require.NoError(t, err)
		pluginChannel := insertPluginChannel(t, pluginKey, upstream.URL, first+"\n"+second, true)
		t.Cleanup(func() { require.NoError(t, pluginChannel.Delete()) })

		recorder := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: pluginChannel.Id, Action: "fetch_key_models", KeyIndex: common.GetPointer(1)})
		var result struct {
			Success bool `json:"success"`
			Data    struct {
				Models []string `json:"models"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
		require.True(t, result.Success, recorder.Body.String())
		assert.Equal(t, []string{"second-model"}, result.Data.Models)
		require.Len(t, requests, 2)
		assert.Equal(t, "Bearer second-next", <-requests)
		assert.Equal(t, "Bearer second-next-next", <-requests)
		stored, err := model.GetChannelById(pluginChannel.Id, true)
		require.NoError(t, err)
		require.Len(t, stored.GetKeys(), 2)
		assert.Equal(t, first, stored.GetKeys()[0], "refresh must never select the neighboring accountless credential")
		credential, ok := jsplugin.ParseCredential(stored.GetKeys()[1])
		require.True(t, ok)
		assert.Equal(t, "Bearer second-next-next", credential.Headers["Authorization"])
	})
}

// TestMultiKeyModelSyncPreviewAndApply pins the channel-wide sync: a preview
// reports every key without touching the channel (a disabled key is skipped, a
// failing key is reported), and apply extends the channel models once while each
// successful key keeps the models it actually serves.
func TestMultiKeyModelSyncPreviewAndApply(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	server := newMultiKeyModelServer(t, map[string][]string{
		"sk-alpha": {"model-a", "model-shared"},
		"sk-beta":  {"model-b", "model-shared"},
	}, "sk-broken")
	baseURL := server.URL
	channel := &model.Channel{Name: "multi-key-sync", Type: constant.ChannelTypeOpenAI, Key: "sk-alpha\nsk-disabled\nsk-beta\nsk-broken", Models: "model-a,model-shared", Group: "default", BaseURL: &baseURL,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 4, MultiKeyMode: constant.MultiKeyModeRandom,
			MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled},
			MultiKeyModels:     map[int][]string{1: {"model-a"}, 3: {"model-shared"}}},
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })

	type syncResponse struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Results      []MultiKeyModelsResult `json:"results"`
			AddedModels  []string               `json:"added_models"`
			Applied      bool                   `json:"applied"`
			Revision     int64                  `json:"revision"`
			PreviewToken string                 `json:"preview_token"`
		} `json:"data"`
	}

	recorder := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "sync_key_models"})
	var preview syncResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &preview))
	require.True(t, preview.Success, preview.Message)
	require.Len(t, preview.Data.Results, 4)
	assert.Equal(t, []string{"model-a", "model-shared"}, preview.Data.Results[0].Models)
	assert.Equal(t, 0, preview.Data.Results[0].KeyIndex)
	assert.True(t, preview.Data.Results[1].Skipped, "a disabled key is reported without being contacted")
	assert.Empty(t, preview.Data.Results[1].Models)
	assert.Empty(t, preview.Data.Results[1].Error)
	assert.Equal(t, []string{"model-b", "model-shared"}, preview.Data.Results[2].Models)
	assert.NotEmpty(t, preview.Data.Results[3].Error, "a failing key is reported with its reason")
	assert.False(t, preview.Data.Applied)
	assert.Empty(t, preview.Data.AddedModels, "nothing is selected by fetching")
	require.NotEmpty(t, preview.Data.PreviewToken)
	require.Positive(t, preview.Data.Revision)

	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "model-a,model-shared", loaded.Models, "a preview never changes the channel")
	assert.Equal(t, map[int][]string{1: {"model-a"}, 3: {"model-shared"}}, loaded.ChannelInfo.MultiKeyModels)

	recorder = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "sync_key_models", Apply: true})
	var missingSelection syncResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &missingSelection))
	require.False(t, missingSelection.Success, "a legacy apply cannot implicitly select all discoveries")
	selected := preview.Data.Results[2]
	selection := MultiKeyModelSelection{KeyEntryID: selected.KeyEntryID, Rev: selected.Rev, Models: []string{"model-b"}}
	t.Run("preview belongs to its owner and expires before any write", func(t *testing.T) {
		request := MultiKeyManageRequest{ChannelId: channel.Id, Action: "sync_key_models", Apply: true,
			ExpectedRevision: &preview.Data.Revision, PreviewToken: preview.Data.PreviewToken, ModelSelections: []MultiKeyModelSelection{selection}}
		wrongOwner := postMultiKeyManage(t, rootID+100, request)
		assert.Equal(t, http.StatusConflict, wrongOwner.Code)
		channelModelSyncPreviews.Lock()
		original := channelModelSyncPreviews.items[preview.Data.PreviewToken]
		expired := original
		expired.expires = time.Unix(1, 0)
		channelModelSyncPreviews.items[preview.Data.PreviewToken] = expired
		channelModelSyncPreviews.Unlock()
		t.Cleanup(func() {
			channelModelSyncPreviews.Lock()
			channelModelSyncPreviews.items[preview.Data.PreviewToken] = original
			channelModelSyncPreviews.Unlock()
		})
		response := postMultiKeyManage(t, rootID, request)
		assert.Equal(t, http.StatusConflict, response.Code)
		stored, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, loaded.ChannelInfo, stored.ChannelInfo)
		assert.Equal(t, loaded.Models, stored.Models)
		var auditCount int64
		require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.multi_key_manage").Count(&auditCount).Error)
		assert.Zero(t, auditCount)
	})
	for _, tc := range []struct {
		name      string
		selection MultiKeyModelSelection
	}{
		{name: "unknown allocation", selection: MultiKeyModelSelection{KeyEntryID: "99999999", Rev: selected.Rev, Models: []string{"model-b"}}},
		{name: "stale allocation", selection: MultiKeyModelSelection{KeyEntryID: selected.KeyEntryID, Rev: selected.Rev + 1, Models: []string{"model-b"}}},
		{name: "unfetched model", selection: MultiKeyModelSelection{KeyEntryID: selected.KeyEntryID, Rev: selected.Rev, Models: []string{"not-discovered"}}},
		{name: "failed allocation", selection: MultiKeyModelSelection{KeyEntryID: preview.Data.Results[3].KeyEntryID, Rev: preview.Data.Results[3].Rev, Models: []string{"model-b"}}},
		{name: "skipped allocation", selection: MultiKeyModelSelection{KeyEntryID: preview.Data.Results[1].KeyEntryID, Rev: preview.Data.Results[1].Rev, Models: []string{"model-a"}}},
		{name: "empty selection", selection: MultiKeyModelSelection{KeyEntryID: selected.KeyEntryID, Rev: selected.Rev, Models: []string{}}},
		{name: "another Key candidate", selection: MultiKeyModelSelection{KeyEntryID: selected.KeyEntryID, Rev: selected.Rev, Models: []string{"model-a"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rejected := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "sync_key_models", Apply: true,
				ExpectedRevision: &preview.Data.Revision, PreviewToken: preview.Data.PreviewToken, ModelSelections: []MultiKeyModelSelection{tc.selection}})
			var result syncResponse
			require.NoError(t, common.Unmarshal(rejected.Body.Bytes(), &result))
			assert.False(t, result.Success, rejected.Body.String())
			after, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, loaded.Models, after.Models)
			assert.Equal(t, loaded.ChannelInfo, after.ChannelInfo)
		})
	}
	for _, table := range []string{"audit_event_outbox", "abilities"} {
		t.Run("rollback at "+table, func(t *testing.T) {
			const callback = "test:model-sync-rollback"
			database := model.DB
			injected := false
			require.NoError(t, database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == table {
					injected = true
					_ = tx.AddError(gorm.ErrInvalidDB)
				}
			}))
			t.Cleanup(func() { require.NoError(t, database.Callback().Create().Remove(callback)) })
			rejected := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "sync_key_models", Apply: true,
				ExpectedRevision: &preview.Data.Revision, PreviewToken: preview.Data.PreviewToken, ModelSelections: []MultiKeyModelSelection{selection}})
			var result syncResponse
			require.NoError(t, common.Unmarshal(rejected.Body.Bytes(), &result))
			assert.False(t, result.Success, rejected.Body.String())
			assert.True(t, injected)
			after, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, loaded.Models, after.Models)
			assert.Equal(t, loaded.ChannelInfo, after.ChannelInfo)
		})
	}
	recorder = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "sync_key_models", Apply: true,
		ExpectedRevision: &preview.Data.Revision, PreviewToken: preview.Data.PreviewToken, ModelSelections: []MultiKeyModelSelection{selection}})
	var applied syncResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &applied))
	require.True(t, applied.Success, applied.Message)
	assert.True(t, applied.Data.Applied)
	assert.Equal(t, []string{"model-b"}, applied.Data.AddedModels)

	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "model-a,model-shared,model-b", loaded.Models, "existing models keep their order and new ones are appended once")
	assert.Equal(t, map[int][]string{
		1: {"model-a"},
		2: {"model-b"},
		3: {"model-shared"},
	}, loaded.ChannelInfo.MultiKeyModels, "explicit Apply scopes the selected Key without copying the channel union")
	assert.False(t, loaded.KeyServesModel(2, "model-a"), "the selected Key does not inherit unrelated channel models")
	assert.False(t, loaded.KeyServesModel(2, "model-shared"), "an unselected fetched model is not granted")
	assert.True(t, loaded.KeyServesModel(2, "model-b"))
	entry, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[2])
	require.NoError(t, err)
	assert.Equal(t, "allowlist", entry.ScopeMode)
	assert.Equal(t, []string{"model-b"}, entry.KeyModels())
	replay := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: channel.Id, Action: "sync_key_models", Apply: true,
		ExpectedRevision: &preview.Data.Revision, PreviewToken: preview.Data.PreviewToken, ModelSelections: []MultiKeyModelSelection{selection}})
	assert.Equal(t, http.StatusConflict, replay.Code, "a consumed preview cannot be applied twice")
	afterReplay, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, loaded.ChannelInfo, afterReplay.ChannelInfo)
	assert.Equal(t, loaded.KeyEntryRevisions, afterReplay.KeyEntryRevisions)

	t.Run("one preview admits only one concurrent Apply", func(t *testing.T) {
		source := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "sk-alpha\nsk-beta", Models: "model-a,model-b", Group: "default", BaseURL: &baseURL, Status: common.ChannelStatusEnabled,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyModels: map[int][]string{0: {"model-a"}, 1: {"model-b"}}}}
		require.NoError(t, source.Insert())
		t.Cleanup(func() { require.NoError(t, source.Delete()) })
		before, err := model.GetChannelById(source.Id, true)
		require.NoError(t, err)
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: source.Id, Action: "sync_key_models"})
		var sampled syncResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &sampled))
		require.True(t, sampled.Success, response.Body.String())
		require.Len(t, sampled.Data.Results, 2)
		var auditBefore int64
		database := model.DB
		require.NoError(t, database.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.multi_key_manage").Count(&auditBefore).Error)

		// Hold the first real transaction after its preview check. The second
		// Apply uses its already-loaded management snapshot, so it reaches the
		// token claim without waiting on the outer management polling lock.
		type applyContextKey struct{}
		entered, release := make(chan struct{}), make(chan struct{})
		var gated atomic.Bool
		const callback = "test:model-sync-concurrent-preview"
		require.NoError(t, database.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table == "channels" && tx.Statement.Context.Value(applyContextKey{}) == true && gated.CompareAndSwap(false, true) {
				close(entered)
				<-release
			}
		}))
		t.Cleanup(func() { require.NoError(t, database.Callback().Query().Remove(callback)) })
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}()
		launch := func(index int, first bool) <-chan *httptest.ResponseRecorder {
			done := make(chan *httptest.ResponseRecorder, 1)
			result := sampled.Data.Results[index]
			request := MultiKeyManageRequest{ChannelId: source.Id, Action: "sync_key_models", Apply: true,
				ExpectedRevision: &sampled.Data.Revision, PreviewToken: sampled.Data.PreviewToken,
				ModelSelections: []MultiKeyModelSelection{{KeyEntryID: result.KeyEntryID, Rev: result.Rev, Models: []string{fmt.Sprintf("model-%c", 'a'+index)}}}}
			snapshot := *before
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Set("id", rootID)
			c.Set("role", common.RoleRootUser)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", nil).WithContext(context.WithValue(t.Context(), applyContextKey{}, first))
			go func() {
				applyChannelModelSync(c, &snapshot, request)
				done <- recorder
			}()
			return done
		}
		first := launch(0, true)
		watchdog, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		select {
		case <-entered:
		case <-watchdog.Done():
			t.Fatal("first Apply did not enter its transaction")
		}
		second := launch(1, false)
		var secondResponse *httptest.ResponseRecorder
		select {
		case secondResponse = <-second:
		case <-watchdog.Done():
			// The old implementation queues both token consumers behind the
			// publication lock. Release it and assert the resulting writes.
		}
		close(release)
		completion, finish := context.WithTimeout(t.Context(), 5*time.Second)
		defer finish()
		var firstResponse *httptest.ResponseRecorder
		select {
		case firstResponse = <-first:
		case <-completion.Done():
			t.Fatal("first Apply did not finish after releasing its transaction")
		}
		if secondResponse == nil {
			select {
			case secondResponse = <-second:
			case <-completion.Done():
				t.Fatal("second Apply did not finish after releasing its transaction")
			}
		}
		var applied syncResponse
		require.NoError(t, common.Unmarshal(firstResponse.Body.Bytes(), &applied))
		require.True(t, applied.Success, firstResponse.Body.String())
		assert.Equal(t, http.StatusConflict, secondResponse.Code, "an in-flight preview cannot admit a second Apply: %s", secondResponse.Body.String())
		var duplicate syncResponse
		require.NoError(t, common.Unmarshal(secondResponse.Body.Bytes(), &duplicate))
		assert.False(t, duplicate.Success, "only one Apply may consume the preview")
		stored, err := model.GetChannelById(source.Id, true)
		require.NoError(t, err)
		assert.Equal(t, before.Models, stored.Models)
		assert.Equal(t, before.ChannelInfo.MultiKeyModels, stored.ChannelInfo.MultiKeyModels)
		assert.Equal(t, before.ChannelInfo.KeyEntryRevision+1, stored.ChannelInfo.KeyEntryRevision)
		assert.Equal(t, []int64{before.KeyEntryRevisions[0] + 1, before.KeyEntryRevisions[1]}, stored.KeyEntryRevisions)
		var auditAfter int64
		require.NoError(t, database.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.multi_key_manage").Count(&auditAfter).Error)
		assert.Equal(t, auditBefore+1, auditAfter, "the duplicate Apply cannot enqueue a second success audit")
	})

	t.Run("one batch scopes distinct stable allocations and leaves unselected policies untouched", func(t *testing.T) {
		mapping := `{"request-alias":"model-a"}`
		source := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "sk-alpha\nsk-beta\nsk-alpha\nsk-broken", Models: "manual,model-a,model-shared", Group: "default", BaseURL: &baseURL, ModelMapping: &mapping,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 4,
				MultiKeyModels: map[int][]string{0: {"manual"}, 3: {"model-shared"}}, MultiKeyUsers: map[int]int{2: rootID}}}
		require.NoError(t, source.Insert())
		t.Cleanup(func() { require.NoError(t, source.Delete()) })
		before, err := model.GetChannelById(source.Id, true)
		require.NoError(t, err)
		response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: source.Id, Action: "sync_key_models"})
		var sampled syncResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &sampled))
		require.True(t, sampled.Success, response.Body.String())
		require.Len(t, sampled.Data.Results, 4)
		selections := []MultiKeyModelSelection{
			{KeyEntryID: sampled.Data.Results[0].KeyEntryID, Rev: sampled.Data.Results[0].Rev, Models: []string{"model-a"}},
			{KeyEntryID: sampled.Data.Results[1].KeyEntryID, Rev: sampled.Data.Results[1].Rev, Models: []string{"model-b"}},
			{KeyEntryID: sampled.Data.Results[2].KeyEntryID, Rev: sampled.Data.Results[2].Rev, Models: []string{"model-shared"}},
		}
		response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: source.Id, Action: "sync_key_models", Apply: true,
			ExpectedRevision: &sampled.Data.Revision, PreviewToken: sampled.Data.PreviewToken, ModelSelections: selections})
		var applied syncResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &applied))
		require.True(t, applied.Success, response.Body.String())
		stored, err := model.GetChannelById(source.Id, true)
		require.NoError(t, err)
		assert.Equal(t, before.KeyEntryIDs, stored.KeyEntryIDs, "equal credentials retain distinct allocation IDs")
		assert.Equal(t, map[int][]string{0: {"manual", "model-a"}, 1: {"model-b"}, 2: {"model-shared"}, 3: {"model-shared"}}, stored.ChannelInfo.MultiKeyModels)
		for _, index := range []int{0, 1, 2} {
			entry, err := model.ChannelKeyEntryByID(source.Id, stored.KeyEntryIDs[index])
			require.NoError(t, err)
			assert.Equal(t, "allowlist", entry.ScopeMode)
			assert.Equal(t, before.KeyEntryRevisions[index]+1, entry.ConfigRevision)
		}
		assert.Equal(t, before.KeyEntryRevisions[3], stored.KeyEntryRevisions[3], "the failed unselected Key's scope and revision stay unchanged")
		assert.Equal(t, before.ChannelInfo.MultiKeyUsers, stored.ChannelInfo.MultiKeyUsers)
		assert.Equal(t, mapping, stored.GetModelMapping())
		assert.True(t, stored.KeyServesModel(0, "request-alias"), "mapping source assistance still follows the selected Key's capability")
		assert.False(t, stored.KeyServesModel(1, "model-a"))
		assert.False(t, stored.KeyServesModel(2, "model-a"), "equal credential text cannot merge two different selections")
		assert.False(t, stored.KeyServesModel(3, "model-b"), "partial success does not grant the failed Key another Key's models")
	})

	for _, tc := range []struct {
		name  string
		mode  string
		scope []string
		want  []string
	}{
		{name: "owned allowlist", mode: "allowlist", scope: []string{"model-shared"}, want: []string{"model-b", "model-shared"}},
		{name: "owned list with stale all mode", mode: "all", scope: []string{"model-shared"}, want: []string{"model-b", "model-shared"}},
		{name: "empty explicit allowlist", mode: "allowlist", want: []string{"model-b"}},
	} {
		t.Run("sync preserves "+tc.name, func(t *testing.T) {
			source := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "sk-alpha\nsk-beta", Models: "model-a,model-shared,channel-only", Group: "default", BaseURL: &baseURL,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
					MultiKeyScopeModes: map[int]string{1: tc.mode}, MultiKeyModels: map[int][]string{1: tc.scope}}}
			require.NoError(t, source.Insert())
			t.Cleanup(func() { require.NoError(t, source.Delete()) })
			before, err := model.GetChannelById(source.Id, true)
			require.NoError(t, err)
			response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: source.Id, Action: "sync_key_models"})
			var sampled syncResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &sampled))
			require.True(t, sampled.Success, response.Body.String())
			require.Len(t, sampled.Data.Results, 2)
			selected := sampled.Data.Results[1]
			response = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: source.Id, Action: "sync_key_models", Apply: true,
				ExpectedRevision: &sampled.Data.Revision, PreviewToken: sampled.Data.PreviewToken,
				ModelSelections: []MultiKeyModelSelection{{KeyEntryID: selected.KeyEntryID, Rev: selected.Rev, Models: []string{"model-b"}}}})
			var result syncResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			stored, err := model.GetChannelById(source.Id, true)
			require.NoError(t, err)
			assert.Equal(t, tc.want, stored.ChannelInfo.MultiKeyModels[1])
			assert.True(t, stored.KeyServesModel(1, "model-b"))
			assert.False(t, stored.KeyServesModel(1, "channel-only"), "sync cannot expand an owned list to the channel catalog")
			assert.Equal(t, before.KeyEntryIDs, stored.KeyEntryIDs)
			assert.Equal(t, before.KeyEntryRevisions[0], stored.KeyEntryRevisions[0])
			assert.Equal(t, before.KeyEntryRevisions[1]+1, stored.KeyEntryRevisions[1])
		})
	}

	// The extended model list really reaches the routing table, and the skipped
	// key keeps its own scope.
	var abilities []model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("model").Find(&abilities).Error)
	require.Len(t, abilities, 3)
	for i, modelName := range []string{"model-a", "model-b", "model-shared"} {
		assert.Equal(t, modelName, abilities[i].Model)
		assert.True(t, abilities[i].Enabled, "a synced model must be routable")
	}

	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprintf("authoritative enabled-key union/failure=%t", failure), func(t *testing.T) {
			keys := "sk-alpha\nsk-disabled\nsk-beta"
			if failure {
				keys += "\nsk-broken"
			}
			source := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: keys,
				Models: "model-a,model-b,model-old", Group: "default", BaseURL: &baseURL,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: len(strings.Split(keys, "\n")),
					MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}},
			}
			settings := dto.ChannelOtherSettings{UpstreamModelUpdateAutoSyncEnabled: true,
				UpstreamModelUpdateLastDetectedModels: []string{"previous-add"},
				UpstreamModelUpdateLastRemovedModels:  []string{"previous-remove"}}
			source.SetOtherSettings(settings)
			require.NoError(t, source.Insert())
			t.Cleanup(func() { require.NoError(t, source.Delete()) })
			changed, added, err := checkAndPersistChannelUpstreamModelUpdatesContext(t.Context(), source, &settings, true, true)
			if failure {
				require.Error(t, err)
				assert.False(t, changed)
				assert.Zero(t, added)
			} else {
				require.NoError(t, err)
				assert.True(t, changed)
				assert.Equal(t, 1, added)
			}
			stored, err := model.GetChannelById(source.Id, true)
			require.NoError(t, err)
			if failure {
				assert.Equal(t, "model-a,model-b,model-old", stored.Models, "partial inventory cannot auto-apply additions")
				assert.Equal(t, []string{"previous-add"}, stored.GetOtherSettings().UpstreamModelUpdateLastDetectedModels)
				assert.Equal(t, []string{"previous-remove"}, stored.GetOtherSettings().UpstreamModelUpdateLastRemovedModels, "partial inventory cannot become removal evidence")
			} else {
				assert.Equal(t, "model-a,model-b,model-old,model-shared", stored.Models)
				assert.Empty(t, stored.GetOtherSettings().UpstreamModelUpdateLastDetectedModels)
				assert.Equal(t, []string{"model-old"}, stored.GetOtherSettings().UpstreamModelUpdateLastRemovedModels, "models present on either enabled key must remain")
			}
		})
	}

	for _, schedulingEdit := range []bool{false, true} {
		t.Run(fmt.Sprintf("apply preserves concurrent configuration/scheduling=%t", schedulingEdit), func(t *testing.T) {
			var source *model.Channel
			replacement := `{"X-Configuration":"replacement"}`
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer sk-source", r.Header.Get("Authorization"))
				_, _ = w.Write([]byte(`{"data":[{"id":"model-new"}]}`))
			}))
			t.Cleanup(upstream.Close)
			source = &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "sk-source\nsk-disabled",
				Models: "model-original", Group: "default", BaseURL: &upstream.URL,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
					MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}}}
			require.NoError(t, source.Insert())
			t.Cleanup(func() { require.NoError(t, source.Delete()) })
			recorder := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: source.Id, Action: "sync_key_models"})
			var sampled syncResponse
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &sampled))
			require.True(t, sampled.Success, recorder.Body.String())
			require.Len(t, sampled.Data.Results, 2)
			var updateErr error
			if schedulingEdit {
				_, updateErr = model.UpdateScheduledChannelLocked(t.Context(), source.Id, func(current *model.Channel) error {
					current.ChannelInfo.MultiKeyMode = constant.MultiKeyModePolling
					current.ChannelInfo.MultiKeyPollingIndex = 1
					current.ChannelInfo.MultiKeyDisabledReason = map[int]string{1: "current reason"}
					current.ChannelInfo.MultiKeyDisabledTime = map[int]int64{1: 123456}
					return nil
				})
			} else {
				updateErr = model.DB.Model(&model.Channel{}).Where("id = ?", source.Id).Update("header_override", replacement).Error
			}
			require.NoError(t, updateErr)
			recorder = postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: source.Id, Action: "sync_key_models", Apply: true,
				ExpectedRevision: &sampled.Data.Revision, PreviewToken: sampled.Data.PreviewToken,
				ModelSelections: []MultiKeyModelSelection{{KeyEntryID: sampled.Data.Results[0].KeyEntryID, Rev: sampled.Data.Results[0].Rev, Models: []string{"model-new"}}}})
			var response struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, schedulingEdit, response.Success, recorder.Body.String())
			stored, err := model.GetChannelById(source.Id, true)
			require.NoError(t, err)
			if schedulingEdit {
				assert.Equal(t, "model-original,model-new", stored.Models)
				assert.Equal(t, []string{"model-new"}, stored.ChannelInfo.MultiKeyModels[0], "explicit selection is independent from scheduling metadata")
				assert.Equal(t, "allowlist", stored.ChannelInfo.MultiKeyScopeModes[0])
				assert.False(t, stored.KeyServesModel(0, "model-original"))
				assert.True(t, stored.KeyServesModel(0, "model-new"))
				assert.Equal(t, constant.MultiKeyModePolling, stored.ChannelInfo.MultiKeyMode)
				assert.Equal(t, 1, stored.ChannelInfo.MultiKeyPollingIndex)
				assert.Equal(t, map[int]string{1: "current reason"}, stored.ChannelInfo.MultiKeyDisabledReason)
				assert.Equal(t, map[int]int64{1: 123456}, stored.ChannelInfo.MultiKeyDisabledTime)
				return
			}
			assert.Equal(t, "model-original", stored.Models)
			require.NotNil(t, stored.HeaderOverride)
			assert.Equal(t, replacement, *stored.HeaderOverride)
			assert.Empty(t, stored.ChannelInfo.MultiKeyModels)
		})
	}
}

// Status reads must not reconcile migrated allocations or enrich keys outside
// the requested page while holding up other channel management operations.
func TestMultiKeyStatusReadIsPageBounded(t *testing.T) {
	unpopulated, err := common.Marshal(KeyStatus{})
	require.NoError(t, err)
	assert.NotContains(t, string(unpopulated), `"testable_models"`, "other KeyStatus projections leave the optional field absent")

	for _, active := range []bool{false, true} {
		t.Run(fmt.Sprintf("ledger=%t", active), func(t *testing.T) {
			rootID := setupChannelCreateTest(t)
			if active {
				t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
				t.Setenv("BATCH_UPDATE_ENABLED", "false")
				previousBatch := common.BatchUpdateEnabled
				common.BatchUpdateEnabled = false
				t.Cleanup(func() { common.BatchUpdateEnabled = previousBatch })
				require.NoError(t, model.InitializeChannelBudgets())
			}
			owner := &model.User{Username: "status-page-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "statuspage"}
			require.NoError(t, model.DB.Create(owner).Error)
			selected := &model.Channel{Name: t.Name(), Type: 1, Key: "sk-first\nsk-second\nsk-third\nsk-fourth\nsk-fifth\nsk-sixth", Models: "model-a,model-b", Group: "default", Status: common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 6}}
			require.NoError(t, selected.Insert())
			current, err := model.MutateChannelKeyEntries(t.Context(), selected.Id, 0, func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
				for i := range entries {
					entries[i].BoundUserId = owner.Id
					entries[i].ConfigRevision++
				}
				entries[0].ScopeMode, entries[0].Models = "all", `["model-b"]`
				entries[1].Status = common.ChannelStatusManuallyDisabled
				entries[1].DisabledTime = 123
				entries[1].DisabledReason = "manual review"
				entries[1].ScopeMode, entries[1].Models = "allowlist", `["model-b"]`
				entries[2].Status = common.ChannelStatusAutoDisabled
				entries[2].ScopeMode, entries[2].Models = "allowlist", `["model-a"]`
				entries[3].ScopeMode, entries[3].Models = "allowlist", "[]"
				entries[4].ScopeMode, entries[4].Models = "allowlist", `["model-b","model-a"]`
				entries[5].ScopeMode, entries[5].Models = "allowlist", `["MODEL-A","upstream-only"]`
				return entries, nil, nil
			})
			require.NoError(t, err)
			wantTestableModels := [][]string{
				{"model-b"},
				{"model-b"},
				{"model-a"},
				{},
				{"model-b", "model-a"},
				{"MODEL-A", "upstream-only"},
			}
			// Stored compatibility JSON can lag the allocation rows. The read
			// must derive identity, binding, scope and status from those rows.
			staleInfo := selected.ChannelInfo
			staleInfo.KeyEntryRevision = current.ChannelInfo.KeyEntryRevision
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", selected.Id).UpdateColumn("channel_info", staleInfo).Error)
			accounts := make([]model.ChannelBudgetAccount, len(current.KeyEntryIDs))
			for i, id := range current.KeyEntryIDs {
				accounts[i] = model.ChannelBudgetAccount{ScopeType: model.BudgetScopeKey, ScopeId: id, ChannelId: selected.Id, Enabled: true, LimitQuota: 100, PeriodUsedQuota: int64(i + 1), ConfigVersion: 2}
			}
			require.NoError(t, model.DB.Create(&accounts).Error)
			var counts map[string]int
			budgetRows := int64(0)
			writes := 0
			enrichmentUnlocked := true
			const callback = "test:multi-key-status-page-read"
			database := model.DB
			require.NoError(t, database.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
				counts[tx.Statement.Table]++
				if tx.Statement.Table == "channel_budget_accounts" {
					budgetRows += tx.RowsAffected
				}
				if tx.Statement.Table == "channel_budget_accounts" || tx.Statement.Table == "users" {
					lock := model.GetChannelPollingLock(selected.Id)
					if lock.TryLock() {
						lock.Unlock()
					} else {
						enrichmentUnlocked = false
					}
				}
			}))
			require.NoError(t, database.Callback().Update().Before("gorm:update").Register(callback, func(_ *gorm.DB) { writes++ }))
			t.Cleanup(func() {
				require.NoError(t, database.Callback().Query().Remove(callback))
				require.NoError(t, database.Callback().Update().Remove(callback))
			})
			for _, tc := range []struct {
				name     string
				page     int
				pageSize int
				status   *int
				indices  []int
				total    int
			}{
				{name: "one key", page: 2, pageSize: 1, indices: []int{1}, total: 6},
				{name: "several keys with the same owner", page: 1, pageSize: 6, indices: []int{0, 1, 2, 3, 4, 5}, total: 6},
				{name: "filter before enrichment and clamp page", page: 1000, pageSize: 2, status: common.GetPointer(1), indices: []int{4, 5}, total: 4},
				{name: "cap oversized page size", page: 1, pageSize: int(^uint(0) >> 1), indices: []int{0, 1, 2, 3, 4, 5}, total: 6},
				{name: "empty filtered page", page: 1, pageSize: 2, status: common.GetPointer(99), total: 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					counts = make(map[string]int)
					budgetRows, writes, enrichmentUnlocked = 0, 0, true
					response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "get_key_status", Page: tc.page, PageSize: tc.pageSize, Status: tc.status})
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
					var body struct {
						Success bool                   `json:"success"`
						Data    MultiKeyStatusResponse `json:"data"`
					}
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
					require.True(t, body.Success, response.Body.String())
					assert.Equal(t, current.ChannelInfo.KeyEntryRevision, body.Data.Revision)
					assert.Equal(t, active, body.Data.QuotaSupported)
					assert.Equal(t, tc.total, body.Data.Total)
					assert.Equal(t, 4, body.Data.EnabledCount)
					assert.Equal(t, 1, body.Data.ManualDisabledCount)
					assert.Equal(t, 1, body.Data.AutoDisabledCount)
					assert.LessOrEqual(t, body.Data.PageSize, 100)
					require.Len(t, body.Data.Keys, len(tc.indices))
					for i, index := range tc.indices {
						key := body.Data.Keys[i]
						assert.Equal(t, index, key.Index)
						assert.Equal(t, strconv.FormatInt(current.KeyEntryIDs[index], 10), key.Id)
						assert.Equal(t, current.KeyEntryRevisions[index], key.Rev)
						require.NotNil(t, key.TestableModels, "every returned Key has an authoritative candidate list, including []")
						assert.Equal(t, wantTestableModels[index], *key.TestableModels)
						assert.Equal(t, owner.Id, key.UserId)
						assert.Equal(t, owner.Username, key.Username)
						require.NotNil(t, key.Quota)
						assert.Equal(t, active, key.Quota.LedgerEnabled)
						assert.EqualValues(t, index+1, key.Quota.PeriodUsedQuota)
						if index == 0 {
							assert.Equal(t, "allowlist", key.ScopeMode)
							assert.Equal(t, []string{"model-b"}, key.Models, "a saved list overrides a retained all mode")
							assert.False(t, current.KeyServesModel(index, "model-a"))
						}
						if index == 1 {
							assert.Equal(t, common.ChannelStatusManuallyDisabled, key.Status)
							assert.Equal(t, "manual review", key.Reason)
							assert.EqualValues(t, 123, key.DisabledTime)
							pinned, err := pinChannelTestKey(current, index, current.KeyEntryIDs[index], key.Rev, "model-b")
							require.NoError(t, err, "a disabled Key remains manually testable with its stable identity")
							require.NotNil(t, pinned)
							assert.Equal(t, current.KeyEntryIDs[index], pinned.entryID)
							assert.Equal(t, key.Rev, pinned.revision)
							assert.Equal(t, current.GetKeys()[index], pinned.value)
							_, err = pinChannelTestKey(current, index, pinned.entryID, key.Rev+1, "model-b")
							require.Error(t, err, "candidate publication never bypasses the revision fence")
							require.Error(t, checkChannelTestKey(current, index, "model-a"), "the same Key still rejects an out-of-scope diagnostic")
						}
						if index == 5 {
							assert.Equal(t, []string{"MODEL-A", "upstream-only"}, *key.TestableModels, "saved names absent from the channel catalog remain testable")
							require.NoError(t, checkChannelTestKey(current, index, "upstream-only"))
							require.Error(t, checkChannelTestKey(current, index, "model-a"), "the channel catalog cannot broaden this Key's saved list")
						}
						if index == 3 {
							assert.Equal(t, "allowlist", key.ScopeMode)
							assert.Empty(t, key.Models)
						}
					}
					assert.Equal(t, 1, counts["channels"], "a migrated status read must load one fresh channel snapshot")
					assert.Equal(t, 1, counts["channel_key_entries"], "allocation hydration must not be repeated by reconciliation")
					assert.LessOrEqual(t, counts["options"], 1, "activation must be read at most once")
					assert.EqualValues(t, len(tc.indices), budgetRows, "only the selected page's budgets may be read")
					if len(tc.indices) > 0 {
						assert.Equal(t, 1, counts["channel_budget_accounts"])
						assert.Equal(t, 1, counts["users"], "bound usernames must use one batch, not one lookup per key")
					} else {
						assert.Zero(t, counts["channel_budget_accounts"])
						assert.Zero(t, counts["users"])
					}
					assert.Zero(t, writes, "migrated status reads must not take the migration write path")
					assert.True(t, enrichmentUnlocked, "budget/name reads must not hold the channel polling mutex")
				})
			}
			fresh, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), selected.Id)
			require.NoError(t, err)
			assert.Equal(t, current.KeyEntryIDs, fresh.KeyEntryIDs)
			assert.Equal(t, current.KeyEntryRevisions, fresh.KeyEntryRevisions)
			assert.Equal(t, current.ChannelInfo, fresh.ChannelInfo, "status enrichment preserves allocation ownership, scopes, status and routing configuration")
			assert.Equal(t, current.Models, fresh.Models)
			assert.Empty(t, fresh.PublicModels(), "diagnostic candidates do not turn owner-bound allocations into public routes")
			_, _, apiErr := fresh.GetNextEnabledKeyFor("model-b", 0, fresh.KeyEntryIDs[0], fresh.KeyEntryIDs[4])
			require.NotNil(t, apiErr, "a manually testable disabled Key is still excluded from automatic routing")
			assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
		})
	}
}

func TestMultiKeyStatusReadLegacyMigrationAndCancellation(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	legacy := &model.Channel{Name: t.Name(), Type: 1, Key: "sk-legacy-first\nsk-legacy-second", Models: "model-b,model-a", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyUsers: map[int]int{1: rootID}, MultiKeyScopeModes: map[int]string{1: "allowlist"}}}
	require.NoError(t, model.DB.Create(legacy).Error)
	response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: legacy.Id, Action: "get_key_status"})
	var body struct {
		Success bool                   `json:"success"`
		Data    MultiKeyStatusResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	require.True(t, body.Success, response.Body.String())
	require.Len(t, body.Data.Keys, 2)
	assert.Positive(t, body.Data.Revision)
	assert.NotEqual(t, "0", body.Data.Keys[0].Id)
	assert.NotEqual(t, body.Data.Keys[0].Id, body.Data.Keys[1].Id)
	assert.Equal(t, "all", body.Data.Keys[0].ScopeMode)
	require.NotNil(t, body.Data.Keys[0].TestableModels)
	assert.Equal(t, []string{"model-b", "model-a"}, *body.Data.Keys[0].TestableModels, "a legacy Key without scope remains unrestricted in channel order")
	assert.Equal(t, rootID, body.Data.Keys[1].UserId)
	assert.Equal(t, "allowlist", body.Data.Keys[1].ScopeMode)
	assert.Empty(t, body.Data.Keys[1].Models)
	require.NotNil(t, body.Data.Keys[1].TestableModels, "known empty scope must serialize [] rather than null or an absent field")
	assert.Equal(t, []string{}, *body.Data.Keys[1].TestableModels)
	fresh, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), legacy.Id)
	require.NoError(t, err)
	assert.Equal(t, body.Data.Revision, fresh.ChannelInfo.KeyEntryRevision)
	assert.Equal(t, body.Data.Keys[0].Id, strconv.FormatInt(fresh.KeyEntryIDs[0], 10))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = model.ReadChannelKeyEntriesSnapshot(ctx, legacy.Id)
	require.ErrorIs(t, err, context.Canceled)

	const callback = "test:multi-key-status-cancel-allocation-read"
	database := model.DB
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	require.NoError(t, database.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "channel_key_entries" {
			cancel()
		}
	}))
	t.Cleanup(func() { require.NoError(t, database.Callback().Query().Remove(callback)) })
	_, err = model.ReadChannelKeyEntriesSnapshot(ctx, legacy.Id)
	require.ErrorIs(t, err, context.Canceled, "the authoritative allocation read must retain request cancellation")
}

func TestMultiKeyStatusReadStorageFailures(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	selected := &model.Channel{Name: t.Name(), Type: 1, Key: "sk-status-storage", Models: "model-a", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1, MultiKeyUsers: map[int]int{0: rootID}}}
	require.NoError(t, selected.Insert())
	for _, tc := range []struct {
		table   string
		success bool
	}{
		{table: "options"},
		{table: "channel_budget_accounts"},
		{table: "users", success: true},
	} {
		t.Run(tc.table, func(t *testing.T) {
			const callback = "test:multi-key-status-storage-failure"
			database := model.DB
			require.NoError(t, database.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == tc.table {
					tx.AddError(fmt.Errorf("status read storage unavailable"))
				}
			}))
			t.Cleanup(func() { require.NoError(t, database.Callback().Query().Remove(callback)) })
			response := postMultiKeyManage(t, rootID, MultiKeyManageRequest{ChannelId: selected.Id, Action: "get_key_status"})
			var body struct {
				Success bool                   `json:"success"`
				Data    MultiKeyStatusResponse `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
			assert.Equal(t, tc.success, body.Success, response.Body.String())
			if !tc.success {
				assert.Empty(t, body.Data.Keys, "activation/account failure must not return successful unlimited quota")
				return
			}
			require.Len(t, body.Data.Keys, 1)
			assert.Equal(t, rootID, body.Data.Keys[0].UserId)
			assert.Empty(t, body.Data.Keys[0].Username, "display-name failure retains the existing best-effort fallback")
			require.NotNil(t, body.Data.Keys[0].Quota)
		})
	}
}
