package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// CPA usage snapshots go stale, so the master node refreshes them on a fixed
// cadence. The refresh never runs on a request hot path: a scheduled system
// task owns it, one credential per source at a time, with a randomized delay
// and a backoff after a rate-limit or authentication refusal.
const (
	cpaUsageRefreshTaskType  = "cpa_usage_refresh"
	cpaUsageRefreshInterval  = 30 * time.Minute
	cpaUsageRefreshCutoff    = 30 * time.Minute
	cpaUsageRefreshBatchSize = 200
	cpaUsageRefreshBackoff   = 15 * time.Minute
	cpaUsageRefreshJitterMax = 250 * time.Millisecond
)

// The local account quota refresh (service/account_usage.go) only revisits
// quota-paused direct accounts through a one-minute cursor, so it cannot be
// reused here. The 30-minute cadence is fixed by the task brief.

type cpaUsageRefreshHandler struct{}

func (cpaUsageRefreshHandler) Type() string            { return cpaUsageRefreshTaskType }
func (cpaUsageRefreshHandler) Interval() time.Duration { return cpaUsageRefreshInterval }
func (cpaUsageRefreshHandler) NewPayload() any         { return nil }

// Enabled keeps the schedule on the master node and only while at least one CPA
// source is enabled; a node without CPA must not create empty tasks.
func (cpaUsageRefreshHandler) Enabled() bool {
	if !common.IsMasterNode || model.DB == nil {
		return false
	}
	sources, err := model.ListCPASources(context.Background())
	if err != nil {
		return false
	}
	for _, source := range sources {
		if source.Enabled && source.BaseURL != "" && source.KeyConfigured {
			return true
		}
	}
	return false
}

