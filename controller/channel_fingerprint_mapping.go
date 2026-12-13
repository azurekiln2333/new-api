package controller

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type fingerprintMappingPreview struct {
	Revision               string            `json:"revision"`
	ModelName              string            `json:"model_name"`
	DetectedModel          string            `json:"detected_model"`
	EffectiveUpstreamModel string            `json:"effective_upstream_model"`
	PreviousTarget         *string           `json:"previous_target"`
	OverwriteRequired      bool              `json:"overwrite_required"`
	RemoveRequested        bool              `json:"remove_requested"`
	Models                 []string          `json:"models"`
	ModelMapping           map[string]string `json:"model_mapping"`
}

type fingerprintMappingRequest struct {
	Model            string `json:"model"`
	Revision         string `json:"revision,omitempty"`
	RemoveRequested  *bool  `json:"remove_requested,omitempty"`
	ConfirmOverwrite bool   `json:"confirm_overwrite,omitempty"`
}

// fingerprintMappingPlan validates one correction against the current snapshot
// and channel configuration. A sample measured under another provider address,
// mapping or allocation is not a usable correction source, so it is rejected
// before any target is planned. It never mutates anything.
func fingerprintMappingPlan(channel *model.Channel, snapshot *model.ChannelModelFingerprint, request fingerprintMappingRequest) (fingerprintMappingPreview, error) {
	detected := strings.TrimSpace(snapshot.TopMatchedModel)
	if snapshot.Status != model.ChannelModelFingerprintCompleted || detected == "" {
		return fingerprintMappingPreview{}, errors.New("a completed fingerprint with a detected model is required")
	}
	if !snapshot.IsRoutedMismatch || detected == snapshot.ModelName {
		// Only a detected reference model that differs from the requested one is
		// a routing correction; a consistent measurement needs no mapping.
		return fingerprintMappingPreview{}, errors.New("the measured model is not a routing mismatch")
	}
	if !channel.CurrentSnapshotIsValid(snapshot) {
		// The stored percentage belongs to the configuration it was measured
		// under. A changed address, mapping, scope or Key makes it stale.
		return fingerprintMappingPreview{}, model.ErrChannelModelFingerprintStale
	}
	mapping, err := parsedChannelModelMapping(channel)
	if err != nil {
		return fingerprintMappingPreview{}, err
	}
	detectedMapping := map[string]string{}
	maps.Copy(detectedMapping, mapping)
	previous, hadPrevious := detectedMapping[detected]
	detectedMapping[detected] = snapshot.EffectiveUpstreamModel
	if err := fingerprintMappingHasCycle(channel, detectedMapping); err != nil {
		return fingerprintMappingPreview{}, err
	}
	if err := fingerprintEffectiveKeyMappingsHaveCycle(channel, detectedMapping); err != nil {
		return fingerprintMappingPreview{}, err
	}
	// The correction is written at channel level, so it only delivers the promised
	// target through a Key whose own mapping lets the channel edge apply. A
	// replace-mode Key never reads the channel map, and an overlay Key can shadow
	// this source, so the measured Key would keep sending the detected name
	// directly. Evaluate the candidate channel, not the current one, and refuse
	// instead of promising a route that Key does not take.
	candidateChannel := *channel
	candidateMapping, err := common.Marshal(detectedMapping)
	if err != nil {
		return fingerprintMappingPreview{}, errors.New("the channel model mapping is invalid")
	}
	candidateChannel.ModelMapping = common.GetPointer(string(candidateMapping))
	if !candidateChannel.FingerprintKeyResolvesModel(snapshot.KeyEntryID, detected, snapshot.EffectiveUpstreamModel) {
		return fingerprintMappingPreview{}, errors.New("the measured key mapping overrides this correction; update the key mapping first")
	}
	removeRequested := true
	if request.RemoveRequested != nil {
		removeRequested = *request.RemoveRequested
	}
	models := channel.GetModels()
	if !containsExactModel(models, detected) {
		models = append(append([]string(nil), models...), detected)
	}
	if removeRequested {
		models = deleteExactModel(models, snapshot.ModelName)
	}
	preview := fingerprintMappingPreview{
		ModelName: snapshot.ModelName, DetectedModel: detected,
		EffectiveUpstreamModel: snapshot.EffectiveUpstreamModel,
		OverwriteRequired:      hadPrevious, RemoveRequested: removeRequested,
		Models: models, ModelMapping: detectedMapping,
	}
	if hadPrevious {
		preview.PreviousTarget = common.GetPointer(previous)
	}
	preview.Revision, err = fingerprintMappingRevision(channel, snapshot, preview, removeRequested)
	if err != nil {
		return fingerprintMappingPreview{}, err
	}
	return preview, nil
}

