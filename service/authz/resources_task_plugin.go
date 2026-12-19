package authz

func init() {
	RegisterResource(ResourceDefinition{Resource: ResourceTaskPlugin, LabelKey: "Task Plugin", Actions: []ActionDefinition{
		{Action: ActionRead, LabelKey: "View task plugins", DescriptionKey: "View registered task plugin metadata without installation access.", DefaultRoles: tierL1L4},
		{Action: ActionBind, LabelKey: "Bind task plugins", DescriptionKey: "List registered task plugins and bind them when creating or editing task plugin channels.", DefaultRoles: tierL1},
	}})
}
