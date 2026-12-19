package service

import (
	"slices"
	"strconv"
)

const VerificationScopeAccountManage = "admin.account.manage"

type AccountManageContext struct {
	Action           string `json:"action"`
	IDs              []int  `json:"ids"`
	ExpectedRevision string `json:"expected_revision,omitempty"`
}

func (context *AccountManageContext) Normalize() error {
	if context.Action == "rotate-registration-token" {
		revision, err := strconv.ParseUint(context.ExpectedRevision, 10, 63)
		if err != nil || strconv.FormatUint(revision, 10) != context.ExpectedRevision || context.IDs == nil || len(context.IDs) != 1 || context.IDs[0] <= 0 {
			return ErrVerificationContextInvalid
		}
		return nil
	}
	if context.ExpectedRevision != "" {
		return ErrVerificationContextInvalid
	}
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
