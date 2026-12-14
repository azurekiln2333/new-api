package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// publicFingerprintFixture creates one enabled public channel in the default
// group with one completed current snapshot, then returns the channel and the
// exact stored snapshot.
func publicFingerprintFixture(t *testing.T, modelName string, probability float64) (*model.Channel, model.ChannelModelFingerprint) {
	t.Helper()
	setupChannelDiagnosticRequests(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: t.Name(), Key: "sk-public-fingerprint",
		Status: common.ChannelStatusEnabled, Models: modelName, Group: "default",
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	allocation, ok := stored.ChannelAllocationByPosition(0)
	require.True(t, ok)
	begin, err := model.BeginChannelModelFingerprintRun(t.Context(), stored.Id, modelName, allocation, model.ChannelModelFingerprintSourceUpstream, "job-public")
	require.NoError(t, err)
	updated, err := model.CompleteChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID, begin.ConfigurationDigest, model.ChannelModelFingerprint{
		PairKey: begin.PairKey, ChannelID: stored.Id, RunID: begin.RunID,
		Status: model.ChannelModelFingerprintCompleted, TopMatchedModel: modelName,
		RequestedProbability: common.GetPointer(probability),
	})
	require.NoError(t, err)
	require.True(t, updated)
	snapshot, err := model.GetChannelModelFingerprint(t.Context(), stored.Id, modelName)
	require.NoError(t, err)
	return stored, *snapshot
}

// fingerprintMismatchChannel creates one enabled channel with its own model
// mapping and no stored sample yet, so a caller can install Key configuration
// before the measurement its digest must cover. extraKeys is a newline list; an
// empty value uses a single generated credential.
func fingerprintMismatchChannel(t *testing.T, modelName, channelMapping string, extraKeys ...string) *model.Channel {
	t.Helper()
	setupChannelDiagnosticRequests(t)
	mapping := channelMapping
	key := "sk-mismatch-" + common.GetUUID()[:8]
	info := model.ChannelInfo{}
	if len(extraKeys) > 0 {
		key = extraKeys[0]
		info.IsMultiKey = true
		info.MultiKeySize = len(strings.Split(key, "\n"))
	}
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: t.Name() + "-" + common.GetUUID()[:8],
		Key: key, Status: common.ChannelStatusEnabled,
		Models: modelName, Group: "default", ModelMapping: &mapping, ChannelInfo: info,
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	stored, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
	require.NoError(t, err)
	return stored
}

// measureFingerprintMismatch stores one completed sample measured under the
// channel's current configuration, with a detected model that differs from the
// requested one so the routing-mismatch verdict is a real detection fact.
func measureFingerprintMismatch(t *testing.T, channelID int, modelName, detected string) model.ChannelModelFingerprint {
	t.Helper()
	stored, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channelID)
	require.NoError(t, err)
	allocation, ok := stored.ChannelAllocationByPosition(0)
	require.True(t, ok)
	begin, err := model.BeginChannelModelFingerprintRun(t.Context(), channelID, modelName, allocation,
		model.ChannelModelFingerprintSourceUpstream, "job-"+common.GetUUID())
	require.NoError(t, err)
	updated, err := model.CompleteChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID, begin.ConfigurationDigest,
		model.ChannelModelFingerprint{
			PairKey: begin.PairKey, ChannelID: channelID, RunID: begin.RunID,
			Status: model.ChannelModelFingerprintCompleted, TopMatchedModel: detected,
			RequestedProbability: common.GetPointer(0.4),
		})
	require.NoError(t, err)
	require.True(t, updated)
	snapshot, err := model.GetChannelModelFingerprint(t.Context(), channelID, modelName)
	require.NoError(t, err)
	return *snapshot
}

// mismatchFingerprintFixture creates one channel whose stored sample reports a
// different model than requested, under a valid current provenance digest.
func mismatchFingerprintFixture(t *testing.T, modelName, detected, channelMapping string) (*model.Channel, model.ChannelModelFingerprint) {
	t.Helper()
	channel := fingerprintMismatchChannel(t, modelName, channelMapping)
	snapshot := measureFingerprintMismatch(t, channel.Id, modelName, detected)
	reloaded, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
	require.NoError(t, err)
	return reloaded, snapshot
}

