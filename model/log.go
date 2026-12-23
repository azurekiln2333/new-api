package model

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"

	"gorm.io/gorm"
)

func applyExplicitLogTextFilter(tx *gorm.DB, column string, value string) (*gorm.DB, error) {
	if value == "" {
		return tx, nil
	}
	if strings.Contains(value, "%") {
		condition, pattern, err := buildLogLikeCondition(column, value)
		if err != nil {
			return nil, err
		}
		return tx.Where(condition, pattern), nil
	}
	return tx.Where(column+" = ?", value), nil
}

// LogMatchMode selects how the usage-log text filters compare stored values.
type LogMatchMode string

const (
	// LogMatchFuzzy keeps rows whose text column contains the filter value.
	LogMatchFuzzy LogMatchMode = "fuzzy"
	// LogMatchExact compares text columns for equality, which is how the log
	// search behaved before the match mode existed.
	LogMatchExact LogMatchMode = "exact"
)

// buildLogContainsCondition builds a literal substring match for one column.
// LIKE metacharacters in the value are escaped so a search for "50%" finds that
// text instead of matching everything.
func buildLogContainsCondition(column string, value string) (string, string) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// ClickHouse LIKE escapes with a backslash and has no ESCAPE clause.
		value = strings.ReplaceAll(value, `\`, `\\`)
		value = strings.ReplaceAll(value, `%`, `\%`)
		value = strings.ReplaceAll(value, `_`, `\_`)
		return column + " LIKE ?", "%" + value + "%"
	}
	value = strings.ReplaceAll(value, "!", "!!")
	value = strings.ReplaceAll(value, "%", "!%")
	value = strings.ReplaceAll(value, "_", "!_")
	return column + " LIKE ? ESCAPE '!'", "%" + value + "%"
}

func buildLogLikeCondition(column string, value string) (string, string, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		pattern, err := sanitizeClickHouseLikePattern(value)
		if err != nil {
			return "", "", err
		}
		return column + " LIKE ?", pattern, nil
	}

	pattern, err := sanitizeLikePattern(value)
	if err != nil {
		return "", "", err
	}
	return column + " LIKE ? ESCAPE '!'", pattern, nil
}

func sanitizeClickHouseLikePattern(input string) (string, error) {
	input = strings.ReplaceAll(input, `\`, `\\`)
	input = strings.ReplaceAll(input, `_`, `\_`)

	if err := validateLikePattern(input); err != nil {
		return "", err
	}
	return input, nil
}

type Log struct {
	Id                int    `json:"id" gorm:"index:idx_created_at_id,priority:2;index:idx_user_id_id,priority:2"`
	UserId            int    `json:"user_id" gorm:"index;index:idx_user_id_id,priority:1"`
	CreatedAt         int64  `json:"created_at" gorm:"bigint;index:idx_created_at_id,priority:1;index:idx_created_at_type"`
	Type              int    `json:"type" gorm:"index:idx_created_at_type"`
	Content           string `json:"content"`
	Username          string `json:"username" gorm:"index;index:index_username_model_name,priority:2;default:''"`
	UserAvatarUrl     string `json:"user_avatar_url,omitempty" gorm:"-"`
	TokenName         string `json:"token_name" gorm:"index;default:''"`
	ModelName         string `json:"model_name" gorm:"index;index:index_username_model_name,priority:1;default:''"`
	Quota             int    `json:"quota" gorm:"default:0"`
	PromptTokens      int    `json:"prompt_tokens" gorm:"default:0"`
	CompletionTokens  int    `json:"completion_tokens" gorm:"default:0"`
	UseTime           int    `json:"use_time" gorm:"default:0"`
	IsStream          bool   `json:"is_stream"`
	ChannelId         int    `json:"channel" gorm:"index"`
	ChannelName       string `json:"channel_name" gorm:"->"`
	TokenId           int    `json:"token_id" gorm:"default:0;index"`
	Group             string `json:"group" gorm:"index"`
	Ip                string `json:"ip" gorm:"index;default:''"`
	RequestId         string `json:"request_id,omitempty" gorm:"type:varchar(64);index:idx_logs_request_id;default:''"`
	UpstreamRequestId string `json:"upstream_request_id,omitempty" gorm:"type:varchar(128);index:idx_logs_upstream_request_id;default:''"`
	Other             string `json:"other"`
}

// don't use iota, avoid change log type value
const (
	LogTypeUnknown = 0
	LogTypeTopup   = 1
	LogTypeConsume = 2
	LogTypeManage  = 3
	LogTypeSystem  = 4
	LogTypeError   = 5
	LogTypeRefund  = 6
	LogTypeLogin   = 7
)

func ensureLogRequestId(log *Log) {
	if log != nil && log.RequestId == "" {
		log.RequestId = common.NewRequestId()
	}
}

var errRequestLogWrite = errors.New("request log write failed")

func createLog(log *Log) error {
	ensureLogRequestId(log)
	return LOG_DB.Create(log).Error
}

type logRequestContextKey struct{}

// createRequestLog keeps the body out of log parameters and lists. Diagnostic
// failure must not prevent the ordinary consume/error log from being written.
func createRequestLog(c *gin.Context, log *Log, other *LogOther) error {
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = context.WithoutCancel(c.Request.Context())
	}
	ctx = context.WithValue(ctx, logRequestContextKey{}, c)
	return writeRequestLog(ctx, log, other, common.RequestContent(c))
}

// writeRequestLog adds the diagnostic node/content metadata and persists the
// log. The processing node is always the instance executing this operation; an
// async poll/settle log must never inherit the task submission node.
func writeRequestLog(ctx context.Context, log *Log, other *LogOther, snapshot *common.RequestContentSnapshot) error {
	if other == nil {
		other = NewLogOther()
	} else {
		// The relay also uses Other for plugin/report metadata. Do not add
		// internal detail links to that caller-owned value.
		copy := *other
		copy.adminInfo = copyLogOtherMap(other.adminInfo)
		other = &copy
	}
	other.SetAdmin("node_name", common.NodeName)
	ensureLogRequestId(log)
	if snapshot != nil && (snapshot.UserID != log.UserId || snapshot.RequestID != log.RequestId) {
		snapshot = nil
	}
	// Retention runs before the detail writer opens its primary write
	// transaction: the completion append below then uses a committed log row and
	// never nests a second primary write inside the outer transaction.
	retainContext, _ := ctx.Value(logRequestContextKey{}).(*gin.Context)
	stored := attemptInterceptionRetention(ctx, retainContext, log, other)
	err := WithLogRequestDetail(ctx, snapshot, func(logDB *gorm.DB, detailErr error) error {
		if snapshot != nil {
			if snapshot.SubmitNodeName != "" {
				other.SetAdmin("submit_node_name", snapshot.SubmitNodeName)
			}
			metadata := requestContentLogLink{RequestContentMetadata: common.RequestContentMetadata{
				Status: snapshot.Status, CapturedBytes: snapshot.CapturedBytes, Truncated: snapshot.Truncated,
			}}
			switch {
			case detailErr != nil:
				metadata.Status = common.RequestContentStatusStorageFail
			case requestContentShouldExist(snapshot):
				metadata.Ref = snapshot.Ref
				metadata.LinkID, _ = logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
			}
			other.SetAdmin("request_content", metadata)
		}
		log.Other = other.JSONString()
		// Do not echo a parameterized driver's SQL or payload in process logs.
		if err := logDB.Create(log).Error; err != nil {
			return errRequestLogWrite
		}
		return nil
	})
	if err != nil {
		return err
	}
	if stored && log.Id > 0 {
		if err := CompleteInterceptionLog(ctx, log); err != nil {
			logger.LogError(ctx, common.LogText("interception log completion failed: %s", err.Error()))
		}
	}
	return nil
}

func clickHouseLogOrder(prefix string) string {
	return prefix + "created_at desc, " + prefix + "request_id desc"
}

func assignDisplayLogIds(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].Id = startIdx + i + 1
	}
}

func formatUserLogs(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].ChannelName = ""
		logs[i].Other = formatLogOtherJSON(logs[i].Other, logOtherVisibilityUser)
	}
	assignDisplayLogIds(logs, startIdx)
}

// FormatAdminLogs removes root-only diagnostics while retaining operational
// admin_info. Root callers must not pass their results through this formatter.
func FormatAdminLogs(logs []*Log) {
	for i := range logs {
		logs[i].Other = formatLogOtherJSON(logs[i].Other, logOtherVisibilityAdmin)
	}
}

// FormatRootLogs normalizes legacy metadata into the current scoped shape
// without removing root-only diagnostics.
func FormatRootLogs(logs []*Log) {
	for i := range logs {
		logs[i].Other = formatLogOtherJSON(logs[i].Other, logOtherVisibilityRoot)
	}
}

func GetLogByTokenId(tokenId int) (logs []*Log, err error) {
	order := "id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	err = LOG_DB.Model(&Log{}).Where("token_id = ?", tokenId).Order(order).Limit(common.MaxRecentItems).Find(&logs).Error
	formatUserLogs(logs, 0)
	return logs, err
}

func RecordLog(userId int, logType int, content *common.Message) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(userId, false)
	other := NewLogOther()
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      logType,
		Content:   other.setContent([]*common.Message{content}),
		Other:     other.JSONString(),
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordLogWithAdminInfo stores operator metadata under other.admin_info and
// an optional, user-visible operation descriptor under other.op for localization.
func RecordLogWithAdminInfo(userId int, logType int, content string, adminInfo *AuditAdminInfo, operation *AuditOperation, request ...*gin.Context) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(userId, false)
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      logType,
		Content:   content,
	}
	if logType == LogTypeManage {
		var c *gin.Context
		if len(request) > 0 {
			c = request[0]
		}
		actorRole := 0
		if c != nil {
			actorRole = c.GetInt("role")
		}
		RecordAuditLog(c, AuditLog{UserId: userId, Username: username, ActorRole: actorRole, Category: AuditCategoryOperation, Content: content, Other: AuditOther{AdminInfo: adminInfo, Op: operation}, Success: true})
		return
	}
	if len(request) > 0 && request[0] != nil {
		log.RequestId = request[0].GetString(common.RequestIdKey)
	}
	if adminInfo != nil || operation != nil {
		data, err := common.Marshal(AuditOther{AdminInfo: adminInfo, Op: operation})
		if err != nil {
			common.SysError(common.LogText("failed to encode log admin info: %s", err.Error()))
			return
		}
		log.Other = string(data)
	}
	if err := createLog(log); err != nil {
		common.SysLog(common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordLoginLog writes new login events to the independent audit table.
// username 由调用方传入（登录流程已持有用户对象），避免额外的数据库查询。
// content 为英文兜底文本（用于导出）；action+params 供前端本地化渲染。
// other 包含 login_method、user_agent 等结构化信息。
func RecordLoginLog(userId, actorRole int, username string, content string, ip string, action string, params map[string]any, other AuditOther, request ...*gin.Context) {
	other.Op = &AuditOperation{Action: action, Params: params}
	var c *gin.Context
	if len(request) > 0 {
		c = request[0]
	}
	RecordAuditLog(c, AuditLog{UserId: userId, Username: username, ActorRole: actorRole, Category: AuditCategoryLogin, Action: action, Content: content, Ip: ip, Other: other, Success: true})
}

// RecordOperationAuditLog writes new operation/security events to the audit table.
// logUserId 为日志归属者，管理审计日志应归属实际操作者；目标资源/用户放入
// action params。username 内部按 logUserId 查询。content 为英文兜底文本（供导出使用）。
// action+params 写入 Other.op，供前端本地化渲染（普通用户可见，不含敏感信息）。
// adminInfo 存放操作者身份（写入 Other.admin_info，普通用户查询时剥离）；
// auditInfo 存放路由/方法/结果等中间件兜底信息（写入 Other.audit_info，普通用户查询时剥离）。
func RecordOperationAuditLog(logUserId, actorRole int, content string, ip string, action string, params map[string]any, adminInfo *AuditAdminInfo, auditInfo *AuditRequestInfo, request ...*gin.Context) {
	username, _ := GetUsernameById(logUserId, false)
	other := AuditOther{
		Op:        &AuditOperation{Action: action, Params: params},
		AdminInfo: adminInfo,
		AuditInfo: auditInfo,
	}
	var c *gin.Context
	if len(request) > 0 {
		c = request[0]
	}
	category := AuditCategoryOperation
	if adminInfo == nil {
		category = AuditCategorySecurity
	}
	status, success := 200, true
	if auditInfo != nil {
		status = auditInfo.Status
		success = auditInfo.Success
	}
	RecordAuditLog(c, AuditLog{UserId: logUserId, Username: username, ActorRole: actorRole, Category: category, Action: action, Content: content, Ip: ip, Status: status, Success: success, Other: other})
}

func RecordTopupLog(userId int, content *common.Message, callerIp string, paymentMethod string, callbackPaymentMethod string) {
	username, _ := GetUsernameById(userId, false)
	other := NewLogOther()
	other.MergeAdmin(map[string]any{
		"server_ip":               common.GetIp(),
		"node_name":               common.NodeName,
		"caller_ip":               callerIp,
		"payment_method":          paymentMethod,
		"callback_payment_method": callbackPaymentMethod,
		"version":                 common.Version,
	})
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      LogTypeTopup,
		Content:   other.setContent([]*common.Message{content}),
		Ip:        callerIp,
		Other:     other.JSONString(),
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record topup log: %s", err.Error()))
	}
}

func RecordErrorLog(c *gin.Context, userId int, channelId int, modelName string, tokenName string, content string, tokenId int, useTimeSeconds int,
	isStream bool, group string, other *LogOther) {
	logger.LogInfo(c, common.LogText("record error log: userId=%d, channelId=%d, modelName=%s, tokenName=%s, content=%s", userId, channelId, modelName, tokenName, common.LocalLogPreview(content)))
	username := c.GetString("username")
	requestId := c.GetString(common.RequestIdKey)
	upstreamRequestId := c.GetString(common.UpstreamRequestIdKey)
	otherStr := other.JSONString()
	// The client IP is a site-wide decision. This global snapshot is the only
	// switch; a user's own preference cannot turn recording back on or off.
	ip := ""
	if operation_setting.RecordIPEnabled() {
		ip = c.ClientIP()
	}
	log := &Log{
		UserId:            userId,
		Username:          username,
		CreatedAt:         common.GetTimestamp(),
		Type:              LogTypeError,
		Content:           content,
		PromptTokens:      0,
		CompletionTokens:  0,
		TokenName:         tokenName,
		ModelName:         modelName,
		Quota:             0,
		ChannelId:         channelId,
		TokenId:           tokenId,
		UseTime:           useTimeSeconds,
		IsStream:          isStream,
		Group:             group,
		Ip:                ip,
		RequestId:         requestId,
		UpstreamRequestId: upstreamRequestId,
		Other:             otherStr,
	}
	err := createRequestLog(c, log, other)
	if err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
}

type RecordConsumeLogParams struct {
	UsageReport      *UsageSourceReport `json:"-"`
	ChannelId        int                `json:"channel_id"`
	PromptTokens     int                `json:"prompt_tokens"`
	CompletionTokens int                `json:"completion_tokens"`
	ModelName        string             `json:"model_name"`
	TokenName        string             `json:"token_name"`
	Quota            int                `json:"quota"`
	Content          []*common.Message  `json:"content"`
	TokenId          int                `json:"token_id"`
	UseTimeSeconds   int                `json:"use_time_seconds"`
	IsStream         bool               `json:"is_stream"`
	Group            string             `json:"group"`
	Other            *LogOther          `json:"other"`
}

func RecordConsumeLog(c *gin.Context, userId int, params RecordConsumeLogParams) {
	// Request plugin report hooks read what the request settled, whether or
	// not consume logs are kept.
	common.SetContextKey(c, constant.ContextKeyConsumeLog, &params)
	if !common.LogConsumeEnabled {
		if params.Other != nil {
			if steps, ok := params.Other.adminInfo["request_plugins"]; ok {
				RetainInterceptionWithoutLog(c, LogTypeConsume, params.ModelName, params.ChannelId, steps)
			}
		}
		return
	}
	logger.LogInfo(c, common.LogText("record consume log: userId=%d, params=%s", userId, common.GetJsonString(params)))
	username := c.GetString("username")
	requestId := c.GetString(common.RequestIdKey)
	upstreamRequestId := c.GetString(common.UpstreamRequestIdKey)
	createdAt := common.GetTimestamp()
	other := params.Other
	content := other.setContent(params.Content)
	otherStr := other.JSONString()
	// Same site-wide IP decision as error logs; no per-user override.
	ip := ""
	if operation_setting.RecordIPEnabled() {
		ip = c.ClientIP()
	}
	log := &Log{
		UserId:            userId,
		Username:          username,
		CreatedAt:         createdAt,
		Type:              LogTypeConsume,
		Content:           content,
		PromptTokens:      params.PromptTokens,
		CompletionTokens:  params.CompletionTokens,
		TokenName:         params.TokenName,
		ModelName:         params.ModelName,
		Quota:             params.Quota,
		ChannelId:         params.ChannelId,
		TokenId:           params.TokenId,
		UseTime:           params.UseTimeSeconds,
		IsStream:          params.IsStream,
		Group:             params.Group,
		Ip:                ip,
		RequestId:         requestId,
		UpstreamRequestId: upstreamRequestId,
		Other:             otherStr,
	}
	if params.UsageReport != nil {
		bound, bindErr := bindUsageSourceReport(log, other, params.UsageReport)
		if bindErr != nil {
			logger.LogError(c, common.LogText("usage statistics persistence failed: stage=%s", "consume_log_link"))
		} else {
			other = bound
			createdAt, username = log.CreatedAt, log.Username
		}
	}
	err := createRequestLog(c, log, other)
	if err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
	// Keep the legacy writer active until an explicit lineage fence is
	// installed. This preserves the old dashboard during rolling rollout while
	// the durable fact is captured independently. After the fence, fail closed
	// if its state cannot be read; adding an unbounded legacy row then could
	// overlap the attested baseline.
	legacyWriterAllowed := false
	if common.DataExportEnabled {
		var fenceErr error
		legacyWriterAllowed, fenceErr = LegacyQuotaDataWriterAllowed(context.Background())
		if fenceErr != nil {
			logger.LogError(c, common.LogText("usage statistics persistence failed: stage=%s", "legacy_writer_fence"))
		}
	}
	if legacyWriterAllowed && params.UsageReport != nil {
		if err := mirrorUsageLegacyReport(context.Background(), params.UsageReport); err != nil {
			logger.LogError(c, common.LogText("usage statistics persistence failed: stage=%s", "legacy_ownership"))
		}
		return
	}
	if legacyWriterAllowed {
		var cacheReadTokens, cacheCreationTokens int
		tokenUsed := params.PromptTokens + params.CompletionTokens
		if other != nil {
			cacheReadTokens, _ = other.public["cache_tokens"].(int)
			// The settlement path already normalizes the cache creation total.
			// Do not add the 5m/1h breakdown again or infer tokens from prices.
			cacheCreationTokens, _ = other.public["cache_write_tokens"].(int)
			// Anthropic prompt tokens exclude both cache categories. OpenAI
			// prompt tokens already include them, including converted responses.
			// Use settlement semantics, never the model name or request endpoint.
			if other.public["usage_semantic"] == "anthropic" {
				tokenUsed += max(0, cacheReadTokens) + max(0, cacheCreationTokens)
			}
		}
		LogQuotaData(QuotaDataLogParams{
			UserID:              userId,
			Username:            username,
			ModelName:           params.ModelName,
			Quota:               params.Quota,
			CreatedAt:           createdAt,
			TokenUsed:           tokenUsed,
			CacheReadTokens:     int64(cacheReadTokens),
			CacheCreationTokens: int64(cacheCreationTokens),
			UseGroup:            params.Group,
			TokenID:             params.TokenId,
			ChannelID:           params.ChannelId,
			NodeName:            common.NodeName,
		})
	}
}

type RecordTaskBillingLogParams struct {
	UsageReport    *UsageSourceReport
	UserId         int
	LogType        int
	Content        []*common.Message
	ChannelId      int
	ModelName      string
	Quota          int
	TokenId        int
	Group          string
	Other          *LogOther
	NodeName       string // 任务发起节点；为空时回退当前节点
	RequestID      string
	RequestContent *TaskRequestContent
}

func RecordTaskBillingLog(params RecordTaskBillingLogParams) {
	if params.LogType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(params.UserId, false)
	tokenName := ""
	if params.TokenId > 0 {
		if token, err := GetTokenById(params.TokenId); err == nil {
			tokenName = token.Name
		}
	}
	createdAt := common.GetTimestamp()
	other := params.Other
	log := &Log{
		UserId:    params.UserId,
		Username:  username,
		CreatedAt: createdAt,
		Type:      params.LogType,
		Content:   other.setContent(params.Content),
		TokenName: tokenName,
		ModelName: params.ModelName,
		Quota:     params.Quota,
		ChannelId: params.ChannelId,
		TokenId:   params.TokenId,
		Group:     params.Group,
		RequestId: params.RequestID,
		Other:     other.JSONString(),
	}
	if params.UsageReport != nil {
		bound, bindErr := bindUsageSourceReport(log, other, params.UsageReport)
		if bindErr != nil {
			common.SysError(common.LogText("usage statistics persistence failed: stage=%s", "task_log_link"))
		} else {
			other = bound
			createdAt, username = log.CreatedAt, log.Username
		}
	}
	snapshot := params.RequestContent.Snapshot(params.UserId)
	if log.RequestId == "" && snapshot != nil {
		log.RequestId = snapshot.RequestID
	}
	err := writeRequestLog(context.Background(), log, other, snapshot)
	if err != nil {
		common.SysLog(common.LogText("failed to record task billing log: %s", err.Error()))
	}
	legacyWriterAllowed := false
	if params.LogType == LogTypeConsume && common.DataExportEnabled {
		var fenceErr error
		legacyWriterAllowed, fenceErr = LegacyQuotaDataWriterAllowed(context.Background())
		if fenceErr != nil {
			common.SysError(common.LogText("usage statistics persistence failed: stage=%s", "legacy_writer_fence"))
		}
	}
	if legacyWriterAllowed && params.UsageReport != nil {
		if err := mirrorUsageLegacyReport(context.Background(), params.UsageReport); err != nil {
			common.SysError(common.LogText("usage statistics persistence failed: stage=%s", "legacy_ownership"))
		}
		return
	}
	if legacyWriterAllowed {
		nodeName := params.NodeName
		if nodeName == "" {
			nodeName = common.NodeName
		}
		LogQuotaData(QuotaDataLogParams{
			UserID:    params.UserId,
			Username:  username,
			ModelName: params.ModelName,
			Quota:     params.Quota,
			CreatedAt: createdAt,
			UseGroup:  params.Group,
			TokenID:   params.TokenId,
			ChannelID: params.ChannelId,
			NodeName:  nodeName,
		})
	}
}

// LogUserScope chooses which users' rows are visible in an administrator log view.
type LogUserScope string

const (
	LogUserScopeAll    LogUserScope = "all"
	LogUserScopeSelf   LogUserScope = "self"
	LogUserScopeOthers LogUserScope = "others"
)

var errInvalidLogUserScope = errors.New("invalid usage log user scope")

// LogFilter is the usage-log search shared by the log list, the log export and
// the log statistics. Username and Channel are administrator filters. UserId
// scopes a self endpoint to its authenticated owner. UserScope/ScopeUserId are
// only populated by an administrator handler from that authenticated context.
type LogFilter struct {
	UserId            int
	UserScope         LogUserScope
	ScopeUserId       int
	Type              int
	StartTimestamp    int64
	EndTimestamp      int64
	ModelName         string
	Username          string
	TokenName         string
	Channel           int
	Group             string
	RequestId         string
	UpstreamRequestId string
	MatchMode         LogMatchMode
	// AuditFilter narrows administrator log queries to a security audit
	// outcome recorded under other.admin_info.request_plugins. It is refused
	// on self scopes; the self log handlers never set it.
	AuditFilter LogAuditFilter
	// AuditVisible is set by an administrator handler so an audit-filtered
	// query reads other.admin_info, which self log queries never see.
	AuditVisible bool
}

// logTextFilter is one text column the search filters on. legacyPattern keeps
// the historical exact-mode rule where a % in the model or username field is a
// wildcard pattern instead of literal text. identifier marks a column that
// stores a unique request id, so a complete id can be matched by equality on
// its B-Tree index instead of a leading-wildcard LIKE.
type logTextFilter struct {
	column        string
	value         string
	legacyPattern bool
	identifier    bool
}

func (f LogFilter) textFilters() []logTextFilter {
	return []logTextFilter{
		{column: "logs.model_name", value: f.ModelName, legacyPattern: true},
		{column: "logs.username", value: f.Username, legacyPattern: true},
		{column: "logs.token_name", value: f.TokenName},
		{column: "logs.request_id", value: f.RequestId, identifier: true},
		{column: "logs.upstream_request_id", value: f.UpstreamRequestId, identifier: true},
		{column: "logs." + logGroupCol, value: f.Group},
	}
}

// isStoredLogIdentifier reports whether value is already a whole stored request
// id. It is one indexed equality probe, so a caller pasting a complete id
// filters by equality and keeps the B-Tree index; only a fragment falls back to
// the contained LIKE, which no B-Tree can serve.
func isStoredLogIdentifier(tx *gorm.DB, column string, value string) (bool, error) {
	var id int
	result := tx.Session(&gorm.Session{NewDB: true}).Model(&Log{}).
		Where(column+" = ?", value).Limit(1).Pluck("id", &id)
	return id != 0, result.Error
}

func (f LogFilter) apply(tx *gorm.DB) (*gorm.DB, error) {
	var err error
	if f.UserScope != "" {
		switch f.UserScope {
		case LogUserScopeAll:
		case LogUserScopeSelf, LogUserScopeOthers:
			if f.ScopeUserId <= 0 {
				return nil, errInvalidLogUserScope
			}
		default:
			return nil, errInvalidLogUserScope
		}
	} else if f.ScopeUserId != 0 {
		return nil, errInvalidLogUserScope
	}
	if f.UserId != 0 {
		tx = tx.Where("logs.user_id = ?", f.UserId)
	}
	if f.ScopeUserId > 0 {
		switch f.UserScope {
		case LogUserScopeSelf:
			tx = tx.Where("logs.user_id = ?", f.ScopeUserId)
		case LogUserScopeOthers:
			tx = tx.Where("logs.user_id <> ?", f.ScopeUserId)
		}
	}
	if f.Type != LogTypeUnknown {
		tx = tx.Where("logs.type = ?", f.Type)
	}
	for _, textFilter := range f.textFilters() {
		if textFilter.value == "" {
			continue
		}
		if f.MatchMode != LogMatchExact {
			// A complete request id is an index seek; a fragment still needs
			// the contained LIKE, which no B-Tree can serve.
			if textFilter.identifier {
				wholeID, err := isStoredLogIdentifier(tx, textFilter.column, textFilter.value)
				if err != nil {
					return nil, err
				}
				if wholeID {
					tx = tx.Where(textFilter.column+" = ?", textFilter.value)
					continue
				}
			}
			condition, pattern := buildLogContainsCondition(textFilter.column, textFilter.value)
			tx = tx.Where(condition, pattern)
			continue
		}
		if textFilter.legacyPattern {
			if tx, err = applyExplicitLogTextFilter(tx, textFilter.column, textFilter.value); err != nil {
				return nil, err
			}
			continue
		}
		tx = tx.Where(textFilter.column+" = ?", textFilter.value)
	}
	if f.StartTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", f.StartTimestamp)
	}
	if f.EndTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", f.EndTimestamp)
	}
	if f.Channel != 0 {
		tx = tx.Where("logs.channel_id = ?", f.Channel)
	}
	if f.AuditFilter != LogAuditFilterNone && !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		if !f.AuditVisible {
			return nil, errInvalidLogAuditFilter
		}
		if tx, err = f.applyAuditFilter(tx); err != nil {
			return nil, err
		}
	}
	return tx, nil
}

// streamAuditLogs streams every log whose stored administrator steps show the
// selected outcome, newest first, with the same role projection as
// StreamAllLogs. The rows come from one ordered query read row by row (the
// shared streamLogs), so an export never holds the whole result in memory and
// a concurrent insert or delete cannot shift a later page and repeat or skip a
// row.
func streamAuditLogs(ctx context.Context, tx *gorm.DB, filter LogAuditFilter, role int, fn func(*Log) error) error {
	visibility := logOtherVisibilityAdmin
	if role >= common.RoleRootUser {
		visibility = logOtherVisibilityRoot
	}
	// Channel names are resolved before the ordered scan opens its cursor. With
	// the memory cache off and the main and log databases sharing one pooled
	// connection capped at one connection, looking a channel up inside the row
	// loop would wait for the connection the open cursor holds. The names come
	// from the main database's channel table under the request context: no
	// historical log row (NULL channel ids included) is read for this, and no
	// id list grows with the history. With the cache on, each row still
	// resolves its channel from the cache.
	channelNames := make(map[int]string)
	if !common.MemoryCacheEnabled {
		var channels []*Channel
		if err := DB.WithContext(ctx).Select("id", "name").Find(&channels).Error; err != nil {
			return err
		}
		channelNames = make(map[int]string, len(channels))
		for _, channel := range channels {
			channelNames[channel.Id] = channel.Name
		}
	}
	return streamLogs(tx, "logs.created_at desc, logs.id desc", func(log *Log) error {
		if !log.MatchesAuditFilter(filter) {
			return nil
		}
		if log.ChannelId != 0 {
			if common.MemoryCacheEnabled {
				if channel, err := CacheGetChannel(log.ChannelId); err == nil {
					log.ChannelName = channel.Name
				}
			} else {
				log.ChannelName = channelNames[log.ChannelId]
			}
		}
		log.Other = formatLogOtherJSON(log.Other, visibility)
		return fn(log)
	})
}

// collectAuditLogs counts every row matching the audit filter and returns the
// requested page, newest first, with an empty slice when nothing matches. It
// reads one ordered query row by row through streamLogs, so pages and the
// total describe the same result set even while rows are being written; the
// total counts matching rows past the requested page.
func collectAuditLogs(tx *gorm.DB, filter LogAuditFilter, startIdx int, num int) (logs []*Log, total int64, err error) {
	logs = make([]*Log, 0)
	err = streamLogs(tx, "logs.created_at desc, logs.id desc", func(row *Log) error {
		if !row.MatchesAuditFilter(filter) {
			return nil
		}
		if total >= int64(startIdx) && total < int64(startIdx+num) {
			logs = append(logs, row)
		}
		total++
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return logs, total, nil
}

func GetAllLogs(filter LogFilter, startIdx int, num int) (logs []*Log, total int64, err error) {
	tx, err := filter.apply(LOG_DB)
	if err != nil {
		return nil, 0, err
	}
	order := "logs.created_at desc, logs.id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("logs.")
	}
	if filter.AuditFilter != LogAuditFilterNone {
		// The database precheck only narrows the candidates; the exact outcome
		// is in the JSON steps, so the whole filtered set is counted and the
		// requested page is cut in Go.
		logs, total, err = collectAuditLogs(tx, filter.AuditFilter, startIdx, num)
		if err != nil {
			return nil, 0, err
		}
	} else {
		// The page is read on a clone so the filtered query keeps no page
		// window for the count below. When the page requested a full window
		// and the previous rows already fill part of it, the rows beyond the
		// page are unknown, so the count is still needed; only a short page
		// proves the total on its own. Either way a COUNT that runs is bounded
		// by logSearchCountLimit so a huge unfiltered table never aggregates
		// every stored row.
		err = findLogPage(tx, order, startIdx, num, &logs)
		if err != nil {
			return nil, 0, err
		}
		if startIdx == 0 && len(logs) < num {
			total = int64(len(logs))
		} else {
			total, _, err = countBoundedLogRows(tx, startIdx+num)
			if err != nil {
				return nil, 0, err
			}
		}
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		assignDisplayLogIds(logs, startIdx)
	}

	channelIds := types.NewSet[int]()
	for _, log := range logs {
		if log.ChannelId != 0 {
			channelIds.Add(log.ChannelId)
		}
	}

	if channelIds.Len() > 0 {
		var channels []struct {
			Id   int    `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		if common.MemoryCacheEnabled {
			// Cache get channel
			for _, channelId := range channelIds.Items() {
				if cacheChannel, err := CacheGetChannel(channelId); err == nil {
					channels = append(channels, struct {
						Id   int    `gorm:"column:id"`
						Name string `gorm:"column:name"`
					}{
						Id:   channelId,
						Name: cacheChannel.Name,
					})
				}
			}
		} else {
			// Bulk query channels from DB
			if err = DB.Table("channels").Select("id, name").Where("id IN ?", channelIds.Items()).Find(&channels).Error; err != nil {
				return logs, total, err
			}
		}
		channelMap := make(map[int]string, len(channels))
		for _, channel := range channels {
			channelMap[channel.Id] = channel.Name
		}
		for i := range logs {
			logs[i].ChannelName = channelMap[logs[i].ChannelId]
		}
	}

	hydrateLogUserAvatars(logs)

	return logs, total, err
}

