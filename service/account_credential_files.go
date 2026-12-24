package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"maps"
	"math/big"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var (
	ErrAccountCredentialFileInvalid       = errors.New("Invalid credential file")
	ErrAccountCredentialSourceUnsupported = errors.New("Account import source is not implemented")
)

type AccountCredentialFile struct {
	Name string
	Data []byte
}

type AccountCredentialImportItem struct {
	Index     int    `json:"index"`
	Source    string `json:"source"`
	Success   bool   `json:"success"`
	AccountID int    `json:"account_id,omitempty"`
	Message   string `json:"message,omitempty"`
}

type AccountCredentialImportResult struct {
	Created int                           `json:"created"`
	Updated int                           `json:"updated,omitempty"`
	Failed  int                           `json:"failed"`
	Items   []AccountCredentialImportItem `json:"items"`
	// Errors lists per-account reasons of sources whose whole document is
	// validated first (gateway-checkin).
	Errors []AccountGatewayCheckinImportError `json:"errors,omitempty"`
	// Bound counts channels bound automatically to a unique account of the
	// imported check-in accounts; Ambiguous counts channels that have several
	// candidate accounts and are left for the user to choose.
	Bound     int `json:"bound,omitempty"`
	Ambiguous int `json:"ambiguous,omitempty"`
}

func accountCredentialSourceSupported(source string) bool {
	return slices.Contains([]string{"native-account-json", "cliproxy-auth-files", "cnb2api-panel", "codearts2api", "codebuddy2api", "zcode2api", AccountGatewayCheckinSource}, source)
}

// AccountGatewayCheckinSource is the import source of the check-in tool
// (gateway-checkin) account export.
const AccountGatewayCheckinSource = "gateway-checkin"

func accountCredentialFileName(source, name string) bool {
	if name == "" || len(name) > 200 || strings.ContainsAny(name, "/\\:\x00") || name == "." || name == ".." {
		return false
	}
	for _, character := range name {
		if character < 32 || character == 127 {
			return false
		}
	}
	if source == "codebuddy2api" {
		return strings.HasSuffix(name, ".info") && name != ".info" && name != "..info"
	}
	if source == "codearts2api" {
		return strings.HasPrefix(name, "codearts-") && strings.HasSuffix(name, ".json")
	}
	return strings.HasSuffix(name, ".json") && name != ".json" && name != "..json"
}

// ExpandAccountCredentialFiles validates every archive before persistence. It
// never extracts to disk or trusts a declared uncompressed size as a read bound.
func ExpandAccountCredentialFiles(source string, inputs []AccountCredentialFile) ([]AccountCredentialFile, error) {
	if !accountCredentialSourceSupported(source) {
		return nil, ErrAccountCredentialSourceUnsupported
	}
	if len(inputs) == 0 || len(inputs) > 100 {
		return nil, ErrAccountCredentialFileInvalid
	}
	if source == AccountGatewayCheckinSource {
		// The gateway check-in export is one validated document, not a set of
		// independent credential files.
		if len(inputs) != 1 || !strings.HasSuffix(inputs[0].Name, ".json") || len(inputs[0].Data) == 0 || len(inputs[0].Data) > 2<<20 {
			return nil, ErrAccountCredentialFileInvalid
		}
		if _, err := ParseAccountGatewayCheckinExport(inputs[0].Data); err != nil {
			return nil, err
		}
		return []AccountCredentialFile{inputs[0]}, nil
	}
	if source == "native-account-json" && len(inputs) != 1 {
		return nil, ErrAccountCredentialFileInvalid
	}
	files := make([]AccountCredentialFile, 0, len(inputs))
	total, uploaded := 0, 0
	for _, input := range inputs {
		uploaded += len(input.Data)
		if uploaded > 32<<20 {
			return nil, ErrAccountCredentialFileInvalid
		}
		if !strings.HasSuffix(input.Name, ".zip") {
			if !accountCredentialFileName(source, input.Name) || len(input.Data) == 0 || len(input.Data) > 1<<20 {
				return nil, ErrAccountCredentialFileInvalid
			}
			files = append(files, input)
			total += len(input.Data)
			continue
		}
		if !accountCredentialFileName("native-account-json", strings.TrimSuffix(input.Name, ".zip")+".json") || len(input.Data) > 16<<20 {
			return nil, ErrAccountCredentialFileInvalid
		}
		if !slices.Contains([]string{"cliproxy-auth-files", "codearts2api", "codebuddy2api"}, source) {
			return nil, ErrAccountCredentialFileInvalid
		}
		reader, err := zip.NewReader(bytes.NewReader(input.Data), int64(len(input.Data)))
		if err != nil || len(reader.File) == 0 || len(reader.File) > 1000 {
			return nil, ErrAccountCredentialFileInvalid
		}
		seen := make(map[string]bool)
		for _, member := range reader.File {
			name := member.Name
			identity := strings.ToLower(name)
			if !accountCredentialFileName(source, name) || !member.Mode().IsRegular() || member.Flags&1 != 0 || seen[identity] || member.UncompressedSize64 > 1<<20 ||
				member.UncompressedSize64 > max(uint64(1), member.CompressedSize64)*200 {
				return nil, ErrAccountCredentialFileInvalid
			}
			seen[identity] = true
			stream, err := member.Open()
			if err != nil {
				return nil, ErrAccountCredentialFileInvalid
			}
			data, readErr := io.ReadAll(io.LimitReader(stream, (1<<20)+1))
			closeErr := stream.Close()
			if readErr != nil || closeErr != nil || len(data) == 0 || len(data) > 1<<20 {
				clear(data)
				return nil, ErrAccountCredentialFileInvalid
			}
			total += len(data)
			if total > 64<<20 || len(files) >= 1000 {
				clear(data)
				return nil, ErrAccountCredentialFileInvalid
			}
			files = append(files, AccountCredentialFile{Name: name, Data: data})
		}
	}
	if total > 64<<20 || len(files) > 1000 {
		return nil, ErrAccountCredentialFileInvalid
	}
	return files, nil
}

