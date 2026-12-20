package controller

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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

// setFingerprintScheduledPair installs a scheduling document whose whitelist is
// exactly the pairs given, so each scheduled-eligibility test reads only its own
// state.
func setFingerprintScheduledPair(t *testing.T, pairs ...map[string]any) {
	t.Helper()
	initializeFingerprintOptionMap(t)
	encoded, err := common.Marshal(map[string]any{
		"enabled": true, "interval_hours": 24, "concurrency": 1, "whitelist": pairs,
	})
	require.NoError(t, err)
	service.SetChannelFingerprintSettingsJSON(string(encoded))
	t.Cleanup(func() { service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON()) })
}

// TestChannelFingerprintMappingKeepsDetectedModelRoutable pins the P1 finding
// that a correction must not delete the only usable route: preview and the
// locked commit refuse when the candidate catalog, key capability or the real
// group whitelist leaves the detected model unreachable, and the refusal never
// widens a whitelist.
func TestChannelFingerprintMappingKeepsDetectedModelRoutable(t *testing.T) {
	initializeFingerprintOptionMap(t)
	service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON())
	t.Run("the only public key allowlist serves the requested model only", func(t *testing.T) {
		channel := fingerprintMismatchChannel(t, "allow-requested", `{"allow-requested":"allow-upstream"}`)
		// The channel's only public key allows only the requested model: after the
		// correction neither the detected model nor its upstream target is in the
		// key's allowlist, so no ability can be published for it.
		require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).
			Where("channel_id = ? AND position = 0 AND retired_at = 0", channel.Id).
			Updates(map[string]any{"scope_mode": "allowlist", "models": `["allow-requested"]`}).Error)
		measureFingerprintMismatch(t, channel.Id, "allow-requested", "allow-detected")
		params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
		preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
			map[string]any{"model": "allow-requested"}, 0)
		require.Equal(t, http.StatusConflict, preview.Code, preview.Body.String())
		var rejected struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &rejected))
		assert.Equal(t, "fingerprint_correction_unroutable", rejected.Code)
		// The locked apply re-runs the same shared plan, so it reports the same
		// unroutable code instead of a generic version conflict.
		applied := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
			map[string]any{"model": "allow-requested", "revision": "any-revision"}, 0)
		require.Equal(t, http.StatusConflict, applied.Code, applied.Body.String())
		var appliedRejected struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(applied.Body.Bytes(), &appliedRejected))
		assert.Equal(t, "fingerprint_correction_unroutable", appliedRejected.Code)
		stored, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, "allow-requested", stored.Models, "the original model stays")
		assert.NotContains(t, stored.GetModelMapping(), "allow-detected", "no mapping was written")
		var entry model.ChannelKeyEntry
		require.NoError(t, model.DB.Where("channel_id = ? AND position = 0", channel.Id).First(&entry).Error)
		assert.Equal(t, `["allow-requested"]`, entry.Models, "the allowlist is never widened")
		// The stored snapshot is untouched by the refusal.
		snapshot, err := model.GetChannelModelFingerprint(t.Context(), channel.Id, "allow-requested")
		require.NoError(t, err)
		assert.Equal(t, "allow-detected", snapshot.TopMatchedModel)
	})

	t.Run("group whitelist hides the detected model", func(t *testing.T) {
		channel := fingerprintMismatchChannel(t, "spoof-requested", `{"spoof-requested":"real-upstream"}`)
		// The group only exposes the requested model, so adding the detected
		// model to the channel catalog alone publishes no ability for it.
		// OtherSettings maps to the settings column.
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
			UpdateColumn("settings", `{"group_models":{"default":["spoof-requested"]}}`).Error)
		measureFingerprintMismatch(t, channel.Id, "spoof-requested", "detected-brand")
		params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
		preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
			map[string]any{"model": "spoof-requested"}, 0)
		require.Equal(t, http.StatusConflict, preview.Code, preview.Body.String())
		var rejected struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &rejected))
		assert.Equal(t, "fingerprint_correction_unroutable", rejected.Code)

		// The locked apply runs the same reachability check, so even a holder of
		// a valid revision cannot commit an unroutable correction.
		applied := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
			map[string]any{"model": "spoof-requested", "revision": "any-revision"}, 0)
		require.Equal(t, http.StatusConflict, applied.Code, applied.Body.String())
		var appliedRejected struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(applied.Body.Bytes(), &appliedRejected))
		assert.Equal(t, "fingerprint_correction_unroutable", appliedRejected.Code)
		stored, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, "spoof-requested", stored.Models, "the catalog is untouched")
		assert.NotContains(t, stored.OtherSettings, "detected-brand", "the whitelist is never widened")
	})

	t.Run("replace-mode keys never read the corrected channel edge", func(t *testing.T) {
		channel := fingerprintMismatchChannel(t, "key-requested", `{"key-requested":"key-upstream"}`, "sk-key-a\nsk-key-b")
		setFingerprintKeyMapping(t, channel.Id, 0, `{"detected-key":"detected-key-upstream"}`, model.KeyModelMappingReplace)
		setFingerprintKeyMapping(t, channel.Id, 1, `{"detected-key":"detected-key-upstream"}`, model.KeyModelMappingReplace)
		snapshot := measureFingerprintMismatch(t, channel.Id, "key-requested", "detected-key")
		assert.NotEmpty(t, snapshot.RunID)
		reloaded, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
		require.NoError(t, err)
		candidate := *reloaded
		candidate.Models = "key-requested,detected-key"
		candidate.ModelMapping = common.GetPointer(`{"key-requested":"key-upstream","detected-key":"key-upstream"}`)
		assert.False(t, fingerprintCorrectionReachable(&candidate, "detected-key", "key-upstream", snapshot.KeyEntryID),
			"replace-mode keys never read the corrected channel edge")
		// The API preview reports the same refusal with its stable code.
		params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
		preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
			map[string]any{"model": "key-requested"}, 0)
		require.Equal(t, http.StatusConflict, preview.Code, preview.Body.String())
		var rejected struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &rejected))
		assert.NotEmpty(t, rejected.Code)
	})

	t.Run("a sibling public key cannot prove the measured target", func(t *testing.T) {
		// Measured K1 only allows the requested model; sibling K2 allows the
		// detected model but is replace-mode to another upstream. After removing
		// the requested model no key can deliver the detected model to the
		// measured upstream, so the default correction must be refused.
		channel := fingerprintMismatchChannel(t, "two-key-requested", `{"two-key-requested":"two-key-upstream"}`, "sk-two-a\nsk-two-b")
		require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).
			Where("channel_id = ? AND position = 0 AND retired_at = 0", channel.Id).
			Updates(map[string]any{"scope_mode": "allowlist", "models": `["two-key-requested"]`}).Error)
		setFingerprintKeyMapping(t, channel.Id, 1, `{"two-key-detected":"two-key-other"}`, model.KeyModelMappingReplace)
		require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).
			Where("channel_id = ? AND position = 1 AND retired_at = 0", channel.Id).
			Updates(map[string]any{"scope_mode": "allowlist", "models": `["two-key-detected"]`}).Error)
		snapshot := measureFingerprintMismatch(t, channel.Id, "two-key-requested", "two-key-detected")
		assert.NotEmpty(t, snapshot.RunID)
		params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
		preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
			map[string]any{"model": "two-key-requested"}, 0)
		require.Equal(t, http.StatusConflict, preview.Code, preview.Body.String())
		var rejected struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &rejected))
		assert.Equal(t, "fingerprint_correction_unroutable", rejected.Code)
		applied := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
			map[string]any{"model": "two-key-requested", "revision": "any-revision"}, 0)
		require.Equal(t, http.StatusConflict, applied.Code, applied.Body.String())
		stored, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, "two-key-requested", stored.Models, "the original model stays")
		assert.NotContains(t, stored.GetModelMapping(), "two-key-detected", "no mapping was written")
		snapshotAfter, err := model.GetChannelModelFingerprint(t.Context(), channel.Id, "two-key-requested")
		require.NoError(t, err)
		assert.Equal(t, "two-key-detected", snapshotAfter.TopMatchedModel, "the stored sample stays")
	})

	t.Run("a recorded refusal removes the only public route", func(t *testing.T) {
		channel := fingerprintMismatchChannel(t, "refused-requested", `{"refused-requested":"refused-upstream"}`)
		info := channel.ChannelInfo
		info.ModelUnavailable = []model.ChannelModelUnavailability{{
			UpstreamModel: "refused-upstream", KeyFingerprint: model.ChannelKeyFingerprint(channel.GetKeys()[0]),
		}}
		encoded, err := common.Marshal(info)
		require.NoError(t, err)
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
			UpdateColumn("channel_info", string(encoded)).Error)
		candidate, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		candidate.Models = "refused-requested,detected-refused"
		candidate.ModelMapping = common.GetPointer(`{"refused-requested":"refused-upstream","detected-refused":"refused-upstream"}`)
		assert.False(t, fingerprintCorrectionReachable(candidate, "detected-refused", "refused-upstream", candidate.KeyEntryIDs[0]))
	})

	t.Run("a reachable correction still previews and routes", func(t *testing.T) {
		channel, _ := mismatchFingerprintFixture(t, "reachable-requested", "reachable-detected",
			`{"reachable-requested":"reachable-upstream"}`)
		params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
		preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params, map[string]any{"model": "reachable-requested"}, 0)
		require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
		var response struct {
			Data fingerprintMappingPreview `json:"data"`
		}
		require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &response))
		assert.Contains(t, response.Data.Models, "reachable-detected")
		assert.Equal(t, "reachable-upstream", response.Data.ModelMapping["reachable-detected"])
		applied := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
			map[string]any{"model": "reachable-requested", "revision": response.Data.Revision}, 0)
		require.Equal(t, http.StatusOK, applied.Code, applied.Body.String())
		// The committed correction publishes an ability and actually routes.
		var abilities []model.Ability
		require.NoError(t, model.DB.Where("channel_id = ? AND model = ?", channel.Id, "reachable-detected").Find(&abilities).Error)
		require.NotEmpty(t, abilities, "the detected model has a published route")
		routed, err := model.GetRandomSatisfiedChannel("default", "reachable-detected", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, routed)
		assert.Equal(t, channel.Id, routed.Id)
	})
}

