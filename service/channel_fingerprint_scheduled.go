package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/lmfp"
)

const channelFingerprintCPUThreshold = 60.0

// fingerprintSnapshotAcceptance serialises pair acceptance: an active-job scan
// and the Begin that replaces the stored run fence must happen under one lock,
// otherwise two concurrent rechecks both observe an empty pair and each start a
// paid run. It also keeps Begin after registry acceptance, so a refused start
// leaves the previous completed row untouched.
var fingerprintSnapshotAcceptance sync.Mutex

// ErrChannelFingerprintBusy reports that the CPU guard or the scheduling budget
// does not allow another paid probe now.
var ErrChannelFingerprintBusy = errors.New("channel fingerprint scheduling is paused")

// channelFingerprintAdmission revalidates the exact channel/model/Key capability
// and the CPU guard before any paid probe is admitted. Missing or stale CPU
// samples fail closed.
func channelFingerprintAdmission(ctx context.Context, channelID int, modelName string) (*model.Channel, model.ChannelAllocation, error) {
	if channelID <= 0 || strings.TrimSpace(modelName) == "" {
		return nil, model.ChannelAllocation{}, model.ErrChannelModelFingerprintStale
	}
	if err := ctx.Err(); err != nil {
		return nil, model.ChannelAllocation{}, err
	}
	channel, err := model.ReadChannelKeyEntriesSnapshot(ctx, channelID)
	if err != nil {
		return nil, model.ChannelAllocation{}, model.ErrChannelModelFingerprintStale
	}
	if channel.Status != common.ChannelStatusEnabled {
		return nil, model.ChannelAllocation{}, model.ErrChannelModelFingerprintStale
	}
	if !slices.ContainsFunc(channel.GetModels(), func(name string) bool { return strings.TrimSpace(name) == modelName }) {
		return nil, model.ChannelAllocation{}, model.ErrChannelModelFingerprintStale
	}
	if status := common.GetSystemStatus(); !status.CPUValid() || status.CPUUsage >= channelFingerprintCPUThreshold {
		return nil, model.ChannelAllocation{}, ErrChannelFingerprintBusy
	}
	allocation, ok := fingerprintSnapshotAllocation(channel, modelName)
	if !ok {
		return nil, model.ChannelAllocation{}, model.ErrChannelModelFingerprintStale
	}
	return channel, allocation, nil
}

func fingerprintSnapshotAllocation(channel *model.Channel, modelName string) (model.ChannelAllocation, bool) {
	// Only public Keys qualify for the plaza. Preserve the first bound Key
	// for admin diagnostics when no public Key can serve this model.
	var fallback model.ChannelAllocation
	for position := range channel.GetKeys() {
		if channel.ChannelInfo.IsMultiKey {
			if status, recorded := channel.ChannelInfo.MultiKeyStatusList[position]; recorded && status != common.ChannelStatusEnabled {
				continue
			}
		}
		allocation, ok := channel.ChannelAllocationByPosition(position)
		if !ok || allocation.Revision <= 0 {
			continue
		}
		if !channel.KeyServesModel(position, modelName) {
			continue
		}
		if !channel.ChannelInfo.IsMultiKey || allocation.UserID == 0 {
			return allocation, true
		}
		if fallback.Revision == 0 {
			fallback = allocation
		}
	}
	return fallback, fallback.Revision > 0
}

// channelFingerprintProbeAdmission re-runs the fixed gate before every paid
// probe and requires the captured allocation to still be the routed one. A
// different revision means the key was rotated or its scope changed, so the run
// must stop instead of measuring a different credential.
func channelFingerprintProbeAdmission(ctx context.Context, channelID int, modelName string, entryID, revision int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	channel, allocation, err := channelFingerprintAdmission(ctx, channelID, modelName)
	if err != nil {
		return err
	}
	if channel == nil || entryID <= 0 || allocation.EntryID != entryID || allocation.Revision != revision {
		return model.ErrChannelModelFingerprintStale
	}
	return nil
}

