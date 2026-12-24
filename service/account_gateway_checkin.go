package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Gateway check-in (azurekiln-gateway-checkin) export import. The document
// format follows its server/index.js transferEntry / parseTransfer and
// GET /api/export: {"format":"gateway-checkin-accounts","version":2,
// "exportedAt":"...","accounts":[{provider, site, id, name, email, auth_mode,
// username, user_id, password, token, refresh_token, totp}]}.
const (
	AccountGatewayCheckinFormat  = "gateway-checkin-accounts"
	AccountGatewayCheckinVersion = 2
	accountGatewayCheckinLimit   = 2 << 20
	accountGatewayChatflowsSite  = "https://ai.chatflowsai.com"
	// A check-in account carries every credential field in one encrypted
	// object; the plaintext keeps a margin under the 24000-byte envelope.
	accountCheckinCredentialLimit = 16384
)

// Credential field names of gateway check-in accounts (platform sub2api for
// gateway provider chatflows and platform newapi for provider newapi). They are
// shared with the check-in login renewal service and the account console:
// site_url, username, email, user_id, password, access_token, refresh_token,
// totp, auth_mode ("password" or "token").
const (
	AccountCredentialSiteURL      = "site_url"
	AccountCredentialUsername     = "username"
	AccountCredentialEmail        = "email"
	AccountCredentialUserID       = "user_id"
	AccountCredentialPassword     = "password"
	AccountCredentialAccessToken  = "access_token"
	AccountCredentialRefreshToken = "refresh_token"
	AccountCredentialTOTP         = "totp"
	AccountCredentialAuthMode     = "auth_mode"
)

// AccountGatewayCheckinEntry is one account of a validated gateway-checkin
// export document.
type AccountGatewayCheckinEntry struct {
	Index        int    `json:"-"`
	Provider     string `json:"provider"`
	SiteURL      string `json:"site_url"`
	TransferID   string `json:"id"`
	UserID       string `json:"user_id"`
	Name         string `json:"name"`
	Email        string `json:"email"`
	Username     string `json:"username"`
	AuthMode     string `json:"auth_mode"`
	Password     string `json:"-"`
	AccessToken  string `json:"-"`
	RefreshToken string `json:"-"`
	TOTP         string `json:"-"`
}

// AccountGatewayCheckinDocument is a whole validated export file. Nothing is
// written before the complete document has been validated.
type AccountGatewayCheckinDocument struct {
	ExportedAt string                       `json:"exportedAt"`
	Accounts   []AccountGatewayCheckinEntry `json:"-"`
}

var ErrAccountGatewayCheckinInvalid = errors.New("Invalid gateway-checkin export file")

// AccountGatewayCheckinInvalidError is a whole-file validation failure of a
// gateway check-in export. Its message names the entry and field only and never
// carries an exported value; it matches ErrAccountGatewayCheckinInvalid.
type AccountGatewayCheckinInvalidError struct {
	Reason string
}

func (invalid *AccountGatewayCheckinInvalidError) Error() string {
	return ErrAccountGatewayCheckinInvalid.Error() + ": " + invalid.Reason
}

func (invalid *AccountGatewayCheckinInvalidError) Unwrap() error {
	return ErrAccountGatewayCheckinInvalid
}

func accountGatewayCheckinInvalid(reason string, args ...any) error {
	return &AccountGatewayCheckinInvalidError{Reason: fmt.Sprintf(reason, args...)}
}

// ParseAccountGatewayCheckinExport validates the complete gateway-checkin
// export before any account is written.
func ParseAccountGatewayCheckinExport(data []byte) (*AccountGatewayCheckinDocument, error) {
	if len(data) == 0 || len(data) > accountGatewayCheckinLimit {
		return nil, ErrAccountGatewayCheckinInvalid
	}
	var document struct {
		Format     string              `json:"format"`
		Version    int                 `json:"version"`
		ExportedAt string              `json:"exportedAt"`
		Accounts   []common.RawMessage `json:"accounts"`
	}
	if common.DecodeJsonBody(bytes.NewReader(data), &document) != nil ||
		document.Format != AccountGatewayCheckinFormat || document.Version != AccountGatewayCheckinVersion ||
		document.Accounts == nil || len(document.Accounts) > 1000 ||
		len(document.ExportedAt) > 64 || strings.ContainsAny(document.ExportedAt, "\r\n\x00") {
		return nil, ErrAccountGatewayCheckinInvalid
	}
	result := &AccountGatewayCheckinDocument{ExportedAt: document.ExportedAt, Accounts: make([]AccountGatewayCheckinEntry, 0, len(document.Accounts))}
	seen := map[string]int{}
	for index, encoded := range document.Accounts {
		raw := map[string]common.RawMessage{}
		if common.GetJsonType(encoded) != "object" || common.Unmarshal(encoded, &raw) != nil {
			raw = nil
		}
		entry, err := parseAccountGatewayCheckinEntry(raw, index)
		if err != nil {
			return nil, err
		}
		identity := entry.Provider + "\x00" + entry.SiteURL + "\x00" + entry.UserID + "\x00" + entry.TransferID
		if entry.UserID != "" {
			identity = entry.Provider + "\x00" + entry.SiteURL + "\x00" + entry.UserID
		}
		// The same site and account twice in one file is ambiguous; the last
		// occurrence is not silently chosen.
		if previous, ok := seen[identity]; ok {
			return nil, accountGatewayCheckinInvalid("accounts %d and %d repeat the same site and account", previous+1, index+1)
		}
		seen[identity] = index
		entry.Index = index
		result.Accounts = append(result.Accounts, entry)
	}
	return result, nil
}

