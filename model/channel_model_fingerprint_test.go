package model

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// fingerprintTestChannel inserts one enabled channel and returns it with its
// authoritative allocation projection loaded, exactly as the snapshot writers
// read it.
func fingerprintTestChannel(t *testing.T, name, models, mapping string) *Channel {
	t.Helper()
	channel := Channel{
		Type: constant.ChannelTypeOpenAI, Name: name, Key: "sk-fingerprint-fixture",
		Status: common.ChannelStatusEnabled, Models: models, Group: "default",
	}
	if mapping != "" {
		channel.ModelMapping = &mapping
	}
	require.NoError(t, channel.Insert())
	stored, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.NoError(t, ProjectChannelKeyEntries(DB, WithBatchedChannelKeyEntries(context.Background()), []*Channel{stored}, false))
	return stored
}

// TestChannelAllocationByPositionCarriesRevision pins the regression where the
// extra scope projection dropped the allocation revision, making every
// diagnostic admission reject a saved channel.
func TestChannelAllocationByPositionCarriesRevision(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := fingerprintTestChannel(t, t.Name(), "fingerprint-revision-model", "")
	require.NotEmpty(t, channel.KeyEntryRevisions)
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	assert.Equal(t, channel.ChannelInfo.KeyEntryRevision, allocation.Revision)
	assert.EqualValues(t, channel.KeyEntryRevisions[0], allocation.Revision)
	assert.Positive(t, allocation.Revision)
	assert.Equal(t, channel.KeyEntryIDs[0], allocation.EntryID)
}

// TestChannelModelFingerprintRoutedMismatchFollowsDetection pins that the
// persisted verdict describes the detected reference model, not whether a
// rename mapping exists.
func TestChannelModelFingerprintRoutedMismatchFollowsDetection(t *testing.T) {
	for _, tc := range []struct {
		name         string
		models       string
		mapping      string
		topMatched   string
		wantMismatch bool
	}{
		{name: "no mapping detected other model", models: "requested-a", mapping: "", topMatched: "detected-b", wantMismatch: true},
		{name: "no mapping detected requested model", models: "requested-a", mapping: "", topMatched: "requested-a", wantMismatch: false},
		{name: "alias mapping detected requested model", models: "requested-a", mapping: `{"requested-a":"upstream-b"}`, topMatched: "requested-a", wantMismatch: false},
		{name: "alias mapping detected other model", models: "requested-a", mapping: `{"requested-a":"upstream-b"}`, topMatched: "detected-c", wantMismatch: true},
		{name: "terminal run without a top match", models: "requested-a", mapping: "", topMatched: "", wantMismatch: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useScheduledChannelDatabase(t)
			channel := fingerprintTestChannel(t, t.Name(), tc.models, tc.mapping)
			allocation, ok := channel.ChannelAllocationByPosition(0)
			require.True(t, ok)
			begin, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, tc.models, allocation, ChannelModelFingerprintSourceUpstream, "job-"+tc.name)
			require.NoError(t, err)
			assert.False(t, begin.IsRoutedMismatch, "beginning a run makes no detection claim")
			updated, err := CompleteChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID, begin.ConfigurationDigest, ChannelModelFingerprint{
				PairKey: begin.PairKey, ChannelID: channel.Id, RunID: begin.RunID,
				Status: ChannelModelFingerprintCompleted, TopMatchedModel: tc.topMatched,
			})
			require.NoError(t, err)
			require.True(t, updated)
			var stored ChannelModelFingerprint
			require.NoError(t, DB.Where("pair_key = ?", begin.PairKey).First(&stored).Error)
			assert.Equal(t, tc.topMatched, stored.TopMatchedModel)
			assert.Equal(t, tc.wantMismatch, stored.IsRoutedMismatch)
			assert.Equal(t, begin.EffectiveUpstreamModel, stored.EffectiveUpstreamModel)
		})
	}
}