// activeFingerprintJobForPair reports an accepted active snapshot run of the
// exact pair. A console diagnostic of the same pair is not a snapshot run: it
// has no terminal writer, so returning it would answer a recheck with a job that
// never publishes a snapshot.
func activeFingerprintJobForPair(channelID int, modelName string) *FingerprintJob {
	registry := &fingerprintJobs
	registry.mu.Lock()
	defer registry.mu.Unlock()
	for _, job := range registry.jobs {
		job.mu.Lock()
		matches := job.snapshotOwned && job.ChannelID == channelID && job.Model == modelName && job.FinishedAt == 0 && !job.cancelled
		job.mu.Unlock()
		if matches {
			return job
		}
	}
	return nil
}

// terminalFingerprintSnapshot projects a terminal job onto the persisted
// snapshot. The mismatch verdict comes from the detected top reference model,
// never from whether a rename mapping exists.
func terminalFingerprintSnapshot(job fingerprintTerminal, stored model.ChannelModelFingerprint) model.ChannelModelFingerprint {
	result := model.ChannelModelFingerprint{
		PairKey: stored.PairKey, ChannelID: stored.ChannelID, ModelName: stored.ModelName,
		RunID: stored.RunID, Status: model.ChannelModelFingerprintInconclusive,
	}
	switch job.State {
	case "completed":
		result.Status = model.ChannelModelFingerprintCompleted
	case "failed":
		result.Status = model.ChannelModelFingerprintFailed
		result.ErrorCode = model.ChannelModelFingerprintErrProbeFailed
	case "cancelled":
		result.Status = model.ChannelModelFingerprintCancelled
		result.ErrorCode = model.ChannelModelFingerprintErrCancelled
	default:
		result.Status = model.ChannelModelFingerprintInconclusive
		result.ErrorCode = model.ChannelModelFingerprintErrInconclusive
	}
	analysis := job.Analysis
	if analysis == nil || len(analysis.Results) == 0 {
		if result.Status == model.ChannelModelFingerprintCompleted {
			result.Status = model.ChannelModelFingerprintInconclusive
			result.ErrorCode = model.ChannelModelFingerprintErrInconclusive
		}
		return result
	}
	top := analysis.Results[0]
	result.TopMatchedModel = top.Model
	result.TopProbability = top.Probability
	if probability, ok := fingerprintCandidateProbability(analysis.Results, stored.ModelName); ok {
		result.RequestedProbability = &probability
	}
	return result
}

// fingerprintCandidateProbability returns the calibrated probability of the
// requested model, when the detector reported one.
func fingerprintCandidateProbability(results []lmfp.Candidate, modelName string) (float64, bool) {
	for _, candidate := range results {
		if candidate.Model != modelName || candidate.Probability == nil {
			continue
		}
		return *candidate.Probability, true
	}
	return 0, false
}

// GetFingerprintSnapshotJob supplies polling state when another node owns the
// probes. Never register this read-only view as a cancellable or retryable job.
func GetFingerprintSnapshotJob(ctx context.Context, channelID int, jobID string) (*FingerprintJob, error) {
	row, err := model.GetChannelModelFingerprintByJob(ctx, channelID, jobID)
	if errors.Is(err, model.ErrChannelModelFingerprintNotFound) {
		return nil, ErrFingerprintJobNotFound
	}
	if err != nil {
		return nil, err
	}
	now := fingerprintJobs.now()
	job := &FingerprintJob{
		ID: row.JobID, ChannelID: row.ChannelID, Model: row.ModelName, State: row.Status,
		StartedAt: time.Unix(row.SampledAt, 0).UnixMilli(), Probes: []FingerprintProbe{},
	}
	if row.Status == model.ChannelModelFingerprintRunning {
		if !row.RunActiveAt(now.Unix()) {
			return nil, ErrFingerprintJobNotFound
		}
		return job, nil
	}
	if row.UpdatedAt < now.Add(-fingerprintJobTTL).Unix() {
		return nil, ErrFingerprintJobNotFound
	}
	job.FinishedAt = time.Unix(row.UpdatedAt, 0).UnixMilli()
	return job, nil
}

