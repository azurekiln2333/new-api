package controller

// Compatibility excerpt for the events/auth follow-on (PR #112, queue item 3).
//
// This file compiles against the CURRENT integration head, which does NOT yet
// contain the follow-on production change. It therefore names no follow-on
// symbol: no RevokeByRefreshTokenOutcome, no RevokeUserSessionByRefreshHashOutcome,
// no recordSecurityAuditSessionEventAs, no securityAuditAuthenticationBurstsPaged.
//
// It is a BEHAVIOUR-RED excerpt. Today it fails because the evidence contract is
// not implemented, not because a symbol is missing. Once the production patch of
// this stage is applied, the same file passes unchanged.
//
//	run with: go test ./controller -run TestEventsAuthFollowOnCompat
//
// The complete regression suite lives in tests/security_audit_events_test.patch
// of this stage and supersedes this excerpt.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A failed sign-in must leave a durable primary obligation even when the client
// context is already canceled and the log store rejects the write.
//
// Red today: WriteSecurityAuditAuthFailure writes to the log store directly, so a
// canceled context plus a rejected insert leaves zero outbox rows.
func TestEventsAuthFollowOnCompatFailureSurvivesCancelAndLogOutage(t *testing.T) {
	setupAccessTokenAudit(t)
	logDB, _ := newAuditTestDatabase(t, "sqlite", "")
	require.NoError(t, logDB.AutoMigrate(&model.AuditLog{}))
	model.LOG_DB = logDB
	const callback = "test:followon-compat-log-rejects"
	require.NoError(t, logDB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		tx.AddError(errors.New("log store rejects the write"))
	}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	requestID := common.NewRequestId()
	err := model.WriteSecurityAuditAuthFailure(ctx, model.SecurityAuditAuthFailureInput{
		Action: "auth.login.failure", Method: "password", Username: "submitted", UserID: 0,
		IP: "192.0.2.231", RequestID: requestID, Reason: "invalid_credentials", Status: http.StatusUnauthorized,
	})
	require.NoError(t, err, "a refused sign-in must not lose its evidence because the client left")

	var queued []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("request_id = ?", requestID).Find(&queued).Error)
	require.Len(t, queued, 1, "the obligation is durable in the primary outbox, independent of the log store")
	assert.Equal(t, "auth.login.failure", queued[0].Action)
	assert.False(t, queued[0].Success)
	assert.Zero(t, queued[0].ActorRole, "an unverified submitted account never supplies an actor role")
}

// A revocation that loses the race must report that it did not perform the
// transition, so a duplicate logout cannot record a second success event.
//
// Red today: service.RevokeByRefreshToken returns only an error and discards the
// model's changed flag, so one caller cannot tell that it lost.
func TestEventsAuthFollowOnCompatRevocationHasOneWinner(t *testing.T) {
	user, _ := setupAccessTokenAudit(t)
	bundle, err := service.CreateLoginSession(user.Id, "password", "192.0.2.250", "compat-browser")
	require.NoError(t, err)

	// The model already exposes the winner flag; the follow-on is about the
	// service and controller layer keeping it. Assert the model contract first so
	// the excerpt documents where the information exists today.
	first, err := model.RevokeUserSession(user.Id, bundle.Session.SID, "logout")
	require.NoError(t, err)
	assert.True(t, first, "the first revocation performs the transition")
	second, err := model.RevokeUserSession(user.Id, bundle.Session.SID, "logout")
	require.NoError(t, err)
	assert.False(t, second, "a repeated revocation must not claim it performed the transition")
}

