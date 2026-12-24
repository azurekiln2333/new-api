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
	CredentialsMasked map[string]string `json:"credentials_masked"`
	// SiteAccount carries the non-secret fields of a check-in site account
	// (platform newapi or sub2api). Passwords, tokens and TOTP never appear
	// here; those stay in CredentialsMasked only.
	SiteAccount   *AccountCheckinSiteView      `json:"site_account,omitempty"`
	Extra         map[string]common.RawMessage `json:"extra"`
	ExtraJSON     string                       `json:"extra_json"`
	UsageSnapshot *AccountUsageSnapshot        `json:"usage_snapshot"`
	ProxyPending  bool                         `json:"proxy_pending"`
}

// AccountCheckinSiteView are the non-secret, editable fields of a check-in
// site account shown back to the console.
type AccountCheckinSiteView struct {
	SiteURL  string `json:"site_url"`
	Username string `json:"username"`
	Email    string `json:"email"`
	UserID   string `json:"user_id"`
	AuthMode string `json:"auth_mode"`
}

// accountCheckinPublicFields are the credential keys of a check-in site
// account that are ordinary metadata and must not be treated as secrets.
var accountCheckinPublicFields = []string{AccountCredentialSiteURL, AccountCredentialUsername, AccountCredentialEmail, AccountCredentialUserID, AccountCredentialAuthMode}

func accountCheckinSiteView(credentials map[string]common.RawMessage) *AccountCheckinSiteView {
	top := func(key string) string {
		raw, ok := credentials[key]
		if !ok {
			return ""
		}
		var value string
		_ = common.Unmarshal(raw, &value)
		return value
	}
	return &AccountCheckinSiteView{
		SiteURL: top(AccountCredentialSiteURL), Username: top(AccountCredentialUsername),
		Email: top(AccountCredentialEmail), UserID: top(AccountCredentialUserID), AuthMode: top(AccountCredentialAuthMode),
	}
}

// AccountManagementView is the only non-export account projection. Each
// credential is write-only, including short secrets and nested JSON values.
// Check-in site accounts (newapi, sub2api) echo back their non-secret fields
// in site_account only; their passwords, tokens and TOTP never leave.
func AccountManagementView(account *model.Account) (*AccountView, error) {
	credentials, err := account.OpenCredentials()
	if err != nil {
		return nil, err
	}
	view := &AccountView{Account: *account, CredentialsMasked: map[string]string{}, Extra: map[string]common.RawMessage{}, ProxyPending: accountHasPendingProxy(account)}
	secrets := make([]string, 0, len(credentials))
	for _, value := range credentials {
		secrets = append(secrets, accountCredentialStrings(value)...)
	}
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
	if accountCheckinPlatform(account.Platform) {
		// Site URL, username, email, user ID and mode are metadata of a
		// check-in account: they are shown back and never masked. Only the
		// password, tokens and TOTP stay secrets.
		view.SiteAccount = accountCheckinSiteView(credentials)
	}
	// The values of a check-in site account are ordinary identity metadata:
	// they must not be treated as secrets when masking names, notes or extra.
	var redactSecrets []string
	if accountCheckinPlatform(account.Platform) {
		for key, value := range credentials {
			if slices.Contains(accountCheckinPublicFields, key) {
				continue
			}
			redactSecrets = append(redactSecrets, accountCredentialStrings(value)...)
		}
		slices.SortFunc(redactSecrets, func(left, right string) int {
			if len(left) != len(right) {
				return len(right) - len(left)
			}
			return strings.Compare(left, right)
		})
		secrets = redactSecrets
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
	if account.UsageSnapshot != "" {
		body := []byte(account.UsageSnapshot)
		fetchedAt := max(int64(0), account.UsageFetchedAt)
		var snapshot *AccountUsageSnapshot
		if account.Platform == "anthropic" {
			snapshot, _ = ParseClaudeAccountUsage(body, fetchedAt)
		} else if account.Platform == "openai" {
			snapshot, _ = ParseCodexAccountUsage(body, fetchedAt)
		} else if account.Platform == "cnb" {
			snapshot, _ = ParseCNBQuotaSnapshot(body, fetchedAt)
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
			snapshot = &AccountUsageSnapshot{ErrorClass: failure.ErrorClass, FetchedAt: fetchedAt}
			if message := accountUsageErrorMessage(failure.ErrorClass); message != "" {
				snapshot.Message = message
			} else {
				snapshot.ErrorClass, snapshot.Message = "response", ErrAccountUsageResponse.Error()
			}
		} else {
			// A failed refresh keeps the last valid windows but records its
			// class in the stored snapshot; the view surfaces it as a warning.
			var stored struct {
				ErrorClass string `json:"error_class"`
			}
			if len(body) <= 1<<20 && common.Unmarshal(body, &stored) == nil {
				applyAccountUsageWarning(snapshot, stored.ErrorClass)
			}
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
