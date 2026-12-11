package service

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type AccountView struct {
	model.Account
	CredentialsMasked map[string]string            `json:"credentials_masked"`
	Extra             map[string]common.RawMessage `json:"extra"`
	ExtraJSON         string                        `json:"extra_json"`
	UsageSnapshot     *AccountUsageSnapshot         `json:"usage_snapshot"`
	ProxyPending      bool                          `json:"proxy_pending"`
}

// AccountManagementView is the only non-export account projection. Each
// credential is write-only, including short secrets and nested JSON values.
func AccountManagementView(account *model.Account) (*AccountView, error) {
	credentials, err := account.OpenCredentials()
	if err != nil {
		return nil, err
	}
	view := &AccountView{Account: *account, CredentialsMasked: map[string]string{}, Extra: map[string]common.RawMessage{}, ProxyPending: accountHasPendingProxy(account)}
	secrets := make([]string, 0, len(credentials))
	for _, value := range credentials {
		secrets = append(secrets, accountCredentialStrings(value)...)
		if common.GetJsonType(value) == "number" {
			secrets = append(secrets, string(value))
		}
	}
	for key := range credentials {
		view.CredentialsMasked[redactAccountText(key, secrets)] = "set"
	}
	if common.UnmarshalJsonStr(account.Extra, &view.Extra) != nil {
		return nil, common.ErrSecretBoxInvalid
	}
	redactedExtra := make(map[string]common.RawMessage, len(view.Extra))
	for key, raw := range view.Extra {
		redactedExtra[redactAccountText(key, secrets)] = maskAccountMetadata(key, raw, secrets)
	}
	view.Extra = redactedExtra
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
			switch failure.ErrorClass {
			case "auth":
				snapshot.Message = "Access token expired"
			case "proxy":
				snapshot.Message = "Account proxy is unavailable"
			case "timeout":
				snapshot.Message = "Account usage request timed out"
			case "network", "upstream":
				snapshot.Message = "Failed to fetch account usage"
			case "rate_limit":
				snapshot.Message = "Account usage is rate limited"
			case "unsupported":
				snapshot.Message = "Plan usage is not supported for this account"
			default:
				snapshot.ErrorClass, snapshot.Message = "response", ErrAccountUsageResponse.Error()
			}
		}
		clear(body)
		view.UsageSnapshot = snapshot
	}
	return view, nil
}

func accountCredentialStrings(raw common.RawMessage) []string {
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
		redacted := make(map[string]common.RawMessage, len(object))
		for name, value := range object {
			redacted[redactAccountText(name, secrets)] = maskAccountMetadata(name, value, secrets)
		}
		encoded, _ := common.Marshal(redacted)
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
