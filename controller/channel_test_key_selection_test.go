package controller

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// channelTestUpstream serves a chat completion for one bearer key and records
// every Authorization header it receives. A key marked as refused gets the
// provider's explicit "model not found" 404 envelope instead.
type channelTestUpstream struct {
	mu      sync.Mutex
	keys    []string
	refused map[string]bool
}

func newChannelTestServer(t *testing.T, keys ...string) (*channelTestUpstream, *httptest.Server) {
	t.Helper()
	upstream := &channelTestUpstream{refused: map[string]bool{}}
	for _, key := range keys {
		upstream.refused[key] = false
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		upstream.mu.Lock()
		upstream.keys = append(upstream.keys, key)
		refused := upstream.refused[key]
		upstream.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if refused {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"message":"model gpt-4.1 is not found for this key","type":"invalid_request_error","code":"model_not_found"}}`)
			return
		}
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(server.Close)
	return upstream, server
}

func (u *channelTestUpstream) seen() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.keys...)
}

func (u *channelTestUpstream) setRefused(key string, refused bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.refused[key] = refused
}

func insertChannelTestChannel(t *testing.T, key, models, mapping string, info model.ChannelInfo, baseURL string) *model.Channel {
	t.Helper()
	channel := &model.Channel{
		Name: "test-key-selection", Type: constant.ChannelTypeOpenAI, Key: key,
		Models: models, Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &baseURL,
		Setting:     lo.ToPtr(`{"supported_endpoints":["chat"]}`),
		ChannelInfo: info,
	}
	if mapping != "" {
		channel.ModelMapping = &mapping
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	// The allocation rows are the source of the key projection. A channel whose
	// multi-key scope or status was given on the snapshot is persisted to those
	// rows so the reload sees the same configuration the test describes.
	if info.IsMultiKey {
		loaded, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		revision := loaded.ChannelInfo.KeyEntryRevision
		_, err = model.UpdateChannelKeyAllocations(channel.Id, revision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
			for i := range entries {
				if status, ok := info.MultiKeyStatusList[entries[i].Position]; ok && status != common.ChannelStatusEnabled {
					entries[i].Status = status
					entries[i].DisabledReason = "test"
				}
				if scope, declares := info.MultiKeyModels[entries[i].Position]; declares {
					if info.MultiKeyScopeModes[entries[i].Position] == "allowlist" {
						entries[i].ScopeMode = "allowlist"
					}
					if len(scope) > 0 {
						entries[i].ScopeMode = "allowlist"
						if err := entries[i].SetKeyModels(scope); err != nil {
							return nil, nil, err
						}
					}
				}
				if entries[i].ModelMappingMode == "" && info.MultiKeyModelMappings[entries[i].Position] != "" {
					entries[i].ModelMapping = info.MultiKeyModelMappings[entries[i].Position]
					if mode := info.MultiKeyModelMappingModes[entries[i].Position]; mode != "" {
						entries[i].ModelMappingMode = mode
					}
				}
			}
			return entries, nil, nil
		})
		require.NoError(t, err)
	}
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	return loaded
}

func multiKeyInfo(size int, models map[int][]string, status map[int]int) model.ChannelInfo {
	return model.ChannelInfo{
		IsMultiKey: true, MultiKeySize: size, MultiKeyMode: constant.MultiKeyModePolling,
		MultiKeyModels: models, MultiKeyStatusList: status,
	}
}

// scopedMultiKeyInfo makes every key an explicit allowlist, so a key omitted
// from scopes serves nothing. The tests describe which key may serve the tested
// model, not a channel default that would let every key serve it.
func scopedMultiKeyInfo(size int, scopes map[int][]string, status map[int]int) model.ChannelInfo {
	models := make(map[int][]string, size)
	modes := make(map[int]string, size)
	for index := range size {
		models[index] = scopes[index]
		modes[index] = "allowlist"
	}
	return model.ChannelInfo{
		IsMultiKey: true, MultiKeySize: size, MultiKeyMode: constant.MultiKeyModePolling,
		MultiKeyModels: models, MultiKeyScopeModes: modes, MultiKeyStatusList: status,
	}
}

func markModelUnavailable(t *testing.T, channelID int, originModel, key, mapping, upstreamModel string) {
	t.Helper()
	stored, err := model.GetChannelById(channelID, true)
	require.NoError(t, err)
	if mapping == "" {
		mapping = stored.GetModelMapping()
	}
	written, err := model.RecordChannelModelUnavailability(channelID, originModel, key, mapping, upstreamModel, http.StatusNotFound, model.ChannelModelUnavailableEvidenceCode)
	require.NoError(t, err)
	require.True(t, written, "the upstream refusal must be recorded")
}

func resultSucceeded(result testResult) bool {
	return result.localErr == nil && result.newAPIError == nil
}

func loadTestChannel(t *testing.T, id int) *model.Channel {
	t.Helper()
	channel, err := model.GetChannelById(id, true)
	require.NoError(t, err)
	return channel
}

func modelUnavailableFor(channel *model.Channel, index int, modelName string) bool {
	upstream, ok := channel.RoutingUpstreamModelNameForKey(index, modelName)
	if !ok || upstream == "" {
		return false
	}
	if len(channel.ChannelInfo.ModelUnavailable) == 0 {
		return false
	}
	return channel.ModelUnavailableForServingKeys(modelName) || slices.ContainsFunc(channel.ChannelInfo.ModelUnavailable, func(entry model.ChannelModelUnavailability) bool {
		return entry.KeyFingerprint == model.ChannelKeyFingerprint(channel.GetKeys()[index]) && entry.UpstreamModel == upstream
	})
}

// Three keys, only key #2 is allowed to serve gpt-4.1. An automatic manual
// test must pick that key; the other two never reach the upstream.
func TestChannelManualTestSelectsTheKeyThatServesTheModel(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-second", "sk-third")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second\nsk-third", "gpt-5.1,gpt-4.1", "",
		multiKeyInfo(3, map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}, 2: {"gpt-5.1"}}, nil), server.URL)

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, 1, result.keyIndex, "the key scoped to the tested model is selected")
	assert.Equal(t, []string{"sk-second"}, upstream.seen())
}

// A key recorded as unable to serve the model stays testable: the manual test
// sends one real request. A success clears the record for that key and model
// only; a refusal keeps it and reports the provider's own error.
func TestChannelManualTestProbesRecordedCombinationAndClearsOnSuccess(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-second", "sk-third")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second\nsk-third", "gpt-4.1,gpt-5.1", "",
		scopedMultiKeyInfo(3, map[int][]string{1: {"gpt-4.1"}}, nil), server.URL)
	markModelUnavailable(t, channel.Id, "gpt-4.1", "sk-second", "", "gpt-4.1")
	channel = loadTestChannel(t, channel.Id)

	upstream.setRefused("sk-second", true)
	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	assert.Equal(t, []string{"sk-second"}, upstream.seen(), "the recorded combination is probed upstream")
	require.NotNil(t, result.newAPIError)
	assert.Contains(t, result.newAPIError.Error(), "is not found for this key")
	assert.Equal(t, 1, result.keyIndex)
	stored := loadTestChannel(t, channel.Id)
	assert.True(t, modelUnavailableFor(stored, 1, "gpt-4.1"), "a failed probe keeps the record")
	assert.Len(t, stored.ChannelInfo.ModelUnavailable, 1, "the failure re-records only the tested combination")

	upstream.setRefused("sk-second", false)
	result = runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, 1, result.keyIndex)
	stored = loadTestChannel(t, channel.Id)
	assert.False(t, modelUnavailableFor(stored, 1, "gpt-4.1"), "a successful test clears the record")
	assert.Empty(t, stored.ChannelInfo.ModelUnavailable)
}

// A binding exclusion at the polling cursor falls through to the next healthy
// key and neither advances the saved cursor nor writes the channel, because a
// manual test must not change real-request routing.
func TestChannelManualTestSkipsIneligiblePollingKeyWithoutAdvancingCursor(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-second")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1", "",
		scopedMultiKeyInfo(2, map[int][]string{0: {"gpt-4.1"}, 1: {"gpt-4.1"}}, nil), server.URL)
	require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("channel_id = ? AND position = ?", channel.Id, 0).Update("bound_user_id", userID+7).Error)
	channel = loadTestChannel(t, channel.Id)
	require.Equal(t, 0, channel.ChannelInfo.MultiKeyPollingIndex)
	before := loadTestChannel(t, channel.Id)

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, 1, result.keyIndex, "the first eligible key after the bound key is selected")
	assert.Equal(t, []string{"sk-second"}, upstream.seen())

	after := loadTestChannel(t, channel.Id)
	assert.Equal(t, before.ChannelInfo.MultiKeyPollingIndex, after.ChannelInfo.MultiKeyPollingIndex,
		"a manual test must not advance the real request polling cursor")
}

// An auto-disabled key that serves the tested model is selected when no
// healthy key does. A key an administrator disabled by hand is never chosen
// automatically: the reply names that key and the reason and sends nothing.
func TestChannelManualTestAutoDisabledKeyTestableManualDisabledNamed(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-second")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1", "",
		scopedMultiKeyInfo(2, map[int][]string{1: {"gpt-4.1"}}, map[int]int{1: common.ChannelStatusAutoDisabled}), server.URL)
	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, 1, result.keyIndex, "the auto-disabled key is selected")
	assert.Equal(t, []string{"sk-second"}, upstream.seen())
	stored := loadTestChannel(t, channel.Id)
	assert.Equal(t, common.ChannelStatusAutoDisabled, stored.ChannelInfo.MultiKeyStatusList[1],
		"the manual test does not re-enable a key by itself")

	// A failed probe of that auto-disabled key keeps both its status and the
	// reason recorded when it was disabled.
	upstream.setRefused("sk-second", true)
	failed := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.False(t, resultSucceeded(failed))
	assert.Equal(t, 1, failed.keyIndex)
	assert.Equal(t, []string{"sk-second", "sk-second"}, upstream.seen())
	stored = loadTestChannel(t, channel.Id)
	assert.Equal(t, common.ChannelStatusAutoDisabled, stored.ChannelInfo.MultiKeyStatusList[1],
		"a failed manual test keeps the key auto-disabled")
	assert.Equal(t, "test", stored.ChannelInfo.MultiKeyDisabledReason[1],
		"a failed manual test does not rewrite the disable reason")

	manual, manualServer := newChannelTestServer(t, "sk-first", "sk-second")
	manualChannel := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1", "",
		scopedMultiKeyInfo(2, map[int][]string{1: {"gpt-4.1"}}, map[int]int{1: common.ChannelStatusManuallyDisabled}), manualServer.URL)
	result = runChannelTest(t.Context(), manualChannel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	require.NotNil(t, result.localErr)
	var keyErr *channelTestKeyError
	require.ErrorAs(t, result.localErr, &keyErr)
	assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, keyErr.code, "the error code stays unchanged")
	message := keyErr.Error()
	assert.Contains(t, message, "key #2")
	assert.Contains(t, message, "disabled by an administrator")
	assert.Empty(t, manual.seen(), "a manually disabled key is never probed automatically")
	assert.Equal(t, []manualTestKeyReason{
		{Code: manualTestKeyReasonModelNotAllowed, Keys: []int{1}, Model: "gpt-4.1"},
		{Code: manualTestKeyReasonManualDisabled, Keys: []int{2}},
	}, keyErr.reasons)
}

// Alias and mapped upstream names both select the same key, including a key
// whose own mapping and allowlist name the upstream target.
func TestChannelManualTestAliasAndMappingSelectTheKey(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-second")
	mapping := `{"alias-a":"gpt-4.1"}`
	channel := insertChannelTestChannel(t, "sk-first\nsk-second", "alias-a,gpt-4.1", mapping,
		scopedMultiKeyInfo(2, map[int][]string{1: {"gpt-4.1"}}, nil), server.URL)

	for _, named := range []string{"gpt-4.1", "alias-a"} {
		result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: named})
		require.True(t, resultSucceeded(result), "model %s local=%v api=%v", named, result.localErr, result.newAPIError)
		assert.Equal(t, 1, result.keyIndex, "model %s selects the key that serves the model", named)
	}
	assert.Equal(t, []string{"sk-second", "sk-second"}, upstream.seen())

	// A key whose own overlay mapping sends the model elsewhere still selects
	// itself: its allowlist names the model the operator tests.
	_, other := newChannelTestServer(t, "sk-first", "sk-second")
	mapped := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1", "",
		model.ChannelInfo{
			IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling,
			MultiKeyModels:            map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}},
			MultiKeyScopeModes:        map[int]string{0: "allowlist", 1: "allowlist"},
			MultiKeyModelMappingModes: map[int]string{1: model.KeyModelMappingOverlay},
			MultiKeyModelMappings:     map[int]string{1: `{"gpt-4.1":"gpt-4.1-upstream"}`},
		}, other.URL)
	mapped = loadTestChannel(t, mapped.Id)
	result := runChannelTest(t.Context(), mapped, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, 1, result.keyIndex)
}

// The reply of a manual test carries the key that was used, by number and by
// the operator name of that allocation.
func TestChannelTestReplyNamesTheUsedKey(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	_, server := newChannelTestServer(t, "sk-first", "sk-second")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1", "",
		model.ChannelInfo{
			IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling,
			MultiKeyModels: map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}},
		}, server.URL)
	require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.ChannelKeyEntryID(1)).Update("name", "team-b").Error)
	channel = loadTestChannel(t, channel.Id)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+strconv.Itoa(channel.Id)+"?model=gpt-4.1&endpoint_type=openai", nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
	c.Set("id", userID)
	TestChannel(c)
	require.Equal(t, http.StatusOK, w.Code)
	var response map[string]any
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	require.Equal(t, true, response["success"], w.Body.String())
	assert.EqualValues(t, 1, response["key_index"])
	assert.Equal(t, "team-b", response["key_name"])
	assert.NotContains(t, w.Body.String(), "sk-second")
}

// No response path may echo a credential: without an operator name the reply
// reports only the key number, on success, local error, and upstream error.
func TestChannelTestReplyNeverLeaksUnnamedKey(t *testing.T) {
	const secretKey = "sk-secret-key-must-not-leak"
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", secretKey)
	channel := insertChannelTestChannel(t, "sk-first\n"+secretKey, "gpt-4.1", "",
		scopedMultiKeyInfo(2, map[int][]string{1: {"gpt-4.1"}}, nil), server.URL)
	channel = loadTestChannel(t, channel.Id)

	runReply := func(query string) map[string]any {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+strconv.Itoa(channel.Id)+query, nil)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
		c.Set("id", userID)
		TestChannel(c)
		require.Equal(t, http.StatusOK, w.Code)
		assert.NotContains(t, w.Body.String(), secretKey, "response must never contain the raw credential")
		var response map[string]any
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		return response
	}

	success := runReply("?model=gpt-4.1&endpoint_type=openai")
	assert.Equal(t, true, success["success"], "success response")
	assert.EqualValues(t, 1, success["key_index"])
	assert.NotContains(t, success, "key_name")

	// A local error with no selected key reports no key identity, and never the
	// credential.
	localErr := runReply("?model=gpt-5.1&endpoint_type=openai")
	assert.Equal(t, false, localErr["success"], "local-error response")
	assert.NotContains(t, localErr, "key_index")
	assert.NotContains(t, localErr, "key_name")

	// A local error on a named key still carries its number without the credential.
	namedLocalErr := runReply("?model=gpt-5.1&endpoint_type=openai&key_index=1")
	assert.Equal(t, false, namedLocalErr["success"], "named local-error response")
	assert.EqualValues(t, 1, namedLocalErr["key_index"])
	assert.NotContains(t, namedLocalErr, "key_name")

	// An upstream error below the unavailability threshold reports the error
	// without the credential.
	upstream.setRefused(secretKey, true)
	errored := runReply("?model=gpt-4.1&endpoint_type=openai")
	assert.Equal(t, false, errored["success"], "upstream-error response")
	assert.EqualValues(t, 1, errored["key_index"])
	assert.NotContains(t, errored, "key_name")
	// A single-key channel never returns its credential either.
	single, singleServer := newChannelTestServer(t, "sk-single-secret")
	singleChannel := insertChannelTestChannel(t, "sk-single-secret", "gpt-4.1", "", model.ChannelInfo{}, singleServer.URL)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+strconv.Itoa(singleChannel.Id)+"?model=gpt-4.1&endpoint_type=openai", nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(singleChannel.Id)}}
	c.Set("id", userID)
	TestChannel(c)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "sk-single-secret")
	var singleResponse map[string]any
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &singleResponse))
	assert.Equal(t, true, singleResponse["success"])
	assert.NotContains(t, singleResponse, "key_name")
	assert.NotContains(t, singleResponse, "key_index", "a single-key channel has no key number to report")
	assert.Equal(t, []string{"sk-single-secret"}, single.seen())
}

// When no key can serve the model, the reply names every class and the keys
// in it, while keeping the existing error code. The structured reasons let the
// console translate each class without parsing the English sentence.
func TestChannelManualTestExplainsWhyNoKeyServes(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	_, server := newChannelTestServer(t, "sk-first", "sk-second", "sk-third")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second\nsk-third", "gpt-4.1,gpt-5.1", "",
		model.ChannelInfo{
			IsMultiKey:         true,
			MultiKeySize:       3,
			MultiKeyMode:       constant.MultiKeyModePolling,
			MultiKeyModels:     map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}, 2: {"gpt-4.1"}},
			MultiKeyScopeModes: map[int]string{0: "allowlist", 1: "allowlist", 2: "allowlist"},
			MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled},
		}, server.URL)
	channel = loadTestChannel(t, channel.Id)
	// An unreadable mode makes the stored row itself unloadable, so the invalid
	// mapping is presented on the in-memory snapshot the test reads.
	if channel.ChannelInfo.MultiKeyModelMappingModes == nil {
		channel.ChannelInfo.MultiKeyModelMappingModes = map[int]string{}
	}
	channel.ChannelInfo.MultiKeyModelMappingModes[2] = "invalid-mode"

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	var keyErr *channelTestKeyError
	require.ErrorAs(t, result.localErr, &keyErr)
	assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, keyErr.code, "the error code stays unchanged")
	message := keyErr.Error()
	assert.Contains(t, message, "key #2")
	assert.Contains(t, message, "disabled by an administrator")
	assert.Contains(t, message, "key #3")
	assert.Contains(t, message, "model mapping")
}

// The reply carries the same classes as structured codes plus one-based key
// numbers, so the console translates them itself while the English sentence
// stays for other API callers.
func TestChannelTestReplyCarriesStructuredKeyFailures(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	_, server := newChannelTestServer(t, "sk-first", "sk-second")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1,gpt-5.1", "",
		model.ChannelInfo{
			IsMultiKey:         true,
			MultiKeySize:       2,
			MultiKeyMode:       constant.MultiKeyModePolling,
			MultiKeyModels:     map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}},
			MultiKeyScopeModes: map[int]string{0: "allowlist", 1: "allowlist"},
			MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled},
		}, server.URL)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+strconv.Itoa(channel.Id)+"?model=gpt-4.1&endpoint_type=openai", nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
	c.Set("id", userID)
	TestChannel(c)
	require.Equal(t, http.StatusOK, w.Code)
	var response map[string]any
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	assert.Equal(t, false, response["success"])
	assert.Equal(t, string(types.ErrorCodeChannelKeyScopeUnsatisfied), response["error_code"])
	assert.Equal(t, []any{
		map[string]any{"code": "key_does_not_allow_model", "keys": []any{float64(1)}, "model": "gpt-4.1"},
		map[string]any{"code": "disabled_by_administrator", "keys": []any{float64(2)}},
	}, response["key_failure_reasons"])
	// The legacy English sentence stays, so an API caller without the locale
	// files still reads what happened.
	assert.Contains(t, response["message"], "no enabled key serves this request")
}

// A single-key channel whose only credential is recorded as unavailable is
// probed too, and a success clears the record.
func TestChannelManualTestSingleKeyRecord(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-only")
	channel := insertChannelTestChannel(t, "sk-only", "gpt-4.1", "", model.ChannelInfo{}, server.URL)
	markModelUnavailable(t, channel.Id, "gpt-4.1", "sk-only", "", "gpt-4.1")
	channel = loadTestChannel(t, channel.Id)

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, []string{"sk-only"}, upstream.seen())
	stored := loadTestChannel(t, channel.Id)
	assert.Empty(t, stored.ChannelInfo.ModelUnavailable)
	assert.Equal(t, -1, result.keyIndex, "a single-key channel reports no key number")
}

// Real requests keep the existing selection rule: a recorded key is skipped,
// an administrator-disabled key is refused, and a model outside every key's
// scope is refused. Only the manual test above may select those.
func TestChannelManualTestLeavesRealRequestSelectionUnchanged(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	_, server := newChannelTestServer(t, "sk-first", "sk-second")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1", "",
		multiKeyInfo(2, map[int][]string{0: {"gpt-4.1"}, 1: {"gpt-4.1"}}, nil), server.URL)
	markModelUnavailable(t, channel.Id, "gpt-4.1", "sk-first", "", "gpt-4.1")
	channel = loadTestChannel(t, channel.Id)

	key, index, apiErr := channel.GetNextEnabledKeyFor("gpt-4.1", userID)
	require.Nil(t, apiErr)
	assert.Equal(t, 1, index)
	assert.Equal(t, "sk-second", key, "a real request skips the recorded key")

	_, _, apiErr = channel.GetNextEnabledKeyFor("gpt-5.1", userID)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
}

// A channel whose keys are all disabled by an administrator keeps naming each
// key in the manual-test explanation instead of a generic message.
func TestChannelManualTestNamesManuallyDisabledKeys(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	_, server := newChannelTestServer(t, "sk-a", "sk-b")
	channel := insertChannelTestChannel(t, "sk-a\nsk-b", "gpt-4.1", "",
		multiKeyInfo(2, nil, map[int]int{0: common.ChannelStatusManuallyDisabled, 1: common.ChannelStatusManuallyDisabled}), server.URL)

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	var keyErr *channelTestKeyError
	require.ErrorAs(t, result.localErr, &keyErr)
	assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, keyErr.code)
	assert.Contains(t, keyErr.Error(), "key #1")
	assert.Contains(t, keyErr.Error(), "key #2")
	assert.Contains(t, keyErr.Error(), "disabled by an administrator")
}

// Budget exhaustion is enforced by the activation marker. Only the key whose
// budget is exhausted is classified as such; other keys are unaffected.
func TestChannelManualTestExcludesExhaustedBudgetKey(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "true")
	require.NoError(t, model.MigrateChannelBudgets(model.DB))
	require.NoError(t, model.InitializeChannelBudgets())
	t.Cleanup(func() {
		require.NoError(t, model.DB.Where(map[string]any{"key": "internal.channel_budget.active_v1"}).Delete(&model.Option{}).Error)
	})
	upstream, server := newChannelTestServer(t, "sk-first", "sk-exhausted")
	channel := insertChannelTestChannel(t, "sk-first\nsk-exhausted", "gpt-4.1", "",
		scopedMultiKeyInfo(2, map[int][]string{0: {"gpt-4.1"}, 1: {"gpt-4.1"}}, nil), server.URL)
	loaded := loadTestChannel(t, channel.Id)
	for _, entryID := range loaded.KeyEntryIDs {
		_, err := model.SetChannelBudgetLimit(t.Context(), model.BudgetScopeKey, entryID, 0, true, 1)
		require.NoError(t, err)
	}
	exhaust := func(entryID int64) {
		require.NoError(t, model.DB.Model(&model.ChannelBudgetAccount{}).
			Where("scope_type = ? AND scope_id = ?", string(model.BudgetScopeKey), entryID).
			Update("period_used_quota", 1).Error)
	}
	exhaust(loaded.KeyEntryIDs[1])
	model.ResetChannelBudgetActivationForTest(model.DB)

	result := runChannelTest(t.Context(), loaded, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, 0, result.keyIndex, "the healthy key is chosen")
	assert.Equal(t, []string{"sk-first"}, upstream.seen())

	// When every key is exhausted, the failure names each one as budget exhausted.
	exhaust(loaded.KeyEntryIDs[0])
	result = runChannelTest(t.Context(), loaded, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	var keyErr *channelTestKeyError
	require.ErrorAs(t, result.localErr, &keyErr)
	assert.Contains(t, keyErr.Error(), "budget exhausted")
	assert.Contains(t, keyErr.Error(), "key #1")
	assert.Contains(t, keyErr.Error(), "key #2")
	assert.NotContains(t, keyErr.Error(), "keys that do not allow model")
	assert.Len(t, upstream.seen(), 1)
}

// A user-bound key is reported by its own class and never selected.
func TestChannelManualTestNamesUserBoundKey(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-bound")
	channel := insertChannelTestChannel(t, "sk-first\nsk-bound", "gpt-4.1,gpt-5.1", "",
		scopedMultiKeyInfo(2, map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}}, nil), server.URL)
	require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("channel_id = ? AND position = ?", channel.Id, 1).Update("bound_user_id", userID+7).Error)
	channel = loadTestChannel(t, channel.Id)
	require.Equal(t, userID+7, channel.ChannelInfo.MultiKeyUsers[1], "the bound key keeps its owner")

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	var keyErr *channelTestKeyError
	require.ErrorAs(t, result.localErr, &keyErr)
	assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, keyErr.code)
	assert.Contains(t, keyErr.Error(), "bound to another user: key #2")
	assert.Contains(t, keyErr.Error(), "keys that do not allow model")
	assert.Contains(t, keyErr.Error(), "key #1")
	assert.Empty(t, upstream.seen(), "a user-bound key is never probed")
}

// A failed budget read is classified by itself and names every eligible key,
// even though the allowed map is nil then, and the message never carries an
// empty class list.
func TestChannelManualTestReportsBudgetReadFailure(t *testing.T) {
	keys := []string{"sk-first", "sk-second"}
	channel := &model.Channel{
		Name: "budget-read-failure", Type: constant.ChannelTypeOpenAI, Key: "sk-first\nsk-second",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling,
			MultiKeyModels:     map[int][]string{0: {"gpt-4.1"}, 1: {"gpt-4.1"}},
			MultiKeyScopeModes: map[int]string{0: "allowlist", 1: "allowlist"},
		},
	}
	failure := manualTestKeyFailure(channel, "gpt-4.1", keys, map[int]bool{}, nil, errors.New("ledger unavailable"))
	assert.Equal(t, "no enabled key serves this request (budget status read failed: key #1, key #2)", failure.message)
	assert.Equal(t, []manualTestKeyReason{
		{Code: manualTestKeyReasonBudgetReadFail, Keys: []int{1, 2}},
	}, failure.reasons)
	assert.NotContains(t, failure.message, "()")
	assert.NotContains(t, failure.message, "budget exhausted")
}

// The no-keys reason serializes an empty key list, so the console's structured
// reason filter keeps it and shows the translated sentence.
func TestChannelManualTestNoKeysReasonSurvivesJSONRoundTrip(t *testing.T) {
	reason := manualTestKeyReason{Code: manualTestKeyReasonNoKeys, Keys: []int{}}
	encoded, err := common.Marshal(reason)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"keys":[]`, "the empty key list must not serialize as null")

	var decoded map[string]any
	require.NoError(t, common.Unmarshal(encoded, &decoded))
	keys, ok := decoded["keys"].([]any)
	require.True(t, ok, "the console accepts only an array of key numbers")
	assert.Empty(t, keys)
}

