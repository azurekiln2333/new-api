package authz

// Resource/action vocabulary shared by routing, presets and token scopes.
const (
	ResourceChannel         = "channel"
	ResourceUpstreamAccount = "upstream_account"
	ResourceAccountKey      = "account_key"
	ResourceModel           = "model"
	ResourcePricing         = "pricing"
	ResourceProxy           = "proxy"
	ResourceUserAdmin       = "user_admin"
	ResourceAPIToken        = "api_token"
	ResourceRedemption      = "redemption"
	ResourceInvitation      = "invitation"
	ResourceSubscription    = "subscription"
	ResourceLog             = "log"
	ResourceAudit           = "audit"
	ResourceRequestPlugin   = "request_plugin"
	ResourceTaskPlugin      = "task_plugin"
	ResourceContent         = "content"
	ResourceInstance        = "instance"
	ResourceSystemSetting   = "system_setting"
	ResourceSecretRotation  = "secret_rotation"
	ResourceAdminRole       = "admin_role"

	ActionRead           = "read"
	ActionOperate        = "operate"
	ActionWrite          = "write"
	ActionSensitiveWrite = "sensitive_write"
	ActionDelete         = "delete"
	ActionSecretView     = "secret_view"
	ActionExport         = "export"
	ActionClear          = "clear"
	ActionQuota          = "quota"
	ActionBind           = "bind"
)

var (
	ChannelRead                   = Permission{ResourceChannel, ActionRead}
	ChannelOperate                = Permission{ResourceChannel, ActionOperate}
	ChannelWrite                  = Permission{ResourceChannel, ActionWrite}
	ChannelSensitiveWrite         = Permission{ResourceChannel, ActionSensitiveWrite}
	ChannelDelete                 = Permission{ResourceChannel, ActionDelete}
	ChannelSecretView             = Permission{ResourceChannel, ActionSecretView}
	UpstreamAccountRead           = Permission{ResourceUpstreamAccount, ActionRead}
	UpstreamAccountOperate        = Permission{ResourceUpstreamAccount, ActionOperate}
	UpstreamAccountWrite          = Permission{ResourceUpstreamAccount, ActionWrite}
	UpstreamAccountSensitiveWrite = Permission{ResourceUpstreamAccount, ActionSensitiveWrite}
	UpstreamAccountDelete         = Permission{ResourceUpstreamAccount, ActionDelete}
	UpstreamAccountSecretView     = Permission{ResourceUpstreamAccount, ActionSecretView}
	AccountKeyRead                = Permission{ResourceAccountKey, ActionRead}
	AccountKeyWrite               = Permission{ResourceAccountKey, ActionWrite}
	ModelRead                     = Permission{ResourceModel, ActionRead}
	ModelWrite                    = Permission{ResourceModel, ActionWrite}
	PricingRead                   = Permission{ResourcePricing, ActionRead}
	PricingWrite                  = Permission{ResourcePricing, ActionWrite}
	ProxyRead                     = Permission{ResourceProxy, ActionRead}
	ProxyWrite                    = Permission{ResourceProxy, ActionWrite}
	UserAdminRead                 = Permission{ResourceUserAdmin, ActionRead}
	UserAdminOperate              = Permission{ResourceUserAdmin, ActionOperate}
	UserAdminQuota                = Permission{ResourceUserAdmin, ActionQuota}
	UserAdminSensitiveWrite       = Permission{ResourceUserAdmin, ActionSensitiveWrite}
	APITokenRead                  = Permission{ResourceAPIToken, ActionRead}
	APITokenWrite                 = Permission{ResourceAPIToken, ActionWrite}
	RedemptionRead                = Permission{ResourceRedemption, ActionRead}
	RedemptionWrite               = Permission{ResourceRedemption, ActionWrite}
	InvitationRead                = Permission{ResourceInvitation, ActionRead}
	InvitationWrite               = Permission{ResourceInvitation, ActionWrite}
	SubscriptionRead              = Permission{ResourceSubscription, ActionRead}
	SubscriptionWrite             = Permission{ResourceSubscription, ActionWrite}
	LogRead                       = Permission{ResourceLog, ActionRead}
	AuditRead                     = Permission{ResourceAudit, ActionRead}
	AuditExport                   = Permission{ResourceAudit, ActionExport}
	AuditClear                    = Permission{ResourceAudit, ActionClear}
	RequestPluginRead             = Permission{ResourceRequestPlugin, ActionRead}
	RequestPluginWrite            = Permission{ResourceRequestPlugin, ActionWrite}
	TaskPluginRead                = Permission{ResourceTaskPlugin, ActionRead}
	TaskPluginBind                = Permission{ResourceTaskPlugin, ActionBind}
	ContentRead                   = Permission{ResourceContent, ActionRead}
	ContentWrite                  = Permission{ResourceContent, ActionWrite}
	InstanceRead                  = Permission{ResourceInstance, ActionRead}
	InstanceWrite                 = Permission{ResourceInstance, ActionWrite}
	SystemSettingRead             = Permission{ResourceSystemSetting, ActionRead}
	SystemSettingWrite            = Permission{ResourceSystemSetting, ActionWrite}
	SecretRotationWrite           = Permission{ResourceSecretRotation, ActionWrite}
	AdminRoleWrite                = Permission{ResourceAdminRole, ActionWrite}
)