// fingerprintMappingHasCycle walks every edge source of one effective map with
// the host resolver. That resolver repeats the relay's per-hop base-name
// fallback, so a loop such as gpt-4.0 -> gpt-4.1@effort:high -> gpt-4.0 is
// detected even though the raw edge dictionary has no direct back-edge. A
// self-map stays the relay's normal terminal. Every cycle node owns an outgoing
// edge, so checking each key of the map visits every chain.
func fingerprintMappingHasCycle(channel *model.Channel, mapping map[string]string) error {
	mappingText := "{}"
	if len(mapping) > 0 {
		encoded, err := common.Marshal(mapping)
		if err != nil {
			return errors.New("the model mapping is invalid")
		}
		mappingText = string(encoded)
	}
	candidate := *channel
	candidate.ModelMapping = common.GetPointer(mappingText)
	for source := range mapping {
		if _, ok := candidate.RoutingUpstreamModelName(source); !ok {
			return errors.New("model_mapping_contains_cycle")
		}
	}
	return nil
}

// fingerprintEffectiveKeyMappingsHaveCycle rejects a channel mapping that would
// introduce a real cycle in the effective map of any Key. Inherit keys use the
// channel map directly; overlay and replace keys merge it with their own edges,
// so checking only the channel map would miss A->B->A formed after merging.
func fingerprintEffectiveKeyMappingsHaveCycle(channel *model.Channel, channelMapping map[string]string) error {
	encoded, err := common.Marshal(channelMapping)
	if err != nil {
		return errors.New("the channel model mapping is invalid")
	}
	candidate := *channel
	candidate.ModelMapping = common.GetPointer(string(encoded))
	if err := fingerprintMappingHasCycle(&candidate, channelMapping); err != nil {
		return err
	}
	for position := range candidate.GetKeys() {
		effective, err := candidate.GetModelMappingForKey(position)
		if err != nil {
			return errors.New("the Key model mapping is invalid")
		}
		resolved := map[string]string{}
		if strings.TrimSpace(effective) != "" && effective != "{}" {
			if common.UnmarshalJsonStr(effective, &resolved) != nil {
				return errors.New("the Key model mapping is invalid")
			}
		}
		// Resolve the merged map that this Key would actually dispatch with; the
		// channel-only map is not enough for inherit with a per-Key overlay.
		if err := fingerprintMappingHasCycle(&candidate, resolved); err != nil {
			return err
		}
	}
	return nil
}

func parsedChannelModelMapping(channel *model.Channel) (map[string]string, error) {
	mapping := map[string]string{}
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw != "" {
		if err := common.UnmarshalJsonStr(raw, &mapping); err != nil || mapping == nil {
			return nil, errors.New("the channel model mapping is invalid")
		}
	}
	return mapping, nil
}

func containsExactModel(models []string, name string) bool {
	for _, item := range models {
		if strings.TrimSpace(item) == name {
			return true
		}
	}
	return false
}

func deleteExactModel(models []string, name string) []string {
	result := make([]string, 0, len(models))
	for _, item := range models {
		if strings.TrimSpace(item) == name {
			continue
		}
		result = append(result, item)
	}
	return result
}

// PreviewChannelFingerprintMapping returns the exact change without saving it.
func PreviewChannelFingerprintMapping(c *gin.Context) {
	channelID, request, ok := fingerprintMappingContext(c)
	if !ok {
		return
	}
	channel, snapshot, err := fingerprintMappingSnapshot(c.Request.Context(), channelID, request.Model)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, err)
		return
	}
	preview, err := fingerprintMappingPlan(channel, snapshot, request)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusConflict, err)
		return
	}
	common.ApiSuccess(c, preview)
}