// setFingerprintKeyMapping writes one Key's own mapping the way the console
// does: on the stable allocation row, which is the authoritative projection.
func setFingerprintKeyMapping(t *testing.T, channelID int, position int, mapping, mode string) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).
		Where("channel_id = ? AND position = ? AND retired_at = 0", channelID, position).
		Updates(map[string]any{"model_mapping": mapping, "model_mapping_mode": mode}).Error)
}

func performFingerprintRequest(t *testing.T, handler gin.HandlerFunc, method, target string, params gin.Params, body any, userID int) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		encoded, err := common.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(encoded)
	} else {
		reader = bytes.NewReader(nil)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(t.Context(), method, target, reader)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = params
	if userID > 0 {
		c.Set("id", userID)
		c.Set("username", "root")
		c.Set("role", 100)
	}
	handler(c)
	return w
}

// TestPublicModelFingerprintsResponseExposesOnlyFiveFields pins the public DTO:
// exactly model_name, match_percent, min, max, sampled_at, with no channel or
// upstream identity anywhere in the raw body.
func TestPublicModelFingerprintsResponseExposesOnlyFiveFields(t *testing.T) {
	channel, _ := publicFingerprintFixture(t, "public-dto-model", 0.96)
	w := performFingerprintRequest(t, GetPublicModelFingerprints, http.MethodGet,
		"/api/model-fingerprints?group=default&model=public-dto-model", nil, nil, 0)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Success bool `json:"success"`
		Data    struct {
			Items []map[string]json.RawMessage `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	require.Len(t, envelope.Data.Items, 1)
	item := envelope.Data.Items[0]
	keys := make([]string, 0, len(item))
	for key := range item {
		keys = append(keys, key)
	}
	assert.ElementsMatch(t, []string{"model_name", "match_percent", "min", "max", "sampled_at"}, keys)
	for _, forbidden := range []string{
		channel.Name, "channel_id", "effective_upstream_model", "top_matched_model",
		"is_routed_mismatch", "configuration_digest", "key_entry_id", "revision", "error_code",
	} {
		assert.NotContains(t, w.Body.String(), forbidden)
	}
}

// TestPublicModelFingerprintsRejectsNonConcreteAndForeignGroups pins that an
// empty/all/auto group reports nothing and a foreign concrete group is refused
// instead of being widened.
func TestPublicModelFingerprintsRejectsNonConcreteAndForeignGroups(t *testing.T) {
	publicFingerprintFixture(t, "public-group-model", 0.5)
	userID := setupChannelRequestUser(t, "restricted")
	for _, group := range []string{"", "all", "auto"} {
		w := performFingerprintRequest(t, GetPublicModelFingerprints, http.MethodGet,
			"/api/model-fingerprints?group="+group, nil, nil, userID)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"items":[]`)
	}
	w := performFingerprintRequest(t, GetPublicModelFingerprints, http.MethodGet,
		"/api/model-fingerprints?group=vip", nil, nil, userID)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "public-group-model")
}

