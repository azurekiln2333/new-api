package controller

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// channelCapacityAllocationForTest reads the same authoritative identity that
// request admission uses. Legacy channel-only leases do not occupy Key pools.
func channelCapacityAllocationForTest(t *testing.T, channelID, position int) model.ChannelAllocation {
	t.Helper()
	channel, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channelID)
	require.NoError(t, err)
	allocation, ok := channel.ChannelAllocationByPosition(position)
	require.True(t, ok)
	require.Positive(t, allocation.EntryID)
	require.Positive(t, allocation.Revision)
	return allocation
}

// TestChannelWaitRouting uses actual HTTP streams: receiving the first comment
// is the barrier proving the request is parked, before releasing a held slot or
// changing channel policy. No recorder is read concurrently with a writer.
func TestResponsesEncryptedResume(t *testing.T) {
	for _, cached := range []bool{false, true} {
		for _, tc := range []struct {
			name, failure, unavailable, header string
			stream, passthrough, secondFails   bool
			retries, wantStatus, wantTarget    int
			wantDrop                           bool
		}{
			{name: "same channel and stable Key after reorder", retries: 1, wantStatus: 200},
			{name: "session header without prompt cache key", header: "Session_id", retries: 1, wantStatus: 200},
			{name: "thread header without prompt cache key", header: "Thread-Id", retries: 1, wantStatus: 200},
			{name: "disabled producer channel", unavailable: "channel", retries: 1, wantStatus: 200, wantTarget: 1, wantDrop: true},
			{name: "disabled producer Key never rotates encrypted input to its sibling", unavailable: "key", retries: 1, wantStatus: 200, wantTarget: 1, wantDrop: true},
			{name: "replaced producer credential", unavailable: "credential", retries: 1, wantStatus: 200, wantTarget: 1, wantDrop: true},
			{name: "encrypted function output decode error", failure: "encrypted", retries: 1, wantStatus: 200, wantTarget: 1, wantDrop: true},
			{name: "upstream encrypted content error", failure: "encrypted-message", retries: 1, wantStatus: 200, wantTarget: 1, wantDrop: true},
			{name: "passthrough uses the recovered body", failure: "encrypted", passthrough: true, retries: 1, wantStatus: 200, wantTarget: 1, wantDrop: true},
			{name: "ordinary invalid input does not drop context", failure: "ordinary", retries: 3, wantStatus: 400},
			{name: "zero retry budget stays zero", failure: "encrypted", wantStatus: 400},
			{name: "recovery is one next channel not an unbounded retry loop", failure: "encrypted", secondFails: true, retries: 3, wantStatus: 400, wantTarget: 1, wantDrop: true},
			{name: "SSE encrypted failure before work recovers", failure: "sse-early", stream: true, retries: 1, wantStatus: 200, wantTarget: 1, wantDrop: true},
			{name: "SSE output cannot be replayed", failure: "sse-output", stream: true, retries: 3, wantStatus: 200},
			{name: "SSE known usage cannot be charged twice", failure: "sse-usage", stream: true, retries: 3, wantStatus: 200},
		} {
			t.Run(fmt.Sprintf("cache=%t/%s", cached, tc.name), func(t *testing.T) {
				fixture := newResponsesEncryptedResumeFixture(t, cached, tc.retries, tc.passthrough)
				fixture.header = tc.header
				warm := fixture.request(t, false)
				require.Equal(t, http.StatusOK, warm.Code, warm.Body.String())
				require.Contains(t, warm.Body.String(), "cipher-produced-by-A1")
				first := <-fixture.calls
				require.Equal(t, "Bearer r46-A1", first.authorization)
				fixture.assertAccounting(t, 1)
				updated, err := model.MutateChannelKeyEntries(t.Context(), fixture.channels[0].Id, fixture.channels[0].ChannelInfo.KeyEntryRevision,
					func(_ *gorm.DB, current *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
						require.Len(t, entries, 2)
						entries[0], entries[1] = entries[1], entries[0]
						current.ChannelInfo.MultiKeyPollingIndex = 0
						for index := range entries {
							if entries[index].Key != "r46-A1" {
								continue
							}
							switch tc.unavailable {
							case "key":
								entries[index].Status = common.ChannelStatusManuallyDisabled
								entries[index].ConfigRevision++
							case "credential":
								entries[index].Key = "r46-replacement-account"
								entries[index].ConfigRevision++
							}
						}
						return entries, nil, nil
					})
				require.NoError(t, err)
				fixture.channels[0] = *updated
				if tc.unavailable == "channel" {
					require.NoError(t, fixture.db.Model(&fixture.channels[0]).Update("status", common.ChannelStatusManuallyDisabled).Error)
					require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[0].Id).Update("enabled", false).Error)
				}
				require.NoError(t, service.FlushChannelCapacityDrains(t.Context()))
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				fixture.failure, fixture.secondFails, fixture.stream = tc.failure, tc.secondFails, tc.stream
				result := fixture.request(t, true)
				assert.Equal(t, tc.wantStatus, result.Code, result.Body.String())
				attempts := 1
				if tc.wantTarget == 1 && tc.unavailable == "" {
					attempts++
				}
				require.Len(t, fixture.calls, attempts, "one recovery attempt must not revisit A, use A2, or reach C")
				for attempt := range attempts {
					observed := <-fixture.calls
					wantTarget := 0
					if tc.unavailable != "" || attempt > 0 {
						wantTarget = tc.wantTarget
					}
					assert.Equal(t, wantTarget, observed.channel)
					wantKey := "Bearer r46-A1"
					if wantTarget == 1 {
						wantKey = "Bearer r46-B1"
					}
					assert.Equal(t, wantKey, observed.authorization)
					assert.Equal(t, fixture.user.Quota-2, observed.quota, "all attempts share exactly one additional reservation")
					if tc.wantDrop && wantTarget == 1 {
						assert.JSONEq(t, responsesEncryptedResumePlainInput, string(observed.input), "preserve plaintext, call IDs, tool arguments and empty output validity")
					} else {
						assert.JSONEq(t, responsesEncryptedResumeInput, string(observed.input), "producer receives its original ciphertext")
					}
				}
				charged := 1
				if tc.wantStatus == http.StatusOK {
					charged++
					if tc.wantTarget == 1 {
						assert.Contains(t, result.Body.String(), "r46-response-B")
						assert.NotContains(t, result.Body.String(), "r46-response-A")
					} else if tc.failure == "sse-output" {
						assert.Contains(t, result.Body.String(), "already delivered")
					}
				}
				fixture.assertAccounting(t, charged)
				var logs []model.Log
				require.NoError(t, fixture.logDB.Where("token_id = ? AND type = ?", fixture.token.Id, model.LogTypeConsume).Order("id").Find(&logs).Error)
				require.Len(t, logs, charged)
				for index, entry := range logs {
					assert.NotContains(t, entry.Other, "cipher-")
					assert.NotContains(t, entry.Other, "r46-A1")
					assert.NotContains(t, entry.Other, fixture.session)
					assert.Equal(t, 1, entry.Quota)
					if index == 1 {
						assert.Equal(t, tc.wantDrop, strings.Contains(entry.Content+entry.Other, "encrypted context dropped"))
					}
				}
				for _, channel := range fixture.channels {
					current, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
					require.NoError(t, err)
					for position := range current.KeyEntryIDs {
						allocation, ok := current.ChannelAllocationByPosition(position)
						require.True(t, ok)
						lease, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
						if lease != nil {
							lease.Release()
						}
						require.Nil(t, apiErr, "every failed, recovered and delivered stream releases its lease")
					}
				}
			})
		}
	}
}

const responsesEncryptedResumeInput = `[{"type":"reasoning","id":"rs_empty","summary":[],"encrypted_content":"cipher-reasoning"},{"type":"reasoning","id":"rs_text","summary":[{"type":"summary_text","text":"prior reasoning"}],"encrypted_content":"cipher-summary"},{"role":"user","content":"continue; encrypted_content is ordinary text"},{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"z\":2,\"a\":1}"},{"type":"function_call_output","call_id":"call_1","output":"lookup result","encrypted_content":"cipher-output"},{"type":"function_call","call_id":"call_2","name":"lookup","arguments":"{}"},{"type":"function_call_output","call_id":"call_2","encrypted_content":"cipher-only-output"}]`
const responsesEncryptedResumePlainInput = `[{"type":"reasoning","id":"rs_text","summary":[{"type":"summary_text","text":"prior reasoning"}]},{"role":"user","content":"continue; encrypted_content is ordinary text"},{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"z\":2,\"a\":1}"},{"type":"function_call_output","call_id":"call_1","output":"lookup result"},{"type":"function_call","call_id":"call_2","name":"lookup","arguments":"{}"},{"type":"function_call_output","call_id":"call_2","output":""}]`

func TestResponsesEncryptedResumeIngressUsesPatchedInput(t *testing.T) {
	for _, adding := range []bool{false, true} {
		t.Run(fmt.Sprintf("add_encrypted=%t", adding), func(t *testing.T) {
			fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
			require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
			require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
			fixture.assertAccounting(t, 1)
			service.ClearChannelAffinityCacheAll()
			input, wantChannel := responsesEncryptedResumePlainInput, 1
			if adding {
				input, wantChannel = responsesEncryptedResumeInput, 0
			} else {
				require.NoError(t, fixture.db.Model(&fixture.channels[0]).Update("status", common.ChannelStatusManuallyDisabled).Error)
				require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[0].Id).Update("enabled", false).Error)
			}
			require.NoError(t, fixture.db.Model(&fixture.channels[1]).Update("priority", int64(100)).Error)
			require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[1].Id).Update("priority", int64(100)).Error)
			require.NoError(t, service.FlushChannelCapacityDrains(t.Context()))
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			plugin, err := jsplugin.DefaultRegistry.Register(fmt.Sprintf(`export const meta = {apiVersion:1,key:"r46-ingress",name:"R46",version:"1.0.0",author:{name:"Test"}};
export function ingress() { return {action:"continue",effects:[{type:"json.patch",ops:[{op:"replace",path:"/input",value:%s}]}]}; }`, input), jsplugin.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: `[{"id":"r46-ingress","name":"R46","plugin":"r46-ingress","enabled":true,"global":true}]`}))
			t.Cleanup(func() {
				assert.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
			})
			result := fixture.request(t, !adding)
			require.Equal(t, http.StatusOK, result.Code, result.Body.String())
			require.Len(t, fixture.calls, 1)
			call := <-fixture.calls
			assert.Equal(t, wantChannel, call.channel)
			assert.JSONEq(t, input, string(call.input))
			fixture.assertAccounting(t, 2)
		})
	}
}

func TestResponsesEncryptedResumeDuplicateInputUsesEffectiveValue(t *testing.T) {
	for _, lastEncrypted := range []bool{false, true} {
		t.Run(fmt.Sprintf("last_encrypted=%t", lastEncrypted), func(t *testing.T) {
			fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
			require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
			require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
			fixture.assertAccounting(t, 1)
			service.ClearChannelAffinityCacheAll()
			require.NoError(t, fixture.db.Model(&fixture.channels[1]).Update("priority", int64(100)).Error)
			require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[1].Id).Update("priority", int64(100)).Error)
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			first, last, target := responsesEncryptedResumeInput, responsesEncryptedResumePlainInput, 1
			if lastEncrypted {
				first, last, target = last, first, 0
			}
			session, err := common.Marshal(fixture.session)
			require.NoError(t, err)
			body := fmt.Sprintf(`{"model":"gpt-r46-resume","prompt_cache_key":%s,"input":%s,"input":%s}`, session, first, last)
			engine := gin.New()
			engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Len(t, fixture.calls, 1)
			call := <-fixture.calls
			assert.Equal(t, target, call.channel, "routing and DTO must use the same final input member")
			assert.JSONEq(t, last, string(call.input))
			fixture.assertAccounting(t, 2)
		})
	}
	t.Run("case-folded final DTO field is encrypted", func(t *testing.T) {
		fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
		require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
		require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
		service.ClearChannelAffinityCacheAll()
		require.NoError(t, fixture.db.Model(&fixture.channels[1]).Update("priority", int64(100)).Error)
		require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[1].Id).Update("priority", int64(100)).Error)
		require.NoError(t, model.ReloadChannelCache(t.Context()))
		session, err := common.Marshal(fixture.session)
		require.NoError(t, err)
		body := fmt.Sprintf(`{"model":"gpt-r46-resume","prompt_cache_key":%s,"input":%s,"Input":%s}`, session, responsesEncryptedResumePlainInput, responsesEncryptedResumeInput)
		engine := gin.New()
		engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
		request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Len(t, fixture.calls, 1)
		call := <-fixture.calls
		assert.Equal(t, 0, call.channel, "routing must match the case-insensitive final DTO field")
		assert.JSONEq(t, responsesEncryptedResumeInput, string(call.input))
		fixture.assertAccounting(t, 2)
	})
	t.Run("case-folded final prompt cache key selects durable producer", func(t *testing.T) {
		fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
		require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
		require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
		fixture.assertAccounting(t, 1)
		service.ClearChannelAffinityCacheAll()
		require.NoError(t, fixture.db.Model(&fixture.channels[1]).Update("priority", int64(100)).Error)
		require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[1].Id).Update("priority", int64(100)).Error)
		require.NoError(t, model.ReloadChannelCache(t.Context()))
		first, err := common.Marshal("unrelated")
		require.NoError(t, err)
		last, err := common.Marshal(fixture.session)
		require.NoError(t, err)
		body := fmt.Sprintf(`{"model":"gpt-r46-resume","prompt_cache_key":%s,"Prompt_Cache_Key":%s,"input":%s}`, first, last, responsesEncryptedResumeInput)
		engine := gin.New()
		engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
		request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Len(t, fixture.calls, 1)
		call := <-fixture.calls
		assert.Equal(t, 0, call.channel, "durable scope must use the final case-insensitive prompt_cache_key")
		assert.Equal(t, "Bearer r46-A1", call.authorization, "durable scope must retain the exact producing Key")
		assert.JSONEq(t, responsesEncryptedResumeInput, string(call.input))
		fixture.assertAccounting(t, 2)
	})
}

func TestResponsesEncryptedResumePlainIngressKeepsSelectedRoute(t *testing.T) {
	for _, scopeChange := range []bool{false, true} {
		t.Run(fmt.Sprintf("scope_change=%t", scopeChange), func(t *testing.T) {
			fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
			order, err := model.GetModelKeyRouteOrder("gpt-r46-resume", "default")
			require.NoError(t, err)
			entryIDs := []int64{fixture.channels[0].KeyEntryIDs[0], fixture.channels[1].KeyEntryIDs[0]}
			for _, candidate := range order.Items {
				if !slices.Contains(entryIDs, candidate.EntryID) {
					entryIDs = append(entryIDs, candidate.EntryID)
				}
			}
			_, err = model.SaveModelKeyRouteOrder("gpt-r46-resume", "default", order.Revision, entryIDs)
			require.NoError(t, err)
			order, err = model.GetModelKeyRouteOrder("gpt-r46-resume", "default")
			require.NoError(t, err)
			topPriority := int64(10)
			_, err = model.SaveModelKeyRouteSettings("gpt-r46-resume", "default", order.Revision, entryIDs[0], &topPriority, nil)
			require.NoError(t, err)
			path := "/instructions"
			if scopeChange {
				path = "/prompt_cache_key"
			}
			plugin, err := jsplugin.DefaultRegistry.Register(fmt.Sprintf(`export const meta = {apiVersion:1,key:"r46-plain-ingress",name:"R46",version:"1.0.0",author:{name:"Test"}};
export function ingress() { return {action:"continue",effects:[{type:"json.patch",ops:[{op:"add",path:%q,value:"redacted"}]}]}; }`, path), jsplugin.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: `[{"id":"r46-plain-ingress","name":"R46","plugin":"r46-plain-ingress","enabled":true,"global":true}]`}))
			t.Cleanup(func() {
				assert.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
			})
			result := fixture.request(t, false)
			require.Equal(t, http.StatusOK, result.Code, result.Body.String())
			require.Len(t, fixture.calls, 1)
			call := <-fixture.calls
			assert.Equal(t, 0, call.channel, "an unsent distribution selection remains the saved first route")
			assert.Equal(t, "Bearer r46-A1", call.authorization)
			assert.JSONEq(t, `"begin"`, string(call.input))
			fixture.assertAccounting(t, 1)
		})
	}
}

func TestResponsesEncryptedResumeDuplicateItemTypePreservesToolResult(t *testing.T) {
	fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
	require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
	require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
	fixture.assertAccounting(t, 1)
	fixture.failure = "encrypted"
	session, err := common.Marshal(fixture.session)
	require.NoError(t, err)
	input := `[{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"},{"type":"reasoning","type":"function_call_output","call_id":"call_1","output":"lookup result","encrypted_content":"cipher-from-A1"}]`
	body := fmt.Sprintf(`{"model":"gpt-r46-resume","prompt_cache_key":%s,"input":%s}`, session, input)
	engine := gin.New()
	engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Len(t, fixture.calls, 2)
	assert.Equal(t, 0, (<-fixture.calls).channel)
	call := <-fixture.calls
	assert.Equal(t, 1, call.channel)
	var items []struct {
		Type   string `json:"type"`
		CallID string `json:"call_id"`
		Output string `json:"output"`
	}
	require.NoError(t, common.Unmarshal(call.input, &items))
	require.Len(t, items, 2, "recovery must retain the call/result pair")
	assert.Equal(t, "function_call", items[0].Type)
	assert.Equal(t, "function_call_output", items[1].Type)
	assert.Equal(t, items[0].CallID, items[1].CallID)
	assert.Equal(t, "lookup result", items[1].Output)
	assert.NotContains(t, string(call.input), "encrypted_content")
	fixture.assertAccounting(t, 2)
}

