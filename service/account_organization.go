package service

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// CNBOrganizationView is one organization, not a sum of duplicate account
// snapshots. Conflicting workspace bindings require an explicit operator edit.
type CNBOrganizationView struct {
	Org           string                `json:"org"`
	Repo          string                `json:"repo,omitempty"`
	Endpoint      string                `json:"endpoint,omitempty"`
	UpstreamMode  string                `json:"upstream_mode,omitempty"`
	RegisteredAt  int64                 `json:"registered_at"`
	AccountIDs    []int                 `json:"account_ids"`
	Status        string                `json:"status"`
	Conflict      bool                  `json:"conflict"`
	UsageSnapshot *AccountUsageSnapshot `json:"usage_snapshot"`
}

func CNBOrganizationViews(accounts []model.Account) ([]CNBOrganizationView, error) {
	type organization struct {
		view      CNBOrganizationView
		workspace *cnbWorkspaceMetadata
		endpoints map[string]bool
		secrets   []string
		usageID   int
	}
	groups := map[string]*organization{}
	ordered := slices.Clone(accounts)
	slices.SortFunc(ordered, func(a, b model.Account) int {
		if a.Id < b.Id {
			return -1
		}
		if a.Id > b.Id {
			return 1
		}
		return 0
	})
	seen := map[int]bool{}
	for i := range ordered {
		account := &ordered[i]
		if account.Platform != "cnb" || account.DeletedAt.Valid {
			continue
		}
		if account.Id <= 0 || seen[account.Id] {
			return nil, model.ErrAccountInvalid
		}
		seen[account.Id] = true
		credentials, err := account.OpenCredentials()
		if err != nil {
			return nil, err
		}
		workspace, _, err := accountCNBWorkspace(credentials)
		if err != nil {
			clearAccountCredentialValues(credentials)
			return nil, err
		}
		secrets := accountSourceCredentialSecrets(account, credentials)
		clearAccountCredentialValues(credentials)
		group := groups[workspace.Org]
		if group == nil {
			group = &organization{
				view:      CNBOrganizationView{Org: workspace.Org, AccountIDs: []int{}, Status: "disabled"},
				endpoints: map[string]bool{},
			}
			groups[workspace.Org] = group
		}
		group.secrets = append(group.secrets, secrets...)
		group.view.AccountIDs = append(group.view.AccountIDs, account.Id)
		if account.Status == "active" {
			group.view.Status = "active"
		} else if account.Status == "error" && group.view.Status != "active" {
			group.view.Status = "error"
		}
		if workspace.Endpoint != "" {
			group.endpoints[workspace.Endpoint] = true
		}
		if group.workspace == nil || workspace.RegisteredAt > group.workspace.RegisteredAt {
			group.workspace = workspace
			group.view.Repo, group.view.Endpoint = workspace.Repo, workspace.Endpoint
			group.view.UpstreamMode, group.view.RegisteredAt = workspace.UpstreamMode, workspace.RegisteredAt
		}
		if account.UsageSnapshot == "" {
			continue
		}
		snapshot, parseErr := parseAccountProviderQuotaCache("cnb", []byte(account.UsageSnapshot), account.UsageFetchedAt)
		if parseErr != nil {
			var failure struct {
				Class string `json:"error_class"`
			}
			if len(account.UsageSnapshot) <= accountQuotaBodyLimit {
				_ = common.UnmarshalJsonStr(account.UsageSnapshot, &failure)
			}
			snapshot = accountUsageFailure(failure.Class, max(0, account.UsageFetchedAt))
		}
		if group.view.UsageSnapshot == nil || snapshot.FetchedAt > group.view.UsageSnapshot.FetchedAt ||
			snapshot.FetchedAt == group.view.UsageSnapshot.FetchedAt && account.Id < group.usageID {
			group.view.UsageSnapshot, group.usageID = snapshot, account.Id
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	views := make([]CNBOrganizationView, 0, len(keys))
	for _, key := range keys {
		group := groups[key]
		slices.SortFunc(group.secrets, func(a, b string) int {
			if len(a) != len(b) {
				return len(b) - len(a)
			}
			return strings.Compare(a, b)
		})
		for _, field := range []*string{&group.view.Org, &group.view.Repo, &group.view.Endpoint, &group.view.UpstreamMode} {
			*field = redactAccountText(*field, group.secrets)
		}
		if strings.Contains(group.view.Endpoint, "[redacted]") {
			group.view.Endpoint = ""
		}
		if !slices.Contains([]string{"inherit", "auto", "ide", "classic"}, group.view.UpstreamMode) {
			group.view.UpstreamMode = ""
		}
		registeredAt, err := common.Marshal(group.view.RegisteredAt)
		if err != nil {
			return nil, model.ErrAccountInvalid
		}
		group.view.RegisteredAt = 0
		_ = common.Unmarshal(maskAccountMetadata("registered_at", registeredAt, group.secrets), &group.view.RegisteredAt)
		if len(group.endpoints) > 1 {
			group.view.Conflict, group.view.Status = true, "conflict"
			group.view.Repo, group.view.Endpoint, group.view.UpstreamMode = "", "", ""
			group.view.RegisteredAt = 0
		}
		views = append(views, group.view)
	}
	return views, nil
}