// TestChannelModelFingerprintSampleFreshness pins the shared 24-hour window:
// exactly 24 hours is fresh, one second later and a future timestamp are not,
// and only a completed sample can drive a correction.
func TestChannelModelFingerprintSampleFreshness(t *testing.T) {
	const now = int64(1_800_000_000)
	completed := ChannelModelFingerprint{Status: ChannelModelFingerprintCompleted, SampledAt: now - ChannelModelFingerprintFreshSeconds}
	assert.True(t, completed.IsFreshAt(now), "exactly 24 hours is fresh")
	assert.True(t, IsChannelModelFingerprintFresh(now-ChannelModelFingerprintFreshSeconds, now))
	assert.False(t, IsChannelModelFingerprintFresh(now-ChannelModelFingerprintFreshSeconds-1, now), "one more second is stale")
	assert.False(t, IsChannelModelFingerprintFresh(now+1, now), "a future sample is stale")
	expired := completed
	expired.SampledAt = now - ChannelModelFingerprintFreshSeconds - 1
	assert.False(t, expired.IsFreshAt(now))
	running := completed
	running.Status = ChannelModelFingerprintRunning
	assert.False(t, running.IsFreshAt(now), "an unfinished run is never a usable sample")
	assert.False(t, (&ChannelModelFingerprint{}).IsFreshAt(now))
}

// TestChannelModelFingerprintCompletionFencesBaseURL pins that a provider
// address edit between begin and completion invalidates the measurement: the
// same percentages cannot be published against a different upstream.
func TestChannelModelFingerprintCompletionFencesBaseURL(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := fingerprintTestChannel(t, t.Name(), "fingerprint-baseurl-model", "")
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	begin, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, "fingerprint-baseurl-model", allocation, ChannelModelFingerprintSourceUpstream, "job-base-url")
	require.NoError(t, err)

	result := ChannelModelFingerprint{
		PairKey: begin.PairKey, ChannelID: channel.Id, RunID: begin.RunID,
		Status: ChannelModelFingerprintCompleted, TopMatchedModel: "fingerprint-baseurl-model",
	}
	// The same measurement completes while the provider address is unchanged.
	updated, err := CompleteChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID, begin.ConfigurationDigest, result)
	require.NoError(t, err)
	require.True(t, updated)

	// A second run started on the original address must not publish after that
	// address-only edit, even though models, mapping, settings and the key stay
	// byte-identical (they never bump the allocation revision).
	begin, err = BeginChannelModelFingerprintRun(t.Context(), channel.Id, "fingerprint-baseurl-model", allocation, ChannelModelFingerprintSourceUpstream, "job-base-url-2")
	require.NoError(t, err)
	replacement := "https://other-upstream.example/v1"
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channel.Id).UpdateColumn("base_url", replacement).Error)
	updated, err = CompleteChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID, begin.ConfigurationDigest, ChannelModelFingerprint{
		PairKey: begin.PairKey, ChannelID: channel.Id, RunID: begin.RunID,
		Status: ChannelModelFingerprintCompleted, TopMatchedModel: "fingerprint-baseurl-model",
	})
	require.NoError(t, err)
	assert.False(t, updated, "a measurement from the previous provider address must not publish")
	var stored ChannelModelFingerprint
	require.NoError(t, DB.Where("pair_key = ?", begin.PairKey).First(&stored).Error)
	// The affected run is closed as configuration_changed instead of left running,
	// so the pair is released for an immediate retry under the new address. That
	// fact is all the row keeps: no measurement is published.
	assert.Equal(t, ChannelModelFingerprintFailed, stored.Status)
	assert.Equal(t, ChannelModelFingerprintErrConfigurationChanged, stored.ErrorCode)
	assert.Empty(t, stored.TopMatchedModel)
	assert.Empty(t, stored.RequestedMatchPercent)
	assert.Empty(t, stored.TopMatchPercent)
	// The pair is immediately claimable again by a fresh run.
	retry, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, "fingerprint-baseurl-model", allocation, ChannelModelFingerprintSourceUpstream, "job-base-url-3")
	require.NoError(t, err)
	assert.NotNil(t, retry)
	assert.NotEqual(t, begin.RunID, retry.RunID)
	// A late result from the abandoned run cannot overwrite its successor.
	// The successor was claimed on the pre-edit digest while the stored digest
	// still matches this result, so only the run fence keeps it safe.
	late, err := CompleteChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID, begin.ConfigurationDigest, ChannelModelFingerprint{
		PairKey: begin.PairKey, ChannelID: channel.Id, RunID: begin.RunID,
		Status: ChannelModelFingerprintCompleted, TopMatchedModel: "fingerprint-baseurl-model",
	})
	require.NoError(t, err)
	assert.False(t, late)
	require.NoError(t, DB.Where("pair_key = ?", begin.PairKey).First(&stored).Error)
	assert.Equal(t, ChannelModelFingerprintRunning, stored.Status)
	assert.Equal(t, retry.RunID, stored.RunID)
	// Abandoning is fenced too: a stale run cannot release the successor.
	abandoned, err := AbandonChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID)
	require.NoError(t, err)
	assert.False(t, abandoned)
	require.NoError(t, DB.Where("pair_key = ?", begin.PairKey).First(&stored).Error)
	assert.Equal(t, ChannelModelFingerprintRunning, stored.Status)
	assert.Equal(t, retry.RunID, stored.RunID)

	t.Run("cross-node run claim", func(t *testing.T) {
		assertChannelModelFingerprintRunClaims(t)
	})
}

