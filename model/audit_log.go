package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	gomysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const (
	AuditCategoryLogin       = "login"
	AuditCategorySecurity    = "security"
	AuditCategoryOperation   = "operation"
	AuditCategoryAccessToken = "access_token"
)

// AuditLog is retained independently of usage logs and their cleanup/TTL policy.
// TokenRef identifies a PAT generation without storing its bearer credential.
type AuditLog struct {
	Id         int        `json:"id"`
	EventId    string     `json:"event_id" gorm:"type:varchar(64);uniqueIndex;index:idx_audit_time_event,priority:2"`
	UserId     int        `json:"user_id" gorm:"index:idx_audit_user_time,priority:1"`
	Username   string     `json:"username" gorm:"type:varchar(64);index"`
	ActorRole  int        `json:"actor_role"` // Immutable role of the actor when the event began, not the log owner.
	CreatedAt  int64      `json:"created_at" gorm:"type:bigint;index:idx_audit_user_time,priority:2;index:idx_audit_token_time,priority:2;index;index:idx_audit_time_event,priority:1"`
	Category   string     `json:"category" gorm:"type:varchar(24);index"`
	Action     string     `json:"action" gorm:"type:varchar(128)"`
	TokenRef   string     `json:"token_ref" gorm:"type:varchar(64);index:idx_audit_token_time,priority:1"`
	AuthMethod string     `json:"auth_method" gorm:"type:varchar(24)"`
	Ip         string     `json:"ip" gorm:"type:varchar(64)"`
	UserAgent  string     `json:"user_agent" gorm:"type:varchar(512)"`
	Method     string     `json:"method" gorm:"type:varchar(16)"`
	Route      string     `json:"route" gorm:"type:varchar(255)"`
	Status     int        `json:"status"`
	Success    bool       `json:"success"`
	RequestId  string     `json:"request_id" gorm:"type:varchar(64);index"`
	Content    string     `json:"content" gorm:"type:text"`
	Other      AuditOther `json:"other" gorm:"type:json"`

	// Additive A1 columns. They default to zero/empty so a released row keeps
	// its meaning after the upgrade.
	LatencyMs        int64  `json:"latency_ms" gorm:"not null;default:0"`
	CredentialMasked string `json:"credential_masked" gorm:"type:varchar(128);not null;default:''"`
	// MySQL indexes only the first 191 characters (764 utf8mb4 bytes) for
	// legacy InnoDB's 767-byte limit. SQLite/PostgreSQL index the full column.
	ActorEmail string `json:"actor_email" gorm:"type:varchar(255);not null;default:'';index:,length:191"`

	// B7 chain columns. They stay zero on any sink that does not support
	// tamper evidence (ClickHouse) and on rows written before B7.
	ChainGeneration int64  `json:"chain_generation" gorm:"not null;default:0;index:idx_audit_chain,priority:1"`
	ChainSeq        int64  `json:"chain_seq" gorm:"not null;default:0;index:idx_audit_chain,priority:2"`
	ChainPrev       string `json:"chain_prev" gorm:"type:varchar(64);not null;default:''"`
	ChainHash       string `json:"chain_hash" gorm:"type:varchar(64);not null;default:''"`
}

type AuditLogFilter struct {
	SelfView        bool // Server-selected metadata projection, independent of the viewer's actual role.
	UserId          int
	Username        string
	Category        string
	TokenRef        string
	ExcludeTokenRef string
	RequestId       string
	StartTimestamp  int64
	EndTimestamp    int64
	Success         *bool
}

func AccessTokenFingerprint(token string) string {
	// PostgreSQL returns CHAR(32) tokens padded with spaces. Normalize that
	// storage padding so persisted tokens and incoming credentials share a ref.
	token = strings.TrimRight(token, " ")
	if token == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", digest)
}

// RecordAuditLog captures safe request metadata only; raw URLs, query strings,
// credentials and response/request bodies must never enter this table.
func RecordAuditLog(c *gin.Context, entry AuditLog) {
	ctx, entry := snapshotAuditLog(c, entry)
	if entry.Username == "" {
		entry.Username, _ = GetUsernameById(entry.UserId, false)
	}
	if LOG_DB == nil {
		logger.LogError(ctx, common.LogText("audit log write failed (request_id=%s): log database unavailable", entry.RequestId))
		return
	}
	if err := WriteAuditLogEntry(ctx, entry); err != nil {
		// Keep the request correlation and the existing diagnostic key, but never
		// the driver text: a failed insert can embed the statement and its bound
		// values. The delivery classifier maps that cause to a short safe
		// category, so Chinese deployments keep their existing translation.
		logger.LogError(ctx, common.LogText("audit log write failed (request_id=%s): %v", entry.RequestId, ClassifyAuditDeliveryError(err)))
	}
}