// parseAccountGatewayCheckinEntry mirrors transferEntry of the gateway. Errors
// name only the field or the entry, never a value.
func parseAccountGatewayCheckinEntry(raw map[string]common.RawMessage, index int) (AccountGatewayCheckinEntry, error) {
	entry := AccountGatewayCheckinEntry{Index: index}
	invalid := func(reason string) (AccountGatewayCheckinEntry, error) {
		return AccountGatewayCheckinEntry{}, accountGatewayCheckinInvalid("account %d: %s", index+1, reason)
	}
	if raw == nil {
		return invalid("entry is not an object")
	}
	if raw["telegramAuth"] != nil || raw["telegram_auth"] != nil {
		return invalid("Telegram authorization results are not accepted")
	}
	provider, err := accountGatewayString(raw, "provider")
	if err != nil || (provider != "chatflows" && provider != "newapi") {
		return invalid("provider must be chatflows or newapi")
	}
	entry.Provider = provider
	site, err := accountGatewayOptionalString(raw, "site")
	if err != nil {
		return invalid("site is invalid")
	}
	if strings.TrimSpace(site) == "" {
		if provider != "chatflows" {
			return invalid("site is required for newapi accounts")
		}
		site = accountGatewayChatflowsSite
	} else {
		site, err = NormalizeAccountGatewaySiteURL(site)
		if err != nil {
			return invalid("site is invalid")
		}
	}
	entry.SiteURL = site
	id, err := accountGatewayTransferID(raw["id"])
	if err != nil {
		return invalid("id is invalid")
	}
	entry.TransferID = id
	name, err := accountGatewayOptionalString(raw, "name")
	if err != nil || utf8.RuneCountInString(name) > 100 || !utf8.ValidString(name) || strings.ContainsRune(name, '\x00') {
		return invalid("name is invalid")
	}
	entry.Name = name
	email, err := accountGatewayOptionalString(raw, "email")
	if err != nil || len(email) > 254 || !utf8.ValidString(email) || strings.ContainsRune(email, '\x00') {
		return invalid("email is invalid")
	}
	entry.Email = email
	username, err := accountGatewayOptionalString(raw, "username")
	if err != nil {
		return invalid("username is invalid")
	}
	if username == "" && provider == "chatflows" {
		username = email
	}
	limit := 254
	if provider == "newapi" {
		limit = 8192
	}
	if len(username) > limit || !utf8.ValidString(username) || strings.ContainsRune(username, '\x00') {
		return invalid("username is invalid")
	}
	entry.Username = username
	userID, err := accountGatewayUserID(raw["user_id"])
	if err != nil {
		return invalid("user_id must be numeric")
	}
	if raw["user_id"] == nil && accountGatewayDigits(id) {
		userID = id
	}
	entry.UserID = userID
	password, err := accountGatewayOptionalString(raw, "password")
	if err != nil || password != "" && (len(password) > 8192 || !utf8.ValidString(password) || strings.ContainsRune(password, '\x00')) {
		return invalid("password is invalid")
	}
	entry.Password = password
	for _, field := range []struct {
		key    string
		target *string
		label  string
	}{{"token", &entry.AccessToken, "token"}, {"refresh_token", &entry.RefreshToken, "refresh_token"}} {
		value, err := accountGatewayOptionalString(raw, field.key)
		if err != nil || value != "" && (len(value) > 8192 || strings.ContainsAny(value, " \t\r\n\x00\v\f")) {
			return invalid(field.label + " is invalid")
		}
		*field.target = value
	}
	totp, err := accountGatewayOptionalString(raw, "totp")
	if err != nil {
		return invalid("totp is invalid")
	}
	if totp != "" {
		totp, err = normalizeAccountGatewayTOTP(totp)
		if err != nil {
			return invalid("totp is invalid")
		}
	}
	entry.TOTP = totp
	mode, err := accountGatewayOptionalString(raw, "auth_mode")
	if err != nil {
		return invalid("auth_mode is invalid")
	}
	if mode == "" {
		switch {
		case provider == "newapi" && password == "" && entry.AccessToken != "":
			mode = "token"
		case provider == "newapi":
			mode = "password"
		default:
			mode = "token"
		}
	}
	if mode != "password" && mode != "token" {
		return invalid("auth_mode must be password or token")
	}
	entry.AuthMode = mode
	passwordIdentity := entry.Username
	if provider == "chatflows" {
		passwordIdentity = strings.TrimSpace(passwordIdentity)
	}
	if mode == "password" && (passwordIdentity == "" || entry.Password == "") {
		return invalid("username and password are required for password auth")
	}
	if mode == "token" {
		if provider == "newapi" && (entry.AccessToken == "" || entry.UserID == "") {
			return invalid("access_token and user_id are required for newapi token auth")
		}
		if provider == "chatflows" && entry.AccessToken == "" && entry.RefreshToken == "" {
			return invalid("access_token or refresh_token is required for token auth")
		}
	}
	if provider == "newapi" && entry.AuthMode == "token" && entry.UserID == "" {
		return invalid("user_id is required for newapi accounts")
	}
	return entry, nil
}

func accountGatewayString(raw map[string]common.RawMessage, key string) (string, error) {
	if common.GetJsonType(raw[key]) != "string" {
		return "", ErrAccountGatewayCheckinInvalid
	}
	var value string
	if common.Unmarshal(raw[key], &value) != nil {
		return "", ErrAccountGatewayCheckinInvalid
	}
	return value, nil
}