func assertChannelModelFingerprintRunClaims(t *testing.T) {
	t.Helper()
	channel := fingerprintTestChannel(t, t.Name()+" run claim", "claim-model", "")
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)

	// Sequential calls with distinct job IDs simulate the state seen by two
	// gateway processes: only the persistent claim is shared between them.
	first, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, "claim-model", allocation, ChannelModelFingerprintSourceUpstream, "claim-first")
	require.NoError(t, err)
	second, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, "claim-model", allocation, ChannelModelFingerprintSourceUpstream, "claim-second")
	require.ErrorIs(t, err, ErrChannelModelFingerprintRunInProgress)
	assert.Nil(t, second)

	var stored ChannelModelFingerprint
	require.NoError(t, DB.Where("pair_key = ?", first.PairKey).First(&stored).Error)
	assert.Equal(t, first.RunID, stored.RunID, "a duplicate caller must not replace the active run fence")
	assert.Equal(t, first.JobID, stored.JobID)
	assert.Equal(t, ChannelModelFingerprintRunning, stored.Status)

	// An expired claim permits recovery and fences late results from the previous owner.
	expiredAt := common.GetTimestamp() - ChannelModelFingerprintRunLeaseSeconds - 1
	require.NoError(t, DB.Model(&ChannelModelFingerprint{}).Where("pair_key = ?", first.PairKey).
		UpdateColumn("sampled_at", expiredAt).Error)
	recovered, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, "claim-model", allocation, ChannelModelFingerprintSourceUpstream, "claim-after-expiry")
	require.NoError(t, err)
	assert.NotEqual(t, first.RunID, recovered.RunID)
	updated, err := CompleteChannelModelFingerprintRun(t.Context(), first.PairKey, first.RunID, first.ConfigurationDigest, ChannelModelFingerprint{
		PairKey: first.PairKey, ChannelID: channel.Id, RunID: first.RunID,
		Status: ChannelModelFingerprintCompleted, TopMatchedModel: "claim-model",
	})
	require.NoError(t, err)
	assert.False(t, updated)
	require.NoError(t, DB.Where("pair_key = ?", recovered.PairKey).First(&stored).Error)
	assert.Equal(t, recovered.RunID, stored.RunID)
	assert.Equal(t, ChannelModelFingerprintRunning, stored.Status)

	// Failed, cancelled and completed terminal transitions all release the pair
	// immediately for an explicit retry.
	current := recovered
	for _, terminal := range []struct {
		status    string
		errorCode string
	}{
		{status: ChannelModelFingerprintFailed, errorCode: ChannelModelFingerprintErrProbeFailed},
		{status: ChannelModelFingerprintCancelled, errorCode: ChannelModelFingerprintErrCancelled},
		{status: ChannelModelFingerprintCompleted},
	} {
		updated, err = CompleteChannelModelFingerprintRun(t.Context(), current.PairKey, current.RunID, current.ConfigurationDigest, ChannelModelFingerprint{
			PairKey: current.PairKey, ChannelID: channel.Id, RunID: current.RunID,
			Status: terminal.status, ErrorCode: terminal.errorCode, TopMatchedModel: "claim-model",
		})
		require.NoError(t, err)
		require.True(t, updated, terminal.status)
		current, err = BeginChannelModelFingerprintRun(t.Context(), channel.Id, "claim-model", allocation, ChannelModelFingerprintSourceUpstream, "retry-after-"+terminal.status)
		require.NoError(t, err, terminal.status)
	}
}

