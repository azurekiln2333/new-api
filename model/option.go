package model

import (
	"context"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Option struct {
	Key   string `json:"key" gorm:"primaryKey"`
	Value string `json:"value"`
}

// IsAuditRetentionOptionKey recognizes the protected option key independently
// of backend collation. MySQL-equivalent spellings receive a second check at the
// storage boundary, where the actual options.key collation is authoritative.
func IsAuditRetentionOptionKey(key string) bool {
	return strings.EqualFold(key, operation_setting.AuditRetentionDaysOptionKey)
}

// IsOpsBackupRetentionOptionKey reports whether key is the proof-protected
// ops backup archive retention setting. It is reserved for its dedicated
// proof-checked writer and never accepted by generic settings APIs, including
// spellings that the database collation would treat as equal.
func IsOpsBackupRetentionOptionKey(key string) bool {
	return strings.EqualFold(key, operation_setting.OpsBackupRetentionDaysOptionKey)
}

// IsFingerprintBankSelectionOptionKey reports whether key is the reference bank
// selection. It is reserved for the dedicated bank update and reset endpoints,
// which validate the value, bump both sync topics and write the bank audit
// event; the generic settings APIs would skip all three.
func IsFingerprintBankSelectionOptionKey(key string) bool {
	return strings.EqualFold(strings.TrimSpace(key), FingerprintBankActiveOptionKey)
}

// ValidateOrdinaryOptionKey prevents generic settings APIs from bypassing
// options that require a dedicated authorization flow.
func ValidateOrdinaryOptionKey(key string) error {
	if IsAuditRetentionOptionKey(key) || IsOpsBackupRetentionOptionKey(key) || IsFingerprintBankSelectionOptionKey(key) {
		return common.NewMessage("This setting must be saved through its dedicated settings API")
	}
	return nil
}

// announcementPublicationMutex orders announcement readback and publication
// with full reloads. Other option writers retain their existing publication
// semantics. A delayed announcement publisher reads the latest committed value
// instead of replaying its older request payload.
// Lock order: request-policy, passkey-domain, announcement-publication, OptionMap.
var announcementPublicationMutex sync.Mutex

// Capacity is destructive, unlike ordinary display preferences. Its publishers
// reread the committed value under this lock instead of replaying request data.
// Lock order: request-policy, passkey-domain, announcement, capacity, OptionMap.
var requestContentCapacityPublicationMutex sync.Mutex

// Total log capacity is destructive too, so it shares the same post-commit
// readback discipline as the request-content capacity.
var totalLogCapacityPublicationMutex sync.Mutex

func AllOption() ([]*Option, error) {
	if DB == nil {
		return nil, ErrProxyStorage
	}
	var options []*Option
	if DB.Session(&gorm.Session{Logger: logger.Discard}).Not(map[string]any{"key": proxyMihomoOptionKeys}).Find(&options).Error != nil {
		return nil, ErrProxyStorage
	}
	keys := make([]string, 0, len(options))
	for _, option := range options {
		keys = append(keys, option.Key)
	}
	private, err := proxyMihomoOptionKeysFor(DB, keys)
	if err != nil {
		return nil, err
	}
	public := options[:0]
	for _, option := range options {
		if _, excluded := private[option.Key]; !excluded {
			public = append(public, option)
		}
	}
	return public, nil
}

func InitOptionMap() {
	// Run only at startup, before hydration. Ordinary sync and later explicit
	// administrator edits must not repeat this legacy-default upgrade.
	if err := migrateRequestPolicyRetryDefaults(DB); err != nil {
		common.SysError(common.LogText("failed to migrate request policy retry defaults: %s", err.Error()))
	}
	common.OptionMapRWMutex.Lock()
	common.OptionMap = make(map[string]string)

	// 添加原有的系统配置
	common.OptionMap["FileUploadPermission"] = strconv.Itoa(common.FileUploadPermission)
	common.OptionMap["FileDownloadPermission"] = strconv.Itoa(common.FileDownloadPermission)
	common.OptionMap["ImageUploadPermission"] = strconv.Itoa(common.ImageUploadPermission)
	common.OptionMap["ImageDownloadPermission"] = strconv.Itoa(common.ImageDownloadPermission)
	common.OptionMap["PasswordLoginEnabled"] = strconv.FormatBool(common.PasswordLoginEnabled)
	common.OptionMap["PasswordRegisterEnabled"] = strconv.FormatBool(common.PasswordRegisterEnabled)
	common.OptionMap["EmailVerificationEnabled"] = strconv.FormatBool(common.EmailVerificationEnabled)
	common.OptionMap["GitHubOAuthEnabled"] = strconv.FormatBool(common.GitHubOAuthEnabled)
	common.OptionMap["LinuxDOOAuthEnabled"] = strconv.FormatBool(common.LinuxDOOAuthEnabled)
	common.OptionMap["TelegramOAuthEnabled"] = strconv.FormatBool(common.TelegramOAuthEnabled)
	common.OptionMap["WeChatAuthEnabled"] = strconv.FormatBool(common.WeChatAuthEnabled)
	common.OptionMap["TurnstileCheckEnabled"] = strconv.FormatBool(common.TurnstileCheckEnabled)
	common.OptionMap["RegisterEnabled"] = strconv.FormatBool(common.RegisterEnabled)
	common.OptionMap["InviteRegisterEnabled"] = strconv.FormatBool(common.InviteRegisterEnabled)
	common.OptionMap["RegisterAffiliateLinkEnabled"] = strconv.FormatBool(common.RegisterAffiliateLinkEnabled)
	common.OptionMap["AffiliateCardEnabled"] = strconv.FormatBool(common.AffiliateCardEnabled)
	common.OptionMap["LoginVerificationRequiredEnabled"] = strconv.FormatBool(common.LoginVerificationRequiredEnabled)
	common.OptionMap["AutomaticDisableChannelEnabled"] = strconv.FormatBool(common.AutomaticDisableChannelEnabled)
	common.OptionMap["AutomaticEnableChannelEnabled"] = strconv.FormatBool(common.AutomaticEnableChannelEnabled)
	common.OptionMap["LogConsumeEnabled"] = strconv.FormatBool(common.LogConsumeEnabled)
	common.OptionMap["DisplayInCurrencyEnabled"] = strconv.FormatBool(common.DisplayInCurrencyEnabled)
	common.OptionMap["DisplayTokenStatEnabled"] = strconv.FormatBool(common.DisplayTokenStatEnabled)
	common.OptionMap["DrawingEnabled"] = strconv.FormatBool(common.DrawingEnabled)
	common.OptionMap["TaskEnabled"] = strconv.FormatBool(common.TaskEnabled)
	common.OptionMap["TaskPluginEnabled"] = strconv.FormatBool(constant.TaskPluginEnabled)
	jsplugin.DefaultRegistry.SetEnabled(constant.TaskPluginEnabled)
	common.OptionMap[setting.TaskPluginMarketplaceSourcesKey] = setting.TaskPluginMarketplaceSources2JsonString()
	common.OptionMap[setting.TaskPluginDisabledFactoryKeysKey] = "[]"
	jsplugin.DefaultRegistry.SetDisabledFactoryKeys(nil)
	common.OptionMap["DataExportEnabled"] = strconv.FormatBool(common.DataExportEnabled)
	common.OptionMap["ChannelDisableThreshold"] = strconv.FormatFloat(common.ChannelDisableThreshold, 'f', -1, 64)
	common.OptionMap["EmailDomainRestrictionEnabled"] = strconv.FormatBool(common.EmailDomainRestrictionEnabled)
	common.OptionMap["EmailAliasRestrictionEnabled"] = strconv.FormatBool(common.EmailAliasRestrictionEnabled)
	common.OptionMap["EmailDomainWhitelist"] = strings.Join(common.EmailDomainWhitelist, ",")
	common.OptionMap["SMTPServer"] = ""
	common.OptionMap["EmailProvider"] = "smtp"
	common.OptionMap["ResendApiKey"] = ""
	common.OptionMap["ResendFrom"] = ""
	common.OptionMap["SMTPFrom"] = ""
	common.OptionMap["SMTPPort"] = strconv.Itoa(common.SMTPPort)
	common.OptionMap["SMTPAccount"] = ""
	common.OptionMap["SMTPToken"] = ""
	common.OptionMap["SMTPSSLEnabled"] = strconv.FormatBool(common.SMTPSSLEnabled)
	common.OptionMap["SMTPStartTLSEnabled"] = strconv.FormatBool(common.SMTPStartTLSEnabled)
	common.OptionMap["SMTPInsecureSkipVerify"] = strconv.FormatBool(common.SMTPInsecureSkipVerify)
	common.OptionMap["SMTPForceAuthLogin"] = strconv.FormatBool(common.SMTPForceAuthLogin)
	common.OptionMap["Notice"] = ""
	common.OptionMap["About"] = ""
	common.OptionMap["HomePageContent"] = ""
	common.OptionMap["Footer"] = common.Footer
	common.OptionMap["SystemName"] = common.SystemName
	common.OptionMap["Logo"] = common.Logo
	common.OptionMap["ServerAddress"] = ""
	common.OptionMap["TaskPublicAddress"] = system_setting.TaskPublicAddress
	common.OptionMap["WorkerUrl"] = system_setting.WorkerUrl
	common.OptionMap["WorkerValidKey"] = system_setting.WorkerValidKey
	common.OptionMap["WorkerAllowHttpImageRequestEnabled"] = strconv.FormatBool(system_setting.WorkerAllowHttpImageRequestEnabled)
	common.OptionMap["PayAddress"] = ""
	common.OptionMap["CustomCallbackAddress"] = ""
	common.OptionMap["EpayId"] = ""
	common.OptionMap["EpayKey"] = ""
	common.OptionMap["Price"] = strconv.FormatFloat(operation_setting.Price, 'f', -1, 64)
	common.OptionMap["USDExchangeRate"] = strconv.FormatFloat(operation_setting.USDExchangeRate, 'f', -1, 64)
	common.OptionMap["MinTopUp"] = strconv.Itoa(operation_setting.MinTopUp)
	common.OptionMap["StripeMinTopUp"] = strconv.Itoa(setting.StripeMinTopUp)
	common.OptionMap["StripeApiSecret"] = setting.StripeApiSecret
	common.OptionMap["StripeWebhookSecret"] = setting.StripeWebhookSecret
	common.OptionMap["StripePriceId"] = setting.StripePriceId
	common.OptionMap["StripeUnitPrice"] = strconv.FormatFloat(setting.StripeUnitPrice, 'f', -1, 64)
	common.OptionMap["StripePromotionCodesEnabled"] = strconv.FormatBool(setting.StripePromotionCodesEnabled)
	common.OptionMap["CreemApiKey"] = setting.CreemApiKey
	common.OptionMap["CreemProducts"] = setting.CreemProducts
	common.OptionMap["CreemTestMode"] = strconv.FormatBool(setting.CreemTestMode)
	common.OptionMap["CreemWebhookSecret"] = setting.CreemWebhookSecret
	common.OptionMap["WaffoEnabled"] = strconv.FormatBool(setting.WaffoEnabled)
	common.OptionMap["WaffoApiKey"] = setting.WaffoApiKey
	common.OptionMap["WaffoPrivateKey"] = setting.WaffoPrivateKey
	common.OptionMap["WaffoPublicCert"] = setting.WaffoPublicCert
	common.OptionMap["WaffoSandboxPublicCert"] = setting.WaffoSandboxPublicCert
	common.OptionMap["WaffoSandboxApiKey"] = setting.WaffoSandboxApiKey
	common.OptionMap["WaffoSandboxPrivateKey"] = setting.WaffoSandboxPrivateKey
	common.OptionMap["WaffoSandbox"] = strconv.FormatBool(setting.WaffoSandbox)
	common.OptionMap["WaffoMerchantId"] = setting.WaffoMerchantId
	common.OptionMap["WaffoNotifyUrl"] = setting.WaffoNotifyUrl
	common.OptionMap["WaffoReturnUrl"] = setting.WaffoReturnUrl
	common.OptionMap["WaffoSubscriptionReturnUrl"] = setting.WaffoSubscriptionReturnUrl
	common.OptionMap["WaffoCurrency"] = setting.WaffoCurrency
	common.OptionMap["WaffoUnitPrice"] = strconv.FormatFloat(setting.WaffoUnitPrice, 'f', -1, 64)
	common.OptionMap["WaffoMinTopUp"] = strconv.Itoa(setting.WaffoMinTopUp)
	common.OptionMap["WaffoPayMethods"] = setting.WaffoPayMethods2JsonString()
	common.OptionMap["WaffoPancakeMerchantID"] = setting.WaffoPancakeMerchantID
	common.OptionMap["WaffoPancakePrivateKey"] = setting.WaffoPancakePrivateKey
	common.OptionMap["WaffoPancakeReturnURL"] = setting.WaffoPancakeReturnURL
	common.OptionMap["WaffoPancakeUnitPrice"] = strconv.FormatFloat(setting.WaffoPancakeUnitPrice, 'f', -1, 64)
	common.OptionMap["WaffoPancakeMinTopUp"] = strconv.Itoa(setting.WaffoPancakeMinTopUp)
	common.OptionMap["WaffoPancakeStoreID"] = setting.WaffoPancakeStoreID
	common.OptionMap["WaffoPancakeProductID"] = setting.WaffoPancakeProductID
	common.OptionMap["TopupGroupRatio"] = common.TopupGroupRatio2JSONString()
	common.OptionMap["Chats"] = setting.Chats2JsonString()
	common.OptionMap["AutoGroups"] = setting.AutoGroups2JsonString()
	common.OptionMap["DefaultUseAutoGroup"] = strconv.FormatBool(setting.DefaultUseAutoGroup)
	common.OptionMap["MaxTokenAutoGroups"] = strconv.Itoa(setting.GetMaxTokenAutoGroups())
	common.OptionMap["PayMethods"] = operation_setting.PayMethods2JsonString()
	common.OptionMap["GitHubClientId"] = ""
	common.OptionMap["GitHubClientSecret"] = ""
	common.OptionMap["TelegramBotToken"] = ""
	common.OptionMap["TelegramBotName"] = ""
	common.OptionMap["WeChatServerAddress"] = ""
	common.OptionMap["WeChatServerToken"] = ""
	common.OptionMap["WeChatAccountQRCodeImageURL"] = ""
	common.OptionMap["TurnstileSiteKey"] = ""
	common.OptionMap["TurnstileSecretKey"] = ""
	common.OptionMap["QuotaForNewUser"] = strconv.Itoa(common.QuotaForNewUser)
	common.OptionMap["QuotaForInviter"] = strconv.Itoa(common.QuotaForInviter)
	common.OptionMap["QuotaForInvitee"] = strconv.Itoa(common.QuotaForInvitee)
	common.OptionMap["QuotaRemindEnabled"] = strconv.FormatBool(common.QuotaRemindEnabled)
	common.OptionMap["QuotaRemindThreshold"] = strconv.Itoa(common.QuotaRemindThreshold)
	common.OptionMap["PreConsumedQuota"] = strconv.Itoa(common.PreConsumedQuota)
	common.OptionMap["ModelRequestRateLimitCount"] = strconv.Itoa(setting.ModelRequestRateLimitCount)
	common.OptionMap["ModelRequestRateLimitDurationMinutes"] = strconv.Itoa(setting.ModelRequestRateLimitDurationMinutes)
	common.OptionMap["ModelRequestRateLimitSuccessCount"] = strconv.Itoa(setting.ModelRequestRateLimitSuccessCount)
	common.OptionMap["ModelRequestRateLimitGroup"] = setting.ModelRequestRateLimitGroup2JSONString()
	common.OptionMap["ModelRequestRateLimitUser"] = setting.ModelRequestRateLimitUser2JSONString()
	common.OptionMap["ModelRatio"] = ratio_setting.ModelRatio2JSONString()
	common.OptionMap["ModelPrice"] = ratio_setting.ModelPrice2JSONString()
	common.OptionMap["CacheRatio"] = ratio_setting.CacheRatio2JSONString()
	common.OptionMap["CreateCacheRatio"] = ratio_setting.CreateCacheRatio2JSONString()
	common.OptionMap["GroupRatio"] = ratio_setting.GroupRatio2JSONString()
	common.OptionMap["GroupGroupRatio"] = ratio_setting.GroupGroupRatio2JSONString()
	common.OptionMap["UserUsableGroups"] = setting.UserUsableGroups2JSONString()
	common.OptionMap["GroupLevels"] = setting.GroupLevels2JSONString()
	common.OptionMap["GroupDescriptions"] = setting.GroupDescriptions2JSONString()
	common.OptionMap["CompletionRatio"] = ratio_setting.CompletionRatio2JSONString()
	common.OptionMap["ImageRatio"] = ratio_setting.ImageRatio2JSONString()
	common.OptionMap["AudioRatio"] = ratio_setting.AudioRatio2JSONString()
	common.OptionMap["AudioCompletionRatio"] = ratio_setting.AudioCompletionRatio2JSONString()
	// Scheduled channel fingerprints start disabled: an upgrade must never begin
	// spending upstream quota without a root explicitly enabling it.
	common.OptionMap[setting.ChannelFingerprintOptionKey] = setting.ChannelFingerprintDefaultJSON()
	common.OptionMap["TopUpLink"] = common.TopUpLink
	//common.OptionMap["ChatLink"] = common.ChatLink
	//common.OptionMap["ChatLink2"] = common.ChatLink2
	common.OptionMap["QuotaPerUnit"] = strconv.FormatFloat(common.QuotaPerUnit, 'f', -1, 64)
	common.OptionMap["RetryTimes"] = requestPolicyDefaults["RetryTimes"]
	common.OptionMap["UpstreamFirstByteTimeoutSeconds"] = requestPolicyDefaults["UpstreamFirstByteTimeoutSeconds"]
	common.OptionMap["DataExportInterval"] = strconv.Itoa(common.DataExportInterval)
	common.OptionMap["DataExportDefaultTime"] = common.DataExportDefaultTime
	common.OptionMap["DefaultCollapseSidebar"] = strconv.FormatBool(common.DefaultCollapseSidebar)
	common.OptionMap["MjNotifyEnabled"] = strconv.FormatBool(setting.MjNotifyEnabled)
	common.OptionMap["MjAccountFilterEnabled"] = strconv.FormatBool(setting.MjAccountFilterEnabled)
	common.OptionMap["MjModeClearEnabled"] = strconv.FormatBool(setting.MjModeClearEnabled)
	common.OptionMap["MjForwardUrlEnabled"] = strconv.FormatBool(setting.MjForwardUrlEnabled)
	common.OptionMap["MjActionCheckSuccessEnabled"] = strconv.FormatBool(setting.MjActionCheckSuccessEnabled)
	common.OptionMap["DemoSiteEnabled"] = strconv.FormatBool(operation_setting.DemoSiteEnabled)
	common.OptionMap["SelfUseModeEnabled"] = strconv.FormatBool(operation_setting.SelfUseModeEnabled)
	common.OptionMap["ModelRequestRateLimitEnabled"] = strconv.FormatBool(setting.ModelRequestRateLimitEnabled)
	common.OptionMap["AutomaticDisableKeywords"] = operation_setting.AutomaticDisableKeywordsToString()
	common.OptionMap["AutomaticDisableStatusCodes"] = operation_setting.AutomaticDisableStatusCodesToString()
	common.OptionMap["AutomaticRetryStatusCodes"] = requestPolicyDefaults["AutomaticRetryStatusCodes"]
	common.OptionMap["ExposeRatioEnabled"] = strconv.FormatBool(ratio_setting.IsExposeRatioEnabled())

	// 自动添加所有注册的模型配置
	modelConfigs := config.GlobalConfig.ExportAllConfigs()
	maps.Copy(common.OptionMap, modelConfigs)

	common.OptionMapRWMutex.Unlock()
	// Startup defaults must reach both the snapshot and legacy runtime readers,
	// even when initialization is repeated without a saved override.
	for _, key := range []string{"RetryTimes", "AutomaticRetryStatusCodes"} {
		_ = updateOptionMap(key, requestPolicyDefaults[key])
	}
	if err := LoadOptionsFromDatabase(); err != nil {
		common.SysError(common.LogText("failed to load options from database: %s", err.Error()))
	}
}

// LoadOptionsFromDatabase applies every stored option. A failed read keeps
// ordinary options unchanged and disables unproven capacity eviction.
func LoadOptionsFromDatabase() error {
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	passkeyOptionMutex.Lock()
	defer passkeyOptionMutex.Unlock()
	announcementPublicationMutex.Lock()
	defer announcementPublicationMutex.Unlock()
	options, err := AllOption()
	common.OptionMapRWMutex.RLock()
	previousOptions := maps.Clone(common.OptionMap)
	common.OptionMapRWMutex.RUnlock()
	var publicOptions map[string]string
	if err == nil {
		// Classify the old publication too: skipping restored private rows does
		// not remove an alias which an earlier build already hydrated.
		publicOptions, err = FilterProxyMihomoOptions(previousOptions)
	}
	if err != nil {
		// An uncertain reload cannot authorize capacity eviction.
		requestContentCapacityPublicationMutex.Lock()
		common.OptionMapRWMutex.Lock()
		_ = updateOptionMapLocked(operation_setting.RequestContentCapacityBytesOptionKey, "0")
		common.OptionMapRWMutex.Unlock()
		requestContentCapacityPublicationMutex.Unlock()
		return err
	}
	common.OptionMapRWMutex.Lock()
	for key := range previousOptions {
		if _, public := publicOptions[key]; !public {
			delete(common.OptionMap, key)
		}
	}
	common.OptionMapRWMutex.Unlock()
	defer func() {
		if err := refreshRequestPolicySnapshot(); err != nil {
			common.SysError(common.LogText("invalid request policy: %s", err.Error()))
		}
	}()
	passkeyOptions := make(map[string]string)
	announcementOptions := make([]*Option, 0, 2)
	for _, option := range options {
		if option.Key == operation_setting.RequestContentCapacityBytesOptionKey {
			// This snapshot can predate a concurrent save. Capacity always
			// takes a new authoritative read at its publication boundary.
			continue
		}
		if option.Key == requestPolicyRetryDefaultsMigrationKey || option.Key == blockedWordsPresetMigrationKey {
			continue
		}
		if IsPasskeyDomainOption(option.Key) {
			passkeyOptions[option.Key] = option.Value
			continue
		}
		if isAnnouncementOption(option.Key) {
			// This full reload already holds announcementPublicationMutex and
			// carries a coherent database snapshot. Apply the pair together rather
			// than recursing through the announcement readback helper.
			announcementOptions = append(announcementOptions, option)
			continue
		}
		err := updateOptionMap(option.Key, option.Value)
		if err != nil {
			common.SysLog(common.LogText("failed to update option map: %s", err.Error()))
		}
	}
	common.OptionMapRWMutex.Lock()
	for _, option := range announcementOptions {
		if err := updateOptionMapLocked(option.Key, option.Value); err != nil {
			common.SysLog(common.LogText("failed to update option map: %s", err.Error()))
		}
	}
	common.OptionMapRWMutex.Unlock()
	applyPasskeyDomainOptions(passkeyOptions)
	return publishCommittedRequestContentCapacity()
}

func SyncOptions(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		common.SysLog(common.LogText("syncing options from database"))
		if err := LoadOptionsFromDatabase(); err != nil {
			common.SysError(common.LogText("failed to load options from database: %s", err.Error()))
		}
	}
}