func hydrateLogUserAvatars(logs []*Log) {
	if len(logs) == 0 || DB == nil {
		return
	}
	userIds := types.NewSet[int]()
	for _, log := range logs {
		if log.UserId > 0 {
			userIds.Add(log.UserId)
		}
	}
	if userIds.Len() == 0 {
		return
	}
	var users []struct {
		Id      int    `gorm:"column:id"`
		Setting string `gorm:"column:setting"`
	}
	if err := DB.Unscoped().Table("users").Select("id, setting").Where("id IN ? AND setting != ''", userIds.Items()).Find(&users).Error; err != nil {
		return
	}
	avatarMap := make(map[int]string, len(users))
	for _, u := range users {
		var setting dto.UserSetting
		if common.UnmarshalJsonStr(u.Setting, &setting) == nil && setting.AvatarUrl != "" {
			avatarMap[u.Id] = setting.AvatarUrl
		}
	}
	for i := range logs {
		if avatar := avatarMap[logs[i].UserId]; avatar != "" {
			logs[i].UserAvatarUrl = avatar
		}
	}
}

const logSearchCountLimit = 10000

// countBoundedLogRows returns how many matching logs exist, capped at at least
// windowEnd (never below logSearchCountLimit). The bound is pushed into a
// subquery so the database stops scanning once the cap is reached instead of
// aggregating an unbounded table; a count above the cap is reported as the cap
// and reported as capped. Filtered predicates (for example a whole request id
// matched by equality) keep their own index access inside the subquery.
func countBoundedLogRows(tx *gorm.DB, windowEnd int) (total int64, capped bool, err error) {
	limit := logSearchCountLimit
	if windowEnd > limit {
		limit = windowEnd
	}
	bounded := tx.Session(&gorm.Session{}).Model(&Log{}).
		Select("1").Limit(limit + 1)
	if err := LOG_DB.Table("(?) AS bounded_logs", bounded).Count(&total).Error; err != nil {
		return 0, false, err
	}
	if total > int64(limit) {
		return int64(limit), true, nil
	}
	return total, false, nil
}