func (cpaUsageRefreshHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	refreshed, failed, skipped, err := refreshCPAUsageSnapshots(ctx, DefaultCPAClient, time.Now().Add(-cpaUsageRefreshCutoff), cpaUsageRefreshBatchSize)
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	result := map[string]int{"refreshed": refreshed, "failed": failed, "skipped": skipped}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, result, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func init() {
	RegisterSystemTaskHandler(cpaUsageRefreshHandler{})
}

// RefreshCPAUsageSnapshotsForTest exposes the refresh cycle to integration
// tests with an explicit database, cutoff and batch size.
func RefreshCPAUsageSnapshotsForTest(ctx context.Context, database *gorm.DB, cutoff time.Time, limit int) (int, error) {
	refreshed, _, _, err := refreshCPAUsageSnapshots(ctx, &CPAClient{Database: database}, cutoff, limit)
	return refreshed, err
}

// refreshCPAUsageSnapshots refreshes stale snapshots. Credentials are grouped by
// source and each source is processed sequentially, so one source never
// receives concurrent provider probes. Disabled credentials and credentials in
// backoff are skipped without a request. A provider refusal is persisted and
// counted as refreshed; a management or transport failure wrote nothing and is
// counted as failed, so the task result never claims work it did not do.
func refreshCPAUsageSnapshots(ctx context.Context, client *CPAClient, cutoff time.Time, limit int) (refreshed, failed, skipped int, err error) {
	if client == nil {
		client = DefaultCPAClient
	}
	candidates, err := model.ListCPAUsageRefreshCandidates(ctx, client.database(), cutoff.Unix(), limit)
	if err != nil {
		return 0, 0, 0, err
	}
	groups := make(map[int][]model.CPAUsageRefreshCandidate, len(candidates))
	order := make([]int, 0, len(candidates))
	for _, candidate := range candidates {
		if _, seen := groups[candidate.SourceID]; !seen {
			order = append(order, candidate.SourceID)
		}
		groups[candidate.SourceID] = append(groups[candidate.SourceID], candidate)
	}
	// Rotate every examined candidate to the back of the queue even when this
	// cycle skips it or fails to touch the provider: otherwise a batch full of
	// skipped rows would pin the head and starve every other source.
	defer func() {
		if len(candidates) == 0 || client.database() == nil {
			return
		}
		// A cancelled cycle still rotates what it examined; the outcome of a
		// probe that never ran must not pin the queue head.
		touchCtx := context.WithoutCancel(ctx)
		if touchErr := model.TouchCPAUsageRefreshAttempt(touchCtx, client.database(), candidates); touchErr != nil && common.DebugEnabled {
			logger.LogDebug(touchCtx, "cpa usage refresh: could not rotate queue: %s", touchErr.Error())
		}
	}()
	for _, sourceID := range order {
		if ctx.Err() != nil {
			return refreshed, failed, skipped, ctx.Err()
		}
		source, sourceErr := model.GetCPASource(ctx, sourceID, client.database())
		if sourceErr != nil {
			// A deleted or now-disabled source drops out of the queue on the next
			// pass; it is skipped, not an error for the whole cycle.
			skipped += len(groups[sourceID])
			continue
		}
		if !source.Enabled {
			skipped += len(groups[sourceID])
			continue
		}
		listed, listErr := client.ListSourceCredentials(ctx, sourceID)
		if listErr != nil {
			// Without the credential list nothing can be probed, so the whole
			// source is a management failure rather than refreshed work.
			failed += len(groups[sourceID])
			continue
		}
		known := make(map[string]CPACredential, len(listed.Items))
		for _, credential := range listed.Items {
			known[credential.AuthIndex] = credential
		}
		for _, candidate := range groups[sourceID] {
			if ctx.Err() != nil {
				return refreshed, failed, skipped, ctx.Err()
			}
			credential, found := known[candidate.AuthIndex]
			if !found || credential.Disabled || !CPAUsageSupported(credential.Provider) {
				skipped++
				continue
			}
			if cpaUsageInBackoff(candidate, time.Now()) {
				skipped++
				continue
			}
			// Randomized spacing keeps a large source from probing every
			// credential in one burst. The delay is context-aware.
			if delay := cpaUsageJitter(candidate.AuthIndex); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return refreshed, failed, skipped, ctx.Err()
				case <-timer.C:
				}
			}
			_, refreshErr := client.RefreshCredentialUsageWithSnapshot(ctx, sourceID, source.Revision, candidate.AuthIndex, true)
			switch {
			case refreshErr == nil:
				refreshed++
			case errors.Is(refreshErr, ErrCPAUsageUnsupported), errors.Is(refreshErr, ErrCPACredentialNotFound):
				skipped++
			case errors.Is(refreshErr, ErrCPAUsageAuth), errors.Is(refreshErr, ErrCPARateLimited), errors.Is(refreshErr, ErrCPAResponse):
				// The provider answered with a refusal; the outcome was persisted as
				// an error class that keeps the last good usage.
				refreshed++
			default:
				// Management, gate, busy, uncertain or transport failure: nothing was
				// written to the snapshot, so this is not refreshed work.
				failed++
			}
		}
	}
	if common.DebugEnabled {
		logger.LogDebug(ctx, "cpa usage refresh: refreshed=%d failed=%d skipped=%d", refreshed, failed, skipped)
	}
	return refreshed, failed, skipped, nil
}

// cpaUsageInBackoff reports whether a previous rate-limit or auth failure is
// still inside its wait window.
func cpaUsageInBackoff(candidate model.CPAUsageRefreshCandidate, now time.Time) bool {
	if candidate.ErrorCode != cpaUsageRateLimited && candidate.ErrorCode != cpaUsageAuthFailure {
		return false
	}
	return candidate.ErrorAt > 0 && now.Sub(time.Unix(candidate.ErrorAt, 0)) < cpaUsageRefreshBackoff
}

// cpaUsageJitter derives a stable per-credential delay so tests can assert the
// schedule without sleeping on a random value.
func cpaUsageJitter(authIndex string) time.Duration {
	if cpaUsageRefreshJitterMax <= 0 {
		return 0
	}
	sum := 0
	for _, character := range authIndex {
		sum = (sum*31 + int(character)) % 1_000_003
	}
	return time.Duration(sum) * cpaUsageRefreshJitterMax / 1_000_003
}