func TestResponsesEncryptedResumeReconnectAcceptsReusedResponseID(t *testing.T) {
	fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
	require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
	require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
	fixture.assertAccounting(t, 1)

	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer ws.Close()
		_, first, err := ws.ReadMessage()
		if !assert.NoError(t, err) {
			return
		}
		fixture.calls <- responsesEncryptedResumeCall{channel: 0, authorization: r.Header.Get("Authorization"), input: first}
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_shared","status":"in_progress"}}`)))
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_shared","status":"completed","model":"gpt-r46-resume","output":[{"type":"reasoning","summary":[],"encrypted_content":"cipher-produced-by-A1"}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`)))
		_, second, err := ws.ReadMessage()
		if !assert.NoError(t, err) {
			return
		}
		fixture.calls <- responsesEncryptedResumeCall{channel: 0, authorization: r.Header.Get("Authorization"), input: second}
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"Encrypted function output content could not be decrypted or decoded."}}`)))
	}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer ws.Close()
		_, body, err := ws.ReadMessage()
		if !assert.NoError(t, err) {
			return
		}
		var create struct {
			Input common.RawMessage `json:"input"`
		}
		if !assert.NoError(t, common.Unmarshal(body, &create)) {
			return
		}
		fixture.calls <- responsesEncryptedResumeCall{channel: 1, authorization: r.Header.Get("Authorization"), input: create.Input}
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_shared","status":"in_progress"}}`)))
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_shared","status":"completed","model":"gpt-r46-resume","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`)))
		_, _, _ = ws.ReadMessage()
	}))
	for index, upstream := range []*httptest.Server{a, b} {
		fixture.channels[index].SetSetting(kitdto.ChannelSettings{ResponsesWebSocketEnabled: true, MaxConcurrentRequests: common.GetPointer(1)})
		require.NoError(t, fixture.db.Model(&fixture.channels[index]).Updates(map[string]any{"base_url": upstream.URL, "setting": fixture.channels[index].Setting}).Error)
	}
	require.NoError(t, service.FlushChannelCapacityDrains(t.Context()))
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	engine := gin.New()
	finished := make(chan struct{})
	engine.GET("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) { defer close(finished); ResponsesWebSocket(c) })
	gateway := httptest.NewServer(engine)
	defer gateway.Close()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", http.Header{"Authorization": {"Bearer sk-" + fixture.token.Key}})
	require.NoError(t, err)
	defer client.Close()
	require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
	firstCreate, err := common.Marshal(map[string]any{"type": "response.create", "model": "gpt-r46-resume", "input": "begin", "prompt_cache_key": fixture.session})
	require.NoError(t, err)
	require.NoError(t, client.WriteMessage(websocket.TextMessage, firstCreate))
	assert.Equal(t, "response.created", readResponsesWSTestEvent(t, client)["type"])
	assert.Equal(t, "response.completed", readResponsesWSTestEvent(t, client)["type"])
	secondCreate, err := common.Marshal(map[string]any{"type": "response.create", "model": "gpt-r46-resume", "input": common.RawMessage(responsesEncryptedResumeInput), "prompt_cache_key": fixture.session})
	require.NoError(t, err)
	require.NoError(t, client.WriteMessage(websocket.TextMessage, secondCreate))
	assert.Equal(t, "response.created", readResponsesWSTestEvent(t, client)["type"])
	assert.Equal(t, "response.completed", readResponsesWSTestEvent(t, client)["type"])
	require.Len(t, fixture.calls, 3)
	assert.Equal(t, 0, (<-fixture.calls).channel)
	assert.Equal(t, 0, (<-fixture.calls).channel)
	recovered := <-fixture.calls
	assert.Equal(t, 1, recovered.channel)
	assert.JSONEq(t, responsesEncryptedResumePlainInput, string(recovered.input))
	fixture.assertAccounting(t, 3)
	_ = client.Close()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("gateway WebSocket did not finish")
	}
}

func TestResponsesEncryptedResumeWebSocketProducerBoundary(t *testing.T) {
	for _, scenario := range []string{"unavailable producer recovers before send", "hard different channel sends nothing", "WebSocket output persists exact producer", "encrypted refusal recovers once", "encrypted failed framing recovers once", "output forbids recovery", "known usage forbids recovery"} {
		t.Run(scenario, func(t *testing.T) {
			fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
			firstWS := scenario == "WebSocket output persists exact producer"
			if !firstWS {
				require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
				require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
				fixture.assertAccounting(t, 1)
			}
			upstreamDone := make(chan struct{}, 3)
			for index := range fixture.channels {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
					if !assert.NoError(t, err) {
						return
					}
					defer ws.Close()
					defer func() { upstreamDone <- struct{}{} }()
					_, body, err := ws.ReadMessage()
					if !assert.NoError(t, err) {
						return
					}
					var create struct {
						Input common.RawMessage `json:"input"`
					}
					if !assert.NoError(t, common.Unmarshal(body, &create)) {
						return
					}
					fixture.calls <- responsesEncryptedResumeCall{channel: index, authorization: r.Header.Get("Authorization"), input: create.Input}
					if index == 0 && (scenario == "encrypted refusal recovers once" || scenario == "encrypted failed framing recovers once" || strings.HasSuffix(scenario, "forbids recovery")) {
						if scenario != "encrypted refusal recovers once" {
							created := `{"type":"response.created","response":{"id":"r46-rejected","status":"in_progress"}}`
							if scenario == "known usage forbids recovery" {
								created = `{"type":"response.created","response":{"id":"r46-rejected","status":"in_progress","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`
							}
							assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(created)))
						}
						if scenario == "output forbids recovery" {
							assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"already delivered"}`)))
						}
						failure := `{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"Encrypted function output content could not be decrypted or decoded."}}`
						if scenario == "encrypted failed framing recovers once" {
							failure = `{"type":"response.failed","response":{"id":"r46-rejected","status":"failed","error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"Encrypted function output content could not be decrypted or decoded."}}}`
						}
						assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(failure)))
						_, _, _ = ws.ReadMessage()
						return
					}
					assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"r46-ws","status":"completed","model":"gpt-r46-resume","output":[{"type":"reasoning","summary":[],"encrypted_content":"cipher-produced-by-A1"}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`)))
					_, _, _ = ws.ReadMessage()
				}))
				t.Cleanup(upstream.Close)
				fixture.channels[index].SetSetting(kitdto.ChannelSettings{ResponsesWebSocketEnabled: true, MaxConcurrentRequests: common.GetPointer(1)})
				require.NoError(t, fixture.db.Model(&fixture.channels[index]).Updates(map[string]any{"base_url": upstream.URL, "setting": fixture.channels[index].Setting}).Error)
			}
			if scenario == "unavailable producer recovers before send" {
				require.NoError(t, fixture.db.Model(&fixture.channels[0]).Update("status", common.ChannelStatusManuallyDisabled).Error)
				require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[0].Id).Update("enabled", false).Error)
			}
			require.NoError(t, service.FlushChannelCapacityDrains(t.Context()))
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			engine := gin.New()
			finished := make(chan struct{})
			engine.GET("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) { defer close(finished); ResponsesWebSocket(c) })
			gateway := httptest.NewServer(engine)
			t.Cleanup(gateway.Close)
			header := http.Header{"Authorization": {"Bearer sk-" + fixture.token.Key}}
			if scenario == "hard different channel sends nothing" {
				require.NoError(t, fixture.db.Model(fixture.user).Update("role", common.RoleRootUser).Error)
				header.Set("Authorization", fmt.Sprintf("Bearer sk-%s-%d", fixture.token.Key, fixture.channels[1].Id))
			}
			client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", header)
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			input := common.RawMessage(responsesEncryptedResumeInput)
			if firstWS {
				input = common.RawMessage(`"begin"`)
			}
			create, err := common.Marshal(map[string]any{"type": "response.create", "model": "gpt-r46-resume", "input": input, "prompt_cache_key": fixture.session})
			require.NoError(t, err)
			require.NoError(t, client.WriteMessage(websocket.TextMessage, create))
			require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
			result := readResponsesWSTestEvent(t, client)
			if strings.HasSuffix(scenario, "forbids recovery") {
				assert.Equal(t, "response.created", result["type"])
				if scenario == "output forbids recovery" {
					assert.Equal(t, "response.output_text.delta", readResponsesWSTestEvent(t, client)["type"])
				}
				result = readResponsesWSTestEvent(t, client)
			}
			charged := 2
			if scenario == "hard different channel sends nothing" {
				assert.Equal(t, "error", result["type"])
				assert.Equal(t, float64(http.StatusServiceUnavailable), result["status"])
				assert.Empty(t, fixture.calls)
				charged = 1
			} else if strings.HasSuffix(scenario, "forbids recovery") {
				assert.Equal(t, "error", result["type"])
				require.Len(t, fixture.calls, 1)
				assert.Equal(t, 0, (<-fixture.calls).channel)
			} else {
				require.Equal(t, "response.completed", result["type"])
				if strings.HasPrefix(scenario, "encrypted") {
					require.Len(t, fixture.calls, 2)
					first := <-fixture.calls
					assert.Equal(t, "Bearer r46-A1", first.authorization)
					assert.JSONEq(t, responsesEncryptedResumeInput, string(first.input))
				} else {
					require.Len(t, fixture.calls, 1)
				}
				call := <-fixture.calls
				if firstWS {
					assert.Equal(t, "Bearer r46-A1", call.authorization)
					charged = 1
				} else {
					assert.Equal(t, 1, call.channel)
					assert.JSONEq(t, responsesEncryptedResumePlainInput, string(call.input))
				}
			}
			_ = client.Close()
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
				t.Fatal("gateway WebSocket did not finish")
			}
			if scenario != "hard different channel sends nothing" {
				select {
				case <-upstreamDone:
				case <-time.After(5 * time.Second):
					t.Fatal("upstream WebSocket did not finish")
				}
			}
			fixture.assertAccounting(t, charged)
			if firstWS {
				var producer struct {
					ChannelID  int
					KeyEntryID int64
				}
				require.NoError(t, fixture.db.Table("channel_affinity_bindings").Where("channel_id = ?", fixture.channels[0].Id).Take(&producer).Error)
				assert.Equal(t, fixture.channels[0].KeyEntryIDs[0], producer.KeyEntryID)
			}
		})
	}
}

func TestResponsesEncryptedResumePassthroughClearsCaseFoldedInput(t *testing.T) {
	fixture := newResponsesEncryptedResumeFixture(t, false, 1, true)
	require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
	require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
	fixture.assertAccounting(t, 1)
	fixture.failure = "encrypted"
	bodies := make(chan []byte, 1)
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		bodies <- raw
		var body struct {
			Input common.RawMessage `json:"input"`
		}
		if !assert.NoError(t, common.Unmarshal(raw, &body)) {
			return
		}
		fixture.calls <- responsesEncryptedResumeCall{channel: 1, authorization: r.Header.Get("Authorization"), input: body.Input}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"r46-case-folded-B","object":"response","status":"completed","model":"gpt-r46-resume","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(b.Close)
	require.NoError(t, fixture.db.Model(&fixture.channels[1]).Update("base_url", b.URL).Error)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	session, err := common.Marshal(fixture.session)
	require.NoError(t, err)
	body := fmt.Sprintf(`{"model":"gpt-r46-resume","prompt_cache_key":%s,"input":%s,"Input":%s}`, session, responsesEncryptedResumePlainInput, responsesEncryptedResumeInput)
	engine := gin.New()
	engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Len(t, fixture.calls, 2)
	assert.Equal(t, 0, (<-fixture.calls).channel)
	recovered := <-fixture.calls
	assert.Equal(t, 1, recovered.channel)
	assert.JSONEq(t, responsesEncryptedResumePlainInput, string(recovered.input), "the effective final input sent through BodyStorage is plaintext")
	require.Len(t, bodies, 1)
	assert.NotContains(t, string(<-bodies), "cipher-", "no later case-folded alias can preserve opaque input")
	fixture.assertAccounting(t, 2)
}

func TestResponsesEncryptedResumeWebSocketBudgetRecoveryStopsBeforeC(t *testing.T) {
	fixture := newResponsesEncryptedResumeFixture(t, false, 3, false)
	require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
	require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
	fixture.assertAccounting(t, 1)
	require.NoError(t, model.MigrateChannelBudgets(fixture.db))
	var previousBudgetMarker model.Option
	markerErr := fixture.db.Where(map[string]any{"key": "internal.channel_budget.active_v1"}).Take(&previousBudgetMarker).Error
	markerExisted := markerErr == nil
	require.True(t, markerExisted || errors.Is(markerErr, gorm.ErrRecordNotFound), "read the fixture's prior budget activation state")
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.InitializeChannelBudgets())
	t.Cleanup(func() {
		var reservationIDs []int64
		require.NoError(t, fixture.db.Model(&model.ChannelBudgetReservation{}).Where("user_id = ?", fixture.user.Id).Pluck("id", &reservationIDs).Error)
		if len(reservationIDs) > 0 {
			require.NoError(t, fixture.db.Where("reservation_id IN ?", reservationIDs).Delete(&model.ChannelBudgetReservationItem{}).Error)
		}
		require.NoError(t, fixture.db.Where("user_id = ?", fixture.user.Id).Delete(&model.ChannelBudgetReservation{}).Error)
		require.NoError(t, fixture.db.Where("scope_type = ? AND scope_id = ?", model.BudgetScopeChannel, fixture.channels[1].Id).Delete(&model.ChannelBudgetOperation{}).Error)
		for _, channel := range fixture.channels {
			require.NoError(t, fixture.db.Where("channel_id = ?", channel.Id).Delete(&model.ChannelBudgetAccount{}).Error)
		}
		if markerExisted {
			require.NoError(t, fixture.db.Model(&model.Option{}).Where("key = ?", previousBudgetMarker.Key).Update("value", previousBudgetMarker.Value).Error)
		} else {
			require.NoError(t, fixture.db.Where(map[string]any{"key": "internal.channel_budget.active_v1"}).Delete(&model.Option{}).Error)
		}
	})
	// B remains a visible candidate with one quota unit available, but cannot
	// reserve this request's two-unit estimate. The refusal occurs at dial.
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-r46-resume":0.000004}`))
	_, err := model.SetChannelBudgetLimit(t.Context(), model.BudgetScopeChannel, int64(fixture.channels[1].Id), 0, true, 1)
	require.NoError(t, err)
	var calls [3]atomic.Int32
	for index := range fixture.channels {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls[index].Add(1)
			ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if !assert.NoError(t, err) {
				return
			}
			defer ws.Close()
			_, _, err = ws.ReadMessage()
			if !assert.NoError(t, err) {
				return
			}
			if index == 0 {
				assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"Encrypted function output content could not be decrypted or decoded."}}`)))
			} else {
				assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"r46-unexpected-C","status":"completed","model":"gpt-r46-resume","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`)))
			}
			_, _, _ = ws.ReadMessage()
		}))
		t.Cleanup(upstream.Close)
		fixture.channels[index].SetSetting(kitdto.ChannelSettings{ResponsesWebSocketEnabled: true, MaxConcurrentRequests: common.GetPointer(1)})
		require.NoError(t, fixture.db.Model(&fixture.channels[index]).Updates(map[string]any{"base_url": upstream.URL, "setting": fixture.channels[index].Setting}).Error)
	}
	require.NoError(t, service.FlushChannelCapacityDrains(t.Context()))
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	engine := gin.New()
	finished := make(chan struct{})
	engine.GET("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) { defer close(finished); ResponsesWebSocket(c) })
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", http.Header{"Authorization": {"Bearer sk-" + fixture.token.Key}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	create, err := common.Marshal(map[string]any{"type": "response.create", "model": "gpt-r46-resume", "input": common.RawMessage(responsesEncryptedResumeInput), "prompt_cache_key": fixture.session})
	require.NoError(t, err)
	require.NoError(t, client.WriteMessage(websocket.TextMessage, create))
	require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
	result := readResponsesWSTestEvent(t, client)
	assert.Equal(t, "error", result["type"])
	assert.Equal(t, float64(http.StatusServiceUnavailable), result["status"])
	assert.EqualValues(t, 1, calls[0].Load())
	assert.Zero(t, calls[1].Load(), "B is rejected by authoritative budget admission before dialing")
	assert.Zero(t, calls[2].Load(), "the one plaintext recovery candidate cannot advance to C")
	_ = client.Close()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("gateway WebSocket did not finish")
	}
	fixture.assertAccounting(t, 1)
}

func TestResponsesEncryptedResumeJSONWorkErrorSettlesWithoutReplay(t *testing.T) {
	fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
	warm := fixture.request(t, false)
	require.Equal(t, http.StatusOK, warm.Code, warm.Body.String())
	assert.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
	fixture.assertAccounting(t, 1)

	fixture.failure = "json-work-encrypted"
	result := fixture.request(t, true)
	assert.Equal(t, http.StatusOK, result.Code, "retain the upstream HTTP-200 error handling")
	require.Len(t, fixture.calls, 1, "A's reported work prevents an encrypted-context replay on B")
	call := <-fixture.calls
	assert.Equal(t, 0, call.channel)
	assert.Equal(t, "Bearer r46-A1", call.authorization)
	var logs []model.Log
	require.NoError(t, fixture.logDB.Where("token_id = ? AND type = ?", fixture.token.Id, model.LogTypeConsume).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	assert.Equal(t, 1, logs[0].Quota)
	assert.Positive(t, logs[1].Quota, "reported work settles a positive charge")
	assert.Equal(t, 11, logs[1].PromptTokens)
	assert.Equal(t, 3, logs[1].CompletionTokens)
	fixture.assertAccounting(t, logs[0].Quota+logs[1].Quota)
}

type responsesEncryptedResumeCall struct {
	channel       int
	authorization string
	input         common.RawMessage
	quota         int
}

type responsesEncryptedResumeFixture struct {
	db, logDB   *gorm.DB
	user        *model.User
	token       *model.Token
	channels    []model.Channel
	calls       chan responsesEncryptedResumeCall
	session     string
	header      string
	failure     string
	secondFails bool
	stream      bool
}

func newResponsesEncryptedResumeFixture(t *testing.T, cached bool, retries int, passthrough bool) *responsesEncryptedResumeFixture {
	t.Helper()
	user, token := setupResponsesWSRequestTest(t)
	db, logDB := model.DB, model.LOG_DB
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.Ability{}, &model.QuotaData{}))
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))
	// The memory cache outlives one fixture database. Restore it after each
	// test so a cached pass cannot leak into the next uncached fixture.
	previousMemoryCache := common.MemoryCacheEnabled
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })
	// Exercise the real startup migration, not a test-only version of the new
	// affinity schema. The baseline still compiles and fails on HTTP behavior.
	common.IsMasterNode = true
	require.NoError(t, model.InitDB())
	common.IsMasterNode = false
	migratedDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		pool, err := migratedDB.DB()
		if assert.NoError(t, err) {
			assert.NoError(t, pool.Close())
		}
	})
	require.NoError(t, db.Model(user).Update("setting", `{"billing_preference":"wallet_only","quota_warning_enabled":false}`).Error)
	oldRetries, oldLogs, oldErrors := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled
	oldCount, oldBatch, oldMemory := constant.CountToken, common.BatchUpdateEnabled, common.MemoryCacheEnabled
	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldStreamingTimeout })
	oldPrices, oldGroups := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
	oldUnits := common.QuotaPerUnit
	quota := operation_setting.GetQuotaSetting()
	oldTrust := quota.TrustQuotaUSD
	affinity := operation_setting.GetChannelAffinitySetting()
	oldAffinity := *affinity
	oldCodes := operation_setting.AutomaticRetryStatusCodesToString()
	common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = retries, true, false
	constant.CountToken, common.BatchUpdateEnabled, common.MemoryCacheEnabled = false, false, cached
	common.QuotaPerUnit, quota.TrustQuotaUSD = 500000, 0
	*affinity = operation_setting.ChannelAffinitySetting{Enabled: true, DefaultTTLSeconds: 60, MaxEntries: 100,
		Rules: []operation_setting.ChannelAffinityRule{{Name: "r46", ModelRegex: []string{"^gpt-r46-resume$"}, PathRegex: []string{"/v1/responses"}, SessionMode: "prefer", IncludeRuleName: true,
			KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "gjson", Path: "prompt_cache_key"}}}}}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-r46-resume":0.000002}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("500-599"))
	t.Cleanup(func() {
		common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = oldRetries, oldLogs, oldErrors
		constant.CountToken, common.BatchUpdateEnabled, common.MemoryCacheEnabled = oldCount, oldBatch, oldMemory
		common.QuotaPerUnit, quota.TrustQuotaUSD = oldUnits, oldTrust
		*affinity = oldAffinity
		assert.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
		assert.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(oldCodes))
		assert.NoError(t, logDB.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error)
	})
	service.InitHttpClient()
	fixture := &responsesEncryptedResumeFixture{db: db, logDB: logDB, user: user, token: token,
		channels: make([]model.Channel, 3), calls: make(chan responsesEncryptedResumeCall, 8), session: "private-r46-session-" + common.GetUUID()}
	// The routing cache outlives this fixture database. Remove retired rows
	// before SQLite can reuse their IDs and inherit an old polling cursor.
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	for index := range fixture.channels {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Input common.RawMessage `json:"input"`
			}
			if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var balance int
			assert.NoError(t, db.Model(user).Select("quota").Scan(&balance).Error)
			fixture.calls <- responsesEncryptedResumeCall{channel: index, authorization: r.Header.Get("Authorization"), input: body.Input, quota: balance}
			failure := ""
			if index == 0 {
				failure = fixture.failure
			} else if fixture.secondFails {
				failure = "encrypted"
			}
			if strings.HasPrefix(failure, "sse-") {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r46-response-A\",\"status\":\"in_progress\"}}\n\n")
				if failure == "sse-output" {
					_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"already delivered\"}\n\n")
				}
				usage := "null"
				if failure == "sse-usage" {
					usage = `{"input_tokens":1,"output_tokens":1,"total_tokens":2}`
				}
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"invalid_encrypted_content\",\"type\":\"invalid_request_error\",\"message\":\"Encrypted function output content could not be decrypted or decoded.\"},\"usage\":%s}}\n\n", usage)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if failure != "" {
				if failure == "json-work-encrypted" {
					_, _ = io.WriteString(w, `{"id":"partial-A","object":"response","status":"failed","error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"Encrypted function output content could not be decrypted or decoded."},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"partial answer"}]}],"usage":{"input_tokens":11,"output_tokens":3,"total_tokens":14}}`)
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				switch failure {
				case "ordinary":
					_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","code":"invalid_input","message":"input schema is invalid"}}`)
				case "encrypted-message":
					_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"Upstream encrypted content error"}}`)
				default:
					_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"Encrypted function output content could not be decrypted or decoded."}}`)
				}
				return
			}
			output := `[{"type":"reasoning","id":"rs_producer","summary":[],"encrypted_content":"cipher-produced-by-A1"}]`
			label := string(rune('A' + index))
			if fixture.stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r46-response-%s\",\"status\":\"completed\",\"output\":%s,\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\ndata: [DONE]\n\n", label, output)
				return
			}
			_, _ = fmt.Fprintf(w, `{"id":"r46-response-%s","object":"response","status":"completed","model":"gpt-r46-resume","output":%s,"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`, label, output)
		}))
		t.Cleanup(upstream.Close)
		label := string(rune('A' + index))
		fixture.channels[index] = model.Channel{Name: "R46-" + label, Type: constant.ChannelTypeOpenAI, Key: "r46-" + label + "1",
			BaseURL: &upstream.URL, Models: "gpt-r46-resume", Group: "default", Status: common.ChannelStatusEnabled,
			Priority: common.GetPointer(int64(30 - index*10)), AutoBan: common.GetPointer(0)}
		fixture.channels[index].SetSetting(kitdto.ChannelSettings{PassThroughBodyEnabled: passthrough, MaxConcurrentRequests: common.GetPointer(1)})
		if index == 0 {
			fixture.channels[index].Key += "\nr46-A2"
			fixture.channels[index].ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeyMode: constant.MultiKeyModePolling}
		}
		require.NoError(t, fixture.channels[index].Insert())
		t.Cleanup(func() { assert.NoError(t, fixture.channels[index].Delete()) })
	}
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	return fixture
}