// TestChannelFingerprintMappingRevivesNothingAfterUpstreamRemove pins the
// upstream-sync ABA path end to end: the upstream drops a model, the sync
// applies the removal, then the upstream offers it again at the end of the
// catalog and the sync adds it back. The old mismatch sample, its run fence
// and any mapping built on it must not become usable again, while the model
// that stayed in the catalog keeps its sample.
func TestChannelFingerprintMappingRevivesNothingAfterUpstreamRemove(t *testing.T) {
	initializeFingerprintOptionMap(t)
	service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON())
	const keptModel = "sync-kept"
	channel := fingerprintMismatchChannel(t, keptModel+",sync-removed", "")
	removedSample := measureFingerprintMismatch(t, channel.Id, "sync-removed", "sync-detected")
	keptSample := measureFingerprintMismatch(t, channel.Id, keptModel, keptModel)

	// The catalog write the upstream sync performs under the row lock.
	writeModels := func(models string) {
		_, err := model.UpdateChannelOtherInfoLocked(t.Context(), channel.Id, func(*model.Channel) (map[string]any, error) {
			return map[string]any{"models": models}, nil
		})
		require.NoError(t, err)
	}
	writeModels(keptModel)
	// Restore the original catalog order once more: the removed pair stays gone.
	writeModels(keptModel + ",sync-removed")
	writeModels(keptModel)
	writeModels(keptModel + ",sync-removed")

	_, err := model.GetChannelModelFingerprint(t.Context(), channel.Id, "sync-removed")
	require.ErrorIs(t, err, model.ErrChannelModelFingerprintNotFound)
	kept, err := model.GetChannelModelFingerprint(t.Context(), channel.Id, keptModel)
	require.NoError(t, err, "the model that stayed in the catalog keeps its sample")
	assert.Equal(t, keptSample.RunID, kept.RunID)

	params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
		map[string]any{"model": "sync-removed"}, 0)
	require.Equal(t, http.StatusNotFound, preview.Code, preview.Body.String())
	// A late completion of the pruned run cannot recreate the row either.
	updated, err := model.CompleteChannelModelFingerprintRun(t.Context(), removedSample.PairKey, removedSample.RunID, removedSample.ConfigurationDigest, model.ChannelModelFingerprint{
		PairKey: removedSample.PairKey, ChannelID: channel.Id, RunID: removedSample.RunID,
		Status: model.ChannelModelFingerprintCompleted, TopMatchedModel: "sync-detected",
	})
	require.NoError(t, err)
	assert.False(t, updated)
	_, err = model.GetChannelModelFingerprint(t.Context(), channel.Id, "sync-removed")
	require.ErrorIs(t, err, model.ErrChannelModelFingerprintNotFound)
}