// RecordAuditLogDurable snapshots a middleware event before returning from the
// request and persists its obligation in the primary outbox. It never looks up
// an actor name or waits for normal log delivery. The bounded direct fallback
// retains the same event if enqueue fails; both failures are returned to the
// caller. This post-handler path retains the documented post-commit crash gap.
func RecordAuditLogDurable(c *gin.Context, entry AuditLog) error {
	ctx, entry := snapshotAuditLog(c, entry)
	// Redact before the draft is encoded: the outbox row is durable storage too.
	RedactAuditSecrets(&entry)
	draft := &AuditEventDraft{
		EventId:          entry.EventId,
		Category:         entry.Category,
		Action:           entry.Action,
		ActorUserId:      entry.UserId,
		ActorUsername:    entry.Username,
		ActorRole:        entry.ActorRole,
		AuthMethod:       entry.AuthMethod,
		TokenRef:         entry.TokenRef,
		Ip:               entry.Ip,
		UserAgent:        entry.UserAgent,
		Method:           entry.Method,
		Route:            entry.Route,
		Status:           entry.Status,
		Success:          entry.Success,
		RequestId:        entry.RequestId,
		Content:          entry.Content,
		Other:            &entry.Other,
		CreatedAt:        entry.CreatedAt,
		LatencyMs:        entry.LatencyMs,
		CredentialMasked: entry.CredentialMasked,
		ActorEmail:       entry.ActorEmail,
	}
	_, err := RecordManagementAuditDurable(ctx, *draft)
	return err
}

func snapshotAuditLog(c *gin.Context, entry AuditLog) (context.Context, AuditLog) {
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
		entry.RequestId = c.GetString(common.RequestIdKey)
		entry.Ip = c.ClientIP()
		entry.UserAgent = c.Request.UserAgent()
		entry.Method = c.Request.Method
		entry.Route = c.FullPath()
		if entry.Username == "" && entry.UserId == c.GetInt("id") {
			entry.Username = c.GetString("username")
		}
		if entry.Status == 0 {
			entry.Status = c.Writer.Status()
		}
		if entry.AuthMethod == "" {
			entry.AuthMethod = "session"
			if c.GetBool("use_access_token") {
				entry.AuthMethod = "access_token"
			}
		}
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = common.GetTimestamp()
	}
	if entry.RequestId == "" {
		entry.RequestId = common.NewRequestId()
	}
	if entry.EventId == "" {
		entry.EventId = common.NewRequestId()
	}
	switch entry.ActorRole {
	case common.RoleCommonUser, common.RoleAdminUser, common.RoleRootUser:
	default:
		logger.LogError(ctx, common.LogText("audit actor role unavailable (request_id=%s, actor_role=%d)", entry.RequestId, entry.ActorRole))
		entry.ActorRole = 0 // Unknown actors remain visible to root only.
	}
	ua := []rune(entry.UserAgent)
	if len(ua) > 512 {
		entry.UserAgent = string(ua[:512])
	}
	trustAuditSnapshotReference(&entry)
	return ctx, entry
}

