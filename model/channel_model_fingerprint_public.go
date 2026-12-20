package model

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/QuantumNous/new-api/common"
)

// ErrChannelModelFingerprintGroupUnavailable reports an explicit concrete group
// the viewer cannot select. It is never widened to a broader group.
var ErrChannelModelFingerprintGroupUnavailable = errors.New("the selected group is unavailable")

// PublicModelFingerprint is the complete anonymized projection a regular user
// may read. Every field is safe by contract: no channel identity, key
// provenance, mapping, upstream identity, mismatch flag or run locator.
type PublicModelFingerprint struct {
	ModelName    string  `json:"model_name"`
	MatchPercent float64 `json:"match_percent"`
	Min          float64 `json:"min"`
	Max          float64 `json:"max"`
	SampledAt    int64   `json:"sampled_at"`
}

// publicFingerprintMeasurement is one current public channel that serves an
// exact group/model pair, with its resolved effective priority and weight.
type publicFingerprintMeasurement struct {
	channelID int
	priority  int64
	weight    int
	channel   *Channel
}

// ReadPublicModelFingerprints aggregates the freshness-bounded, calibrated
// measurements of the single highest effective priority tier among current
// public usable enabled channels in one exact concrete group. modelName is an
// optional exact filter; it never widens the group scope. A non-concrete group
// has no projection at all.
func ReadPublicModelFingerprints(ctx context.Context, group, modelName string, now int64) ([]PublicModelFingerprint, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if group == "" || group == "all" || group == "auto" {
		return []PublicModelFingerprint{}, nil
	}
	scope := DB.WithContext(WithBatchedChannelKeyEntries(ctx))
	var abilities []Ability
	if err := scope.Where(commonGroupCol+" = ? AND enabled = ?", group, true).Find(&abilities).Error; err != nil {
		return nil, err
	}
	// abilities is the existing group-scoped model index: it already reflects
	// enabled channels, mapping/scope publication and current ability state.
	groupModels := make(map[int][]string, len(abilities))
	channelIDs := make([]int, 0, len(abilities))
	for _, ability := range abilities {
		if ability.Group != group {
			continue
		}
		if _, seen := groupModels[ability.ChannelId]; !seen {
			channelIDs = append(channelIDs, ability.ChannelId)
		}
		if !slices.Contains(groupModels[ability.ChannelId], ability.Model) {
			groupModels[ability.ChannelId] = append(groupModels[ability.ChannelId], ability.Model)
		}
	}
	if len(channelIDs) == 0 {
		return []PublicModelFingerprint{}, nil
	}
	var channels []*Channel
	if err := scope.Where("id IN ? AND status = ? AND (hidden = ? OR hidden IS NULL)", channelIDs, common.ChannelStatusEnabled, false).
		Find(&channels).Error; err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return []PublicModelFingerprint{}, nil
	}
	if err := ProjectChannelKeyEntries(scope, WithBatchedChannelKeyEntries(ctx), channels, false); err != nil {
		return nil, err
	}
	// Every candidate model of this group is resolved with one priority read. The
	// earlier per-pair lookup issued one query per (channel, model), which made the
	// public endpoint O(channels * models) round trips.
	candidateNames := make([]string, 0, len(groupModels))
	seenNames := make(map[string]struct{}, 64)
	for _, channel := range channels {
		for _, name := range groupModels[channel.Id] {
			if modelName != "" && name != modelName {
				continue
			}
			if _, seen := seenNames[name]; seen {
				continue
			}
			seenNames[name] = struct{}{}
			candidateNames = append(candidateNames, name)
		}
	}
	slices.Sort(candidateNames)
	priorities, err := loadModelChannelPriorityScopes(scope, group, candidateNames, false)
	if err != nil {
		return nil, err
	}
	measurements := make(map[string][]publicFingerprintMeasurement)
	for _, channel := range channels {
		for _, name := range groupModels[channel.Id] {
			if modelName != "" && name != modelName {
				continue
			}
			// Revalidate the exact pair through the current allocation, mapping
			// and model scope; an orphan ability is never contributor proof.
			if !channel.PubliclyServesGroupModel(group, name) {
				continue
			}
			measurements[name] = append(measurements[name], publicFingerprintMeasurement{
				channelID: channel.Id, priority: priorities.effective(group, channel, name),
				weight: channel.GetWeight() + 10, channel: channel,
			})
		}
	}
	names := make([]string, 0, len(measurements))
	for name := range measurements {
		names = append(names, name)
	}
	slices.Sort(names)
	// The plan resolves each model's top tier in memory, then every tier pair is
	// loaded by one set of bounded statements. Reading the samples per model
	// would add one query per returned model, so the whole listing keeps a
	// constant statement count for a given channel count.
	tiers := make(map[string]int64, len(names))
	byPair := make(map[string]string, len(names))
	pairKeys := make([]string, 0, len(names))
	for _, name := range names {
		tier := measurements[name][0].priority
		for _, measurement := range measurements[name] {
			tier = max(tier, measurement.priority)
		}
		tiers[name] = tier
		for _, measurement := range measurements[name] {
			if measurement.priority != tier {
				continue
			}
			key, err := ChannelModelFingerprintPairKey(measurement.channelID, name)
			if err != nil {
				continue
			}
			byPair[key] = name
			pairKeys = append(pairKeys, key)
		}
	}
	rowsByModel := make(map[string][]ChannelModelFingerprint, len(names))
	// A stable order keeps batch boundaries and in-batch row order reproducible.
	slices.Sort(pairKeys)
	for start := 0; start < len(pairKeys); start += publicFingerprintPairBatch {
		end := min(start+publicFingerprintPairBatch, len(pairKeys))
		var rows []ChannelModelFingerprint
		if err := scope.Where("pair_key IN ? AND status = ? AND sampled_at > 0 AND sampled_at <= ?",
			pairKeys[start:end], ChannelModelFingerprintCompleted, now).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			name, ok := byPair[row.PairKey]
			if !ok || row.ModelName != name {
				continue
			}
			rowsByModel[name] = append(rowsByModel[name], row)
		}
	}
	items := make([]PublicModelFingerprint, 0, len(names))
	for _, name := range names {
		item, ok := publicFingerprintSample(name, tiers[name], measurements[name], rowsByModel[name], now)
		if ok {
			items = append(items, item)
		}
	}
	return items, nil
}

