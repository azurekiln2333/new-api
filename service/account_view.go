package service

import (
	"bytes"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type AccountView struct {
	model.Account
	CredentialsMasked map[string]string            `json:"credentials_masked"`
	Extra             map[string]common.RawMessage `json:"extra"`
	ExtraJSON         string                       `json:"extra_json"`
	UsageSnapshot     *AccountUsageSnapshot        `json:"usage_snapshot"`
	ProxyPending      bool                         `json:"proxy_pending"`
	CNB               *cnbWorkspaceMetadata        `json:"cnb,omitempty"`
}

// AccountManagementView is the only non-export account projection. Each
// credential is write-only, including short secrets and nested JSON values.
func AccountManagementView(account *model.Account) (*AccountView, error) {
	credentials, err := account.OpenCredentials()
	if err != nil {
		return nil, err
	}
	defer clearAccountCredentialValues(credentials)
	view := &AccountView{Account: *account, CredentialsMasked: map[string]string{}, Extra: map[string]common.RawMessage{}, ProxyPending: accountHasPendingProxy(account)}
	secrets := accountSourceCredentialSecrets(account, credentials)
	// Overlapping secrets must redact in a stable order, longest first.
	slices.SortFunc(secrets, func(left, right string) int {
		if len(left) != len(right) {
			return len(right) - len(left)
		}
		return strings.Compare(left, right)
	})
	for key := range credentials {
		view.CredentialsMasked[redactAccountText(key, secrets)] = "set"
	}
	if common.UnmarshalJsonStr(account.Extra, &view.Extra) != nil {
		return nil, common.ErrSecretBoxInvalid
	}
	view.Extra = maskAccountMetadataObject(view.Extra, secrets)
	extraJSON, err := common.Marshal(view.Extra)
	if err != nil {
		return nil, common.ErrSecretBoxInvalid
	}
	view.ExtraJSON = string(extraJSON)
	for _, field := range []*string{&view.Name, &view.Notes, &view.Platform, &view.Type, &view.Status, &view.ErrorMessage, &view.TempUnschedulableReason} {
		*field = redactAccountText(*field, secrets)
	}
	if account.Platform == "cnb" {
		if workspace, _, err := accountCNBWorkspace(credentials); err == nil {
			for _, field := range []*string{&workspace.Org, &workspace.Repo, &workspace.Endpoint, &workspace.UpstreamMode} {
				*field = redactAccountText(*field, secrets)
			}
			if strings.Contains(workspace.Endpoint, "[redacted]") {
				workspace.Endpoint = ""
			}
			if !slices.Contains([]string{"inherit", "auto", "ide", "classic"}, workspace.UpstreamMode) {
				workspace.UpstreamMode = ""
			}
			registeredAt, err := common.Marshal(workspace.RegisteredAt)
			if err != nil {
				return nil, model.ErrAccountInvalid
			}
			workspace.RegisteredAt = 0
			_ = common.Unmarshal(maskAccountMetadata("registered_at", registeredAt, secrets), &workspace.RegisteredAt)
			view.CNB = workspace
		}
	}
	if account.UsageSnapshot != "" {
		body := []byte(account.UsageSnapshot)
		fetchedAt := max(int64(0), account.UsageFetchedAt)
		var snapshot *AccountUsageSnapshot
		if account.Platform == "anthropic" {
			snapshot, _ = ParseClaudeAccountUsage(body, fetchedAt)
		} else if account.Platform == "openai" {
			snapshot, _ = ParseCodexAccountUsage(body, fetchedAt)
		} else if account.Platform == "cnb" || account.Platform == "codebuddy" || account.Platform == "workbuddy" {
			snapshot, _ = parseAccountProviderQuotaCache(account.Platform, body, fetchedAt)
		}
		if snapshot == nil {
			// Old caches and other writers are not trusted presentation sources.
			// Retain only a known class; never reflect their message or timestamp.
			var failure struct {
				ErrorClass string `json:"error_class"`
			}
			if len(body) <= 1<<20 {
				_ = common.Unmarshal(body, &failure)
			}
			snapshot = accountUsageFailure(failure.ErrorClass, fetchedAt)
		}
		clear(body)
		view.UsageSnapshot = snapshot
	}
	return view, nil
}

func accountCredentialStrings(raw common.RawMessage) []string {
	if common.GetJsonType(raw) == "number" {
		return []string{string(bytes.TrimSpace(raw))}
	}
	var text string
	if common.Unmarshal(raw, &text) == nil && text != "" {
		return []string{text}
	}
	var object map[string]common.RawMessage
	if common.GetJsonType(raw) == "object" && common.Unmarshal(raw, &object) == nil {
		values := []string{}
		for _, item := range object {
			values = append(values, accountCredentialStrings(item)...)
		}
		return values
	}
	var items []common.RawMessage
	if common.GetJsonType(raw) == "array" && common.Unmarshal(raw, &items) == nil {
		values := []string{}
		for _, item := range items {
			values = append(values, accountCredentialStrings(item)...)
		}
		return values
	}
	return nil
}

func redactAccountText(value string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
	}
	return value
}

// Redacted names are not identities: distinct secret-bearing keys can project
// to the same label. Preserve every masked value under a stable unique label,
// reserving original names so a synthetic suffix cannot overwrite a safe key.
func maskAccountMetadataObject(object map[string]common.RawMessage, secrets []string) map[string]common.RawMessage {
	redacted := make(map[string]common.RawMessage, len(object))
	for _, key := range slices.Sorted(maps.Keys(object)) {
		base := redactAccountText(key, secrets)
		name := base
		for suffix := 2; ; suffix++ {
			_, used := redacted[name]
			_, reserved := object[name]
			if !used && (!reserved || name == key) {
				break
			}
			name = base + " (" + strconv.Itoa(suffix) + ")"
		}
		redacted[name] = maskAccountMetadata(key, object[key], secrets)
	}
	return redacted
}

func maskAccountMetadata(key string, raw common.RawMessage, secrets []string) common.RawMessage {
	normalized := strings.ToLower(key)
	for _, fragment := range []string{"token", "password", "secret", "credential", "authorization", "cookie", "proxy_key", "api_key", "private_key"} {
		if strings.Contains(normalized, fragment) {
			return common.RawMessage(`"set"`)
		}
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return raw
	}
	if common.GetJsonType(raw) == "number" {
		value := string(bytes.TrimSpace(raw))
		for _, secret := range secrets {
			if value == secret {
				return common.RawMessage(`"[redacted]"`)
			}
		}
		return raw
	}
	var text string
	if common.Unmarshal(raw, &text) == nil {
		text = redactAccountText(text, secrets)
		encoded, _ := common.Marshal(text)
		return encoded
	}
	var object map[string]common.RawMessage
	if common.GetJsonType(raw) == "object" && common.Unmarshal(raw, &object) == nil {
		encoded, _ := common.Marshal(maskAccountMetadataObject(object, secrets))
		return encoded
	}
	var items []common.RawMessage
	if common.GetJsonType(raw) == "array" && common.Unmarshal(raw, &items) == nil {
		for i := range items {
			items[i] = maskAccountMetadata("", items[i], secrets)
		}
		encoded, _ := common.Marshal(items)
		return encoded
	}
	return raw
}