func validateOptionValue(key string, value string) error {
	return validateOptionValueWithUpdates(key, value, nil)
}

func validateOptionValueWithUpdates(key string, value string, updates map[string]string) error {
	if IsProxyMihomoOption(key) {
		return ErrProxyInvalid
	}
	if IsCPAOption(key) || key == requestPolicyRetryDefaultsMigrationKey || key == blockedWordsPresetMigrationKey || IsLoginVerificationUserOption(key) {
		return common.NewMessage("Invalid parameters")
	}
	if (key == "InviteRegisterEnabled" || key == "RegisterAffiliateLinkEnabled" || key == "AffiliateCardEnabled" || key == "LoginVerificationRequiredEnabled" || key == "global.model_id_case_insensitive") && value != "true" && value != "false" {
		return common.NewMessage("Invalid parameters")
	}
	// Match the parsers used during local publication without changing live
	// values. A malformed member must fail before any batch write commits.
	switch key {
	case "Chats", "PayMethods":
		var parsed []map[string]string
		return common.UnmarshalJsonStr(value, &parsed)
	case "AutoGroups":
		var parsed []string
		return common.UnmarshalJsonStr(value, &parsed)
	case "UserUsableGroups":
		var parsed map[string]string
		return common.UnmarshalJsonStr(value, &parsed)
	case "TopupGroupRatio", "GroupRatio":
		var parsed map[string]float64
		return common.UnmarshalJsonStr(value, &parsed)
	case "GroupGroupRatio":
		var parsed map[string]map[string]float64
		return common.UnmarshalJsonStr(value, &parsed)
	case "GroupLevels":
		_, err := setting.ParseGroupLevels(value)
		return err
	case "GroupDescriptions":
		_, err := setting.ParseGroupDescriptions(value)
		return err
	case "ModelRequestRateLimitGroup":
		return setting.CheckModelRequestRateLimitGroup(value)
	}
	if key == system_setting.OAuthAllowedOriginsOption {
		_, err := system_setting.ParseOAuthAllowedOrigins(value)
		return err
	}
	if key == system_setting.UpdateSourceRepositoryOption {
		return system_setting.ValidateUpdateSourceRepository(value)
	}
	if key == legacyAccessTokenRetireAtKey {
		return errLegacyRetireAtReadOnly
	}
	if err := operation_setting.ValidateTokenOption(key, value); err != nil {
		return err
	}
	if err := operation_setting.ValidateLogStorageOption(key, value); err != nil {
		return err
	}
	if err := operation_setting.ValidateAuditRiskOption(key, value); err != nil {
		return err
	}
	if err := operation_setting.ValidateQuotaOption(key, value); err != nil {
		return err
	}
	if err := operation_setting.ValidateOpsOption(key, value); err != nil {
		return err
	}
	if err := operation_setting.ValidateEpaySignOptionWithUpdates(key, value, updates); err != nil {
		return err
	}
	if key == "EmailProvider" || key == "ResendApiKey" || key == "ResendFrom" {
		if key == "EmailProvider" && value != "smtp" && value != "resend" {
			return common.NewMessage("Email sending method must be SMTP or Resend")
		}
		common.OptionMapRWMutex.RLock()
		settings := map[string]string{
			"EmailProvider": common.OptionMap["EmailProvider"],
			"ResendApiKey":  common.OptionMap["ResendApiKey"],
			"ResendFrom":    common.OptionMap["ResendFrom"],
		}
		common.OptionMapRWMutex.RUnlock()
		for proposedKey, proposedValue := range updates {
			if _, relevant := settings[proposedKey]; relevant {
				settings[proposedKey] = proposedValue
			}
		}
		settings[key] = value
		// While Resend is the active method, a change must keep settings it can
		// send with. Inactive drafts are checked when Resend is turned on.
		if settings["EmailProvider"] == "resend" {
			return common.ValidateResendConfiguration(settings["ResendApiKey"], settings["ResendFrom"])
		}
	}
	if key == "ResendKeyConfigured" {
		return common.NewMessage("Resend key configuration status is read-only")
	}
	if key == operation_setting.ToolPriceOptionKey {
		return operation_setting.ValidateToolPricesJSON(value)
	}
	if key == operation_setting.ChannelTestConcurrencyOptionKey {
		return operation_setting.ValidateChannelTestConcurrency(value)
	}
	if key == operation_setting.LogMaxRangeDaysOptionKey {
		return operation_setting.ValidateLogMaxRangeDays(value)
	}
	if key == operation_setting.SystemTaskRetentionDaysOptionKey {
		return operation_setting.ValidateSystemTaskRetentionDays(value)
	}
	if key == setting.ChannelFingerprintOptionKey {
		return setting.ValidateChannelFingerprintSettingsJSON(value)
	}
	if key == "MaxTokenAutoGroups" {
		return setting.ValidateMaxTokenAutoGroups(value)
	}
	if key == themeSettingsOptionKey {
		return validateThemeSettings(value)
	}
	if key == "ModelRequestRateLimitUser" {
		return setting.CheckModelRequestRateLimitUser(value)
	}
	return nil
}

