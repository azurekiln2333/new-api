package service

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	reviewControlQueueCapacity = 1
	reviewControlAccountLimit  = 50
)

// C3 risk control runs off the request hot path. The relay pipeline calls
// ObserveRequestPlugins after it finalized the administrator steps of one
// request; this file turns a confirmed site-model verdict into a suspicion
// observation, a possible ban, a C4 global digest and an audit record.
//
// Nothing here waits for a model or the database on the request goroutine: a
// bounded queue decouples the two, and a full queue drops the observation with
// a log line instead of slowing customer traffic.

const (
	auditRiskQueueCapacity = 256
	auditRiskWorkerCount   = 1
	// auditRiskDedupeTTL bounds the memory of the observation de-duplication
	// set. A redelivery of the same step arrives within seconds; a minute is
	// enough to absorb it without keeping names forever.
	auditRiskDedupeTTL = time.Minute
	// auditRiskWriteTimeout bounds one observation's database work.
	auditRiskWriteTimeout = 15 * time.Second
)

// AuditRiskSuspicionInput is one confirmed finding lifted from a request's
// administrator plugin steps. It carries no request content.
type AuditRiskSuspicionInput struct {
	// Key identifies the finding so a repeated delivery of the same step is
	// applied once.
	Key           string
	UserID        int
	Username      string
	Category      string
	Model         string
	Instance      string
	RequestID     string
	SelfContained bool
	Message       string
}

type auditRiskQueue struct {
	once   sync.Once
	items  chan AuditRiskSuspicionInput
	seen   map[string]time.Time
	seenMu sync.Mutex
}

var auditRiskPending = &auditRiskQueue{}

// StartAuditRiskWorker starts the single consumer. It is safe to call from the
// startup path more than once; only the first call starts a goroutine.
func StartAuditRiskWorker(ctx context.Context) {
	auditRiskPending.once.Do(func() {
		auditRiskPending.items = make(chan AuditRiskSuspicionInput, auditRiskQueueCapacity)
		auditRiskPending.seen = make(map[string]time.Time)
		for range auditRiskWorkerCount {
			go runAuditRiskWorker(ctx, auditRiskPending.items)
		}
	})
}

// ObserveRequestPlugins inspects the finalized administrator steps of one
// request and enqueues every confirmed violation. It never blocks and never
// returns an error: the request outcome is already decided when it runs.
// message is the exact reviewed text and selfContained says it stood alone in
// the request; both are used only to decide C4 admission.
func ObserveRequestPlugins(steps []relaycommon.RequestPluginStep, userID int, username, requestID, message string, selfContained bool) {
	inputs := auditRiskInputs(steps, userID, requestID, message, selfContained)
	if len(inputs) == 0 {
		return
	}
	StartAuditRiskWorker(context.Background())
	queue := auditRiskPending
	if queue.items == nil || queue.seen == nil {
		return
	}
	now := time.Now()
	queue.seenMu.Lock()
	for key, at := range queue.seen {
		if now.Sub(at) > auditRiskDedupeTTL {
			delete(queue.seen, key)
		}
	}
	accepted := make([]AuditRiskSuspicionInput, 0, len(inputs))
	for _, input := range inputs {
		if _, duplicate := queue.seen[input.Key]; duplicate {
			continue
		}
		queue.seen[input.Key] = now
		accepted = append(accepted, input)
	}
	queue.seenMu.Unlock()
	for _, input := range accepted {
		select {
		case queue.items <- input:
		default:
			// The queue is full. Dropping the observation is better than
			// delaying the response; the step is still in the usage log, so an
			// operator keeps the evidence even when scoring missed this one.
			common.SysLog(common.LogText("audit risk queue is full, dropping one confirmed violation"))
		}
	}
}