func GetUserLogs(userId int, filter LogFilter, startIdx int, num int) (logs []*Log, total int64, err error) {
	filter.UserId = userId
	tx, err := filter.apply(LOG_DB)
	if err != nil {
		return nil, 0, err
	}
	order := "logs.id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("logs.")
	}
	err = findLogPage(tx, order, startIdx, num, &logs)
	if err != nil {
		common.SysError(common.LogText("failed to search user logs: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to query logs")
	}
	// A short first page or an empty page proves the total on its own; any
	// other page runs the same bounded subquery count as the admin list, so a
	// huge table is never aggregated in full and a past-the-end page still
	// reports the real total instead of counting a LIMIT-wrapped scan.
	if startIdx == 0 && len(logs) < num {
		total = int64(len(logs))
	} else {
		total, _, err = countBoundedLogRows(tx, startIdx+num)
		if err != nil {
			common.SysError(common.LogText("failed to count user logs: %s", err.Error()))
			return nil, 0, common.NewMessage("Failed to query logs")
		}
	}

	formatUserLogs(logs, startIdx)
	hydrateLogUserAvatars(logs)
	return logs, total, err
}

// findLogPage reads one page of logs ordered by order.
//
// Relational stores hold large other/content payloads inline (TOAST on
// PostgreSQL), so a plain SELECT ... OFFSET ... reads every skipped and every
// returned row's payload just to drop or sort it. The delayed join first seeks
// the page's primary keys through the order index, then loads full rows by
// primary key and restores the requested order; each page row is read once,
// and rows outside the page are never loaded. ClickHouse keeps its single
// ordered query.
func findLogPage(tx *gorm.DB, order string, startIdx int, num int, logs *[]*Log) error {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return tx.Order(order).Limit(num).Offset(startIdx).Find(logs).Error
	}
	var ids []int
	// The column is qualified because the filtered session may carry a JOIN;
	// an unqualified id would be an ambiguous reference there.
	if err := tx.Session(&gorm.Session{}).Model(&Log{}).Order(order).Limit(num).Offset(startIdx).Pluck("logs.id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	// The id list is already the exact page, so the row query starts from a
	// clean statement: re-running the filtered predicates (LIKE, JOIN, audit
	// text match) would scan the expensive condition a second time for nothing.
	// orderLogsByIDs restores the requested order, so no ORDER BY is needed.
	var rows []*Log
	if err := tx.Session(&gorm.Session{NewDB: true}).Model(&Log{}).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return err
	}
	*logs = orderLogsByIDs(rows, ids)
	return nil
}

