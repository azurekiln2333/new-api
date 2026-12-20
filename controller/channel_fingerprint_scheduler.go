package controller

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/lmfp"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
)

// channelFingerprintScheduledPayload is one scheduled whitelist pass. Each pair
// is admitted and started through the same bounded service entry point as a
// manual recheck, so the CPU guard, Key eligibility and paid-probe path are
// identical.
type channelFingerprintScheduledPayload struct {
	Scheduled bool `json:"scheduled,omitempty"`
}

// channelFingerprintScheduledSummary is the durable progress/result projection.
type channelFingerprintScheduledSummary struct {
	Requested int `json:"requested"`
	Started   int `json:"started"`
	Busy      int `json:"busy"`
	Skipped   int `json:"skipped"`
	Failed    int `json:"failed"`
}

// rootFingerprintOwnerID is the configured root actor that pays for a scheduled
// probe through the unchanged channel-test path. Without a root account the pass
// is not started, so no unbilled work is created.
func rootFingerprintOwnerID() int {
	var user model.User
	if err := model.DB.Where("role = ? AND status = ?", common.RoleRootUser, common.UserStatusEnabled).
		Select("id").Order("id").First(&user).Error; err != nil {
		return 0
	}
	return user.Id
}

type channelFingerprintHandler struct{}

func (channelFingerprintHandler) Type() string { return model.SystemTaskTypeChannelFingerprint }

// Enabled reports whether a scheduled pass may be created. Scheduling is off by
// default and needs at least one whitelisted pair.
func (channelFingerprintHandler) Enabled() bool {
	settings, err := setting.ParseChannelFingerprintSettings(service.ChannelFingerprintSettingsJSON())
	if err != nil {
		return false
	}
	return common.IsMasterNode && settings.Enabled && len(settings.Whitelist) > 0
}

func (channelFingerprintHandler) Interval() time.Duration {
	settings, err := setting.ParseChannelFingerprintSettings(service.ChannelFingerprintSettingsJSON())
	if err != nil || settings.IntervalHours <= 0 {
		return time.Duration(setting.ChannelFingerprintDefaultHours) * time.Hour
	}
	return time.Duration(settings.IntervalHours) * time.Hour
}

func (channelFingerprintHandler) NewPayload() any {
	return channelFingerprintScheduledPayload{Scheduled: true}
}

// Run walks the whitelist with the configured 1–2 worker cap. A worker slot is
// held until the run reaches a terminal state, so the configured concurrency
// bounds real in-flight paid probes rather than accepted job objects. Every
// probe re-checks the fixed safety gate in the service, and the task lease
// context is passed through, so cancellation stops upstream work.
func (channelFingerprintHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := channelFingerprintScheduledPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}
	settings, err := setting.ParseChannelFingerprintSettings(service.ChannelFingerprintSettingsJSON())
	if err != nil || !settings.Enabled || len(settings.Whitelist) == 0 {
		// Scheduling was turned off (or lost its whitelist) after this row was
		// created. End successfully without spending anything.
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, nil, nil)
		return
	}
	summary := channelFingerprintScheduledSummary{Requested: len(settings.Whitelist)}
	ownerID := rootFingerprintOwnerID()
	if ownerID <= 0 {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, summary, errors.New("a root actor is required to pay for scheduled fingerprint probes"))
		return
	}
	workers := min(max(settings.Concurrency, 1), 2)
	pending := make(chan setting.ChannelFingerprintWhitelistPair)
	outcomes := make(chan channelFingerprintScheduledSummary, len(settings.Whitelist))
	var group sync.WaitGroup
	group.Go(func() {
		defer close(pending)
		for _, pair := range settings.Whitelist {
			// Re-read the latest scheduling document before handing a pair to a
			// worker: a concurrent disable or whitelist removal stops the pass
			// here instead of dispatching a snapshot of the old list.
			if !service.ScheduledFingerprintPairEligible(pair.ChannelID, pair.ModelName) {
				continue
			}
			select {
			case pending <- pair:
			case <-ctx.Done():
				return
			}
		}
	})
	for range workers {
		group.Go(func() {
			for pair := range pending {
				if ctx.Err() != nil {
					return
				}
				outcome := channelFingerprintScheduledSummary{}
				job, startErr := service.StartScheduledChannelFingerprintSnapshotRun(ctx, pair.ChannelID, pair.ModelName,
					func(selection service.FingerprintKeySelection) service.FingerprintProber {
						return func(probeCtx context.Context, challenge lmfp.Challenge, maxOutputTokens uint) (service.FingerprintProbeResult, error) {
							return runFingerprintProbe(probeCtx, &model.Channel{Id: pair.ChannelID}, ownerID, pair.ModelName, "", challenge, maxOutputTokens, selection)
						}
					}, true)
				switch {
				case errors.Is(startErr, service.ErrChannelFingerprintSchedulingDisabled):
					outcome.Skipped = 1
				case errors.Is(startErr, service.ErrChannelFingerprintBusy):
					outcome.Busy = 1
				case errors.Is(startErr, model.ErrChannelModelFingerprintStale):
					outcome.Skipped = 1
				case startErr != nil:
					outcome.Failed = 1
				case job == nil:
					outcome.Failed = 1
				case job.FinishedAt != 0:
					outcome.Skipped = 1
				default:
					outcome.Started = 1
				}
				if outcome.Started == 1 {
					// The worker slot stays taken until the run is terminal, so the
					// configured cap bounds real concurrent paid probes. A lost lease
					// cancels the run context and the upstream request with it.
					if waitErr := service.WaitChannelFingerprint(ctx, job.ID); waitErr != nil && errors.Is(waitErr, context.Canceled) {
						return
					}
				}
				outcomes <- outcome
			}
		})
	}
	group.Wait()
	close(outcomes)
	for outcome := range outcomes {
		summary.Started += outcome.Started
		summary.Busy += outcome.Busy
		summary.Skipped += outcome.Skipped
		summary.Failed += outcome.Failed
	}
	// Pairs never admitted because the lease ended are reported as skipped, so
	// the result accounts for the whole whitelist.
	summary.Skipped += summary.Requested - summary.Started - summary.Busy - summary.Skipped - summary.Failed
	if ctx.Err() != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, summary, ctx.Err())
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}