func (fixture *responsesEncryptedResumeFixture) request(t *testing.T, resume bool) *httptest.ResponseRecorder {
	t.Helper()
	input := common.RawMessage(`"begin"`)
	if resume {
		input = common.RawMessage(responsesEncryptedResumeInput)
	}
	body := map[string]any{"model": "gpt-r46-resume", "input": input, "stream": fixture.stream}
	if fixture.header == "" {
		body["prompt_cache_key"] = fixture.session
	}
	encoded, err := common.Marshal(body)
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(encoded)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	if fixture.header != "" {
		request.Header.Set(fixture.header, fixture.session)
	}
	engine := gin.New()
	engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		Relay(c, types.RelayFormatOpenAIResponses)
	})
	result := httptest.NewRecorder()
	engine.ServeHTTP(result, request)
	return result
}

func (fixture *responsesEncryptedResumeFixture) assertAccounting(t *testing.T, charged int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	require.Eventually(t, func() bool {
		var user model.User
		var token model.Token
		return fixture.db.WithContext(ctx).First(&user, fixture.user.Id).Error == nil &&
			fixture.db.WithContext(ctx).First(&token, fixture.token.Id).Error == nil &&
			user.Quota == fixture.user.Quota-charged && token.RemainQuota == fixture.token.RemainQuota-charged &&
			user.UsedQuota == charged && token.UsedQuota == charged
	}, 3*time.Second, 10*time.Millisecond, "wallet, token and used quota settle once, or fully refund the failed resume")
}

func TestResponsesEncryptedResumeProcess(t *testing.T) {
	if os.Getenv("TEST_R46_CHILD") == "1" {
		common.IsMasterNode, common.RedisEnabled, common.MemoryCacheEnabled = false, false, false
		common.SQLitePath = os.Getenv("TEST_R46_SQLITE_PATH")
		require.NoError(t, model.InitDB())
		require.NoError(t, model.InitLogDB())
		defer model.CloseDB()
		constant.CountToken, common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false, true
		constant.ErrorLogEnabled, common.QuotaPerUnit, common.RetryTimes = false, 500000, 1
		operation_setting.GetQuotaSetting().TrustQuotaUSD = 0
		require.NoError(t, common.UnmarshalJsonStr(os.Getenv("TEST_R46_AFFINITY"), operation_setting.GetChannelAffinitySetting()))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-r46-resume":0.000002}`))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
		service.InitHttpClient()
		fixture := &responsesEncryptedResumeFixture{token: &model.Token{Key: os.Getenv("TEST_R46_TOKEN")}, session: os.Getenv("TEST_R46_SESSION")}
		response := fixture.request(t, true)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), "r46-response-A")
		return
	}
	fixture := newResponsesEncryptedResumeFixture(t, false, 1, false)
	require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
	first := <-fixture.calls
	require.Equal(t, "Bearer r46-A1", first.authorization)
	fixture.assertAccounting(t, 1)
	producerID := fixture.channels[0].KeyEntryIDs[0]
	updated, err := model.MutateChannelKeyEntries(t.Context(), fixture.channels[0].Id, fixture.channels[0].ChannelInfo.KeyEntryRevision,
		func(_ *gorm.DB, current *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
			require.Len(t, entries, 2)
			entries[0], entries[1] = entries[1], entries[0]
			current.ChannelInfo.MultiKeyPollingIndex = 0
			return entries, nil, nil
		})
	require.NoError(t, err)
	fixture.channels[0] = *updated
	require.Equal(t, producerID, updated.KeyEntryIDs[1], "A1 keeps its stable identity after moving to position 1")
	require.Equal(t, []string{"r46-A2", "r46-A1"}, updated.GetKeys())
	require.Zero(t, updated.ChannelInfo.MultiKeyPollingIndex, "ordinary polling deterministically selects A2 after restart")
	// Normal routing would now choose B. Only the durable producer binding
	// can retain channel A and the moved stable allocation A1 together.
	require.NoError(t, fixture.db.Model(&fixture.channels[1]).Update("priority", int64(100)).Error)
	require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[1].Id).Update("priority", int64(100)).Error)
	rules, err := common.Marshal(operation_setting.GetChannelAffinitySetting())
	require.NoError(t, err)
	require.NoError(t, service.FlushChannelCapacityDrains(t.Context()))
	// A separate test-binary process has no access to the parent's affinity
	// maps, Key polling state or Gin context. Its only common state is SQL.
	executable, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, executable, "-test.run=^TestResponsesEncryptedResumeProcess$", "-test.count=1")
	child.Env = append(os.Environ(), "TEST_R46_CHILD=1", "TEST_R46_SQLITE_PATH="+common.SQLitePath,
		"TEST_R46_TOKEN="+fixture.token.Key, "TEST_R46_SESSION="+fixture.session, "TEST_R46_AFFINITY="+string(rules))
	output, err := child.CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.Len(t, fixture.calls, 1)
	afterRestart := <-fixture.calls
	assert.Equal(t, 0, afterRestart.channel)
	assert.Equal(t, "Bearer r46-A1", afterRestart.authorization, "gateway restart must not rotate to A2")
	assert.JSONEq(t, responsesEncryptedResumeInput, string(afterRestart.input))
	fixture.assertAccounting(t, 2)
}

func TestResponsesEncryptedResumeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, mode, failure string
		pin, target         int
		capacity, disabled  bool
		ordinaryRetry       bool
		secondServerError   bool
		retries, status     int
		wantAttempts        int
		wantDrop            bool
	}{
		{name: "explicit off ignores a durable pin", mode: "off", target: 1, retries: 1, status: 200, wantAttempts: 1},
		{name: "unmatched rule ignores a durable pin", mode: "unmatched", target: 1, retries: 1, status: 200, wantAttempts: 1},
		{name: "strict allows only the encrypted recovery", mode: "strict", failure: "encrypted", target: 1, retries: 1, status: 200, wantAttempts: 2, wantDrop: true},
		{name: "strict ordinary 400 never recovers", mode: "strict", failure: "ordinary", ordinaryRetry: true, retries: 2, status: 400, wantAttempts: 1},
		{name: "hard producer pin retains stable Key", pin: 1, retries: 1, status: 200, wantAttempts: 1},
		{name: "hard producer pin never escapes encrypted refusal", pin: 1, failure: "encrypted", retries: 2, status: 400, wantAttempts: 1},
		{name: "different hard channel never receives opaque context", pin: 2, retries: 2, status: 503},
		{name: "busy producer cannot use independent sibling", capacity: true, target: 1, retries: 1, status: 200, wantAttempts: 1, wantDrop: true},
		{name: "unavailable producer cannot bypass zero budget", disabled: true, status: 503},
		{name: "one plaintext recovery stops after a generic server error", failure: "encrypted", secondServerError: true, target: 1, retries: 3, status: 500, wantAttempts: 2, wantDrop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newResponsesEncryptedResumeFixture(t, true, tc.retries, false)
			if tc.capacity {
				updated, err := model.MutateChannelKeyEntries(t.Context(), fixture.channels[0].Id, fixture.channels[0].ChannelInfo.KeyEntryRevision,
					func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
						entries[0].MaxConcurrentRequests = common.GetPointer(1)
						entries[1].MaxConcurrentRequests = common.GetPointer(0)
						entries[0].ConfigRevision++
						entries[1].ConfigRevision++
						return entries, nil, nil
					})
				require.NoError(t, err)
				fixture.channels[0] = *updated
			}
			require.Equal(t, http.StatusOK, fixture.request(t, false).Code)
			require.Equal(t, "Bearer r46-A1", (<-fixture.calls).authorization)
			fixture.assertAccounting(t, 1)
			affinity := operation_setting.GetChannelAffinitySetting()
			switch tc.mode {
			case "off", "strict":
				affinity.Rules[0].SessionMode = tc.mode
			case "unmatched":
				affinity.Rules[0].ModelRegex = []string{"^different-model$"}
			}
			if tc.mode == "off" || tc.mode == "unmatched" {
				require.NoError(t, fixture.db.Model(&fixture.channels[1]).Update("priority", int64(100)).Error)
				require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[1].Id).Update("priority", int64(100)).Error)
			}
			if tc.disabled {
				require.NoError(t, fixture.db.Model(&fixture.channels[0]).Update("status", common.ChannelStatusManuallyDisabled).Error)
				require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[0].Id).Update("enabled", false).Error)
			}
			if tc.ordinaryRetry {
				require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("400,500-599"))
			}
			if tc.secondServerError {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
					var body struct{ Input common.RawMessage }
					if !assert.NoError(t, common.DecodeJson(request.Body, &body)) {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					var balance int
					assert.NoError(t, fixture.db.Model(fixture.user).Select("quota").Scan(&balance).Error)
					fixture.calls <- responsesEncryptedResumeCall{channel: 1, authorization: request.Header.Get("Authorization"), input: body.Input, quota: balance}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = io.WriteString(w, `{"error":{"type":"server_error","code":"server_error","message":"unavailable"}}`)
				}))
				t.Cleanup(upstream.Close)
				require.NoError(t, fixture.db.Model(&fixture.channels[1]).Update("base_url", upstream.URL).Error)
			}
			require.NoError(t, service.FlushChannelCapacityDrains(t.Context()))
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			if tc.capacity {
				lease, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), channelCapacityAllocationForTest(t, fixture.channels[0].Id, 0))
				require.Nil(t, apiErr)
				t.Cleanup(lease.Release)
			}
			fixture.failure = tc.failure
			input := map[string]any{"model": "gpt-r46-resume", "input": common.RawMessage(responsesEncryptedResumeInput), "prompt_cache_key": fixture.session}
			body, err := common.Marshal(input)
			require.NoError(t, err)
			engine := gin.New()
			engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(c *gin.Context) {
				if tc.pin > 0 {
					service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: fixture.channels[tc.pin-1].Id,
						Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
				}
			}, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
			request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			assert.Equal(t, tc.status, response.Code, response.Body.String())
			require.Len(t, fixture.calls, tc.wantAttempts, "no sibling Key, third channel or unbudgeted upstream attempt")
			for index := range tc.wantAttempts {
				call := <-fixture.calls
				target := tc.target
				if tc.wantAttempts == 2 && index == 0 {
					target = 0
				}
				assert.Equal(t, target, call.channel)
				key := "Bearer r46-A1"
				if target == 1 {
					key = "Bearer r46-B1"
				}
				assert.Equal(t, key, call.authorization)
				assert.Equal(t, fixture.user.Quota-2, call.quota)
				wantInput := responsesEncryptedResumeInput
				if tc.wantDrop && target == 1 {
					wantInput = responsesEncryptedResumePlainInput
				}
				assert.JSONEq(t, wantInput, string(call.input))
			}
			charged := 1
			if tc.status == http.StatusOK {
				charged++
			}
			fixture.assertAccounting(t, charged)
			self, _, err := model.GetUserLogs(fixture.user.Id, model.LogFilter{}, 0, 100)
			require.NoError(t, err)
			for _, entry := range self {
				assert.NotContains(t, entry.Other, "encrypted context dropped")
				assert.NotContains(t, entry.Other, "admin_info")
			}
		})
	}
}