func orderLogsByIDs(rows []*Log, ids []int) []*Log {
	ordered := make([]*Log, 0, len(rows))
	byID := make(map[int]*Log, len(rows))
	for _, row := range rows {
		byID[row.Id] = row
	}
	for _, id := range ids {
		if row := byID[id]; row != nil {
			ordered = append(ordered, row)
		}
	}
	return ordered
}

// StreamAllLogs calls fn with each log matching filter, newest first, as an
// administrator with role sees it. Rows are read one at a time, so an export
// never holds the whole result in memory.
func StreamAllLogs(ctx context.Context, filter LogFilter, role int, fn func(*Log) error) error {
	tx, err := filter.apply(LOG_DB.WithContext(ctx))
	if err != nil {
		return err
	}
	// StreamAllLogs is for administrator exports; the audit filter it carries
	// scans for matches before projecting rows, so the root projection sees
	// the same rows. A self export never sets the filter.
	visibility := logOtherVisibilityAdmin
	if role >= common.RoleRootUser {
		visibility = logOtherVisibilityRoot
	}
	if filter.AuditFilter != LogAuditFilterNone {
		if !filter.AuditVisible {
			return errInvalidLogAuditFilter
		}
		// The filter reads the stored steps before the role projection trims
		// them, so rows are matched first and then projected for the caller.
		return streamAuditLogs(ctx, tx, filter.AuditFilter, role, fn)
	}
	channelNames := make(map[int]string)
	return streamLogs(tx, "logs.created_at desc, logs.id desc", func(log *Log) error {
		if log.ChannelId != 0 {
			name, ok := channelNames[log.ChannelId]
			if !ok {
				if channel, err := CacheGetChannel(log.ChannelId); err == nil {
					name = channel.Name
				}
				channelNames[log.ChannelId] = name
			}
			log.ChannelName = name
		}
		log.Other = formatLogOtherJSON(log.Other, visibility)
		return fn(log)
	})
}

