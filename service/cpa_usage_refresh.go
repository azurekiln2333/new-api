package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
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
// failure. A run that stops at its deadline pins the last snapshot id it
// examined and the next run resumes after it.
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

// cpaUsageRefreshPayload carries the snapshot cursor between runs. A run that
// stopped early writes its cursor into the payload of the next task so the
// next run continues from the row after it.
type cpaUsageRefreshPayload struct {
	AfterSnapshotID int `json:"after_snapshot_id,omitempty"`
}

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
	payload := cpaUsageRefreshPayload{}
	if task.DecodePayload(&payload) != nil || payload.AfterSnapshotID < 0 {
		failSystemTask(task, runnerID, errors.New("invalid cpa usage refresh payload"))
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cursorBefore := cpaUsageRefreshCursor(DefaultCPAClient.database())
	if payload.AfterSnapshotID > cursorBefore {
		cursorBefore = payload.AfterSnapshotID
	}
	setCPAUsageRefreshCursor(DefaultCPAClient.database(), cursorBefore)
	refreshed, failed, skipped, err := refreshCPAUsageSnapshotsWithHook(ctx, DefaultCPAClient, time.Now().Add(-cpaUsageRefreshCutoff), cpaUsageRefreshBatchSize, nil)
	if err != nil {
		// A timeout or cancellation leaves the cursor pinned so the next run
		// resumes from the row that was interrupted rather than from the head.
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

// refreshCPAUsageSnapshots refreshes stale snapshots. Credentials are grouped by
// source and each source is processed sequentially, so one source never
// receives concurrent provider probes. Disabled credentials and credentials in
// backoff are skipped without a request. A provider refusal is persisted and
// counted as refreshed; a management or transport failure also persists an
// error class (so the row enters its backoff) and is counted as failed, so the
// task result never claims work it did not do.
func refreshCPAUsageSnapshots(ctx context.Context, client *CPAClient, cutoff time.Time, limit int) (refreshed, failed, skipped int, err error) {
	return refreshCPAUsageSnapshotsWithHook(ctx, client, cutoff, limit, nil)
}

// refreshCPAUsageSnapshotsWithHook is refreshCPAUsageSnapshots with an optional
// post-probe hook so tests can stop a cycle mid-batch without sleeping.
func refreshCPAUsageSnapshotsWithHook(ctx context.Context, client *CPAClient, cutoff time.Time, limit int, afterProbe func(model.CPAUsageRefreshCandidate)) (refreshed, failed, skipped int, err error) {
	if client == nil {
		client = DefaultCPAClient
	}
	cursor := cpaUsageRefreshCursor(client.database())
	candidates, err := model.ListCPAUsageRefreshCandidatesAfter(ctx, client.database(), cutoff.Unix(), limit, cursor)
	if err != nil {
		return 0, 0, 0, err
	}
	if cursor > 0 && len(candidates) == 0 {
		// Nothing left after the pinned cursor: wrap around to the head instead of
		// waiting one full interval with an empty cycle.
		setCPAUsageRefreshCursor(client.database(), 0)
		candidates, err = model.ListCPAUsageRefreshCandidatesAfter(ctx, client.database(), cutoff.Unix(), limit, 0)
		if err != nil {
			return 0, 0, 0, err
		}
	}
	examined := 0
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
	// A cancelled cycle still rotates what it examined, but a probe that was
	// never reached must not be touched: the cursor resumes right after the
	// last examined row, so those rows come back on the next cycle.
		ready := candidates
		if len(ready) > 0 && examined < len(ready) {
			ready = ready[:examined]
		}
		touchCtx := context.WithoutCancel(ctx)
		if touchErr := model.TouchCPAUsageRefreshAttempt(touchCtx, client.database(), ready); touchErr != nil && common.DebugEnabled {
			logger.LogDebug(touchCtx, "cpa usage refresh: could not rotate queue: %s", touchErr.Error())
		}
	}()
	finished := true
	for _, sourceID := range order {
		if ctx.Err() != nil {
			finished = false
			break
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
		logger.LogDebug(ctx, "cpa usage refresh debug: source=%d items=%d candidates=%d", sourceID, len(listed.Items), len(groups[sourceID]))
		common.SysError(fmt.Sprintf("cpa usage refresh debug: source=%d items=%d candidates=%d", sourceID, len(listed.Items), len(groups[sourceID])))
		for _, credential := range listed.Items {
			common.SysError(fmt.Sprintf("cpa usage refresh debug: item auth=%q provider=%q disabled=%v", credential.AuthIndex, credential.Provider, credential.Disabled))
		}
		known := make(map[string]CPACredential, len(listed.Items))
		for _, credential := range listed.Items {
			known[credential.AuthIndex] = credential
		}
		for _, candidate := range groups[sourceID] {
			if ctx.Err() != nil {
				finished = false
				break
			}
			credential, found := known[candidate.AuthIndex]
			if !found || credential.Disabled || !CPAUsageSupported(credential.Provider) {
				skipped++
				examined++
				continue
			}
			if cpaUsageInBackoff(candidate, time.Now()) {
				// The row is inside its failure backoff: it stays a candidate
				// (the error is still on it) but must not be probed again.
				skipped++
				examined++
				continue
			}
			// Backoff expired, or there was none: probe the provider.
			// Randomized spacing keeps a large source from probing every
			// credential in one burst. The delay is context-aware.
			if delay := cpaUsageJitter(candidate.AuthIndex); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					finished = false
					break
				case <-timer.C:
				}
				if ctx.Err() != nil {
					finished = false
					break
				}
			}
			_, refreshErr := client.RefreshCredentialUsageWithSnapshot(ctx, sourceID, source.Revision, candidate.AuthIndex, true)
			if afterProbe != nil {
				afterProbe(candidate)
			}
			examined++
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
				// Management, gate, busy, uncertain or transport failure. The
				// failure is persisted as an error class so the row enters its
				// backoff, but it is not refreshed work.
				failed++
			}
			if ctx.Err() != nil {
				finished = false
				break
			}
		}
		if ctx.Err() != nil {
			finished = false
			break
		}
	}
	if finished {
		setCPAUsageRefreshCursor(client.database(), 0)
	} else {
		setCPAUsageRefreshCursor(client.database(), model.CPAUsageRefreshNextCursor(candidates, examined))
	}
	// The returned error is the one that stops the cycle; a probe cancelled by
	// the deadline is expected and is not an error of its own.
	if !finished {
		return refreshed, failed, skipped, nil
	}
	if common.DebugEnabled {
		logger.LogDebug(ctx, "cpa usage refresh: refreshed=%d failed=%d skipped=%d", refreshed, failed, skipped)
	}
	return refreshed, failed, skipped, nil
}

