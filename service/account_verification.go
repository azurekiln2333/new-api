package service

import "slices"

const VerificationScopeAccountManage = "admin.account.manage"

type AccountManageContext struct {
	Action string `json:"action"`
	IDs    []int  `json:"ids"`
}

func (context *AccountManageContext) Normalize() error {
	if !slices.Contains([]string{"create", "update", "delete", "update-credentials", "import", "export", "import-credentials", "export-credentials"}, context.Action) || context.IDs == nil || len(context.IDs) > 1000 {
		return ErrVerificationContextInvalid
	}
	for _, id := range context.IDs {
		if id <= 0 {
			return ErrVerificationContextInvalid
		}
	}
	idsMustBeEmpty := slices.Contains([]string{"create", "import", "import-credentials", "export-credentials"}, context.Action)
	if idsMustBeEmpty != (len(context.IDs) == 0) {
		return ErrVerificationContextInvalid
	}
	slices.Sort(context.IDs)
	context.IDs = slices.Compact(context.IDs)
	return nil
}