func TestChannel429AvoidHTTPRoutingAcrossRequests(t *testing.T) {
	for _, cached := range []bool{false, true} {
		for _, tc := range []struct {
			name           string
			threshold      int
			disabled       bool
			capacity       bool
			retries        int
			mapping        string
			wantPerRequest []string
			wantA, wantB   int32
		}{
			{name: "threshold one avoids highest priority on the next request", threshold: 1, wantPerRequest: []string{"A-error", "B"}, wantA: 1, wantB: 1},
			{name: "threshold two needs two real upstream attempts", threshold: 2, wantPerRequest: []string{"A-error", "A-error", "B"}, wantA: 2, wantB: 1},
			{name: "switch off preserves repeated highest-priority routing", disabled: true, threshold: 1, wantPerRequest: []string{"A-error", "A-error"}, wantA: 2},
			{name: "received 429 still counts after status mapping", threshold: 1, mapping: `{"429":503}`, wantPerRequest: []string{"A-error", "B"}, wantA: 1, wantB: 1},
			{name: "same request retry avoids the recorded channel without extra retry budget", threshold: 1, retries: 1, wantPerRequest: []string{"B", "B"}, wantA: 1, wantB: 2},
			{name: "capacity 429 never records cooldown", threshold: 1, capacity: true, wantPerRequest: []string{"B", "A"}, wantA: 1, wantB: 1},
		} {
			t.Run(fmt.Sprintf("cache=%t/%s", cached, tc.name), func(t *testing.T) {
				require.NoError(t, i18n.Init())
				user, token := setupResponsesWSRequestTest(t)
				db, logDB := model.DB, model.LOG_DB
				require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.QuotaData{}))
				require.NoError(t, logDB.AutoMigrate(&model.Log{}))
				require.NoError(t, db.Model(user).Update("setting", `{"billing_preference":"wallet_only","quota_warning_enabled":false}`).Error)
				previousRetries, previousLogs, previousErrors := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled
				previousCount, previousBatch, previousMemory := constant.CountToken, common.BatchUpdateEnabled, common.MemoryCacheEnabled
				previousPrices, previousGroups := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
				previousUnits := common.QuotaPerUnit
				quotaSettings := operation_setting.GetQuotaSetting()
				previousTrust := quotaSettings.TrustQuotaUSD
				affinity := operation_setting.GetChannelAffinitySetting()
				previousAffinity := *affinity
				previousRetryCodes := operation_setting.AutomaticRetryStatusCodesToString()
				common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = tc.retries, true, true
				constant.CountToken, common.BatchUpdateEnabled, common.MemoryCacheEnabled = false, false, cached
				common.QuotaPerUnit, quotaSettings.TrustQuotaUSD = 500000, 0
				*affinity = operation_setting.ChannelAffinitySetting{RetryAvoidFailedChannels: false}
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"r33-http-routing":0.000002}`))
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
				require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("429,500-599"))
				t.Cleanup(func() {
					common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = previousRetries, previousLogs, previousErrors
					constant.CountToken, common.BatchUpdateEnabled, common.MemoryCacheEnabled = previousCount, previousBatch, previousMemory
					common.QuotaPerUnit, quotaSettings.TrustQuotaUSD = previousUnits, previousTrust
					*affinity = previousAffinity
					assert.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
					assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
					assert.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(previousRetryCodes))
					assert.NoError(t, logDB.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error)
				})
				service.InitHttpClient()
				var calls [2]atomic.Int32
				channels := make([]model.Channel, 2)
				for index := range channels {
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						calls[index].Add(1)
						w.Header().Set("Content-Type", "application/json")
						if index == 0 && !tc.capacity {
							w.WriteHeader(http.StatusTooManyRequests)
							_, _ = io.WriteString(w, `{"error":{"message":"r33-private-provider-prose","type":"rate_limit_error","code":"rate_limit_exceeded","api_key":"r33-private-channel-key-0"}}`)
							return
						}
						_, _ = fmt.Fprintf(w, `{"id":"r33-%d-success","object":"response","status":"completed","model":"r33-http-routing","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`, index)
					}))
					t.Cleanup(upstream.Close)
					channels[index] = model.Channel{
						Id: user.Id*10 + index, Name: fmt.Sprintf("r33-%d", index), Type: constant.ChannelTypeOpenAI, Key: fmt.Sprintf("r33-private-channel-key-%d", index),
						BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "r33-http-routing",
						Priority: common.GetPointer(int64(100 - index*90)), AutoBan: common.GetPointer(0),
					}
					if index == 0 {
						setting := fmt.Sprintf(`{"avoid_after_429_enabled":%t,"avoid_after_429_threshold":%d,"avoid_after_429_cooldown_seconds":60,"max_concurrent_requests":1}`, !tc.disabled, tc.threshold)
						channels[index].Setting = &setting
						if tc.mapping != "" {
							channels[index].StatusCodeMapping = &tc.mapping
						}
					}
					require.NoError(t, channels[index].Insert())
					t.Cleanup(func() {
						assert.NoError(t, service.FlushChannelCapacityDrains(context.Background()))
						assert.NoError(t, channels[index].Delete())
						model.CacheRemoveChannel(channels[index].Id)
					})
				}
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				var held *service.ChannelCapacityLease
				if tc.capacity {
					var apiErr *types.NewAPIError
					held, apiErr = service.AcquireAllocationChannelCapacity(t.Context(), channelCapacityAllocationForTest(t, channels[0].Id, 0))
					require.Nil(t, apiErr)
					t.Cleanup(held.Release)
				}
				engine := gin.New()
				engine.POST("/v1/responses", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
					defer common.CleanupBodyStorage(c)
					Relay(c, types.RelayFormatOpenAIResponses)
				})
				charged := 0
				for requestIndex, want := range tc.wantPerRequest {
					if requestIndex > 0 && held != nil {
						held.Release()
					}
					request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"r33-http-routing","input":"hello"}`))
					request.Header.Set("Authorization", "Bearer sk-"+token.Key)
					request.Header.Set("Content-Type", "application/json")
					response := httptest.NewRecorder()
					engine.ServeHTTP(response, request)
					if want == "A-error" {
						assert.NotContains(t, response.Body.String(), "r33-private-provider-prose")
						assert.NotContains(t, response.Body.String(), "r33-private-channel-key")
						assert.Equal(t, http.StatusTooManyRequests, response.Code, response.Body.String())
					} else {
						charged++
						assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
						upstreamIndex := 1
						if want == "A" {
							upstreamIndex = 0
						}
						assert.Contains(t, response.Body.String(), fmt.Sprintf("r33-%d-success", upstreamIndex))
					}
					accountingCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
					require.Eventually(t, func() bool {
						var currentUser model.User
						var currentToken model.Token
						return db.WithContext(accountingCtx).First(&currentUser, user.Id).Error == nil &&
							db.WithContext(accountingCtx).First(&currentToken, token.Id).Error == nil &&
							currentUser.Quota == user.Quota-charged && currentToken.RemainQuota == token.RemainQuota-charged
					}, 3*time.Second, 10*time.Millisecond, "each real request settles once or refunds before the next request")
					cancel()
				}
				assert.Equal(t, tc.wantA, calls[0].Load())
				assert.Equal(t, tc.wantB, calls[1].Load())
				var logs []model.Log
				require.NoError(t, logDB.Where("token_id = ?", token.Id).Order("id").Find(&logs).Error)
				consumeCount := 0
				var recorded, skipped bool
				for _, entry := range logs {
					assert.NotContains(t, entry.Content, "r33-private-provider-prose")
					assert.NotContains(t, entry.Other, "r33-private-channel-key")
					if entry.Type == model.LogTypeConsume {
						consumeCount++
						assert.Equal(t, 1, entry.Quota)
					}
					var other struct {
						AdminInfo struct {
							UpstreamError map[string]any        `json:"upstream_error"`
							RequestPolicy []service.PolicyEvent `json:"request_policy"`
						} `json:"admin_info"`
					}
					require.NoError(t, common.UnmarshalJsonStr(entry.Other, &other))
					upstream := other.AdminInfo.UpstreamError
					if entry.Type == model.LogTypeError {
						require.NotNil(t, upstream)
						assert.Equal(t, float64(http.StatusTooManyRequests), upstream["status"])
						assert.Equal(t, "r33-private-provider-prose", upstream["message"])
						assert.Equal(t, "rate_limit_error", upstream["type"])
						assert.Equal(t, "rate_limit_exceeded", upstream["code"])
						assert.Contains(t, upstream["body"], "r33-private-provider-prose")
						assert.Contains(t, upstream["body"], "***")
					} else {
						assert.Nil(t, upstream)
						assert.NotContains(t, entry.Other, "r33-private-provider-prose")
					}
					for _, event := range other.AdminInfo.RequestPolicy {
						recorded = recorded || event.Decision.Reason == "channel_429_recorded"
						skipped = skipped || event.Decision.Reason == "channel_429_cooldown"
					}
				}
				assert.Equal(t, charged, consumeCount)
				assert.Equal(t, !tc.disabled && !tc.capacity, recorded, "failed-attempt logs expose a fixed cooldown-start event")
				assert.Equal(t, !tc.disabled && !tc.capacity, skipped, "successful replacement logs expose the skip")
				selfLogs, _, err := model.GetUserLogs(user.Id, model.LogFilter{}, 0, 100)
				require.NoError(t, err)
				require.Len(t, selfLogs, len(logs))
				tokenLogs, err := model.GetLogByTokenId(token.Id)
				require.NoError(t, err)
				for _, projected := range append(selfLogs, tokenLogs...) {
					assert.NotContains(t, projected.Other, "r33-private-provider-prose")
					assert.NotContains(t, projected.Other, "channel_429")
					assert.NotContains(t, projected.Other, "admin_info")
				}
				for _, channel := range channels {
					stored, err := model.GetChannelById(channel.Id, true)
					require.NoError(t, err)
					assert.Equal(t, common.ChannelStatusEnabled, stored.Status)
					assert.Equal(t, channel.Priority, stored.Priority)
				}
			})
		}
	}
}

func TestChannelWaitRouting(t *testing.T) {
	for _, tc := range []struct {
		name        string
		local       bool
		pinned      bool
		strict      bool
		cancel      bool
		revoke      string
		upstream    string
		two         bool
		independent *int
		wantA       int32
		wantB       int32
		wantCharge  int
	}{
		{name: "pinned local capacity waits before billing", local: true, pinned: true, wantA: 1, wantCharge: 1},
		{name: "cancel removes local waiter without billing", local: true, pinned: true, cancel: true},
		{name: "changed group model scope selects next grant", local: true, two: true, revoke: "group", wantB: 1, wantCharge: 1},
		{name: "changed goal policy selects next grant", local: true, two: true, revoke: "goal", wantB: 1, wantCharge: 1},
		{name: "disabled keys select next grant", local: true, two: true, revoke: "key", wantB: 1, wantCharge: 1},
		{name: "unlimited upstream busy waits with zero retry budget", upstream: "busy", wantA: 2, wantCharge: 1},
		{name: "all upstream candidates busy wait with zero retry budget", upstream: "busy", two: true, wantA: -1, wantB: -1, wantCharge: 1},
		{name: "upstream busy inherited Key selects independent sibling", upstream: "busy", independent: common.GetPointer(1), wantA: 2, wantCharge: 1},
		{name: "upstream busy inherited Key selects unlimited sibling", upstream: "busy", independent: common.GetPointer(0), wantA: 2, wantCharge: 1},
		{name: "pinned upstream busy stays pinned", upstream: "busy", pinned: true, two: true, wantA: 2, wantCharge: 1},
		{name: "strict upstream busy stays bound", upstream: "busy", strict: true, two: true, wantA: 2, wantCharge: 1},
		{name: "generic 429 does not queue", upstream: "rate_limit", wantA: 1},
		{name: "quota 429 does not queue", upstream: "quota", wantA: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, i18n.Init())
			user, token := setupResponsesWSRequestTest(t)
			db, logDB := model.DB, model.LOG_DB
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.QuotaData{}))
			require.NoError(t, logDB.AutoMigrate(&model.Log{}))
			// These routing cases do not exercise asynchronous quota notifications.
			require.NoError(t, db.Model(user).Update("setting", `{"billing_preference":"wallet_only","quota_warning_enabled":false}`).Error)
			previousRetries, previousLogs, previousErrors := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled
			previousCount, previousBatch, previousTimeout := constant.CountToken, common.BatchUpdateEnabled, constant.StreamingTimeout
			previousPrices, previousGroups := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
			previousUnits := common.QuotaPerUnit
			quotaSettings := operation_setting.GetQuotaSetting()
			previousTrust := quotaSettings.TrustQuotaUSD
			general := operation_setting.GetGeneralSetting()
			previousPing, previousInterval := general.PingIntervalEnabled, general.PingIntervalSeconds
			affinity := operation_setting.GetChannelAffinitySetting()
			previousAffinity := *affinity
			common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = 0, true, false
			constant.CountToken, common.BatchUpdateEnabled, constant.StreamingTimeout = false, false, 30
			common.QuotaPerUnit, quotaSettings.TrustQuotaUSD = 500000, 0
			general.PingIntervalEnabled, general.PingIntervalSeconds = true, 1
			*affinity = operation_setting.ChannelAffinitySetting{RetryAvoidFailedChannels: true}
			if tc.strict {
				*affinity = operation_setting.ChannelAffinitySetting{Enabled: true, RetryAvoidFailedChannels: true, DefaultTTLSeconds: 60,
					Rules: []operation_setting.ChannelAffinityRule{{Name: t.Name(), ModelRegex: []string{".*"}, SessionMode: "strict", KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}}}}}
			}
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"channel-wait-routing-test":0.000002}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
			t.Setenv("CHANNEL_WAIT_TIMEOUT_SECONDS", "5")
			t.Cleanup(func() {
				common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = previousRetries, previousLogs, previousErrors
				constant.CountToken, common.BatchUpdateEnabled, constant.StreamingTimeout = previousCount, previousBatch, previousTimeout
				common.QuotaPerUnit, quotaSettings.TrustQuotaUSD = previousUnits, previousTrust
				general.PingIntervalEnabled, general.PingIntervalSeconds = previousPing, previousInterval
				*affinity = previousAffinity
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
				require.NoError(t, logDB.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error)
			})
			service.InitHttpClient()
			var calls [2]atomic.Int32
			reserved := make(chan int, 8)
			credentials := make(chan string, 8)
			channels := make([]model.Channel, 1)
			if tc.two {
				channels = make([]model.Channel, 2)
			}
			for i := range channels {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					attempt := calls[i].Add(1)
					credentials <- r.Header.Get("Authorization")
					var quota int
					err := db.Model(user).Select("quota").Scan(&quota).Error
					assert.NoError(t, err)
					reserved <- quota
					if attempt == 1 && tc.upstream != "" {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusTooManyRequests)
						switch tc.upstream {
						case "busy":
							_, _ = io.WriteString(w, `{"error":{"code":"concurrency_limit_exceeded","message":"concurrency limit exceeded for user","type":"rate_limit_error"}}`)
						case "quota":
							_, _ = io.WriteString(w, `{"error":{"code":"insufficient_quota","message":"quota exhausted","type":"insufficient_quota"}}`)
						default:
							_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded","message":"rate limit exceeded","type":"rate_limit_error"}}`)
						}
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"answer-%d\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"wait-success\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\ndata: [DONE]\n\n", i)
				}))
				t.Cleanup(upstream.Close)
				channels[i] = model.Channel{Id: user.Id*10 + i, Name: fmt.Sprintf("wait-%d", i), Type: constant.ChannelTypeOpenAI, Key: "test-only-channel-wait", BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "channel-wait-routing-test", Priority: common.GetPointer(int64(10 - i)), AutoBan: common.GetPointer(0)}
				if tc.local {
					channels[i].SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
				}
				if tc.revoke == "key" && i == 0 {
					channels[i].ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1, MultiKeyStatusList: map[int]int{0: common.ChannelStatusEnabled}}
				}
				if tc.independent != nil {
					channels[i].Key += "\nindependent-wait-key"
					channels[i].ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeyMode: constant.MultiKeyModePolling}
				}
				require.NoError(t, channels[i].Insert())
				if tc.independent != nil {
					updated, err := model.MutateChannelKeyEntries(t.Context(), channels[i].Id, channels[i].ChannelInfo.KeyEntryRevision,
						func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
							require.Len(t, entries, 2)
							entries[1].MaxConcurrentRequests = tc.independent
							entries[1].ConfigRevision++
							return entries, nil, nil
						})
					require.NoError(t, err)
					channels[i] = *updated
				}
				t.Cleanup(func() {
					require.NoError(t, db.Where("channel_id = ?", channels[i].Id).Delete(&model.ChannelKeyEntry{}).Error)
					require.NoError(t, db.Where("channel_id = ?", channels[i].Id).Delete(&model.Ability{}).Error)
					require.NoError(t, db.Delete(&channels[i]).Error)
				})
			}
			var held []*service.ChannelCapacityLease
			if tc.local {
				for i := range channels {
					allocation := channelCapacityAllocationForTest(t, channels[i].Id, 0)
					require.Nil(t, allocation.MaxConcurrentRequests, "the held Key inherits the channel's shared pool")
					lease, apiErr := service.AcquireAllocationChannelCapacity(context.Background(), allocation)
					require.Nil(t, apiErr)
					held = append(held, lease)
					t.Cleanup(lease.Release)
				}
			}
			started := make(chan struct{})
			finished := make(chan struct{})
			engine := gin.New()
			engine.Use(func(c *gin.Context) {
				close(started)
				defer close(finished)
				c.Next()
			})
			engine.POST("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) {
				if tc.pinned {
					service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: channels[0].Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
				}
			}, middleware.Distribute(), func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				defer service.ClearCurrentChannelAffinityCache(c)
				Relay(c, types.RelayFormatOpenAIResponses)
			})
			gateway := httptest.NewServer(engine)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			// Registered last so failures also stop the request and observe its SQL
			// accounting before channel deletion or fixture globals are restored.
			t.Cleanup(func() {
				cancel()
				gateway.CloseClientConnections()
				gateway.Close()
				select {
				case <-started:
				default:
					return
				}
				select {
				case <-finished:
				case <-time.After(3 * time.Second):
					t.Error("relay did not finish during cleanup")
					return
				}
				cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancelCleanup()
				// Cancellation may precede the expected success. Only cleanup follows
				// the committed logs; normal assertions still require tc.wantCharge.
				require.Eventually(t, func() bool {
					var logs []model.Log
					if err := logDB.WithContext(cleanupCtx).Where("token_id = ? AND type = ?", token.Id, model.LogTypeConsume).Find(&logs).Error; err != nil {
						return false
					}
					charge := 0
					for _, log := range logs {
						charge += log.Quota
					}
					var currentUser model.User
					var currentToken model.Token
					return db.WithContext(cleanupCtx).First(&currentUser, user.Id).Error == nil &&
						db.WithContext(cleanupCtx).First(&currentToken, token.Id).Error == nil &&
						currentUser.Quota == user.Quota-charge && currentToken.RemainQuota == token.RemainQuota-charge
				}, 3*time.Second, 10*time.Millisecond, "cleanup must observe the persisted wallet and token accounting")
			})
			body := `{"model":"channel-wait-routing-test","input":"hello","stream":true}`
			if tc.revoke == "goal" {
				body = `{"model":"channel-wait-routing-test","input":"hello","stream":true,"client_metadata":{"x-codex-turn-metadata":"{\"turn_trigger\":\"goal\"}"}}`
			}
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, gateway.URL+"/v1/responses", strings.NewReader(body))
			require.NoError(t, err)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			request.Header.Set("X-Session", t.Name())
			response, err := gateway.Client().Do(request)
			require.NoError(t, err)
			defer response.Body.Close()
			reader := bufio.NewReader(response.Body)
			if tc.local {
				line, err := reader.ReadString('\n')
				require.NoError(t, err)
				require.Equal(t, ": keepalive\n", line)
				assert.Zero(t, calls[0].Load(), "waiting must not contact the upstream")
				var quota int
				require.NoError(t, db.Model(user).Select("quota").Scan(&quota).Error)
				assert.Equal(t, user.Quota, quota, "initial admission waiting must not reserve quota")
				switch tc.revoke {
				case "group":
					channels[0].SetOtherSettings(kitdto.ChannelOtherSettings{GroupModels: map[string][]string{"default": {"another-model"}}})
					require.NoError(t, db.Model(&channels[0]).Update("settings", channels[0].OtherSettings).Error)
				case "goal":
					settings := channels[0].GetSetting()
					settings.DenyGoal = true
					channels[0].SetSetting(settings)
					require.NoError(t, db.Model(&channels[0]).Update("setting", channels[0].Setting).Error)
				case "key":
					_, err := model.MutateChannelKeyEntries(t.Context(), channels[0].Id, channels[0].ChannelInfo.KeyEntryRevision,
						func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
							require.Len(t, entries, 1)
							entries[0].Status = common.ChannelStatusManuallyDisabled
							entries[0].ConfigRevision++
							return entries, nil, nil
						})
					require.NoError(t, err)
					entry, err := model.ChannelKeyEntryByID(channels[0].Id, channels[0].ChannelKeyEntryID(0))
					require.NoError(t, err)
					require.Equal(t, common.ChannelStatusManuallyDisabled, entry.Status)
					stored, err := model.GetChannelById(channels[0].Id, true)
					require.NoError(t, err)
					require.Equal(t, common.ChannelStatusEnabled, stored.Status)
					require.Equal(t, common.ChannelStatusManuallyDisabled, stored.ChannelInfo.MultiKeyStatusList[0])
				}
				if tc.cancel {
					cancel()
				} else {
					for _, lease := range held {
						lease.Release()
					}
				}
			}
			result, readErr := io.ReadAll(reader)
			if !tc.cancel {
				require.NoError(t, readErr)
			}
			select {
			case <-finished:
			case <-time.After(3 * time.Second):
				t.Fatal("relay did not finish after response or cancellation")
			}
			if tc.wantA < 0 {
				assert.GreaterOrEqual(t, calls[0].Load(), int32(1))
				assert.GreaterOrEqual(t, calls[1].Load(), int32(1))
				assert.Equal(t, int32(3), calls[0].Load()+calls[1].Load(), "two refusals precede one successful probe")
			} else {
				assert.Equal(t, tc.wantA, calls[0].Load())
				assert.Equal(t, tc.wantB, calls[1].Load())
			}
			if tc.wantCharge > 0 {
				assert.Equal(t, http.StatusOK, response.StatusCode, string(result))
				assert.Equal(t, 1, strings.Count(string(result), "wait-success"), "only one completed response may be delivered")
				assert.NotContains(t, string(result), "concurrency_limit_exceeded")
			} else if !tc.cancel {
				assert.Equal(t, http.StatusTooManyRequests, response.StatusCode, string(result))
				assert.NotContains(t, string(result), ": keepalive")
			}
			if tc.independent != nil {
				require.Len(t, credentials, 2)
				assert.Equal(t, "Bearer test-only-channel-wait", <-credentials)
				assert.Equal(t, "Bearer independent-wait-key", <-credentials, "busy shared capacity must not exclude an independent sibling")
			}
			close(reserved)
			for quota := range reserved {
				assert.Equal(t, user.Quota-1, quota, "every upstream attempt must share one reservation")
			}
			// Handler completion only schedules a failed request's refund. With
			// Redis and batching disabled, both SQL balances fence its quota work.
			accountingCtx, cancelAccounting := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancelAccounting()
			require.Eventually(t, func() bool {
				var currentUser model.User
				var currentToken model.Token
				return db.WithContext(accountingCtx).First(&currentUser, user.Id).Error == nil &&
					db.WithContext(accountingCtx).First(&currentToken, token.Id).Error == nil &&
					currentUser.Quota == user.Quota-tc.wantCharge && currentToken.RemainQuota == token.RemainQuota-tc.wantCharge
			}, 3*time.Second, 10*time.Millisecond, "wallet and token must reflect exactly one final charge or a full refund")
			var quota int
			require.NoError(t, db.Model(user).Select("quota").Scan(&quota).Error)
			assert.Equal(t, user.Quota-tc.wantCharge, quota)
			var tokenQuota int
			require.NoError(t, db.Model(token).Select("remain_quota").Scan(&tokenQuota).Error)
			assert.Equal(t, token.RemainQuota-tc.wantCharge, tokenQuota)
			var logs []model.Log
			require.NoError(t, logDB.Where("token_id = ? AND type = ?", token.Id, model.LogTypeConsume).Find(&logs).Error)
			assert.Len(t, logs, tc.wantCharge, "busy attempts and canceled waits must never settle")
			for i, lease := range held {
				lease.Release()
				probe, apiErr := service.AcquireAllocationChannelCapacity(context.Background(), channelCapacityAllocationForTest(t, channels[i].Id, 0))
				require.Nil(t, apiErr, "completed or canceled wait must release its slot")
				probe.Release()
			}
		})
	}
}