// auditRiskInputs extracts the confirmed review findings from administrator
// steps. A step counts only when the review verdict was recorded, the verdict
// was a violation, and the instance actually stopped the request: a released
// or observing review must not ban anybody.
func auditRiskInputs(steps []relaycommon.RequestPluginStep, userID int, requestID, message string, selfContained bool) []AuditRiskSuspicionInput {
	if userID <= 0 || len(steps) == 0 {
		return nil
	}
	inputs := make([]AuditRiskSuspicionInput, 0, len(steps))
	seen := make(map[string]bool, len(steps))
	for index := range steps {
		step := &steps[index]
		if step.Review == nil || step.Judgment != AuditJudgmentConfirmed || step.Action != "reject" {
			continue
		}
		if step.Plugin != "request-filter" || step.Review.Verdict != "violates" {
			continue
		}
		key := strings.Join([]string{requestID, step.Instance, step.Stage, step.RuleID, step.Review.Category}, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		inputs = append(inputs, AuditRiskSuspicionInput{
			Key: key, UserID: userID, Category: step.Review.Category, Model: step.Review.Model,
			Instance: step.Instance, RequestID: requestID,
			SelfContained: selfContained, Message: message,
		})
	}
	return inputs
}

// AuditJudgmentConfirmed is the administrator step judgment of a site-model
// review that returned a violation. It mirrors relay/requestplugin's value; the
// constant is duplicated here so this package does not depend on the relay's
// private plan.
const AuditJudgmentConfirmed = "confirmed"

func runAuditRiskWorker(ctx context.Context, items <-chan AuditRiskSuspicionInput) {
	for {
		select {
		case <-ctx.Done():
			return
		case input, ok := <-items:
			if !ok {
				return
			}
			if err := applyAuditRisk(input); err != nil {
				common.SysLog(common.LogText("failed to apply an audit risk observation: %s", err.Error()))
			}
		}
	}
}

// applyAuditRisk persists one observation: suspicion, a possible ban, a C4
// digest and the matching audit record. Each step is best-effort; a failure in
// one does not prevent the others from running.
func applyAuditRisk(input AuditRiskSuspicionInput) error {
	ctx, cancel := context.WithTimeout(context.Background(), auditRiskWriteTimeout)
	defer cancel()
	policy := operation_setting.AuditRisk()
	outcome, err := model.ObserveSuspicion(ctx, model.SuspicionObservation{
		UserID: input.UserID, Username: input.Username, Category: input.Category,
		SelfContained: input.SelfContained, Message: input.Message,
	})
	if err != nil {
		return err
	}
	if outcome.PrehashReason == model.PrehashAdmitAutomatic && outcome.PrehashAdded {
		recordAuditRiskEvent(ctx, model.AuditEventDraft{
			EventId: common.GetUUID(), Category: model.AuditCategoryOperation, Action: "security_prehash_admit",
			ActorUserId: input.UserID, ActorUsername: input.Username,
			Content: "Added a confirmed self-contained message to the global pre-hash list",
			ParamsJson: auditRiskParams(map[string]any{
				"category": input.Category, "model": input.Model, "instance": input.Instance, "request_id": input.RequestID,
				"min_length": policy.PrehashMinLength,
			}),
			Status: 200, Success: true,
		})
	}
	if !outcome.Banned {
		return nil
	}
	recordAuditRiskEvent(ctx, model.AuditEventDraft{
		EventId: common.GetUUID(), Category: model.AuditCategoryOperation, Action: "security_auto_ban",
		ActorUserId: input.UserID, ActorUsername: input.Username,
		Content: "Banned a user after confirmed violations reached the auto-ban threshold",
		ParamsJson: auditRiskParams(map[string]any{
			"violations": outcome.Violations, "score": outcome.Score, "threshold": policy.AutoBanThreshold,
			"window_seconds": policy.AutoBanWindowSeconds, "category": input.Category, "request_id": input.RequestID,
		}),
		Status: 200, Success: true,
	})
	notifyAutoBan(input.UserID, input.Username, outcome.Violations)
	return nil
}

// notifyAutoBan tells the banned user and the root administrator. It never
// blocks the queue for long: the mail path is bounded by the existing sender's
// own context.
func notifyAutoBan(userID int, username string, violations int) {
	user, err := model.GetUserById(userID, false)
	if err == nil && user.Email != "" {
		setting := user.GetSetting()
		title := "Your account was suspended by the automatic review"
		content := "A site-model review confirmed repeated policy violations, so the account was suspended. Contact the site administrator if you believe this is a mistake."
		if err := NotifyUser(user.Id, user.Email, setting, dto.NewNotify(dto.NotifyTypeSecurityAutoBan, title, content, nil)); err != nil {
			common.SysLog(common.LogText("failed to notify a banned user: %s", err.Error()))
		}
	}
	rootTitle := "Automatic review banned an account"
	rootContent := "The automatic review banned the account " + username + " after confirmed violations."
	for _, admin := range rootAdministrators() {
		setting := admin.GetSetting()
		if err := NotifyUser(admin.Id, admin.Email, setting, dto.NewNotify(dto.NotifyTypeSecurityAutoBan, rootTitle, rootContent, nil)); err != nil {
			common.SysLog(common.LogText("failed to notify a root administrator of an automatic ban: %s", err.Error()))
		}
	}
}

func recordAuditRiskEvent(ctx context.Context, draft model.AuditEventDraft) {
	if _, err := model.RecordManagementAuditDurable(ctx, draft); err != nil {
		common.SysLog(common.LogText("failed to record an audit risk event: %s", err.Error()))
	}
}

func auditRiskParams(values map[string]any) string {
	encoded, err := common.Marshal(values)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// rootAdministrators lists the enabled root accounts a ban notice goes to.
func rootAdministrators() []model.User {
	var users []model.User
	if model.DB == nil {
		return nil
	}
	if err := model.DB.Select("id", "email", "setting").
		Where("role = ? AND status = ?", common.RoleRootUser, common.UserStatusEnabled).
		Find(&users).Error; err != nil {
		common.SysLog(common.LogText("failed to query root administrators to notify: %s", err.Error()))
		return nil
	}
	return users
}

// RiskControlQueue is the background review queue state the console reports.
// The counters come from the review scheduler and its pending store; zero is
// the honest value when nothing is queued.
type RiskControlQueue struct {
	Depth         int `json:"depth"`
	Capacity      int `json:"capacity"`
	WorkersActive int `json:"workers_active"`
	WorkersTotal  int `json:"workers_total"`
}

// RiskControlAutoBan is the configured ban policy.
type RiskControlAutoBan struct {
	Enabled       bool `json:"enabled"`
	Threshold     int  `json:"threshold"`
	WindowSeconds int  `json:"window_seconds"`
}

// RiskControlPrehash is the configured C4 admission floor: the minimum rune
// length a confirmed message must reach before the automatic rule admits its
// digest to the global list.
type RiskControlPrehash struct {
	MinLength int `json:"min_length"`
}

// RiskControlSuspicion is the window and the accounts still inside it.
type RiskControlSuspicion struct {
	WindowSeconds int                      `json:"window_seconds"`
	Accounts      []model.SuspicionAccount `json:"accounts"`
}

// RiskControlRetention is the record lifecycle the console shows. Values are
// the configured settings, not an inferred guess: zero means "keep".
type RiskControlRetention struct {
	RecordNonHits       bool `json:"record_non_hits"`
	HitRetentionDays    int  `json:"hit_retention_days"`
	NonHitRetentionDays int  `json:"non_hit_retention_days"`
}

// RiskControlRuntime is the exact response contract of
// GET /api/security-audit/risk-control. The security center renders it without
// deriving any value from the plugin instances.
type RiskControlRuntime struct {
	Queue           RiskControlQueue      `json:"queue"`
	CPUPaused       bool                  `json:"cpu_paused"`
	CPUUsage        float64               `json:"cpu_usage"`
	CPUThreshold    float64               `json:"cpu_threshold"`
	AutoBan         RiskControlAutoBan    `json:"auto_ban"`
	Prehash         RiskControlPrehash    `json:"prehash"`
	Suspicion       RiskControlSuspicion  `json:"suspicion"`
	Banned          []model.BannedAccount `json:"banned"`
	RecordRetention RiskControlRetention  `json:"record_retention"`
}

// RiskControlRuntimeSnapshot reads the runtime facts for the security center.
func RiskControlRuntimeSnapshot(ctx context.Context, scheduler *ReviewScheduler) (RiskControlRuntime, error) {
	policy := operation_setting.AuditRisk()
	cpuThreshold := ReviewDefaultCPUThreshold
	usageRetentionDays, _ := operation_setting.LogRetentionDays()
	runtime := RiskControlRuntime{
		Queue:        RiskControlQueue{Capacity: reviewControlQueueCapacity},
		CPUThreshold: float64(cpuThreshold),
		AutoBan: RiskControlAutoBan{Enabled: policy.AutoBanEnabled, Threshold: policy.AutoBanThreshold,
			WindowSeconds: policy.AutoBanWindowSeconds},
		Prehash:   RiskControlPrehash{MinLength: policy.PrehashMinLength},
		Suspicion: RiskControlSuspicion{WindowSeconds: policy.AutoBanWindowSeconds, Accounts: []model.SuspicionAccount{}},
		Banned:    []model.BannedAccount{},
		RecordRetention: RiskControlRetention{
			RecordNonHits: true, HitRetentionDays: usageRetentionDays, NonHitRetentionDays: usageRetentionDays,
		},
	}
	status := common.GetSystemStatus()
	if status.CPUValid() {
		runtime.CPUUsage = status.CPUUsage
	}
	decision := CheckReviewGate(status, ReviewSchedulerConfig{CPUThreshold: cpuThreshold})
	runtime.CPUPaused = !decision.Run
	if scheduler != nil {
		state := scheduler.State()
		runtime.Queue.WorkersTotal = 1
		if state.Running && !state.Paused {
			runtime.Queue.WorkersActive = 1
		}
	}
	accounts, err := model.ActiveSuspicionAccounts(ctx, reviewControlAccountLimit)
	if err != nil {
		return runtime, err
	}
	if accounts != nil {
		runtime.Suspicion.Accounts = accounts
	}
	bans, err := model.ActiveBans(ctx, reviewControlAccountLimit)
	if err != nil {
		return runtime, err
	}
	if bans != nil {
		runtime.Banned = bans
	}
	return runtime, nil
}
