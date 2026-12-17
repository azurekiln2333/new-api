package controller

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func cnbAuditDraft(c *gin.Context, action string, session bool) model.AuditEventDraft {
	draft := model.AuditEventDraft{
		EventId: common.NewRequestId(), Category: model.AuditCategorySecurity, Action: "account.cnb." + action,
		AuthMethod: "machine_token", Ip: c.ClientIP(), Method: c.Request.Method, Route: c.FullPath(),
		Status: http.StatusOK, Success: true, RequestId: c.GetString(common.RequestIdKey), Content: "CNB organization management",
	}
	if session {
		draft.ActorUserId, draft.ActorUsername, draft.ActorRole = c.GetInt("id"), c.GetString("username"), c.GetInt("role")
		draft.AuthMethod = "session"
	}
	return draft
}

func cnbOrganizationProjection(account *model.Account) (gin.H, error) {
	info, err := account.CNBOrganizationInfo()
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	cooldown := max(account.RateLimitResetAt, account.OverloadUntil, account.TempUnschedulableUntil)
	status := "unknown"
	switch {
	case !info.Enabled || account.Status == "error":
		status = "offline"
	case cooldown > now:
		status = "cooldown"
	case info.ProbeClass == "ok":
		status = "online"
	case info.ProbeClass != "":
		status = "offline"
	}
	quotaState := "unfetched"
	view, err := service.AccountManagementView(account)
	if err != nil {
		return nil, err
	}
	if view.UsageSnapshot != nil {
		quotaState = "known"
		if view.UsageSnapshot.ErrorClass != "" {
			quotaState = "error"
		}
		for _, bucket := range view.UsageSnapshot.QuotaBuckets {
			if bucket.State == "unknown" || bucket.State == "partial" {
				quotaState = "partial"
			}
		}
	}
	return gin.H{
		"id": account.Id, "org": info.Org, "name": info.Org, "repo": info.Repo,
		"endpoint": info.Endpoint, "upstream_mode": info.UpstreamMode, "status": status, "enabled": info.Enabled,
		"registered_at": info.RegisteredAt, "probed_at": info.ProbeAt, "cooldown_until": cooldown,
		"registration_token_configured": info.HasToken, "revision": info.Revision,
		"quota_state": quotaState, "quota_snapshot": view.UsageSnapshot,
	}, nil
}

func ListCNBOrganizations(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	items := make([]gin.H, 0)
	byOrg := make(map[string]int)
	// Page the existing store without silently hiding organizations after the
	// first hundred rows. Duplicate legacy organizations become one conflict
	// card; callbacks also reject an ambiguous registration-token identity.
	for offset := 0; ; offset += 1000 {
		rows, total, err := model.ListAccounts(c.Request.Context(), model.AccountFilter{Platform: "cnb"}, offset, 1000)
		if err != nil {
			accountError(c, err)
			return
		}
		for i := range rows {
			item, err := cnbOrganizationProjection(&rows[i])
			if err != nil {
				accountError(c, err)
				return
			}
			org := item["org"].(string)
			if index, exists := byOrg[org]; exists {
				items[index]["conflict"] = true
				items[index]["account_ids"] = append(items[index]["account_ids"].([]int), rows[i].Id)
				continue
			}
			item["account_ids"] = []int{rows[i].Id}
			byOrg[org] = len(items)
			items = append(items, item)
		}
		if int64(offset+len(rows)) >= total || len(rows) == 0 {
			break
		}
		if offset >= 5000 {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	common.ApiSuccess(c, gin.H{"items": items})
}

func cnbAccount(c *gin.Context) (*model.Account, bool) {
	id, ok := accountID(c)
	if !ok {
		return nil, false
	}
	account, err := model.GetAccount(c.Request.Context(), id)
	if err != nil {
		accountError(c, err)
		return nil, false
	}
	if account.Platform != "cnb" {
		accountError(c, model.ErrAccountInvalid)
		return nil, false
	}
	return account, true
}

func RotateCNBRegistrationToken(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	account, ok := cnbAccount(c)
	if !ok {
		return
	}
	var body struct {
		ExpectedRevision string `json:"expected_revision"`
	}
	if !accountBody(c, &body) || body.ExpectedRevision == "" {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	binding, err := common.Marshal(service.AccountManageContext{Action: "rotate-registration-token", IDs: []int{account.Id}, ExpectedRevision: body.ExpectedRevision})
	if err != nil {
		accountError(c, err)
		return
	}
	authorization := middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeAccountManage, Context: binding})
	if authorization == nil {
		return
	}
	token, err := service.GenerateCNBRegistrationToken()
	if err != nil {
		accountError(c, err)
		return
	}
	_, receipt, err := model.MutateAccountCNB(c.Request.Context(), account.Id, body.ExpectedRevision, token, "", authorization, cnbAuditDraft(c, "rotate-token", true))
	if err != nil {
		accountError(c, err)
		return
	}
	common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
	common.ApiSuccess(c, gin.H{"registration_token": token, "revision": receipt.Revision})
}

func UpdateCNBOrganization(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	account, ok := cnbAccount(c)
	if !ok {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !accountBody(c, &body) || body.Enabled == nil {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	if !accountMutationAudit(c, "cnb-enabled", []int{account.Id}) {
		return
	}
	status := "disabled"
	if *body.Enabled {
		status = "active"
	}
	updated, err := model.UpdateAccount(c.Request.Context(), account.Id, model.AccountInput{Status: &status, Schedulable: body.Enabled})
	if err != nil {
		accountError(c, err)
		return
	}
	item, err := cnbOrganizationProjection(updated)
	if err != nil {
		accountError(c, err)
		return
	}
	common.ApiSuccess(c, item)
}

func RefreshCNBOrganizationQuota(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	account, ok := cnbAccount(c)
	if !ok {
		return
	}
	snapshot, err := service.RefreshCNBAccountQuota(c.Request.Context(), account)
	if err != nil {
		accountError(c, err)
		return
	}
	common.ApiSuccess(c, snapshot)
}

func ProbeCNBOrganization(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	account, ok := cnbAccount(c)
	if !ok {
		return
	}
	info, err := account.CNBOrganizationInfo()
	if err != nil {
		accountError(c, err)
		return
	}
	if info.Endpoint == "" {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	queued := service.ProbeCNBWorkspaceAsync(account.Id, info.Endpoint, info.Revision)
	common.ApiSuccess(c, gin.H{"queued": queued})
}
