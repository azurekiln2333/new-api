package service

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/lmfp"
)

// The detector holds a multi-megabyte reference bank, so it is loaded once and
// reused. A changed directory or pins reloads it.
var fingerprintDetectorCache struct {
	mu       sync.Mutex
	dir      string
	bankPin  string
	detPin   string
	detector *lmfp.Detector
}

func loadFingerprintDetector(ctx context.Context) (*lmfp.Detector, error) {
	options := lmfp.Options{
		Dir:            common.GetEnvOrDefaultString("FINGERPRINT_DATA_DIR", ""),
		BankSHA256:     common.GetEnvOrDefaultString("FINGERPRINT_BANK_SHA256", ""),
		DetectorSHA256: common.GetEnvOrDefaultString("FINGERPRINT_DETECTOR_SHA256", ""),
	}
	// An operator-pinned directory keeps absolute priority over a stored bank.
	if strings.TrimSpace(options.Dir) == "" {
		if detector, status := loadFingerprintBankDetector(ctx); detector != nil {
			return detector, nil
		} else if status.LastError != "" {
			common.SysError(common.LogText("the stored fingerprint bank could not be loaded, using the built-in bank: %s", status.LastError))
		}
	}
	cache := &fingerprintDetectorCache
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.detector != nil &&
		cache.dir == options.Dir &&
		cache.bankPin == options.BankSHA256 &&
		cache.detPin == options.DetectorSHA256 {
		return cache.detector, nil
	}
	detector, err := lmfp.Load(ctx, options)
	if err != nil {
		return nil, err
	}
	cache.dir, cache.bankPin, cache.detPin, cache.detector = options.Dir, options.BankSHA256, options.DetectorSHA256, detector
	return detector, nil
}

// add admits a run or rejects it. Running jobs are never evicted: they hold the
// cancel handle and would keep spending upstream quota with no way to stop them.
func (registry *fingerprintRegistry) add(job *FingerprintJob) error {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.expireLocked()
	active := 0
	for _, existing := range registry.jobs {
		if !existing.isFinished() {
			active++
		}
	}
	if active >= fingerprintMaxActiveJobs {
		return ErrFingerprintTooManyJobs
	}
	registry.jobs[job.ID] = job
	registry.trimLocked()
	return nil
}

func (registry *fingerprintRegistry) get(id string) *FingerprintJob {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.expireLocked()
	return registry.jobs[id]
}

// remove forgets one job whose acceptance failed before any probe was
// dispatched, so a rejected start leaves no stale handle behind.
func (registry *fingerprintRegistry) remove(id string) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	delete(registry.jobs, id)
}

// expireLocked drops finished runs past their TTL. Only terminal runs expire,
// so a slow check keeps its handle until it finishes or is cancelled.
func (registry *fingerprintRegistry) expireLocked() {
	cutoff := registry.now().Add(-fingerprintJobTTL).UnixMilli()
	for id, job := range registry.jobs {
		job.mu.Lock()
		finished := job.FinishedAt
		job.mu.Unlock()
		if finished != 0 && finished < cutoff {
			delete(registry.jobs, id)
		}
	}
}

// trimLocked forgets the oldest terminal runs beyond the retention cap; active
// runs always stay.
func (registry *fingerprintRegistry) trimLocked() {
	for len(registry.jobs) > fingerprintMaxRetained {
		oldestID := ""
		var oldest int64
		for id, job := range registry.jobs {
			job.mu.Lock()
			finished, started := job.FinishedAt, job.StartedAt
			job.mu.Unlock()
			if finished == 0 {
				continue
			}
			if oldestID == "" || started < oldest {
				oldestID, oldest = id, started
			}
		}
		if oldestID == "" {
			return
		}
		delete(registry.jobs, oldestID)
	}
}

func (job *FingerprintJob) isFinished() bool {
	job.mu.Lock()
	defer job.mu.Unlock()
	return job.FinishedAt != 0
}

func (job *FingerprintJob) tokensUsed() int {
	job.mu.Lock()
	defer job.mu.Unlock()
	return job.TokensUsed
}

func (job *FingerprintJob) addTokens(count int) {
	job.mu.Lock()
	defer job.mu.Unlock()
	job.TokensUsed += min(max(0, count), math.MaxInt-job.TokensUsed)
}

func (job *FingerprintJob) setProbeState(index int, state, message string, maxTokens uint) {
	job.mu.Lock()
	defer job.mu.Unlock()
	if index < 0 || index >= len(job.Probes) {
		return
	}
	job.Probes[index].State = state
	job.Probes[index].Error = message
	if state == "cancelled" {
		job.Probes[index].FinishedAt = time.Now().UnixMilli()
	}
	if maxTokens > 0 {
		job.Probes[index].MaxTokens = maxTokens
	}
}

