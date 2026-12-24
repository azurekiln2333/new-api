package service

import (
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
)

const (
	VerificationMethodTwoFA                 = "2fa"
	VerificationMethodPasskey               = "passkey"
	VerificationMethodPassword              = "password"
	VerificationMethodOAuth                 = "oauth"
	VerificationMethodSession               = "session"
	VerificationScopeChannelKeyRead         = "channel.key.read"
	VerificationScopePasskeyRegister        = "passkey.register"
	VerificationScopePasskeyDelete          = "passkey.delete"
	VerificationScopeTwoFASetup             = "2fa.setup"
	VerificationScopeTwoFADisable           = "2fa.disable"
	VerificationScopeTwoFABackupCodes       = "2fa.backup_codes.regenerate"
	VerificationScopeLogin                  = "auth.login"
	VerificationScopeLoginPreferenceDisable = "auth.login_verification.disable"
	VerificationScopeAccessTokenGenerate    = "access_token.generate"
	VerificationScopeAccessTokenRevoke      = "access_token.revoke"
	VerificationScopeAccessTokenUpdate      = "access_token.update"
	VerificationScopeTokenKeyRotate         = "token.key.rotate"
	VerificationScopeTokenKeyCustomCreate   = "token.key.custom_create"
	VerificationScopeAccountBind            = "account.binding.bind"
	VerificationScopeAccountUnbind          = "account.binding.unbind"
	VerificationScopePasswordSet            = "account.password.set"
	VerificationScopePasswordChange         = "account.password.change"
	VerificationScopeAccountDelete          = "account.delete"
	// Managed proxy administration exposes write-only proxy credentials, so
	// every mutation binds a single-use proof to its action and exact row IDs.
	VerificationScopeProxyManage = "proxy.manage"

	// Security audit operations are root-only and always need a fresh proof.
	// clear and export bind to the action and session only; retention binds to
	// the exact day value it will write.
	VerificationScopeInstanceDNSUpdate   = "instance_dns.update"
	VerificationScopeInstanceDNSTest     = "instance_dns.test"
	VerificationScopeInstanceDNSRotation = "instance_dns.rotation"
	// Node update restarts containers on selected nodes. The proof binds the
	// mode and the exact node set so it cannot trigger a different update.
	VerificationScopeNodeUpdate = "instance_update.trigger"
	// Starting a segment seals the current generation after a signing key
	// change; the proof binds the exact generation it authorizes sealing.
	VerificationScopeAuditSegmentStart = "audit.segment.start"
	VerificationScopeAuditClear        = "audit.clear"
	VerificationScopeAuditExport       = "audit.export"
	VerificationScopeAuditRetention    = "audit.retention"
	// Deleting retained evidence is bound to the exact request it removes.
	VerificationScopeAuditEvidenceDelete = "audit.evidence.delete"
	// VerificationScopeAuditUnban reverses one automatic ban. The account id is
	// bound into the proof so a proof issued for one account cannot unban
	// another.
	VerificationScopeAuditUnban = "audit.unban"
	// VerificationScopePrehashDelete removes one message digest from the global
	// flag list; the digest is bound into the proof.
	VerificationScopePrehashDelete = "audit.prehash.delete"
	// VerificationScopePrehashClear removes the whole global flag list.
	VerificationScopePrehashClear = "audit.prehash.clear"
	// VerificationScopePrehashAdmit adds one operator-confirmed message, with the
	// digest bound into the proof.
	VerificationScopePrehashAdmit = "audit.prehash.admit"
	// Ops backup maintenance is a root-only browser action. Download and
	// restore carry separate scopes so a proof minted for one is never
	// accepted by the other; every scope binds the exact archive id or the
	// retention day value (or the resolved create retention).
	VerificationScopeOpsBackupCreate    = "ops.backup.create"
	VerificationScopeOpsBackupDownload  = "ops.backup.download"
	VerificationScopeOpsBackupRestore   = "ops.backup.restore"
	VerificationScopeOpsBackupDelete    = "ops.backup.delete"
	VerificationScopeOpsBackupRetention = "ops.backup.retention"
	// Administrative step-up scopes bind the managed user into the proof so a
	// proof issued for one account cannot be replayed against another.
	VerificationScopeAdminUserCreate       = "admin.user.create"
	VerificationScopeAdminUserUpdate       = "admin.user.update"
	VerificationScopeAdminUserDelete       = "admin.user.delete"
	VerificationScopeAdminUserRestore      = "admin.user.restore"
	VerificationScopeAdminUserManage       = "admin.user.manage"
	VerificationScopeAdminUserPasskeyReset = "admin.user.passkey.reset"
	VerificationScopeAdminUserTwoFADisable = "admin.user.2fa.disable"
	VerificationScopeAdminUserBindingClear = "admin.user.binding.clear"
	VerificationScopeAdminUserRole         = "admin.user.role"
	verificationScopeAdminUserPrefix       = "admin.user."
)

// Legacy status actions keep their existing proof contract; arbitrary tier
// changes use the separate target-and-role-bound scope.
var adminUserManageActions = []string{"disable", "enable", "promote", "demote"}

var (
	ErrVerificationFailed         = errors.New("Verification failed. Please try again.")
	ErrVerificationUnavailable    = errors.New("This verification method is currently unavailable.")
	ErrVerificationLocked         = errors.New("Two-factor authentication is temporarily locked.")
	ErrVerificationFlowRequired   = errors.New("This verification method requires its dedicated verification flow.")
	ErrVerificationContextInvalid = errors.New("The action details are invalid.")
	ErrVerificationForbidden      = errors.New("You do not have permission to perform this action.")
)

