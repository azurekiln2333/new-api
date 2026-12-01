package authz

const ResourceLog = "log"

var LogRead = Permission{Resource: ResourceLog, Action: ActionRead}

func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceLog,
		LabelKey: "Logs",
		Actions: []ActionDefinition{{
			Action:         ActionRead,
			LabelKey:       "Request error monitoring",
			DescriptionKey: "View grouped request errors and retained diagnostic evidence.",
			DefaultRoles:   []string{BuiltInRoleAdmin},
		}},
	})
}