// cancelQueuedProbes marks the probes from index onward cancelled, so a stopped
// run never leaves entries that still look pending.
func (job *FingerprintJob) cancelQueuedProbes(index int, message string) {
	job.mu.Lock()
	defer job.mu.Unlock()
	for i := index; i < len(job.Probes); i++ {
		if job.Probes[i].State == "queued" {
			job.Probes[i].State = "cancelled"
			job.Probes[i].Error = message
			job.Probes[i].FinishedAt = time.Now().UnixMilli()
		}
	}
}

// abandonUndispatchedProbe withdraws the request count recorded for a probe
// that a closed safety gate refused before any upstream call. The probes that
// did reach the upstream keep their count and usage; the cancelled probe never
// spent anything.
func (job *FingerprintJob) abandonUndispatchedProbe(index int, maxTokens uint) {
	job.mu.Lock()
	defer job.mu.Unlock()
	if index < 0 || index >= len(job.Probes) {
		return
	}
	if job.RequestsUsed > 0 {
		job.RequestsUsed--
	}
	probe := &job.Probes[index]
	probe.State = "cancelled"
	probe.Error = "Not dispatched: the safety gate closed."
	probe.FinishedAt = time.Now().UnixMilli()
	probe.PromptTokens = 0
	probe.OutputTokens = 0
	if maxTokens > 0 {
		probe.MaxTokens = maxTokens
	}
}

// completeProbe publishes bounded text and scoring evidence together so a
// later manual replacement cannot be overwritten by this worker.
func (job *FingerprintJob) completeProbe(index int, result FingerprintProbeResult, maxTokens uint) {
	job.mu.Lock()
	defer job.mu.Unlock()
	if index < 0 || index >= len(job.Probes) {
		return
	}
	job.Probes[index].State = "complete"
	job.Probes[index].FinishedAt = time.Now().UnixMilli()
	job.Probes[index].ParsedCount = result.ParsedCount
	job.Probes[index].PromptTokens = result.PromptTokens
	job.Probes[index].OutputTokens = result.OutputTokens
	job.Probes[index].MaxTokens = maxTokens
	output, outputTruncated := boundedProbeText(result.Text)
	job.Probes[index].Output = output
	job.Probes[index].OutputTruncated = outputTruncated
	job.Probes[index].Error = ""
	if len(job.replies) != len(job.Probes) {
		job.replies = make([]lmfp.Reply, len(job.Probes))
	}
	job.replies[index] = lmfp.Reply{Text: output, ExpectedCount: job.Probes[index].ExpectedCount}
}

// failProbe keeps the usage a failed request already caused, so the run's token
// accounting matches what the upstream billed.
func (job *FingerprintJob) failProbe(index int, message string, result FingerprintProbeResult) {
	job.mu.Lock()
	defer job.mu.Unlock()
	if index < 0 || index >= len(job.Probes) {
		return
	}
	job.Probes[index].State = "failed"
	job.Probes[index].FinishedAt = time.Now().UnixMilli()
	job.Probes[index].PromptTokens = result.PromptTokens
	job.Probes[index].OutputTokens = result.OutputTokens
	output, outputTruncated := boundedProbeText(result.Text)
	job.Probes[index].Output = output
	job.Probes[index].OutputTruncated = outputTruncated
	job.Probes[index].Error = message
}

// firstProbeError reports the first probe failure, so a run that produced no
// reply still explains itself.
func (job *FingerprintJob) firstProbeError() string {
	job.mu.Lock()
	defer job.mu.Unlock()
	for _, probe := range job.Probes {
		if probe.State == "failed" && probe.Error != "" {
			return probe.Error
		}
	}
	return ""
}

func (job *FingerprintJob) errorText() string {
	job.mu.Lock()
	defer job.mu.Unlock()
	return job.Error
}

// setJobError records why the run stopped early without ending it. A known
// machine code is kept as the stable error value instead of its English text,
// so the console can translate it.
func (job *FingerprintJob) setJobError(message string) {
	job.mu.Lock()
	defer job.mu.Unlock()
	job.Error = message
}

// fingerprintTerminal is the frozen terminal evidence a snapshot writer reads.
// It carries only plain values: the job's mutex, cancellation closures, probe
// functions and detector pointer are never copied out of the run.
type fingerprintTerminal struct {
	State string
	// Error is the reason the run stopped: a stable gate code or the failure.
	Error    string
	Analysis *lmfp.Analysis
	// GateClosed marks a run stopped by its safety gate (closed CPU/scheduling
	// eligibility or a changed configuration) rather than by a probe result.
	// The stored run is closed as configuration_changed so the pair is released
	// for an immediate retry instead of keeping a running row until its lease.
	GateClosed bool
	// BankVersion, BankSHA256 and DetectorSHA256 name the reference bank this run
	// was scored against, so a stored result keeps its own library identity.
	BankVersion    string
	BankSHA256     string
	DetectorSHA256 string
}