func accountGatewayOptionalString(raw map[string]common.RawMessage, key string) (string, error) {
	value := raw[key]
	if len(value) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return "", nil
	}
	return accountGatewayString(raw, key)
}

func accountGatewayTransferID(raw common.RawMessage) (string, error) {
	var id string
	switch common.GetJsonType(raw) {
	case "string":
		if common.Unmarshal(raw, &id) != nil {
			return "", ErrAccountGatewayCheckinInvalid
		}
	case "number":
		text := string(bytes.TrimSpace(raw))
		if strings.ContainsAny(text, ".eE+") || len(text) > 20 {
			return "", ErrAccountGatewayCheckinInvalid
		}
		id = text
	default:
		return "", ErrAccountGatewayCheckinInvalid
	}
	if id == "" || id == "0" || len(id) > 64 {
		return "", ErrAccountGatewayCheckinInvalid
	}
	for _, value := range id {
		if !(value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9' || value == '_' || value == '-') {
			return "", ErrAccountGatewayCheckinInvalid
		}
	}
	return id, nil
}

func accountGatewayDigits(value string) bool {
	if value == "" || len(value) > 20 {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func accountGatewayUserID(raw common.RawMessage) (string, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", nil
	}
	var text string
	switch common.GetJsonType(raw) {
	case "string":
		if common.Unmarshal(raw, &text) != nil {
			return "", ErrAccountGatewayCheckinInvalid
		}
	case "number":
		text = string(bytes.TrimSpace(raw))
	default:
		return "", ErrAccountGatewayCheckinInvalid
	}
	if text != "" && !accountGatewayDigits(text) {
		return "", ErrAccountGatewayCheckinInvalid
	}
	return text, nil
}

// normalizeAccountGatewayTOTP accepts a Base32 secret or an otpauth:// URI and
// returns the normalized upper-case secret, as the gateway does.
func normalizeAccountGatewayTOTP(input string) (string, error) {
	value := strings.TrimSpace(input)
	if len(value) >= 11 && strings.EqualFold(value[:10], "otpauth://") {
		parsed, err := url.Parse(value)
		if err != nil {
			return "", ErrAccountGatewayCheckinInvalid
		}
		value = parsed.Query().Get("secret")
	}
	value = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '-' {
			return -1
		}
		return r
	}, value)
	value = strings.TrimRight(value, "=")
	value = strings.ToUpper(value)
	if len(value) < 16 || len(value) > 512 {
		return "", ErrAccountGatewayCheckinInvalid
	}
	for _, char := range value {
		if !(char >= 'A' && char <= 'Z' || char >= '2' && char <= '7') {
			return "", ErrAccountGatewayCheckinInvalid
		}
	}
	return value, nil
}

// NormalizeAccountGatewaySiteURL normalizes a site root the way the gateway
// does: scheme + host[:port] + optional path, no trailing slash or /api suffix.
// Check-in sites must be HTTPS; loopback HTTP is only allowed for a site the
// gateway itself accepts, so account check-in keeps the HTTPS rule.
func NormalizeAccountGatewaySiteURL(input string) (string, error) {
	raw := strings.TrimSpace(input)
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "\r\n\x00") || strings.Contains(raw, "\\") {
		return "", ErrAccountGatewayCheckinInvalid
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return "", accountGatewayCheckinInvalid("site must be an https URL")
	}
	parsed.Scheme = "https"
	parsed.Host = strings.ToLower(parsed.Host)
	canonical := model.ChannelCheckinSiteRoot(parsed.String())
	if canonical == "" {
		return "", accountGatewayCheckinInvalid("site must be an https URL")
	}
	return canonical, nil
}

// AccountGatewayCheckinPlatform maps a gateway provider to the account
// platform used by channel check-in.
func AccountGatewayCheckinPlatform(provider string) (string, bool) {
	switch provider {
	case "chatflows":
		return "sub2api", true
	case "newapi":
		return "newapi", true
	}
	return "", false
}