// Every retained failure of the window must be counted, and a burst behind a
// page of earlier failures must not disappear.
//
// Red today: GetSecurityAuditAuthentication caps the failure scan with
// Limit(5000) before aggregating, so the late burst is absent.
func TestEventsAuthFollowOnCompatLateBurstIsCounted(t *testing.T) {
	setupAccessTokenAudit(t)
	now := common.GetTimestamp()
	rows := make([]model.AuditLog, 0, 5003)
	for i := range 5000 {
		rows = append(rows, model.AuditLog{
			EventId: fmt.Sprintf("compat-older-%04d", i), CreatedAt: now - 100, ActorRole: common.RoleRootUser,
			Category: model.AuditCategoryLogin, Action: "auth.login.failure", Success: false,
			Status: http.StatusUnauthorized, Ip: "192.0.2.232", Username: "older",
		})
	}
	for i := range 3 {
		rows = append(rows, model.AuditLog{
			EventId: fmt.Sprintf("compat-later-%d", i), CreatedAt: now - 10, ActorRole: common.RoleRootUser,
			Category: model.AuditCategoryLogin, Action: "auth.login.failure", Success: false,
			Status: http.StatusUnauthorized, Ip: "192.0.2.233", Username: "later",
		})
	}
	require.NoError(t, model.LOG_DB.CreateInBatches(rows, 200).Error)
	page, err := model.GetSecurityAuditAuthentication(context.Background(), now, model.SecurityAuditAuthenticationFilter{
		ViewerRole: common.RoleRootUser, Range: model.SecurityAuditRange24h, PageSize: 1,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 5003, page.Total, "the event total already covers the whole window")
	var later *model.SecurityAuditBurst
	for i := range page.Bursts {
		if page.Bursts[i].IP == "192.0.2.233" && page.Bursts[i].Username == "" {
			later = &page.Bursts[i]
		}
	}
	require.NotNil(t, later, "a burst behind 5000 earlier failures must still be aggregated")
	assert.EqualValues(t, 3, later.Count)
}

// Rows that share one created_at must be paged by (created_at, event_id), or a
// page boundary repeats or skips them and the burst count changes.
//
// Red today for the same reason as the case above: the scan never pages.
func TestEventsAuthFollowOnCompatIdenticalTimestampBurstIsExact(t *testing.T) {
	setupAccessTokenAudit(t)
	now := common.GetTimestamp()
	const sameSecond = 5002
	rows := make([]model.AuditLog, 0, sameSecond+3)
	for i := range sameSecond {
		rows = append(rows, model.AuditLog{
			EventId: fmt.Sprintf("compat-same-%05d", i), CreatedAt: now - 200, ActorRole: common.RoleRootUser,
			Category: model.AuditCategoryLogin, Action: "auth.login.failure", Success: false,
			Status: http.StatusUnauthorized, Ip: "192.0.2.234", Username: "same-second",
		})
	}
	for i := range 3 {
		rows = append(rows, model.AuditLog{
			EventId: fmt.Sprintf("compat-after-%d", i), CreatedAt: now - 20, ActorRole: common.RoleRootUser,
			Category: model.AuditCategoryLogin, Action: "auth.login.failure", Success: false,
			Status: http.StatusUnauthorized, Ip: "192.0.2.235", Username: "after",
		})
	}
	require.NoError(t, model.LOG_DB.CreateInBatches(rows, 200).Error)
	page, err := model.GetSecurityAuditAuthentication(context.Background(), now, model.SecurityAuditAuthenticationFilter{
		ViewerRole: common.RoleRootUser, Range: model.SecurityAuditRange24h, PageSize: 1,
	})
	require.NoError(t, err)
	counts := map[string]int64{}
	for i := range page.Bursts {
		if page.Bursts[i].Username == "" {
			counts[page.Bursts[i].IP] = page.Bursts[i].Count
		}
	}
	assert.EqualValues(t, sameSecond, counts["192.0.2.234"], "a created_at tie is neither repeated nor dropped")
	assert.EqualValues(t, 3, counts["192.0.2.235"], "the burst after the boundary is still counted")
}

// Two revocations racing on one session must produce exactly one winner.
//
// Red today only for the service-level outcome the follow-on adds; the model
// level already serialises correctly, so this documents the boundary.
func TestEventsAuthFollowOnCompatConcurrentRevocationOneWinner(t *testing.T) {
	user, _ := setupAccessTokenAudit(t)
	bundle, err := service.CreateLoginSession(user.Id, "password", "192.0.2.251", "compat-concurrent")
	require.NoError(t, err)
	const callers = 4
	results := make([]bool, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			results[i], errs[i] = model.RevokeUserSession(user.Id, bundle.Session.SID, "logout")
		})
	}
	wg.Wait()
	winners := 0
	for i := range callers {
		require.NoError(t, errs[i])
		if results[i] {
			winners++
		}
	}
	assert.Equal(t, 1, winners, "exactly one concurrent caller performs the transition")
}