// ApplyChannelFingerprintMapping commits the correction atomically with its
// models, abilities and secret-free audit record. A stale revision, an
// unconfirmed overwrite or a cycle is rejected without mutating the channel.
func ApplyChannelFingerprintMapping(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	channelID, request, ok := fingerprintMappingContext(c)
	if !ok {
		return
	}
	if strings.TrimSpace(request.Revision) == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid parameters"))
		return
	}
	// Preview against the current state first: it reports the concrete conflict
	// (no snapshot, not a mismatch, cycle) instead of a generic stale revision.
	channel, snapshot, err := fingerprintMappingSnapshot(c.Request.Context(), channelID, request.Model)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, err)
		return
	}
	preview, err := fingerprintMappingPlan(channel, snapshot, request)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusConflict, err)
		return
	}
	if preview.Revision != request.Revision {
		common.ApiErrorStatus(c, http.StatusConflict, model.ErrChannelModelFingerprintStale)
		return
	}
	if preview.OverwriteRequired && !request.ConfirmOverwrite {
		common.ApiErrorStatus(c, http.StatusConflict, errors.New("the detected model already has a mapping; confirm the overwrite"))
		return
	}
	requestedRevision := request.Revision
	actor := snapshotChannelAuditActor(c)
	stalePairModel := snapshot.ModelName
	var committed fingerprintMappingPreview
	var planErr error
	_, err = model.UpdateChannelConfigAtomic(channelID, model.ChannelConfigEdit{
		Apply: func(_ *model.Channel, stored *model.Channel) error {
			if planErr != nil {
				return planErr
			}
			mappingText, err := common.Marshal(committed.ModelMapping)
			if err != nil {
				return err
			}
			stored.ModelMapping = common.GetPointer(string(mappingText))
			stored.Models = strings.Join(committed.Models, ",")
			return nil
		},
		EditKeys: func(tx *gorm.DB, stored *model.Channel) error {
			// Rebuild the plan against the locked row and the locked snapshot. The
			// outer preview only carries the client's revision fence; the committed
			// change always comes from this read, so an interleaved mapping edit or
			// a replaced overwritten target cannot be silently discarded.
			lockedSnapshot, err := model.GetChannelModelFingerprintTx(tx, channelID, request.Model)
			if err != nil {
				planErr = model.ErrChannelModelFingerprintStale
				return planErr
			}
			lockedPreview, err := fingerprintMappingPlan(stored, lockedSnapshot, request)
			if err != nil {
				planErr = err
				return err
			}
			if lockedPreview.Revision != requestedRevision {
				planErr = model.ErrChannelModelFingerprintStale
				return planErr
			}
			if lockedPreview.OverwriteRequired && !request.ConfirmOverwrite {
				planErr = errors.New("the detected model already has a mapping; confirm the overwrite")
				return planErr
			}
			committed = lockedPreview
			// The corrected pair is invalidated in the same transaction: its old
			// percentage must never be reassigned to the new mapping.
			return model.InvalidateChannelModelFingerprintPairTx(tx, channelID, stalePairModel)
		},
		Prepare: func(*model.Channel) (model.AuditEventDraft, error) {
			// The audit names the action, the snapshot revision and the changed
			// fields only. Mapping values, credentials and probe text never leave.
			return actor.draft("channel.update", map[string]any{
				"id": channelID, "subtype": "fingerprint_mapping",
				"snapshot_revision": snapshot.RunID,
				"changed_fields":    []string{"models", "model_mapping"},
			}, true), nil
		},
	})
	if err != nil {
		status := http.StatusConflict
		if !errors.Is(err, model.ErrChannelModelFingerprintStale) {
			status = http.StatusBadRequest
		}
		common.ApiErrorStatus(c, status, err)
		return
	}
	common.ApiSuccess(c, committed)
}

func fingerprintMappingContext(c *gin.Context) (int, fingerprintMappingRequest, bool) {
	channelID, err := strconv.Atoi(c.Param("id"))
	if err != nil || channelID <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid channel ID"))
		return 0, fingerprintMappingRequest{}, false
	}
	var request fingerprintMappingRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid parameters"))
		return 0, fingerprintMappingRequest{}, false
	}
	request.Model = strings.TrimSpace(request.Model)
	if request.Model == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("a model is required"))
		return 0, fingerprintMappingRequest{}, false
	}
	return channelID, request, true
}

func fingerprintMappingSnapshot(ctx context.Context, channelID int, modelName string) (*model.Channel, *model.ChannelModelFingerprint, error) {
	channel, err := model.ReadChannelKeyEntriesSnapshot(ctx, channelID)
	if err != nil {
		return nil, nil, err
	}
	snapshot, err := model.GetChannelModelFingerprint(ctx, channelID, modelName)
	if err != nil {
		return nil, nil, err
	}
	return channel, snapshot, nil
}

// fingerprintMappingRevision binds the exact latest snapshot, channel
// configuration and target choice. Any change between preview and apply makes
// the revision differ, so a stale plan cannot commit.
func fingerprintMappingRevision(channel *model.Channel, snapshot *model.ChannelModelFingerprint, preview fingerprintMappingPreview, removeRequested bool) (string, error) {
	return model.ChannelFingerprintMappingRevision(channel, snapshot, preview.DetectedModel, preview.Models, preview.ModelMapping, removeRequested)
}