// TestChannelModelFingerprintPrunedWhenModelRemoved pins the remove/re-add ABA
// fence: a completed sample and an in-flight run must both be pruned by the
// catalog write, so neither can become current again.
func TestChannelModelFingerprintPrunedWhenModelRemoved(t *testing.T) {
	useScheduledChannelDatabase(t)
	const modelName = "aba-model"
	channel := fingerprintTestChannel(t, t.Name(), modelName, "")
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	completed, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, modelName, allocation, ChannelModelFingerprintSourceUpstream, "job-aba-completed")
	require.NoError(t, err)
	updated, err := CompleteChannelModelFingerprintRun(t.Context(), completed.PairKey, completed.RunID, completed.ConfigurationDigest, ChannelModelFingerprint{
		PairKey: completed.PairKey, ChannelID: channel.Id, RunID: completed.RunID,
		Status: ChannelModelFingerprintCompleted, TopMatchedModel: modelName,
	})
	require.NoError(t, err)
	require.True(t, updated)
	running, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, modelName, allocation, ChannelModelFingerprintSourceUpstream, "job-aba-running")
	require.NoError(t, err)

	// Normal catalog saves remove the model and then restore it.
	for _, models := range []string{"", modelName} {
		_, err = UpdateChannelConfigAtomic(channel.Id, ChannelConfigEdit{
			Apply: func(_ *Channel, stored *Channel) error { stored.Models = models; return nil },
		})
		require.NoError(t, err, models)
	}
	_, err = GetChannelModelFingerprint(t.Context(), channel.Id, modelName)
	require.ErrorIs(t, err, ErrChannelModelFingerprintNotFound, "a re-added model must not inherit the old sample")

	// The late completion of the in-flight run must not recreate the row.
	latent := ChannelModelFingerprint{
		PairKey: running.PairKey, ChannelID: channel.Id, RunID: running.RunID,
		Status: ChannelModelFingerprintCompleted, TopMatchedModel: modelName,
	}
	updated, err = CompleteChannelModelFingerprintRun(t.Context(), running.PairKey, running.RunID, running.ConfigurationDigest, latent)
	require.NoError(t, err)
	assert.False(t, updated)
	_, err = GetChannelModelFingerprint(t.Context(), channel.Id, modelName)
	require.ErrorIs(t, err, ErrChannelModelFingerprintNotFound)
}

