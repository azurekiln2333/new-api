package controller

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Account handlers require a live root browser session even if called from a
// route which accidentally omits the RootAuth group. Dashboard bearer sessions
// are explicit Authorization headers, so cookie-only CSRF cannot authorize them.
func accountSession(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || c.GetInt("role") != common.RoleRootUser || c.GetBool("use_access_token") ||
		identity.SessionID == "" || identity.UserID != c.GetInt("id") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return false
	}
	_, user, err := service.ValidateLoginSession(identity)
	if err != nil || user.Role != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return false
	}
	return true
}

func accountError(c *gin.Context, err error) {
	status, message := http.StatusInternalServerError, "Account storage is unavailable"
	var gatewayImport *service.AccountGatewayCheckinInvalidError
	switch {
	case errors.Is(err, model.ErrUserSessionInactive):
		status, message = http.StatusUnauthorized, "The current session is no longer active"
	case errors.Is(err, model.ErrAccountConflict):
		status, message = http.StatusConflict, model.ErrAccountConflict.Error()
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, model.ErrAccountMetadataNotFound):
		status, message = http.StatusNotFound, "Account was not found"
	case errors.As(err, &gatewayImport):
		// The reason names the entry field only; it never carries a value.
		status, message = http.StatusBadRequest, gatewayImport.Error()
	case errors.Is(err, model.ErrAccountInvalid), errors.Is(err, service.ErrAccountDataInvalid), errors.Is(err, service.ErrAccountGatewayCheckinInvalid), errors.Is(err, model.ErrAccountCNBRegistrationInvalid):
		status, message = http.StatusBadRequest, "Invalid account data"
	case errors.Is(err, common.ErrSecretBoxUnconfigured):
		status, message = http.StatusBadRequest, common.ErrSecretBoxUnconfigured.Error()
	case errors.Is(err, common.ErrSecretBoxInvalid):
		message = common.ErrSecretBoxInvalid.Error()
	}
	common.ApiErrorStatus(c, status, common.NewMessage(message))
}

func accountID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		accountError(c, model.ErrAccountInvalid)
		return 0, false
	}
	return id, true
}

func accountBody(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20)
	if common.DecodeJsonBody(c.Request.Body, target) != nil {
		accountError(c, model.ErrAccountInvalid)
		return false
	}
	return true
}

// accountMutationAudit persists authorization intent before every account
// mutation. The live root browser session alone authorizes the action; the
// durable event records who authorized it and stops the write if it cannot be
// recorded. Credential values, request bodies, names, upstream bodies and raw
// errors are never audit parameters.
func accountMutationAudit(c *gin.Context, action string, ids []int) bool {
	err := model.RecordAuditLogDurable(c, model.AuditLog{
		EventId: common.NewRequestId(), UserId: c.GetInt("id"), Username: c.GetString("username"), ActorRole: c.GetInt("role"),
		Category: model.AuditCategorySecurity, Action: "account.authorization", AuthMethod: "session", Status: http.StatusOK, Success: true,
		Content: "Upstream account management authorized", Other: model.AuditOther{Op: &model.AuditOperation{
			Action: "account.authorization", Params: map[string]any{"action": action, "ids": ids, "count": len(ids)},
		}},
	})
	if err != nil || c.Request.Context().Err() != nil {
		accountError(c, model.ErrAccountStorage)
		return false
	}
	return true
}

// accountProof keeps the single-use proof for the actions that display or
// download clear credentials. Every other account mutation relies on the live
// root session and the durable audit recorded by accountMutationAudit.
func accountProof(c *gin.Context, action string, ids []int) bool {
	context, err := common.Marshal(service.AccountManageContext{Action: action, IDs: ids})
	if err != nil {
		accountError(c, model.ErrAccountInvalid)
		return false
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeAccountManage, Context: context}) == nil {
		return false
	}
	// Export records its disclosure audit after building the attachment but
	// before sending any clear credentials.
	return true
}

