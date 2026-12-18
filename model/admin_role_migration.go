package model

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrUserRoleChangeForbidden = errors.New("user role change is forbidden")

// MigrateAdminRoles upgrades only live role data and authorization metadata.
// Historical actor_role columns are signed evidence and are intentionally not
// rewritten; read paths accept the legacy value 10 for compatibility.
func MigrateAdminRoles() error {
	if DB == nil {
		return nil
	}
	if err := DB.Unscoped().Model(&User{}).
		Where("role = ?", common.RoleLegacyAdminUser).
		Update("role", common.RoleAdminUser).Error; err != nil {
		return err
	}
	if DB.Migrator().HasTable("authz_roles") {
		// key is a reserved word in MySQL, so the column must be quoted with the
		// dialect's own identifier delimiter rather than left bare.
		if err := DB.Model(&AuthzRole{}).Where(commonKeyCol+" = ?", "admin").Update("enabled", false).Error; err != nil {
			return err
		}
	}
	return nil
}

// ChangeUserRoleForSession revalidates Root and the target in the transaction
// that changes the role, revokes old dashboard credentials and stores the audit.
// The caller has consumed a proof bound to targetID and role. A non-nil result
// means SQL committed, including when post-commit cache publication fails.
func ChangeUserRoleForSession(ctx context.Context, authorization *AuthFlowAuthorization, targetID, role int, audit AuditEventDraft) (*User, int, error) {
	role = common.NormalizeRole(role)
	roleScope := authorization != nil && (authorization.Scope == "admin.user.role" || authorization.Scope == "admin.user.manage")
	if !roleScope || authorization.ProofID <= 0 || authorization.ContextHash == "" ||
		strings.HasPrefix(authorization.SessionID, AccessTokenSessionPrefix) || targetID <= 0 || targetID == authorization.UserID ||
		role != common.RoleCommonUser && (!common.IsAdminRole(role) || role == common.RoleRootUser) ||
		audit.EventId == "" || audit.Action != "user.role_change" {
		return nil, 0, ErrUserRoleChangeForbidden
	}
	var changed User
	previousRole := 0
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, authorization.AuthSessionIdentity); err != nil {
			return err
		}
		var actor User
		if err := tx.Select("id", "username", "role").First(&actor, authorization.UserID).Error; err != nil {
			return err
		}
		if actor.Role != common.RoleRootUser {
			return ErrUserRoleChangeForbidden
		}
		if err := lockForUpdate(tx).First(&changed, targetID).Error; err != nil {
			return err
		}
		previousRole = common.NormalizeRole(changed.Role)
		if previousRole == common.RoleRootUser || previousRole == role {
			return ErrUserRoleChangeForbidden
		}
		next, err := IncrementUserAuthVersionWithTx(tx, targetID)
		if err != nil {
			return err
		}
		result := tx.Model(&User{}).Where("id = ? AND auth_version = ?", targetID, next).
			Updates(map[string]any{"role": role, "access_token": nil, "access_token_created_at": nil})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrUserAuthVersionConflict
		}
		// A new tier starts from its preset. Neither explicit grants nor legacy
		// role assignments from the old tier may revive after a later promotion.
		if err := tx.Where("v0 = ?", "user:"+strconv.Itoa(targetID)).Delete(&CasbinRule{}).Error; err != nil {
			return err
		}
		if _, err := DeleteUserAccessTokensWithTx(tx, targetID); err != nil {
			return err
		}
		if err := tx.Model(&UserSession{}).Where("user_id = ? AND status = ?", targetID, UserSessionStatusActive).
			Updates(map[string]any{"status": UserSessionStatusRevoked, "revoked_at": time.Now().Unix(), "revoked_reason": "admin_role_change"}).Error; err != nil {
			return err
		}
		params, err := common.Marshal(map[string]any{
			"id": targetID, "target_user_id": targetID, "username": changed.Username,
			"from_role": previousRole, "to_role": role,
			"from_level": common.AdminLevelName(previousRole), "to_level": common.AdminLevelName(role),
			"actor_level": common.AdminLevelName(actor.Role), "verification_method": authorization.Method,
		})
		if err != nil {
			return err
		}
		audit.ActorUserId, audit.ActorUsername, audit.ActorRole = actor.Id, actor.Username, actor.Role
		audit.AuthMethod, audit.TokenRef = "session", ""
		audit.Content = "Changed user administrator role"
		audit.ParamsJson = string(params)
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return err
		}
		changed.Role, changed.AuthVersion = role, next
		changed.AccessToken, changed.AccessTokenCreatedAt = nil, nil
		return nil
	})
	if err != nil {
		return nil, previousRole, err
	}
	BumpSyncTopic(SyncTopicAuthz)
	tokenErr := InvalidateUserTokensCache(targetID)
	userErr := PublishUserAuthCache(targetID)
	return &changed, previousRole, errors.Join(tokenErr, userErr)
}