// themeSettingsOptionKey stores the administrator-wide theme as a JSON object.
// An empty value means no global theme, so every user keeps their own choice.
const themeSettingsOptionKey = "ThemeSettings"

// validateThemeSettings accepts an empty value or a JSON object. The frontend
// only reads known theme fields, so unknown members are kept as-is instead of
// being rejected; the object shape is what keeps a malformed value from
// reaching every user's page load.
func validateThemeSettings(value string) error {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	var settings map[string]any
	if err := common.UnmarshalJsonStr(value, &settings); err != nil {
		return common.NewMessage("Theme settings must be a JSON object")
	}
	if settings == nil {
		return common.NewMessage("Theme settings must be a JSON object")
	}
	return nil
}

func UpdateOption(key string, value string) error {
	if err := ValidateOrdinaryOptionKey(key); err != nil {
		return err
	}
	if key == "InviteRegisterEnabled" || key == "RegisterAffiliateLinkEnabled" || key == "AffiliateCardEnabled" || key == "LoginVerificationRequiredEnabled" {
		if value != "true" && value != "false" {
			return common.NewMessage("Invalid parameters")
		}
		return UpdateOptionsBulk(map[string]string{key: value})
	}
	if key == "GroupLevels" || key == "GroupDescriptions" {
		return UpdateOptionsBulk(map[string]string{key: value})
	}
	if key == system_setting.OAuthAllowedOriginsOption {
		// Preserve the last working domain list when persistence fails.
		return UpdateOptionsBulk(map[string]string{key: value})
	}
	if IsRequestPolicyOption(key) || IsRelayApiSwitchOption(key) {
		return UpdateRequestPolicyOptions(map[string]string{key: value})
	}
	if IsPasskeyDomainOption(key) {
		_, err := UpdatePasskeyDomainOptions(map[string]string{key: value}, false, "")
		return err
	}
	if IsModelPricingOption(key) {
		return UpdateModelPricingOptions(map[string]string{key: value})
	}
	if err := validateOptionValue(key, value); err != nil {
		return err
	}
	// Persist with checked errors. The previous code ignored both the
	// FirstOrCreate and Save results, then announced the new value in the local
	// map and bumped the sync topic, so a failed write was reported as a success
	// and the console showed a value the database never stored. One portable
	// upsert updates only the value column on a primary-key conflict; its
	// collated row identity is verified before the transaction may commit.
	writeDB := DB
	if key == request_plugin_setting.InstancesOption {
		writeDB = DB.Session(&gorm.Session{Logger: logger.Discard})
	}
	if err := writeDB.Transaction(func(tx *gorm.DB) error {
		if err := writeNonProxyMihomoOption(tx, Option{Key: key, Value: value}); err != nil {
			return err
		}
		return bumpSyncTopic(tx, SyncTopicOptions)
	}); err != nil {
		if key == request_plugin_setting.InstancesOption {
			return common.NewMessage("Failed to update settings")
		}
		return err
	}
	// A committed save is never rolled back or retried because a local runtime
	// publication read failed. Announcement keys take the authoritative path
	// through updateOptionMap; other settings retain immediate publication.
	return updateOptionMap(key, value)
}