// accountAudit records the result of a read-only or disclosure action. The
// root middleware fallback may retry it.
func accountAudit(c *gin.Context, action string, count int) bool {
	err := model.RecordAuditLogDurable(c, model.AuditLog{
		EventId: common.NewRequestId(), UserId: c.GetInt("id"), Username: c.GetString("username"), ActorRole: c.GetInt("role"),
		Category: model.AuditCategorySecurity, Action: "account." + action, AuthMethod: "session", Status: http.StatusOK, Success: true,
		Content: "Upstream account management", Other: model.AuditOther{Op: &model.AuditOperation{Action: "account." + action, Params: map[string]any{"count": count}}},
	})
	if err != nil {
		accountError(c, model.ErrAccountStorage)
		return false
	}
	if c.Request.Context().Err() != nil {
		accountError(c, model.ErrAccountStorage)
		return false
	}
	common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
	return true
}

func ListAccounts(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	page, size = max(page, 1), max(1, min(size, 100))
	if page > 1000000 || len(c.Query("keyword")) > 400 {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	filter := model.AccountFilter{Keyword: c.Query("keyword"), Platform: c.Query("platform"), Type: c.Query("type"), Status: c.Query("status")}
	if raw, present := c.GetQuery("proxy_id"); present {
		id, err := strconv.Atoi(raw)
		if err != nil || id < 0 {
			accountError(c, model.ErrAccountInvalid)
			return
		}
		filter.ProxyId = &id
	}
	rows, total, err := model.ListAccounts(c.Request.Context(), filter, (page-1)*size, size)
	if err != nil {
		accountError(c, err)
		return
	}
	views := make([]*service.AccountView, 0, len(rows))
	for i := range rows {
		view, err := service.AccountManagementView(&rows[i])
		if err != nil {
			accountError(c, err)
			return
		}
		views = append(views, view)
	}
	common.ApiSuccess(c, gin.H{"items": views, "total": total, "page": page, "page_size": size})
}

func GetAccount(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	id, ok := accountID(c)
	if !ok {
		return
	}
	account, err := model.GetAccount(c.Request.Context(), id)
	if err != nil {
		accountError(c, err)
		return
	}
	accountResponse(c, account)
}

func accountResponse(c *gin.Context, account *model.Account) {
	view, err := service.AccountManagementView(account)
	if err != nil {
		accountError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func CreateAccount(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	var input model.AccountInput
	if !accountBody(c, &input) || !accountPreflightCheckinCredentials(c, &input, 0) || !accountMutationAudit(c, "create", []int{}) {
		return
	}
	account, err := model.CreateAccount(c.Request.Context(), input)
	if err != nil {
		accountError(c, err)
		return
	}
	service.RequestAccountUsageRefresh(c.Request.Context())
	accountResponse(c, account)
}

func UpdateAccount(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	id, ok := accountID(c)
	if !ok {
		return
	}
	var input model.AccountInput
	if !accountBody(c, &input) || !accountPreflightCheckinCredentials(c, &input, id) || !accountMutationAudit(c, "update", []int{id}) {
		return
	}
	account, err := model.UpdateAccount(c.Request.Context(), id, input)
	if err != nil {
		accountError(c, err)
		return
	}
	service.RequestAccountUsageRefresh(c.Request.Context())
	accountResponse(c, account)
}

// accountPreflightCheckinCredentials validates the credential object of a
// check-in site account (platform sub2api or newapi) before the mutation audit
// and the write. On update the stored object is merged so the secrets the
// request omits keep their stored values. A credential error is reported as
// invalid account data and never echoes a value.
func accountPreflightCheckinCredentials(c *gin.Context, input *model.AccountInput, accountID int) bool {
	if err := service.PreflightAccountCheckinCredentials(c.Request.Context(), input, accountID); err != nil {
		accountError(c, err)
		return false
	}
	return true
}

func DeleteAccount(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	id, ok := accountID(c)
	if !ok || !accountMutationAudit(c, "delete", []int{id}) {
		return
	}
	count, err := model.DeleteAccounts(c.Request.Context(), []int{id})
	if err != nil {
		accountError(c, err)
		return
	}
	common.ApiSuccess(c, count)
}

type accountBatchRequest struct {
	IDs              []int                        `json:"ids"`
	Credentials      map[string]common.RawMessage `json:"credentials"`
	ClearCredentials []string                     `json:"clear_credentials"`
}

func accountBatch(c *gin.Context) (*accountBatchRequest, bool) {
	if !accountSession(c) {
		return nil, false
	}
	var input accountBatchRequest
	if !accountBody(c, &input) {
		return nil, false
	}
	if len(input.IDs) == 0 || len(input.IDs) > 100 {
		accountError(c, model.ErrAccountInvalid)
		return nil, false
	}
	for _, id := range input.IDs {
		if id <= 0 {
			accountError(c, model.ErrAccountInvalid)
			return nil, false
		}
	}
	slices.Sort(input.IDs)
	input.IDs = slices.Compact(input.IDs)
	return &input, true
}

func BatchDeleteAccounts(c *gin.Context) {
	input, ok := accountBatch(c)
	if !ok || !accountMutationAudit(c, "delete", input.IDs) {
		return
	}
	count, err := model.DeleteAccounts(c.Request.Context(), input.IDs)
	if err != nil {
		accountError(c, err)
		return
	}
	common.ApiSuccess(c, count)
}

func BatchClearAccountErrors(c *gin.Context) {
	input, ok := accountBatch(c)
	if !ok {
		return
	}
	count, err := model.ClearAccountErrors(c.Request.Context(), input.IDs)
	if err != nil {
		accountError(c, err)
		return
	}
	common.ApiSuccess(c, count)
}

func BatchUpdateAccounts(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	var fields map[string]common.RawMessage
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if common.DecodeJsonBody(c.Request.Body, &fields) != nil || fields == nil {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	for key := range fields {
		if key != "ids" && key != "patch" {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	var ids []int
	if common.Unmarshal(fields["ids"], &ids) != nil || len(ids) == 0 || len(ids) > 100 {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	for _, id := range ids {
		if id <= 0 {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	patchFields := fields["patch"]
	if common.GetJsonType(patchFields) != "object" {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	var keys map[string]common.RawMessage
	if common.Unmarshal(patchFields, &keys) != nil || keys == nil || len(keys) == 0 {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	for key := range keys {
		if !slices.Contains([]string{"status", "priority", "weight", "concurrency", "rate_multiplier", "proxy_id"}, key) {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	var patch model.AccountPatch
	if common.Unmarshal(patchFields, &patch) != nil || patch.Validate() != nil {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	if !accountMutationAudit(c, "update", ids) {
		return
	}
	results, err := model.BatchUpdateAccounts(c.Request.Context(), ids, patch)
	if err != nil {
		accountError(c, err)
		return
	}
	service.RequestAccountUsageRefresh(c.Request.Context())
	common.ApiSuccess(c, results)
}

func BatchUpdateAccountCredentials(c *gin.Context) {
	input, ok := accountBatch(c)
	if !ok {
		return
	}
	if len(input.Credentials) == 0 && len(input.ClearCredentials) == 0 {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	if !accountMutationAudit(c, "update-credentials", input.IDs) {
		return
	}
	results := make([]gin.H, 0, len(input.IDs))
	for _, id := range input.IDs {
		_, err := model.UpdateAccount(c.Request.Context(), id, model.AccountInput{Credentials: input.Credentials, ClearCredentials: input.ClearCredentials})
		message := ""
		if err != nil {
			message = "Failed to update account credentials"
		}
		results = append(results, gin.H{"id": id, "success": err == nil, "message": message})
	}
	service.RequestAccountUsageRefresh(c.Request.Context())
	common.ApiSuccess(c, results)
}

func RefreshAccountUsage(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	id, ok := accountID(c)
	if !ok {
		return
	}
	snapshot, err := (service.AccountUsageFetcher{}).Refresh(c.Request.Context(), id)
	if err != nil {
		accountError(c, err)
		return
	}
	common.ApiSuccess(c, snapshot)
}

// This store-only child tests read access to the provider's quota endpoint.
// Generation/connectivity tests join the future account-pool relay child.
func TestAccount(c *gin.Context) { RefreshAccountUsage(c) }

// cpaUsageTarget is one CPA credential in a batch usage refresh request.
type cpaUsageTarget struct {
	SourceID  int    `json:"source_id"`
	AuthIndex string `json:"auth_index"`
}

func BatchRefreshAccountUsage(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	var fields map[string]common.RawMessage
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if common.DecodeJsonBody(c.Request.Body, &fields) != nil {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	for key := range fields {
		if key != "ids" && key != "cpa" {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	var ids []int
	if raw, present := fields["ids"]; present {
		if common.Unmarshal(raw, &ids) != nil {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	var cpaItems []cpaUsageTarget

	if raw, present := fields["cpa"]; present {
		if common.Unmarshal(raw, &cpaItems) != nil {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	if len(ids) == 0 && len(cpaItems) == 0 || len(ids) > 100 || len(cpaItems) > 100 {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	for _, id := range ids {
		if id <= 0 {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	for _, item := range cpaItems {
		if item.SourceID <= 0 || item.AuthIndex == "" || len(item.AuthIndex) > 128 || strings.ContainsAny(item.AuthIndex, "/\\\x00\r\n") {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 {
		// A CPA-only request keeps the older array shape out of the response:
		// the items form is the documented shape whenever CPA items are present.
		common.ApiSuccess(c, gin.H{"items": refreshCPAUsageItems(c, cpaItems)})
		return
	}
	local := refreshLocalAccountUsage(c, ids)
	if len(cpaItems) == 0 {
		// Legacy request and legacy response: the original array of results.
		common.ApiSuccess(c, local)
		return
	}
	items := make([]gin.H, 0, len(local)+len(cpaItems))
	for _, item := range local {
		item["kind"] = "local"
		items = append(items, item)
	}
	items = append(items, refreshCPAUsageItems(c, cpaItems)...)
	common.ApiSuccess(c, gin.H{"items": items})
}

func refreshLocalAccountUsage(c *gin.Context, ids []int) []gin.H {
	results := make([]gin.H, 0, len(ids))
	for _, id := range ids {
		if c.Request.Context().Err() != nil {
			results = append(results, gin.H{"id": id, "success": false, "message": "Failed to fetch account usage"})
			continue
		}
		snapshot, err := (service.AccountUsageFetcher{}).Refresh(c.Request.Context(), id)
		message := ""
		if err != nil {
			message = "Failed to fetch account usage"
		}
		results = append(results, gin.H{
			"id": id, "success": err == nil, "usage_snapshot": snapshot, "message": message,
		})
	}
	return results
}

func refreshCPAUsageItems(c *gin.Context, targets []cpaUsageTarget) []gin.H {
	items := make([]gin.H, 0, len(targets))
	for _, target := range targets {
		if err := c.Request.Context().Err(); err != nil {
			// A navigated-away browser cancels the request; a slow upstream
			// exhausts its deadline. The two read differently so the operator
			// knows whether to retry.
			code, class, message := "CPA_CANCELED", "canceled", "Refresh canceled"
			if errors.Is(err, context.DeadlineExceeded) {
				code, class, message = "CPA_TIMEOUT", "timeout", "Request timed out. Try again later."
			}
			items = append(items, gin.H{
				"kind": "cpa", "source_id": target.SourceID, "auth_index": target.AuthIndex,
				"success": false, "code": code, "error_class": class, "message": message,
			})
			continue
		}
		snapshot, err := service.DefaultCPAClient.RefreshCredentialUsageWithSnapshot(c.Request.Context(), target.SourceID, cpaSourceRevision(c, target.SourceID), target.AuthIndex, true)
		if err != nil {
			_, code, class, message := cpaErrorInfo(err)
			items = append(items, gin.H{
				"kind": "cpa", "source_id": target.SourceID, "auth_index": target.AuthIndex,
				"success": false, "error_class": class, "code": code, "message": message,
			})
			continue
		}
		items = append(items, gin.H{
			"kind": "cpa", "source_id": target.SourceID, "auth_index": target.AuthIndex,
			"success": true, "usage_snapshot": snapshot, "message": "",
		})
	}
	return items
}

// cpaSourceRevision resolves the source revision for one refresh. An unknown
// source yields an empty revision, which the service rejects as a changed
// setting instead of probing with stale state.
func cpaSourceRevision(c *gin.Context, sourceID int) string {
	source, err := model.GetCPASource(c.Request.Context(), sourceID)
	if err != nil {
		return ""
	}
	return source.Revision
}

func ImportAccounts(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	var raw common.RawMessage
	if !accountBody(c, &raw) {
		return
	}
	var envelope struct {
		Data common.RawMessage `json:"data"`
	}
	if common.Unmarshal(raw, &envelope) != nil {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	if len(envelope.Data) > 0 {
		raw = envelope.Data
	}
	if source := c.Query("source"); source != "" {
		if source != service.AccountGatewayCheckinFormat {
			accountError(c, model.ErrAccountInvalid)
			return
		}
		// The gateway check-in export is validated as a whole before any write;
		// the raw document is read so exact secret bytes and numbers survive.
		encoded, err := common.Marshal(raw)
		if err != nil || !accountMutationAudit(c, "import", []int{}) {
			if err != nil {
				accountError(c, model.ErrAccountInvalid)
			}
			return
		}
		result, err := service.ImportAccountGatewayCheckin(c.Request.Context(), encoded)
		clear(encoded)
		if err != nil {
			accountError(c, err)
			return
		}
		if !accountAudit(c, "import", result.Created+result.Updated) {
			return
		}
		common.ApiSuccess(c, result)
		return
	}
	var payload service.AccountDataPayload
	if common.Unmarshal(raw, &payload) != nil {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	if !accountMutationAudit(c, "import", []int{}) {
		return
	}
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || identity.SessionID == "" || identity.UserID != c.GetInt("id") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return
	}
	// Shared proxy rows created or changed by the import carry the same audit
	// obligation inside their transaction as the proxy management import.
	authority := service.AccountDataImportAuthority{
		Identity: identity,
		Audit: buildAuditDraft(snapshotAuditActor(c), "proxy.import", map[string]any{
			"proxy_count": len(payload.Proxies), "source": "account.import",
		}),
	}
	result, err := service.ImportAccountData(c.Request.Context(), payload, authority)
	if err != nil {
		var failure *service.AccountDataImportFailure
		if !errors.As(err, &failure) {
			accountError(c, err)
			return
		}
		accountError(c, failure.Err)
		return
	}
	if result.ProxyCreated+result.ProxyReused > 0 {
		// The import committed its proxy.import audit obligation with the proxy
		// rows; the root middleware must not add a duplicate fallback event.
		markAuditLogged(c)
	}
	service.RequestAccountUsageRefresh(c.Request.Context())
	if !accountAudit(c, "import", result.AccountCreated) {
		return
	}
	common.ApiSuccess(c, result)
}

func ExportAccounts(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	ids := []int{}
	for part := range strings.SplitSeq(c.Query("ids"), ",") {
		id, err := strconv.Atoi(part)
		if err != nil || id <= 0 || len(ids) >= 1000 {
			accountError(c, model.ErrAccountInvalid)
			return
		}
		ids = append(ids, id)
	}
	if !accountProof(c, "export", ids) {
		return
	}
	payload, err := service.ExportAccountData(c.Request.Context(), ids)
	if err != nil {
		accountError(c, err)
		return
	}
	if !accountAudit(c, "export", len(payload.Accounts)) {
		return
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		accountError(c, model.ErrAccountStorage)
		return
	}
	defer clear(encoded)
	c.Header("Content-Disposition", `attachment; filename="sub2api-accounts.json"`)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "application/json; charset=utf-8", encoded)
}