// StreamUserLogs is StreamAllLogs for one user's own logs, shaped like the
// user log list.
func StreamUserLogs(ctx context.Context, userId int, filter LogFilter, fn func(*Log) error) error {
	filter.UserId = userId
	tx, err := filter.apply(LOG_DB.WithContext(ctx))
	if err != nil {
		return err
	}
	count := 0
	return streamLogs(tx, "logs.id desc", func(log *Log) error {
		count++
		log.Id = count
		log.ChannelName = ""
		log.Other = formatLogOtherJSON(log.Other, logOtherVisibilityUser)
		return fn(log)
	})
}

func streamLogs(tx *gorm.DB, order string, fn func(*Log) error) error {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("logs.")
	}
	rows, err := tx.Model(&Log{}).Order(order).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var log Log
		if err := LOG_DB.ScanRows(rows, &log); err != nil {
			return err
		}
		if err := fn(&log); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Stat is the durable usage summary behind the log header cards. CacheReadTokens
// and InputTokens feed the cache hit rate card; InputTokens includes Anthropic
// cache reads and writes, which its prompt token count excludes. When
// CacheUsageUnknown is true, API responses must expose both cache fields as null.
type Stat struct {
	Quota             int   `json:"quota"`
	Rpm               int   `json:"rpm"`
	Tpm               int   `json:"tpm"`
	CacheReadTokens   int64 `json:"cache_read_tokens"`
	InputTokens       int64 `json:"input_tokens"`
	CacheUsageUnknown bool  `json:"-"`
}