// TestChannelModelFingerprintPrunedByTagBulkEdit pins the bulk-write ABA path:
// editing a tag's models removes the dropped pairs inside that write's own
// transaction, so restoring the model later cannot revive the old sample.
func TestChannelModelFingerprintPrunedByTagBulkEdit(t *testing.T) {
	useScheduledChannelDatabase(t)
	const modelName = "tag-aba-model"
	const tag = "tag-aba"
	channel := fingerprintTestChannel(t, t.Name(), modelName, "")
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channel.Id).UpdateColumn("tag", tag).Error)
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	begin, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, modelName, allocation, ChannelModelFingerprintSourceUpstream, "job-tag-aba")
	require.NoError(t, err)
	updated, err := CompleteChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID, begin.ConfigurationDigest, ChannelModelFingerprint{
		PairKey: begin.PairKey, ChannelID: channel.Id, RunID: begin.RunID,
		Status: ChannelModelFingerprintCompleted, TopMatchedModel: modelName,
	})
	require.NoError(t, err)
	require.True(t, updated)

	// A tag edit drops the model, then a later edit restores it. An empty models
	// field is not an update, so each step names a concrete catalog.
	withoutModel := "other-tag-model"
	require.NoError(t, EditChannelByTag(tag, nil, nil, &withoutModel, nil, nil, nil, nil, nil))
	_, err = GetChannelModelFingerprint(t.Context(), channel.Id, modelName)
	require.ErrorIs(t, err, ErrChannelModelFingerprintNotFound, "the bulk edit removed the model")
	withModel := "other-tag-model," + modelName
	require.NoError(t, EditChannelByTag(tag, nil, nil, &withModel, nil, nil, nil, nil, nil))
	_, err = GetChannelModelFingerprint(t.Context(), channel.Id, modelName)
	require.ErrorIs(t, err, ErrChannelModelFingerprintNotFound, "a re-added model must not inherit the old sample")
}

// TestChannelModelFingerprintPrunedByUpstreamModelSync pins the upstream-sync
// ABA path: removing a model through the locked other-info write (single or
// bulk sync, or a late result) prunes that exact pair in the same transaction,
// so restoring the original catalog later cannot revive the old sample.
func TestChannelModelFingerprintPrunedByUpstreamModelSync(t *testing.T) {
	useScheduledChannelDatabase(t)
	const keptModel = "sync-kept-model"
	const removedModel = "sync-removed-model"
	channel := fingerprintTestChannel(t, t.Name(), keptModel+","+removedModel, "")
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	for _, modelName := range []string{keptModel, removedModel} {
		begin, err := BeginChannelModelFingerprintRun(t.Context(), channel.Id, modelName, allocation, ChannelModelFingerprintSourceUpstream, "job-sync-"+modelName)
		require.NoError(t, err)
		updated, err := CompleteChannelModelFingerprintRun(t.Context(), begin.PairKey, begin.RunID, begin.ConfigurationDigest, ChannelModelFingerprint{
			PairKey: begin.PairKey, ChannelID: channel.Id, RunID: begin.RunID,
			Status: ChannelModelFingerprintCompleted, TopMatchedModel: modelName,
		})
		require.NoError(t, err)
		require.True(t, updated)
	}

	writeModels := func(models string) {
		require.NoError(t, t.Context().Err())
		_, err := UpdateChannelOtherInfoLocked(t.Context(), channel.Id, func(current *Channel) (map[string]any, error) {
			return map[string]any{"models": models}, nil
		})
		require.NoError(t, err)
	}
	// The upstream stops offering the model, then later offers it again at the
	// end of the catalog.
	writeModels(keptModel)
	_, err := GetChannelModelFingerprint(t.Context(), channel.Id, removedModel)
	require.ErrorIs(t, err, ErrChannelModelFingerprintNotFound, "the sync that removed the model prunes its pair")
	_, err = GetChannelModelFingerprint(t.Context(), channel.Id, keptModel)
	require.NoError(t, err, "a model that stayed in the catalog keeps its sample")
	writeModels(keptModel + "," + removedModel)
	_, err = GetChannelModelFingerprint(t.Context(), channel.Id, removedModel)
	require.ErrorIs(t, err, ErrChannelModelFingerprintNotFound, "a restored model must be measured again")
	_, err = GetChannelModelFingerprint(t.Context(), channel.Id, keptModel)
	require.NoError(t, err)

	// A late sync result that names a catalog without the model prunes it too.
	writeModels(removedModel)
	_, err = GetChannelModelFingerprint(t.Context(), channel.Id, keptModel)
	require.ErrorIs(t, err, ErrChannelModelFingerprintNotFound)
}