// TestChannelFingerprintSnapshotsReadAndFreshness pins the administrator read:
// the latest per-model snapshot with a read-time freshness flag and an opaque
// revision fence, and nothing for an unknown channel.
func TestChannelFingerprintSnapshotsReadAndFreshness(t *testing.T) {
	channel, _ := publicFingerprintFixture(t, "admin-snapshot-model", 0.8)
	w := performFingerprintRequest(t, GetChannelFingerprintSnapshots, http.MethodGet,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/snapshots", gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}, nil, 0)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Items []struct {
				ModelName  string `json:"model_name"`
				SampledAt  int64  `json:"sampled_at"`
				Status     string `json:"status"`
				Fresh      bool   `json:"fresh"`
				Revision   string `json:"revision"`
				IsMismatch bool   `json:"is_routed_mismatch"`
				TopMatched string `json:"top_matched_model"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Len(t, response.Data.Items, 1)
	item := response.Data.Items[0]
	assert.Equal(t, "admin-snapshot-model", item.ModelName)
	assert.Equal(t, model.ChannelModelFingerprintCompleted, item.Status)
	assert.True(t, item.Fresh)
	assert.NotEmpty(t, item.Revision)
	assert.Equal(t, "admin-snapshot-model", item.TopMatched)
	assert.False(t, item.IsMismatch)

	w = performFingerprintRequest(t, GetChannelFingerprintSnapshots, http.MethodGet,
		"/api/channel/999999/fingerprint/snapshots", gin.Params{{Key: "id", Value: "999999"}}, nil, 0)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestChannelFingerprintMappingPreviewApplyCAS pins the correction direction
// detected->effective, overwrite confirmation, stale revision rejection and the
// atomic mapping/models write.
func TestChannelFingerprintMappingPreviewApplyCAS(t *testing.T) {
	// The sampled upstream is the one the channel actually routes the requested
	// model to, so the correction advertises the detected model as that target.
	channel, _ := mismatchFingerprintFixture(t, "spoofed-model", "detected-brand",
		`{"spoofed-model":"real-upstream"}`)
	params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}

	preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
		map[string]any{"model": "spoofed-model"}, 0)
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	var previewResponse struct {
		Success bool                      `json:"success"`
		Data    fingerprintMappingPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &previewResponse))
	require.True(t, previewResponse.Success)
	assert.Equal(t, "detected-brand", previewResponse.Data.DetectedModel)
	assert.Equal(t, "real-upstream", previewResponse.Data.EffectiveUpstreamModel)
	assert.Equal(t, "real-upstream", previewResponse.Data.ModelMapping["detected-brand"])
	assert.Contains(t, previewResponse.Data.Models, "detected-brand")
	assert.NotContains(t, previewResponse.Data.Models, "spoofed-model", "the spoofed model is removed by default")
	assert.False(t, previewResponse.Data.OverwriteRequired)
	assert.NotEmpty(t, previewResponse.Data.Revision)

	// A stale revision must not commit.
	stale := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
		map[string]any{"model": "spoofed-model", "revision": "stale-revision"}, 0)
	assert.Equal(t, http.StatusConflict, stale.Code, stale.Body.String())
	unchanged, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "spoofed-model", unchanged.Models)

	applied := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
		map[string]any{"model": "spoofed-model", "revision": previewResponse.Data.Revision}, 0)
	require.Equal(t, http.StatusOK, applied.Code, applied.Body.String())
	committed, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "detected-brand", committed.Models)
	var mapping map[string]string
	require.NoError(t, common.UnmarshalJsonStr(committed.GetModelMapping(), &mapping))
	assert.Equal(t, "real-upstream", mapping["detected-brand"])
	// The corrected pair is invalidated, so its old percentage is gone.
	_, err = model.GetChannelModelFingerprint(t.Context(), channel.Id, "spoofed-model")
	require.ErrorIs(t, err, model.ErrChannelModelFingerprintNotFound)
}

// TestChannelFingerprintMappingFollowsRelayBaseNameHops pins the cycle check
// against the relay's own resolver. A pure dictionary walk sees no loop here,
// but a sibling Key overlay makes gpt-4o -> gpt-4.1@effort:high -> gpt-4o
// through the per-hop base-name fallback, so the correction must be refused.
func TestChannelFingerprintMappingFollowsRelayBaseNameHops(t *testing.T) {
	channel := fingerprintMismatchChannel(t, "hop-alias", `{"hop-alias":"gpt-4.1@effort:high"}`,
		"sk-hop-one\nsk-hop-two")
	// The measured Key inherits the channel map; a sibling Key adds the edge that
	// only becomes a loop once the correction is written.
	setFingerprintKeyMapping(t, channel.Id, 1, `{"gpt-4.1":"gpt-4o"}`, model.KeyModelMappingOverlay)
	measureFingerprintMismatch(t, channel.Id, "hop-alias", "gpt-4o")

	params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
		map[string]any{"model": "hop-alias"}, 0)
	assert.Equal(t, http.StatusConflict, preview.Code, preview.Body.String())
	assert.Contains(t, preview.Body.String(), "model_mapping_contains_cycle")
}

// TestChannelFingerprintMappingRejectsUnconfirmedOverwrite pins that replacing an
// existing target requires the explicit confirmation flag.
func TestChannelFingerprintMappingRejectsUnconfirmedOverwrite(t *testing.T) {
	channel, _ := mismatchFingerprintFixture(t, "overwrite-requested", "overwrite-detected",
		`{"overwrite-requested":"overwrite-upstream","overwrite-detected":"other-upstream"}`)
	params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
		map[string]any{"model": "overwrite-requested"}, 0)
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	var previewResponse struct {
		Data fingerprintMappingPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &previewResponse))
	require.True(t, previewResponse.Data.OverwriteRequired)
	require.NotNil(t, previewResponse.Data.PreviousTarget)
	assert.Equal(t, "other-upstream", *previewResponse.Data.PreviousTarget)

	applied := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
		map[string]any{"model": "overwrite-requested", "revision": previewResponse.Data.Revision}, 0)
	assert.Equal(t, http.StatusConflict, applied.Code, applied.Body.String())

	// The removal choice is part of the revision fence, so keeping the requested
	// model needs its own preview instead of reusing the default-removal stamp.
	keep := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
		map[string]any{"model": "overwrite-requested", "remove_requested": false}, 0)
	require.Equal(t, http.StatusOK, keep.Code, keep.Body.String())
	var keepResponse struct {
		Data fingerprintMappingPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(keep.Body.Bytes(), &keepResponse))
	assert.False(t, keepResponse.Data.RemoveRequested)
	assert.Contains(t, keepResponse.Data.Models, "overwrite-requested")
	assert.NotEqual(t, previewResponse.Data.Revision, keepResponse.Data.Revision,
		"the removal choice must change the revision fence")

	// Removing the requested model is optional and honored.
	applied = performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
		map[string]any{"model": "overwrite-requested", "revision": keepResponse.Data.Revision,
			"confirm_overwrite": true, "remove_requested": false}, 0)
	require.Equal(t, http.StatusOK, applied.Code, applied.Body.String())
	committed, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Contains(t, committed.Models, "overwrite-requested", "keeping the requested model was requested")
	assert.Contains(t, committed.Models, "overwrite-detected")
	var mapping map[string]string
	require.NoError(t, common.UnmarshalJsonStr(committed.GetModelMapping(), &mapping))
	assert.Equal(t, "overwrite-upstream", mapping["overwrite-detected"])
}

// TestChannelFingerprintMappingRejectsStaleProvenance pins that a correction
// cannot be planned from a sample measured under another provider address or
// rotation of the measured Key: the stored percentage is no longer applicable.
func TestChannelFingerprintMappingRejectsStaleProvenance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, channel *model.Channel)
	}{
		{name: "provider address edited", mutate: func(t *testing.T, channel *model.Channel) {
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
				UpdateColumn("base_url", "https://moved-provider.example/v1").Error)
		}},
		{name: "measured key rotated", mutate: func(t *testing.T, channel *model.Channel) {
			// Rotation writes the allocation row, which is the authoritative
			// projection; the revision bump is what a real edit produces.
			require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).
				Where("channel_id = ? AND position = ? AND retired_at = 0", channel.Id, 0).
				Updates(map[string]any{"key": "sk-rotated-measured-key", "config_revision": channel.KeyEntryRevisions[0] + 1}).Error)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel, _ := mismatchFingerprintFixture(t, "stale-provenance-requested", "stale-provenance-detected",
				`{"stale-provenance-requested":"stale-provenance-upstream"}`)
			params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
			tc.mutate(t, channel)
			list := performFingerprintRequest(t, GetChannelFingerprintSnapshots, http.MethodGet,
				"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/snapshots", params, nil, 0)
			require.Equal(t, http.StatusOK, list.Code, list.Body.String())
			var response struct {
				Data struct {
					Items []model.ChannelModelFingerprintFreshAt `json:"items"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(list.Body.Bytes(), &response))
			require.Len(t, response.Data.Items, 1)
			assert.False(t, response.Data.Items[0].Fresh, "a changed provider or allocation invalidates the measurement")
			preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
				"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
				map[string]any{"model": "stale-provenance-requested"}, 0)
			assert.Equal(t, http.StatusConflict, preview.Code, preview.Body.String())
			unchanged, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.NotContains(t, unchanged.GetModelMapping(), "stale-provenance-detected", "nothing was committed")
		})
	}
}

