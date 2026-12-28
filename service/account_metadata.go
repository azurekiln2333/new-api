package service

import (
	"cmp"
	"context"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// AccountCredentialRow is a management projection, never a routing candidate.
// Missing scheduler/quota facts remain absent rather than inferred defaults.
type AccountCredentialRow struct {
	model.AccountMetadataValues
	Kind        string         `json:"kind"`
	RowID       string         `json:"row_id"`
	SourceKey   string         `json:"source_key"`
	SourceID    int            `json:"source_id,omitempty"`
	SourceName  string         `json:"source_name,omitempty"`
	SourceLabel string         `json:"source_label"`
	Name        string         `json:"name"`
	Platform    string         `json:"platform"`
	Type        string         `json:"type"`
	Status      string         `json:"status"`
	Account     *AccountView   `json:"account,omitempty"`
	Credential  *CPACredential `json:"credential,omitempty"`
	// local is the stored account of a local row. Account, its console view, is
	// built for the rows of one page only, so filters and sorts read local.
	local *model.Account
	quota *float64
}

type AccountCredentialQuery struct {
	Source     string
	Keyword    string
	GroupName  *string
	Tag        string
	Platform   string
	Type       string
	Status     string
	Pinned     *bool
	Visibility string
	Sort       string
	Order      string
	Page       int
	PageSize   int
}

type AccountCredentialList struct {
	Items    []AccountCredentialRow   `json:"items"`
	Total    int                      `json:"total"`
	Page     int                      `json:"page"`
	PageSize int                      `json:"page_size"`
	Groups   []string                 `json:"groups"`
	Stats    AccountCredentialStats   `json:"stats"`
	Errors   []AccountCredentialError `json:"errors"`
}

// AccountCredentialStats counts every credential matching the filters other than
// status and visibility, across local accounts and all CPA sources, before paging.
type AccountCredentialStats struct {
	All      int `json:"all"`
	Normal   int `json:"normal"`
	Abnormal int `json:"abnormal"`
	Disabled int `json:"disabled"`
	Hidden   int `json:"hidden"`
}

type AccountCredentialGroup struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type AccountCredentialError struct {
	SourceID   int    `json:"source_id"`
	SourceName string `json:"source_name"`
	Code       string `json:"code"`
	ErrorClass string `json:"error_class"`
	Message    string `json:"message"`
}

func canonicalAccountPlatform(raw string) string {
	lower := strings.ToLower(raw)
	switch lower {
	case "claude", "anthropic":
		return "anthropic"
	case "codex", "openai":
		return "openai"
	default:
		return lower
	}
}

func ParseAccountCredentialQuery(values url.Values) (AccountCredentialQuery, error) {
	query := AccountCredentialQuery{Source: "all", Visibility: "visible", Sort: "priority", Page: 1, PageSize: 20}
	for name, entries := range values {
		if len(entries) != 1 || !slices.Contains([]string{"p", "page_size", "source", "keyword", "group_name", "tag", "platform", "type", "status", "pinned", "visibility", "sort", "order"}, name) ||
			!utf8.ValidString(entries[0]) || strings.ContainsRune(entries[0], '\x00') {
			return query, model.ErrAccountInvalid
		}
	}
	if raw, present := values["source"]; present {
		query.Source = raw[0]
	}
	if query.Source != "all" && query.Source != "local" && query.Source != "cpa" {
		id, err := strconv.Atoi(strings.TrimPrefix(query.Source, "cpa:"))
		if !strings.HasPrefix(query.Source, "cpa:") || err != nil || id <= 0 || query.Source != "cpa:"+strconv.Itoa(id) {
			return query, model.ErrAccountInvalid
		}
	}
	query.Keyword, query.Tag = values.Get("keyword"), values.Get("tag")
	query.Platform, query.Type, query.Status = values.Get("platform"), values.Get("type"), values.Get("status")
	if len(query.Keyword) > 400 || utf8.RuneCountInString(query.Tag) > 64 || len(query.Platform) > 128 || len(query.Type) > 128 || len(query.Status) > 128 {
		return query, model.ErrAccountInvalid
	}
	query.Platform = canonicalAccountPlatform(query.Platform)
	query.Type, query.Status = strings.ToLower(query.Type), strings.ToLower(query.Status)
	if raw, present := values["group_name"]; present {
		if utf8.RuneCountInString(raw[0]) > 100 {
			return query, model.ErrAccountInvalid
		}
		query.GroupName = &raw[0]
	}
	if raw, present := values["pinned"]; present {
		if raw[0] != "true" && raw[0] != "false" {
			return query, model.ErrAccountInvalid
		}
		query.Pinned = common.GetPointer(raw[0] == "true")
	}
	if raw, present := values["visibility"]; present {
		query.Visibility = raw[0]
	}
	if !slices.Contains([]string{"visible", "all", "hidden"}, query.Visibility) {
		return query, model.ErrAccountInvalid
	}
	if raw, present := values["sort"]; present {
		query.Sort = raw[0]
	}
	if !slices.Contains([]string{"priority", "weight", "recent", "quota_remaining", "created"}, query.Sort) {
		return query, model.ErrAccountInvalid
	}
	query.Order = "desc"
	if query.Sort == "priority" {
		query.Order = "asc"
	}
	if raw, present := values["order"]; present {
		query.Order = raw[0]
	}
	if query.Order != "asc" && query.Order != "desc" {
		return query, model.ErrAccountInvalid
	}
	if raw, present := values["p"]; present {
		page, err := strconv.Atoi(raw[0])
		if err != nil || page <= 0 || page > 1000000 {
			return query, model.ErrAccountInvalid
		}
		query.Page = page
	}
	if raw, present := values["page_size"]; present {
		size, err := strconv.Atoi(raw[0])
		if err != nil || size <= 0 || size > 100 {
			return query, model.ErrAccountInvalid
		}
		query.PageSize = size
	}
	return query, nil
}

// ListSourceCredentialsFresh bypasses the display cache for mutation preflight.
// The existing dispatch gate still enforces source admission, auth lockout,
// single-flight transport ownership, and revision-safe result validation.
func (client *CPAClient) ListSourceCredentialsFresh(ctx context.Context, sourceID int) (*CPACredentialsResult, error) {
	if sourceID <= 0 {
		return nil, model.ErrCPASourceNotFound
	}
	revision, generation, sourceName, err := client.checkGate(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	result, err := client.fetchList(ctx, sourceID, sourceName, revision, false)
	if err != nil {
		return nil, err
	}
	currentRevision, currentGeneration, _, err := client.checkGate(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	if currentRevision != revision || currentGeneration != generation {
		return nil, model.ErrCPASettingsChanged
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// LoadAccountCredentialRows reuses the guarded CPA client: it does not probe
// quota, retry refused management credentials, decrypt secrets for searching,
// or discard metadata when one upstream source fails.
func LoadAccountCredentialRows(ctx context.Context, query AccountCredentialQuery, client *CPAClient) ([]AccountCredentialRow, []CPASourceFailure, error) {
	rows := make([]AccountCredentialRow, 0)
	failures := make([]CPASourceFailure, 0)
	if query.Source == "all" || query.Source == "local" {
		var accounts []model.Account
		if err := model.DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Order("id").Find(&accounts).Error; err != nil {
			return nil, nil, model.ErrAccountStorage
		}
		for index := range accounts {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			tags, err := model.AccountMetadataTags(accounts[index].Tags)
			if err != nil {
				return nil, nil, err
			}
			rows = append(rows, AccountCredentialRow{
				AccountMetadataValues: model.AccountMetadataValues{Pinned: accounts[index].Pinned, Hidden: accounts[index].Hidden, GroupName: accounts[index].GroupName, Tags: tags},
				Kind:                  "local", RowID: "local:" + strconv.Itoa(accounts[index].Id), SourceKey: "local", SourceLabel: "Local",
				Name: accounts[index].Name, Platform: canonicalAccountPlatform(accounts[index].Platform), Type: strings.ToLower(accounts[index].Type), Status: strings.ToLower(accounts[index].Status), local: &accounts[index],
			})
		}
	}
	if query.Source != "local" {
		sourceID := 0
		if raw, ok := strings.CutPrefix(query.Source, "cpa:"); ok {
			sourceID, _ = strconv.Atoi(raw)
		}
		credentials, sourceFailures, _, err := client.ListAllSourceCredentials(ctx, sourceID)
		if err != nil {
			return nil, nil, err
		}
		failures = sourceFailures
		metadataSourceIDs := []int{}
		if sourceID > 0 {
			metadataSourceIDs = append(metadataSourceIDs, sourceID)
		}
		metadata, err := model.ListCPAAccountMetadata(ctx, metadataSourceIDs, client.database())
		if err != nil {
			return nil, nil, err
		}
		for index := range credentials {
			credential := &credentials[index]
			identity := model.AccountMetadataIdentity{Kind: "cpa", SourceID: credential.SourceID, AuthIndex: credential.AuthIndex}
			values, ok := metadata[identity]
			if !ok {
				values.Tags = []string{}
			}
			// Match the existing accounts-table projection before any filter,
			// count or page: provider type is not the credential account type.
			kind := strings.ToLower(credential.AccountType)
			if kind == "api_key" {
				kind = "apikey"
			} else if kind == "" {
				kind = credential.PlanType
			}
			status := "error"
			if credential.Disabled {
				status = "disabled"
			} else if !credential.Unavailable && credential.Status == "active" {
				status = "active"
			}
			provider := credential.Provider
			if provider == "" {
				provider = credential.Type
			}
			platform := canonicalAccountPlatform(provider)
			name := credential.Name
			if name == "" {
				name = credential.AuthIndex
			}
			rows = append(rows, AccountCredentialRow{
				AccountMetadataValues: values, Kind: "cpa", RowID: "cpa:" + strconv.Itoa(credential.SourceID) + ":" + credential.AuthIndex,
				SourceKey: "cpa:" + strconv.Itoa(credential.SourceID), SourceID: credential.SourceID, SourceName: credential.SourceName,
				SourceLabel: "CPA · " + credential.SourceName, Name: name, Platform: platform, Type: kind, Status: status, Credential: credential,
			})
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return rows, failures, nil
}

// QueryAccountCredentialRows combines both sources before filtering/counting,
// pin-tier sorting and paging. No database collation or SQL JSON dialect can
// change exact group/tag identities or case-insensitive safe display searches.
func QueryAccountCredentialRows(ctx context.Context, rows []AccountCredentialRow, query AccountCredentialQuery) (*AccountCredentialList, error) {
	if query.Page < 1 || query.PageSize < 1 || query.PageSize > 100 {
		return nil, model.ErrAccountInvalid
	}
	groups := make(map[string]struct{})
	filtered := make([]AccountCredentialRow, 0, len(rows))
	stats := AccountCredentialStats{}
	keyword := strings.ToLower(query.Keyword)
	// One timestamp for the whole query so a row cannot flip between normal
	// and abnormal while the list is being classified and paged.
	now := time.Now().Unix()
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if query.Source == "local" && row.Kind != "local" || query.Source == "cpa" && row.Kind != "cpa" || strings.HasPrefix(query.Source, "cpa:") && row.SourceKey != query.Source {
			continue
		}
		if row.GroupName != "" {
			groups[row.GroupName] = struct{}{}
		}
		// Classify once so the stat chips and the status filter agree: an
		// account paused for its quota or still inside a rate-limit cooldown
		// needs attention like a failed one, and a disabled account stays
		// disabled even while a cooldown is running.
		status := row.Status
		rateLimited := false
		if status != "disabled" && row.local != nil {
			rateLimited = status == "active" &&
				max(row.local.RateLimitResetAt, row.local.TempUnschedulableUntil) > now
			if row.local.QuotaPaused || rateLimited {
				status = "error"
			}
		}
		if query.Pinned != nil && row.Pinned != *query.Pinned ||
			query.GroupName != nil && row.GroupName != *query.GroupName || query.Tag != "" && !slices.Contains(row.Tags, query.Tag) ||
			query.Platform != "" && row.Platform != query.Platform || query.Type != "" && row.Type != query.Type {
			continue
		}
		if keyword != "" {
			search := []string{row.Name, row.GroupName, row.SourceName}
			search = append(search, row.Tags...)
			if row.local != nil {
				search = append(search, row.local.Notes)
				// The list titles an account with its sign-in e-mail address.
				if credentials, err := row.local.OpenCredentials(); err == nil {
					search = append(search, accountCredentialText(credentials, "email", "email_address"))
					clearAccountCredentialValues(credentials)
				}
				var extra map[string]common.RawMessage
				if common.UnmarshalJsonStr(row.local.Extra, &extra) == nil && common.GetJsonType(extra["email"]) == "string" {
					var email string
					_ = common.Unmarshal(extra["email"], &email)
					search = append(search, email)
				}
			}
			if row.Credential != nil {
				search = append(search, row.Credential.Email, row.Credential.Account, row.Credential.AuthIndex, row.Credential.Provider, row.Credential.PlanType)
			}
			if !strings.Contains(strings.ToLower(strings.Join(search, "\n")), keyword) {
				continue
			}
		}
		// Stats count every row that survived the filters, not just the page.
		// Status and visibility come after them: a chip replaces both, so its
		// number stays the size of the list it opens whichever one is chosen.
		if row.Hidden {
			stats.Hidden++
		} else {
			stats.All++
			switch status {
			case "error":
				stats.Abnormal++
			case "disabled":
				stats.Disabled++
			case "active":
				stats.Normal++
			}
		}
		// The derived rate-limited condition is matched like any other status:
		// status=active lists only normal rows, status=error lists every
		// abnormal row (failures, quota pauses and cooldowns), status=rate_limited
		// lists only the rows still inside a cooldown. Every matching row is
		// counted and paged instead of only the page.
		matchesStatus := status == query.Status
		if query.Status == "rate_limited" {
			matchesStatus = rateLimited
		}
		if query.Status != "" && !matchesStatus || query.Visibility == "visible" && row.Hidden || query.Visibility == "hidden" && !row.Hidden {
			continue
		}
		if query.Sort == "quota_remaining" {
			row.quota = accountCredentialQuotaRemaining(row)
		}
		filtered = append(filtered, row)
	}
	slices.SortStableFunc(filtered, func(left, right AccountCredentialRow) int {
		if left.Pinned != right.Pinned {
			if left.Pinned {
				return -1
			}
			return 1
		}
		leftValue, rightValue := accountCredentialSortValue(left, query.Sort), accountCredentialSortValue(right, query.Sort)
		if leftValue == nil && rightValue != nil {
			return 1
		}
		if leftValue != nil && rightValue == nil {
			return -1
		}
		if leftValue != nil && rightValue != nil {
			order := cmp.Compare(*leftValue, *rightValue)
			if query.Order == "desc" {
				order = -order
			}
			if order != 0 {
				return order
			}
		}
		// Ties keep local rows ahead of CPA rows, then fall back to a total
		// order so paging stays deterministic across sources.
		if left.Kind != right.Kind {
			if left.Kind == "local" {
				return -1
			}
			return 1
		}
		if left.local != nil && right.local != nil {
			return cmp.Compare(left.local.Id, right.local.Id)
		}
		return strings.Compare(left.RowID, right.RowID)
	})
	groupNames := make([]string, 0, len(groups))
	for group := range groups {
		groupNames = append(groupNames, group)
	}
	slices.Sort(groupNames)
	total := len(filtered)
	start := min((query.Page-1)*query.PageSize, total)
	end := min(start+query.PageSize, total)
	for index := range filtered[start:end] {
		row := &filtered[start+index]
		if row.local == nil {
			continue
		}
		view, err := AccountManagementView(row.local)
		if err != nil {
			return nil, err
		}
		row.Account = view
		row.Name = view.Name
		row.Platform = canonicalAccountPlatform(view.Platform)
		row.Type = strings.ToLower(view.Type)
		row.Status = strings.ToLower(view.Status)
	}
	return &AccountCredentialList{Items: filtered[start:end], Total: total, Page: query.Page, PageSize: query.PageSize, Groups: groupNames, Stats: stats, Errors: []AccountCredentialError{}}, nil
}

func accountCredentialSortValue(row AccountCredentialRow, field string) *float64 {
	if field == "quota_remaining" {
		return row.quota
	}
	if row.local == nil {
		return nil
	}
	switch field {
	case "priority":
		return common.GetPointer(float64(row.local.Priority))
	case "weight":
		return common.GetPointer(float64(row.local.Weight))
	case "created":
		if row.local.CreatedTime > 0 {
			return common.GetPointer(float64(row.local.CreatedTime))
		}
	case "recent":
		if row.local.LastUsedAt > 0 {
			return common.GetPointer(float64(row.local.LastUsedAt))
		}
	}
	return nil
}

// accountCredentialQuotaRemaining is the percentage left in the window that runs
// out first, taken from the same stored usage the row shows.
func accountCredentialQuotaRemaining(row AccountCredentialRow) *float64 {
	var stored []byte
	if row.local != nil {
		stored = []byte(row.local.UsageSnapshot)
	} else if row.Credential != nil && row.Credential.UsageSnapshot != nil {
		stored = row.Credential.UsageSnapshot.Usage
	}
	var usage AccountUsageSnapshot
	if len(stored) > 0 && common.Unmarshal(stored, &usage) == nil {
		// A row whose last refresh failed still shows, and ranks by, its last
		// known numbers.
		usage.ErrorClass = ""
		var lowest *float64
		for _, bucket := range usage.QuotaSample(nil).Buckets {
			var left float64
			switch {
			case bucket.Utilization != nil:
				left = max(0, 100-*bucket.Utilization)
			case bucket.Remaining != nil && bucket.Total != nil && *bucket.Total > 0:
				left = *bucket.Remaining / *bucket.Total * 100
			default:
				continue
			}
			if lowest == nil || left < *lowest {
				lowest = &left
			}
		}
		if lowest != nil {
			return lowest
		}
	}
	if row.Credential != nil {
		// CPA Claude watermark units are fractions; Codex used-percent is a
		// percentage. Only documented supported window keys are sort facts.
		for _, key := range []string{"anthropic-ratelimit-unified-5h-utilization", "anthropic-ratelimit-unified-7d-utilization", "x-codex-primary-used-percent", "x-codex-secondary-used-percent"} {
			for name, raw := range row.Credential.Quota.Signals {
				if !strings.EqualFold(name, key) {
					continue
				}
				used, err := strconv.ParseFloat(raw, 64)
				if err != nil || math.IsNaN(used) || math.IsInf(used, 0) || used < 0 {
					continue
				}
				if strings.HasPrefix(key, "anthropic-") {
					used *= 100
				}
				return common.GetPointer(max(0, 100-used))
			}
		}
	}
	return nil
}