func TestRequestPolicyUpstreamHTTPFailover(t *testing.T) {
	require.NoError(t, i18n.Init())
	user, token := setupResponsesWSRequestTest(t)
	require.NoError(t, model.MigrateRequestErrorMonitor(model.DB))
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{}, &model.QuotaData{}))
	previousRetries, previousLogs, previousErrors := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled
	previousCount, previousBatch := constant.CountToken, common.BatchUpdateEnabled
	previousStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	previousRatios, previousGroups := ratio_setting.ModelRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	previousRetryCodes := operation_setting.AutomaticRetryStatusCodesToString()
	affinity := operation_setting.GetChannelAffinitySetting()
	previousAffinity := *affinity
	quotaSettings := operation_setting.GetQuotaSetting()
	previousFreePreConsume := quotaSettings.EnableFreeModelPreConsume
	common.LogConsumeEnabled, constant.ErrorLogEnabled, constant.CountToken, common.BatchUpdateEnabled = false, false, false, false
	quotaSettings.EnableFreeModelPreConsume = false
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"upstream-failover-test":0}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("401-407,500-599"))
	t.Cleanup(func() {
		common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = previousRetries, previousLogs, previousErrors
		constant.CountToken, common.BatchUpdateEnabled = previousCount, previousBatch
		constant.StreamingTimeout = previousStreamingTimeout
		quotaSettings.EnableFreeModelPreConsume = previousFreePreConsume
		*affinity = previousAffinity
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(previousRetryCodes))
	})
	service.InitHttpClient()
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		streamBody  string
		consumeOnly bool
		retries     int
		secondFail  bool
		firstByte   bool
		pinned      bool
		strict      bool
		wantStatus  int
		wantSecond  int32
		wantReason  string
	}{
		{name: "structured removed model", status: 404, body: `{"error":{"message":"Model gpt-6-astra is not supported by any configured account in this group","type":"invalid_request_error","code":"model_not_found"}}`, retries: 2, wantStatus: 200, wantSecond: 1},
		{name: "structured disabled upstream group", status: 403, body: `{"error":{"message":"API Key 所属分组已停用","type":"invalid_request_error","code":"group_disabled"}}`, retries: 2, wantStatus: 200, wantSecond: 1},
		{name: "plain removed model", status: 404, body: "Model gpt-6-astra is not supported", retries: 2, wantStatus: 200, wantSecond: 1},
		{name: "plain disabled upstream group", status: 403, body: "API Key 所属分组已停用", retries: 2, wantStatus: 200, wantSecond: 1},
		{name: "gateway timeout", status: 504, body: "upstream timed out", retries: 2, wantStatus: 200, wantSecond: 1},
		{name: "cloudflare timeout", status: 524, body: "a timeout occurred", retries: 2, wantStatus: 200, wantSecond: 1},
		{name: "first body byte timeout", status: 200, retries: 2, firstByte: true, wantStatus: 200, wantSecond: 1},
		{name: "exhaustion retains upstream error", status: 403, body: `{"error":{"message":"API Key 所属分组已停用","type":"invalid_request_error"}}`, retries: 4, secondFail: true, wantStatus: 404, wantSecond: 1},
		{name: "saved zero budget", status: 404, body: `{"error":{"message":"model removed","type":"invalid_request_error"}}`, wantStatus: 404, wantReason: "attempt_budget_exhausted"},
		{name: "pinned channel", status: 403, body: `{"error":{"message":"group disabled","type":"invalid_request_error"}}`, retries: 2, pinned: true, wantStatus: 403, wantReason: "pinned_channel"},
		{name: "strict session", status: 404, body: `{"error":{"message":"model removed","type":"invalid_request_error"}}`, retries: 2, strict: true, wantStatus: 404, wantReason: "strict_session"},
		{name: "stream failed before any output", status: 200, streamBody: "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_A\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream crashed\"}}}\n\n", retries: 2, wantStatus: 200, wantSecond: 1},
		{name: "stream truncated before any output", status: 200, streamBody: "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_A\",\"status\":\"in_progress\"}}\n\n", retries: 2, wantStatus: 200, wantSecond: 1},
		{name: "stream failure after output is not replayed", status: 200, streamBody: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial answer\"}\n\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_A\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream crashed\"}}}\n\n", retries: 2, wantStatus: 200, wantSecond: 0},
		{name: "stream failure retained with consume logging alone", consumeOnly: true, status: 200, streamBody: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial answer\"}\n\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_A\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream crashed\"}}}\n\n", retries: 2, wantStatus: 200, wantSecond: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.RetryTimes = tc.retries
			var initialUserQuota, initialTokenQuota int
			checkRefusal := strings.Contains(tc.streamBody, "response.failed")
			constant.ErrorLogEnabled = checkRefusal && !tc.consumeOnly
			reservedQuotas := make(chan int, 2)
			if tc.firstByte || tc.streamBody != "" {
				previousPrices := ratio_setting.ModelPrice2JSONString()
				previousUnits, previousTrust := common.QuotaPerUnit, quotaSettings.TrustQuotaUSD
				common.QuotaPerUnit, quotaSettings.TrustQuotaUSD, common.LogConsumeEnabled = 500000, 0, true
				t.Cleanup(func() {
					require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
					common.QuotaPerUnit, quotaSettings.TrustQuotaUSD, common.LogConsumeEnabled = previousUnits, previousTrust, false
				})
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"upstream-failover-test":0.000002}`))
				require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
				require.NoError(t, model.DB.Model(user).Update("setting", `{"billing_preference":"wallet_only"}`).Error)
				var err error
				initialUserQuota, err = model.GetUserQuota(user.Id, false)
				require.NoError(t, err)
				require.NoError(t, model.DB.Model(token).Select("remain_quota").Scan(&initialTokenQuota).Error)
			}
			*affinity = operation_setting.ChannelAffinitySetting{RetryAvoidFailedChannels: true}
			if tc.strict {
				*affinity = operation_setting.ChannelAffinitySetting{Enabled: true, RetryAvoidFailedChannels: true, DefaultTTLSeconds: 60,
					Rules: []operation_setting.ChannelAffinityRule{{Name: t.Name(), ModelRegex: []string{".*"}, SessionMode: "strict", KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}}}}}
			}
			var firstCalls, secondCalls atomic.Int32
			firstCanceled := make(chan struct{}, 5)
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				firstCalls.Add(1)
				if tc.firstByte || tc.streamBody != "" {
					quota, err := model.GetUserQuota(user.Id, false)
					assert.NoError(t, err)
					reservedQuotas <- quota
				}
				if tc.streamBody != "" {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.streamBody)
					w.(http.Flusher).Flush()
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				if tc.firstByte {
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					firstCanceled <- struct{}{}
					return
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(first.Close)
			second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				secondCalls.Add(1)
				if tc.firstByte || tc.streamBody != "" {
					quota, err := model.GetUserQuota(user.Id, false)
					assert.NoError(t, err)
					reservedQuotas <- quota
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.secondFail {
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"error":{"message":"last upstream model removed","type":"invalid_request_error","code":"model_not_found"}}`)
					return
				}
				if tc.streamBody != "" {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"answer from B\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"response-from-B\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\ndata: [DONE]\n\n")
					return
				}
				_, _ = io.WriteString(w, `{"id":"response-from-B","object":"response","status":"completed","model":"upstream-failover-test","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
			}))
			t.Cleanup(second.Close)
			channels := []model.Channel{
				{Name: "A", Type: constant.ChannelTypeOpenAI, Key: "test-only-A", BaseURL: &first.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "upstream-failover-test", Priority: common.GetPointer(int64(10)), AutoBan: common.GetPointer(0)},
				{Name: "B", Type: constant.ChannelTypeOpenAI, Key: "test-only-B", BaseURL: &second.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "upstream-failover-test", Priority: common.GetPointer(int64(5)), AutoBan: common.GetPointer(0)},
			}
			if tc.firstByte {
				channels[0].SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1), UpstreamFirstByteTimeoutSeconds: common.GetPointer(1)})
			}
			for i := range channels {
				require.NoError(t, channels[i].Insert())
				t.Cleanup(func() {
					require.NoError(t, model.DB.Where("channel_id = ?", channels[i].Id).Delete(&model.Ability{}).Error)
					require.NoError(t, model.DB.Delete(&channels[i]).Error)
				})
			}
			var events []service.PolicyEvent
			engine := gin.New()
			engine.POST("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) {
				if tc.pinned {
					service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: channels[0].Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
				}
			}, middleware.Distribute(), func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				defer service.ClearCurrentChannelAffinityCache(c)
				Relay(c, types.RelayFormatOpenAIResponses)
				events = service.RequestPolicy(c).Events()
			})
			requestBody := `{"model":"upstream-failover-test","input":"hello"}`
			if tc.streamBody != "" {
				requestBody = `{"model":"upstream-failover-test","input":"hello","stream":true}`
			}
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(requestBody))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			request.Header.Set("X-Session", t.Name())
			if tc.firstByte {
				ctx, cancel := context.WithTimeout(request.Context(), 5*time.Second)
				defer cancel()
				request = request.WithContext(ctx)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			assert.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
			assert.Equal(t, int32(1), firstCalls.Load(), "a failed channel is not retried after eligible channels are exhausted")
			assert.Equal(t, tc.wantSecond, secondCalls.Load())
			if checkRefusal {
				var samples []model.RequestErrorMonitorOccurrence
				require.NoError(t, model.DB.Where("channel_id = ?", channels[0].Id).Find(&samples).Error)
				var errors []model.Log
				require.NoError(t, model.LOG_DB.Where("channel_id = ? AND type = ?", channels[0].Id, model.LogTypeError).Find(&errors).Error)
				var refusal model.Log
				if tc.consumeOnly {
					assert.Empty(t, samples)
					assert.Empty(t, errors)
					require.NoError(t, model.LOG_DB.Where("channel_id = ? AND type = ?", channels[0].Id, model.LogTypeConsume).First(&refusal).Error)
				} else {
					assert.Len(t, samples, 1)
					require.Len(t, errors, 1)
					refusal = errors[0]
				}
				var other struct {
					Admin struct {
						Upstream upstreamErrorDetail `json:"upstream_error"`
					} `json:"admin_info"`
				}
				require.NoError(t, common.UnmarshalJsonStr(refusal.Other, &other))
				assert.Equal(t, http.StatusOK, other.Admin.Upstream.Status)
				assert.Equal(t, "server_error", other.Admin.Upstream.Code)
				assert.Equal(t, "upstream crashed", other.Admin.Upstream.Message)
				assert.Contains(t, other.Admin.Upstream.Body, "response.failed")
				assert.NotContains(t, recorder.Body.String(), "upstream crashed")
			}
			if tc.wantStatus == http.StatusOK && tc.wantSecond > 0 {
				assert.Contains(t, recorder.Body.String(), "response-from-B")
			}
			if tc.streamBody != "" && tc.wantSecond == 0 {
				assert.Contains(t, recorder.Body.String(), "partial answer", "output already delivered to the client is never replayed")
				assert.NotContains(t, recorder.Body.String(), "answer from B")
			}
			if tc.firstByte {
				select {
				case <-firstCanceled:
				case <-time.After(3 * time.Second):
					t.Fatal("timed-out A was not canceled before the successful B response")
				}
				lease, capacityErr := service.AcquireAllocationChannelCapacity(context.Background(), channelCapacityAllocationForTest(t, channels[0].Id, 0))
				require.Nil(t, capacityErr, "the failed attempt must release its channel slot")
				lease.Release()
				assert.True(t, slices.ContainsFunc(events, func(event service.PolicyEvent) bool { return event.Decision.Reason == "upstream_first_byte_timeout" }))
			}
			if tc.firstByte || tc.streamBody != "" {
				attempts := int(tc.wantSecond) + 1
				require.Len(t, reservedQuotas, attempts)
				for range attempts {
					assert.Equal(t, initialUserQuota-1, <-reservedQuotas, "all attempts share the original one-unit reservation")
				}
				quota, err := model.GetUserQuota(user.Id, false)
				require.NoError(t, err)
				assert.Equal(t, initialUserQuota-1, quota)
				var tokenQuota int
				require.NoError(t, model.DB.Model(token).Select("remain_quota").Scan(&tokenQuota).Error)
				assert.Equal(t, initialTokenQuota-1, tokenQuota)
				var logs []model.Log
				require.NoError(t, model.LOG_DB.Where("token_id = ? AND channel_id IN ? AND type = ?", token.Id, []int{channels[0].Id, channels[1].Id}, model.LogTypeConsume).Find(&logs).Error)
				require.Len(t, logs, 1, "only the productive attempt settles, including a failed partial response")
				settledChannel := channels[0].Id
				if tc.wantSecond > 0 {
					settledChannel = channels[1].Id
				}
				assert.Equal(t, settledChannel, logs[0].ChannelId)
				assert.Equal(t, 1, logs[0].Quota)
			}
			if tc.secondFail {
				var envelope struct {
					Error types.OpenAIError `json:"error"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
				assert.Equal(t, "upstream_error", envelope.Error.Type)
				assert.Equal(t, "upstream_rejected", envelope.Error.Code)
				assert.Equal(t, "The upstream provider rejected the request.", envelope.Error.Message)
				assert.NotContains(t, recorder.Body.String(), "last upstream model removed")
				assert.NotContains(t, recorder.Body.String(), "model_not_found")
				assert.NotContains(t, recorder.Body.String(), "get_channel_failed")
			}
			if tc.wantReason != "" {
				assert.True(t, slices.ContainsFunc(events, func(event service.PolicyEvent) bool { return event.Decision.Reason == tc.wantReason }), "stop reason: %s", tc.wantReason)
			}
		})
	}
}

func TestChannelCapacityFixtureDrainsBeforePoolClose(t *testing.T) {
	for _, fixture := range []string{"responses", "task plugin"} {
		t.Run(fixture, func(t *testing.T) {
			// The inner test owns and closes the actual SQL pool. Its release
			// cleanup must precede the fixture's final drain and pool closure.
			t.Run("lease owner", func(t *testing.T) {
				if fixture == "responses" {
					setupResponsesWSRequestTest(t)
					require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{}))
				} else {
					setupTaskPluginBindChannelTest(t)
				}
				channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "fixture-drain-key", Status: common.ChannelStatusEnabled, Models: "fixture-drain", Group: "default"}
				channel.SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
				require.NoError(t, channel.Insert())
				t.Cleanup(func() { require.NoError(t, channel.Delete()) })
				lease, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), channelCapacityAllocationForTest(t, channel.Id, 0))
				require.Nil(t, apiErr)
				t.Cleanup(lease.Release)
			})
			// Do not repair the fixture before it closes: a missing pre-close
			// drain remains dirty here and returns sql: database is closed.
			require.NoError(t, service.FlushChannelCapacityDrains(context.Background()), "an idle fixture owner must not leave a drain targeting its closed pool")
		})
	}
}

func TestChannelCapacityFailover(t *testing.T) {
	t.Run("first admitted allocation keeps its middleware snapshot without a reload", func(t *testing.T) {
		setupResponsesWSRequestTest(t)
		require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{}))
		channel := model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "first-admission-key", Status: common.ChannelStatusEnabled, Models: "first-admission", Group: "default"}
		require.NoError(t, channel.Insert())
		t.Cleanup(func() { require.NoError(t, channel.Delete()) })
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, "first-admission"))
		selected, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
		require.True(t, ok)
		var channelReads atomic.Int32
		type admissionReadKey struct{}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), admissionReadKey{}, true))
		const callback = "test:first_capacity_admission_channel_reads"
		require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Context != nil && tx.Statement.Context.Value(admissionReadKey{}) != nil && tx.Statement.Schema != nil && tx.Statement.Schema.ModelType == reflect.TypeFor[model.Channel]() {
				channelReads.Add(1)
			}
		}))
		t.Cleanup(func() { require.NoError(t, model.DB.Callback().Query().Remove(callback)) })
		info := &relaycommon.RelayInfo{TokenGroup: "default", UsingGroup: "default", UserGroup: "default", OriginModelName: "first-admission"}
		retry := &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: info.OriginModelName, Retry: common.GetPointer(0)}
		got, lease, apiErr := getChannelWithCapacity(c, info, retry)
		require.Nil(t, apiErr)
		require.NotNil(t, lease)
		defer lease.Release()
		assert.Equal(t, channel.Id, got.Id)
		// SQLite fences the projection with a before/after row comparison instead
		// of a row lock, because the production DSN starts GORM transactions with
		// BEGIN IMMEDIATE. That pair is the only extra read; MySQL/PostgreSQL
		// still read the channel exactly once under repeatable-read MVCC.
		wantReads := int32(1)
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			wantReads = 2
		}
		assert.Equal(t, wantReads, channelReads.Load(), "only admission's authoritative policy read is needed")
		current, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
		assert.Equal(t, selected, current)
		for _, changed := range []string{"revision", "credential"} {
			t.Run(changed, func(t *testing.T) {
				stale := selected
				if changed == "revision" {
					stale.Revision++
				} else {
					stale.Key = "a-different-credential"
				}
				common.SetContextKey(c, constant.ContextKeyChannelAllocation, stale)
				snapshot, apiErr := channelCapacitySnapshot(c, got)
				require.NotNil(t, apiErr)
				assert.ErrorIs(t, apiErr, model.ErrChannelKeyEntryRevisionStale)
				assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
				assert.Nil(t, snapshot)
			})
		}
	})
	t.Run("preparation retry preserves selected middleware snapshot", func(t *testing.T) {
		setupResponsesWSRequestTest(t)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		c.Set("channel_id", 71099)
		c.Set("channel_type", constant.ChannelTypeOpenAI)
		c.Set("channel_name", "prepared-channel")
		common.SetContextKey(c, constant.ContextKeyChannelSetting, kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
		state := service.RequestPolicy(c)
		state.BeginAttempt(&model.Channel{Id: 71099}, "default")
		// A preparation error can precede InitChannelMeta. No channel table
		// is needed to reuse the middleware's already selected snapshot.
		info := &relaycommon.RelayInfo{TokenGroup: "default", UsingGroup: "default", UserGroup: "default", OriginModelName: "preparation-retry"}
		retry := &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: info.OriginModelName, Retry: common.GetPointer(1)}
		channel, lease, apiErr := getChannelWithCapacity(c, info, retry)
		require.Nil(t, apiErr)
		require.NotNil(t, lease)
		defer lease.Release()
		require.NotNil(t, channel)
		assert.Equal(t, 71099, channel.Id)
		assert.Equal(t, "prepared-channel", channel.Name)
		assert.Nil(t, info.ChannelMeta)
		assert.Equal(t, 1, retry.GetRetry())
		assert.Equal(t, 2, state.Attempts)
	})
	for _, cached := range []bool{false, true} {
		for _, tc := range []struct {
			name        string
			unavailable bool
			allLimited  bool
			pinned      bool
			strict      bool
			goalDenied  bool
			budget      bool
			failed      bool
			avoidFailed bool
			independent *int
			waitExpired bool
			keepBusy    bool
			wantError   bool
		}{
			{name: "saturated selects eligible alternate at zero retry budget"},
			{name: "saturated shared pool selects independent sibling", independent: common.GetPointer(1)},
			{name: "saturated shared pool selects unlimited sibling", independent: common.GetPointer(0)},
			{name: "coordinator unavailable selects unlimited alternate", unavailable: true},
			{name: "all limited retain coordination error", unavailable: true, allLimited: true, wantError: true},
			{name: "pin cannot escape coordination failure", unavailable: true, pinned: true, wantError: true},
			{name: "strict session cannot escape coordination failure", unavailable: true, strict: true, wantError: true},
			{name: "goal filter still excludes alternate", unavailable: true, goalDenied: true, wantError: true},
			{name: "budget rejection still excludes alternate", unavailable: true, budget: true, wantError: true},
			{name: "ordinary failed-channel avoidance still applies", unavailable: true, failed: true, avoidFailed: true, wantError: true},
			{name: "capacity exclusion is independent of failed-channel switch", unavailable: true, failed: true},
			{name: "expired queue rechecks released capacity once", waitExpired: true},
			{name: "expired queue retains original error if still busy", waitExpired: true, keepBusy: true, wantError: true},
			{name: "expired pinned queue does not reselect", waitExpired: true, pinned: true, wantError: true},
		} {
			t.Run(fmt.Sprintf("cache=%t/%s", cached, tc.name), func(t *testing.T) {
				user, _ := setupResponsesWSRequestTest(t)
				require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}))
				previousRetries := common.RetryTimes
				affinity := operation_setting.GetChannelAffinitySetting()
				previousAffinity := *affinity
				common.RetryTimes = 0
				*affinity = operation_setting.ChannelAffinitySetting{RetryAvoidFailedChannels: tc.avoidFailed}
				t.Cleanup(func() {
					common.RetryTimes, *affinity = previousRetries, previousAffinity
					if common.MemoryCacheEnabled {
						model.InitChannelCache()
					}
				})
				const modelName = "capacity-admission-failover"
				channels := []model.Channel{
					{Name: "limited-A", Type: constant.ChannelTypeOpenAI, Key: "capacity-test-A", Status: common.ChannelStatusEnabled, Group: "default", Models: modelName, Priority: common.GetPointer(int64(10)), AutoBan: common.GetPointer(1)},
					{Name: "alternate-B", Type: constant.ChannelTypeOpenAI, Key: "capacity-test-B", Status: common.ChannelStatusEnabled, Group: "default", Models: modelName, Priority: common.GetPointer(int64(5)), AutoBan: common.GetPointer(1)},
				}
				channels[0].SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
				if tc.allLimited || tc.waitExpired {
					channels[1].SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
				} else if tc.goalDenied {
					channels[1].SetSetting(kitdto.ChannelSettings{DenyGoal: true})
				}
				for i := range channels {
					if i == 0 && tc.independent != nil {
						channels[i].Key += "\ncapacity-independent-key"
						channels[i].ChannelInfo = model.ChannelInfo{IsMultiKey: true}
					}
					require.NoError(t, channels[i].Insert())
					if i == 0 && tc.independent != nil {
						updated, err := model.MutateChannelKeyEntries(t.Context(), channels[i].Id, channels[i].ChannelInfo.KeyEntryRevision,
							func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
								require.Len(t, entries, 2)
								entries[1].MaxConcurrentRequests = tc.independent
								entries[1].ConfigRevision++
								return entries, nil, nil
							})
						require.NoError(t, err)
						channels[i] = *updated
					}
					t.Cleanup(func() {
						require.NoError(t, model.DB.Where("channel_id = ?", channels[i].Id).Delete(&model.ChannelKeyEntry{}).Error)
						require.NoError(t, model.DB.Where("channel_id = ?", channels[i].Id).Delete(&model.Ability{}).Error)
						require.NoError(t, model.DB.Delete(&channels[i]).Error)
					})
				}
				var held *service.ChannelCapacityLease
				if !tc.unavailable {
					var apiErr *types.NewAPIError
					held, apiErr = service.AcquireAllocationChannelCapacity(t.Context(), channelCapacityAllocationForTest(t, channels[0].Id, 0))
					require.Nil(t, apiErr)
					t.Cleanup(held.Release)
				}
				var expiredWaiter *service.ChannelWaiter
				if tc.waitExpired {
					other, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), channelCapacityAllocationForTest(t, channels[1].Id, 0))
					require.Nil(t, apiErr)
					t.Cleanup(other.Release)
					t.Setenv("CHANNEL_WAIT_TIMEOUT_SECONDS", "1")
					expiredWaiter = service.NewChannelWaiter(t.Context(), user.Id)
					t.Cleanup(expiredWaiter.Close)
					// Let the real request-scoped queue expire, without sleeps or
					// resetting its deadline. A slot released after that expiry can
					// only be used by the final normal admission recheck.
					_, waitErr := expiredWaiter.Wait(t.Context(), []service.ChannelWaitCandidate{{ChannelID: channels[0].Id, Settings: channels[0].GetSetting(), Allocation: channelCapacityAllocationForTest(t, channels[0].Id, 0)}})
					require.NotNil(t, waitErr)
					require.Equal(t, types.ErrorCodeChannelCapacityWaitTimeout, waitErr.GetErrorCode())
					if !tc.keepBusy {
						held.Release()
					}
				}
				common.MemoryCacheEnabled = cached
				model.InitChannelCache()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				c.Set("id", user.Id)
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				var initiallyExcluded []int64
				if tc.independent != nil {
					initiallyExcluded = []int64{channels[0].KeyEntryIDs[1]}
				}
				require.Nil(t, middleware.SetupContextForSelectedChannelExcluding(c, &channels[0], modelName, initiallyExcluded))
				state := service.RequestPolicy(c)
				if tc.waitExpired {
					state.BeginAttempt(&channels[0], "default")
					state.SaturatedChannelIDs = []int{channels[0].Id, channels[1].Id}
					state.CapacityRejectedChannelIDs = []int{channels[0].Id, channels[1].Id}
					rememberChannelWaitCandidate(c, channels[0].Id, "default")
					c.Set(channelWaiterContextKey, expiredWaiter)
				}
				if tc.pinned {
					service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: channels[0].Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
				}
				if tc.strict {
					state.SessionMode = "strict"
				}
				if tc.goalDenied {
					service.GetChannelConstraints(c).AddFilter(dto.ChannelFilter{Kind: dto.FilterGoalTurn})
				}
				if tc.budget {
					state.BudgetRejectedChannelIDs = []int{channels[1].Id}
				}
				if tc.failed {
					state.FailedChannelIDs = []int{channels[1].Id}
				}
				if tc.unavailable {
					// Inject loss only at admission, after the normal fixture and
					// key selection have completed. No local fallback is allowed.
					common.RedisEnabled, common.RDB = true, nil
					defer func() { common.RedisEnabled = false }()
				}
				info := &relaycommon.RelayInfo{TokenGroup: "default", UsingGroup: "default", UserGroup: "default", OriginModelName: modelName}
				retry := &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: modelName, Retry: common.GetPointer(0)}
				selected, lease, apiErr := getChannelWithCapacity(c, info, retry)
				if lease != nil {
					defer lease.Release()
				}
				if tc.wantError {
					require.NotNil(t, apiErr)
					wantCode := types.ErrorCodeChannelCapacityUnavailable
					if tc.waitExpired {
						wantCode = types.ErrorCodeChannelCapacityWaitTimeout
					}
					assert.Equal(t, wantCode, apiErr.GetErrorCode(), "exhaustion must retain the admission failure, not get_channel_failed")
					assert.Nil(t, selected)
					assert.Nil(t, lease)
				} else {
					require.Nil(t, apiErr)
					require.NotNil(t, selected)
					require.NotNil(t, lease)
					wantChannelID := channels[1].Id
					if tc.waitExpired {
						wantChannelID = channels[0].Id
					}
					if tc.independent != nil {
						wantChannelID = channels[0].Id
						selectedAllocation, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
						require.True(t, ok)
						assert.Equal(t, channels[0].KeyEntryIDs[1], selectedAllocation.EntryID)
						assert.Equal(t, tc.independent, selectedAllocation.MaxConcurrentRequests)
						assert.NotContains(t, state.ChannelSelectionExclusions(), channels[0].Id)
					} else {
						assert.Contains(t, state.ChannelSelectionExclusions(), channels[0].Id, "rejected A stays excluded with ordinary failed-channel avoidance off")
					}
					assert.Equal(t, wantChannelID, selected.Id)
					assert.Equal(t, wantChannelID, c.GetInt("channel_id"))
				}
				assert.Zero(t, retry.GetRetry())
				if tc.failed {
					assert.Equal(t, []int{channels[1].Id}, state.FailedChannelIDs)
				} else {
					assert.Empty(t, state.FailedChannelIDs, "local refusals never count as upstream failure")
				}
				for _, channel := range channels {
					stored, err := model.GetChannelById(channel.Id, true)
					require.NoError(t, err)
					assert.Equal(t, common.ChannelStatusEnabled, stored.Status, "admission failures cannot auto-disable healthy channels")
				}
			})
		}
	}
}