// WriteAuditLogEntry persists one prepared audit row. Callers own the actor
// enrichment; the outbox delivery path uses this directly so it never repeats the
// user lookup that slows the request critical path.
//
// Every sink receives a redacted row, and a relational sink additionally appends
// the row to the tamper-evident chain in the same transaction as the insert.
func WriteAuditLogEntry(ctx context.Context, entry AuditLog) error {
	if LOG_DB == nil {
		return fmt.Errorf("log database unavailable")
	}
	RedactAuditSecrets(&entry)
	var row any = &entry
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		encoded, err := common.Marshal(entry.Other)
		if err != nil {
			return err
		}
		// The ClickHouse GORM insert callback passes structs to the native
		// driver without resolving their Valuer. Bind this column's JSON
		// encoding while retaining AuditOther in the domain and API models.
		row = &struct {
			AuditLog     `gorm:"embedded"`
			EncodedOther string `gorm:"column:other;type:json"`
		}{AuditLog: entry, EncodedOther: string(encoded)}
		// ClickHouse has no dedupe key on audit_logs, so a replayed event is
		// written again. Delivery is documented at-least-once for this sink.
		return LOG_DB.WithContext(ctx).Table("audit_logs").Create(row).Error
	}
	// The relational sink has a unique index on event_id. Re-delivering an event
	// that the sink already accepted (a lost acknowledgement, or a reclaimed
	// lease) must count as success, otherwise the outbox row would stay pending
	// forever and the drain would retry it indefinitely.
	err := LOG_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The signed checkpoint serializes delivery with clear. Compare this
		// obligation under the same lock used by the chain append, so a clear
		// cannot admit an older event after committing its fence.
		head, lockErr := LockAuditChain(tx)
		if lockErr != nil {
			return lockErr
		}
		if outboxId, fenced := AuditOutboxIdFromContext(ctx); fenced && outboxId <= head.OutboxFenceSeq {
			return ErrAuditEventCleared
		}
		_, appendErr := AppendAuditChainEntry(tx, &entry)
		return appendErr
	})
	if err != nil && IsAuditEventDuplicate(ctx, err, entry.EventId) {
		return nil
	}
	return err
}

// IsAuditEventDuplicate reports whether err is a unique-constraint violation on
// this event's event_id. Only that specific conflict is absorbed: every other
// failure, including a different unique constraint or a generic driver error,
// still surfaces so the outbox keeps retrying.
func IsAuditEventDuplicate(ctx context.Context, err error, eventId string) bool {
	if err == nil || eventId == "" {
		return false
	}
	if !errors.Is(err, gorm.ErrDuplicatedKey) && !isDuplicateKeyError(err) {
		return false
	}
	// A duplicate-key error names the index or column it violated. Require the
	// event identity to appear so an unrelated conflict is never swallowed.
	message := strings.ToLower(err.Error())
	if !strings.Contains(message, "event_id") && !strings.Contains(message, "idx_audit_event") {
		return false
	}
	var count int64
	if countErr := LOG_DB.WithContext(ctx).Table("audit_logs").Where("event_id = ?", eventId).Count(&count).Error; countErr != nil {
		return false
	}
	return count > 0
}

// isDuplicateKeyError recognizes the duplicate-key failure of each supported
// relational driver without matching unrelated SQL errors.
func isDuplicateKeyError(err error) bool {
	var mysqlErr *gomysql.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1062
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint failed") ||
		strings.Contains(message, "duplicate entry") ||
		strings.Contains(message, "duplicate key value")
}

func GetAuditLogs(filter AuditLogFilter, start, limit, viewerRole int) ([]*AuditLog, int64, error) {
	query := LOG_DB.Model(&AuditLog{}).Where("event_id <> ?", AuditChainCheckpointEventId)
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// Decode native JSON through database/sql as text for AuditOther.Scan.
		// Preserve numeric metadata instead of returning quoted Int64 values.
		query = query.WithContext(clickhouse.Context(query.Statement.Context, clickhouse.WithSettings(clickhouse.Settings{
			"output_format_native_write_json_as_string": 1,
			"output_format_json_quote_64bit_integers":   0,
		})))
	}
	if viewerRole < common.RoleRootUser {
		query = query.Where("actor_role IN ?", []int{common.RoleCommonUser, common.RoleAdminUser})
	}
	if filter.UserId > 0 {
		query = query.Where("user_id = ?", filter.UserId)
	}
	if filter.Username != "" {
		query = query.Where("username = ?", filter.Username)
	}
	if filter.Category != "" {
		query = query.Where("category = ?", filter.Category)
	}
	if filter.TokenRef != "" {
		query = query.Where("token_ref = ?", filter.TokenRef)
	}
	if filter.ExcludeTokenRef != "" {
		query = query.Where("token_ref <> ?", filter.ExcludeTokenRef)
	}
	if filter.RequestId != "" {
		query = query.Where("request_id = ?", filter.RequestId)
	}
	if filter.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", filter.EndTimestamp)
	}
	if filter.Success != nil {
		query = query.Where("success = ?", *filter.Success)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	logs := make([]*AuditLog, 0)
	if err := query.Order("created_at DESC").Order("event_id DESC").Offset(start).Limit(limit).Find(&logs).Error; err != nil {
		return nil, 0, err
	}
	visibility := logOtherVisibilityUser
	if !filter.SelfView && viewerRole >= common.RoleRootUser {
		visibility = logOtherVisibilityRoot
	} else if !filter.SelfView && viewerRole >= common.RoleAdminUser {
		visibility = logOtherVisibilityAdmin
	}
	for _, entry := range logs {
		if visibility != logOtherVisibilityRoot {
			entry.Other.RootInfo = nil
		}
		if visibility == logOtherVisibilityUser {
			entry.Other.AdminInfo = nil
			entry.Other.AuditInfo = nil
		}
	}
	return logs, total, nil
}

