package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// C3/C4 console endpoints. Every write is a step-up protected root action: a
// ban reversal, a digest admission and a list deletion all change what the
// system blocks for every user on every node, so each carries a one-time proof
// bound to its exact target and writes an audit record.

// GetSecurityAuditRiskControl returns the runtime contract the security center
// renders: queue and CPU gate state, the configured ban policy, accounts still
// inside the suspicion window, currently banned accounts and record retention.
// It is read-only; the same audit-read permission as the interception list
// guards it.
func GetSecurityAuditRiskControl(c *gin.Context) {
	runtime, err := service.RiskControlRuntimeSnapshot(c.Request.Context(), nil)
	if err != nil {
		common.ApiErrorMsg(c, "Please try again later.")
		return
	}
	common.ApiSuccess(c, runtime)
}

// UnbanSecurityAuditUser reverses one automatic ban. Only root may call it, and
// the one-time proof binds the target account id.
func UnbanSecurityAuditUser(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("This action requires the root administrator"))
		return
	}
	var request struct {
		UserID int `json:"user_id"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.UserID <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	proofContext, err := common.Marshal(map[string]int{"user_id": request.UserID})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope: service.VerificationScopeAuditUnban, Context: proofContext,
	}) == nil {
		return
	}
	user, unbanned, err := model.UnbanUserByRoot(c.Request.Context(), request.UserID, c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !unbanned {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("The account is not banned by the automatic review"))
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "security_unban", map[string]any{
		"user_id": request.UserID, "username": user.Username,
	})
	if err := model.RecordAuditRiskEvent(c.Request.Context(), draft); err != nil {
		common.ApiError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"user_id": request.UserID, "username": user.Username, "status": user.Status})
}

// ListSecurityAuditPrehash returns one page of the global flagged digest list.
func ListSecurityAuditPrehash(c *gin.Context) {
	page, _, ok := securityAuditQueryInt(c, "p")
	if !ok {
		common.ApiErrorMsg(c, "Invalid security audit pagination")
		return
	}
	pageSize, _, ok := securityAuditQueryInt(c, "page_size")
	if !ok {
		common.ApiErrorMsg(c, "Invalid security audit pagination")
		return
	}
	result, err := model.ListPrehash(c.Request.Context(), model.PrehashQuery{
		Source: strings.TrimSpace(c.Query("source")), Category: strings.TrimSpace(c.Query("category")),
		Page: page, PageSize: pageSize,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

// DeleteSecurityAuditPrehash removes one digest. The digest is the target, so a
// proof issued for one entry cannot delete another.
func DeleteSecurityAuditPrehash(c *gin.Context) {
	digest := strings.ToLower(strings.TrimSpace(c.Param("hash")))
	if len(digest) != model.PrehashMaxHashLength {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	proofContext, err := common.Marshal(map[string]string{"hash": digest})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope: service.VerificationScopePrehashDelete, Context: proofContext,
	}) == nil {
		return
	}
	deleted, err := model.DeletePrehash(c.Request.Context(), digest)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !deleted {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("The message is not on the list"))
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "security_prehash_delete", map[string]any{"hash": digest})
	if err := model.RecordAuditRiskEvent(c.Request.Context(), draft); err != nil {
		common.ApiError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"hash": digest, "deleted": true})
}

// ClearSecurityAuditPrehash empties the global flag list.
func ClearSecurityAuditPrehash(c *gin.Context) {
	if middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope: service.VerificationScopePrehashClear,
	}) == nil {
		return
	}
	removed, err := model.ClearPrehash(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "security_prehash_clear", map[string]any{"removed": removed})
	if err := model.RecordAuditRiskEvent(c.Request.Context(), draft); err != nil {
		common.ApiError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"removed": removed})
}

// AdmitSecurityAuditPrehash lets root confirm a message onto the global list.
// This is the explicit operator path the guardrail allows for a message the
// automatic rule would refuse, such as a short but confirmed violation. The
// proof binds the digest of the exact text the server stores.
func AdmitSecurityAuditPrehash(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("This action requires the root administrator"))
		return
	}
	var request struct {
		Text     string `json:"text"`
		Category string `json:"category"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || strings.TrimSpace(request.Text) == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	admission := model.EvaluatePrehashAdmission(request.Text, true, 0)
	if admission.Digest == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	proofContext, err := common.Marshal(map[string]string{"hash": admission.Digest})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope: service.VerificationScopePrehashAdmit, Context: proofContext,
	}) == nil {
		return
	}
	if err := model.AddPrehash(c.Request.Context(), admission, model.PrehashSourceRoot, strings.TrimSpace(request.Category), c.GetInt("id")); err != nil {
		common.ApiError(c, err)
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "security_prehash_admit", map[string]any{
		"hash": admission.Digest, "rune_len": admission.RuneLen, "source": model.PrehashSourceRoot,
	})
	if err := model.RecordAuditRiskEvent(c.Request.Context(), draft); err != nil {
		common.ApiError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"hash": admission.Digest, "admitted": true})
}