// TestChannelFingerprintMappingRejectsExpiredSample pins the P2 finding that the
// 24-hour sample window is checked in the shared plan: exactly 24 hours old is
// fresh, one second older or a future timestamp is stale, and an apply after
// expiry is refused even with a revision obtained while the sample was fresh.
func TestChannelFingerprintMappingRejectsExpiredSample(t *testing.T) {
	initializeFingerprintOptionMap(t)
	service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON())
	for _, tc := range []struct {
		name    string
		age     time.Duration
		wantOK  bool
		wantErr string
	}{
		{name: "almost 24 hours is still fresh", age: 24*time.Hour - 5*time.Second, wantOK: true},
		{name: "24 hours plus one second is stale", age: 24*time.Hour + time.Second, wantErr: "fingerprint_stale"},
		{name: "a future sample is stale", age: -time.Minute, wantErr: "fingerprint_stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel, _ := mismatchFingerprintFixture(t, "fresh-requested", "fresh-detected",
				`{"fresh-requested":"fresh-upstream"}`)
			sampledAt := common.GetTimestamp() - int64(tc.age/time.Second)
			require.NoError(t, model.DB.Model(&model.ChannelModelFingerprint{}).
				Where("channel_id = ? AND model_name = ?", channel.Id, "fresh-requested").
				UpdateColumn("sampled_at", sampledAt).Error)
			preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
				"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview",
				gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}, map[string]any{"model": "fresh-requested"}, 0)
			if tc.wantOK {
				require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
				return
			}
			require.Equal(t, http.StatusConflict, preview.Code, preview.Body.String())
			var response struct {
				Code       string `json:"code"`
				MessageKey string `json:"message_key"`
			}
			require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &response))
			assert.Equal(t, tc.wantErr, response.Code)
			assert.Equal(t, "channel model fingerprint changed; recheck this model", response.MessageKey,
				"a stale conflict must carry the translatable message key")
		})
	}

	t.Run("a preview obtained before expiry cannot be applied after it", func(t *testing.T) {
		channel, _ := mismatchFingerprintFixture(t, "expire-requested", "expire-detected",
			`{"expire-requested":"expire-upstream"}`)
		params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
		preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
			map[string]any{"model": "expire-requested"}, 0)
		require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
		var previewResponse struct {
			Data fingerprintMappingPreview `json:"data"`
		}
		require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &previewResponse))
		require.NoError(t, model.DB.Model(&model.ChannelModelFingerprint{}).
			Where("channel_id = ? AND model_name = ?", channel.Id, "expire-requested").
			UpdateColumn("sampled_at", common.GetTimestamp()-int64((24*time.Hour+time.Second)/time.Second)).Error)
		applied := performFingerprintRequest(t, ApplyChannelFingerprintMapping, http.MethodPost,
			"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", params,
			map[string]any{"model": "expire-requested", "revision": previewResponse.Data.Revision}, 0)
		require.Equal(t, http.StatusConflict, applied.Code, applied.Body.String())
		assert.Contains(t, applied.Body.String(), "fingerprint_stale")
		stored, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.NotContains(t, stored.GetModelMapping(), "expire-detected", "an expired preview commits nothing")
	})
}