// publicFingerprintPairBatch caps how many pair digests one statement carries so
// a large group stays inside each dialect's statement parameter limit.
const publicFingerprintPairBatch = 200

// publicFingerprintSample projects one model's preloaded top-tier rows into the
// Weight+10 weighted mean with the observed min/max. A measured zero stays
// valid; uncalibrated, absent or non-finite values are excluded instead of
// becoming zero.
func publicFingerprintSample(modelName string, tier int64, measurements []publicFingerprintMeasurement, rows []ChannelModelFingerprint, now int64) (PublicModelFingerprint, bool) {
	byPair := make(map[string]publicFingerprintMeasurement, len(measurements))
	for _, measurement := range measurements {
		if measurement.priority != tier {
			continue
		}
		key, err := ChannelModelFingerprintPairKey(measurement.channelID, modelName)
		if err != nil {
			continue
		}
		byPair[key] = measurement
	}
	weighted, weightSum := 0.0, 0
	low, high := math.Inf(1), math.Inf(-1)
	sampledAt := int64(0)
	for _, row := range rows {
		measurement, ok := byPair[row.PairKey]
		if !ok || row.ChannelID != measurement.channelID || row.ModelName != modelName {
			continue
		}
		if !IsChannelModelFingerprintFresh(row.SampledAt, now) {
			continue
		}
		// A percentage belongs only to the exact allocation and configuration it
		// was measured on. Any other current public Key on the same channel is not
		// evidence, and a changed provider address or mapping invalidates it.
		if !measurement.channel.PublicFingerprintSampleIsCurrent(row) {
			continue
		}
		percent, ok := publicFingerprintPercent(row.RequestedProbability)
		if !ok {
			continue
		}
		weighted += percent * float64(measurement.weight)
		weightSum += measurement.weight
		low = min(low, percent)
		high = max(high, percent)
		sampledAt = max(sampledAt, row.SampledAt)
	}
	if weightSum <= 0 || math.IsInf(low, 1) {
		return PublicModelFingerprint{}, false
	}
	return PublicModelFingerprint{
		ModelName:    modelName,
		MatchPercent: roundFingerprintPercent(weighted / float64(weightSum)),
		Min:          roundFingerprintPercent(low),
		Max:          roundFingerprintPercent(high),
		SampledAt:    sampledAt,
	}, true
}

