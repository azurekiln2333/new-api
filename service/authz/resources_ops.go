package authz

const (
	ResourceOps = "ops"

	ActionOpsDashboard  = "dashboard"
	ActionOpsSystemLogs = "system_logs"
	ActionOpsAlertRules = "alert_rules"
	ActionOpsReports    = "reports"
)

var (
	OpsDashboard = Permission{Resource: ResourceOps, Action: ActionOpsDashboard}
	OpsLogs      = Permission{Resource: ResourceOps, Action: ActionOpsSystemLogs}
	OpsRules     = Permission{Resource: ResourceOps, Action: ActionOpsAlertRules}
	OpsReports   = Permission{Resource: ResourceOps, Action: ActionOpsReports}
)

// Ops dashboard, system log, alert rule and report actions are baseline admin
// capabilities but stay separate permissions so a role or user can be granted
// or denied each one independently. This mirrors the request error monitor
// baseline (log.read); the dedicated grant test proves a user override still
// separates them.
func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceOps,
		LabelKey: "Ops Monitoring",
		Actions: []ActionDefinition{
			{
				Action:         ActionOpsDashboard,
				LabelKey:       "View ops dashboard",
				DescriptionKey: "View throughput, latency, error and channel health windows.",
				DefaultRoles:   []string{BuiltInRoleSeniorAdmin},
			},
			{
				Action:         ActionOpsSystemLogs,
				LabelKey:       "View system logs",
				DescriptionKey: "Read the redacted, bounded operator system log ring.",
				DefaultRoles:   []string{BuiltInRoleSeniorAdmin},
			},
			{
				Action:         ActionOpsAlertRules,
				LabelKey:       "Manage alert rules",
				DescriptionKey: "Create, edit, enable and delete ops alert rules and their notifications.",
				DefaultRoles:   []string{BuiltInRoleSeniorAdmin},
			},
			{
				Action:         ActionOpsReports,
				LabelKey:       "Manage ops reports",
				DescriptionKey: "Change the daily or weekly ops digest schedule and recipient.",
				DefaultRoles:   []string{BuiltInRoleSeniorAdmin},
			},
		},
	})
}
