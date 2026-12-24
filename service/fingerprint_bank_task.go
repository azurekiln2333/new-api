package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/lmfp"
)

// fingerprintBankFinishTimeout bounds the terminal write of an update task; it
// runs on a detached context so a cancelled runner cannot lose the outcome.
const fingerprintBankFinishTimeout = 10 * time.Second

// FingerprintBankTaskState is the console view of the newest bank update task.
// It is independent of any browser connection: a reload reads the same row.
type FingerprintBankTaskState struct {
	TaskID     string                 `json:"task_id"`
	Status     model.SystemTaskStatus `json:"status"`
	Active     bool                   `json:"active"`
	Error      string                 `json:"error,omitempty"`
	BankStatus *FingerprintBankStatus `json:"bank_status,omitempty"`
}

// FingerprintBankTaskResult is stored in the finished task row, so a completed
// update reports the bank it adopted.
type FingerprintBankTaskResult struct {
	Status FingerprintBankStatus `json:"status"`
}

// FingerprintBankTaskPayload carries who started the update and the release
// they confirmed, so the finished audit event names the operator, not the
// background runner.
type FingerprintBankTaskPayload struct {
	DetectorSHA256 string `json:"detector_sha256,omitempty"`
	ActorID        int    `json:"actor_id,omitempty"`
}

// fingerprintBankUpdateHandler runs the queued update on the system task
// runner. The download, checksum and activation are the same code path the
// synchronous update used; only the caller changed.
type fingerprintBankUpdateHandler struct{}

func (fingerprintBankUpdateHandler) Type() string {
	return model.SystemTaskTypeFingerprintBankUpdate
}

// newFingerprintBankFetcherForUpdate builds the fetcher the background update
// task uses. Production uses the fixed official sources; tests in other
// packages replace it to point at a local published server.
var newFingerprintBankFetcherForUpdate = newFingerprintBankFetcher

func (fingerprintBankUpdateHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := FingerprintBankTaskPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		finishFingerprintBankTask(task, runnerID, model.SystemTaskStatusFailed, nil, err.Error())
		return
	}
	// The runner context is detached from the HTTP request that queued the task,
	// so closing the page never cancels the download.
	fetcher := newFingerprintBankFetcherForUpdate()
	if expected := strings.ToLower(strings.TrimSpace(payload.DetectorSHA256)); expected != "" {
		fetcher.expectedDetector = expected
	}
	status, err := fingerprintBankUpdate(ctx, fetcher, payload.ActorID)
	if err != nil {
		RecordFingerprintBankTaskAudit("fingerprint_bank.update_failed", payload.ActorID, map[string]any{"reason": err.Error()})
		finishFingerprintBankTask(task, runnerID, model.SystemTaskStatusFailed, nil, err.Error())
		return
	}
	params := map[string]any{"built_at": status.BuiltAt, "model_count": status.ModelCount}
	if status.LastError != "" {
		params["local_activation_warning"] = status.LastError
	}
	RecordFingerprintBankTaskAudit("fingerprint_bank.update", payload.ActorID, params)
	finishFingerprintBankTask(task, runnerID, model.SystemTaskStatusSucceeded, FingerprintBankTaskResult{Status: status}, "")
}

func finishFingerprintBankTask(task *model.SystemTask, runnerID string, status model.SystemTaskStatus, result any, errorMessage string) {
	finishCtx, cancel := context.WithTimeout(context.Background(), fingerprintBankFinishTimeout)
	defer cancel()
	if err := model.FinishSystemTaskWithContext(finishCtx, task.TaskID, runnerID, status, result, errorMessage); err != nil {
		logSystemTaskLockError(finishCtx, task, err)
	}
}

// StartFingerprintBankUpdateTask validates the request and queues the update
// without waiting for the download. It returns the active task and whether a
// new task row was created; a second click while one is queued returns that
// same task.
func StartFingerprintBankUpdateTask(expectedDetector string, actorID int) (*model.SystemTask, bool, error) {
	if fingerprintBankDirectoryOverride() {
		return nil, false, ErrFingerprintBankDirectoryOverride
	}
	expected := strings.ToLower(strings.TrimSpace(expectedDetector))
	if expected != "" {
		// The release the administrator confirmed is checked before queueing, so
		// a changed publication is refused on the request and never queued.
		published, err := publishedFingerprintBankDetector()
		if err != nil {
			return nil, false, err
		}
		if published != expected {
			return nil, false, ErrFingerprintBankChanged
		}
	}
	payload := FingerprintBankTaskPayload{DetectorSHA256: expected, ActorID: actorID}
	task, created, err := EnqueueSystemTask(model.SystemTaskTypeFingerprintBankUpdate, payload)
	if err != nil {
		return nil, false, err
	}
	if created {
		RecordFingerprintBankTaskAudit("fingerprint_bank.update_started", actorID, map[string]any{"task_id": task.TaskID})
	}
	return task, created, nil
}

