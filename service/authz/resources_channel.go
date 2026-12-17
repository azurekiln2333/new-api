package authz

func init() {
	RegisterResource(ResourceDefinition{Resource: ResourceChannel, LabelKey: "Channel Management", Actions: []ActionDefinition{
		{Action: ActionRead, LabelKey: "Read channels", DescriptionKey: "View channel lists and details without secrets.", DefaultRoles: tierL1L2L4},
		{Action: ActionOperate, LabelKey: "Operate channels", DescriptionKey: "Test channels, refresh balances, and enable/disable individual, batch, or tagged channels.", DefaultRoles: tierL1L2},
		{Action: ActionWrite, LabelKey: "Edit channel routing", DescriptionKey: "Edit non-sensitive settings such as models, groups, and routing rules.", DefaultRoles: tierL1L2},
		{Action: ActionSensitiveWrite, LabelKey: "Create channels and edit sensitive settings", DescriptionKey: "Create channels or edit keys, base URLs, and overrides.", DefaultRoles: tierL1L2},
		{Action: ActionDelete, LabelKey: "Delete channels", DescriptionKey: "Delete single, batch, disabled, or ollama channels.", DefaultRoles: tierL1},
		{Action: ActionSecretView, LabelKey: "View channel secrets", DescriptionKey: "View complete channel keys after secure verification.", DefaultRoles: tierL1},
	}})
}