// TestChannelFingerprintProbeSelectionModes pins that the snapshot path always
// binds the captured allocation while the console keeps its legitimate automatic
// and position-only selection contracts. A missing binding must never silently
// fall back on the snapshot path, and a bound selection must never be ignored.
func TestChannelFingerprintProbeSelectionModes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		multiKey  bool
		selection service.FingerprintKeySelection
		wantIndex int
		wantEntry int64
		wantErr   bool
	}{
		// The automatic paths hand the runner no index at all, so the sentinel -1
		// and an unbound allocation are the contract. A position-only choice stays
		// interactive too: it is resolved from the live channel by the runner, so
		// no allocation identity is pre-bound here.
		{name: "console auto on a single key", selection: service.FingerprintKeySelection{}, wantIndex: -1},
		{name: "console auto on multi key", multiKey: true, selection: service.FingerprintKeySelection{}, wantIndex: -1},
		{name: "console auto by explicit sentinel", multiKey: true, selection: service.FingerprintKeySelection{Index: -1}, wantIndex: -1},
		{name: "console position only", multiKey: true, selection: service.FingerprintKeySelection{Index: 0, HasIndex: true}, wantIndex: 0},
		{name: "snapshot binding on a single key", selection: service.FingerprintKeySelection{EntryID: 7, Revision: 3}, wantIndex: -1},
		{name: "snapshot binding on multi key", multiKey: true, selection: service.FingerprintKeySelection{EntryID: 7, Revision: 3, Index: 0, HasIndex: true}, wantIndex: 0, wantEntry: 7},
		{name: "half a binding is never accepted", selection: service.FingerprintKeySelection{EntryID: 7}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Key is what GetKeys reads; Keys alone keeps the allocation rows.
			channel := &model.Channel{
				Id: 1, Key: "sk-selection", Status: common.ChannelStatusEnabled, Models: "selection-model",
			}
			channel.ChannelInfo.IsMultiKey = tc.multiKey
			channel.Keys = []string{"sk-selection"}
			channel.KeyEntryIDs = []int64{7}
			channel.KeyEntryRevisions = []int64{3}
			channel.ChannelInfo.KeyEntryRevision = 3
			channel.ChannelInfo.MultiKeyModels = map[int][]string{0: {"selection-model"}}
			index, entryID, _, err := resolveFingerprintProbeSelection(channel, "selection-model", tc.selection)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantIndex, index)
			assert.Equal(t, tc.wantEntry, entryID)
		})
	}
}

