package authz

import "github.com/QuantumNous/new-api/common"

const (
	BuiltInRoleRoot            = "root"
	BuiltInRoleAdmin           = "admin" // Legacy metadata/policy key; never assigned to a user.
	BuiltInRoleSeniorAdmin     = "senior_admin"
	BuiltInRoleChannelOperator = "channel_operator"
	BuiltInRoleSupport         = "support"
	BuiltInRoleAuditor         = "auditor"

	AdminLevelL0 = "L0"
	AdminLevelL1 = "L1"
	AdminLevelL2 = "L2"
	AdminLevelL3 = "L3"
	AdminLevelL4 = "L4"
)

// RoleSpec describes a built-in system role. A superuser role is allowed every
// permission without an explicit policy entry.
type RoleSpec struct {
	Key            string
	Name           string
	NameKey        string
	Description    string
	DescriptionKey string
	Role           int
	Level          string
	Rank           int
	BuiltIn        bool
	Superuser      bool
	Enabled        bool
	Assignable     bool
	Sort           int
}

var builtInRoles = []RoleSpec{
	{Key: BuiltInRoleRoot, Name: "Root", NameKey: "Root", Description: "Built-in root authorization role", DescriptionKey: "Site owner. Has every permission.", Role: common.RoleRootUser, Level: AdminLevelL0, Rank: 0, BuiltIn: true, Superuser: true, Enabled: true, Sort: 0},
	{Key: BuiltInRoleSeniorAdmin, Name: "Senior Admin", NameKey: "Senior Admin", Description: "Built-in senior administrator authorization role", DescriptionKey: "Day-to-day administrator except system settings and administrator role changes.", Role: common.RoleAdminUser, Level: AdminLevelL1, Rank: 1, BuiltIn: true, Enabled: true, Assignable: true, Sort: 10},
	{Key: BuiltInRoleChannelOperator, Name: "Channel Operator", NameKey: "Channel Operator", Description: "Built-in channel operator authorization role", DescriptionKey: "Manages channels, accounts, keys, models and proxies.", Role: common.RoleChannelOperator, Level: AdminLevelL2, Rank: 2, BuiltIn: true, Enabled: true, Assignable: true, Sort: 20},
	{Key: BuiltInRoleSupport, Name: "Support", NameKey: "Support", Description: "Built-in support authorization role", DescriptionKey: "Handles ordinary user support and announcements.", Role: common.RoleSupport, Level: AdminLevelL3, Rank: 3, BuiltIn: true, Enabled: true, Assignable: true, Sort: 30},
	{Key: BuiltInRoleAuditor, Name: "Auditor", NameKey: "Auditor", Description: "Built-in auditor authorization role", DescriptionKey: "Read-only access to approved operational and audit views.", Role: common.RoleAuditor, Level: AdminLevelL4, Rank: 4, BuiltIn: true, Enabled: true, Assignable: true, Sort: 40},
}

// RoleDescriptor exposes a system role and its baseline grants.
type RoleDescriptor struct {
	Key            string         `json:"key"`
	Name           string         `json:"name"`
	NameKey        string         `json:"name_key"`
	Description    string         `json:"description,omitempty"`
	DescriptionKey string         `json:"description_key"`
	Role           int            `json:"role"`
	Level          string         `json:"level"`
	Rank           int            `json:"rank"`
	BuiltIn        bool           `json:"built_in"`
	Superuser      bool           `json:"superuser"`
	Enabled        bool           `json:"enabled"`
	Assignable     bool           `json:"assignable"`
	Grants         PermissionsMap `json:"grants"`
}

func Roles() []RoleDescriptor {
	result := make([]RoleDescriptor, 0, len(builtInRoles))
	for _, spec := range builtInRoles {
		result = append(result, RoleDescriptor{
			Key: spec.Key, Name: spec.Name, NameKey: spec.NameKey,
			Description: spec.Description, DescriptionKey: spec.DescriptionKey,
			Role: spec.Role, Level: spec.Level, Rank: spec.Rank, BuiltIn: spec.BuiltIn,
			Superuser: spec.Superuser, Enabled: spec.Enabled, Assignable: spec.Assignable,
			Grants: roleGrants(spec),
		})
	}
	return result
}

// RoleInfo is the compact role projection returned with the authenticated user.
type RoleInfo struct {
	Level string `json:"level"`
	Key   string `json:"key"`
	Name  string `json:"name"`
	Rank  int    `json:"rank"`
}

func RoleForSystemRole(systemRole int) RoleInfo {
	systemRole = common.NormalizeRole(systemRole)
	for _, spec := range builtInRoles {
		if spec.Role == systemRole {
			return RoleInfo{Level: spec.Level, Key: spec.Key, Name: spec.Name, Rank: spec.Rank}
		}
	}
	return RoleInfo{Level: "", Key: "", Name: "Common User", Rank: 5}
}

func SensitiveActions() []string {
	return []string{
		ResourceChannel + "." + ActionSecretView,
		ResourceUpstreamAccount + "." + ActionSecretView,
		ResourceUserAdmin + "." + ActionSensitiveWrite,
		ResourceAudit + "." + ActionExport,
		ResourceAudit + "." + ActionClear,
		ResourceSecretRotation + "." + ActionWrite,
		ResourceAdminRole + "." + ActionWrite,
	}
}

func roleGrants(spec RoleSpec) PermissionsMap {
	grants := make(PermissionsMap, len(registry))
	for _, resource := range registry {
		actions := make(map[string]bool, len(resource.Actions))
		for _, action := range resource.Actions {
			actions[action.Action] = spec.Superuser || actionHasRole(action, spec.Key)
		}
		grants[resource.Resource] = actions
	}
	return grants
}

func roleSpec(roleKey string) (RoleSpec, bool) {
	for _, spec := range builtInRoles {
		if spec.Key == roleKey {
			return spec, true
		}
	}
	return RoleSpec{}, false
}

func isSuperuserRole(roleKey string) bool {
	spec, ok := roleSpec(roleKey)
	return ok && spec.Superuser
}