// seedPublicFingerprint writes one completed, current sample for the exact
// allocation the channel currently routes through.
func seedPublicFingerprint(t *testing.T, channel *Channel, modelName string, probability float64) ChannelModelFingerprint {
	t.Helper()
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	upstream, digest, err := channelModelFingerprintConfiguration(channel, modelName, allocation, "upstream")
	require.NoError(t, err)
	pairKey, err := ChannelModelFingerprintPairKey(channel.Id, modelName)
	require.NoError(t, err)
	percent := probability * 100
	sample := ChannelModelFingerprint{
		PairKey: pairKey, ChannelID: channel.Id, ModelName: modelName, RunID: "run-" + modelName,
		JobID: "job-" + modelName, ConfigurationDigest: digest, KeyEntryID: allocation.EntryID,
		KeyRevision: allocation.Revision, Source: "upstream", EffectiveUpstreamModel: upstream,
		RequestedProbability: common.GetPointer(probability), RequestedMatchPercent: &percent,
		TopMatchedModel: modelName, Status: ChannelModelFingerprintCompleted,
		SampledAt: common.GetTimestamp(), CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(&sample).Error)
	return sample
}

// TestPublicModelFingerprintsRequireMeasuredAllocationProvenance pins that a
// public percentage belongs to the measured allocation and configuration only.
// Another enabled public Key serving the same model, or an edited provider
// address, must not inherit it.
func TestPublicModelFingerprintsRequireMeasuredAllocationProvenance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, channel *Channel)
		want   int
	}{
		{name: "unchanged current sample", mutate: func(*testing.T, *Channel) {}, want: 1},
		{name: "measured key disabled, sibling key still public", want: 0, mutate: func(t *testing.T, channel *Channel) {
			require.Equal(t, 2, len(channel.GetKeys()))
			require.NoError(t, DB.Model(&ChannelKeyEntry{}).
				Where("channel_id = ? AND position = ?", channel.Id, 0).
				Updates(map[string]any{"status": common.ChannelStatusAutoDisabled, "config_revision": channel.KeyEntryRevisions[0] + 1}).Error)
		}},
		{name: "measured key retired, sibling key still public", want: 0, mutate: func(t *testing.T, channel *Channel) {
			require.NoError(t, DB.Model(&ChannelKeyEntry{}).
				Where("channel_id = ? AND position = ?", channel.Id, 0).
				Updates(map[string]any{"retired_at": common.GetTimestamp(), "config_revision": channel.KeyEntryRevisions[0] + 1}).Error)
		}},
		{name: "provider address edited after measurement", want: 0, mutate: func(t *testing.T, channel *Channel) {
			replacement := "https://moved-upstream.example/v1"
			require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channel.Id).UpdateColumn("base_url", replacement).Error)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useScheduledChannelDatabase(t)
			channel := fingerprintTestChannel(t, t.Name(), "public-fingerprint-model", "")
			// A second allocation represents a different valid public Key serving
			// the same model; only the measured one may contribute.
			require.NoError(t, DB.Create(&ChannelKeyEntry{
				ChannelId: channel.Id, Position: 1, Key: "sk-second-public", ScopeMode: "all",
				ModelMappingMode: KeyModelMappingInherit, Status: common.ChannelStatusEnabled, ConfigRevision: 1,
			}).Error)
			require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channel.Id).
				UpdateColumn("channel_info", ChannelInfo{IsMultiKey: true, MultiKeySize: 2, KeyEntryRevision: 2}).Error)
			stored, err := GetChannelById(channel.Id, true)
			require.NoError(t, err)
			require.NoError(t, ProjectChannelKeyEntries(DB, WithBatchedChannelKeyEntries(t.Context()), []*Channel{stored}, false))
			seedPublicFingerprint(t, stored, "public-fingerprint-model", 0.91)
			if tc.mutate != nil {
				tc.mutate(t, stored)
			}
			items, err := ReadPublicModelFingerprints(t.Context(), "default", "public-fingerprint-model", common.GetTimestamp())
			require.NoError(t, err)
			assert.Len(t, items, tc.want)
			if tc.want == 1 {
				assert.Equal(t, 91.0, items[0].MatchPercent)
				assert.Equal(t, "public-fingerprint-model", items[0].ModelName)
			}
		})
	}
}