// publishedFingerprintBankDetector reports the detector digest the fixed
// sources publish now, reading only bundle.json.
func publishedFingerprintBankDetector() (string, error) {
	fetcher := newFingerprintBankFetcherForUpdate()
	fetchCtx, cancel := context.WithTimeout(context.Background(), fingerprintBankBundleTimeout)
	defer cancel()
	var failures []string
	for _, source := range fetcher.sources {
		bundleBytes, err := fetcher.get(fetchCtx, source, "bundle.json", fingerprintBankMaxBundleBytes, fingerprintBankBundleTimeout)
		if err != nil {
			failures = append(failures, source+" ("+err.Error()+")")
			continue
		}
		bundle, err := lmfp.ParseBundle(bundleBytes)
		if err != nil {
			failures = append(failures, source+" ("+err.Error()+")")
			continue
		}
		return bundle.Detector().SHA256, nil
	}
	return "", errors.New("the published reference bank could not be read: " + strings.Join(failures, ", "))
}

// FingerprintBankUpdateTaskSnapshot reports the newest bank update task for the
// console. A pending or running task is active; a finished one reports its
// outcome and stops polling.
func FingerprintBankUpdateTaskSnapshot() (*FingerprintBankTaskState, error) {
	task, err := model.FindLatestSystemTask(model.SystemTaskTypeFingerprintBankUpdate)
	if err != nil || task == nil {
		return nil, err
	}
	state := &FingerprintBankTaskState{
		TaskID: task.TaskID,
		Status: task.Status,
		Active: task.Status == model.SystemTaskStatusPending || task.Status == model.SystemTaskStatusRunning,
		Error:  task.Error,
	}
	if task.Status == model.SystemTaskStatusSucceeded && task.Result != "" {
		var result FingerprintBankTaskResult
		if common.UnmarshalJsonStr(task.Result, &result) == nil {
			state.BankStatus = &result.Status
		}
	}
	return state, nil
}

// FingerprintBankAuditWrite is the audit sink the background task writes to.
// The controller sets it to the same durable outbox path the request handlers
// use, so a finished update lands in the operator-owned audit trail without a
// request context.
var FingerprintBankAuditWrite = func(draft model.AuditEventDraft) error {
	_, err := model.RecordManagementAuditDurable(context.Background(), draft)
	return err
}

// fingerprintBankAuditContent renders the English baseline sentence for the
// bank update audit actions, mirroring the controller's template table so a
// task-side event carries the same readable content as a request-side one.
func fingerprintBankAuditContent(action string, params map[string]any) string {
	switch action {
	case "fingerprint_bank.update":
		return fmt.Sprintf("Updated the fingerprint reference bank to %v (%v models)", params["built_at"], params["model_count"])
	case "fingerprint_bank.update_started":
		return "Started updating the fingerprint reference bank"
	case "fingerprint_bank.update_failed":
		return fmt.Sprintf("Failed to update the fingerprint reference bank: %v", params["reason"])
	}
	return action
}

// RecordFingerprintBankTaskAudit writes one operator-owned audit event from the
// background task. The actor is the one captured when the update was queued;
// the runner has no *gin.Context of its own.
func RecordFingerprintBankTaskAudit(action string, actorID int, params map[string]any) {
	if actorID <= 0 {
		return
	}
	username, _ := model.GetUsernameById(actorID, false)
	draft := model.AuditEventDraft{
		EventId:       common.NewRequestId(),
		Category:      model.AuditCategoryOperation,
		Action:        action,
		ActorUserId:   actorID,
		ActorUsername: username,
		Success:       action != "fingerprint_bank.update_failed",
		Content:       fingerprintBankAuditContent(action, params),
	}
	if encoded, err := common.Marshal(params); err == nil {
		draft.ParamsJson = string(encoded)
	}
	if err := FingerprintBankAuditWrite(draft); err != nil {
		logger.LogWarn(context.Background(), common.LogText("fingerprint bank audit event %s could not be recorded", action))
	}
}

// StubFingerprintBankUpdateFetcher points the background update at the given
// sources and returns a restore function. Callers register it with the
// testing.T cleanup of their own test package.
func StubFingerprintBankUpdateFetcher(sources []string) func() {
	previous := newFingerprintBankFetcherForUpdate
	newFingerprintBankFetcherForUpdate = func() *fingerprintBankFetcher {
		return &fingerprintBankFetcher{
			client:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
			sources: sources,
		}
	}
	return func() { newFingerprintBankFetcherForUpdate = previous }
}