// UserAccessTokenStatus describes the legacy users.access_token credential.
//
// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
type UserAccessTokenStatus struct {
	Exists     bool   `json:"exists"`
	TokenHint  string `json:"token_hint"`
	TokenRef   string `json:"token_ref"`
	CreatedAt  *int64 `json:"created_at"`
	LastUsedAt *int64 `json:"last_used_at"`
	LastUsedIp string `json:"last_used_ip"`
}

// GetUserAccessTokenStatus reads last use of the legacy token from the access audit.
//
// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func GetUserAccessTokenStatus(userId int) (*UserAccessTokenStatus, error) {
	var user User
	if err := DB.Select("id", "role", "access_token", "access_token_created_at").First(&user, userId).Error; err != nil {
		return nil, err
	}
	status := &UserAccessTokenStatus{Exists: user.GetAccessToken() != ""}
	if !status.Exists {
		return status, nil
	}
	status.TokenRef = AccessTokenFingerprint(user.GetAccessToken())
	status.TokenHint = AccessTokenHint(user.GetAccessToken())
	status.CreatedAt = user.AccessTokenCreatedAt
	var latest AuditLog
	query := LOG_DB.Select("created_at", "ip").
		Where("user_id = ? AND token_ref = ? AND category = ? AND event_id <> ?", userId, status.TokenRef, AuditCategoryAccessToken, AuditChainCheckpointEventId)
	if user.Role < common.RoleRootUser {
		query = query.Where("actor_role IN ?", []int{common.RoleCommonUser, common.RoleAdminUser})
	}
	err := query.Order("created_at DESC").Order("event_id DESC").Take(&latest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return status, nil
	}
	if err != nil {
		return nil, err
	}
	status.LastUsedAt = &latest.CreatedAt
	status.LastUsedIp = latest.Ip
	return status, nil
}

// MigrateAuditLogs also supports independently configured ClickHouse log stores.
// No TTL clause or usage-log cleanup integration is intentional.
func MigrateAuditLogs() error {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return LOG_DB.AutoMigrate(&AuditLog{})
	}
	if err := LOG_DB.Exec(`CREATE TABLE IF NOT EXISTS audit_logs (
		id Int64 DEFAULT 0, event_id String, user_id Int64, username String, actor_role Int32,
		created_at Int64, category String, action String, token_ref String,
		auth_method String, ip String, user_agent String, method String, route String,
		status Int32, success UInt8, request_id String, content String, other JSON,
		latency_ms Int64 DEFAULT 0, credential_masked String DEFAULT '', actor_email String DEFAULT '',
		chain_generation Int64 DEFAULT 0, chain_seq Int64 DEFAULT 0,
		chain_prev String DEFAULT '', chain_hash String DEFAULT ''
	) ENGINE = MergeTree()
	PARTITION BY toYYYYMM(toDateTime(created_at))
	ORDER BY (created_at, event_id)`).Error; err != nil {
		return err
	}
	// A released ClickHouse store predates the additive columns: add them without
	// touching existing rows or the engine definition.
	for _, column := range []struct{ name, kind string }{
		{"latency_ms", "Int64 DEFAULT 0"},
		{"credential_masked", "String DEFAULT ''"},
		{"actor_email", "String DEFAULT ''"},
		{"chain_generation", "Int64 DEFAULT 0"},
		{"chain_seq", "Int64 DEFAULT 0"},
		{"chain_prev", "String DEFAULT ''"},
		{"chain_hash", "String DEFAULT ''"},
	} {
		if err := LOG_DB.Exec("ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS " + column.name + " " + column.kind).Error; err != nil {
			return err
		}
	}
	return nil
}

func ValidAuditCategory(category string) bool {
	return category == "" || category == AuditCategoryLogin || category == AuditCategorySecurity || category == AuditCategoryOperation || category == AuditCategoryAccessToken
}

func ValidTokenFingerprint(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != 64 {
		return false
	}
	return strings.Trim(value, "0123456789abcdef") == ""
}