// UpdateOptionsBulk persists multiple key/value pairs in a single database
// transaction, then dispatches them through updateOptionMap in one pass. If
// any DB write fails the whole transaction rolls back and no in-memory state
// is touched — safe for callers that must commit a set of related options
// atomically (e.g. payment gateway binding).
func UpdateOptionsBulk(values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	for key := range values {
		if err := ValidateOrdinaryOptionKey(key); err != nil {
			return err
		}
	}
	for key := range values {
		if IsPasskeyDomainOption(key) {
			_, err := UpdatePasskeyDomainOptions(values, false, "")
			return err
		}
	}
	for key, value := range values {
		if err := validateOptionValueWithUpdates(key, value, values); err != nil {
			return err
		}
	}
	var policySnapshot *RequestPolicySnapshot
	for key := range values {
		if IsRequestPolicyOption(key) || IsRelayApiSwitchOption(key) {
			requestPolicyOptionMutex.Lock()
			defer requestPolicyOptionMutex.Unlock()
			options := maps.Clone(CurrentRequestPolicy().Options)
			for key, value := range values {
				if IsRequestPolicyOption(key) || IsRelayApiSwitchOption(key) {
					options[key] = value
				}
			}
			var err error
			policySnapshot, err = BuildRequestPolicy(options)
			if err != nil {
				return err
			}
			break
		}
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		for k, v := range values {
			// Same portable checked upsert as UpdateOption: a failed write aborts
			// the transaction instead of being silently ignored.
			if err := writeNonProxyMihomoOption(tx, Option{Key: k, Value: v}); err != nil {
				return err
			}
		}
		return bumpSyncTopic(tx, SyncTopicOptions)
	})
	if err != nil {
		return err
	}
	announcementChanged := false
	for key, value := range values {
		if isAnnouncementOption(key) {
			announcementChanged = true
			continue
		}
		if err := updateOptionMap(key, value); err != nil {
			return err
		}
	}
	if policySnapshot != nil {
		requestPolicySnapshot.Store(policySnapshot)
	}
	if announcementChanged {
		if err := publishCommittedAnnouncements(); err != nil {
			common.SysLog(common.LogText("failed to publish saved options: %s", err.Error()))
		}
	}
	return nil
}

