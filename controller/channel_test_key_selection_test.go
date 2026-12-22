package controller

import (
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

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, model: "gpt-4.1"})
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
		multiKeyInfo(3, map[int][]string{1: {"gpt-4.1"}}, nil), server.URL)
	markModelUnavailable(t, channel.Id, "gpt-4.1", "sk-second", "{}", "gpt-4.1")
	markModelUnavailable(t, channel.Id, "gpt-5.1", "sk-second", "{}", "gpt-5.1")
	channel = loadTestChannel(t, channel.Id)

	upstream.setRefused("sk-second", true)
	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	assert.Equal(t, []string{"sk-second"}, upstream.seen(), "the recorded combination is probed upstream")
	require.NotNil(t, result.newAPIError)
	assert.Contains(t, result.newAPIError.Error(), "is not found for this key")
	assert.Equal(t, 1, result.keyIndex)
	stored := loadTestChannel(t, channel.Id)
	assert.True(t, modelUnavailableFor(stored, 1, "gpt-4.1"), "a failed probe keeps the record")
	assert.Len(t, stored.ChannelInfo.ModelUnavailable, 2, "the failure re-records only the tested combination")

	upstream.setRefused("sk-second", false)
	result = runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, 1, result.keyIndex)
	stored = loadTestChannel(t, channel.Id)
	assert.False(t, modelUnavailableFor(stored, 1, "gpt-4.1"), "a successful test clears the record")
	assert.Len(t, stored.ChannelInfo.ModelUnavailable, 1, "other models keep their record")
	assert.Equal(t, []string{"sk-second", "sk-second"}, upstream.seen())
}

// An auto-disabled key that serves the tested model is selected when no
// healthy key does. A key an administrator disabled by hand is never chosen
// automatically: the reply names that key and the reason and sends nothing.
func TestChannelManualTestAutoDisabledKeyTestableManualDisabledNamed(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-second")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1", "",
		multiKeyInfo(2, map[int][]string{0: {"gpt-4.1"}, 1: {"gpt-4.1"}}, map[int]int{1: common.ChannelStatusAutoDisabled}), server.URL)
	markModelUnavailable(t, channel.Id, "gpt-4.1", "sk-second", "{}", "gpt-4.1")
	channel = loadTestChannel(t, channel.Id)

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, model: "gpt-4.1"})
	require.True(t, resultSucceeded(result), "local=%v api=%v", result.localErr, result.newAPIError)
	assert.Equal(t, 1, result.keyIndex, "the auto-disabled key is selected")
	assert.Equal(t, []string{"sk-second"}, upstream.seen())
	stored := loadTestChannel(t, channel.Id)
	assert.False(t, modelUnavailableFor(stored, 1, "gpt-4.1"))
	assert.Equal(t, common.ChannelStatusAutoDisabled, stored.ChannelInfo.MultiKeyStatusList[1],
		"the manual test does not re-enable a key by itself")

	manual, manualServer := newChannelTestServer(t, "sk-first", "sk-second")
	manualChannel := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1", "",
		multiKeyInfo(2, map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}}, map[int]int{1: common.ChannelStatusManuallyDisabled}), manualServer.URL)
	result = runChannelTest(t.Context(), manualChannel, channelTestSpec{userID: userID, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	require.NotNil(t, result.localErr)
	var keyErr *channelTestKeyError
	require.ErrorAs(t, result.localErr, &keyErr)
	assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, keyErr.code, "the error code stays unchanged")
	message := keyErr.Error()
	assert.Contains(t, message, "key #2")
	assert.Contains(t, message, "disabled by an administrator")
	assert.Empty(t, manual.seen(), "a manually disabled key is never probed automatically")
}

// Alias and mapped upstream names both select the same key, including a key
// whose own mapping and allowlist name the upstream target.
func TestChannelManualTestAliasAndMappingSelectTheKey(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-first", "sk-second")
	mapping := `{"alias-a":"gpt-4.1"}`
	channel := insertChannelTestChannel(t, "sk-first\nsk-second", "alias-a,gpt-4.1", mapping,
		model.ChannelInfo{
			IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling,
			MultiKeyModels:     map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}},
			MultiKeyScopeModes: map[int]string{1: "allowlist"},
		}, server.URL)

	for _, named := range []string{"gpt-4.1", "alias-a"} {
		result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, model: named})
		require.True(t, resultSucceeded(result), "model %s local=%v api=%v", named, result.localErr, result.newAPIError)
		assert.Equal(t, 1, result.keyIndex, "model %s selects the key that serves the model", named)
	}
	assert.Equal(t, []string{"sk-second", "sk-second"}, upstream.seen())

	// A key whose own mapping targets the tested model is preferred while a
	// sibling key keeps serving by its own name.
	_, other := newChannelTestServer(t, "sk-first", "sk-second")
	mapped := insertChannelTestChannel(t, "sk-first\nsk-second", "gpt-4.1,gpt-4.1-mini", "",
		model.ChannelInfo{
			IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling,
			MultiKeyModels:        map[int][]string{0: {"gpt-4.1-mini"}, 1: {"gpt-4.1-mini"}},
			MultiKeyScopeModes:    map[int]string{1: "allowlist"},
			MultiKeyModelMappings: map[int]string{1: `{"gpt-4.1-mini":"gpt-4.1"}`},
		}, other.URL)
	result := runChannelTest(t.Context(), mapped, channelTestSpec{userID: userID, model: "gpt-4.1"})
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
}

// When no key can serve the model, the reply names every class and the keys
// in it, while keeping the existing error code.
func TestChannelManualTestExplainsWhyNoKeyServes(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	_, server := newChannelTestServer(t, "sk-first", "sk-second", "sk-third")
	channel := insertChannelTestChannel(t, "sk-first\nsk-second\nsk-third", "gpt-4.1,gpt-5.1", "",
		model.ChannelInfo{
			IsMultiKey:         true,
			MultiKeySize:       3,
			MultiKeyMode:       constant.MultiKeyModePolling,
			MultiKeyModels:     map[int][]string{0: {"gpt-5.1"}, 1: {"gpt-4.1"}, 2: {"gpt-4.1"}},
			MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled},
		}, server.URL)
	require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.ChannelKeyEntryID(2)).Update("model_mapping_mode", "invalid-mode").Error)
	channel = loadTestChannel(t, channel.Id)

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, model: "gpt-4.1"})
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

// A single-key channel whose only credential is recorded as unavailable is
// probed too, and a success clears the record.
func TestChannelManualTestSingleKeyRecord(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	upstream, server := newChannelTestServer(t, "sk-only")
	channel := insertChannelTestChannel(t, "sk-only", "gpt-4.1", "", model.ChannelInfo{}, server.URL)
	markModelUnavailable(t, channel.Id, "gpt-4.1", "sk-only", "", "gpt-4.1")
	channel = loadTestChannel(t, channel.Id)

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, model: "gpt-4.1"})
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
	markModelUnavailable(t, channel.Id, "gpt-4.1", "sk-first", "{}", "gpt-4.1")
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

	result := runChannelTest(t.Context(), channel, channelTestSpec{userID: userID, model: "gpt-4.1"})
	require.False(t, resultSucceeded(result))
	var keyErr *channelTestKeyError
	require.ErrorAs(t, result.localErr, &keyErr)
	assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, keyErr.code)
	assert.Contains(t, keyErr.Error(), "key #1")
	assert.Contains(t, keyErr.Error(), "key #2")
	assert.Contains(t, keyErr.Error(), "disabled by an administrator")
}
