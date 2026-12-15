package service

import (
	"bytes"
	"math/big"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var cnbWorkspaceHost = regexp.MustCompile(`^[a-z0-9-]+-[0-9]+\.cnb\.run$`)

// NormalizeCNBWorkspaceEndpoint validates display metadata, not a network
// destination. Quota requests always use the fixed CNB charge API host.
func NormalizeCNBWorkspaceEndpoint(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if len(raw) > 500 || strings.ContainsAny(raw, "\\?#%") || strings.ContainsFunc(raw, unicode.IsSpace) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", model.ErrAccountInvalid
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Opaque != "" || parsed.User != nil || !cnbWorkspaceHost.MatchString(parsed.Host) || parsed.Path != "" && parsed.Path != "/" {
		return "", model.ErrAccountInvalid
	}
	return "https://" + parsed.Host, nil
}

func NormalizeCNBOrganization(org, repo string) (string, error) {
	if len(org) > 200 || len(repo) > 400 || org != strings.TrimSpace(org) || repo != strings.TrimSpace(repo) {
		return "", model.ErrAccountInvalid
	}
	if repo != "" {
		parent, _, found := strings.Cut(repo, "/")
		if !found || org != "" && org != parent {
			return "", model.ErrAccountInvalid
		}
		for part := range strings.SplitSeq(repo, "/") {
			if !accountCNBOrganization(part) {
				return "", model.ErrAccountInvalid
			}
		}
		org = parent
	}
	if !accountCNBOrganization(org) {
		return "", model.ErrAccountInvalid
	}
	return org, nil
}

type cnbWorkspaceMetadata struct {
	Org          string `json:"org"`
	Repo         string `json:"repo"`
	Endpoint     string `json:"endpoint"`
	UpstreamMode string `json:"upstream_mode"`
	RegisteredAt int64  `json:"registered_at"`
}

// Read the current encrypted source document, not a duplicate token or Extra
// cache. Validation does not rewrite the document used by the source exporter.
func accountCNBWorkspace(credentials map[string]common.RawMessage) (*cnbWorkspaceMetadata, string, error) {
	metadata := &cnbWorkspaceMetadata{UpstreamMode: "inherit"}
	for _, field := range []struct {
		key    string
		target *string
	}{
		{"org", &metadata.Org}, {"repo", &metadata.Repo},
		{"endpoint", &metadata.Endpoint}, {"upstreamMode", &metadata.UpstreamMode},
	} {
		if raw, present := credentials[field.key]; present && (common.GetJsonType(raw) != "string" || common.Unmarshal(raw, field.target) != nil) {
			return nil, "", model.ErrAccountInvalid
		}
	}
	var err error
	metadata.Org, err = NormalizeCNBOrganization(metadata.Org, metadata.Repo)
	if err != nil {
		return nil, "", err
	}
	metadata.Endpoint, err = NormalizeCNBWorkspaceEndpoint(metadata.Endpoint)
	if metadata.UpstreamMode == "" {
		metadata.UpstreamMode = "inherit"
	}
	if err != nil || !slices.Contains([]string{"inherit", "auto", "ide", "classic"}, metadata.UpstreamMode) {
		return nil, "", model.ErrAccountInvalid
	}
	if raw, present := credentials["registeredAt"]; present && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		at := accountQuotaTimestamp(raw)
		if at == nil {
			return nil, "", model.ErrAccountInvalid
		}
		metadata.RegisteredAt = *at
	}
	var secrets map[string]common.RawMessage
	if raw, present := credentials["secrets"]; present && (common.GetJsonType(raw) != "object" || common.Unmarshal(raw, &secrets) != nil) {
		return nil, "", model.ErrAccountInvalid
	}
	personal := ""
	for _, alias := range []struct {
		outer, inner string
		required     bool
	}{
		{"apiKey", "proxyKey", true}, {"cnbToken", "pat", false},
		{"registrationToken", "registrationToken", false},
	} {
		outerRaw, outerPresent := credentials[alias.outer]
		innerRaw, innerPresent := secrets[alias.inner]
		var outer, inner string
		if outerPresent && (common.GetJsonType(outerRaw) != "string" || common.Unmarshal(outerRaw, &outer) != nil) ||
			innerPresent && (common.GetJsonType(innerRaw) != "string" || common.Unmarshal(innerRaw, &inner) != nil) ||
			outerPresent && innerPresent && outer != inner {
			return nil, "", model.ErrAccountInvalid
		}
		value := outer
		if !outerPresent {
			value = inner
		}
		if alias.required && value == "" || value != "" && !accountQuotaHeaderValue(value, false) {
			return nil, "", model.ErrAccountInvalid
		}
		if alias.outer == "cnbToken" {
			personal = value
		}
	}
	return metadata, personal, nil
}

func accountQuotaHeaderValue(value string, allowEmpty bool) bool {
	if value == "" {
		return allowEmpty
	}
	if len(value) > 24000 {
		return false
	}
	for _, char := range value {
		if char <= ' ' || char >= 127 {
			return false
		}
	}
	return true
}

func accountCodeBuddyUID(account map[string]common.RawMessage) (string, error) {
	raw := bytes.TrimSpace(account["uid"])
	if common.GetJsonType(raw) == "number" {
		if len(raw) > 256 {
			return "", model.ErrAccountInvalid
		}
		if at := strings.IndexAny(string(raw), "eE"); at >= 0 {
			exponent, err := strconv.Atoi(string(raw[at+1:]))
			if err != nil || exponent < -128 || exponent > 128 {
				return "", model.ErrAccountInvalid
			}
		}
		value, valid := new(big.Rat).SetString(string(raw))
		if !valid || !value.IsInt() {
			return "", model.ErrAccountInvalid
		}
		return value.Num().String(), nil
	}
	uid := strings.TrimSpace(accountCredentialText(account, "uid"))
	if uid != "" {
		return uid, nil
	}
	email := strings.TrimSpace(accountCredentialText(account, "email"))
	if !strings.Contains(email, "@") || email == strings.TrimSpace(accountCredentialText(account, "nickname")) {
		return "", model.ErrAccountInvalid
	}
	return strings.ToLower(email), nil
}

func accountSourceCredentialSecrets(account *model.Account, credentials map[string]common.RawMessage) []string {
	publicCNB := false
	if account.Platform == "cnb" {
		_, _, err := accountCNBWorkspace(credentials)
		publicCNB = err == nil
	}
	secrets := []string{}
	for key, raw := range credentials {
		// Only validated CNB metadata is non-secret. Unknown members retain
		// the conservative write-only projection used by other sources.
		if publicCNB && slices.Contains([]string{"id", "name", "org", "repo", "endpoint", "upstreamMode", "group", "enabled", "registeredAt"}, key) {
			continue
		}
		secrets = append(secrets, accountCredentialStrings(raw)...)
	}
	return secrets
}