// OptionUpdateError identifies a rejected key without returning SQL or a secret
// value from a failed write. Validation errors retain their translatable message.
type OptionUpdateError struct {
	Key string
	Err error
}

func (e *OptionUpdateError) Error() string { return e.Err.Error() }
func (e *OptionUpdateError) Unwrap() error { return e.Err }

// UpdateOrdinaryOptionsBatch keeps the ordinary section, its sync obligation and
// its one secret-free audit event in the same transaction. Specialized settings
// must use their existing APIs, even when called outside the HTTP controller.
func UpdateOrdinaryOptionsBatch(ctx context.Context, options []Option, audit AuditEventDraft) error {
	return updateOptionsBatch(ctx, options, audit, false)
}

// UpdateAuditRetentionOptions is the only ordinary-option transaction allowed
// to write the proof-protected audit retention key. The controller consumes
// the exact retention proof before calling this entry point.
func UpdateAuditRetentionOptions(ctx context.Context, options []Option, audit AuditEventDraft) error {
	if len(options) != 1 || options[0].Key != operation_setting.AuditRetentionDaysOptionKey {
		return &OptionUpdateError{Key: operation_setting.AuditRetentionDaysOptionKey, Err: common.NewMessage("Invalid parameters")}
	}
	return updateOptionsBatch(ctx, options, audit, true)
}

// UpdateOpsBackupRetentionOptions is the only ordinary-option transaction
// allowed to write the proof-protected ops backup retention key. The
// controller consumes the exact retention proof before calling this entry
// point, and the audit draft carries that same operation's outcome.
func UpdateOpsBackupRetentionOptions(ctx context.Context, options []Option, audit AuditEventDraft) error {
	if len(options) != 1 || options[0].Key != operation_setting.OpsBackupRetentionDaysOptionKey {
		return &OptionUpdateError{Key: operation_setting.OpsBackupRetentionDaysOptionKey, Err: common.NewMessage("Invalid parameters")}
	}
	return updateOptionsBatch(ctx, options, audit, true)
}

func updateOptionsBatch(ctx context.Context, options []Option, audit AuditEventDraft, allowAuditRetention bool) error {
	if len(options) == 0 {
		return nil
	}
	values := make(map[string]string, len(options))
	for _, option := range options {
		if err := ValidateOrdinaryOptionKey(option.Key); err != nil &&
			!(allowAuditRetention && (option.Key == operation_setting.AuditRetentionDaysOptionKey || option.Key == operation_setting.OpsBackupRetentionDaysOptionKey)) {
			return &OptionUpdateError{Key: option.Key, Err: err}
		}
		if option.Key == "" || IsPasskeyDomainOption(option.Key) || IsModelPricingOption(option.Key) || IsRequestPolicyOption(option.Key) || IsRelayApiSwitchOption(option.Key) {
			return &OptionUpdateError{Key: option.Key, Err: common.NewMessage("Invalid parameters")}
		}
		if _, duplicate := values[option.Key]; duplicate {
			return &OptionUpdateError{Key: option.Key, Err: common.NewMessage("Invalid parameters")}
		}
		values[option.Key] = option.Value
	}
	for _, option := range options {
		if err := validateOptionValueWithUpdates(option.Key, option.Value, values); err != nil {
			return &OptionUpdateError{Key: option.Key, Err: err}
		}
	}
	if audit.EventId == "" {
		return common.NewMessage("Failed to update settings")
	}
	// Options can carry credentials; neither SQL debug logs nor driver errors
	// may expose their bound values.
	if err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		for _, option := range options {
			var err error
			if allowAuditRetention {
				err = writeAuditRetentionOption(tx, option.Key, option.Value)
			} else {
				err = writeNonProxyMihomoOption(tx, option)
			}
			if err != nil {
				return &OptionUpdateError{Key: option.Key, Err: err}
			}
		}
		if err := bumpSyncTopic(tx, SyncTopicOptions); err != nil {
			return common.NewMessage("Failed to update settings")
		}
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return common.NewMessage("Failed to update settings")
		}
		return nil
	}); err != nil {
		return err
	}
	announcementChanged := false
	capacityChanged := false
	totalCapacityChanged := false
	common.OptionMapRWMutex.Lock()
	for _, option := range options {
		if option.Key == operation_setting.RequestContentCapacityBytesOptionKey {
			capacityChanged = true
			continue
		}
		if option.Key == operation_setting.TotalCapacityBytesOptionKey {
			totalCapacityChanged = true
			continue
		}
		if isAnnouncementOption(option.Key) {
			announcementChanged = true
			continue
		}
		// Preserve the existing immediate local publication for all other
		// options. A committed section cannot be reported as an unsaved write.
		if err := updateOptionMapLocked(option.Key, option.Value); err != nil {
			common.SysLog(common.LogText("failed to publish saved option %s: %s", option.Key, err.Error()))
		}
	}
	common.OptionMapRWMutex.Unlock()
	if capacityChanged {
		if err := publishCommittedRequestContentCapacity(); err != nil {
			common.SysLog(common.LogText("failed to publish saved options: %s", err.Error()))
		}
	}
	if totalCapacityChanged {
		if err := publishCommittedTotalLogCapacity(); err != nil {
			common.SysLog(common.LogText("failed to publish saved options: %s", err.Error()))
		}
	}
	if announcementChanged {
		if err := publishCommittedAnnouncements(); err != nil {
			// The announcement and its durable sync obligation are committed.
			// Keep the last good publication; reload retries without a new save.
			common.SysLog(common.LogText("failed to publish saved options: %s", err.Error()))
		}
	}
	return nil
}

