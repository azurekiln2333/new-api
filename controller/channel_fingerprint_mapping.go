package controller

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// fingerprintMappingProblems are the fixed, translatable console errors of the
// routing correction. Each carries an English source key of the locale files
// (so the web console can translate it through message_key) plus a stable
// machine code for API callers. No raw mapping text ever enters a message.
var (
	errFingerprintMappingNotCandidate = common.NewMessage("a completed fingerprint with a detected model is required")
	errFingerprintMappingNotMismatch  = common.NewMessage("the measured model is not a routing mismatch")
	errFingerprintMappingInvalid      = common.NewMessage("the channel model mapping is invalid")
	errFingerprintMappingKeyOverrides = common.NewMessage("the measured key mapping overrides this correction; update the key mapping first")
	errFingerprintMappingCycle        = common.NewMessage("this correction would create a model mapping cycle")
	errFingerprintMappingConfirm      = common.NewMessage("the detected model already has a mapping; confirm the overwrite")
	errFingerprintMappingUnroutable   = common.NewMessage("this correction would leave no working route for the detected model")
)

// fingerprintMappingCode returns the stable machine code for one correction
// failure, so a client can branch on the reason without parsing English text.
func fingerprintMappingCode(err error) string {
	switch {
	case errors.Is(err, model.ErrChannelModelFingerprintStale):
		return "fingerprint_stale"
	case errors.Is(err, errFingerprintMappingNotCandidate):
		return "fingerprint_not_candidate"
	case errors.Is(err, errFingerprintMappingNotMismatch):
		return "fingerprint_not_mismatch"
	case errors.Is(err, errFingerprintMappingKeyOverrides):
		return "fingerprint_key_override"
	case errors.Is(err, errFingerprintMappingCycle):
		return "model_mapping_contains_cycle"
	case errors.Is(err, errFingerprintMappingConfirm):
		return "fingerprint_overwrite_unconfirmed"
	case errors.Is(err, errFingerprintMappingUnroutable):
		return "fingerprint_correction_unroutable"
	case errors.Is(err, errFingerprintMappingInvalid):
		return "fingerprint_mapping_invalid"
	default:
		return "fingerprint_mapping_error"
	}
}