// SumUsedQuota delegates observed business totals to durable primary statistics,
// even before historical activation. Callers must retain coverage metadata.
// Retained-row lists, counts and exports continue using LOG_DB and LogFilter.
func SumUsedQuota(filter LogFilter) (Stat, error) {
	return SumUsageEventQuota(context.Background(), filter)
}

func CountOldLog(ctx context.Context, targetTimestamp int64) (int64, error) {
	var total int64
	if err := LOG_DB.WithContext(ctx).Model(&Log{}).Where("created_at < ?", targetTimestamp).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

func DeleteOldLogBatch(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	if ctx == nil || LOG_DB == nil || targetTimestamp <= 0 {
		return 0, ErrUsageEventInvalid
	}
	if limit <= 0 {
		limit = 100
	}
	if nil != ctx.Err() {
		return 0, ctx.Err()
	}
	// Even a perfectly linked fact cannot replace a log while serving readers
	// still depend on that log. The immutable cutover marker is necessary in
	// addition to row-local ready/applied payload proof, never Complete history.
	installed, err := UsageReadLineageInstalled(ctx)
	if err != nil {
		return 0, err
	}
	// Archived hourly totals are the only proof left once the usage_events
	// detail row has been folded into usage_event_archive_hours.
	boundary, err := GetUsageArchiveRawBoundary(ctx)
	if err != nil {
		return 0, err
	}

	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// A retained multiset checkpoint does not fence late writes while a
		// broad ClickHouse mutation runs. Keep application deletion closed
		// until that source-owner fence is implemented. Native TTL remains
		// a separate operator responsibility.
		return 0, ErrUsageStatisticsNotReady
	}

	// DELETE LIMIT is ignored by PostgreSQL. Materialize only one bounded page
	// of IDs first; this also avoids MySQL's LIMIT-in-IN-subquery restriction.
	// An unprovable row is skipped and counted, never returned as a whole-page
	// error: a blocked oldest row must not stop the deletable rows behind it.
	var deleted int64
	var skippedRows int64
	err = LOG_DB.WithContext(ctx).Transaction(func(sourceTx *gorm.DB) error {
		if sourceTx.Dialector.Name() == "sqlite" {
			if err := sourceTx.Model(&Log{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		proofDB := DB.WithContext(ctx)
		if LOG_DB == DB {
			proofDB = sourceTx
		}
		verifiedIDs, skipped, err := verifiedOldLogIDs(sourceTx, proofDB, targetTimestamp, limit, installed, boundary)
		if err != nil {
			return err
		}
		skippedRows = skipped
		if len(verifiedIDs) == 0 {
			return nil
		}
		result := sourceTx.Where("id IN ? AND created_at < ?", verifiedIDs, targetTimestamp).Delete(&Log{})
		deleted = result.RowsAffected
		return result.Error
	})
	if err != nil {
		return 0, err
	}
	logSkippedOldLogRows.Store(skippedRows)
	if deleted > 0 {
		reclaimRequestContentAfterLogDeletion(ctx, targetTimestamp)
	}
	return deleted, nil
}

// verifiedOldLogIDs walks the oldest rows below the cutoff until it has
// accumulated limit deletable IDs or exhausted the candidates. Unprovable
// billing rows are skipped rather than failing the page.
func verifiedOldLogIDs(sourceTx, proofDB *gorm.DB, targetTimestamp int64, limit int, installed bool, boundary int64) ([]int, int64, error) {
	verifiedIDs := make([]int, 0, min(limit, 100))
	var skipped int64
	var cursorCreatedAt int64
	var cursorID int
	for page := 0; page < maxOldLogVerificationPages && len(verifiedIDs) < limit; page++ {
		query := lockForUpdateLogDB(sourceTx).Select("id", "user_id", "created_at", "type", "username", "token_name", "model_name", "quota", "prompt_tokens", "completion_tokens", "channel_id", "token_id", "group", "request_id", "upstream_request_id", "other").
			Where("created_at < ?", targetTimestamp)
		if page > 0 {
			query = query.Where("(created_at > ? OR (created_at = ? AND id > ?))", cursorCreatedAt, cursorCreatedAt, cursorID)
		}
		var candidates []Log
		if err := query.Order("created_at, id").Limit(min(limit, 100)).Find(&candidates).Error; err != nil {
			return nil, 0, err
		}
		if len(candidates) == 0 {
			break
		}
		for _, candidate := range candidates {
			if candidate.Type == LogTypeConsume || candidate.Type == LogTypeRefund {
				if !installed {
					skipped++
					continue // serving legacy readers still require this numeric row
				}
				if err := verifyUsageLogDeletion(proofDB, candidate); err != nil {
					if errors.Is(err, ErrUsageStatisticsNotReady) {
						// The detail row may already be folded into the archived hourly
						// totals; keep the row unless that archive covers its hour.
						if logArchivedUsageProofCovers(candidate, boundary) {
							verifiedIDs = append(verifiedIDs, candidate.Id)
							continue
						}
						skipped++
						continue // leave this unproven row intact
					}
					return nil, 0, err
				}
			}
			verifiedIDs = append(verifiedIDs, candidate.Id)
			if len(verifiedIDs) >= limit {
				break
			}
		}
		last := candidates[len(candidates)-1]
		cursorCreatedAt, cursorID = last.CreatedAt, last.Id
		if len(candidates) < min(limit, 100) {
			break
		}
	}
	return verifiedIDs, skipped, nil
}

// logSkippedOldLogRows records how many unprovable rows the last
// DeleteOldLogBatch skipped, so a capacity sweep can count them without
// turning a blocked page into a batch error.
var logSkippedOldLogRows atomic.Int64

// LastSkippedOldLogRows returns the skipped-row tally of the most recent
// DeleteOldLogBatch call on this process.
func LastSkippedOldLogRows() int64 {
	return logSkippedOldLogRows.Load()
}

// maxOldLogVerificationPages bounds how far one DeleteOldLogBatch call walks
// past unprovable rows; the caller's next pass resumes from the oldest rows.
const maxOldLogVerificationPages = 64

// LogRowDeletableForCapacityProof reports whether one usage log row may be
// removed by any capacity sweep. Non-billing rows are always removable. A
// consume/refund row needs the installed usage read lineage plus either the
// exact linked proof in verifyUsageLogDeletion (the usage_events detail row is
// still present and matches) or the durable archive boundary covering its
// hour (logArchivedUsageProofCovers). Every other billing row stays and must
// be counted as blocked, never deleted.
//
// The total-capacity sweeper and DeleteOldLogBatch both use this single
// predicate so the two cleanup paths can never disagree about provability.
func LogRowDeletableForCapacityProof(log *Log, boundary int64, lineage bool) bool {
	if log == nil {
		return false
	}
	if log.Type != LogTypeConsume && log.Type != LogTypeRefund {
		return true
	}
	if !lineage || DB == nil {
		return false
	}
	if err := verifyUsageLogDeletion(DB.WithContext(context.Background()), *log); err == nil {
		return true
	}
	return logArchivedUsageProofCovers(*log, boundary)
}

// logArchivedUsageProofCovers reports whether an archived hour already carries
// the totals of a billing row whose usage_events detail row was folded away.
func logArchivedUsageProofCovers(candidate Log, boundary int64) bool {
	return boundary > 0 && candidate.CreatedAt > 0 && candidate.CreatedAt < boundary
}

func reclaimRequestContentAfterLogDeletion(ctx context.Context, cutoff int64) {
	// Log deletion already committed. Budget one bounded pass for diagnostics;
	// periodic cleanup handles remaining candidates and independent log TTLs.
	ctx, cancel := context.WithTimeout(ctx, requestContentReadTimeout)
	defer cancel()
	if err := CleanupLogRequestDetails(ctx, cutoff, requestContentCleanupBatch); err != nil {
		common.SysError(common.LogText("failed to reclaim original request content: %s", err.Error()))
	}
}