func isAnnouncementOption(key string) bool {
	return key == "console_setting.announcements" || key == "console_setting.announcements_enabled"
}

// publishCommittedAnnouncements rereads at most the two announcement fields
// before publishing them under one OptionMap lock. Read failures never fall
// back to an older request payload. The same mutex fences full reloads.
func publishCommittedAnnouncements() error {
	announcementPublicationMutex.Lock()
	defer announcementPublicationMutex.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var options []Option
	if err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where(map[string]any{"key": []string{"console_setting.announcements", "console_setting.announcements_enabled"}}).Find(&options).Error; err != nil {
		return common.NewMessage("Failed to update settings")
	}
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	for _, option := range options {
		if err := updateOptionMapLocked(option.Key, option.Value); err != nil {
			common.SysLog(common.LogText("failed to publish saved option %s: %s", option.Key, err.Error()))
		}
	}
	return nil
}

// publishCommittedRequestContentCapacity never publishes an earlier request's
// value. A failed read disables only capacity eviction until durable sync repairs
// the snapshot; it does not undo a committed save or prompt the caller to replay.
func publishCommittedRequestContentCapacity() error {
	requestContentCapacityPublicationMutex.Lock()
	defer requestContentCapacityPublicationMutex.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var option Option
	value := "0"
	var publicationErr error
	read := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where(&Option{Key: operation_setting.RequestContentCapacityBytesOptionKey}).Limit(1).Find(&option)
	if read.Error != nil {
		publicationErr = common.NewMessage("Failed to update settings")
	} else if read.RowsAffected == 0 {
		value = strconv.FormatInt(operation_setting.DefaultRequestContentCapacityBytes, 10)
	} else if read.RowsAffected == 1 {
		if operation_setting.ValidateLogStorageOption(operation_setting.RequestContentCapacityBytesOptionKey, option.Value) != nil {
			publicationErr = common.NewMessage("Failed to update settings")
		} else {
			value = option.Value
		}
	}
	common.OptionMapRWMutex.Lock()
	_ = updateOptionMapLocked(operation_setting.RequestContentCapacityBytesOptionKey, value)
	common.OptionMapRWMutex.Unlock()
	return publicationErr
}

// publishCommittedTotalLogCapacity mirrors publishCommittedRequestContentCapacity
// for the total log ceiling: an older save that publishes late can never
// regress the value a newer committed save durably stored. A failed readback
// leaves the last good local value in place and reports the failure; durable
// sync repairs it without undoing the committed save.
func publishCommittedTotalLogCapacity() error {
	totalLogCapacityPublicationMutex.Lock()
	defer totalLogCapacityPublicationMutex.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var option Option
	value := "0"
	var publicationErr error
	read := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where(&Option{Key: operation_setting.TotalCapacityBytesOptionKey}).Limit(1).Find(&option)
	if read.Error != nil {
		publicationErr = common.NewMessage("Failed to update settings")
	} else if read.RowsAffected == 0 {
		value = "0"
	} else if read.RowsAffected == 1 {
		if operation_setting.ValidateLogStorageOption(operation_setting.TotalCapacityBytesOptionKey, option.Value) != nil {
			publicationErr = common.NewMessage("Failed to update settings")
		} else {
			value = option.Value
		}
	}
	common.OptionMapRWMutex.Lock()
	_ = updateOptionMapLocked(operation_setting.TotalCapacityBytesOptionKey, value)
	common.OptionMapRWMutex.Unlock()
	return publicationErr
}

func updateOptionMap(key string, value string) error {
	if key == operation_setting.RequestContentCapacityBytesOptionKey {
		if err := publishCommittedRequestContentCapacity(); err != nil {
			common.SysLog(common.LogText("failed to publish saved options: %s", err.Error()))
		}
		return nil
	}
	if key == operation_setting.TotalCapacityBytesOptionKey {
		if err := publishCommittedTotalLogCapacity(); err != nil {
			common.SysLog(common.LogText("failed to publish saved options: %s", err.Error()))
		}
		return nil
	}
	if isAnnouncementOption(key) {
		// Some specialized option transactions commit announcement values before
		// publishing their other fields. Reread the pair together so a delayed
		// publisher cannot regress either field or expose a mixed runtime snapshot.
		if err := publishCommittedAnnouncements(); err != nil {
			common.SysLog(common.LogText("failed to publish saved options: %s", err.Error()))
		}
		return nil
	}
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	return updateOptionMapLocked(key, value)
}