func TestRequestPolicyParsedUpstreamErrorStopBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*gin.Context, *types.NewAPIError)
		want  string
	}{
		{name: "caller canceled", setup: func(c *gin.Context, _ *types.NewAPIError) {
			ctx, cancel := context.WithCancel(c.Request.Context())
			cancel()
			c.Request = c.Request.WithContext(ctx)
		}, want: "client_cancelled"},
		{name: "response started", setup: func(c *gin.Context, _ *types.NewAPIError) {
			_, err := c.Writer.WriteString("data: started\n\n")
			require.NoError(t, err)
		}, want: "response_started"},
		{name: "local forbidden is not an upstream failure", setup: func(_ *gin.Context, apiErr *types.NewAPIError) {
			*apiErr = *types.NewErrorWithStatusCode(errors.New("local group disabled"), types.ErrorCodeInvalidRequest, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}, want: "non_retryable_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newPinRetryContext()
			apiErr := service.RelayErrorHandler(c.Request.Context(), &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"API Key 所属分组已停用","type":"invalid_request_error"}}`))}, false)
			require.NotNil(t, apiErr)
			tc.setup(c, apiErr)
			decision := service.DecideRelayRetry(c, apiErr, 2)
			assert.Equal(t, "stop", decision.Action)
			assert.Equal(t, tc.want, decision.Reason)
			if tc.want == "non_retryable_error" {
				assert.False(t, service.IsChannelFailure(apiErr))
			}
		})
	}
}

func channelRoutingTestDB(t *testing.T, kind, dsn string) *gorm.DB {
	t.Helper()
	db, _ := newAuditTestDatabase(t, kind, dsn)
	connection, err := db.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousRedis, previousMemory := common.IsMasterNode, common.RedisEnabled, common.MemoryCacheEnabled
	previousGroups := ratio_setting.GroupRatio2JSONString()
	t.Setenv("LOG_SQL_DSN", "")
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseType(kind))
	common.IsMasterNode, common.RedisEnabled = false, false
	// Initialize dialect quoting without opening a second SQLite connection.
	require.NoError(t, model.InitLogDB())
	common.IsMasterNode = previousMaster
	t.Cleanup(func() {
		assert.NoError(t, service.FlushChannelCapacityDrains(context.Background()))
		require.NoError(t, connection.Close())
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		model.DB = previousDB
		common.SetMainDatabaseType(previousMain)
		common.IsMasterNode = false
		require.NoError(t, model.InitLogDB())
		model.LOG_DB = previousLogDB
		common.SetLogDatabaseType(previousLog)
		common.IsMasterNode, common.RedisEnabled, common.MemoryCacheEnabled = previousMaster, previousRedis, previousMemory
		if previousDB != nil && previousMemory {
			model.InitChannelCache()
		}
	})
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.Channel{}, &model.Ability{}))
	return db
}

func TestShouldRetryHonorsPinRetryMode(t *testing.T) {
	openaiErr := types.NewOpenAIError(errors.New("upstream"), types.ErrorCodeBadResponseStatusCode, http.StatusInternalServerError)

	c := newPinRetryContext()
	assert.True(t, service.ShouldRetryRelayError(c, openaiErr, 1))

	origin := newPinRetryContext()
	service.GetChannelConstraints(origin).AddPin(dto.ChannelPin{
		ChannelId: 2,
		Source:    dto.PinSourceOriginTask,
		Rank:      dto.PinRankOriginTask,
		RetryMode: dto.PinRetrySameChannel,
	})
	assert.True(t, service.ShouldRetryRelayError(origin, openaiErr, 1), "origin pin retries on the same channel")

	token := newPinRetryContext()
	service.GetChannelConstraints(token).AddPin(dto.ChannelPin{
		ChannelId: 1,
		Source:    dto.PinSourceToken,
		Rank:      dto.PinRankToken,
		RetryMode: dto.PinRetrySingleAttempt,
	})
	assert.Equal(t, service.PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}, service.DecideRelayRetry(token, openaiErr, 1), "token pin suppresses retry")
}

func TestShouldRetryTaskRelayHonorsPinRetryMode(t *testing.T) {
	taskErr := &dto.TaskError{StatusCode: http.StatusInternalServerError}

	c := newPinRetryContext()
	assert.Equal(t, "retry", decideTaskRetry(c, taskErr, 1).Action)

	origin := newPinRetryContext()
	service.GetChannelConstraints(origin).AddPin(dto.ChannelPin{
		ChannelId: 2,
		Source:    dto.PinSourceOriginTask,
		Rank:      dto.PinRankOriginTask,
		RetryMode: dto.PinRetrySameChannel,
	})
	assert.Equal(t, "retry", decideTaskRetry(origin, taskErr, 1).Action)

	token := newPinRetryContext()
	service.GetChannelConstraints(token).AddPin(dto.ChannelPin{
		ChannelId: 1,
		Source:    dto.PinSourceToken,
		Rank:      dto.PinRankToken,
		RetryMode: dto.PinRetrySingleAttempt,
	})
	assert.Equal(t, service.PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}, decideTaskRetry(token, taskErr, 1))
}

func TestSameChannelPinsMergeToStricterRetryMode(t *testing.T) {
	c := newPinRetryContext()
	constraints := service.GetChannelConstraints(c)
	constraints.AddPin(dto.ChannelPin{
		ChannelId: 7,
		Source:    dto.PinSourceOriginTask,
		Rank:      dto.PinRankOriginTask,
		RetryMode: dto.PinRetrySameChannel,
	})
	constraints.AddPin(dto.ChannelPin{
		ChannelId: 7,
		Source:    dto.PinSourceToken,
		Rank:      dto.PinRankToken,
		RetryMode: dto.PinRetrySingleAttempt,
	})
	pin, found, overridden := constraints.ResolvedPin()
	require.True(t, found)
	assert.Equal(t, 7, pin.ChannelId)
	assert.Equal(t, dto.PinRetrySingleAttempt, pin.RetryMode)
	assert.Empty(t, overridden)
	assert.False(t, service.ShouldRetryRelayError(c, types.NewOpenAIError(errors.New("upstream"), types.ErrorCodeBadResponseStatusCode, http.StatusInternalServerError), 1))
}

func newPinRetryContext() *gin.Context {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

func TestRequestPolicyConfigReturnsSettingsWithoutMigration(t *testing.T) {
	require.NoError(t, i18n.Init())
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/option/request_policy", nil)
	GetRequestPolicy(ctx)
	assert.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	assert.Contains(t, response.Data, "options")
	assert.Contains(t, response.Data, "upstream_error_messages")
	assert.NotContains(t, response.Data, "migration")
	assert.NotContains(t, response.Data, "differences")
}

func TestChannelAffinityRetryPriorities(t *testing.T) {
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := ""
			if dialect.env != "" {
				dsn = os.Getenv(dialect.env)
				if dsn == "" {
					t.Skipf("%s not configured", dialect.env)
				}
			}
			db := channelRoutingTestDB(t, dialect.kind, dsn)
			previousRetryTimes := common.RetryTimes
			previousGroups := setting.UserUsableGroups2JSONString()
			previousMaxGroups := setting.GetMaxTokenAutoGroups()
			affinity := operation_setting.GetChannelAffinitySetting()
			previousAffinity := *affinity
			t.Cleanup(func() {
				common.RetryTimes = previousRetryTimes
				*affinity = previousAffinity
				require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
				require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprint(previousMaxGroups)))
			})
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP","empty":"Empty"}`))
			require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"empty":1}`))
			const modelName = "affinity-retry-test"
			for _, spec := range []struct {
				id       int
				priority int64
				group    string
			}{{24, 4, "default"}, {27, 3, "default"}, {30, 2, "default"}, {34, 4, "vip"}, {37, 3, "vip"}} {
				channel := model.Channel{
					Id: spec.id, Name: fmt.Sprintf("channel-%d", spec.id), Type: constant.ChannelTypeOpenAI,
					Key: "test-only", Status: common.ChannelStatusEnabled, Models: modelName, Group: spec.group,
					Priority: common.GetPointer(spec.priority), Weight: common.GetPointer(uint(1)),
				}
				require.NoError(t, db.Create(&channel).Error)
				require.NoError(t, channel.AddAbilities(db))
			}
			for _, cached := range []bool{false, true} {
				common.MemoryCacheEnabled = cached
				model.InitChannelCache()
				for _, tc := range []struct {
					name, mode string
					binding    int
					retries    int
					autoGroups []string
					crossGroup bool
					want       []int
				}{
					{name: "ordinary routing", mode: "off", retries: 2, want: []int{24, 27, 30}},
					{name: "affinity miss", mode: "prefer", retries: 2, want: []int{24, 27, 30}},
					{name: "affinity hit", mode: "prefer", binding: 27, retries: 2, want: []int{27, 24, 27}},
					{name: "no retry budget", mode: "prefer", binding: 27, want: []int{27}},
					{name: "one retry", mode: "prefer", binding: 27, retries: 1, want: []int{27, 24}},
					{name: "strict session", mode: "strict", binding: 27, retries: 2, want: []int{27}},
					{name: "auto group", mode: "prefer", binding: 27, retries: 1, autoGroups: []string{"default", "vip"}, want: []int{27, 24}},
					{name: "cross group", mode: "prefer", binding: 27, retries: 1, autoGroups: []string{"default", "vip"}, crossGroup: true, want: []int{27, 24, 34, 37}},
					{name: "skip empty group", mode: "prefer", binding: 27, retries: 1, autoGroups: []string{"empty", "default"}, want: []int{27, 24, 27}},
				} {
					t.Run(fmt.Sprintf("cache=%t/%s", cached, tc.name), func(t *testing.T) {
						common.RetryTimes = tc.retries
						*affinity = operation_setting.ChannelAffinitySetting{
							Enabled: true, DefaultTTLSeconds: 60, MaxEntries: 100,
							Rules: []operation_setting.ChannelAffinityRule{{
								Name: t.Name(), ModelRegex: []string{"^" + modelName + "$"}, SessionMode: tc.mode,
								KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
							}},
						}
						ctx := newPinRetryContext()
						ctx.Request.Header.Set("X-Session", t.Name())
						group := "default"
						common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
						if tc.autoGroups != nil {
							group = "auto"
							common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, tc.autoGroups)
							common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, tc.crossGroup)
						}
						if tc.binding != 0 {
							_, found := service.GetPreferredChannelByAffinity(ctx, modelName, group)
							require.False(t, found)
							service.RecordChannelAffinity(ctx, tc.binding)
							t.Cleanup(func() { service.ClearCurrentChannelAffinityCache(ctx) })
						}
						// HTTP distribution and the relay loop use separate RetryParam values.
						channel, _, selectionErr := service.SelectChannelForRequest(ctx, modelName, &service.RetryParam{Ctx: ctx, TokenGroup: group, ModelName: modelName})
						require.Nil(t, selectionErr)
						require.NotNil(t, channel)
						retry := &service.RetryParam{Ctx: ctx, TokenGroup: group, ModelName: modelName}
						upstreamErr := types.NewOpenAIError(errors.New("upstream failure"), types.ErrorCodeBadResponseStatusCode, http.StatusInternalServerError)
						var attempts []int
						for ; retry.GetRetry() <= common.RetryTimes; retry.IncreaseRetry() {
							if len(attempts) > 0 {
								var err error
								channel, _, err = service.CacheGetRandomSatisfiedChannel(retry)
								require.NoError(t, err)
								if channel == nil {
									break
								}
							}
							service.AppendUsedChannel(ctx, channel.Id)
							attempts = append(attempts, channel.Id)
							require.LessOrEqual(t, len(attempts), len(tc.want), "retry budget must not increase")
							if service.DecideRelayRetry(ctx, upstreamErr, common.RetryTimes-retry.GetRetry()).Action != "retry" {
								break
							}
						}
						assert.Equal(t, tc.want, attempts)
					})
				}
			}
		})
	}
}

func TestRequestPolicyRoutingDatabaseMatrix(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := ""
			if dialect.env != "" {
				dsn = os.Getenv(dialect.env)
				if dsn == "" {
					t.Skipf("%s not configured", dialect.env)
				}
			}
			db := channelRoutingTestDB(t, dialect.kind, dsn)
			previousGroups := setting.UserUsableGroups2JSONString()
			previousRatios, err := common.Marshal(ratio_setting.GetGroupRatioCopy())
			require.NoError(t, err)
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
			t.Cleanup(func() {
				require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(string(previousRatios)))
			})
			// Channel 1 holds the session binding but is no longer usable.
			channels := []model.Channel{
				{Id: 1, Name: "A", Type: 1, Key: "test-only", Status: common.ChannelStatusAutoDisabled, Models: "policy-test", Group: "default", Priority: common.GetPointer(int64(10))},
				{Id: 2, Name: "B", Type: 1, Key: "test-only", Status: common.ChannelStatusEnabled, Models: "policy-test", Group: "default", Priority: common.GetPointer(int64(5))},
			}
			for i := range channels {
				require.NoError(t, db.Create(&channels[i]).Error)
				require.NoError(t, channels[i].AddAbilities(db))
			}
			affinity := operation_setting.GetChannelAffinitySetting()
			previousAffinity := *affinity
			t.Cleanup(func() { *affinity = previousAffinity })
			for _, cached := range []bool{false, true} {
				for _, keep := range []bool{false, true} {
					for _, tc := range []struct {
						globalMode, ruleMode string
						blocked              bool
					}{
						{"strict", "inherit", true},
						{"prefer", "strict", true},
						{"prefer", "inherit", false},
						{"strict", "prefer", false},
					} {
						t.Run(fmt.Sprintf("cache=%t/keep=%t/global=%s/rule=%s", cached, keep, tc.globalMode, tc.ruleMode), func(t *testing.T) {
							common.MemoryCacheEnabled = cached
							model.InitChannelCache()
							snapshot, err := model.BuildRequestPolicy(map[string]string{
								"channel_affinity_setting.enabled":                  "true",
								"channel_affinity_setting.session_mode":             tc.globalMode,
								"channel_affinity_setting.keep_on_channel_disabled": fmt.Sprint(keep),
								"channel_affinity_setting.rules":                    fmt.Sprintf(`[{"name":"session","model_regex":[".*"],"key_sources":[{"type":"request_header","key":"X-Session"}],"session_mode":%q}]`, tc.ruleMode),
							})
							require.NoError(t, err)
							*affinity = snapshot.Affinity
							seed := newPinRetryContext()
							seed.Request.Header.Set("X-Session", t.Name())
							_, found := service.GetPreferredChannelByAffinity(seed, "policy-test", "default")
							require.False(t, found)
							seed.Set("channel_id", 1)
							service.RecordChannelAffinity(seed, 1)
							t.Cleanup(func() { service.ClearCurrentChannelAffinityCache(seed) })
							bound, found := service.GetPreferredChannelByAffinity(seed, "policy-test", "default")
							require.True(t, found)
							require.Equal(t, 1, bound)

							request := newPinRetryContext()
							request.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"policy-test"}`))
							request.Request.Header.Set("Content-Type", "application/json")
							request.Request.Header.Set("X-Session", t.Name())
							common.SetContextKey(request, constant.ContextKeyUsingGroup, "default")
							middleware.Distribute()(request)
							events := service.RequestPolicy(request).Events()
							assert.True(t, slices.ContainsFunc(events, func(event service.PolicyEvent) bool { return event.Decision.Reason == "session_rule_matched" }), "decision events are recorded for every request")
							bound, found = service.GetPreferredChannelByAffinity(seed, "policy-test", "default")
							if tc.blocked {
								assert.Equal(t, http.StatusServiceUnavailable, request.Writer.Status())
								assert.True(t, request.IsAborted())
								assert.Equal(t, keep, found, "binding retention is independent of strict request handling")
								if found {
									assert.Equal(t, 1, bound)
								}
								return
							}
							assert.False(t, request.IsAborted())
							assert.Equal(t, 2, common.GetContextKeyInt(request, constant.ContextKeyChannelId), "prefer falls back to the next eligible channel")
							require.True(t, found)
							assert.Equal(t, 2, bound, "a successful fallback rebinds the session")
						})
					}
				}
			}
		})
	}
}

