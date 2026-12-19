package authz

import "github.com/QuantumNous/new-api/common"

// resolveSubjectRoles returns the role keys assigned to a subject. The mapping
// is derived from the caller's system role (users.role). Legacy role value 10
// is normalized to the L1 tier value.
var resolveSubjectRoles = func(userID int, systemRole int) []string {
	switch common.NormalizeRole(systemRole) {
	case common.RoleRootUser:
		return []string{BuiltInRoleRoot}
	case common.RoleAdminUser:
		return []string{BuiltInRoleSeniorAdmin}
	case common.RoleChannelOperator:
		return []string{BuiltInRoleChannelOperator}
	case common.RoleSupport:
		return []string{BuiltInRoleSupport}
	case common.RoleAuditor:
		return []string{BuiltInRoleAuditor}
	default:
		return nil
	}
}

// managedRoleKey is the role whose baseline per-user overrides are expressed
// relative to (L1 Senior Admin, the former "admin" baseline).
const managedRoleKey = BuiltInRoleSeniorAdmin