// AccountGatewayCheckinImportError is one account or binding failure of a
// gateway-checkin import. Message names the reason and never a credential.
type AccountGatewayCheckinImportError struct {
	Index   int    `json:"index,omitempty"`
	Account string `json:"account,omitempty"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// AccountGatewayCheckinImportResult counts created and updated accounts and
// the channel bindings applied after the accounts were written.
type AccountGatewayCheckinImportResult struct {
	Created   int                                `json:"created"`
	Updated   int                                `json:"updated"`
	Failed    int                                `json:"failed"`
	Errors    []AccountGatewayCheckinImportError `json:"errors,omitempty"`
	Bound     int                                `json:"bound"`
	Ambiguous int                                `json:"ambiguous,omitempty"`
}

// accountCheckinDisplayName is the visible account name of a check-in account:
// its email, else its username, else the site root.
func accountCheckinDisplayName(entry *AccountGatewayCheckinEntry) string {
	name := strings.TrimSpace(entry.Email)
	if name == "" {
		name = strings.TrimSpace(entry.Username)
	}
	if name == "" {
		name = entry.SiteURL
	}
	if utf8.RuneCountInString(name) > 100 {
		name = string([]rune(name)[:100])
	}
	return name
}

// accountCheckinEntryCredentials is the credential object of one entry; empty
// fields are left out.
func accountCheckinEntryCredentials(entry *AccountGatewayCheckinEntry) map[string]common.RawMessage {
	credentials := map[string]common.RawMessage{}
	for key, value := range map[string]string{
		AccountCredentialSiteURL: entry.SiteURL, AccountCredentialUsername: entry.Username, AccountCredentialEmail: entry.Email,
		AccountCredentialUserID: entry.UserID, AccountCredentialAuthMode: entry.AuthMode,
		AccountCredentialPassword: entry.Password, AccountCredentialAccessToken: entry.AccessToken,
		AccountCredentialRefreshToken: entry.RefreshToken, AccountCredentialTOTP: entry.TOTP,
	} {
		if value == "" {
			continue
		}
		raw, _ := common.Marshal(value)
		credentials[key] = raw
	}
	return credentials
}

// accountCheckinInput builds the account create input of one entry. The
// credentials carry every credential field of the entry.
func accountCheckinInput(entry *AccountGatewayCheckinEntry, platform, origin string) (model.AccountInput, error) {
	kind := "oauth"
	if entry.AuthMode == "password" {
		kind = "upstream"
	}
	credentials := accountCheckinEntryCredentials(entry)
	extra := map[string]common.RawMessage{}
	for key, value := range map[string]string{"checkin_provider": entry.Provider, "source": origin, "transfer_id": entry.TransferID} {
		raw, _ := common.Marshal(value)
		extra[key] = raw
	}
	name := accountCheckinDisplayName(entry)
	input := model.AccountInput{Name: &name, Platform: &platform, Type: &kind, Credentials: credentials, Extra: extra}
	if err := normalizeAccountCheckinCredentials(platform, input.Credentials, nil, kind); err != nil {
		clearAccountInputSecrets(&input)
		return model.AccountInput{}, err
	}
	return input, nil
}

func accountCheckinPlatform(platform string) bool {
	return platform == "sub2api" || platform == "newapi"
}

// normalizeAccountCheckinCredentials validates and normalizes the encrypted
// credential object of a check-in site account (platform sub2api for gateway
// provider chatflows, platform newapi for provider newapi) for the create and
// update account APIs. It accepts password auth or token auth; the object
// always carries site_url, auth_mode and the normalized credentials. existing
// is the stored credential object on update (nil on create): secrets the
// request omits keep their stored value, and the stored site_url is kept
// unless a new one is supplied.
func normalizeAccountCheckinCredentials(platform string, values map[string]common.RawMessage, existing map[string]common.RawMessage, credentialsType string) error {
	if !accountCheckinPlatform(platform) {
		return model.ErrAccountInvalid
	}
	text := func(key string) (string, error) {
		raw, ok := values[key]
		if !ok || len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return "", nil
		}
		if common.GetJsonType(raw) != "string" {
			return "", model.ErrAccountInvalid
		}
		var value string
		if common.Unmarshal(raw, &value) != nil {
			return "", model.ErrAccountInvalid
		}
		return value, nil
	}
	set := func(key, value string) error {
		encoded, err := common.Marshal(value)
		if err != nil {
			return model.ErrAccountInvalid
		}
		values[key] = encoded
		return nil
	}
	previous := func(key string) string {
		if existing == nil {
			return ""
		}
		var value string
		if common.Unmarshal(existing[key], &value) == nil {
			return value
		}
		return ""
	}
	siteURL, err := text(AccountCredentialSiteURL)
	if err != nil {
		return err
	}
	siteURL = strings.TrimSpace(siteURL)
	if siteURL == "" {
		siteURL = previous(AccountCredentialSiteURL)
	}
	if siteURL == "" {
		return model.ErrAccountInvalid
	}
	// The stored site is kept only when the request sends none. A supplied
	// site must always be a valid https root: an http or malformed site is
	// never accepted into the encrypted object.
	if normalizedSite, siteErr := NormalizeAccountGatewaySiteURL(siteURL); siteErr == nil {
		siteURL = normalizedSite
	} else if _, sent := values[AccountCredentialSiteURL]; sent && (len(bytes.TrimSpace(values[AccountCredentialSiteURL])) > 0 && !bytes.Equal(bytes.TrimSpace(values[AccountCredentialSiteURL]), []byte(`""`))) {
		return model.ErrAccountInvalid
	} else {
		siteURL = previous(AccountCredentialSiteURL)
		if siteURL == "" {
			return model.ErrAccountInvalid
		}
	}
	// Secrets are replaced only when the request carries a non-empty value.
	for _, key := range []string{AccountCredentialPassword, AccountCredentialAccessToken, AccountCredentialRefreshToken, AccountCredentialTOTP} {
		value, err := text(key)
		if err != nil {
			return err
		}
		if value == "" {
			continue
		}
		if err := set(key, value); err != nil {
			return err
		}
	}
	for _, key := range []string{AccountCredentialUsername, AccountCredentialEmail, AccountCredentialUserID, AccountCredentialAuthMode} {
		value, err := text(key)
		if err != nil {
			return err
		}
		value = strings.TrimSpace(value)
		if err := set(key, value); err != nil {
			return err
		}
	}
	effective := func(key string) string {
		if _, sent := values[key]; !sent {
			if value := previous(key); value != "" {
				return value
			}
		}
		value, err := text(key)
		if err != nil {
			return ""
		}
		if value == "" {
			value = previous(key)
		}
		return value
	}
	email := effective(AccountCredentialEmail)
	if email != "" && (len(email) > 254 || !utf8.ValidString(email) || strings.ContainsRune(email, '\x00')) {
		return model.ErrAccountInvalid
	}
	username := effective(AccountCredentialUsername)
	if (platform == "newapi" && len(username) > 8192 || platform != "newapi" && len(username) > 254) || !utf8.ValidString(username) || strings.ContainsRune(username, '\x00') {
		return model.ErrAccountInvalid
	}
	userID := effective(AccountCredentialUserID)
	if userID != "" && !accountGatewayDigits(userID) {
		return model.ErrAccountInvalid
	}
	password := effective(AccountCredentialPassword)
	if password != "" && (len(password) > 8192 || !utf8.ValidString(password) || strings.ContainsRune(password, '\x00')) {
		return model.ErrAccountInvalid
	}
	accessToken := effective(AccountCredentialAccessToken)
	if accessToken == "" {
		// Accounts created before site accounts carry the token as api_key, and
		// check-in still signs in with it.
		accessToken = effective("api_key")
	}
	refreshToken := effective(AccountCredentialRefreshToken)
	for _, token := range []string{accessToken, refreshToken} {
		if token != "" && (len(token) > 8192 || strings.ContainsAny(token, " \t\r\n\x00\v\f")) {
			return model.ErrAccountInvalid
		}
	}
	totp := effective(AccountCredentialTOTP)
	if totp != "" {
		normalized, err := normalizeAccountGatewayTOTP(totp)
		if err != nil {
			return model.ErrAccountInvalid
		}
		if err := set(AccountCredentialTOTP, normalized); err != nil {
			return err
		}
	}
	for key, value := range map[string]string{AccountCredentialUsername: username, AccountCredentialEmail: email, AccountCredentialUserID: userID} {
		if _, sent := values[key]; !sent && value != "" {
			if err := set(key, value); err != nil {
				return err
			}
		}
	}
	mode := effective(AccountCredentialAuthMode)
	// The account type selects token-only credential modes: a setup-token or
	// apikey account never stores a login password as its credential mode.
	switch credentialsType {
	case "setup-token", "apikey":
		if mode == "password" {
			return model.ErrAccountInvalid
		}
		mode = "token"
	}
	if mode == "" {
		// Without an explicit mode a complete password pair uses password auth;
		// otherwise the account authenticates with its token.
		identity := username
		if platform == "sub2api" {
			identity = strings.TrimSpace(identity)
			if identity == "" {
				identity = strings.TrimSpace(email)
			}
		}
		if identity != "" && password != "" && credentialsType != "setup-token" {
			mode = "password"
		} else {
			mode = "token"
		}
	}
	switch mode {
	case "password":
		identity := username
		if platform == "sub2api" {
			identity = strings.TrimSpace(identity)
			if identity == "" {
				identity = strings.TrimSpace(email)
			}
		}
		if identity == "" || password == "" {
			return model.ErrAccountInvalid
		}
	case "token":
		if platform == "newapi" {
			if accessToken == "" || userID == "" {
				return model.ErrAccountInvalid
			}
		} else if accessToken == "" && refreshToken == "" {
			return model.ErrAccountInvalid
		}
	default:
		return model.ErrAccountInvalid
	}
	if err := set(AccountCredentialAuthMode, mode); err != nil {
		return err
	}
	if err := set(AccountCredentialSiteURL, siteURL); err != nil {
		return err
	}
	raw, err := common.Marshal(values)
	clear(raw)
	if err != nil || len(raw) > accountCheckinCredentialLimit {
		return model.ErrAccountInvalid
	}
	return nil
}

// siteCheckinAccount is one live check-in account of the import index. It holds
// identity metadata only, never a password, token or TOTP secret.
type siteCheckinAccount struct {
	ID       int
	Platform string
	SiteURL  string
	UserID   string
	Username string
	Email    string
	// Active accounts are the only automatic binding candidates; paused and
	// error accounts are indexed so a re-import updates them.
	Active bool
}

// siteCheckinIndex is the live check-in account index decrypted once per
// import operation, so neither matching nor binding decrypts the whole store
// once per entry.
type siteCheckinIndex struct {
	bySite map[string][]siteCheckinAccount
}

func newSiteCheckinAccount(id int, platform, status string, values map[string]common.RawMessage) siteCheckinAccount {
	text := func(key string) string {
		return strings.TrimSpace(channelCheckinCredentialText(values, key))
	}
	return siteCheckinAccount{
		ID: id, Platform: platform, SiteURL: model.ChannelCheckinSiteRoot(text(AccountCredentialSiteURL)),
		UserID: channelCheckinCredentialIdentity(values[AccountCredentialUserID]), Username: text(AccountCredentialUsername),
		Email: text(AccountCredentialEmail), Active: status == "active",
	}
}

// loadSiteCheckinIndex reads every live (not deleted) account of the two
// check-in platforms once per import, whatever its status.
func loadSiteCheckinIndex(ctx context.Context) (*siteCheckinIndex, error) {
	index := &siteCheckinIndex{bySite: map[string][]siteCheckinAccount{}}
	for _, platform := range []string{"sub2api", "newapi"} {
		for offset := 0; ; offset += 1000 {
			rows, total, err := model.ListAccounts(ctx, model.AccountFilter{Platform: platform}, offset, 1000)
			if err != nil {
				return nil, err
			}
			for i := range rows {
				values, err := rows[i].OpenCredentials()
				if err != nil {
					return nil, err
				}
				index.put(newSiteCheckinAccount(rows[i].Id, platform, rows[i].Status, values))
				clearAccountCredentialValues(values)
			}
			if len(rows) == 0 || offset+len(rows) >= int(total) {
				break
			}
		}
	}
	return index, nil
}

// put adds an account or replaces the indexed identity of the same account.
func (index *siteCheckinIndex) put(account siteCheckinAccount) {
	if account.SiteURL == "" {
		return
	}
	accounts := index.bySite[account.SiteURL]
	for i := range accounts {
		if accounts[i].ID == account.ID {
			accounts[i] = account
			return
		}
	}
	index.bySite[account.SiteURL] = append(accounts, account)
}

// match finds the live account an imported entry updates, including paused and
// error accounts, so a re-import never duplicates an account.
func (index *siteCheckinIndex) match(platform string, entry *AccountGatewayCheckinEntry) int {
	for _, account := range index.bySite[entry.SiteURL] {
		if account.Platform == platform && account.sameIdentity(entry) {
			return account.ID
		}
	}
	return 0
}

// sameIdentity compares the user IDs when both sides have one. An account
// created from the console with a username and password has no user ID; then
// the username, and without a username match the email, decides.
func (account siteCheckinAccount) sameIdentity(entry *AccountGatewayCheckinEntry) bool {
	if entry.UserID != "" && account.UserID != "" {
		return account.UserID == entry.UserID
	}
	username, email := strings.TrimSpace(entry.Username), strings.TrimSpace(entry.Email)
	if username != "" && account.Username != "" {
		return account.Username == username
	}
	return email != "" && strings.EqualFold(account.Email, email)
}

// ImportAccountGatewayCheckin writes a validated gateway-checkin export into
// the encrypted account store. The whole document is validated before the
// first write. An update merges the entry over the stored credential object:
// the fields the entry carries replace the stored value, empty or omitted
// fields keep the stored value. Per-account failures are reported with a
// reason; the other accounts of the document are still imported.
func ImportAccountGatewayCheckin(ctx context.Context, data []byte) (AccountGatewayCheckinImportResult, error) {
	result := AccountGatewayCheckinImportResult{Errors: []AccountGatewayCheckinImportError{}}
	document, err := ParseAccountGatewayCheckinExport(data)
	if err != nil {
		return result, err
	}
	if _, err := common.SealSecret(nil, "accounts/import-check"); err != nil {
		return result, err
	}
	index, err := loadSiteCheckinIndex(ctx)
	if err != nil {
		if errors.Is(err, common.ErrSecretBoxInvalid) || errors.Is(err, common.ErrSecretBoxUnconfigured) {
			return result, err
		}
		return result, model.ErrAccountStorage
	}
	entries := make([]AccountGatewayCheckinEntry, 0, len(document.Accounts))
	for i := range document.Accounts {
		entry := document.Accounts[i]
		if err := ctx.Err(); err != nil {
			return result, err
		}
		platform, ok := AccountGatewayCheckinPlatform(entry.Provider)
		if !ok {
			result.Failed++
			result.Errors = append(result.Errors, AccountGatewayCheckinImportError{Index: entry.Index, Kind: "account", Message: "Unsupported account provider"})
			continue
		}
		name := accountCheckinDisplayName(&entry)
		if id := index.match(platform, &entry); id > 0 {
			updated, err := updateGatewayCheckinAccount(ctx, id, &entry, platform)
			if err != nil {
				result.Failed++
				result.Errors = append(result.Errors, AccountGatewayCheckinImportError{Index: entry.Index, Account: name, Kind: "account", Message: accountCheckinImportFailure(err)})
				continue
			}
			result.Updated++
			index.put(updated)
			entries = append(entries, entry)
			continue
		}
		input, err := accountCheckinInput(&entry, platform, AccountGatewayCheckinFormat)
		if err != nil {
			result.Failed++
			result.Errors = append(result.Errors, AccountGatewayCheckinImportError{Index: entry.Index, Account: name, Kind: "account", Message: accountCheckinImportFailure(err)})
			continue
		}
		created, err := model.CreateAccount(ctx, input)
		if err != nil {
			clearAccountInputSecrets(&input)
			result.Failed++
			result.Errors = append(result.Errors, AccountGatewayCheckinImportError{Index: entry.Index, Account: name, Kind: "account", Message: accountCheckinImportFailure(err)})
			continue
		}
		result.Created++
		index.put(newSiteCheckinAccount(created.Id, platform, created.Status, input.Credentials))
		clearAccountInputSecrets(&input)
		entries = append(entries, entry)
	}
	binding, err := BindGatewayCheckinChannels(ctx, entries, index)
	if err != nil {
		return result, err
	}
	result.Bound, result.Ambiguous = binding.Bound, binding.Ambiguous
	result.Errors = append(result.Errors, binding.Errors...)
	return result, nil
}

// updateGatewayCheckinAccount merges one imported entry over an existing
// account: the import fields replace the stored values, empty import fields
// keep them, and the merged object is validated like a management update. The
// account keeps its name and status. It returns the refreshed index entry.
func updateGatewayCheckinAccount(ctx context.Context, accountID int, entry *AccountGatewayCheckinEntry, platform string) (siteCheckinAccount, error) {
	existing, err := model.GetAccount(ctx, accountID)
	if err != nil {
		return siteCheckinAccount{}, err
	}
	stored, err := existing.OpenCredentials()
	if err != nil {
		return siteCheckinAccount{}, err
	}
	defer clearAccountCredentialValues(stored)
	merged := mergeAccountCheckinCredentials(stored, accountCheckinEntryCredentials(entry))
	defer clearAccountCredentialValues(merged)
	kind := reconcileCheckinAccountType(existing.Type, entry.AuthMode)
	if err := normalizeAccountCheckinCredentials(platform, merged, stored, kind); err != nil {
		return siteCheckinAccount{}, err
	}
	updated, err := model.UpdateAccount(ctx, accountID, model.AccountInput{Type: &kind, Credentials: merged})
	if err != nil {
		return siteCheckinAccount{}, err
	}
	return newSiteCheckinAccount(accountID, platform, updated.Status, merged), nil
}

// reconcileCheckinAccountType keeps the account type consistent with the
// credential mode: a password account is an upstream account and an upstream
// account moved to token mode becomes oauth. Other token types are kept.
func reconcileCheckinAccountType(storedType, mode string) string {
	if mode == "password" {
		return "upstream"
	}
	if storedType == "upstream" {
		return "oauth"
	}
	return storedType
}

// mergeAccountCheckinCredentials overlays an imported credential object on the
// stored one: the fields the import carries replace the stored value, empty or
// omitted fields keep the stored value. Only an explicit ClearCredentials of
// the management API removes a stored secret.
func mergeAccountCheckinCredentials(stored, incoming map[string]common.RawMessage) map[string]common.RawMessage {
	merged := make(map[string]common.RawMessage, len(stored)+len(incoming))
	for key, value := range stored {
		merged[key] = value
	}
	for key, value := range incoming {
		if len(bytes.TrimSpace(value)) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte(`""`)) {
			continue
		}
		merged[key] = value
	}
	return merged
}

func clearAccountInputSecrets(input *model.AccountInput) {
	for key, value := range input.Credentials {
		clear(value)
		input.Credentials[key] = nil
	}
}

func accountCheckinImportFailure(err error) string {
	switch {
	case errors.Is(err, model.ErrAccountInvalid):
		return "Invalid account data"
	case errors.Is(err, common.ErrSecretBoxUnconfigured):
		return "Set CRYPTO_SECRET or SESSION_SECRET before storing account credentials"
	case errors.Is(err, common.ErrSecretBoxInvalid):
		return "Stored secret could not be opened"
	default:
		return "Account storage is unavailable"
	}
}

// GatewayCheckinBindingResult reports the automatic channel binding after a
// gateway-checkin import.
type GatewayCheckinBindingResult struct {
	Bound     int
	Ambiguous int
	Errors    []AccountGatewayCheckinImportError
}

// BindGatewayCheckinChannels matches channels to imported check-in accounts by
// site URL. A channel whose site_type is not yet set is set to the account
// platform when exactly one platform has accounts on that site. A channel
// with no valid binding is bound automatically only when the site holds
// exactly one active account of the channel's site type; several accounts
// leave the choice to the user. The binding and its audit commit together.
// index carries the live check-in accounts decrypted once by the import.
func BindGatewayCheckinChannels(ctx context.Context, entries []AccountGatewayCheckinEntry, index *siteCheckinIndex) (GatewayCheckinBindingResult, error) {
	result := GatewayCheckinBindingResult{}
	importedSites := make(map[string]bool, len(entries))
	for i := range entries {
		importedSites[entries[i].SiteURL] = true
	}
	bySite := make(map[string][]siteCheckinAccount, len(importedSites))
	for site := range importedSites {
		for _, account := range index.bySite[site] {
			if account.Active {
				bySite[site] = append(bySite[site], account)
			}
		}
	}
	if len(bySite) == 0 {
		return result, nil
	}
	var ids []int
	if err := model.DB.WithContext(ctx).Model(&model.Channel{}).Pluck("id", &ids).Error; err != nil {
		return result, model.ErrAccountStorage
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		outcome, err := bindGatewayCheckinChannel(ctx, id, bySite)
		if err != nil {
			return result, err
		}
		switch outcome {
		case "bound":
			result.Bound++
		case "ambiguous":
			result.Ambiguous++
		}
	}
	return result, nil
}

// bindGatewayCheckinChannel evaluates one channel: it persists a missing
// site_type when the site's accounts all belong to one platform, and binds the
// channel to a unique active account when it has no valid binding yet. outcome
// is "", "bound" or "ambiguous".
func bindGatewayCheckinChannel(ctx context.Context, channelID int, bySite map[string][]siteCheckinAccount) (string, error) {
	outcome := ""
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var channel model.Channel
		if err := tx.Select("id", "site_type", "base_url", "type").Where("id = ?", channelID).Take(&channel).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		siteURL := model.CanonicalChannelCheckinSiteURL(channel.GetBaseURL())
		matches := bySite[model.ChannelCheckinSiteRoot(siteURL)]
		if len(matches) == 0 {
			return nil
		}
		siteType := channel.SiteTypeValue()
		platform := matches[0].Platform
		for _, match := range matches[1:] {
			if match.Platform != platform {
				// The site serves accounts of both platforms: the user picks
				// the channel's site type instead of guessing.
				platform = ""
				break
			}
		}
		if siteType == "" || siteType == "none" {
			// The channel form stores "none" on every channel whose site type
			// was never picked, so "none" means unset here. A picked site type
			// is never replaced.
			if platform == "" {
				return nil
			}
			if err := model.SetActiveChannelCheckinSiteTypeTx(tx, channelID, platform); err != nil {
				if errors.Is(err, model.ErrChannelCheckinBindingInvalid) {
					return nil
				}
				return err
			}
			siteType = platform
		}
		if siteType != "sub2api" && siteType != "newapi" {
			return nil
		}
		var candidates []int
		for _, match := range matches {
			if match.Platform == siteType {
				candidates = append(candidates, match.ID)
			}
		}
		if len(candidates) == 0 {
			return nil
		}
		ok, err := model.ConfirmChannelCheckinRowTx(tx, channelID, siteType, siteURL)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		var existing model.ChannelCheckinState
		err = tx.Where("channel_id = ?", channelID).Take(&existing).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if existing.ChannelID != 0 && existing.BindingID != "" && existing.IsCanonicalChannelCheckinSite() && existing.SiteURL == siteURL &&
			slices.Contains(candidates, existing.AccountID) {
			return nil
		}
		if len(candidates) != 1 {
			outcome = "ambiguous"
			return nil
		}
		now := time.Now()
		// An existing binding keeps its own schedule (time zone, daily time,
		// jitter); only a first binding gets the default daily slot in UTC.
		schedule := model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00"}
		if existing.ChannelID != 0 {
			schedule.TimeZone, schedule.DailyTime, schedule.JitterSeconds = existing.TimeZone, existing.DailyTime, existing.JitterSeconds
			if schedule.TimeZone == "" {
				schedule.TimeZone = "UTC"
			}
			if schedule.DailyTime == "" {
				schedule.DailyTime = "08:00"
			}
		}
		day, runAt, calcErr := NextChannelCheckinRun(schedule, now, rand.Float64)
		if calcErr != nil {
			return calcErr
		}
		schedule.ScheduledDay, schedule.NextRunAt, schedule.PlanVersion = day, runAt, 1
		_, created, bindErr := model.SaveChannelCheckinBinding(tx, channelID, candidates[0], siteType, siteURL, now.Unix(),
			model.CheckinScheduleInput{TimeZone: schedule.TimeZone, DailyTime: schedule.DailyTime, JitterSeconds: schedule.JitterSeconds},
			func(next *model.ChannelCheckinState) error {
				next.ScheduledDay, next.NextRunAt, next.PlanVersion = schedule.ScheduledDay, schedule.NextRunAt, 1
				return nil
			}, model.CheckinAuditMeta{AuthMethod: "session"})
		if bindErr != nil {
			if errors.Is(bindErr, model.ErrChannelCheckinBindingInvalid) {
				return nil
			}
			return bindErr
		}
		if created {
			outcome = "bound"
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		return "", model.ErrAccountStorage
	}
	return outcome, nil
}

// PreflightAccountCheckinCredentials validates and normalizes the credential
// object of an account create/update request for a check-in site platform
// (sub2api or newapi). Other platforms are left untouched. On update the
// stored credential object is merged in so secrets the request omits keep
// their stored values; the merged object replaces input.Credentials.
func PreflightAccountCheckinCredentials(ctx context.Context, input *model.AccountInput, accountID int) error {
	if input == nil {
		return nil
	}
	platform := ""
	if input.Platform != nil {
		platform = *input.Platform
	}
	kind, existing := "oauth", map[string]common.RawMessage(nil)
	var stored *model.Account
	if accountID > 0 {
		row, err := model.GetAccount(ctx, accountID)
		if err != nil {
			return err
		}
		stored = row
		if platform == "" {
			platform = row.Platform
		}
		// An edit that leaves the credentials alone is not judged by them, so an
		// account saved before these rules keeps its name, status and notes editable.
		if row.Platform == platform && (input.Type == nil || *input.Type == row.Type) &&
			len(input.Credentials) == 0 && len(input.ClearCredentials) == 0 {
			return nil
		}
		if row.Platform == platform {
			kind = row.Type
			if accountCheckinPlatform(platform) {
				existing, err = row.OpenCredentials()
				if err != nil {
					return err
				}
				defer clearAccountCredentialValues(existing)
			}
		}
	}
	if !accountCheckinPlatform(platform) {
		return nil
	}
	if stored != nil && stored.Platform != platform && accountCheckinPlatform(stored.Platform) {
		// Switching between the two check-in platforms is not an in-place
		// credential change: the stored object belongs to another site type.
		return model.ErrAccountInvalid
	}
	if input.Credentials == nil && len(input.ClearCredentials) == 0 && stored == nil {
		return model.ErrAccountInvalid
	}
	if input.Type != nil {
		kind = *input.Type
	}
	values := input.Credentials
	if values == nil {
		values = map[string]common.RawMessage{}
	}
	// The clear list removes the requested keys before validation, but the
	// stored object behind them stays the source of every omitted field. The
	// cleared keys are excluded from the previous-value fallback so a cleared
	// secret cannot still satisfy the password requirement, and the merged
	// object given to the write carries those cleared values so the caller
	// writes exactly what was validated.
	cleared := make(map[string]bool, len(input.ClearCredentials))
	for _, key := range input.ClearCredentials {
		cleared[key] = true
	}
	useExisting := make(map[string]common.RawMessage, len(existing))
	for key, value := range existing {
		if cleared[key] {
			continue
		}
		useExisting[key] = value
	}
	if err := normalizeAccountCheckinCredentials(platform, values, useExisting, kind); err != nil {
		return err
	}
	// Restore the omitted stored fields into the merged object so the write
	// keeps them; ClearCredentials still removes the keys the user cleared.
	for key, value := range useExisting {
		if _, carried := values[key]; carried {
			continue
		}
		copied := bytes.Clone(value)
		values[key] = copied
	}
	for key := range cleared {
		delete(values, key)
	}
	input.Credentials = values
	return nil
}
