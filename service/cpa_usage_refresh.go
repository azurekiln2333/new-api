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
// and a backoff after a rate-limit, authentication, management or transport
// failure. Examined rows move to the back of the queue (last_attempt_at), so a
// run that stops at its deadline is continued by the next one.
//
// The cutoff is shorter than the interval on purpose: a row fetched during one
// run is slightly younger than the interval when the next run starts, and an
// equal cutoff would skip it and refresh only every second run.
const (
	cpaUsageRefreshTaskType  = "cpa_usage_refresh"
	cpaUsageRefreshInterval  = 30 * time.Minute
	cpaUsageRefreshCutoff    = 25 * time.Minute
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
// source is enabled; a node without CPA must not create empty tasks. The source
// lookup is bounded so a slow database can never stall the scheduler tick.
func (cpaUsageRefreshHandler) Enabled() bool {
	if !common.IsMasterNode || model.DB == nil {
		return false
	}
	checkCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sources, err := model.ListCPASources(checkCtx)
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
	refreshed, failed, skipped, err := refreshCPAUsageSnapshotsWithHook(ctx, DefaultCPAClient, time.Now().Add(-cpaUsageRefreshCutoff), cpaUsageRefreshBatchSize, nil)
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	result := map[string]int{"refreshed": refreshed, "failed": failed, "skipped": skipped}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, result, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

// RefreshCPAUsageForNewSource pulls usage once right after a CPA source is
// added or re-enabled, without waiting for the 30-minute schedule. It refreshes
// the newest source first (the one just saved), then continues with any other
// stale rows the cycle would pick up. It is a no-op on a non-master node or
// when no source is enabled, so a new source follows the same single-owner rule
// as the schedule.
//
// The call runs on its own goroutine, never on the request path that created
// the source, and is bounded to 60 seconds. Errors are logged, never returned
// to the browser request that triggered it.
func RefreshCPAUsageForNewSource(database *gorm.DB, newestSourceID int) {
	if !common.IsMasterNode || database == nil || newestSourceID <= 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		client := &CPAClient{Database: database}
		source, err := model.GetCPASource(ctx, newestSourceID, database)
		if err != nil || !source.Enabled || source.BaseURL == "" {
			return
		}
		listed, err := client.ListSourceCredentials(ctx, newestSourceID)
		if err != nil {
			logger.LogWarn(ctx, common.LogText("cpa usage refresh after new source failed: %v", err))
			return
		}
		for _, credential := range listed.Items {
			if ctx.Err() != nil {
				return
			}
			if credential.Disabled || !CPAUsageSupported(credential.Provider) {
				continue
			}
			if _, err := client.RefreshCredentialUsageWithSnapshot(ctx, newestSourceID, source.Revision, credential.AuthIndex, true); err != nil {
				logger.LogWarn(ctx, common.LogText("cpa usage refresh after new source failed: %v", err))
			}
		}
	}()
}

func init() {
	RegisterSystemTaskHandler(cpaUsageRefreshHandler{})
}

// RefreshCPAUsageSnapshotsForTest exposes the refresh cycle to integration
// tests with an explicit database, cutoff and batch size.
func RefreshCPAUsageSnapshotsForTest(ctx context.Context, database *gorm.DB, cutoff time.Time, limit int) (int, error) {
	refreshed, _, _, err := refreshCPAUsageSnapshotsWithHook(ctx, &CPAClient{Database: database}, cutoff, limit, nil)
	return refreshed, err
}

// refreshCPAUsageSnapshots refreshes stale snapshots, then pulls usage for
// credentials of enabled sources that have no snapshot yet. Credentials are
// grouped by source and each source is processed sequentially, so one source
// never receives concurrent provider probes. Disabled credentials and
// credentials in backoff are skipped without a request. A provider refusal is
// persisted and counted as refreshed; a management or transport failure also
// persists an error class (so the row enters its backoff) and is counted as
// failed, so the task result never claims work it did not do.
func refreshCPAUsageSnapshots(ctx context.Context, client *CPAClient, cutoff time.Time, limit int) (refreshed, failed, skipped int, err error) {
	return refreshCPAUsageSnapshotsWithHook(ctx, client, cutoff, limit, nil)
}

// refreshCPAUsageSnapshotsWithHook is refreshCPAUsageSnapshots with an optional
// post-probe hook so tests can stop a cycle mid-batch without sleeping.
func refreshCPAUsageSnapshotsWithHook(ctx context.Context, client *CPAClient, cutoff time.Time, limit int, afterProbe func(authIndex string)) (refreshed, failed, skipped int, err error) {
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
	// cycle skipped it or failed to touch the provider: otherwise a batch full
	// of skipped rows would pin the head and starve every other source. Rows a
	// stopped cycle never reached keep their place and come first next time.
	examined := make([]model.CPAUsageRefreshCandidate, 0, len(candidates))
	defer func() {
		touchCtx := context.WithoutCancel(ctx)
		if touchErr := model.TouchCPAUsageRefreshAttempt(touchCtx, client.database(), examined); touchErr != nil {
			logger.LogWarn(touchCtx, common.LogText("cpa usage refresh could not rotate its queue: %v", touchErr))
		}
	}()
	probe := func(sourceID int, revision, authIndex string) error {
		// Spacing keeps a large source from probing every credential in one burst.
		timer := time.NewTimer(cpaUsageJitter(authIndex))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		_, refreshErr := client.RefreshCredentialUsageWithSnapshot(ctx, sourceID, revision, authIndex, true)
		if afterProbe != nil {
			afterProbe(authIndex)
		}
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
			// Management, gate, busy, uncertain or transport failure: not
			// refreshed work.
			failed++
		}
		return nil
	}
	unavailable := map[int]bool{}
	for _, sourceID := range order {
		// Rows inside their backoff are settled before the credential list is
		// requested, so a source that just failed is left alone completely.
		due := make([]model.CPAUsageRefreshCandidate, 0, len(groups[sourceID]))
		for _, candidate := range groups[sourceID] {
			if cpaUsageInBackoff(candidate, time.Now()) {
				skipped++
				examined = append(examined, candidate)
				continue
			}
			due = append(due, candidate)
		}
		if len(due) == 0 {
			continue
		}
		if ctx.Err() != nil {
			return refreshed, failed, skipped, ctx.Err()
		}
		source, sourceErr := model.GetCPASource(ctx, sourceID, client.database())
		if sourceErr != nil || !source.Enabled {
			// A source deleted or disabled during the cycle is skipped, not an
			// error for the whole cycle.
			skipped += len(due)
			examined = append(examined, due...)
			continue
		}
		listed, listErr := client.ListSourceCredentials(ctx, sourceID)
		if ctx.Err() != nil {
			return refreshed, failed, skipped, ctx.Err()
		}
		if listErr != nil {
			// Without the credential list nothing can be probed, so the whole
			// source is a management failure rather than refreshed work.
			unavailable[sourceID] = true
			failed += len(due)
			examined = append(examined, due...)
			continue
		}
		known := make(map[string]CPACredential, len(listed.Items))
		for _, credential := range listed.Items {
			known[credential.AuthIndex] = credential
		}
		for _, candidate := range due {
			credential, found := known[candidate.AuthIndex]
			if !found || credential.Disabled || !CPAUsageSupported(credential.Provider) {
				skipped++
				examined = append(examined, candidate)
				continue
			}
			if probeErr := probe(sourceID, source.Revision, candidate.AuthIndex); probeErr != nil {
				return refreshed, failed, skipped, probeErr
			}
			examined = append(examined, candidate)
			if ctx.Err() != nil {
				return refreshed, failed, skipped, ctx.Err()
			}
		}
	}

	// A credential nobody opened yet has no snapshot row and therefore never
	// becomes a candidate, so the rest of the batch goes to those.
	remaining := limit - len(candidates)
	if remaining <= 0 {
		return refreshed, failed, skipped, nil
	}
	sources, err := model.ListCPASources(ctx, client.database())
	if err != nil {
		return refreshed, failed, skipped, err
	}
	for _, source := range sources {
		if !source.Enabled || source.BaseURL == "" || !source.KeyConfigured || unavailable[source.Id] {
			continue
		}
		stored, storedErr := model.GetCPAUsageSnapshots(ctx, client.database(), source.Id, source.Revision)
		if storedErr != nil {
			return refreshed, failed, skipped, storedErr
		}
		if cpaUsageSourceInBackoff(stored, time.Now()) {
			continue
		}
		listed, listErr := client.ListSourceCredentials(ctx, source.Id)
		if ctx.Err() != nil {
			return refreshed, failed, skipped, ctx.Err()
		}
		if listErr != nil {
			logger.LogWarn(ctx, common.LogText("cpa usage refresh could not list source %d: %v", source.Id, listErr))
			continue
		}
		for _, credential := range listed.Items {
			if stored[credential.AuthIndex] != nil || credential.Disabled || !CPAUsageSupported(credential.Provider) {
				continue
			}
			if remaining == 0 {
				return refreshed, failed, skipped, nil
			}
			remaining--
			if probeErr := probe(source.Id, source.Revision, credential.AuthIndex); probeErr != nil {
				return refreshed, failed, skipped, probeErr
			}
			if ctx.Err() != nil {
				return refreshed, failed, skipped, ctx.Err()
			}
		}
	}
	return refreshed, failed, skipped, nil
}

// cpaUsageSourceInBackoff reports whether the management endpoint itself failed
// moments ago. Provider refusals only concern their own credential.
func cpaUsageSourceInBackoff(stored map[string]*model.CPACredentialUsageSnapshot, now time.Time) bool {
	for _, row := range stored {
		switch row.ErrorCode {
		case "network", "timeout", "uncertain":
			if cpaUsageInBackoff(model.CPAUsageRefreshCandidate{ErrorCode: row.ErrorCode, ErrorAt: row.ErrorAt}, now) {
				return true
			}
		}
	}
	return false
}

// cpaUsageInBackoff reports whether a previous refusal or failure is still
// inside its wait window. Provider classes (rate_limit, auth, response),
// management/transport classes (network, timeout, uncertain) and management
// gate rejections all back off; a plain skipped row never does.
func cpaUsageInBackoff(candidate model.CPAUsageRefreshCandidate, now time.Time) bool {
	if candidate.ErrorCode == "" || candidate.ErrorAt <= 0 {
		return false
	}
	return now.Sub(time.Unix(candidate.ErrorAt, 0)) < cpaUsageRefreshBackoff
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