// ImportAccountCredentialFiles is additive. Source errors are per record;
// malformed archives and transport limits are rejected before any row is saved.
func ImportAccountCredentialFiles(ctx context.Context, source string, inputs []AccountCredentialFile, databases ...*gorm.DB) (AccountCredentialImportResult, error) {
	result := AccountCredentialImportResult{Items: []AccountCredentialImportItem{}}
	files, err := ExpandAccountCredentialFiles(source, inputs)
	if err != nil {
		return result, err
	}
	if _, err := common.SealSecret(nil, "accounts/import-check"); err != nil {
		return result, err
	}
	if source == AccountGatewayCheckinSource {
		imported, err := ImportAccountGatewayCheckin(ctx, files[0].Data)
		if err != nil {
			return result, err
		}
		return AccountCredentialImportResult{
			Created: imported.Created, Updated: imported.Updated, Failed: imported.Failed, Items: []AccountCredentialImportItem{}, Errors: imported.Errors,
			Bound: imported.Bound, Ambiguous: imported.Ambiguous,
		}, nil
	}
	allRecords := make([]struct {
		filename string
		raw      common.RawMessage
	}, 0, len(files))
	for _, file := range files {
		var raw common.RawMessage
		if common.DecodeJsonBody(bytes.NewReader(file.Data), &raw) != nil {
			raw = nil
		}
		records := []common.RawMessage{raw}
		if source == "zcode2api" || source == "cnb2api-panel" {
			if common.GetJsonType(raw) == "array" {
				if common.Unmarshal(raw, &records) != nil || len(records) == 0 {
					records = []common.RawMessage{nil}
				}
				if len(records) > 1000 {
					return result, ErrAccountCredentialFileInvalid
				}
			} else if source == "cnb2api-panel" {
				var wrapper map[string]common.RawMessage
				if common.Unmarshal(raw, &wrapper) == nil && wrapper["accounts"] != nil {
					if common.Unmarshal(wrapper["accounts"], &records) != nil || len(records) == 0 {
						records = []common.RawMessage{nil}
					}
					if len(records) > 1000 {
						return result, ErrAccountCredentialFileInvalid
					}
				}
			}
		}
		if len(allRecords)+len(records) > 1000 {
			return result, ErrAccountCredentialFileInvalid
		}
		for _, record := range records {
			allRecords = append(allRecords, struct {
				filename string
				raw      common.RawMessage
			}{file.Name, record})
		}
	}
	for _, record := range allRecords {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		item := AccountCredentialImportItem{Index: len(result.Items), Source: source}
		input, err := accountCredentialInput(source, record.filename, record.raw)
		if err == nil {
			var row *model.Account
			row, err = model.CreateAccount(ctx, input, databases...)
			clear(input.ImportData)
			if err == nil {
				item.AccountID, item.Success = row.Id, true
			}
		}
		if err != nil {
			// Transactional callers must roll back the entire batch on storage
			// failure; only invalid source records permit partial success.
			if len(databases) > 0 && !errors.Is(err, ErrAccountCredentialFileInvalid) && !errors.Is(err, model.ErrAccountInvalid) {
				return result, err
			}
			item.Message = ErrAccountCredentialFileInvalid.Error()
			if !errors.Is(err, ErrAccountCredentialFileInvalid) && !errors.Is(err, model.ErrAccountInvalid) {
				item.Message = model.ErrAccountStorage.Error()
			}
			result.Failed++
		} else {
			result.Created++
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}

func accountCredentialText(object map[string]common.RawMessage, keys ...string) string {
	for _, key := range keys {
		var value string
		if common.Unmarshal(object[key], &value) == nil && value != "" {
			return value
		}
	}
	return ""
}

func accountCredentialInput(source, filename string, raw common.RawMessage) (model.AccountInput, error) {
	var object map[string]common.RawMessage
	input := model.AccountInput{}
	if common.GetJsonType(raw) != "object" || common.Unmarshal(raw, &object) != nil || len(object) == 0 {
		return input, ErrAccountCredentialFileInvalid
	}
	state := AccountImportState{Source: source, Proxies: []AccountDataProxy{}}
	if source == "native-account-json" {
		if common.Unmarshal(raw, &input) != nil {
			return input, ErrAccountCredentialFileInvalid
		}
		state.NativeFields = slices.Sorted(maps.Keys(object))
	} else {
		name := strings.TrimSuffix(filename, path.Ext(filename))
		platform, kind := "", "oauth"
		switch source {
		case "cliproxy-auth-files":
			platform = accountCredentialText(object, "type")
			if len(platform) == 0 || len(platform) > 50 {
				return input, ErrAccountCredentialFileInvalid
			}
			for _, value := range platform {
				if !(value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9' || strings.ContainsRune(".-_", value)) {
					return input, ErrAccountCredentialFileInvalid
				}
			}
			state.SourceType = object["type"]
			delete(object, "type")
			if accountCredentialText(object, "api_key") != "" {
				kind = "apikey"
			}
			if accountCredentialText(object, "access_token", "refresh_token", "api_key", "session_token", "token") == "" {
				var nested map[string]common.RawMessage
				_ = common.Unmarshal(object["token"], &nested)
				if accountCredentialText(nested, "access_token", "refresh_token") == "" {
					var serviceAccount map[string]common.RawMessage
					_ = common.Unmarshal(object["service_account"], &serviceAccount)
					if platform != "vertex" || accountCredentialText(serviceAccount, "private_key") == "" {
						return input, ErrAccountCredentialFileInvalid
					}
				}
			}
			if platform == "claude" {
				platform = "anthropic"
			}
			if platform == "codex" {
				platform = "openai"
			}
		case "codearts2api":
			platform = "codearts"
			if accountCredentialText(object, "cloud_dragon_token") == "" {
				return input, ErrAccountCredentialFileInvalid
			}
		case "cnb2api-panel":
			platform, kind = "cnb", "apikey"
			var secrets map[string]common.RawMessage
			if object["secrets"] != nil && common.Unmarshal(object["secrets"], &secrets) != nil {
				return input, ErrAccountCredentialFileInvalid
			}
			for _, alias := range [][2]string{{"apiKey", "proxyKey"}, {"cnbToken", "pat"}, {"registrationToken", "registrationToken"}} {
				outerRaw, outerPresent := object[alias[0]]
				innerRaw, innerPresent := secrets[alias[1]]
				var outer, inner string
				if outerPresent && (common.GetJsonType(outerRaw) != "string" || common.Unmarshal(outerRaw, &outer) != nil) ||
					innerPresent && (common.GetJsonType(innerRaw) != "string" || common.Unmarshal(innerRaw, &inner) != nil) ||
					outerPresent && innerPresent && outer != inner {
					return input, ErrAccountCredentialFileInvalid
				}
			}
			if accountCredentialText(object, "apiKey") == "" && accountCredentialText(secrets, "proxyKey") == "" {
				return input, ErrAccountCredentialFileInvalid
			}
			org, repo := accountCredentialText(object, "org"), accountCredentialText(object, "repo")
			if org == "" {
				org, _, _ = strings.Cut(repo, "/")
			}
			if !accountCNBOrganization(org) {
				return input, ErrAccountCredentialFileInvalid
			}
			if mode := accountCredentialText(object, "upstreamMode"); mode != "" && !slices.Contains([]string{"inherit", "auto", "ide", "classic"}, mode) {
				return input, ErrAccountCredentialFileInvalid
			}
		case "codebuddy2api":
			var auth, account map[string]common.RawMessage
			if common.Unmarshal(object["auth"], &auth) != nil {
				return input, ErrAccountCredentialFileInvalid
			}
			_ = common.Unmarshal(object["account"], &account)
			if len(account) == 0 {
				var accounts []map[string]common.RawMessage
				if common.Unmarshal(object["accounts"], &accounts) == nil && len(accounts) > 0 {
					account = accounts[0]
				}
			}
			uid := strings.TrimSpace(accountCredentialText(account, "uid"))
			if common.GetJsonType(account["uid"]) == "number" {
				rawUID := bytes.TrimSpace(account["uid"])
				numericUID, ok := new(big.Rat).SetString(string(rawUID))
				if len(rawUID) > 256 || !ok || !numericUID.IsInt() {
					return input, ErrAccountCredentialFileInvalid
				}
				uid = numericUID.Num().String()
			}
			email := strings.TrimSpace(accountCredentialText(account, "email"))
			normalizedEmail := strings.ToLower(email)
			placeholderEmail := slices.Contains([]string{"unknown", "手动添加", "未命名账号"}, normalizedEmail)
			if uid == "" && (!strings.Contains(email, "@") || placeholderEmail || email == accountCredentialText(account, "nickname")) {
				return input, ErrAccountCredentialFileInvalid
			}
			profile, err := AccountCodeBuddyProfile(auth)
			if err != nil {
				return input, err
			}
			platform = "codebuddy"
			if strings.HasSuffix(profile, "-work") {
				platform = "workbuddy"
			}
		case "zcode2api":
			platform = "zcode"
			if accountCredentialText(object, "jwt", "bigmodelAccessToken", "zaiAccessToken", "codingPlanApiKey") == "" {
				return input, ErrAccountCredentialFileInvalid
			}
			if realm := accountCredentialText(object, "realm"); realm != "" && realm != "cn" && realm != "intl" && realm != "unknown" {
				return input, ErrAccountCredentialFileInvalid
			}
		default:
			return input, ErrAccountCredentialSourceUnsupported
		}
		input.Name, input.Platform, input.Type, input.Credentials = &name, &platform, &kind, object
		if source == "cnb2api-panel" && object["enabled"] != nil {
			if common.GetJsonType(object["enabled"]) != "boolean" {
				return input, ErrAccountCredentialFileInvalid
			}
			var enabled bool
			if common.Unmarshal(object["enabled"], &enabled) != nil {
				return input, ErrAccountCredentialFileInvalid
			}
			if !enabled {
				status, schedulable := "disabled", false
				input.Status, input.Schedulable = &status, &schedulable
			}
		}
	}
	encoded, err := common.Marshal(state)
	if err != nil {
		return input, ErrAccountCredentialFileInvalid
	}
	input.ImportData = encoded
	return input, nil
}

func accountCNBOrganization(org string) bool {
	if org == "" || len(org) > 200 || org == "." || org == ".." {
		return false
	}
	for _, value := range org {
		if !(value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9' || strings.ContainsRune("._-", value)) {
			return false
		}
	}
	return true
}

// AccountCodeBuddyProfile derives only a fixed product hint. It does not treat
// an unverified JWT claim as authentication or accept a credential-owned URL.
func AccountCodeBuddyProfile(auth map[string]common.RawMessage) (string, error) {
	token := accountCredentialText(auth, "accessToken", "access_token", "token")
	if token == "" {
		return "", ErrAccountCredentialFileInvalid
	}
	for _, key := range []string{"accessToken", "access_token", "token", "refreshToken", "refresh_token"} {
		if raw := auth[key]; len(raw) > 0 && string(bytes.TrimSpace(raw)) != "null" && common.GetJsonType(raw) != "string" {
			return "", ErrAccountCredentialFileInvalid
		}
	}
	domain := accountCredentialText(auth, "domain", "issuer")
	issuer := ""
	if parts := strings.Split(token, "."); len(parts) == 3 {
		if len(parts[1]) > 16000 {
			return "", ErrAccountCredentialFileInvalid
		}
		if decoded, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			var claims map[string]common.RawMessage
			if common.Unmarshal(decoded, &claims) == nil {
				issuer = accountCredentialText(claims, "iss")
			}
			clear(decoded)
		}
	}
	profile := ""
	region := ""
	found := false
	for index, hint := range []string{domain, issuer} {
		if hint == "" {
			continue
		}
		if !strings.Contains(hint, "://") {
			hint = "https://" + hint
		}
		parsed, err := url.Parse(hint)
		if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Contains(hint, "\\") || index == 0 && parsed.Path != "" && parsed.Path != "/" {
			return "", ErrAccountCredentialFileInvalid
		}
		var current string
		switch parsed.Host {
		case "www.codebuddy.cn", "copilot.tencent.com":
			current = "cn-cli"
		case "www.workbuddy.cn":
			current = "cn-work"
		case "www.codebuddy.ai":
			current = "intl-cli"
		case "www.workbuddy.ai":
			current = "intl-work"
		default:
			return "", ErrAccountCredentialFileInvalid
		}
		currentRegion, _, _ := strings.Cut(current, "-")
		if region != "" && region != currentRegion {
			return "", ErrAccountCredentialFileInvalid
		}
		region, found = currentRegion, true
		if parsed.Host == "copilot.tencent.com" {
			continue
		}
		if profile != "" && profile != current {
			return "", ErrAccountCredentialFileInvalid
		}
		profile = current
	}
	if !found {
		return "", ErrAccountCredentialFileInvalid
	}
	if profile == "" {
		profile = "cn-cli"
	}
	return profile, nil
}

func ExportAccountCredentialFiles(ctx context.Context, source string, ids []int) ([]AccountCredentialFile, error) {
	if !accountCredentialSourceSupported(source) {
		return nil, ErrAccountCredentialSourceUnsupported
	}
	if len(ids) == 0 || len(ids) > 1000 {
		return nil, model.ErrAccountInvalid
	}
	files := make([]AccountCredentialFile, 0, len(ids))
	records := make([]common.RawMessage, 0, len(ids))
	for _, id := range slices.Compact(slices.Sorted(slices.Values(ids))) {
		if id <= 0 {
			return nil, model.ErrAccountInvalid
		}
		row, err := model.GetAccount(ctx, id)
		if err != nil {
			return nil, err
		}
		escrow, err := row.OpenImportData()
		if err != nil {
			return nil, err
		}
		var state AccountImportState
		err = common.Unmarshal(escrow, &state)
		clear(escrow)
		if err != nil || state.Source != source {
			return nil, ErrAccountCredentialFileInvalid
		}
		credentials, err := row.OpenCredentials()
		if err != nil {
			return nil, err
		}
		var raw []byte
		if source == "native-account-json" {
			input := map[string]any{
				"name": row.Name, "notes": row.Notes, "platform": row.Platform, "type": row.Type, "credentials": credentials,
				"concurrency": row.Concurrency, "priority": row.Priority, "rate_multiplier": row.RateMultiplier,
				"status": row.Status, "schedulable": row.Schedulable, "expires_at": row.ExpiresAt,
				"auto_pause_on_expired": row.AutoPauseOnExpired, "extra_json": row.Extra,
			}
			if row.ProxyId != nil {
				input["proxy_id"] = *row.ProxyId
			}
			raw, err = common.Marshal(input)
		} else {
			if source == "cliproxy-auth-files" && state.SourceType != nil {
				credentials["type"] = state.SourceType
			}
			raw, err = common.Marshal(credentials)
		}
		if err != nil || len(raw) == 0 || len(raw) > 1<<20 {
			return nil, ErrAccountCredentialFileInvalid
		}
		if source == "zcode2api" || source == "cnb2api-panel" {
			records = append(records, raw)
			continue
		}
		filename := "account-" + strconv.Itoa(id) + ".json"
		if source == "codearts2api" {
			filename = "codearts-" + strconv.Itoa(id) + ".json"
		}
		if source == "codebuddy2api" {
			filename = "account-" + strconv.Itoa(id) + ".info"
		}
		files = append(files, AccountCredentialFile{Name: filename, Data: raw})
	}
	if len(records) > 0 {
		raw, err := common.Marshal(records)
		if err != nil || len(raw) > 1<<20 {
			return nil, ErrAccountCredentialFileInvalid
		}
		return []AccountCredentialFile{{Name: "accounts.json", Data: raw}}, nil
	}
	return files, nil
}