// StartChannelFingerprintSnapshotRun starts one bounded paid recheck of an exact
// channel/model pair and persists its snapshot through the same terminal
// transition. The captured allocation is the only one the run may use: the
// caller builds its prober from that selection, so a Key rotation or multi-key
// poll cannot make the stored provenance describe a different credential.
func StartChannelFingerprintSnapshotRun(
	parent context.Context,
	channelID int,
	modelName string,
	probeFor func(selection FingerprintKeySelection) FingerprintProber,
	honorCallerCancellation bool,
) (*FingerprintJob, error) {
	if parent == nil {
		parent = context.Background()
	}
	// Pair acceptance is one critical section: the active-run scan, the registry
	// admission that enforces the active-job cap, and the Begin that replaces the
	// stored run fence. Without it two concurrent rechecks both observe an empty
	// pair and each spend a full probe budget on the same measurement.
	fingerprintSnapshotAcceptance.Lock()
	defer fingerprintSnapshotAcceptance.Unlock()
	// An already accepted run answers the repeated request. Checking it before
	// admission means a busy host still returns its existing job instead of a
	// 503 the client would read as "nothing started".
	if existing := activeFingerprintJobForPair(channelID, modelName); existing != nil {
		return existing.snapshot(), nil
	}
	channel, allocation, err := channelFingerprintAdmission(parent, channelID, modelName)
	if err != nil {
		return nil, err
	}
	challenges, err := lmfp.Challenges(fingerprintMaxChallenges)
	if err != nil {
		return nil, ErrFingerprintPreviewUnavailable
	}
	// Begin runs inside acceptance, after the registry admitted the job and before
	// the worker can dispatch. A rejected start (active cap, detector unavailable)
	// therefore never leaves a running row over the previous completed one, and a
	// Begin failure is reported without any paid probe.
	var begin *model.ChannelModelFingerprint
	var selection FingerprintKeySelection
	request := FingerprintRequest{
		ChannelID: channelID, ChannelName: channel.Name, Model: modelName, Count: len(challenges),
		JobID: common.GetUUID(), HonorCallerCancellation: honorCallerCancellation,
		DispatchGate: func(ctx context.Context) error {
			if begin == nil {
				return model.ErrChannelModelFingerprintStale
			}
			return channelFingerprintProbeAdmission(ctx, channelID, modelName, begin.KeyEntryID, begin.KeyRevision)
		},
	}
	probe := func(ctx context.Context, challenge lmfp.Challenge, maxOutputTokens uint) (FingerprintProbeResult, error) {
		if selection.EntryID <= 0 {
			return FingerprintProbeResult{}, model.ErrChannelModelFingerprintStale
		}
		return probeFor(selection)(ctx, challenge, maxOutputTokens)
	}
	job, err := startChannelFingerprintWithChallenges(parent, request, challenges, probe,
		func(accepted *FingerprintJob) error {
			accepted.mu.Lock()
			accepted.snapshotOwned = true
			accepted.mu.Unlock()
			started, beginErr := model.BeginChannelModelFingerprintRun(parent, channelID, modelName, allocation, model.ChannelModelFingerprintSourceUpstream, accepted.ID)
			if errors.Is(beginErr, model.ErrChannelModelFingerprintRunInProgress) {
				return ErrChannelFingerprintBusy
			}
			if beginErr != nil {
				return beginErr
			}
			begin = started
			selection = FingerprintKeySelection{EntryID: started.KeyEntryID, Revision: started.KeyRevision}
			if position := slices.Index(channel.KeyEntryIDs, started.KeyEntryID); position >= 0 {
				selection.Index, selection.HasIndex = position, true
			}
			return nil
		},
		func(terminal fingerprintTerminal) {
			if begin == nil {
				return
			}
			persistFingerprintTerminal(context.WithoutCancel(parent), begin, terminal)
		})
	if err != nil {
		return nil, err
	}
	return job, nil
}

// persistFingerprintTerminal writes one terminal snapshot outside the job lock.
// It never fabricates a result: a stale row or a changed configuration simply
// leaves the run unpublished.
func persistFingerprintTerminal(ctx context.Context, begin *model.ChannelModelFingerprint, terminal fingerprintTerminal) {
	result := terminalFingerprintSnapshot(terminal, *begin)
	// Retry only the fenced write, never a paid probe. A nil error with no
	// update means the run was superseded or its configuration changed.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for attempt := range 3 {
		_, err := model.CompleteChannelModelFingerprintRun(ctx, begin.PairKey, begin.RunID, begin.ConfigurationDigest, result)
		if err == nil {
			return
		}
		if attempt == 2 || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(attempt+1) * 100 * time.Millisecond):
			continue
		}
		break
	}
	common.SysError(common.LogText("failed to persist fingerprint result for channel %d run %s", begin.ChannelID, begin.RunID))
}