func TestAffinityFailoverDatabaseMatrix(t *testing.T) {
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := os.Getenv(dialect.env)
			if dialect.env != "" && dsn == "" {
				t.Skip(dialect.env + " not configured")
			}
			db := channelRoutingTestDB(t, dialect.kind, dsn)
			affinity := operation_setting.GetChannelAffinitySetting()
			saved := *affinity
			previousCache := common.MemoryCacheEnabled
			t.Cleanup(func() { *affinity = saved; common.MemoryCacheEnabled = previousCache })
			for _, spec := range []struct {
				id       int
				priority int64
			}{{81, 10}, {82, 10}, {83, 5}} {
				channel := model.Channel{Id: spec.id, Name: fmt.Sprint(spec.id), Type: constant.ChannelTypeOpenAI, Key: "test-only", Status: common.ChannelStatusEnabled, Models: "failover", Group: "default", Priority: common.GetPointer(spec.priority), Weight: common.GetPointer(uint(1)), Setting: common.GetPointer(`{"responses_websocket_enabled":true}`)}
				require.NoError(t, db.Create(&channel).Error)
				require.NoError(t, channel.AddAbilities(db))
			}
			for _, cached := range []bool{false, true} {
				for _, path := range []string{"http", "task", "websocket"} {
					t.Run(fmt.Sprintf("cached=%t/%s", cached, path), func(t *testing.T) {
						common.MemoryCacheEnabled = cached
						model.InitChannelCache()
						*affinity = operation_setting.ChannelAffinitySetting{Enabled: true, SwitchOnSuccess: true, FailureThreshold: 1, RetryAvoidFailedChannels: true, DefaultTTLSeconds: 60, Rules: []operation_setting.ChannelAffinityRule{{Name: t.Name(), ModelRegex: []string{".*"}, SessionMode: "strict", KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}}}}}
						seed := newPinRetryContext()
						seed.Request.Header.Set("X-Session", t.Name())
						service.GetPreferredChannelByAffinity(seed, "failover", "default")
						service.RecordChannelAffinity(seed, 81)
						t.Cleanup(func() { service.ClearCurrentChannelAffinityCache(seed) })
						ctx := newPinRetryContext()
						ctx.Request.Header.Set("X-Session", t.Name())
						if path == "websocket" {
							service.GetChannelConstraints(ctx).AddFilter(dto.ChannelFilter{Kind: dto.FilterResponsesWebSocket})
						}
						retry := &service.RetryParam{Ctx: ctx, TokenGroup: "default", ModelName: "failover"}
						channel, _, selectErr := service.SelectChannelForRequest(ctx, "failover", retry)
						require.Nil(t, selectErr)
						require.Equal(t, 81, channel.Id)
						state := service.RequestPolicy(ctx)
						state.BeginAttempt(channel, "default")
						upstream := types.NewOpenAIError(errors.New("upstream"), types.ErrorCodeBadResponseStatusCode, 500)
						var decision service.PolicyDecision
						if path == "task" {
							decision = decideTaskRetry(ctx, &dto.TaskError{StatusCode: 500}, 2)
						} else {
							decision = service.DecideRelayRetry(ctx, upstream, 2)
						}
						require.Equal(t, "retry", decision.Action)
						retry.IncreaseRetry()
						channel, _, err := service.CacheGetRandomSatisfiedChannel(retry)
						require.NoError(t, err)
						require.NotNil(t, channel)
						assert.Equal(t, 82, channel.Id, "same-priority peer precedes lower priority and failed binding")
						state.BeginAttempt(channel, "default")
						ctx.Set("channel_id", 82)
						service.MarkRequestPolicySuccess(ctx, nil)
						service.RecordChannelAffinity(ctx, 81)
						next := newPinRetryContext()
						next.Request.Header.Set("X-Session", t.Name())
						bound, found := service.GetPreferredChannelByAffinity(next, "failover", "default")
						require.True(t, found)
						assert.Equal(t, 82, bound)
						assert.True(t, slices.ContainsFunc(state.Events(), func(e service.PolicyEvent) bool { return e.Decision.Reason == "session_failure_threshold" }))
						assert.True(t, slices.ContainsFunc(state.Events(), func(e service.PolicyEvent) bool { return e.Decision.Reason == "avoid_failed_channels" }))
						state.BeginAttempt(channel, "default")
						service.RecordChannelFailure(ctx)
						retry.IncreaseRetry()
						channel, _, err = service.CacheGetRandomSatisfiedChannel(retry)
						require.NoError(t, err)
						require.NotNil(t, channel)
						assert.Equal(t, 83, channel.Id, "all untried peers precede repeats")
						state.BeginAttempt(channel, "default")
						service.RecordChannelFailure(ctx)
						retry.IncreaseRetry()
						channel, _, err = service.CacheGetRandomSatisfiedChannel(retry)
						require.NoError(t, err)
						assert.Nil(t, channel, "avoidance stops after every eligible channel has failed")
					})
				}
			}
		})
	}
}

// TestGoalTurnPolicyRouting proves the channel goal policy on the real routing
// path: the constraint is derived from the request, applied by the ordinary
// selection (with the channel memory cache off and on), and every refused
// request is rejected locally without an upstream call. Only the recognized
// structured turn signal may exclude a channel, and a retry after an upstream
// failure must keep respecting that eligibility.
func TestGoalTurnPolicyRouting(t *testing.T) {
	require.NoError(t, i18n.Init())
	_, token := setupResponsesWSRequestTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.UserSubscription{}))
	previousRetries, previousLogs, previousErrors := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled
	previousCount, previousBatch := constant.CountToken, common.BatchUpdateEnabled
	previousRatios, previousGroups := ratio_setting.ModelRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	previousRetryCodes := operation_setting.AutomaticRetryStatusCodesToString()
	affinity := operation_setting.GetChannelAffinitySetting()
	previousAffinity := *affinity
	previousCached := common.MemoryCacheEnabled
	common.LogConsumeEnabled, constant.ErrorLogEnabled, constant.CountToken, common.BatchUpdateEnabled = false, false, false, false
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"goal-policy-routing-test":0}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("401-407,500-599"))
	t.Cleanup(func() {
		common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = previousRetries, previousLogs, previousErrors
		constant.CountToken, common.BatchUpdateEnabled = previousCount, previousBatch
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(previousRetryCodes))
		*affinity = previousAffinity
		common.MemoryCacheEnabled = previousCached
		model.InitChannelCache()
	})
	service.InitHttpClient()

	const goalMetadata = `"{\"turn_trigger\":\"goal\"}"`
	goalBody := `{"model":"goal-policy-routing-test","input":"hello","client_metadata":{"x-codex-turn-metadata":` + goalMetadata + `}}`
	// Goal tools and prose appear in ordinary traffic, so they must not trigger
	// the policy on their own.
	ordinaryBody := `{"model":"goal-policy-routing-test","input":[{"type":"message","role":"user","content":"/goal ship it"}],"tools":[{"type":"function","name":"create_goal","parameters":{}}]}`

	cases := []struct {
		name         string
		body         string
		pinned       bool
		firstDenies  bool
		secondDenies bool
		secondFails  bool
		retries      int
		wantStatus   int
		wantACalls   int32
		wantBCalls   int32
	}{
		{name: "pinned channel that refuses goal turns is rejected locally", body: goalBody, pinned: true, firstDenies: true, wantStatus: http.StatusBadRequest},
		{name: "every candidate refusing goal turns is rejected locally", body: goalBody, firstDenies: true, secondDenies: true, wantStatus: http.StatusServiceUnavailable},
		{name: "a refusing candidate falls back to an eligible channel", body: goalBody, firstDenies: true, wantStatus: http.StatusOK, wantBCalls: 1},
		{name: "an ordinary turn still uses the channel that refuses goal turns", body: ordinaryBody, firstDenies: true, wantStatus: http.StatusOK, wantACalls: 1},
		// The eligible channel B is tried first and fails upstream; the retry may
		// only consider channels that still satisfy the goal filter, so the
		// channel A that refuses goal turns never receives the alternate attempt.
		{name: "a failed attempt is not retried on a channel that refuses goal turns", body: goalBody, firstDenies: true, secondFails: true, retries: 2, wantStatus: http.StatusInternalServerError, wantBCalls: 1},
	}

	for _, cached := range []bool{false, true} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("cache=%t/%s", cached, tc.name), func(t *testing.T) {
				common.MemoryCacheEnabled = cached
				common.RetryTimes = tc.retries
				// Retries must search an untried channel, which is where the goal
				// filter has to hold as well.
				*affinity = operation_setting.ChannelAffinitySetting{RetryAvoidFailedChannels: true}
				var firstCalls, secondCalls atomic.Int32
				first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					firstCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"id":"response-from-A","object":"response","status":"completed","model":"goal-policy-routing-test","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
				}))
				t.Cleanup(first.Close)
				second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					secondCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					if tc.secondFails {
						w.WriteHeader(http.StatusInternalServerError)
						_, _ = io.WriteString(w, `{"error":{"message":"upstream exploded","type":"server_error"}}`)
						return
					}
					_, _ = io.WriteString(w, `{"id":"response-from-B","object":"response","status":"completed","model":"goal-policy-routing-test","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
				}))
				t.Cleanup(second.Close)
				channels := []model.Channel{
					{Name: "A", Type: constant.ChannelTypeOpenAI, Key: "test-only-A", BaseURL: &first.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "goal-policy-routing-test", Priority: common.GetPointer(int64(10)), AutoBan: common.GetPointer(0)},
					{Name: "B", Type: constant.ChannelTypeOpenAI, Key: "test-only-B", BaseURL: &second.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "goal-policy-routing-test", Priority: common.GetPointer(int64(5)), AutoBan: common.GetPointer(0)},
				}
				if tc.firstDenies {
					channels[0].SetSetting(kitdto.ChannelSettings{DenyGoal: true})
				}
				if tc.secondDenies {
					channels[1].SetSetting(kitdto.ChannelSettings{DenyGoal: true})
				}
				for i := range channels {
					require.NoError(t, channels[i].Insert())
					t.Cleanup(func() {
						require.NoError(t, model.DB.Where("channel_id = ?", channels[i].Id).Delete(&model.Ability{}).Error)
						require.NoError(t, model.DB.Delete(&channels[i]).Error)
					})
				}
				model.InitChannelCache()

				engine := gin.New()
				engine.POST("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) {
					if tc.pinned {
						service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: channels[0].Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
					}
				}, middleware.Distribute(), func(c *gin.Context) {
					defer common.CleanupBodyStorage(c)
					defer service.ClearCurrentChannelAffinityCache(c)
					Relay(c, types.RelayFormatOpenAIResponses)
				})
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tc.body))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Authorization", "Bearer sk-"+token.Key)
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, request)

				assert.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
				assert.Equal(t, tc.wantACalls, firstCalls.Load(), "refused or ineligible attempts never reach the upstream")
				assert.Equal(t, tc.wantBCalls, secondCalls.Load())
				if tc.wantBCalls > 0 && !tc.secondFails {
					assert.Contains(t, recorder.Body.String(), "response-from-B")
				}
				if tc.wantACalls > 0 {
					assert.Contains(t, recorder.Body.String(), "response-from-A")
				}
			})
		}
	}
}

func TestUpstreamRefusalAdminDiagnostics(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	const refusal = `{"type":"error","error":{"type":"api_error","code":"provider_refusal","message":"private refusal"},"usage":{"prompt_tokens":11,"completion_tokens":3,"total_tokens":14}}`
	for _, tc := range []struct {
		name   string
		stream bool
	}{
		{"chat", true}, {"image", false}, {"image fallback", false}, {"image stream", true},
		{"claude", false}, {"claude stream", true}, {"claude responses stream", true}, {"interrupted HTTP", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
				IsStream: tc.stream, RelayFormat: types.RelayFormatOpenAI, DisablePing: true}
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(refusal))}
			if tc.stream {
				resp.Header.Set("Content-Type", "text/event-stream")
				resp.Body = io.NopCloser(strings.NewReader("data: " + refusal + "\n\ndata: [DONE]\n\n"))
			}
			ctx := service.WithUpstreamErrorCapture(c.Request.Context(), func(status int, headers http.Header, body []byte) {
				detail := upstreamErrorFromResponse(status, body, headers, &model.Channel{}, info)
				common.SetContextKey(c, constant.ContextKeyUpstreamErrorDetail, detail)
			})
			c.Request = c.Request.WithContext(ctx)
			var apiErr *types.NewAPIError
			switch tc.name {
			case "chat":
				usage, err := openai.OaiStreamHandler(c, info, resp)
				require.Nil(t, err)
				require.NotNil(t, usage)
				assert.Equal(t, 14, usage.TotalTokens)
			case "image":
				_, apiErr = openai.OpenaiImageHandler(c, info, resp)
			case "image fallback", "image stream":
				_, apiErr = openai.OpenaiImageStreamHandler(c, info, resp)
			case "claude":
				_, apiErr = claude.ClaudeHandler(c, resp, info)
			case "claude stream":
				_, apiErr = claude.ClaudeStreamHandler(c, resp, info)
			case "claude responses stream":
				info.RelayFormat = types.RelayFormatOpenAIResponses
				_, apiErr = claude.ClaudeResponsesStreamHandler(c, resp, info)
				// A refusal that arrives before any client-visible output is refunded:
				// the handler returns the error instead of writing response.failed and
				// billing the request (see relay_claude_test.go's before-output case).
				require.NotNil(t, apiErr)
				assert.NotContains(t, recorder.Body.String(), "response.failed")
			case "interrupted HTTP":
				resp.StatusCode = http.StatusBadGateway
				resp.Body = io.NopCloser(io.MultiReader(strings.NewReader(refusal), iotest.ErrReader(io.ErrUnexpectedEOF)))
				apiErr = service.RelayErrorHandler(ctx, resp, false)
			}
			if tc.name != "chat" && tc.name != "image stream" && tc.name != "claude responses stream" {
				require.NotNil(t, apiErr)
			}
			assert.NotContains(t, recorder.Body.String(), "private refusal")
			other := model.NewLogOther()
			service.AppendRelayLogAdminInfo(c, info, other)
			fields := other.Snapshot()
			admin := fields["admin_info"].(map[string]any)
			got, ok := admin["upstream_error"].(upstreamErrorDetail)
			require.True(t, ok)
			assert.Equal(t, resp.StatusCode, got.Status)
			assert.Equal(t, "provider_refusal", got.Code)
			assert.Equal(t, "private refusal", got.Message)
			assert.Contains(t, got.Body, "private refusal")
			assert.NotContains(t, fields, "upstream_error")
		})
	}
}

// TestModelKeyRouteUnlimitedHTTP pins the saved first Key across the ordinary,
// pinned, strict and explicit-zero pool modes, both with and without the memory
// cache. It verifies the credential actually sent upstream, the stable
// allocation ID, that a saved order never advances the polling cursor, and the
// ordinary failover from the saved A2 to the next planned channel C1.
func TestModelKeyRouteUnlimitedHTTP(t *testing.T) {
	for _, cached := range []bool{false, true} {
		for _, mode := range []string{"ordinary", "pin", "strict", "explicit-zero"} {
			t.Run(fmt.Sprintf("cache=%t/%s", cached, mode), func(t *testing.T) {
				fixture := newResponsesEncryptedResumeFixture(t, cached, 0, false)
				a := &fixture.channels[0]
				a.SetSetting(kitdto.ChannelSettings{})
				if mode == "explicit-zero" {
					a.SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
					require.NoError(t, fixture.db.Model(&model.ChannelKeyEntry{}).Where("id = ?", a.KeyEntryIDs[1]).Update("max_concurrent_requests", 0).Error)
				} else {
					a.ChannelInfo.MultiKeyMode = ""
				}
				require.NoError(t, fixture.db.Model(a).Updates(map[string]any{"setting": a.Setting, "channel_info": a.ChannelInfo}).Error)
				b := &fixture.channels[1]
				require.NoError(t, fixture.db.Model(b).Update("priority", int64(100)).Error)
				require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", b.Id).Update("priority", int64(100)).Error)
				if mode == "strict" {
					operation_setting.GetChannelAffinitySetting().Rules[0].SessionMode = "strict"
				}
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				first := channelCapacityAllocationForTest(t, a.Id, 1)
				if mode == "explicit-zero" {
					require.Equal(t, common.GetPointer(0), first.MaxConcurrentRequests)
				} else {
					require.Nil(t, first.MaxConcurrentRequests)
				}
				order, err := model.GetModelKeyRouteOrder("gpt-r46-resume", "default")
				require.NoError(t, err)
				second := fixture.channels[2].KeyEntryIDs[0]
				ids := []int64{first.EntryID, second, a.KeyEntryIDs[0], b.KeyEntryIDs[0]}
				saved, err := model.SaveModelKeyRouteOrder(order.Model, order.Group, order.Revision, ids)
				require.NoError(t, err)
				require.Equal(t, first.EntryID, saved.Items[0].EntryID)
				// The plan's first two entries sit on their own Priority tiers so
				// routing selects them deterministically: equal-Priority
				// default-weight Keys share one global weighted draw, so an
				// unpinned tie could otherwise reach a sibling entry.
				topPriority := int64(10)
				nextPriority := int64(5)
				order, err = model.GetModelKeyRouteOrder(order.Model, order.Group)
				require.NoError(t, err)
				order, err = model.SaveModelKeyRouteSettings(order.Model, order.Group, order.Revision, first.EntryID, &topPriority, nil)
				require.NoError(t, err)
				order, err = model.GetModelKeyRouteOrder(order.Model, order.Group)
				require.NoError(t, err)
				_, err = model.SaveModelKeyRouteSettings(order.Model, order.Group, order.Revision, second, &nextPriority, nil)
				require.NoError(t, err)
				var dispatchedID int64
				engine := gin.New()
				engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(c *gin.Context) {
					if mode == "pin" || mode == "explicit-zero" {
						service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: a.Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
					}
				}, middleware.Distribute(), func(c *gin.Context) {
					Relay(c, types.RelayFormatOpenAIResponses)
					dispatchedID = c.GetInt64("channel_key_entry_id")
				})
				body, err := common.Marshal(map[string]any{"model": order.Model, "input": "begin", "prompt_cache_key": fixture.session})
				require.NoError(t, err)
				failoverAttempts := 3
				if mode != "ordinary" {
					// A pinned or explicitly bound Key does not fail over: one
					// attempt reaches the constrained channel's first serving Key.
					failoverAttempts = 1
				}
				for attempt := range 4 {
					if attempt >= failoverAttempts {
						break
					}
					failover := attempt == 2
					if failover {
						fixture.failure = "ordinary"
						common.RetryTimes = 1
						require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("400,500-599"))
					}
					request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
					request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
					request.Header.Set("Content-Type", "application/json")
					response := httptest.NewRecorder()
					engine.ServeHTTP(response, request)
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
					if failover {
						require.Len(t, fixture.calls, 2)
						assert.Equal(t, "Bearer r46-A2", (<-fixture.calls).authorization)
						assert.Equal(t, "Bearer r46-C1", (<-fixture.calls).authorization)
						assert.Equal(t, second, dispatchedID)
						continue
					}
					require.Len(t, fixture.calls, 1)
					call := <-fixture.calls
					assert.Equal(t, 0, call.channel)
					switch mode {
					case "pin", "explicit-zero":
						// A pinned or explicitly bound Key keeps its channel but, like
						// ordinary routing, starts at the allocation the channel's saved
						// model route ranks first.
						assert.Equal(t, first.EntryID, dispatchedID)
						assert.Equal(t, "Bearer r46-A2", call.authorization)
					default:
						assert.Equal(t, first.EntryID, dispatchedID)
						assert.Equal(t, "Bearer r46-A2", call.authorization)
					}
				}
			})
		}
	}
}

// enableChannelBudgetLedger arms the budget ledger for a fixture and restores
// its activation marker and ledger rows on cleanup.
func enableChannelBudgetLedger(t *testing.T, fixture *responsesEncryptedResumeFixture) {
	t.Helper()
	require.NoError(t, model.MigrateChannelBudgets(fixture.db))
	// An activated ledger is remembered per database handle; drop this handle's
	// entry so the fixture can decide its own activation state.
	model.ResetChannelBudgetActivationForTest(fixture.db)
	var previousMarker model.Option
	markerErr := fixture.db.Where(map[string]any{"key": "internal.channel_budget.active_v1"}).Take(&previousMarker).Error
	markerExisted := markerErr == nil
	require.True(t, markerExisted || errors.Is(markerErr, gorm.ErrRecordNotFound), "read the fixture's prior budget activation state")
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.InitializeChannelBudgets())
	t.Cleanup(func() {
		var reservationIDs []int64
		require.NoError(t, fixture.db.Model(&model.ChannelBudgetReservation{}).Where("user_id = ?", fixture.user.Id).Pluck("id", &reservationIDs).Error)
		if len(reservationIDs) > 0 {
			require.NoError(t, fixture.db.Where("reservation_id IN ?", reservationIDs).Delete(&model.ChannelBudgetReservationItem{}).Error)
		}
		require.NoError(t, fixture.db.Where("user_id = ?", fixture.user.Id).Delete(&model.ChannelBudgetReservation{}).Error)
		for _, channel := range fixture.channels {
			require.NoError(t, fixture.db.Where("scope_type = ? AND scope_id = ?", model.BudgetScopeChannel, channel.Id).Delete(&model.ChannelBudgetOperation{}).Error)
			require.NoError(t, fixture.db.Where("channel_id = ?", channel.Id).Delete(&model.ChannelBudgetAccount{}).Error)
		}
		if markerExisted {
			require.NoError(t, fixture.db.Model(&model.Option{}).Where("key = ?", previousMarker.Key).Update("value", previousMarker.Value).Error)
		} else {
			require.NoError(t, fixture.db.Where(map[string]any{"key": "internal.channel_budget.active_v1"}).Delete(&model.Option{}).Error)
		}
	})
}

// budgetReplacementFixture builds a three-Key fixed channel A whose plan order
// is the supplied keys (2nd, 3rd, 1st) plus an ordinary sibling B at higher
// priority. Channel A keeps per-Key concurrency overrides; B is the fallback
// for unrestricted requests. The caller owns cleanup through t.
func budgetReplacementFixture(t *testing.T, planKeys []string) (*responsesEncryptedResumeFixture, *model.Channel, *model.Channel, []model.ChannelAllocation) {
	t.Helper()
	fixture := newResponsesEncryptedResumeFixture(t, false, 0, false)
	a := &model.Channel{Name: "budget-A", Type: constant.ChannelTypeOpenAI, Key: "r46-A2\nr46-A3\nr46-A1",
		BaseURL: fixture.channels[0].BaseURL, Models: "gpt-r46-resume", Group: "default", Status: common.ChannelStatusEnabled,
		Priority: common.GetPointer(int64(5)), AutoBan: common.GetPointer(0),
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeyMode: constant.MultiKeyModePolling}}
	a.SetSetting(kitdto.ChannelSettings{})
	require.NoError(t, a.Insert())
	t.Cleanup(func() { assert.NoError(t, fixture.db.Delete(&model.Channel{}, a.Id).Error) })
	// Insert migrates the three key lines into stable allocation rows.
	a, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), a.Id)
	require.NoError(t, err)
	require.Len(t, a.KeyEntryIDs, 3, "insert migrated each key line")
	require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[0].Id).Delete(&model.Ability{}).Error)
	require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", fixture.channels[0].Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[0].Id).Update("enabled", false).Error)
	b := &fixture.channels[1]
	require.NoError(t, fixture.db.Model(b).Update("priority", int64(100)).Error)
	require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", b.Id).Update("priority", int64(100)).Error)
	require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", fixture.channels[2].Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", fixture.channels[2].Id).Update("enabled", false).Error)
	enableChannelBudgetLedger(t, fixture)
	fixture.calls = make(chan responsesEncryptedResumeCall, 8)
	for index := range fixture.channels {
		i := index
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			fixture.calls <- responsesEncryptedResumeCall{channel: i, authorization: r.Header.Get("Authorization")}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"budget-ok","object":"response","status":"completed","model":"gpt-r46-resume","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
		}))
		t.Cleanup(upstream.Close)
		require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", fixture.channels[i].Id).Update("base_url", upstream.URL).Error)
	}
	upstreamA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		fixture.calls <- responsesEncryptedResumeCall{channel: 3, authorization: r.Header.Get("Authorization")}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"budget-A","object":"response","status":"completed","model":"gpt-r46-resume","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(upstreamA.Close)
	require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", a.Id).Update("base_url", upstreamA.URL).Error)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	snapshot, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), a.Id)
	require.NoError(t, err)
	a = snapshot
	order, err := model.GetModelKeyRouteOrder("gpt-r46-resume", "default")
	require.NoError(t, err)
	byKey := make(map[string]int64, len(snapshot.KeyEntryIDs))
	for position := range snapshot.KeyEntryIDs {
		alloc, ok := snapshot.ChannelAllocationByPosition(position)
		if ok {
			byKey[alloc.Key] = alloc.EntryID
		}
	}
	ids := make([]int64, 0, len(order.Items))
	for _, key := range planKeys {
		id, ok := byKey[key]
		require.True(t, ok, "planned key %q is selectable: keys=%v", key, snapshot.GetKeys())
		ids = append(ids, id)
	}
	for _, item := range order.Items {
		if !slices.Contains(ids, item.EntryID) {
			ids = append(ids, item.EntryID)
		}
	}
	_, err = model.SaveModelKeyRouteOrder(order.Model, order.Group, order.Revision, ids)
	require.NoError(t, err)
	order, err = model.GetModelKeyRouteOrder("gpt-r46-resume", "default")
	require.NoError(t, err)
	// Each planned Key sits on its own Priority tier so the budget refusal
	// walks to the next planned Key instead of entering the equal-Priority
	// weighted draw over the channel's remaining Keys.
	for i, id := range ids[:len(planKeys)] {
		order, err = model.GetModelKeyRouteOrder(order.Model, order.Group)
		require.NoError(t, err)
		priority := int64(len(planKeys)-i) * 10
		_, err = model.SaveModelKeyRouteSettings(order.Model, order.Group, order.Revision, id, &priority, nil)
		require.NoError(t, err)
	}
	planned := make([]model.ChannelAllocation, 0, len(planKeys))
	for _, id := range ids[:len(planKeys)] {
		for position := range snapshot.KeyEntryIDs {
			alloc, ok := snapshot.ChannelAllocationByPosition(position)
			if ok && alloc.EntryID == id {
				planned = append(planned, alloc)
			}
		}
	}
	require.Len(t, planned, len(planKeys))
	for i, key := range planKeys {
		require.Equal(t, key, planned[i].Key)
	}
	return fixture, a, b, planned
}

func sendBudgetRequest(t *testing.T, fixture *responsesEncryptedResumeFixture, pinChannelID int, body string) *httptest.ResponseRecorder {
	t.Helper()
	engine := gin.New()
	engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(c *gin.Context) {
		if pinChannelID > 0 {
			service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: pinChannelID, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
		}
	}, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

// TestBudgetReplacementAdmitsReplacementKeyOnFreshContext covers the two
// replacement pools:
//   - shared: A2 and A1 inherit the channel pool limit 1. A2's budget refusal
//     releases its slot before A1 is admitted, so the replacement is not
//     blocked by the old holder;
//   - independent: A3 holds its own pool and a foreign lease occupies it; the
//     budget refusal walks past the saturated replacement to A1.
//
// Both run pinned, with the budget refusal occurring at reservation time and
// the replacement's reservation running on the new lease context.
func TestBudgetReplacementAdmitsReplacementKeyOnFreshContext(t *testing.T) {
	for _, tc := range []struct {
		name    string
		plan    []string
		shared  bool
		wantKey string
	}{
		{name: "shared pool limit 1", plan: []string{"r46-A2", "r46-A1", "r46-A3"}, shared: true, wantKey: "r46-A3"},
		{name: "independent pool", plan: []string{"r46-A2", "r46-A3", "r46-A1"}, shared: false, wantKey: "r46-A1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, a, _, planned := budgetReplacementFixture(t, tc.plan)
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-r46-resume":0.000004}`))
			require.NoError(t, fixture.db.Model(&model.ChannelKeyEntry{}).Where("id = ?", planned[0].EntryID).Update("max_concurrent_requests", 1).Error)
			require.NoError(t, fixture.db.Model(&model.ChannelKeyEntry{}).Where("id = ?", planned[2].EntryID).Update("max_concurrent_requests", 1).Error)
			if tc.shared {
				a.SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
				require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", a.Id).Update("setting", a.Setting).Error)
			} else {
				require.NoError(t, fixture.db.Model(&model.ChannelKeyEntry{}).Where("id = ?", planned[1].EntryID).Update("max_concurrent_requests", 1).Error)
			}
			require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", a.Id).Update("priority", 100).Error)
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			var foreignLease *service.ChannelCapacityLease
			if !tc.shared {
				// The middle planned Key's independent pool is held by another
				// request while the failing request runs.
				var leaseErr *types.NewAPIError
				foreignLease, leaseErr = service.AcquireAllocationChannelCapacity(t.Context(), planned[1])
				require.Nil(t, leaseErr)
				require.NotNil(t, foreignLease)
				defer foreignLease.Release()
			}
			// A2 can reserve one unit but the request needs two.
			_, err := model.SetChannelBudgetLimit(t.Context(), model.BudgetScopeKey, planned[0].EntryID, 0, true, 1)
			require.NoError(t, err)
			response := sendBudgetRequest(t, fixture, a.Id, `{"model":"gpt-r46-resume","input":"begin"}`)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Len(t, fixture.calls, 1)
			call := <-fixture.calls
			assert.Equal(t, "Bearer "+tc.wantKey, call.authorization)
			// The accepted attempt is attributed to the replacement allocation.
			var reservations []model.ChannelBudgetReservation
			require.NoError(t, fixture.db.Where("user_id = ?", fixture.user.Id).Find(&reservations).Error)
			require.Len(t, reservations, 1)
			if tc.shared {
				assert.Nil(t, foreignLease, "the shared pool holds no foreign lease")
			} else {
				require.NotNil(t, foreignLease, "the independent pool case holds a foreign lease")
			}
		})
	}
}

