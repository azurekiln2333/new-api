package authz

func init() {
	RegisterResource(ResourceDefinition{Resource: ResourceAudit, LabelKey: "Security Audit", Actions: []ActionDefinition{
		{Action: ActionRead, LabelKey: "View security audit center", DescriptionKey: "View the security audit center and other accounts' audit records. Root records are always excluded.", DefaultRoles: tierL1L4},
		{Action: ActionExport, LabelKey: "Export security audit logs", DescriptionKey: "Export security audit logs from a browser session after step-up verification.", DefaultRoles: tierL1L4},
		{Action: ActionClear, LabelKey: "Clear audit data and change retention", DescriptionKey: "Clear audit logs, delete retained evidence, and change the retention period. Root only."},
	}})
}