// A class list is never printed empty: when nothing classifies, the message
// keeps the plain sentence without parentheses.
func TestChannelManualTestNeverPrintsEmptyReasonList(t *testing.T) {
	keys := []string{"sk-first"}
	channel := &model.Channel{
		Name: "nothing-to-classify", Type: constant.ChannelTypeOpenAI, Key: "sk-first",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 1, MultiKeyMode: constant.MultiKeyModePolling},
	}
	// The key serves the model and every other restriction is clear, so no
	// class applies; the caller gets the plain sentence, never "( )".
	failure := manualTestKeyFailure(channel, "gpt-4.1", keys, nil, map[int64]bool{0: true}, nil)
	assert.Equal(t, "no enabled key serves this request", failure.message)
	assert.Empty(t, failure.reasons)

	empty := manualTestKeyFailure(channel, "gpt-4.1", nil, nil, nil, nil)
	assert.Equal(t, "no enabled key serves this request: the channel has no keys", empty.message)
	assert.Equal(t, []manualTestKeyReason{{Code: manualTestKeyReasonNoKeys, Keys: []int{}}}, empty.reasons)
}

// A manual test never probes a key that was disabled by an administrator,
// even if that key's serving model was previously refused upstream. The
// refusal is persisted while the key is enabled, then the key is disabled by
// hand so the admission reload sees both facts.
func TestChannelManualTestNeverProbesManuallyDisabledRecordedKey(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-manual")
	channel := insertChannelTestChannel(t, "sk-first\nsk-manual", "gpt-4.1", "",
		scopedMultiKeyInfo(2, map[int][]string{1: {"gpt-4.1"}}, nil), server.URL)
	markModelUnavailable(t, channel.Id, "gpt-4.1", "sk-manual", "", "gpt-4.1")
	_, err := model.UpdateChannelLocked(channel.Id, func(channel *model.Channel) error {
		channel.ChannelInfo.MultiKeyStatusList = map[int]int{1: common.ChannelStatusManuallyDisabled}
		return nil
	})
	require.NoError(t, err)
	channel = loadTestChannel(t, channel.Id)
	require.True(t, modelUnavailableFor(channel, 1, "gpt-4.1"))
	require.Equal(t, common.ChannelStatusManuallyDisabled, channel.ChannelInfo.MultiKeyStatusList[1])

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, keyIndex: -1, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	var keyErr *channelTestKeyError
	require.ErrorAs(t, result.localErr, &keyErr)
	assert.Contains(t, keyErr.Error(), "key #2")
	assert.Contains(t, keyErr.Error(), "disabled by an administrator")
	assert.Empty(t, upstream.seen())
}