func fingerprintMappingConflict(c *gin.Context, err error) {
	code := fingerprintMappingCode(err)
	if errors.Is(err, model.ErrChannelModelFingerprintStale) {
		// The stale sentinel is a plain error from the model package; wrap it in
		// a web message so the console has a message_key to translate.
		err = common.NewMessage("channel model fingerprint changed; recheck this model")
	}
	common.ApiErrorStatus(c, http.StatusConflict, err, gin.H{"code": code})
}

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
	// keyEntryID is the measured public Key allocation the correction was
	// planned for; it is not serialized and only drives reachability checks.
	keyEntryID int64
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
		return fingerprintMappingPreview{}, errFingerprintMappingNotCandidate
	}
	if !snapshot.IsRoutedMismatch || detected == snapshot.ModelName {
		// Only a detected reference model that differs from the requested one is
		// a routing correction; a consistent measurement needs no mapping.
		return fingerprintMappingPreview{}, errFingerprintMappingNotMismatch
	}
	// The stored percentage belongs to the configuration it was measured under
	// and to the 24-hour window. A changed address, mapping, scope or Key makes
	// it stale, and so does a sample that expired after the preview was opened.
	if !channel.CurrentSnapshotIsValid(snapshot) || !snapshot.IsFreshAt(common.GetTimestamp()) {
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
		return fingerprintMappingPreview{}, errFingerprintMappingInvalid
	}
	candidateChannel.ModelMapping = common.GetPointer(string(candidateMapping))
	if !candidateChannel.FingerprintKeyResolvesModel(snapshot.KeyEntryID, detected, snapshot.EffectiveUpstreamModel) {
		return fingerprintMappingPreview{}, errFingerprintMappingKeyOverrides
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
	candidateChannel.Models = strings.Join(models, ",")
	// The correction is only delivered through published abilities of public
	// (unbound) keys, narrowed by each group's model whitelist. Removing the
	// requested model must not leave the detected model unroutable: the
	// candidate catalog, the measured Key's scope, refusal record and final
	// target, and the real groups are evaluated together, and the plan is refused
	// instead of widening any whitelist. A sibling public Key that publishes the
	// detected model to a different upstream never proves the measured target.
	if !fingerprintCorrectionReachable(&candidateChannel, detected, snapshot.EffectiveUpstreamModel, snapshot.KeyEntryID) {
		return fingerprintMappingPreview{}, errFingerprintMappingUnroutable
	}
	preview := fingerprintMappingPreview{
		ModelName: snapshot.ModelName, DetectedModel: detected,
		EffectiveUpstreamModel: snapshot.EffectiveUpstreamModel,
		OverwriteRequired:      hadPrevious, RemoveRequested: removeRequested,
		Models: models, ModelMapping: detectedMapping, keyEntryID: snapshot.KeyEntryID,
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
			return errFingerprintMappingInvalid
		}
		mappingText = string(encoded)
	}
	candidate := *channel
	candidate.ModelMapping = common.GetPointer(mappingText)
	for source := range mapping {
		if _, ok := candidate.RoutingUpstreamModelName(source); !ok {
			return errFingerprintMappingCycle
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
		return errFingerprintMappingInvalid
	}
	candidate := *channel
	candidate.ModelMapping = common.GetPointer(string(encoded))
	if err := fingerprintMappingHasCycle(&candidate, channelMapping); err != nil {
		return err
	}
	for position := range candidate.GetKeys() {
		effective, err := candidate.GetModelMappingForKey(position)
		if err != nil {
			return errFingerprintMappingInvalid
		}
		resolved := map[string]string{}
		if strings.TrimSpace(effective) != "" && effective != "{}" {
			if common.UnmarshalJsonStr(effective, &resolved) != nil {
				return errFingerprintMappingInvalid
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

// fingerprintCorrectionReachable reports whether the candidate channel exposes
// at least one published group/model ability for the detected model, delivered
// through the measured public Key, which is enabled, permitted by its scope,
// has no recorded refusal, and resolves the detected model to the expected
// upstream target. Abilities come from the same derivation UpdateAbilities
// persists, so a candidate that would publish no route for the detected model
// is refused here.
func fingerprintCorrectionReachable(candidate *model.Channel, detected, expectedUpstream string, keyEntryID int64) bool {
	if !candidate.PublicModelServes(detected, expectedUpstream, keyEntryID) {
		return false
	}
	for _, ability := range candidate.PublicChannelAbilities() {
		if ability.Model == detected {
			return true
		}
	}
	return false
}

func parsedChannelModelMapping(channel *model.Channel) (map[string]string, error) {
	mapping := map[string]string{}
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw != "" {
		if err := common.UnmarshalJsonStr(raw, &mapping); err != nil || mapping == nil {
			return nil, errFingerprintMappingInvalid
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
		fingerprintMappingConflict(c, err)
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
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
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
		fingerprintMappingConflict(c, err)
		return
	}
	if preview.Revision != request.Revision {
		fingerprintMappingConflict(c, model.ErrChannelModelFingerprintStale)
		return
	}
	if preview.OverwriteRequired && !request.ConfirmOverwrite {
		fingerprintMappingConflict(c, errFingerprintMappingConfirm)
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
				planErr = errFingerprintMappingConfirm
				return planErr
			}
			committed = lockedPreview
			// The corrected pair is invalidated in the same transaction: its old
			// percentage must never be reassigned to the new mapping.
			return model.InvalidateChannelModelFingerprintPairTx(tx, channelID, stalePairModel)
		},
		Prepare: func(stored *model.Channel) (model.AuditEventDraft, error) {
			// The audit is the evidence of this correction: the non-sensitive
			// identity of the measurement and the before/after diff of the two
			// rewritten fields. It lives with the audit event, so deleting the
			// snapshot row afterwards cannot change what the event proves. No
			// credential, prompt, raw reply or unrelated mapping table is copied.
			return actor.draft("channel.update", fingerprintMappingAuditParams(channelID, snapshot.RunID, channel, stored, committed), true), nil
		},
	})
	if err != nil {
		if errors.Is(err, model.ErrChannelModelFingerprintStale) ||
			errors.Is(err, errFingerprintMappingConfirm) || errors.Is(err, errFingerprintMappingCycle) ||
			errors.Is(err, errFingerprintMappingKeyOverrides) || errors.Is(err, errFingerprintMappingUnroutable) {
			fingerprintMappingConflict(c, err)
			return
		}
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	// The channel.update event is durable in the same transaction as the edit,
	// so the middleware fallback must not add a second generic record.
	markAuditLogged(c)
	common.ApiSuccess(c, committed)
}

// fingerprintMappingAuditParams assembles the complete evidence of one applied
// correction. Every value is a non-sensitive detection or routing fact.
func fingerprintMappingAuditParams(channelID int, snapshotRunID string, baseline, stored *model.Channel, committed fingerprintMappingPreview) map[string]any {
	facts := fingerprintMappingAuditFacts(baseline, stored, committed)
	changed := []string{}
	removed, _ := facts["removed_models"].([]string)
	added, _ := facts["added_models"].([]string)
	if len(removed) > 0 || len(added) > 0 {
		changed = append(changed, "models")
	}
	beforeEdge := map[string]string{}
	_ = common.UnmarshalJsonStr(baseline.GetModelMapping(), &beforeEdge)
	previousTarget, hadBefore := beforeEdge[committed.DetectedModel]
	afterEdge := map[string]string{}
	_ = common.UnmarshalJsonStr(stored.GetModelMapping(), &afterEdge)
	if applied, hadAfter := afterEdge[committed.DetectedModel]; hadAfter && (!hadBefore || applied != previousTarget) {
		changed = append(changed, "model_mapping")
	}
	params := map[string]any{
		"id": channelID, "subtype": "fingerprint_mapping",
		"snapshot_revision": snapshotRunID,
		"changed_fields":    changed,
	}
	maps.Copy(params, facts)
	return params
}

// fingerprintMappingAuditFacts derives the before/after diff of one correction
// from the locked baseline and the committed row. The facts answer: which
// request model was identified as which detected model, which mapping edge was
// written and what it replaced, and which catalog entries actually changed.
// Only the corrected edge and the changed model entries are copied; unrelated
// mapping entries and unchanged catalog entries stay out of the evidence.
func fingerprintMappingAuditFacts(baseline, stored *model.Channel, committed fingerprintMappingPreview) map[string]any {
	detected := committed.DetectedModel
	before := map[string]string{}
	_ = common.UnmarshalJsonStr(baseline.GetModelMapping(), &before)
	after := map[string]string{}
	_ = common.UnmarshalJsonStr(stored.GetModelMapping(), &after)
	previousTarget, hadPrevious := before[detected]
	appliedTarget := after[detected]
	removedModels := fingerprintRemovedModels(baseline.Models, stored.Models)
	addedModels := fingerprintAddedModels(baseline.Models, stored.Models)
	routable := fingerprintCorrectionReachable(stored, detected, committed.EffectiveUpstreamModel, committed.keyEntryID)
	facts := map[string]any{
		"requested_model":          committed.ModelName,
		"detected_model":           detected,
		"effective_upstream_model": committed.EffectiveUpstreamModel,
		"mapping_source":           detected,
		"mapping_previous_target":  previousTarget,
		"mapping_target":           appliedTarget,
		"overwrite_previous":       hadPrevious,
		"removed_requested_model":  slices.Contains(removedModels, committed.ModelName),
		"removed_models":           removedModels,
		"added_models":             addedModels,
		"detected_model_routable":  routable,
	}
	return facts
}

// fingerprintAddedModels lists the catalog entries a correction added, by exact
// trimmed name, independent of order.
func fingerprintAddedModels(before, after string) []string {
	kept := map[string]struct{}{}
	for _, name := range strings.Split(before, ",") {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			kept[trimmed] = struct{}{}
		}
	}
	added := []string{}
	for _, name := range strings.Split(after, ",") {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		if _, ok := kept[trimmed]; !ok {
			added = append(added, trimmed)
		}
	}
	return added
}

// fingerprintRemovedModels lists the catalog entries a correction dropped, by
// exact trimmed name, independent of order.
func fingerprintRemovedModels(before, after string) []string {
	kept := map[string]struct{}{}
	for _, name := range strings.Split(after, ",") {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			kept[trimmed] = struct{}{}
		}
	}
	removed := []string{}
	for _, name := range strings.Split(before, ",") {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		if _, ok := kept[trimmed]; !ok {
			removed = append(removed, trimmed)
		}
	}
	return removed
}

func fingerprintMappingContext(c *gin.Context) (int, fingerprintMappingRequest, bool) {
	channelID, err := strconv.Atoi(c.Param("id"))
	if err != nil || channelID <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid channel ID"))
		return 0, fingerprintMappingRequest{}, false
	}
	var request fingerprintMappingRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return 0, fingerprintMappingRequest{}, false
	}
	request.Model = strings.TrimSpace(request.Model)
	if request.Model == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("a model is required"))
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