// initializeFingerprintOptionMap supplies the option map that model.InitOptionMap
// builds at startup. The scheduling document lives in that map, and the focused
// selectors run these tests first, so a nil map cannot be left to whichever case
// happened to run before. The whole map is restored on cleanup, not just the one
// key, so a test cannot leak the rest of its saved state either.
func initializeFingerprintOptionMap(t *testing.T) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	previous := common.OptionMap
	common.OptionMap = maps.Clone(previous)
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previous
		common.OptionMapRWMutex.Unlock()
	})
}

// TestChannelFingerprintSettingsRoundTrip pins the root scheduling contract:
// default off, closed sets, and a validated stored document.
func TestChannelFingerprintSettingsRoundTrip(t *testing.T) {
	// The document persists through the ordinary option write, which needs the
	// real channel fixture database and its audit outbox.
	setupChannelDiagnosticRequests(t)
	initializeFingerprintOptionMap(t)
	// Start from the documented startup document instead of whatever another
	// setting test wrote, so the default assertions are about this handler.
	service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON())

	w := performFingerprintRequest(t, GetChannelFingerprintSettings, http.MethodGet, "/api/option/channel_fingerprints", nil, nil, 0)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var read struct {
		Data setting.ChannelFingerprintSettings `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &read))
	assert.False(t, read.Data.Enabled)
	assert.Equal(t, 24, read.Data.IntervalHours)
	assert.Equal(t, 1, read.Data.Concurrency)

	invalid := performFingerprintRequest(t, UpdateChannelFingerprintSettings, http.MethodPut, "/api/option/channel_fingerprints", nil,
		map[string]any{"enabled": true, "interval_hours": 6, "concurrency": 1}, 0)
	assert.Equal(t, http.StatusBadRequest, invalid.Code)

	valid := performFingerprintRequest(t, UpdateChannelFingerprintSettings, http.MethodPut, "/api/option/channel_fingerprints", nil,
		map[string]any{"enabled": true, "interval_hours": 12, "concurrency": 2,
			"whitelist": []map[string]any{{"channel_id": 3, "model_name": "m"}}}, 1)
	require.Equal(t, http.StatusOK, valid.Code, valid.Body.String())
	stored, err := setting.ParseChannelFingerprintSettings(currentOptionValue(setting.ChannelFingerprintOptionKey))
	require.NoError(t, err)
	assert.True(t, stored.Enabled)
	assert.Equal(t, 12, stored.IntervalHours)
	assert.True(t, setting.ChannelFingerprintWhitelisted(stored, 3, "m"))
	// The document is persisted through the ordinary option write, so a restart
	// reloads it instead of the startup default.
	var persisted model.Option
	require.NoError(t, model.DB.Where(map[string]any{"key": setting.ChannelFingerprintOptionKey}).First(&persisted).Error)
	persistedSettings, err := setting.ParseChannelFingerprintSettings(persisted.Value)
	require.NoError(t, err)
	assert.True(t, persistedSettings.Enabled)
	assert.Equal(t, 12, persistedSettings.IntervalHours)
	assert.Equal(t, 2, persistedSettings.Concurrency)
	assert.True(t, setting.ChannelFingerprintWhitelisted(persistedSettings, 3, "m"))
}

// setupChannelRequestUser creates one user in an explicit group so group
// authorization is testable. The channel fixture already provides the database
// and option state, so this only adds the account.
func setupChannelRequestUser(t *testing.T, group string) int {
	t.Helper()
	user := &model.User{
		Username: "fingerprint-" + group + "-" + common.GetUUID()[:8], Password: "placeholder",
		Group: group, Status: common.UserStatusEnabled, Role: common.RoleCommonUser,
		AuthVersion: 1, AffCode: "fingerprint-" + group + "-" + common.GetUUID()[:8],
	}
	require.NoError(t, model.DB.Create(user).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(&model.User{}, user.Id).Error) })
	return user.Id
}

// TestChannelFingerprintMappingAllowsSelfMapAndRejectsEffectiveKeyCycle pins the
// two relay-compatibility rules: a self-map is the relay's normal terminal, so a
// detected B corrected to B->B must be allowed, while a channel edge that closes
// a real loop behind a Key's own replace map must be refused.
func TestChannelFingerprintMappingAllowsSelfMapAndRejectsEffectiveKeyCycle(t *testing.T) {
	// A self-map is the relay's normal terminal, so correcting the detected B to
	// B->B is accepted.
	t.Run("a self-map is the terminal hop", func(t *testing.T) {
		channel, _ := mismatchFingerprintFixture(t, "selfmap-requested", "selfmap-detected",
			`{"selfmap-requested":"selfmap-detected"}`)
		params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
		preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
			map[string]any{"model": "selfmap-requested"}, 0)
		require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
		var previewResponse struct {
			Data fingerprintMappingPreview `json:"data"`
		}
		require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &previewResponse))
		assert.Equal(t, "selfmap-detected", previewResponse.Data.ModelMapping["selfmap-detected"])
	})

	// A replace-mode Key never reads the channel map. The correction is written at
	// channel level, so the measured Key would keep sending the detected name
	// straight upstream; the preview must refuse instead of promising a route that
	// Key does not take.
	t.Run("a replace key shadows the promised target", func(t *testing.T) {
		channel := fingerprintMismatchChannel(t, "shadow-requested",
			`{"shadow-requested":"shadow-upstream"}`, "sk-shadow-one\nsk-shadow-two")
		setFingerprintKeyMapping(t, channel.Id, 0, `{"shadow-requested":"shadow-upstream"}`, model.KeyModelMappingReplace)
		measureFingerprintMismatch(t, channel.Id, "shadow-requested", "shadow-detected")
		params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
		preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
			map[string]any{"model": "shadow-requested"}, 0)
		assert.Equal(t, http.StatusConflict, preview.Code, preview.Body.String())
		assert.Contains(t, preview.Body.String(), "overrides this correction")
		unchanged, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.NotContains(t, unchanged.GetModelMapping(), "shadow-detected", "nothing was committed")
	})
}

// TestChannelFingerprintMappingRejectsSupersededSnapshotRevision pins the CAS
// fence: a newer measurement of the same pair must not let an older preview
// commit against the replaced run.
func TestChannelFingerprintMappingRejectsSupersededSnapshotRevision(t *testing.T) {
	channel, _ := mismatchFingerprintFixture(t, "cas-requested", "cas-detected",
		`{"cas-requested":"cas-upstream"}`)
	params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
		map[string]any{"model": "cas-requested"}, 0)
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	var previewResponse struct {
		Data fingerprintMappingPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &previewResponse))

	// Another run replaces the pair while the administrator still holds the
	// preview.
	measureFingerprintMismatch(t, channel.Id, "cas-requested", "cas-detected")
	applied := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
		map[string]any{"model": "cas-requested", "revision": previewResponse.Data.Revision}, 0)
	assert.Equal(t, http.StatusConflict, applied.Code, applied.Body.String())
	unchanged, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.NotContains(t, unchanged.GetModelMapping(), "cas-detected", "the superseded preview committed nothing")
}

// TestChannelFingerprintSchedulerGating pins that the leased handler exists with
// the frozen type, is off until enabled with a whitelist, follows 12/24h, and
// only runs on the master node.
func TestChannelFingerprintSchedulerGating(t *testing.T) {
	// The gate reads and rewrites the stored document through the option map.
	initializeFingerprintOptionMap(t)
	previousMaster := common.IsMasterNode
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	common.IsMasterNode = true
	handler := channelFingerprintHandler{}
	assert.Equal(t, model.SystemTaskTypeChannelFingerprint, handler.Type())
	assert.NotNil(t, handler.NewPayload())

	// Startup document: disabled, so a fresh or upgraded deployment schedules
	// nothing until a root opts in.
	service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON())
	assert.False(t, handler.Enabled(), "scheduling is off by default")
	assert.Equal(t, 24*time.Hour, handler.Interval())

	// Enabled without a whitelist still schedules nothing.
	service.SetChannelFingerprintSettingsJSON(`{"enabled":true,"interval_hours":12,"concurrency":2,"whitelist":[]}`)
	assert.False(t, handler.Enabled(), "an empty whitelist must not spend quota")
	assert.Equal(t, 12*time.Hour, handler.Interval())

	service.SetChannelFingerprintSettingsJSON(`{"enabled":true,"interval_hours":12,"concurrency":2,"whitelist":[{"channel_id":3,"model_name":"m"}]}`)
	assert.True(t, handler.Enabled())

	common.IsMasterNode = false
	assert.False(t, handler.Enabled(), "only the master node runs the scheduled pass")

	// A malformed document fails closed instead of scheduling with guesses.
	common.IsMasterNode = true
	service.SetChannelFingerprintSettingsJSON("{")
	assert.False(t, handler.Enabled())
	assert.Equal(t, 24*time.Hour, handler.Interval())
}

func TestChannelFingerprintRecheckReturnsRemoteRun(t *testing.T) {
	const name = "remote-model"
	channel := fingerprintMismatchChannel(t, name, "")
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	// Only a database claim exists here, as on a gateway other than the owner.
	first, err := model.BeginChannelModelFingerprintRun(t.Context(), channel.Id, name, allocation, model.ChannelModelFingerprintSourceUpstream, "remote-job")
	require.NoError(t, err)
	w := performFingerprintRequest(t, RecheckChannelModelFingerprint, http.MethodPost,
		fmt.Sprintf("/api/channel/%d/fingerprint/recheck", channel.Id), gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}, gin.H{"model": name}, 1)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var result struct {
		Success bool              `json:"success"`
		Data    map[string]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	require.True(t, result.Success)
	assert.Equal(t, map[string]string{"job_id": first.JobID, "model_name": name, "status": "running"}, result.Data)
	current, err := model.GetChannelModelFingerprint(t.Context(), channel.Id, name)
	require.NoError(t, err)
	assert.Equal(t, first.RunID, current.RunID)

	poll := func(channelID int, jobID string) *httptest.ResponseRecorder {
		return performFingerprintRequest(t, GetChannelFingerprint, http.MethodGet,
			fmt.Sprintf("/api/channel/%d/fingerprint/%s", channelID, jobID),
			gin.Params{{Key: "id", Value: fmt.Sprint(channelID)}, {Key: "job_id", Value: jobID}}, nil, 1)
	}
	assert.Equal(t, http.StatusNotFound, poll(channel.Id+1, first.JobID).Code)
	assert.Equal(t, http.StatusNotFound, poll(channel.Id, "REMOTE-JOB").Code)
	assert.Equal(t, http.StatusNotFound, performFingerprintRequest(t, CancelChannelFingerprint, http.MethodPost,
		fmt.Sprintf("/api/channel/%d/fingerprint/%s/cancel", channel.Id, first.JobID),
		gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}, {Key: "job_id", Value: first.JobID}}, nil, 1).Code)
	for _, state := range []string{model.ChannelModelFingerprintRunning, model.ChannelModelFingerprintCompleted} {
		if state == model.ChannelModelFingerprintCompleted {
			current.Status = state
			updated, err := model.CompleteChannelModelFingerprintRun(t.Context(), first.PairKey, first.RunID, first.ConfigurationDigest, *current)
			require.NoError(t, err)
			require.True(t, updated)
		}
		read := poll(channel.Id, first.JobID)
		require.Equal(t, http.StatusOK, read.Code, read.Body.String())
		var response struct {
			Success bool                   `json:"success"`
			Data    service.FingerprintJob `json:"data"`
		}
		require.NoError(t, common.Unmarshal(read.Body.Bytes(), &response))
		require.True(t, response.Success)
		assert.Equal(t, first.JobID, response.Data.ID)
		assert.Equal(t, channel.Id, response.Data.ChannelID)
		assert.Equal(t, name, response.Data.Model)
		assert.Equal(t, state, response.Data.State)
	}
	require.NoError(t, model.DB.Model(first).UpdateColumn("updated_at", common.GetTimestamp()-31*60).Error)
	assert.Equal(t, http.StatusNotFound, poll(channel.Id, first.JobID).Code)
	second, err := model.BeginChannelModelFingerprintRun(t.Context(), channel.Id, name, allocation, model.ChannelModelFingerprintSourceUpstream, "second-job")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, poll(channel.Id, first.JobID).Code)
	require.NoError(t, model.DB.Model(second).UpdateColumn("sampled_at", common.GetTimestamp()-model.ChannelModelFingerprintRunLeaseSeconds).Error)
	assert.Equal(t, http.StatusNotFound, poll(channel.Id, second.JobID).Code)
}