// TestPublicModelFingerprintsFreshnessGroupAndValueBoundaries pins the public
// contract: non-concrete groups are empty, future and stale samples are
// excluded, a measured zero is valid, and an absent probability is omitted.
func TestPublicModelFingerprintsFreshnessGroupAndValueBoundaries(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := fingerprintTestChannel(t, t.Name(), "public-boundary-model", "")
	sample := seedPublicFingerprint(t, channel, "public-boundary-model", 0.0)
	now := sample.SampledAt

	for _, group := range []string{"", "all", "auto"} {
		items, err := ReadPublicModelFingerprints(t.Context(), group, "", now)
		require.NoError(t, err)
		assert.Empty(t, items, group)
	}
	items, err := ReadPublicModelFingerprints(t.Context(), "default", "", now)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, 0.0, items[0].MatchPercent, "a measured zero is a real result")
	assert.Equal(t, 0.0, items[0].Min)
	assert.Equal(t, 0.0, items[0].Max)
	assert.Equal(t, sample.SampledAt, items[0].SampledAt)

	// Future timestamps are excluded even though they are not stale.
	require.NoError(t, DB.Model(&ChannelModelFingerprint{}).Where("pair_key = ?", sample.PairKey).
		UpdateColumn("sampled_at", now+1).Error)
	items, err = ReadPublicModelFingerprints(t.Context(), "default", "", now)
	require.NoError(t, err)
	assert.Empty(t, items)

	// Inclusive 24h lower bound, one second older is excluded.
	require.NoError(t, DB.Model(&ChannelModelFingerprint{}).Where("pair_key = ?", sample.PairKey).
		UpdateColumn("sampled_at", now-ChannelModelFingerprintFreshSeconds).Error)
	items, err = ReadPublicModelFingerprints(t.Context(), "default", "", now)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NoError(t, DB.Model(&ChannelModelFingerprint{}).Where("pair_key = ?", sample.PairKey).
		UpdateColumn("sampled_at", now-ChannelModelFingerprintFreshSeconds-1).Error)
	items, err = ReadPublicModelFingerprints(t.Context(), "default", "", now)
	require.NoError(t, err)
	assert.Empty(t, items)

	// A completed row without a calibrated probability is not a fabricated zero.
	require.NoError(t, DB.Model(&ChannelModelFingerprint{}).Where("pair_key = ?", sample.PairKey).
		Updates(map[string]any{"sampled_at": now, "requested_probability": nil, "requested_match_percent": nil}).Error)
	items, err = ReadPublicModelFingerprints(t.Context(), "default", "", now)
	require.NoError(t, err)
	assert.Empty(t, items)
}