func updateOptionMapLocked(key string, value string) (err error) {
	if IsProxyMihomoOption(key) {
		delete(common.OptionMap, key)
		return nil
	}
	if IsCPAOption(key) || key == retiredThemeOptionKey || key == legacyAccessTokenRetireAtKey {
		delete(common.OptionMap, key)
		return nil
	}
	// A committed ordinary save may publish before the first full hydration
	// created the runtime snapshot (tests and early startup callers do this).
	// Deleting from a nil map is safe, assigning to one is not.
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	// Reloads bypass save validation. Keep both the console and runtime labels
	// at their last valid value if a stored description map is malformed.
	if key == "GroupDescriptions" {
		if err := setting.UpdateGroupDescriptionsByJSONString(value); err != nil {
			return err
		}
	}
	common.OptionMap[key] = value

	// 检查是否是模型配置 - 使用更规范的方式处理
	if handleConfigUpdate(key, value) {
		return nil // 已由配置系统处理
	}

	// 处理传统配置项...
	if strings.HasSuffix(key, "Permission") {
		intValue, _ := strconv.Atoi(value)
		switch key {
		case "FileUploadPermission":
			common.FileUploadPermission = intValue
		case "FileDownloadPermission":
			common.FileDownloadPermission = intValue
		case "ImageUploadPermission":
			common.ImageUploadPermission = intValue
		case "ImageDownloadPermission":
			common.ImageDownloadPermission = intValue
		}
	}
	if strings.HasSuffix(key, "Enabled") || key == "DefaultCollapseSidebar" || key == "DefaultUseAutoGroup" || key == "SMTPForceAuthLogin" || key == "SMTPInsecureSkipVerify" {
		boolValue := value == "true"
		switch key {
		case "PasswordRegisterEnabled":
			common.PasswordRegisterEnabled = boolValue
		case "PasswordLoginEnabled":
			common.PasswordLoginEnabled = boolValue
		case "EmailVerificationEnabled":
			common.EmailVerificationEnabled = boolValue
		case "GitHubOAuthEnabled":
			common.GitHubOAuthEnabled = boolValue
		case "LinuxDOOAuthEnabled":
			common.LinuxDOOAuthEnabled = boolValue
		case "WeChatAuthEnabled":
			common.WeChatAuthEnabled = boolValue
		case "TelegramOAuthEnabled":
			common.TelegramOAuthEnabled = boolValue
		case "TurnstileCheckEnabled":
			common.TurnstileCheckEnabled = boolValue
		case "RegisterEnabled":
			common.RegisterEnabled = boolValue
		case "InviteRegisterEnabled":
			common.InviteRegisterEnabled = boolValue
		case "RegisterAffiliateLinkEnabled":
			common.RegisterAffiliateLinkEnabled = boolValue
		case "AffiliateCardEnabled":
			common.AffiliateCardEnabled = boolValue
		case "LoginVerificationRequiredEnabled":
			common.LoginVerificationRequiredEnabled = boolValue
		case "EmailDomainRestrictionEnabled":
			common.EmailDomainRestrictionEnabled = boolValue
		case "EmailAliasRestrictionEnabled":
			common.EmailAliasRestrictionEnabled = boolValue
		case "AutomaticDisableChannelEnabled":
			common.AutomaticDisableChannelEnabled = boolValue
		case "AutomaticEnableChannelEnabled":
			common.AutomaticEnableChannelEnabled = boolValue
		case "QuotaRemindEnabled":
			common.QuotaRemindEnabled = boolValue
		case "LogConsumeEnabled":
			common.LogConsumeEnabled = boolValue
		case "DisplayInCurrencyEnabled":
			// 兼容旧字段：同步到新配置 general_setting.quota_display_type（运行时生效）
			// true -> USD, false -> TOKENS
			newVal := "USD"
			if !boolValue {
				newVal = "TOKENS"
			}
			if cfg := config.GlobalConfig.Get("general_setting"); cfg != nil {
				_ = config.UpdateConfigFromMap(cfg, map[string]string{"quota_display_type": newVal})
			}
		case "DisplayTokenStatEnabled":
			common.DisplayTokenStatEnabled = boolValue
		case "DrawingEnabled":
			common.DrawingEnabled = boolValue
		case "TaskEnabled":
			common.TaskEnabled = boolValue
		case "TaskPluginEnabled":
			constant.TaskPluginEnabled = boolValue
			jsplugin.DefaultRegistry.SetEnabled(boolValue)
		case "DataExportEnabled":
			common.DataExportEnabled = boolValue
		case "DefaultCollapseSidebar":
			common.DefaultCollapseSidebar = boolValue
		case "MjNotifyEnabled":
			setting.MjNotifyEnabled = boolValue
		case "MjAccountFilterEnabled":
			setting.MjAccountFilterEnabled = boolValue
		case "MjModeClearEnabled":
			setting.MjModeClearEnabled = boolValue
		case "MjForwardUrlEnabled":
			setting.MjForwardUrlEnabled = boolValue
		case "MjActionCheckSuccessEnabled":
			setting.MjActionCheckSuccessEnabled = boolValue
		case "DemoSiteEnabled":
			operation_setting.DemoSiteEnabled = boolValue
		case "SelfUseModeEnabled":
			operation_setting.SelfUseModeEnabled = boolValue
		case "ModelRequestRateLimitEnabled":
			setting.ModelRequestRateLimitEnabled = boolValue
		case "SMTPSSLEnabled":
			common.SMTPSSLEnabled = boolValue
		case "SMTPStartTLSEnabled":
			common.SMTPStartTLSEnabled = boolValue
		case "SMTPInsecureSkipVerify":
			common.SMTPInsecureSkipVerify = boolValue
		case "SMTPForceAuthLogin":
			common.SMTPForceAuthLogin = boolValue
		case "WorkerAllowHttpImageRequestEnabled":
			system_setting.WorkerAllowHttpImageRequestEnabled = boolValue
		case "DefaultUseAutoGroup":
			setting.DefaultUseAutoGroup = boolValue
		case "ExposeRatioEnabled":
			ratio_setting.SetExposeRatioEnabled(boolValue)
		}
	}
	if key == setting.TaskPluginDisabledFactoryKeysKey {
		jsplugin.DefaultRegistry.SetDisabledFactoryKeys(setting.ParseTaskPluginDisabledFactoryKeys(value))
	}
	switch key {
	case "EmailDomainWhitelist":
		common.EmailDomainWhitelist = strings.Split(value, ",")
	case "SMTPServer":
		common.SMTPServer = value
	case "SMTPPort":
		intValue, _ := strconv.Atoi(value)
		common.SMTPPort = intValue
	case "SMTPAccount":
		common.SMTPAccount = value
	case "SMTPFrom":
		common.SMTPFrom = value
	case "SMTPToken":
		common.SMTPToken = value
	case "ServerAddress":
		system_setting.ServerAddress = value
	case "TaskPublicAddress":
		system_setting.TaskPublicAddress = value
	case "WorkerUrl":
		system_setting.WorkerUrl = value
	case "WorkerValidKey":
		system_setting.WorkerValidKey = value
	case "PayAddress":
		operation_setting.PayAddress = value
	case "Chats":
		err = setting.UpdateChatsByJsonString(value)
	case "AutoGroups":
		err = setting.UpdateAutoGroupsByJsonString(value)
	case "MaxTokenAutoGroups":
		err = setting.UpdateMaxTokenAutoGroups(value)
	case "CustomCallbackAddress":
		operation_setting.CustomCallbackAddress = value
	case "EpayId":
		operation_setting.EpayId = value
	case "EpayKey":
		operation_setting.EpayKey = value
	case "Price":
		operation_setting.Price, _ = strconv.ParseFloat(value, 64)
	case "USDExchangeRate":
		operation_setting.USDExchangeRate, _ = strconv.ParseFloat(value, 64)
	case "MinTopUp":
		operation_setting.MinTopUp, _ = strconv.Atoi(value)
	case "StripeApiSecret":
		setting.StripeApiSecret = value
	case "StripeWebhookSecret":
		setting.StripeWebhookSecret = value
	case "StripePriceId":
		setting.StripePriceId = value
	case "StripeUnitPrice":
		setting.StripeUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "StripeMinTopUp":
		setting.StripeMinTopUp, _ = strconv.Atoi(value)
	case "StripePromotionCodesEnabled":
		setting.StripePromotionCodesEnabled = value == "true"
	case "CreemApiKey":
		setting.CreemApiKey = value
	case "CreemProducts":
		setting.CreemProducts = value
	case "CreemTestMode":
		setting.CreemTestMode = value == "true"
	case "CreemWebhookSecret":
		setting.CreemWebhookSecret = value
	case "WaffoEnabled":
		setting.WaffoEnabled = value == "true"
	case "WaffoApiKey":
		setting.WaffoApiKey = value
	case "WaffoPrivateKey":
		setting.WaffoPrivateKey = value
	case "WaffoPublicCert":
		setting.WaffoPublicCert = value
	case "WaffoSandboxPublicCert":
		setting.WaffoSandboxPublicCert = value
	case "WaffoSandboxApiKey":
		setting.WaffoSandboxApiKey = value
	case "WaffoSandboxPrivateKey":
		setting.WaffoSandboxPrivateKey = value
	case "WaffoSandbox":
		setting.WaffoSandbox = value == "true"
	case "WaffoMerchantId":
		setting.WaffoMerchantId = value
	case "WaffoNotifyUrl":
		setting.WaffoNotifyUrl = value
	case "WaffoReturnUrl":
		setting.WaffoReturnUrl = value
	case "WaffoSubscriptionReturnUrl":
		setting.WaffoSubscriptionReturnUrl = value
	case "WaffoCurrency":
		setting.WaffoCurrency = value
	case "WaffoUnitPrice":
		setting.WaffoUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "WaffoMinTopUp":
		setting.WaffoMinTopUp, _ = strconv.Atoi(value)
	case "WaffoPancakeMerchantID":
		setting.WaffoPancakeMerchantID = value
	case "WaffoPancakePrivateKey":
		setting.WaffoPancakePrivateKey = value
	case "WaffoPancakeReturnURL":
		setting.WaffoPancakeReturnURL = value
	case "WaffoPancakeStoreID":
		setting.WaffoPancakeStoreID = value
	case "WaffoPancakeProductID":
		setting.WaffoPancakeProductID = value
	case "WaffoPancakeUnitPrice":
		setting.WaffoPancakeUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "WaffoPancakeMinTopUp":
		setting.WaffoPancakeMinTopUp, _ = strconv.Atoi(value)
	case "TopupGroupRatio":
		err = common.UpdateTopupGroupRatioByJSONString(value)
	case "GitHubClientId":
		common.GitHubClientId = value
	case "GitHubClientSecret":
		common.GitHubClientSecret = value
	case "LinuxDOClientId":
		common.LinuxDOClientId = value
	case "LinuxDOClientSecret":
		common.LinuxDOClientSecret = value
	case "LinuxDOMinimumTrustLevel":
		common.LinuxDOMinimumTrustLevel, _ = strconv.Atoi(value)
	case "Footer":
		common.Footer = value
	case "SystemName":
		common.SystemName = value
	case "Logo":
		common.Logo = value
	case "WeChatServerAddress":
		common.WeChatServerAddress = value
	case "WeChatServerToken":
		common.WeChatServerToken = value
	case "WeChatAccountQRCodeImageURL":
		common.WeChatAccountQRCodeImageURL = value
	case "TelegramBotToken":
		common.TelegramBotToken = value
	case "TelegramBotName":
		common.TelegramBotName = value
	case "TurnstileSiteKey":
		common.TurnstileSiteKey = value
	case "TurnstileSecretKey":
		common.TurnstileSecretKey = value
	case "QuotaForNewUser":
		common.QuotaForNewUser, _ = strconv.Atoi(value)
	case "QuotaForInviter":
		common.QuotaForInviter, _ = strconv.Atoi(value)
	case "QuotaForInvitee":
		common.QuotaForInvitee, _ = strconv.Atoi(value)
	case "QuotaRemindThreshold":
		common.QuotaRemindThreshold, _ = strconv.Atoi(value)
	case "PreConsumedQuota":
		common.PreConsumedQuota, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitCount":
		setting.ModelRequestRateLimitCount, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitDurationMinutes":
		setting.ModelRequestRateLimitDurationMinutes, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitSuccessCount":
		setting.ModelRequestRateLimitSuccessCount, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitGroup":
		err = setting.UpdateModelRequestRateLimitGroupByJSONString(value)
	case "ModelRequestRateLimitUser":
		err = setting.UpdateModelRequestRateLimitUserByJSONString(value)
	case "RetryTimes":
		common.RetryTimes, _ = strconv.Atoi(value)
	case "DataExportInterval":
		common.DataExportInterval, _ = strconv.Atoi(value)
	case "DataExportDefaultTime":
		common.DataExportDefaultTime = value
	case "ModelRatio":
		err = ratio_setting.UpdateModelRatioByJSONString(value)
	case "GroupRatio":
		err = ratio_setting.UpdateGroupRatioByJSONString(value)
	case "GroupGroupRatio":
		err = ratio_setting.UpdateGroupGroupRatioByJSONString(value)
	case "UserUsableGroups":
		err = setting.UpdateUserUsableGroupsByJSONString(value)
	case "GroupLevels":
		err = setting.UpdateGroupLevelsByJSONString(value)
	case "GroupDescriptions":
		err = setting.UpdateGroupDescriptionsByJSONString(value)
	case "CompletionRatio":
		err = ratio_setting.UpdateCompletionRatioByJSONString(value)
	case "ModelPrice":
		err = ratio_setting.UpdateModelPriceByJSONString(value)
	case "CacheRatio":
		err = ratio_setting.UpdateCacheRatioByJSONString(value)
	case "CreateCacheRatio":
		err = ratio_setting.UpdateCreateCacheRatioByJSONString(value)
	case "ImageRatio":
		err = ratio_setting.UpdateImageRatioByJSONString(value)
	case "AudioRatio":
		err = ratio_setting.UpdateAudioRatioByJSONString(value)
	case "AudioCompletionRatio":
		err = ratio_setting.UpdateAudioCompletionRatioByJSONString(value)
	case "TopUpLink":
		common.TopUpLink = value
	//case "ChatLink":
	//	common.ChatLink = value
	//case "ChatLink2":
	//	common.ChatLink2 = value
	case "ChannelDisableThreshold":
		common.ChannelDisableThreshold, _ = strconv.ParseFloat(value, 64)
	case "QuotaPerUnit":
		common.QuotaPerUnit, _ = strconv.ParseFloat(value, 64)
	case "AutomaticDisableKeywords":
		operation_setting.AutomaticDisableKeywordsFromString(value)
	case "AutomaticDisableStatusCodes":
		err = operation_setting.AutomaticDisableStatusCodesFromString(value)
	case "AutomaticRetryStatusCodes":
		err = operation_setting.AutomaticRetryStatusCodesFromString(value)
	case "PayMethods":
		err = operation_setting.UpdatePayMethodsByJsonString(value)
	case "WaffoPayMethods":
		// WaffoPayMethods is read directly from OptionMap via setting.GetWaffoPayMethods().
		// The value is already stored in OptionMap at the top of this function (line: common.OptionMap[key] = value).
		// No additional in-memory variable to update.
	}
	return err
}