// CPA usage refresh resume cursor. A cycle that stopped because its context
// ran out pins the snapshot id it last examined so the next cycle continues
// after it instead of re-probing the same head rows. It is an in-process hint
// only: the database stays the single source of truth, and a restart simply
// resets the cursor to zero.
var (
	cpaUsageRefreshCursorMu    sync.Mutex
	cpaUsageRefreshCursorByDB  = map[*gorm.DB]int{}
)

func cpaUsageRefreshCursor(database *gorm.DB) int {
	if database == nil {
		return 0
	}
	cpaUsageRefreshCursorMu.Lock()
	defer cpaUsageRefreshCursorMu.Unlock()
	return cpaUsageRefreshCursorByDB[database]
}

func setCPAUsageRefreshCursor(database *gorm.DB, id int) {
	if database == nil {
		return
	}
	cpaUsageRefreshCursorMu.Lock()
	defer cpaUsageRefreshCursorMu.Unlock()
	if id <= 0 {
		delete(cpaUsageRefreshCursorByDB, database)
		return
	}
	cpaUsageRefreshCursorByDB[database] = id
}

// lastCPAUsageRefreshCursor is the test-facing view of the resume cursor.
func lastCPAUsageRefreshCursor(ctx context.Context) int {
	return cpaUsageRefreshCursor(DefaultCPAClient.database())
}

// cpaUsageInBackoff reports whether a previous refusal or failure is still
// inside its wait window. Provider classes (rate_limit, auth, response),
// management/transport classes (network, timeout, uncertain) and management
// gate rejections all back off; a plain skipped row never does.
func cpaUsageInBackoff(candidate model.CPAUsageRefreshCandidate, now time.Time) bool {
	if candidate.AuthIndex != "" {
		common.SysError(fmt.Sprintf("cpa usage refresh debug: inBackoff auth=%s code=%q at=%d", candidate.AuthIndex, candidate.ErrorCode, candidate.ErrorAt))
	}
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