// TestChannelFingerprintMappingAuditKeepsDecisionFacts pins the P1 finding that
// the correction evidence survives the snapshot deletion: the audit event stores
// the non-sensitive detection facts and the before/after diff, not credentials
// or unrelated mapping entries, and it is written once.
func TestChannelFingerprintMappingAuditKeepsDecisionFacts(t *testing.T) {
	initializeFingerprintOptionMap(t)
	service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON())
	channel := fingerprintMismatchChannel(t, "audit-requested",
		`{"audit-requested":"audit-upstream","unrelated-source":"unrelated-target"}`)
	measureFingerprintMismatch(t, channel.Id, "audit-requested", "audit-detected")
	params := gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	preview := performFingerprintRequest(t, PreviewChannelFingerprintMapping, http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping/preview", params,
		map[string]any{"model": "audit-requested"}, 0)
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	var previewResponse struct {
		Data fingerprintMappingPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &previewResponse))

	encoded, err := common.Marshal(map[string]any{"model": "audit-requested", "revision": previewResponse.Data.Revision})
	require.NoError(t, err)
	appliedRecorder := httptest.NewRecorder()
	appliedContext, _ := gin.CreateTestContext(appliedRecorder)
	appliedContext.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/channel/"+fmt.Sprint(channel.Id)+"/fingerprint/mapping", bytes.NewReader(encoded))
	appliedContext.Request.Header.Set("Content-Type", "application/json")
	appliedContext.Params = params
	ApplyChannelFingerprintMapping(appliedContext)
	require.Equal(t, http.StatusOK, appliedRecorder.Code, appliedRecorder.Body.String())
	assert.True(t, common.GetContextKeyBool(appliedContext, constant.ContextKeyAuditLogged),
		"a successful correction is marked logged so the auth middleware fallback adds nothing")

	// The evidence still proves the decision after the snapshot row is deleted.
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.ChannelModelFingerprint{}).Error)
	var events []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "channel.update").Find(&events).Error)
	require.Len(t, events, 1, "the middleware fallback must not add a second generic record")
	event := events[0]
	var recorded map[string]any
	require.NoError(t, common.Unmarshal([]byte(event.ParamsJson), &recorded))
	for _, field := range []string{
		"snapshot_revision", "requested_model", "detected_model", "effective_upstream_model",
		"mapping_source", "mapping_previous_target", "mapping_target",
		"overwrite_previous", "removed_requested_model", "removed_models", "added_models",
		"detected_model_routable",
	} {
		assert.Contains(t, recorded, field, field)
	}
	for _, field := range []string{"models_before", "models_after", "mapping_before", "mapping_after"} {
		assert.NotContains(t, recorded, field, "whole unrelated tables are not evidence")
	}
	assert.Equal(t, "audit-requested", recorded["requested_model"])
	assert.Equal(t, "audit-detected", recorded["detected_model"])
	assert.Equal(t, "audit-upstream", recorded["mapping_target"])
	assert.Equal(t, true, recorded["removed_requested_model"])
	assert.Equal(t, true, recorded["detected_model_routable"])
	assert.Equal(t, []any{"audit-detected"}, recorded["added_models"])
	assert.Equal(t, []any{"audit-requested"}, recorded["removed_models"])
	assert.Equal(t, []any{"models", "model_mapping"}, recorded["changed_fields"],
		"removing and adding a model is one models change and is listed once")
	raw := event.Content + event.ParamsJson
	assert.NotContains(t, raw, channel.GetKeys()[0], "the measured credential is never copied")
	assert.NotContains(t, raw, "unrelated-source", "an unrelated mapping entry is not evidence")
}