func (job *FingerprintJob) setTerminal(state, message string, analysis *lmfp.Analysis) {
	job.mu.Lock()
	if job.cancelled {
		state, analysis = "cancelled", nil
	}
	job.State = state
	if message != "" {
		job.Error = message
	}
	job.Analysis = analysis
	job.FinishedAt = time.Now().UnixMilli()
	// Freeze the projection while this terminal transition owns the job lock;
	// persistence runs after unlock and never blocks or aliases probes.
	terminal := job.onTerminal
	frozen := job.frozenTerminalLocked()
	done := job.done
	job.mu.Unlock()
	if terminal != nil {
		terminal(frozen)
	}
	// The completion signal stays open until the writer returns, so a retry or a
	// cancel cannot replace the handles of a run whose snapshot write is still in
	// flight.
	if done != nil {
		close(done)
	}
}

// frozenTerminalLocked copies the terminal evidence that persistence reads. It
// runs with job.mu held and clones the ranked candidates, so the writer can
// keep that value after the lock is released without aliasing live state.
func (job *FingerprintJob) frozenTerminalLocked() fingerprintTerminal {
	return fingerprintTerminal{
		State:       job.State,
		Error:       job.Error,
		Analysis:    cloneFingerprintAnalysis(job.Analysis),
		GateClosed:  job.gateClosed,
		BankVersion: job.DetectorVer, BankSHA256: job.BankSHA256, DetectorSHA256: job.DetectorSHA256,
	}
}

// setGateClosed records that the run was stopped by its safety gate, so the
// terminal writer closes the stored run as configuration_changed.
func (job *FingerprintJob) setGateClosed(closed bool) {
	job.mu.Lock()
	defer job.mu.Unlock()
	job.gateClosed = closed
}

// cloneFingerprintAnalysis copies terminal scoring evidence so the async
// persistence callback never aliases the live job's result slice.
func cloneFingerprintAnalysis(analysis *lmfp.Analysis) *lmfp.Analysis {
	if analysis == nil {
		return nil
	}
	cloned := *analysis
	cloned.Results = append([]lmfp.Candidate(nil), analysis.Results...)
	return &cloned
}

// snapshot returns a copy safe to serialize while the run continues.
func (job *FingerprintJob) snapshot() *FingerprintJob {
	job.mu.Lock()
	defer job.mu.Unlock()
	copied := &FingerprintJob{
		ID:             job.ID,
		Revision:       job.Revision,
		ChannelID:      job.ChannelID,
		ChannelName:    job.ChannelName,
		Model:          job.Model,
		Endpoint:       job.Endpoint,
		State:          job.State,
		Error:          job.Error,
		RequestBudget:  job.RequestBudget,
		RequestsUsed:   job.RequestsUsed,
		TokenBudget:    job.TokenBudget,
		TokensUsed:     job.TokensUsed,
		DetectorVer:    job.DetectorVer,
		BankSHA256:     job.BankSHA256,
		DetectorSHA256: job.DetectorSHA256,
		Attribution:    job.Attribution,
		Limitation:     job.Limitation,
		StartedAt:      job.StartedAt,
		FinishedAt:     job.FinishedAt,
		Probes:         make([]FingerprintProbe, len(job.Probes)),
	}
	copy(copied.Probes, job.Probes)
	for i := range copied.Probes {
		probe := &copied.Probes[i]
		probe.RetryAllowed = job.FinishedAt != 0 && !job.cancelled &&
			job.State != "cancelled" && probe.State == "failed" && probe.Attempt == 1 &&
			!job.retryAccepted[probe.ID+":1"] &&
			job.TokenBudget-job.TokensUsed >= fingerprintProbeInputReserve+fingerprintMinProbeTokens
		probe.RetryReason = ""
		if !probe.RetryAllowed && (probe.State == "failed" || probe.State == "cancelled") {
			probe.RetryReason = "fingerprint sample cannot be retried"
			if job.FinishedAt != 0 && !job.cancelled && job.State != "cancelled" && probe.State == "failed" &&
				probe.Attempt == 1 && !job.retryAccepted[probe.ID+":1"] &&
				job.TokenBudget-job.TokensUsed < fingerprintProbeInputReserve+fingerprintMinProbeTokens {
				probe.RetryReason = "fingerprint retry budget is exhausted"
			}
		}
	}
	if job.Analysis != nil {
		analysis := *job.Analysis
		analysis.Results = append([]lmfp.Candidate(nil), job.Analysis.Results...)
		copied.Analysis = &analysis
	}
	return copied
}