// publicFingerprintPercent converts one stored calibrated probability to the
// public percentage. Absent, non-finite or out-of-range values are excluded.
func publicFingerprintPercent(probability *float64) (float64, bool) {
	if probability == nil || math.IsNaN(*probability) || math.IsInf(*probability, 0) || *probability < 0 || *probability > 1 {
		return 0, false
	}
	return roundFingerprintPercent(*probability * 100), true
}

// roundFingerprintPercent keeps the public DTO at the stored projection
// precision instead of exposing binary float noise.
func roundFingerprintPercent(value float64) float64 {
	return math.Round(value*10000) / 10000
}

// PubliclyServesGroupModel revalidates one exact group/model pair through the
// existing public eligibility rules: current enabled, non-hidden channel, group
// membership, per-group model policy, an enabled public allocation that serves
// the model through its current mapping and scope, and no recorded refusal.
func (channel *Channel) PubliclyServesGroupModel(group, modelName string) bool {
	if group == "" || modelName == "" || channel.Status != common.ChannelStatusEnabled || channel.Hidden {
		return false
	}
	if !slices.Contains(channel.GetModels(), modelName) || !slices.Contains(channel.GetGroups(), group) {
		return false
	}
	if groupPolicy := channel.GetOtherSettings().GroupModels[group]; len(groupPolicy) > 0 && !slices.Contains(groupPolicy, modelName) {
		return false
	}
	for index := range channel.GetKeys() {
		if channel.ChannelInfo.IsMultiKey {
			if channel.ChannelInfo.MultiKeyUsers[index] != 0 {
				continue
			}
			if status, recorded := channel.ChannelInfo.MultiKeyStatusList[index]; recorded && status != common.ChannelStatusEnabled {
				continue
			}
		}
		upstream, ok := channel.RoutingUpstreamModelNameForKey(index, modelName)
		if !ok || !channel.KeyServesModel(index, modelName) || channel.keyModelUnavailable(index, upstream) {
			continue
		}
		return true
	}
	return false
}

// PublicFingerprintSampleIsCurrent revalidates a stored sample against the
// current channel: the measured allocation must still exist, be the same
// revision, stay public for this model, and the exact configuration digest it
// was measured under (provider address, mapping, scope, settings, credential)
// must still match. A different Key serving the same model never inherits it.
func (channel *Channel) PublicFingerprintSampleIsCurrent(sample ChannelModelFingerprint) bool {
	if channel == nil || sample.ChannelID != channel.Id || sample.Status != ChannelModelFingerprintCompleted {
		return false
	}
	if sample.KeyEntryID <= 0 || sample.KeyRevision <= 0 || sample.Source != "upstream" {
		return false
	}
	position := slices.Index(channel.KeyEntryIDs, sample.KeyEntryID)
	if position < 0 {
		return false
	}
	allocation, ok := channel.ChannelAllocationByPosition(position)
	if !ok || allocation.Revision != sample.KeyRevision {
		return false
	}
	if channel.ChannelInfo.IsMultiKey {
		if channel.ChannelInfo.MultiKeyUsers[position] != 0 {
			return false
		}
		if status, recorded := channel.ChannelInfo.MultiKeyStatusList[position]; recorded && status != common.ChannelStatusEnabled {
			return false
		}
	}
	upstream, ok := channel.RoutingUpstreamModelNameForKey(position, sample.ModelName)
	if !ok || !channel.KeyServesModel(position, sample.ModelName) || channel.keyModelUnavailable(position, upstream) {
		return false
	}
	currentUpstream, digest, err := channelModelFingerprintConfiguration(channel, sample.ModelName, allocation, sample.Source)
	if err != nil || digest != sample.ConfigurationDigest {
		return false
	}
	return currentUpstream == sample.EffectiveUpstreamModel
}