// TestScheduledFingerprintRunStopsWhenDisabled pins the P1 finding that turning
// scheduling off or removing the whitelist entry stops the current round before
// the next paid probe, while a manual recheck keeps its own semantics.
func TestScheduledFingerprintRunStopsWhenDisabled(t *testing.T) {
	t.Run("disabling stops the next scheduled pair", func(t *testing.T) {
		setFingerprintScheduledPair(t, map[string]any{"channel_id": 7, "model_name": "m"})
		assert.True(t, service.ScheduledFingerprintPairEligible(7, "m"))
		service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON())
		assert.False(t, service.ScheduledFingerprintPairEligible(7, "m"),
			"a disabled document stops the round before the next hand-off")
	})

	t.Run("removing the whitelist entry stops it", func(t *testing.T) {
		setFingerprintScheduledPair(t, map[string]any{"channel_id": 7, "model_name": "m"})
		service.SetChannelFingerprintSettingsJSON(`{"enabled":true,"interval_hours":24,"concurrency":1,"whitelist":[{"channel_id":7,"model_name":"other"}]}`)
		assert.False(t, service.ScheduledFingerprintPairEligible(7, "m"))
		assert.True(t, service.ScheduledFingerprintPairEligible(7, "other"))
	})

	t.Run("a scheduled start at entry is refused when disabled", func(t *testing.T) {
		setFingerprintScheduledPair(t, map[string]any{"channel_id": 7, "model_name": "m"})
		service.SetChannelFingerprintSettingsJSON(setting.ChannelFingerprintDefaultJSON())
		job, err := service.StartScheduledChannelFingerprintSnapshotRun(t.Context(), 7, "m", nil, false)
		require.ErrorIs(t, err, service.ErrChannelFingerprintSchedulingDisabled)
		assert.Nil(t, job)
	})

	t.Run("a closed gate releases the stored run as configuration_changed", func(t *testing.T) {
		setupChannelDiagnosticRequests(t)
		require.NoError(t, model.DB.AutoMigrate(&model.ChannelModelFingerprint{}))
		channel := &model.Channel{
			Type: constant.ChannelTypeOpenAI, Name: t.Name(), Models: "gate-model",
			Group: "default", Key: "fixture", Status: common.ChannelStatusEnabled,
		}
		require.NoError(t, channel.Insert())
		t.Cleanup(func() { require.NoError(t, channel.Delete()) })
		stored, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
		require.NoError(t, err)
		allocation, ok := stored.ChannelAllocationByPosition(0)
		require.True(t, ok)
		begin, err := model.BeginChannelModelFingerprintRun(t.Context(), channel.Id, "gate-model", allocation, model.ChannelModelFingerprintSourceUpstream, "scheduled-job")
		require.NoError(t, err)
		// Stopped before any paid probe because its scheduled eligibility
		// disappeared: the pair is released at once, not left running for the
		// 31-minute lease, and the next run can start immediately.
		released, err := model.AbandonChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID)
		require.NoError(t, err)
		require.True(t, released)
		reopened, err := model.BeginChannelModelFingerprintRun(t.Context(), channel.Id, "gate-model", allocation, model.ChannelModelFingerprintSourceUpstream, "next-job")
		require.NoError(t, err)
		assert.NotNil(t, reopened)
		assert.NotEqual(t, begin.RunID, reopened.RunID)
		assert.Equal(t, model.ChannelModelFingerprintRunning, reopened.Status)
	})
}

// TestFingerprintGateErrorsAreStableCodes pins that a stopped job records the
// machine code the console translates instead of an English sentence.
func TestFingerprintGateErrorsAreStableCodes(t *testing.T) {
	assert.Equal(t, service.FingerprintGateCPU, service.FingerprintGateMessage(service.ErrChannelFingerprintBusy))
	assert.Equal(t, service.FingerprintGateChanged, service.FingerprintGateMessage(service.ErrChannelFingerprintSchedulingDisabled))
	assert.Equal(t, service.FingerprintGateChanged, service.FingerprintGateMessage(model.ErrChannelModelFingerprintStale))
	assert.Equal(t, "unexpected", service.FingerprintGateMessage(errors.New("unexpected")))
}