// handleConfigUpdate 处理分层配置更新，返回是否已处理
func handleConfigUpdate(key, value string) bool {
	if key == operation_setting.ToolPriceOptionKey {
		operation_setting.LoadToolPricesFromJSONString(value)
		return true
	}

	parts := strings.SplitN(key, ".", 2)
	if len(parts) != 2 {
		return false // 不是分层配置
	}

	configName := parts[0]
	configKey := parts[1]

	// 获取配置对象
	cfg := config.GlobalConfig.Get(configName)
	if cfg == nil {
		return false // 未注册的配置
	}

	// 更新配置
	configMap := map[string]string{
		configKey: value,
	}
	config.UpdateConfigFromMap(cfg, configMap)

	// 特定配置的后处理
	if configName == "performance_setting" {
		performance_setting.UpdateAndSync()
	} else if configName == "billing_setting" {
		InvalidatePricingCache()
		ratio_setting.InvalidateExposedDataCache()
	} else if configName == "ops_setting" && configKey == "system_log_capacity" {
		if capacity, err := strconv.Atoi(value); err == nil && capacity >= operation_setting.OpsMinSystemLogCapacity && capacity <= operation_setting.OpsMaxSystemLogCapacity {
			common.SetSystemLogCapacity(capacity)
		}
	}

	return true // 已处理
}