// TestBudgetPinRefusalWithoutReplacementReturnsServiceUnavailable covers the
// pin path on a single-Key channel whose only Key has a zero budget while the
// channel itself still has balance: the request must fail with the budget
// refusal's own status, refund funding and never dereference a released lease.
func TestBudgetPinRefusalWithoutReplacementReturnsServiceUnavailable(t *testing.T) {
	fixture, a, _, planned := budgetReplacementFixture(t, []string{"r46-A2", "r46-A3", "r46-A1"})
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-r46-resume":0.000004}`))
	// Reduce A to a single Key whose budget holds zero of the estimated hold.
	require.NoError(t, fixture.db.Model(&model.ChannelKeyEntry{}).Where("channel_id = ? AND id <> ?", a.Id, planned[0].EntryID).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	_, err := model.SetChannelBudgetLimit(t.Context(), model.BudgetScopeKey, planned[0].EntryID, 0, true, 0)
	require.NoError(t, err)
	response := sendBudgetRequest(t, fixture, a.Id, `{"model":"gpt-r46-resume","input":"begin"}`)
	require.NotEqual(t, http.StatusOK, response.Code, response.Body.String())
	assert.Empty(t, fixture.calls, "a refused budget never reaches upstream")
	require.Eventually(t, func() bool {
		var user model.User
		require.NoError(t, fixture.db.First(&user, fixture.user.Id).Error)
		return user.Quota == 1000
	}, 3*time.Second, 10*time.Millisecond, "a refused attempt refunds the funding hold")
}

// TestModelKeyRouteUnlimitedFirstAttemptHTTP covers the first-attempt routing
// path (no failover, no retry budget) for an unlimited allocation: the
// selected Key's concurrency slot stays unlimited in every routing mode, so a
// successful request is admitted and dispatched exactly once and never
// inherits a channel-level limit.
func TestModelKeyRouteUnlimitedFirstAttemptHTTP(t *testing.T) {
	for _, cached := range []bool{false, true} {
		for _, mode := range []string{"ordinary", "pin", "strict", "explicit-zero"} {
			t.Run(fmt.Sprintf("cache=%t/%s", cached, mode), func(t *testing.T) {
				fixture := newResponsesEncryptedResumeFixture(t, cached, 0, false)
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-r46-resume":0.000004}`))
				a := &fixture.channels[0]
				a.SetSetting(kitdto.ChannelSettings{})
				if mode == "explicit-zero" {
					a.SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
					require.NoError(t, fixture.db.Model(&model.ChannelKeyEntry{}).Where("id = ?", a.KeyEntryIDs[1]).Update("max_concurrent_requests", 0).Error)
				} else {
					a.ChannelInfo.MultiKeyMode = ""
				}
				require.NoError(t, fixture.db.Model(a).Updates(map[string]any{"setting": a.Setting, "channel_info": a.ChannelInfo}).Error)
				b := &fixture.channels[1]
				require.NoError(t, fixture.db.Model(b).Update("priority", int64(100)).Error)
				require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", b.Id).Update("priority", int64(100)).Error)
				if mode == "strict" {
					operation_setting.GetChannelAffinitySetting().Rules[0].SessionMode = "strict"
				}
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				first := channelCapacityAllocationForTest(t, a.Id, 1)
				if mode == "explicit-zero" {
					require.Equal(t, common.GetPointer(0), first.MaxConcurrentRequests)
				} else {
					require.Nil(t, first.MaxConcurrentRequests)
				}
				order, err := model.GetModelKeyRouteOrder("gpt-r46-resume", "default")
				require.NoError(t, err)
				currentIDs := make([]int64, 0, len(order.Items))
				for _, item := range order.Items {
					currentIDs = append(currentIDs, item.EntryID)
				}
				for _, wanted := range []int64{first.EntryID, a.KeyEntryIDs[0], b.KeyEntryIDs[0]} {
					if !slices.Contains(currentIDs, wanted) {
						currentIDs = append(currentIDs, wanted)
					}
				}
				// Put the unlimited first Key ahead of every other candidate so
				// the ordinary path selects it ahead of the higher-priority B.
				ordered := make([]int64, 0, len(currentIDs)+1)
				ordered = append(ordered, first.EntryID)
				for _, id := range currentIDs {
					if id != first.EntryID {
						ordered = append(ordered, id)
					}
				}
				_, err = model.SaveModelKeyRouteOrder(order.Model, order.Group, order.Revision, ordered)
				require.NoError(t, err)
				// Lift the unlimited first Key above its siblings so the weighted
				// tier draw cannot pick another default-weight entry.
				order, err = model.GetModelKeyRouteOrder(order.Model, order.Group)
				require.NoError(t, err)
				topPriority := int64(10)
				_, err = model.SaveModelKeyRouteSettings(order.Model, order.Group, order.Revision, first.EntryID, &topPriority, nil)
				require.NoError(t, err)
				var dispatchedID int64
				engine := gin.New()
				engine.POST("/v1/responses", middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(c *gin.Context) {
					if mode == "pin" || mode == "explicit-zero" {
						service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: a.Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
					}
				}, middleware.Distribute(), func(c *gin.Context) {
					Relay(c, types.RelayFormatOpenAIResponses)
					dispatchedID = c.GetInt64("channel_key_entry_id")
				})
				body, err := common.Marshal(map[string]any{"model": order.Model, "input": "begin", "prompt_cache_key": fixture.session})
				require.NoError(t, err)
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
				request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
				request.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				engine.ServeHTTP(response, request)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Len(t, fixture.calls, 1)
				call := <-fixture.calls
				assert.Equal(t, 0, call.channel)
				switch mode {
				case "pin", "explicit-zero":
					// A pinned or explicitly bound Key keeps its channel but, like
					// ordinary routing, starts at the allocation the channel's saved
					// model route ranks first.
					assert.Equal(t, first.EntryID, dispatchedID)
					assert.Equal(t, "Bearer r46-A2", call.authorization)
				default:
					assert.Equal(t, "Bearer r46-A2", call.authorization)
					assert.Equal(t, first.EntryID, dispatchedID)
				}
			})
		}
	}
}

// TestAutoPinWaitUsesRoutedGroup covers the concrete group an auto token
// resolves to: a pinned request whose token asks for auto must park on the
// channel wait queue under the group the channel is enabled for (vip), not the
// literal auto token group, so the budget ledger records the vip group.
func TestAutoPinWaitUsesRoutedGroup(t *testing.T) {
	const modelName = "auto-pin-wait-test"
	require.NoError(t, i18n.Init())
	user, token := setupResponsesWSRequestTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{}, &model.QuotaData{}))
	previousGroups := setting.UserUsableGroups2JSONString()
	previousMaxGroups := setting.GetMaxTokenAutoGroups()
	previousRetries, previousLogs := common.RetryTimes, common.LogConsumeEnabled
	previousCount, previousBatch, previousTimeout := constant.CountToken, common.BatchUpdateEnabled, constant.StreamingTimeout
	t.Cleanup(func() {
		common.RetryTimes, common.LogConsumeEnabled = previousRetries, previousLogs
		constant.CountToken, common.BatchUpdateEnabled, constant.StreamingTimeout = previousCount, previousBatch, previousTimeout
		_ = setting.UpdateUserUsableGroupsByJSONString(previousGroups)
		_ = setting.UpdateMaxTokenAutoGroups(fmt.Sprint(previousMaxGroups))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP","auto":"Auto"}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(fmt.Sprintf(`{"%s":0.000002}`, modelName)))
	t.Setenv("CHANNEL_WAIT_TIMEOUT_SECONDS", "2")
	common.RetryTimes, common.LogConsumeEnabled = 0, false
	constant.CountToken, common.BatchUpdateEnabled, constant.StreamingTimeout = false, false, 30
	// The token asks for the auto group, so the concrete group is resolved by
	// the request's usable auto groups.
	require.NoError(t, db.Model(token).Updates(map[string]any{"group": "auto", "auto_groups": `["vip"]`}).Error)
	require.NoError(t, db.Model(user).Update("setting", `{"billing_preference":"wallet_only","quota_warning_enabled":false}`).Error)
	channel := model.Channel{Name: "auto-pin-wait", Type: constant.ChannelTypeOpenAI, Key: "test-only", Status: common.ChannelStatusEnabled,
		Models: modelName, Group: "vip", Priority: common.GetPointer(int64(1))}
	channel.SetSetting(kitdto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(db))
	var seenGroup string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"auto-pin","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(upstream.Close)
	require.NoError(t, db.Model(&channel).Update("base_url", upstream.URL).Error)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	held, leaseErr := service.AcquireAllocationChannelCapacity(t.Context(), channelCapacityAllocationForTest(t, channel.Id, 0))
	require.Nil(t, leaseErr)
	require.NotNil(t, held)
	defer held.Release()
	engine := gin.New()
	engine.POST("/v1/chat/completions", middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(c *gin.Context) {
		service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: channel.Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
	}, middleware.Distribute(), func(c *gin.Context) {
		seenGroup = service.ResolvedRoutedGroup(c)
		Relay(c, types.RelayFormatOpenAI)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, modelName)))
	request.Header.Set("Authorization", "Bearer sk-"+token.Key)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	go func() {
		require.Eventually(t, func() bool { return service.ChannelWaitPendingForTest(channel.Id) }, 2*time.Second, 10*time.Millisecond, "the pinned request parks on the channel wait queue")
		held.Release()
	}()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "vip", seenGroup, "the auto token resolves the pinned channel's concrete group")
}