// VerificationOperation describes the action being authorized, independently of
// its authentication method. Each scope owns a strict, normalized context schema.
type VerificationOperation struct {
	Scope   string          `json:"scope"`
	Context json.RawMessage `json:"context,omitempty"`
}

// ProxyManagementContext binds a management proof to one action and the exact
// row set it may touch. IDs are sorted and de-duplicated before hashing, so a
// reordered request cannot look like a different operation.
type ProxyManagementContext struct {
	Action string `json:"action"`
	IDs    []int  `json:"ids"`
}

// proxyManagementActions is the closed vocabulary of proven proxy actions.
// Low-risk actions (probe, quality check, egress domain and group create or
// update, mihomo sync, engine deploy or retry) are authorized by the root
// browser session alone and no longer accept a proxy.manage proof, so they are
// absent here.
var proxyManagementActions = []string{
	"create", "update", "delete", "batch_create", "batch_delete",
	"import", "export", "subscription_import", "node_enable", "node_enable_batch",
	"mihomo_settings", "egress_group_delete",
}

// NodeUpdateContext binds a node update proof to the trigger mode and the
// exact node set, sorted and de-duplicated before hashing.
type NodeUpdateContext struct {
	Mode  string   `json:"mode"`
	Nodes []string `json:"nodes"`
}

// NodeUpdateModes is the closed vocabulary of node update trigger modes.
var NodeUpdateModes = []string{NodeUpdateModeRolling, NodeUpdateModeParallel}

type ChannelKeyReadContext struct {
	ChannelID int `json:"channel_id"`
}

type AccountBindingContext struct {
	Provider string `json:"provider"`
	Email    string `json:"email,omitempty"`
	Code     string `json:"code,omitempty"`
}

type AccountUnbindingContext struct {
	ProviderID int `json:"provider_id"`
}

type AdminUserContext struct {
	UserID int `json:"user_id"`
}

type AdminUserManageContext struct {
	UserID int    `json:"user_id"`
	Action string `json:"action"`
}

// AdminUserBindingContext names exactly one binding: a built-in binding type
// or a custom OAuth provider ID.
type AdminUserBindingContext struct {
	UserID      int    `json:"user_id"`
	BindingType string `json:"binding_type,omitempty"`
	ProviderID  int    `json:"provider_id,omitempty"`
}

type AdminUserCreateContext struct {
	Role int `json:"role"`
}

type AdminUserRoleContext struct {
	UserID int `json:"user_id"`
	Role   int `json:"role"`
}

// AuditRetentionContext binds a retention change to the exact day value written,
// after the server normalizes the submitted value into the supported range.
type AuditRetentionContext struct {
	RetentionDays int `json:"retention_days"`
}

// AuditEvidenceContext names the one evidence row a deletion proof covers.
type AuditEvidenceContext struct {
	RequestID string `json:"request_id"`
}

// OpsBackupArchiveContext binds a backup archive action to the exact archive id
// the proof may affect, so a proof for one archive cannot be replayed against
// another. Create binds the retention day value the server will actually use
// after applying its default, so a proof confirmed for one retention cannot
// create a backup with another.
type OpsBackupArchiveContext struct {
	BackupID string `json:"backup_id"`
}

type OpsBackupCreateContext struct {
	RetentionDays int `json:"retention_days"`
}

// OpsBackupRetentionContext binds the retention change to the exact day value.
type OpsBackupRetentionContext struct {
	RetentionDays int `json:"retention_days"`
}

// OpsBackupDeleteContext binds a delete or the expired-cleanup action to its
// target: an archive id or the fixed cleanup marker.
type OpsBackupDeleteContext struct {
	BackupID string `json:"backup_id"`
}

// OpsBackupCleanupProofID is the proof context id of the expired-cleanup
// action. It has the archive-id shape and never names an existing record, so
// no proof for a real archive can authorize a cleanup.
const OpsBackupCleanupProofID = "cleanup-all"

// AccessTokenGenerateContext binds a creation proof to the exact grant. Scopes
// are compared as a sorted, de-duplicated set.
type AccessTokenGenerateContext struct {
	Scopes    []string `json:"scopes"`
	ExpiresAt int64    `json:"expires_at"`
}

// AccessTokenUpdateContext binds a grant change to one token and the exact new
// grant, compared as a sorted, de-duplicated set.
type AccessTokenUpdateContext struct {
	TokenID int      `json:"token_id"`
	Scopes  []string `json:"scopes"`
}

// AccessTokenRevokeContext names exactly one token: a scoped token ID or the
// legacy token.
type AccessTokenRevokeContext struct {
	TokenID int  `json:"token_id,omitempty"`
	Legacy  bool `json:"legacy,omitempty"`
}

// TokenKeyRotateContext binds a rotation proof to the exact API token whose
// credential is replaced, so a proof for one token cannot rotate another.
type TokenKeyRotateContext struct {
	TokenID int `json:"token_id"`
}

// TokenKeyCustomCreateContext carries no fields: creating a token with a
// user-chosen secret is bound only to the action and the authenticated session.
type TokenKeyCustomCreateContext struct{}

const (
	maxAccessTokenContextScopes   = 128
	maxAccessTokenContextScopeLen = 64
)