var (
	tierL1     = []string{BuiltInRoleSeniorAdmin}
	tierL1L2   = []string{BuiltInRoleSeniorAdmin, BuiltInRoleChannelOperator}
	tierL1L3   = []string{BuiltInRoleSeniorAdmin, BuiltInRoleSupport}
	tierL1L4   = []string{BuiltInRoleSeniorAdmin, BuiltInRoleAuditor}
	tierL1L3L4 = []string{BuiltInRoleSeniorAdmin, BuiltInRoleSupport, BuiltInRoleAuditor}
	tierL1L2L4 = []string{BuiltInRoleSeniorAdmin, BuiltInRoleChannelOperator, BuiltInRoleAuditor}
	tierAll    = []string{BuiltInRoleSeniorAdmin, BuiltInRoleChannelOperator, BuiltInRoleSupport, BuiltInRoleAuditor}
)

func init() {
	for _, resource := range []ResourceDefinition{
		{Resource: ResourceUpstreamAccount, LabelKey: "Upstream Accounts", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View upstream accounts", DescriptionKey: "View upstream account metadata without credentials.", DefaultRoles: tierL1L2L4},
			{Action: ActionOperate, LabelKey: "Test and probe accounts", DescriptionKey: "Test account connectivity and refresh usage.", DefaultRoles: tierL1L2},
			{Action: ActionWrite, LabelKey: "Edit upstream accounts", DescriptionKey: "Edit upstream account settings.", DefaultRoles: tierL1L2},
			{Action: ActionSensitiveWrite, LabelKey: "Import account credentials", DescriptionKey: "Import or replace upstream account credentials.", DefaultRoles: tierL1L2},
			{Action: ActionDelete, LabelKey: "Delete accounts and credentials", DescriptionKey: "Delete upstream accounts and credentials.", DefaultRoles: tierL1},
			{Action: ActionSecretView, LabelKey: "View plaintext account credentials", DescriptionKey: "View credentials after security verification; existing Root session restrictions still apply."},
		}},
		{Resource: ResourceAccountKey, LabelKey: "Key Management and Concurrency Pool", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View keys and concurrency pool", DescriptionKey: "View allocation and concurrency state without secrets.", DefaultRoles: tierL1L2L4},
			{Action: ActionWrite, LabelKey: "Manage keys and concurrency pool", DescriptionKey: "Change allocation and concurrency settings.", DefaultRoles: tierL1L2},
		}},
		{Resource: ResourceModel, LabelKey: "Models and Routing", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View models and routing", DescriptionKey: "View models, vendors and routing previews.", DefaultRoles: tierL1L2L4},
			{Action: ActionWrite, LabelKey: "Edit models and routing", DescriptionKey: "Create and edit models, vendors and routing rules.", DefaultRoles: tierL1L2},
		}},
		{Resource: ResourcePricing, LabelKey: "Model Pricing and Group Ratios", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View pricing and group ratios", DescriptionKey: "View model pricing and group ratio previews.", DefaultRoles: tierL1L4},
			{Action: ActionWrite, LabelKey: "Edit pricing and group ratios", DescriptionKey: "Change model pricing and group ratios.", DefaultRoles: tierL1},
		}},
		{Resource: ResourceProxy, LabelKey: "Proxy Nodes", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View proxy nodes", DescriptionKey: "View proxy nodes; existing Root session restrictions still apply."},
			{Action: ActionWrite, LabelKey: "Manage proxy nodes", DescriptionKey: "Manage proxy nodes; existing Root session restrictions still apply."},
		}},
		{Resource: ResourceUserAdmin, LabelKey: "Users", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View users", DescriptionKey: "View users and account management metadata.", DefaultRoles: tierL1L3L4},
			{Action: ActionOperate, LabelKey: "Manage users", DescriptionKey: "Create ordinary users, edit profiles and change status or group within the role hierarchy.", DefaultRoles: tierL1L3},
			{Action: ActionQuota, LabelKey: "Adjust user quota and complete top-ups", DescriptionKey: "Adjust quota and complete top-up orders within the role hierarchy.", DefaultRoles: tierL1},
			{Action: ActionSensitiveWrite, LabelKey: "Reset credentials, delete, and restore users", DescriptionKey: "Reset credentials or delete users after security verification. Restoration remains Root only."},
		}},
		{Resource: ResourceAPIToken, LabelKey: "API Tokens", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View users' API tokens", DescriptionKey: "View token metadata without revealing keys.", DefaultRoles: tierL1L3L4},
			{Action: ActionWrite, LabelKey: "Manage users' API tokens", DescriptionKey: "Manage tokens within the role hierarchy.", DefaultRoles: tierL1},
		}},
		{Resource: ResourceRedemption, LabelKey: "Redemption Codes", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View redemption codes", DescriptionKey: "View and export redemption codes.", DefaultRoles: tierL1L4},
			{Action: ActionWrite, LabelKey: "Generate and void redemption codes", DescriptionKey: "Create, edit and delete redemption codes.", DefaultRoles: tierL1},
		}},
		{Resource: ResourceInvitation, LabelKey: "Invitation codes", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View invitation codes", DescriptionKey: "View and export invitation codes", DefaultRoles: tierL1L4},
			{Action: ActionWrite, LabelKey: "Manage invitation codes", DescriptionKey: "Create, edit and delete invitation codes", DefaultRoles: tierL1},
		}},
		{Resource: ResourceSubscription, LabelKey: "Subscriptions", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View subscription plans and user subscriptions", DescriptionKey: "View plans and user subscriptions.", DefaultRoles: tierL1L4},
			{Action: ActionWrite, LabelKey: "Manage subscription plans and user subscriptions", DescriptionKey: "Create, edit, grant, reset and invalidate subscriptions.", DefaultRoles: tierL1},
		}},
		{Resource: ResourceRequestPlugin, LabelKey: "Request Plugins", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View request plugins", DescriptionKey: "View request processing plugin configuration without secrets.", DefaultRoles: tierL1L4},
			{Action: ActionWrite, LabelKey: "Edit request plugins", DescriptionKey: "Save configuration and run request processing previews.", DefaultRoles: tierL1},
		}},
		{Resource: ResourceContent, LabelKey: "Announcements and Homepage Content", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View announcement and homepage content settings", DescriptionKey: "View announcement and homepage content settings.", DefaultRoles: tierL1L3},
			{Action: ActionWrite, LabelKey: "Edit announcement and homepage content", DescriptionKey: "Edit Notice and HomePageContent settings.", DefaultRoles: tierL1L3},
		}},
		{Resource: ResourceInstance, LabelKey: "Instances and Cloudflare DNS", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View instances and DNS settings", DescriptionKey: "View instances, synchronization and DNS settings without secrets.", DefaultRoles: tierL1L4},
			{Action: ActionWrite, LabelKey: "Manage instances and Cloudflare DNS", DescriptionKey: "Manage instances; DNS writes retain Root verification.", DefaultRoles: tierL1},
		}},
		{Resource: ResourceSystemSetting, LabelKey: "System Settings", Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View system settings", DescriptionKey: "View system and payment settings. Root only.", DefaultRoles: nil},
			{Action: ActionWrite, LabelKey: "Change system settings", DescriptionKey: "Change system and payment settings. Root only.", DefaultRoles: nil},
		}},
		{Resource: ResourceSecretRotation, LabelKey: "Secret Rotation", Actions: []ActionDefinition{
			{Action: ActionWrite, LabelKey: "Rotate gateway secrets", DescriptionKey: "Rotate gateway secrets. Root session and security verification required.", DefaultRoles: nil},
		}},
		{Resource: ResourceAdminRole, LabelKey: "Administrator Roles", Actions: []ActionDefinition{
			{Action: ActionWrite, LabelKey: "Assign administrator tiers and edit role presets", DescriptionKey: "Change administrator privileges. Root session and security verification required.", DefaultRoles: nil},
		}},
	} {
		RegisterResource(resource)
	}
}