// TestPublicModelFingerprintsResolvePrioritiesInOneRead pins the F1 fix: the
// public aggregation must not issue one priority query per model/channel pair.
// It counts the statements that actually reach the database while the listing
// runs, so reintroducing a per-pair lookup fails here instead of only in
// production under many channels.
func TestPublicModelFingerprintsResolvePrioritiesInOneRead(t *testing.T) {
	useScheduledChannelDatabase(t)
	const modelCount = 6
	modelNames := make([]string, 0, modelCount)
	channels := make([]*Channel, 0, 2)
	for i := range modelCount {
		modelNames = append(modelNames, fmt.Sprintf("public-batch-model-%d", i))
	}
	// Two channels, each serving every model, so a per-pair lookup would issue
	// 2*6 priority reads. Explicit rows make the batch path observable: an
	// override that the per-pair loader would have found must still be applied.
	for _, name := range []string{"a", "b"} {
		channel := fingerprintTestChannel(t, t.Name()+" "+name, strings.Join(modelNames, ","), "")
		channels = append(channels, channel)
	}
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channels[0].Id).UpdateColumn("priority", int64(1)).Error)
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channels[1].Id).UpdateColumn("priority", int64(9)).Error)
	for _, name := range modelNames {
		seedPublicFingerprint(t, channels[0], name, 0.11)
		seedPublicFingerprint(t, channels[1], name, 0.66)
	}
	// One exact-group override outranks the channel priority for one model only.
	priority := int64(20)
	require.NoError(t, DB.Create(&ModelChannelPriority{
		ScopeKey: modelChannelPriorityScopeKey(modelNames[0], "default"), Model: modelNames[0],
		GroupName: "default", ChannelId: channels[0].Id, Priority: priority,
	}).Error)

	var priorityReads atomic.Int32
	// Count the statements that actually reach the database. The production
	// logger only prints slow queries, so a level change would not observe a
	// normal SELECT; the query callback does, whatever the log level is. It runs
	// after gorm:query, where the statement schema is already resolved, and it
	// matches on the model type so a test table prefix cannot hide or fake it.
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register("test:count_fingerprint_priority_reads", func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Schema != nil && tx.Statement.Schema.Name == "ModelChannelPriority" {
			priorityReads.Add(1)
		}
	}))
	t.Cleanup(func() {
		require.NoError(t, DB.Callback().Query().Remove("test:count_fingerprint_priority_reads"))
	})

	items, err := ReadPublicModelFingerprints(t.Context(), "default", "", common.GetTimestamp())
	require.NoError(t, err)
	require.Len(t, items, modelCount)
	// The overridden channel now owns the top tier for that model, so only its
	// 11% sample contributes; every other model keeps the channel-priority tier
	// and therefore only the 66% sample.
	for _, item := range items {
		if item.ModelName == modelNames[0] {
			assert.Equal(t, 11.0, item.MatchPercent)
			continue
		}
		assert.Equal(t, 66.0, item.MatchPercent)
	}

	// model_channel_priorities must be read in a bounded number of statements,
	// independent of the number of channel/model pairs (here 2 channels x 6
	// models). A per-pair lookup would reach 12.
	assert.NotZero(t, priorityReads.Load(), "the explicit override must still be read")
	assert.LessOrEqual(t, priorityReads.Load(), int32(2), "priority reads must not scale with channel/model pairs")
}

// TestPublicModelFingerprintsUseHighestPriorityTierAndWeight pins that only the
// highest effective priority tier contributes and that in-tier samples are
// weighted by Weight+10.
func TestPublicModelFingerprintsUseHighestPriorityTierAndWeight(t *testing.T) {
	useScheduledChannelDatabase(t)
	modelName := "public-tier-model"
	low := fingerprintTestChannel(t, t.Name()+" low", modelName, "")
	high := fingerprintTestChannel(t, t.Name()+" high", modelName, "")
	lowWeight, highWeight := uint(0), uint(30)
	priorityLow, priorityHigh := int64(1), int64(5)
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", low.Id).
		Updates(map[string]any{"priority": priorityLow, "weight": lowWeight}).Error)
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", high.Id).
		Updates(map[string]any{"priority": priorityHigh, "weight": highWeight}).Error)
	low, err := GetChannelById(low.Id, true)
	require.NoError(t, err)
	high, err = GetChannelById(high.Id, true)
	require.NoError(t, err)
	seedPublicFingerprint(t, low, modelName, 0.20)
	seedPublicFingerprint(t, high, modelName, 0.80)

	items, err := ReadPublicModelFingerprints(t.Context(), "default", modelName, common.GetTimestamp())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, 80.0, items[0].MatchPercent, "the lower priority tier must not contribute")

	// Equal priority now aggregates with Weight+10: 10 and 40.
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", low.Id).UpdateColumn("priority", priorityHigh).Error)
	items, err = ReadPublicModelFingerprints(t.Context(), "default", modelName, common.GetTimestamp())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, 68.0, items[0].MatchPercent)
	assert.Equal(t, 20.0, items[0].Min)
	assert.Equal(t, 80.0, items[0].Max)
}