// NormalizeAccessTokenScopeList trims, de-duplicates and sorts scope keys. It
// only checks the shape; grantability is checked against the scope catalog.
func NormalizeAccessTokenScopeList(scopes []string) ([]string, bool) {
	if len(scopes) == 0 || len(scopes) > maxAccessTokenContextScopes {
		return nil, false
	}
	normalized := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" || len(scope) > maxAccessTokenContextScopeLen {
			return nil, false
		}
		normalized = append(normalized, scope)
	}
	slices.Sort(normalized)
	return slices.Compact(normalized), true
}

// VerificationBinding contains no original operation parameters. It can safely
// travel through a signed proof or a server-owned interactive verification flow.
type VerificationBinding struct {
	Scope       string `json:"scope"`
	ContextHash string `json:"context_hash"`
}

func BindVerificationOperation(operation VerificationOperation) (VerificationBinding, error) {
	var fields map[string]json.RawMessage
	if len(operation.Context) > 0 {
		if common.GetJsonType(operation.Context) != "object" || common.Unmarshal(operation.Context, &fields) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
	}
	var normalized any
	switch operation.Scope {
	case VerificationScopeAccountManage:
		var context AccountManageContext
		if fields["action"] == nil || fields["ids"] == nil || common.Unmarshal(operation.Context, &context) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		if context.Action == "rotate-registration-token" {
			if len(fields) != 3 || common.GetJsonType(fields["expected_revision"]) != "string" {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		} else if len(fields) != 2 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		if err := context.Normalize(); err != nil {
			return VerificationBinding{}, err
		}
		normalized = context
	case VerificationScopeCPASettings:
		var context CPASettingsContext
		if len(fields) != 3 || common.GetJsonType(fields["base_url"]) != "string" ||
			common.GetJsonType(fields["revision"]) != "string" || common.GetJsonType(fields["key_action"]) != "string" ||
			common.Unmarshal(operation.Context, &context) != nil || len(context.Revision) > 64 ||
			!slices.Contains([]string{"keep", "replace", "clear"}, context.KeyAction) {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		baseURL, err := model.NormalizeCPABaseURL(context.BaseURL)
		if err != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.BaseURL = baseURL
		normalized = context
	case VerificationScopeCPAProbe:
		var context CPAProbeContext
		if len(fields) != 1 || common.GetJsonType(fields["revision"]) != "string" ||
			common.Unmarshal(operation.Context, &context) != nil || context.Revision == "" || len(context.Revision) > 64 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeCPAImport:
		var context CPAImportContext
		if len(fields) != 2 || common.GetJsonType(fields["revision"]) != "string" ||
			common.GetJsonType(fields["auth_indexes"]) != "array" || common.Unmarshal(operation.Context, &context) != nil || context.Normalize() != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeProxyManage:
		var context ProxyManagementContext
		if len(fields) != 2 || common.GetJsonType(fields["action"]) != "string" ||
			common.Unmarshal(operation.Context, &context) != nil || context.IDs == nil || len(context.IDs) > 1000 ||
			!slices.Contains(proxyManagementActions, context.Action) ||
			slices.ContainsFunc(context.IDs, func(id int) bool { return id <= 0 }) {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		slices.Sort(context.IDs)
		context.IDs = slices.Compact(context.IDs)
		normalized = context
	case VerificationScopeNodeUpdate:
		var context NodeUpdateContext
		if len(fields) != 2 || common.GetJsonType(fields["mode"]) != "string" ||
			common.GetJsonType(fields["nodes"]) != "array" ||
			common.Unmarshal(operation.Context, &context) != nil ||
			!slices.Contains(NodeUpdateModes, context.Mode) ||
			len(context.Nodes) == 0 || len(context.Nodes) > 200 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		nodes, ok := NormalizeNodeUpdateTargets(context.Nodes)
		if !ok {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Nodes = nodes
		normalized = context
	case VerificationScopeChannelKeyRead:
		var context ChannelKeyReadContext
		if len(fields) != 1 || common.Unmarshal(fields["channel_id"], &context.ChannelID) != nil || context.ChannelID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAccountBind:
		var context AccountBindingContext
		if common.Unmarshal(operation.Context, &context) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Provider = strings.TrimSpace(context.Provider)
		switch context.Provider {
		case "email":
			context.Email = model.NormalizeEmail(context.Email)
			if len(fields) != 2 || common.Validate.Var(context.Email, "required,email") != nil || context.Code != "" {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		case "wechat":
			context.Code = strings.TrimSpace(context.Code)
			if len(fields) != 2 || context.Code == "" || len(context.Code) > 128 || context.Email != "" {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		default:
			if len(fields) != 1 || context.Provider == "" || len(context.Provider) > 64 || oauth.GetProvider(context.Provider) == nil {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		}
		normalized = context
	case VerificationScopeAccountUnbind:
		var context AccountUnbindingContext
		if len(fields) != 1 || common.Unmarshal(fields["provider_id"], &context.ProviderID) != nil || context.ProviderID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserUpdate, VerificationScopeAdminUserDelete, VerificationScopeAdminUserRestore, VerificationScopeAdminUserPasskeyReset, VerificationScopeAdminUserTwoFADisable:
		var context AdminUserContext
		if len(fields) != 1 || common.Unmarshal(fields["user_id"], &context.UserID) != nil || context.UserID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserManage:
		var context AdminUserManageContext
		if len(fields) != 2 || common.Unmarshal(operation.Context, &context) != nil || context.UserID <= 0 || !slices.Contains(adminUserManageActions, context.Action) {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserBindingClear:
		var context AdminUserBindingContext
		if len(fields) != 2 || common.Unmarshal(operation.Context, &context) != nil || context.UserID <= 0 || context.ProviderID < 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.BindingType = strings.ToLower(strings.TrimSpace(context.BindingType))
		if (context.BindingType == "") == (context.ProviderID == 0) || len(context.BindingType) > 32 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserCreate:
		var context AdminUserCreateContext
		if len(fields) != 1 || common.Unmarshal(fields["role"], &context.Role) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Role = common.NormalizeRole(context.Role)
		if !common.IsAdminRole(context.Role) || !common.IsValidateRole(context.Role) || context.Role == common.RoleRootUser {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserRole:
		var context AdminUserRoleContext
		if len(fields) != 2 || common.GetJsonType(fields["user_id"]) != "number" || common.GetJsonType(fields["role"]) != "number" ||
			common.Unmarshal(operation.Context, &context) != nil || context.UserID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Role = common.NormalizeRole(context.Role)
		if context.Role != common.RoleCommonUser && (!common.IsAdminRole(context.Role) || context.Role == common.RoleRootUser) {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAccessTokenGenerate:
		var context AccessTokenGenerateContext
		if len(fields) != 2 || fields["scopes"] == nil || fields["expires_at"] == nil ||
			common.Unmarshal(operation.Context, &context) != nil || context.ExpiresAt < 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		scopes, ok := NormalizeAccessTokenScopeList(context.Scopes)
		if !ok {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Scopes = scopes
		normalized = context
	case VerificationScopeAccessTokenUpdate:
		var context AccessTokenUpdateContext
		if len(fields) != 2 || common.Unmarshal(operation.Context, &context) != nil || context.TokenID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		scopes, ok := NormalizeAccessTokenScopeList(context.Scopes)
		if !ok {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Scopes = scopes
		normalized = context
	case VerificationScopeAccessTokenRevoke:
		var context AccessTokenRevokeContext
		if len(fields) != 1 || common.Unmarshal(operation.Context, &context) != nil || context.TokenID < 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		// Exactly one target: {"token_id": n} or {"legacy": true}.
		if (context.TokenID > 0) == context.Legacy {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeTokenKeyRotate:
		var context TokenKeyRotateContext
		if len(fields) != 1 || common.Unmarshal(operation.Context, &context) != nil || context.TokenID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeTokenKeyCustomCreate:
		if len(fields) != 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = struct{}{}
	case VerificationScopeInstanceDNSUpdate, VerificationScopeInstanceDNSTest, VerificationScopeInstanceDNSRotation:
		var digest string
		if len(fields) != 1 || common.Unmarshal(fields["digest"], &digest) != nil || len(digest) != 64 || strings.ToLower(digest) != digest {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = map[string]string{"digest": digest}
	case VerificationScopeAuditClear, VerificationScopeAuditExport:
		if len(fields) != 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = struct{}{}
	case VerificationScopeAuditSegmentStart:
		var generation int64
		if len(fields) != 1 || common.Unmarshal(fields["generation"], &generation) != nil || generation <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = struct {
			Generation int64 `json:"generation"`
		}{generation}
	case VerificationScopeAuditEvidenceDelete:
		var context AuditEvidenceContext
		if len(fields) != 1 || fields["request_id"] == nil || common.Unmarshal(operation.Context, &context) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		// The proof binds the exact stored request_id it authorizes deleting.
		if context.RequestID == "" || len(context.RequestID) > 64 || strings.TrimSpace(context.RequestID) != context.RequestID {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAuditUnban:
		if len(fields) != 1 || fields["user_id"] == nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		var userID int
		if common.Unmarshal(fields["user_id"], &userID) != nil || userID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = map[string]int{"user_id": userID}
	case VerificationScopePrehashDelete, VerificationScopePrehashAdmit:
		if len(fields) != 1 || fields["hash"] == nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		var digest string
		if common.Unmarshal(fields["hash"], &digest) != nil || len(digest) != 64 || strings.ToLower(digest) != digest {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = map[string]string{"hash": digest}
	case VerificationScopePrehashClear:
		if len(fields) != 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = struct{}{}
	case VerificationScopeAuditRetention:
		if len(fields) != 1 || fields["retention_days"] == nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		// The submitted day value may arrive as a number or a numeric string;
		// normalize it here so the proof binds the exact value the server writes.
		var days int
		if common.Unmarshal(fields["retention_days"], &days) != nil {
			var text string
			if common.Unmarshal(fields["retention_days"], &text) != nil {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
			parsed, err := strconv.Atoi(strings.TrimSpace(text))
			if err != nil {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
			days = parsed
		}
		if days < 0 || days > model.SecurityAuditRetentionMaxDays {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = AuditRetentionContext{RetentionDays: days}
	case VerificationScopeOpsBackupCreate:
		var context OpsBackupCreateContext
		if len(fields) != 1 || fields["retention_days"] == nil || common.Unmarshal(operation.Context, &context) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		if context.RetentionDays < 0 || context.RetentionDays > model.OpsBackupRetentionMaxDays {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeOpsBackupDownload, VerificationScopeOpsBackupRestore:
		var context OpsBackupArchiveContext
		if len(fields) != 1 || fields["backup_id"] == nil || common.Unmarshal(operation.Context, &context) != nil || !model.ValidOpsBackupID(context.BackupID) {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeOpsBackupDelete:
		var context OpsBackupArchiveContext
		if len(fields) != 1 || fields["backup_id"] == nil || common.Unmarshal(operation.Context, &context) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		// An archive id or the fixed cleanup marker names the delete target.
		if !model.ValidOpsBackupID(context.BackupID) && context.BackupID != OpsBackupCleanupProofID {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = OpsBackupDeleteContext{BackupID: context.BackupID}
	case VerificationScopeOpsBackupRetention:
		var context OpsBackupRetentionContext
		if len(fields) != 1 || fields["retention_days"] == nil || common.Unmarshal(operation.Context, &context) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		if context.RetentionDays < 0 || context.RetentionDays > model.OpsBackupRetentionMaxDays {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopePasskeyRegister, VerificationScopePasskeyDelete, VerificationScopeTwoFASetup,
		VerificationScopeTwoFADisable, VerificationScopeTwoFABackupCodes,
		VerificationScopePasswordSet, VerificationScopePasswordChange, VerificationScopeAccountDelete, VerificationScopeLoginPreferenceDisable:
		if len(fields) != 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = struct{}{}
	default:
		return VerificationBinding{}, ErrProofScope
	}
	payload, err := common.Marshal(struct {
		Scope   string `json:"scope"`
		Context any    `json:"context"`
	}{Scope: operation.Scope, Context: normalized})
	if err != nil {
		return VerificationBinding{}, err
	}
	return VerificationBinding{
		Scope:       operation.Scope,
		ContextHash: common.GenerateHMACWithKey(authSigningKey("verification-context"), string(payload)),
	}, nil
}

type SecurityProof struct {
	ProofToken string `json:"proof_token"`
	ExpiresAt  int64  `json:"expires_at"`
	Method     string `json:"method"`
	Scope      string `json:"scope"`
}

type VerificationMethodOption struct {
	Method    string `json:"method"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type VerificationOAuthProvider struct {
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	UserID string `json:"-"`
}

type VerificationRequirements struct {
	Scope                     string                      `json:"scope"`
	Methods                   []VerificationMethodOption  `json:"methods"`
	OAuthProviders            []VerificationOAuthProvider `json:"oauth_providers"`
	PasswordEncryptionEnabled bool                        `json:"password_encryption_enabled"`
}

func init() {
	// Login preferences can only be changed from a browser session.
	accessTokenVerificationScopes[VerificationScopeLoginPreferenceDisable] = ""
}

// securityVerificationPolicy is the only operation-to-method policy. Device
// support and disabled providers never turn an enrolled factor into an absent one.
func securityVerificationPolicy(scope string, state model.UserVerificationState) ([]VerificationMethodOption, error) {
	var methods []string
	if state.HasTwoFA {
		methods = append(methods, VerificationMethodTwoFA)
	}
	if state.HasPasskey {
		methods = append(methods, VerificationMethodPasskey)
	}
	switch scope {
	case VerificationScopeLogin:
		if !common.LoginVerificationRequiredEnabled && !state.LoginVerificationRequired {
			return nil, nil
		}
	case VerificationScopeChannelKeyRead, VerificationScopePasskeyDelete:
	case VerificationScopeTwoFADisable, VerificationScopeTwoFABackupCodes:
		if !state.HasTwoFA {
			return nil, model.ErrTwoFANotEnabled
		}
	case VerificationScopeAuditClear, VerificationScopeAuditExport, VerificationScopeAuditRetention, VerificationScopeAuditEvidenceDelete,
		VerificationScopeAuditUnban, VerificationScopePrehashDelete, VerificationScopePrehashClear, VerificationScopePrehashAdmit,
		VerificationScopeAuditSegmentStart,
		VerificationScopeInstanceDNSUpdate, VerificationScopeInstanceDNSTest, VerificationScopeInstanceDNSRotation,
		VerificationScopeAdminUserRole, VerificationScopeNodeUpdate,
		VerificationScopeOpsBackupCreate, VerificationScopeOpsBackupDownload, VerificationScopeOpsBackupRestore, VerificationScopeOpsBackupDelete, VerificationScopeOpsBackupRetention:
		if state.Role != common.RoleRootUser {
			return nil, ErrVerificationForbidden
		}
		if len(methods) == 0 {
			if state.HasPassword {
				methods = []string{VerificationMethodPassword}
			} else {
				methods = []string{VerificationMethodOAuth}
			}
		}
	case VerificationScopePasskeyRegister, VerificationScopeTwoFASetup, VerificationScopeProxyManage,
		VerificationScopeAccountManage,
		VerificationScopeCPASettings, VerificationScopeCPAProbe, VerificationScopeCPAImport,
		VerificationScopeAccessTokenGenerate, VerificationScopeAccessTokenUpdate, VerificationScopeAccessTokenRevoke,
		VerificationScopeTokenKeyRotate,
		VerificationScopeTokenKeyCustomCreate,
		VerificationScopeAccountBind, VerificationScopeAccountUnbind,
		VerificationScopePasswordSet, VerificationScopePasswordChange, VerificationScopeAccountDelete, VerificationScopeLoginPreferenceDisable,
		VerificationScopeAdminUserCreate, VerificationScopeAdminUserUpdate, VerificationScopeAdminUserDelete, VerificationScopeAdminUserRestore,
		VerificationScopeAdminUserManage, VerificationScopeAdminUserPasskeyReset,
		VerificationScopeAdminUserTwoFADisable, VerificationScopeAdminUserBindingClear:
		if scope == VerificationScopeAccountDelete && state.Role == common.RoleRootUser {
			return nil, ErrVerificationForbidden
		}
		if scope == VerificationScopeTwoFASetup && state.HasTwoFA {
			return nil, model.ErrTwoFAAlreadyEnabled
		}
		if (scope == VerificationScopePasswordSet && state.HasPassword) || (scope == VerificationScopePasswordChange && !state.HasPassword) {
			return nil, ErrVerificationForbidden
		}
		if len(methods) == 0 {
			if state.HasPassword {
				methods = []string{VerificationMethodPassword}
			} else {
				methods = []string{VerificationMethodOAuth}
			}
		}
	default:
		return nil, ErrProofScope
	}
	options := make([]VerificationMethodOption, 0, len(methods))
	for _, method := range methods {
		option := VerificationMethodOption{Method: method, Available: true}
		if method == VerificationMethodTwoFA && state.TwoFALocked {
			option.Available, option.Reason = false, ErrVerificationLocked.Error()
		}
		if !system_setting.PasskeySettingsSnapshot().Enabled && (method == VerificationMethodPasskey || scope == VerificationScopePasskeyRegister) {
			option.Available, option.Reason = false, "Passkey authentication is disabled."
		}
		options = append(options, option)
	}
	return options, nil
}

func GetVerificationRequirements(identity AuthIdentity, scope string) (*VerificationRequirements, error) {
	if scope == VerificationScopeLogin {
		return nil, ErrProofScope
	}
	state, err := model.GetUserVerificationState(identity.UserID)
	if err != nil {
		return nil, err
	}
	if state.Status != common.UserStatusEnabled || state.AuthVersion != identity.UserAuthVersion {
		return nil, ErrAuthTokenInvalid
	}
	if (scope == VerificationScopeChannelKeyRead || scope == VerificationScopeProxyManage || scope == VerificationScopeNodeUpdate || scope == VerificationScopeAccountManage || scope == VerificationScopeCPASettings || scope == VerificationScopeCPAProbe || scope == VerificationScopeCPAImport || scope == VerificationScopeAdminUserRestore || scope == VerificationScopeAuditExport || scope == VerificationScopeAdminUserRole) && state.Role != common.RoleRootUser {
		return nil, ErrVerificationForbidden
	}
	if strings.HasPrefix(scope, verificationScopeAdminUserPrefix) && !common.IsAdminRole(state.Role) {
		return nil, ErrVerificationForbidden
	}
	if err := requireAccessTokenVerificationScope(identity, scope); err != nil {
		return nil, err
	}
	methods, err := securityVerificationPolicy(scope, *state)
	if err != nil {
		return nil, err
	}
	requirements := &VerificationRequirements{Scope: scope, Methods: methods, OAuthProviders: []VerificationOAuthProvider{}, PasswordEncryptionEnabled: common.PasswordLoginEncryptionEnabled}
	for i := range methods {
		if methods[i].Method == VerificationMethodPassword && !common.PasswordLoginEnabled {
			switch scope {
			case VerificationScopeProxyManage,
				VerificationScopeNodeUpdate,
				VerificationScopeAccountManage, VerificationScopeAccountBind, VerificationScopeAccountUnbind, VerificationScopePasswordSet, VerificationScopePasswordChange, VerificationScopeAccountDelete, VerificationScopeLoginPreferenceDisable,
				VerificationScopeCPASettings, VerificationScopeCPAProbe, VerificationScopeCPAImport,
				VerificationScopeAdminUserCreate, VerificationScopeAdminUserUpdate, VerificationScopeAdminUserDelete, VerificationScopeAdminUserRestore,
				VerificationScopeAdminUserManage, VerificationScopeAdminUserPasskeyReset,
				VerificationScopeAdminUserTwoFADisable, VerificationScopeAdminUserBindingClear,
				VerificationScopeAuditClear, VerificationScopeAuditExport, VerificationScopeAuditRetention, VerificationScopeAuditEvidenceDelete,
				VerificationScopeAuditUnban, VerificationScopePrehashDelete, VerificationScopePrehashClear, VerificationScopePrehashAdmit,
				VerificationScopeAuditSegmentStart,
				VerificationScopeInstanceDNSUpdate, VerificationScopeInstanceDNSTest, VerificationScopeInstanceDNSRotation,
				VerificationScopeAdminUserRole,
				VerificationScopeOpsBackupCreate, VerificationScopeOpsBackupDownload, VerificationScopeOpsBackupRestore, VerificationScopeOpsBackupDelete, VerificationScopeOpsBackupRetention:
				methods[i].Available, methods[i].Reason = false, "Password authentication is disabled."
			}
		}
		if methods[i].Method != VerificationMethodOAuth {
			continue
		}
		// OAuth verification completes through a browser popup bound to a login
		// session, which an access token cannot provide.
		if _, ok := model.ParseAccessTokenSessionID(identity.SessionID); ok {
			methods[i].Available, methods[i].Reason = false, "OAuth verification requires a browser sign-in. Enable two-factor authentication or a Passkey to continue."
			continue
		}
		user, err := model.GetUserById(identity.UserID, false)
		if err != nil {
			return nil, err
		}
		requirements.OAuthProviders, err = verificationOAuthProviders(user)
		if err != nil {
			return nil, err
		}
		if len(requirements.OAuthProviders) == 0 {
			methods[i].Available, methods[i].Reason = false, "No linked OAuth provider is available."
			if user.TelegramId != "" {
				if err := oauth.TelegramConfigurationError(); err != nil {
					methods[i].Reason = err.Error()
				}
			}
		}
	}
	return requirements, nil
}

func verificationOAuthProviders(user *model.User) ([]VerificationOAuthProvider, error) {
	bindings := map[int]string{}
	if len(oauth.GetEnabledCustomProviders()) > 0 {
		stored, err := model.GetUserOAuthBindingsByUserId(user.Id)
		if err != nil {
			return nil, err
		}
		for _, binding := range stored {
			bindings[binding.ProviderId] = binding.ProviderUserId
		}
	}
	providers := []VerificationOAuthProvider{}
	for slug, provider := range oauth.GetAllProviders() {
		if !provider.IsEnabled() {
			continue
		}
		var userID string
		if custom, ok := provider.(*oauth.GenericOAuthProvider); ok {
			userID = bindings[custom.GetProviderId()]
		} else {
			switch provider.ProviderUserIDColumn() {
			case "github_id":
				userID = user.GitHubId
			case "discord_id":
				userID = user.DiscordId
			case "oidc_id":
				userID = user.OidcId
			case "linux_do_id":
				userID = user.LinuxDOId
			case "telegram_id":
				userID = user.TelegramId
			}
		}
		if userID != "" {
			providers = append(providers, VerificationOAuthProvider{Slug: slug, Name: provider.GetName(), UserID: userID})
		}
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i].Slug < providers[j].Slug })
	return providers, nil
}

func verificationWindow(identity AuthIdentity) time.Duration {
	if _, pat := model.ParseAccessTokenSessionID(identity.SessionID); pat || identity.SessionID == "" {
		return 0
	}
	seconds := common.GetEnvOrDefault("SECURITY_VERIFICATION_WINDOW_SECONDS", 600)
	return time.Duration(max(0, min(seconds, 86400))) * time.Second
}

// RememberVerification runs only after the original factor's audit is durable.
func RememberVerification(identity AuthIdentity, method, provider string) error {
	window := verificationWindow(identity)
	if window == 0 || method == VerificationMethodSession {
		return nil
	}
	payload, err := common.Marshal(identity)
	if err != nil {
		return err
	}
	_, _, err = model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeRecentVerification, Intent: method, Provider: provider,
		UserId: identity.UserID, SessionId: identity.SessionID, Payload: string(payload), ExpiresAt: time.Now().Add(window),
	})
	return err
}

// RecentVerificationMethod never substitutes a weaker factor for the current
// policy. The target operation still receives its own one-use, bound proof.
func RecentVerificationMethod(identity AuthIdentity, requirements *VerificationRequirements) (string, error) {
	window := verificationWindow(identity)
	if window == 0 {
		return "", nil
	}
	flow, err := model.RecentVerification(identity, window)
	if err != nil || flow == nil {
		return "", err
	}
	if flow.Intent == VerificationMethodOAuth && !slices.ContainsFunc(requirements.OAuthProviders, func(p VerificationOAuthProvider) bool { return p.Slug == flow.Provider }) {
		return "", nil
	}
	for _, option := range requirements.Methods {
		if option.Available && option.Method == flow.Intent {
			return option.Method, nil
		}
	}
	return "", nil
}

func RequireVerificationMethod(identity AuthIdentity, scope, method string) (*VerificationRequirements, error) {
	requirements, err := GetVerificationRequirements(identity, scope)
	if err != nil {
		return nil, err
	}
	for _, option := range requirements.Methods {
		if option.Method != method {
			continue
		}
		if !option.Available {
			return nil, ErrVerificationUnavailable
		}
		return requirements, nil
	}
	return nil, ErrProofMethod
}

// CompleteSecurityVerification runs after the concrete authentication ceremony.
// Recheck the session and policy after potentially slow external authentication.
func CompleteSecurityVerification(identity AuthIdentity, binding VerificationBinding, method string) (*SecurityProof, error) {
	if err := ValidateStepUpIdentity(identity); err != nil {
		return nil, err
	}
	if _, err := RequireVerificationMethod(identity, binding.Scope, method); err != nil {
		return nil, err
	}
	token, expiresAt, err := IssueSecurityProof(identity, method, binding)
	if err != nil {
		return nil, err
	}
	return &SecurityProof{ProofToken: token, ExpiresAt: expiresAt, Method: method, Scope: binding.Scope}, nil
}

// ConsumeOperationProof accepts a proof at most once. The consumption commits
// before the caller performs its action; an action failure must not restore it.
func ConsumeOperationProof(raw string, identity AuthIdentity, operation VerificationOperation) (*model.AuthFlowAuthorization, error) {
	binding, err := BindVerificationOperation(operation)
	if err != nil {
		return nil, err
	}
	claims, err := verifySecurityProof(raw, identity, binding)
	if err != nil {
		return nil, err
	}
	if err := ValidateStepUpIdentity(identity); err != nil {
		return nil, err
	}
	if _, err := RequireVerificationMethod(identity, binding.Scope, claims.Method); err != nil {
		return nil, err
	}
	flow, err := model.ConsumeAuthFlowWithAction(claims.ID, model.AuthFlowMatch{
		Purpose: model.AuthFlowPurposeSecurityProof, UserId: identity.UserID, SessionId: identity.SessionID,
	}, func(tx *gorm.DB, _ *model.AuthFlow) error {
		return model.ValidateAuthSessionWithTx(tx, identity)
	})
	switch {
	case errors.Is(err, model.ErrAuthFlowConsumed):
		return nil, ErrProofConsumed
	case errors.Is(err, model.ErrAuthFlowExpired):
		return nil, ErrAuthTokenExpired
	case errors.Is(err, model.ErrAuthFlowInvalid):
		return nil, ErrAuthTokenInvalid
	case err != nil:
		return nil, err
	}
	return &model.AuthFlowAuthorization{
		AuthSessionIdentity: identity, ProofID: flow.Id, Scope: binding.Scope,
		ContextHash: binding.ContextHash, Method: claims.Method,
	}, nil
}

// ValidateFlowAuthorization permits a dedicated configuration flow to outlive
// its consumed proof, while retaining its operation, session and method policy.
func ValidateFlowAuthorization(identity AuthIdentity, operation VerificationOperation, authorization *model.AuthFlowAuthorization) error {
	if authorization == nil || authorization.ProofID <= 0 || authorization.AuthSessionIdentity != identity {
		return model.ErrAuthFlowInvalid
	}
	binding, err := BindVerificationOperation(operation)
	if err != nil {
		return err
	}
	if authorization.Scope != binding.Scope || !hmac.Equal([]byte(authorization.ContextHash), []byte(binding.ContextHash)) {
		return model.ErrAuthFlowInvalid
	}
	if err := ValidateStepUpIdentity(identity); err != nil {
		return err
	}
	_, err = RequireVerificationMethod(identity, binding.Scope, authorization.Method)
	return err
}

type VerificationInput struct {
	Method            string          `json:"method"`
	Scope             string          `json:"scope"`
	Context           json.RawMessage `json:"context,omitempty"`
	Code              string          `json:"code,omitempty"`
	Password          string          `json:"password,omitempty"`
	PasswordEncrypted string          `json:"password_encrypted,omitempty"`
	EncryptionKeyID   string          `json:"encryption_key_id,omitempty"`
}

func VerifySecurityInput(identity AuthIdentity, input VerificationInput) (*SecurityProof, error) {
	binding, err := BindVerificationOperation(VerificationOperation{Scope: input.Scope, Context: input.Context})
	if err != nil {
		return nil, err
	}
	if input.Method == VerificationMethodSession {
		requirements, err := GetVerificationRequirements(identity, input.Scope)
		if err != nil {
			return nil, err
		}
		method, err := RecentVerificationMethod(identity, requirements)
		if err != nil {
			return nil, err
		}
		if method == "" {
			return nil, ErrProofMethod
		}
		proof, err := CompleteSecurityVerification(identity, binding, method)
		if err != nil {
			return nil, err
		}
		proof.Method = VerificationMethodSession
		return proof, nil
	}
	if _, err := RequireVerificationMethod(identity, input.Scope, input.Method); err != nil {
		return nil, err
	}
	switch input.Method {
	case VerificationMethodPassword:
		password := input.Password
		if common.PasswordLoginEncryptionEnabled {
			var err error
			password, err = common.DecryptPassword(input.PasswordEncrypted, input.EncryptionKeyID)
			if err != nil {
				return nil, ErrVerificationFailed
			}
		}
		user, err := model.GetUserById(identity.UserID, true)
		if err != nil {
			return nil, err
		}
		if password == "" || user.Password == "" || !common.ValidatePasswordAndHash(password, user.Password) {
			return nil, ErrVerificationFailed
		}
	case VerificationMethodTwoFA:
		if input.Scope == VerificationScopeTwoFABackupCodes {
			if _, err := common.ValidateNumericCode(input.Code); err != nil {
				return nil, ErrVerificationFailed
			}
		}
		twoFA, err := model.GetTwoFAByUserId(identity.UserID)
		if err != nil {
			return nil, err
		}
		if err := VerifyTwoFactorCode(twoFA, input.Code); err != nil {
			return nil, err
		}
	case VerificationMethodPasskey, VerificationMethodOAuth:
		return nil, ErrVerificationFlowRequired
	default:
		return nil, ErrProofMethod
	}
	return CompleteSecurityVerification(identity, binding, input.Method)
}

// VerifyTwoFactorCode classifies the input before verification so one failed
// submission cannot increment the failure counter for both TOTP and backup codes.
func VerifyTwoFactorCode(twoFA *model.TwoFA, code string) error {
	if twoFA == nil || !twoFA.IsEnabled {
		return model.ErrTwoFANotEnabled
	}
	if twoFA.IsLocked() {
		return ErrVerificationLocked
	}
	code = strings.TrimSpace(code)
	var valid bool
	var err error
	if numeric, numericErr := common.ValidateNumericCode(code); numericErr == nil {
		valid, err = twoFA.ValidateTOTPAndUpdateUsage(numeric)
	} else if common.ValidateBackupCode(code) {
		valid, err = twoFA.ValidateBackupCodeAndUpdateUsage(code)
	} else {
		err = twoFA.IncrementFailedAttempts()
	}
	if err != nil {
		return err
	}
	if !valid {
		return ErrVerificationFailed
	}
	return nil
}

func GetOAuthVerificationBinding(identity AuthIdentity, scope, provider string) (string, error) {
	requirements, err := RequireVerificationMethod(identity, scope, VerificationMethodOAuth)
	if err != nil {
		return "", err
	}
	for _, linked := range requirements.OAuthProviders {
		if linked.Slug == provider {
			return linked.UserID, nil
		}
	}
	return "", ErrVerificationUnavailable
}
