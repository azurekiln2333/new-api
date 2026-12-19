package authz

func init() {
	RegisterResource(ResourceDefinition{Resource: ResourceLog, LabelKey: "Logs", Actions: []ActionDefinition{
		{Action: ActionRead, LabelKey: "Usage logs and request error monitoring", DescriptionKey: "View all users' usage logs, statistics, tasks, and grouped request errors.", DefaultRoles: tierAll},
	}})
}
