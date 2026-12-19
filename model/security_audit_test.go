package model

import (
	"context"
	"encoding/csv"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	gomysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newSecurityAuditDatabase creates an isolated database for one dialect. MySQL
// and PostgreSQL need either AUDIT_*_DSN or the TEST_*_DSN already used by the
// audit tests; an unset DSN skips instead of failing.
func newSecurityAuditDatabase(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector
	switch dialect {
	case "mysql":
		dsn := firstEnv("AUDIT_MYSQL_DSN", "TEST_MYSQL_DSN")
		if dsn == "" {
			require.NotEqual(t, "mysql", os.Getenv("TEST_SECURITY_DIALECT"), "the selected MySQL fixture requires a DSN")
			t.Skip("AUDIT_MYSQL_DSN and TEST_MYSQL_DSN are not configured")
		}
		driver = mysql.Open(isolatedSecurityAuditDSN(t, "mysql", dsn))
	case "postgres":
		dsn := firstEnv("AUDIT_POSTGRES_DSN", "TEST_POSTGRES_DSN")
		if dsn == "" {
			require.NotEqual(t, "postgres", os.Getenv("TEST_SECURITY_DIALECT"), "the selected PostgreSQL fixture requires a DSN")
			t.Skip("AUDIT_POSTGRES_DSN and TEST_POSTGRES_DSN are not configured")
		}
		driver = postgres.Open(isolatedSecurityAuditDSN(t, "postgres", dsn))
	case "sqlite":
		driver = sqlite.Open(":memory:")
	default:
		t.Fatalf("unsupported security audit test dialect %q", dialect)
	}
	db, err := gorm.Open(driver, &gorm.Config{})
	require.NoError(t, err)
	require.Equal(t, dialect, db.Dialector.Name())
	t.Logf("security audit model database: %s", db.Dialector.Name())
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	return db
}

func firstEnv(names ...string) string {
	for _, name := range names {
		if value := os.Getenv(name); value != "" {
			return value
		}
	}
	return ""
}

// isolatedSecurityAuditDSN creates a dedicated database so parallel jobs never
// share audit rows. Only loopback instances are permitted.
func isolatedSecurityAuditDSN(t *testing.T, dialect, dsn string) string {
	t.Helper()
	name := fmt.Sprintf("newapi_secaudit_%d", time.Now().UnixNano())
	var newDSN string
	var adminDriver gorm.Dialector
	if dialect == "mysql" {
		config, err := gomysql.ParseDSN(dsn)
		require.NoError(t, err)
		host, _, err := net.SplitHostPort(config.Addr)
		require.NoError(t, err)
		require.True(t, net.ParseIP(host).IsLoopback(), "database tests only permit loopback instances")
		config.DBName = name
		newDSN = config.FormatDSN()
		adminDriver = mysql.Open(dsn)
	} else {
		parsed, err := url.Parse(dsn)
		require.NoError(t, err)
		require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback(), "database tests only permit loopback instances")
		parsed.Path = "/" + name
		newDSN = parsed.String()
		adminDriver = postgres.Open(dsn)
	}
	admin, err := gorm.Open(adminDriver, &gorm.Config{})
	require.NoError(t, err)
	createSQL := "CREATE DATABASE " + name
	if dialect == "mysql" {
		createSQL += " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
	}
	require.NoError(t, admin.Exec(createSQL).Error)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	require.NoError(t, adminSQL.Close())
	t.Cleanup(func() {
		cleanup, adminErr := gorm.Open(adminDriver, &gorm.Config{})
		require.NoError(t, adminErr)
		connection, adminErr := cleanup.DB()
		require.NoError(t, adminErr)
		defer func() { assert.NoError(t, connection.Close()) }()
		assert.NoError(t, cleanup.Exec("DROP DATABASE "+name).Error)
	})
	return newDSN
}

// securityAuditFixture prepares the audit store under test. The chain needs a
// stable key, otherwise verification correctly reports unstable_secret.
func securityAuditFixture(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	if selected := strings.TrimSpace(os.Getenv("TEST_SECURITY_DIALECT")); selected != "" {
		dialect = selected
	}
	db := newSecurityAuditDatabase(t, dialect)
	previousDB, previousLogDB := DB, LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousSecret, previousStable := common.CryptoSecret, common.CryptoSecretStable
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		initCol()
		common.CryptoSecret, common.CryptoSecretStable = previousSecret, previousStable
	})
	DB, LOG_DB = db, db
	switch dialect {
	case "mysql":
		common.SetDatabaseTypes(common.DatabaseTypeMySQL, common.DatabaseTypeMySQL)
	case "postgres":
		common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	default:
		common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	}
	initCol()
	common.CryptoSecret = "security-audit-test-secret"
	common.CryptoSecretStable = true
	require.NoError(t, MigrateAuditLogs())
	// Clear and delivery regressions exercise the durable outbox on the same
	// isolated store as the audit rows. Production migration registers this
	// model from main.go; the fixture must create it explicitly as well.
	require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
	return db
}

func securityAuditDialects() []string {
	if selected := strings.TrimSpace(os.Getenv("TEST_SECURITY_DIALECT")); selected != "" {
		return []string{selected}
	}
	return []string{"sqlite", "mysql", "postgres"}
}

// appendSecurityAuditRow writes one business audit row through the real append
// path so the row carries a chain position.
func appendSecurityAuditRow(t *testing.T, entry AuditLog) *AuditLog {
	t.Helper()
	if entry.EventId == "" {
		entry.EventId = common.NewRequestId()
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = common.GetTimestamp()
	}
	require.NoError(t, LOG_DB.Transaction(func(tx *gorm.DB) error {
		_, err := AppendAuditChainEntry(tx, &entry)
		return err
	}))
	return &entry
}

func TestSecurityAuditSegmentRollsBackOnEventFailure(t *testing.T) {
	db := securityAuditFixture(t, "sqlite")
	appendSecurityAuditRow(t, AuditLog{EventId: "segment-original", Content: "original evidence", Category: AuditCategorySecurity})
	common.CryptoSecret = "synthetic-new-audit-key"
	before := GetSecurityAuditChainState(t.Context())
	require.Equal(t, AuditChainStatusSecretChanged, before.Reason)
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:reject-segment-event", func(tx *gorm.DB) {
		if entry, ok := tx.Statement.Dest.(*AuditLog); ok && entry.Action == SecurityAuditActionStartSegment {
			tx.AddError(gorm.ErrInvalidData)
		}
	}))
	actor := SecurityAuditActor{UserId: 42, Role: common.RoleRootUser, Username: "operator"}
	result, err := startSecurityAuditSegment(t.Context(), db, actor, before.Generation)
	require.ErrorIs(t, err, gorm.ErrInvalidData)
	assert.Empty(t, result)
	assert.Equal(t, before, GetSecurityAuditChainState(t.Context()))
}

func TestSecurityAuditStartSegment(t *testing.T) {
	db := securityAuditFixture(t, "sqlite")
	actor := SecurityAuditActor{UserId: 42, Role: common.RoleRootUser, Username: "operator", RequestId: "segment-request"}
	old := appendSecurityAuditRow(t, AuditLog{EventId: "before-rotation", Content: "original evidence", Category: AuditCategorySecurity})
	_, err := startSecurityAuditSegment(t.Context(), db, actor, 1)
	require.ErrorIs(t, err, ErrAuditSegmentUnavailable)
	common.CryptoSecret = "synthetic-audit-second"
	common.CryptoSecretStable = false
	_, err = startSecurityAuditSegment(t.Context(), db, actor, 1)
	require.ErrorIs(t, err, ErrAuditSegmentUnavailable)
	common.CryptoSecretStable = true
	assert.Equal(t, AuditChainStatusSecretChanged, GetSecurityAuditChainState(t.Context()).Reason)
	for generation := int64(1); generation <= 2; generation++ {
		started, err := startSecurityAuditSegment(t.Context(), db, actor, generation)
		require.NoError(t, err)
		assert.Equal(t, generation+1, started.Generation)
		var event AuditLog
		require.NoError(t, db.Where("event_id = ?", started.EventID).Take(&event).Error)
		assert.Equal(t, "audit.segment.start", event.Action)
		assert.Equal(t, actor.UserId, event.UserId)
		assert.Equal(t, actor.RequestId, event.RequestId)
		assert.Equal(t, generation+1, event.ChainGeneration)
		assert.EqualValues(t, 1, event.ChainSeq)
		assert.Empty(t, event.ChainPrev)
		appendSecurityAuditRow(t, AuditLog{Content: "after rotation", Category: AuditCategorySecurity})
		state := GetSecurityAuditChainState(t.Context())
		require.True(t, state.Verifiable, state.Reason)
		assert.EqualValues(t, 2, state.VerifiedRows)
		assert.Equal(t, 2*generation-1, state.PreviousKeyRows)
		assert.Equal(t, state.VerifiedRows+state.PreviousKeyRows, state.TotalRows)
		common.CryptoSecret = "synthetic-audit-third"
		_, err = startSecurityAuditSegment(t.Context(), db, actor, generation)
		require.ErrorIs(t, err, ErrAuditSegmentUnavailable)
	}
	var retained AuditLog
	require.NoError(t, db.Where("event_id = ?", old.EventId).Take(&retained).Error)
	assert.Equal(t, old.Content, retained.Content)
	assert.Equal(t, old.ChainHash, retained.ChainHash)
	require.NoError(t, db.Model(&AuditLog{}).Where("chain_generation = 3 AND chain_seq = 1 AND event_id <> ?", AuditChainCheckpointEventId).Update("content", "changed").Error)
	assert.Equal(t, "hash_mismatch", GetSecurityAuditChainState(t.Context()).Reason)
	_, err = startSecurityAuditSegment(t.Context(), db, actor, 3)
	require.ErrorIs(t, err, ErrAuditSegmentUnavailable)
}

func securityAuditQueryPage(t *testing.T, filter SecurityAuditQuery, page, pageSize int) SecurityAuditPage {
	t.Helper()
	result, err := QuerySecurityAuditLogs(context.Background(), filter, page, pageSize, common.RoleRootUser)
	require.NoError(t, err)
	return result
}

// securityAuditQueryPageForAdmin reads the same filter as a non-root viewer, so
// the projection tests exercise the narrow path explicitly.
func securityAuditQueryPageForAdmin(t *testing.T, filter SecurityAuditQuery, page, pageSize int) SecurityAuditPage {
	t.Helper()
	result, err := QuerySecurityAuditLogs(context.Background(), filter, page, pageSize, common.RoleAdminUser)
	require.NoError(t, err)
	return result
}

func TestSecurityAuditFilterSemantics(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	base := common.GetTimestamp() - 1000
	rows := []AuditLog{
		{EventId: "evt-a", UserId: 7, Username: "alice", ActorEmail: "Alice@Example.COM", CreatedAt: base + 10, Category: AuditCategorySecurity, Action: "user.password_change", Method: "POST", Route: "/api/user/password", AuthMethod: "session", Ip: "192.0.2.10", Success: true, Content: "Account password change"},
		{EventId: "evt-b", UserId: 8, Username: "bob", ActorEmail: "bob_50%@example.com", CreatedAt: base + 20, Category: AuditCategoryOperation, Action: "channel.KEY_VIEW", Method: "POST", Route: "/api/channel/:id/key", AuthMethod: "access_token", Ip: "192.0.2.11", Success: false, Status: 403, Content: "Viewed channel key"},
		{EventId: "evt-c", UserId: 9, Username: "carol", ActorEmail: "carol@example.com", CreatedAt: base + 30, Category: AuditCategoryLogin, Action: "user.login", Method: "POST", Route: "/api/user/login", AuthMethod: "session", Ip: "198.51.100.4", Success: true, Content: "Login 100% success"},
		{EventId: "evt-d", UserId: 10, Username: "dave", ActorEmail: "dave@example.com", CreatedAt: base + 30, Category: AuditCategoryLogin, Action: "user.login", Method: "POST", Route: "/api/user/login", AuthMethod: "session", Ip: "198.51.100.5", Success: true, Content: "Login"},
	}
	for i := range rows {
		appendSecurityAuditRow(t, rows[i])
	}

	t.Run("email and action are case-insensitive contains with literal wildcards", func(t *testing.T) {
		page := securityAuditQueryPage(t, SecurityAuditQuery{ActorEmail: "ALICE@example"}, 1, 20)
		require.EqualValues(t, 1, page.Total)
		require.Len(t, page.Items, 1)
		assert.Equal(t, "evt-a", page.Items[0].EventId)

		page = securityAuditQueryPage(t, SecurityAuditQuery{ActorEmail: "_50%"}, 1, 20)
		require.EqualValues(t, 1, page.Total, "% and _ must match literally, not as LIKE wildcards")
		assert.Equal(t, "evt-b", page.Items[0].EventId)

		page = securityAuditQueryPage(t, SecurityAuditQuery{ActorEmail: "%"}, 1, 20)
		require.EqualValues(t, 1, page.Total, "a lone %% must not match every row")

		page = securityAuditQueryPage(t, SecurityAuditQuery{Action: "channel.key_view"}, 1, 20)
		require.EqualValues(t, 1, page.Total)
		assert.Equal(t, "evt-b", page.Items[0].EventId)
	})

	t.Run("free text covers content action and route", func(t *testing.T) {
		page := securityAuditQueryPage(t, SecurityAuditQuery{Query: "100%"}, 1, 20)
		require.EqualValues(t, 1, page.Total)
		assert.Equal(t, "evt-c", page.Items[0].EventId)

		page = securityAuditQueryPage(t, SecurityAuditQuery{Query: "/api/channel"}, 1, 20)
		require.EqualValues(t, 1, page.Total)
		assert.Equal(t, "evt-b", page.Items[0].EventId)

		page = securityAuditQueryPage(t, SecurityAuditQuery{Query: "password_change"}, 1, 20)
		require.EqualValues(t, 1, page.Total)
		assert.Equal(t, "evt-a", page.Items[0].EventId)
	})

	t.Run("exact filters and AND combination", func(t *testing.T) {
		page := securityAuditQueryPage(t, SecurityAuditQuery{ClientIP: "192.0.2.1"}, 1, 20)
		require.EqualValues(t, 0, page.Total, "IP is an exact match, not a prefix match")

		success := false
		page = securityAuditQueryPage(t, SecurityAuditQuery{ClientIP: "192.0.2.11", AuthMethod: "access_token", Success: &success}, 1, 20)
		require.EqualValues(t, 1, page.Total)
		assert.Equal(t, "evt-b", page.Items[0].EventId)

		page = securityAuditQueryPage(t, SecurityAuditQuery{AuthMethod: "session", Method: "post", Category: AuditCategoryLogin}, 1, 20)
		require.EqualValues(t, 2, page.Total, "filters combine with AND and the method is compared upper case")
	})

	t.Run("time range is inclusive on both ends", func(t *testing.T) {
		page := securityAuditQueryPage(t, SecurityAuditQuery{StartTimestamp: base + 10, EndTimestamp: base + 30}, 1, 20)
		require.EqualValues(t, 4, page.Total)

		page = securityAuditQueryPage(t, SecurityAuditQuery{StartTimestamp: base + 11, EndTimestamp: base + 29}, 1, 20)
		require.EqualValues(t, 1, page.Total, "evt-b sits at base+20 and stays inside the range")
		assert.Equal(t, "evt-b", page.Items[0].EventId)

		page = securityAuditQueryPage(t, SecurityAuditQuery{StartTimestamp: base + 21, EndTimestamp: base + 29}, 1, 20)
		require.EqualValues(t, 0, page.Total)
	})

	t.Run("pagination is stable and totals cover the full filter", func(t *testing.T) {
		first := securityAuditQueryPage(t, SecurityAuditQuery{}, 1, 2)
		require.EqualValues(t, 4, first.Total)
		require.Len(t, first.Items, 2)
		second := securityAuditQueryPage(t, SecurityAuditQuery{}, 2, 2)
		require.Len(t, second.Items, 2)
		assert.Equal(t, []string{"evt-d", "evt-c"}, []string{first.Items[0].EventId, first.Items[1].EventId},
			"rows sharing a timestamp are ordered by id descending")
		assert.Equal(t, []string{"evt-b", "evt-a"}, []string{second.Items[0].EventId, second.Items[1].EventId})
	})
}

func TestSecurityAuditRedactsOnRead(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	entry := AuditLog{
		EventId: "evt-legacy-secret", UserId: 3, Username: "legacy", ActorRole: common.RoleCommonUser,
		Category: AuditCategoryOperation, Action: "option.update", Method: "PUT", Route: "/api/option/",
		Ip: "203.0.113.9", Success: true, Status: 200,
		Content: "Updated system setting password=sk-live-123456",
		Other: AuditOther{
			Op: &AuditOperation{Action: "option.update", Params: AuditFields{
				"key":      "GitHubClientSecret",
				"password": "hunter2",
				"nested":   map[string]any{"access_token": "gho_abcdef1234567890", "safe": "visible"},
			}},
			AdminInfo: &AuditAdminInfo{AdminID: 3, AdminUsername: "legacy", AdminRole: common.RoleAdminUser},
		},
	}
	require.NoError(t, LOG_DB.Create(&entry).Error, "seed an unsanitized legacy row without the new writer")

	detail, err := GetSecurityAuditDetail(context.Background(), "evt-legacy-secret", false, common.RoleRootUser)
	require.NoError(t, err)
	require.NotNil(t, detail)
	assert.NotContains(t, detail.Content, "sk-live-123456")
	assert.Nil(t, detail.RawRequest, "an audit row without a raw request log still returns its detail")

	page := securityAuditQueryPage(t, SecurityAuditQuery{RequestId: ""}, 1, 20)
	require.EqualValues(t, 1, page.Total)
	encoded, err := common.Marshal(page.Items[0].Other.Op.Params)
	require.NoError(t, err)
	text := string(encoded)
	for _, secret := range []string{"hunter2", "gho_abcdef1234567890"} {
		assert.NotContains(t, text, secret, "stored secret %q must not reach the API", secret)
	}
	assert.Contains(t, text, "visible", "non-secret fields stay readable")
}

func TestSecurityAuditDetailLinksRawRequest(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	require.NoError(t, MigrateLogRequestDetails())
	require.NoError(t, LOG_DB.AutoMigrate(&Log{}))
	appendSecurityAuditRow(t, AuditLog{
		EventId: "evt-with-raw", UserId: 4, Username: "raw-owner", ActorRole: common.RoleAdminUser,
		Category: AuditCategoryOperation, Action: "channel.update", RequestId: "req-raw-1",
		Ip: "203.0.113.20", Success: true, Status: 200, Content: "Updated channel",
	})
	appendSecurityAuditRow(t, AuditLog{
		EventId: "evt-raw-linked", UserId: 4, Username: "raw-owner", ActorRole: common.RoleAdminUser,
		Category: AuditCategoryOperation, Action: "channel.update", RequestId: "req-raw-2",
		Ip: "203.0.113.21", Success: true, Status: 200, Content: "Updated channel",
	})

	t.Run("missing raw log returns the audit detail with a null link", func(t *testing.T) {
		detail, err := GetSecurityAuditDetail(context.Background(), "evt-with-raw", true, common.RoleRootUser)
		require.NoError(t, err)
		require.NotNil(t, detail)
		assert.Nil(t, detail.RawRequest)
	})

	// A surviving usage-log link authorizes reading the raw snapshot the relay
	// already stored. Nothing is copied into the audit store.
	payload := `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"authorization":"Bearer sk-hidden"}`
	insertSecurityAuditRawRequest(t, LOG_DB, "req-raw-2", 4, payload)

	t.Run("include_raw returns metadata only unless requested", func(t *testing.T) {
		withoutPayload, err := GetSecurityAuditDetail(context.Background(), "evt-raw-linked", false, common.RoleRootUser)
		require.NoError(t, err)
		require.NotNil(t, withoutPayload.RawRequest)
		assert.NotEmpty(t, withoutPayload.RawRequest.Ref)
		assert.Equal(t, common.RequestContentStatusRecorded, withoutPayload.RawRequest.Status)
		assert.Empty(t, withoutPayload.RawRequest.Payload, "the default detail path never ships the body")

		withPayload, err := GetSecurityAuditDetail(context.Background(), "evt-raw-linked", true, common.RoleRootUser)
		require.NoError(t, err)
		require.NotNil(t, withPayload.RawRequest)
		assert.Contains(t, string(withPayload.RawRequest.Payload), "hello")
		assert.NotContains(t, string(withPayload.RawRequest.Payload), "sk-hidden", "the raw payload is redacted again on read")
	})

	t.Run("list rows never carry a raw payload", func(t *testing.T) {
		page := securityAuditQueryPage(t, SecurityAuditQuery{RequestId: "req-raw-2"}, 1, 10)
		require.EqualValues(t, 1, page.Total)
		require.Len(t, page.Items, 1)
		assert.Nil(t, page.Items[0].RawRequest, "the list projection must not resolve request bodies")
	})
}

// insertSecurityAuditRawRequest writes one raw request snapshot through the same
// protection and detail tables the relay uses, plus the surviving usage-log link
// that authorizes reading it.
func insertSecurityAuditRawRequest(t *testing.T, db *gorm.DB, requestId string, userId int, payload string) {
	t.Helper()
	ref := strings.Repeat("a", 32)
	require.NoError(t, db.Create(&LogRequestContentProtection{
		Ref: ref, RequestID: requestId, UserID: userId, CreatedAt: common.GetTimestamp(), Phase: requestContentPhaseReady,
	}).Error)
	require.NoError(t, db.Create(&LogRequestDetail{
		Ref: ref, RequestID: requestId, UserID: userId, CreatedAt: common.GetTimestamp(),
		Status: common.RequestContentStatusRecorded, CapturedBytes: len(payload), Payload: LogRequestPayload(payload),
	}).Error)
	other, err := common.Marshal(map[string]any{
		"admin_info": map[string]any{"request_content": map[string]any{
			"ref": ref, "status": common.RequestContentStatusRecorded, "captured_bytes": len(payload),
		}},
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&Log{
		UserId: userId, CreatedAt: common.GetTimestamp(), Type: LogTypeConsume, RequestId: requestId, Other: string(other),
	}).Error)
}

func TestSecurityAuditRedactSecretsDropsCredentialValues(t *testing.T) {
	fields := AuditFields{
		"key":           "TurnstileSecretKey",
		"apiKey":        "sk-0123456789",
		"nested":        map[string]any{"client_secret": "abc", "name": "site"},
		"list":          []any{"plain"},
		"authorization": "Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
	}
	redacted := RedactSecurityAuditFields(fields)
	encoded, err := common.Marshal(redacted)
	require.NoError(t, err)
	text := string(encoded)
	for _, secret := range []string{"sk-0123456789", "abc", "eyJhbGciOiJIUzI1NiJ9"} {
		assert.NotContains(t, text, secret, "secret %q must be removed from read output", secret)
	}
	assert.Contains(t, text, "site")
	assert.Contains(t, text, "plain")
	assert.Equal(t, "sk-0123456789", fields["apiKey"], "redaction must not mutate the stored map")
	assert.Equal(t, map[string]any{"client_secret": "abc", "name": "site"}, fields["nested"],
		"redaction must not mutate nested stored values")
}

func TestSecurityAuditCSVExportEscapesFormulaAndQuotes(t *testing.T) {
	rows := []SecurityAuditExportRow{
		{EventId: "evt-1", Username: "=cmd|' /C calc'!A0", Content: "+1+1", Route: "-2-2"},
		{EventId: "evt-2", Username: "@SUM(A1)", Content: "\tTabbed", Route: "\rCarriage"},
		{EventId: "evt-3", Username: "plain", Content: "quote \" and comma , and newline\ncheck", Route: "/api/ok"},
		{EventId: "evt-4", Username: "nul\x00byte", Content: "normal", Route: "/api/x"},
		{EventId: "evt-5", Username: "\x00=cmd", Content: "\nFormula", Route: "/api/x"},
	}
	collected := make([]byte, 0, 4096)
	require.NoError(t, WriteSecurityAuditCSV(rows, func(chunk []byte) error {
		collected = append(collected, chunk...)
		return nil
	}))
	text := string(collected)
	assert.NotContains(t, text, "\x00", "NUL bytes never reach the CSV")

	records, err := parseSecurityAuditCSV(text)
	require.NoError(t, err, "the output must be valid RFC 4180 CSV")
	require.Len(t, records, len(rows)+1)
	header := records[0]
	index := map[string]int{}
	for i, name := range header {
		index[name] = i
	}
	for name, column := range map[string]int{"event_id": 0, "content": 18, "username": 5, "route": 11} {
		require.Equal(t, column, index[name], "column %s keeps its position", name)
	}
	byEvent := map[string][]string{}
	for _, record := range records[1:] {
		byEvent[record[0]] = record
	}
	for event, expected := range map[string]map[string]string{
		"evt-1": {"username": "'=cmd|' /C calc'!A0", "content": "'+1+1", "route": "'-2-2"},
		"evt-2": {"username": "'@SUM(A1)", "content": "'\tTabbed", "route": "'\rCarriage"},
		"evt-3": {"username": "plain", "content": "quote \" and comma , and newline\ncheck", "route": "/api/ok"},
		"evt-4": {"username": "nulbyte", "content": "normal", "route": "/api/x"},
		"evt-5": {"username": "'=cmd", "content": "'\nFormula", "route": "/api/x"},
	} {
		record := byEvent[event]
		require.NotNil(t, record, event)
		for column, value := range expected {
			assert.Equal(t, value, record[index[column]], "%s.%s", event, column)
		}
	}
}

// parseSecurityAuditCSV splits the export with the standard library reader, so
// the test asserts cell values instead of raw substring shapes.
func parseSecurityAuditCSV(text string) ([][]string, error) {
	return csv.NewReader(strings.NewReader(text)).ReadAll()
}

func TestSecurityAuditSettingsDiff(t *testing.T) {
	before := map[string]string{
		"SiteName":             "Old name",
		"GitHubClientSecret":   "old-secret",
		"TableDefaultPageSize": "10",
	}
	submitted := map[string]string{
		"SiteName":             "New name",
		"GitHubClientSecret":   "new-secret",
		"TableDefaultPageSize": "10",
		"TurnstileEnabled":     "true",
	}
	changes := SecurityAuditSettingsDiff(before, submitted)
	require.Len(t, changes, 3, "unchanged keys are not recorded; a newly set key is")

	byKey := map[string]SecurityAuditSettingChange{}
	for _, change := range changes {
		byKey[change.Key] = change
	}
	name, ok := byKey["SiteName"]
	require.True(t, ok)
	assert.False(t, name.Secret)
	require.NotNil(t, name.Before)
	require.NotNil(t, name.After)
	assert.Equal(t, "Old name", *name.Before)
	assert.Equal(t, "New name", *name.After)

	secret, ok := byKey["GitHubClientSecret"]
	require.True(t, ok, "a submitted secret is recorded as changed")
	assert.True(t, secret.Secret)
	assert.Nil(t, secret.Before, "secret values are never stored, not even masked or hashed")
	assert.Nil(t, secret.After)

	added, ok := byKey["TurnstileEnabled"]
	require.True(t, ok)
	assert.False(t, added.Secret)
	require.NotNil(t, added.Before)
	assert.Empty(t, *added.Before)
	require.NotNil(t, added.After)
	assert.Equal(t, "true", *added.After)

	assert.Empty(t, SecurityAuditSettingsDiff(before, map[string]string{"SiteName": "Old name"}),
		"submitting an unchanged value must not create a diff")

	long := strings.Repeat("x", SecurityAuditSettingMaxValueLength+10)
	bounded := SecurityAuditSettingsDiff(nil, map[string]string{"SiteName": long})
	require.Len(t, bounded, 1)
	require.NotNil(t, bounded[0].After)
	assert.Len(t, []rune(*bounded[0].After), SecurityAuditSettingMaxValueLength)

	encoded, err := common.Marshal(changes)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "new-secret")
	assert.NotContains(t, string(encoded), "old-secret")
}

func TestSecurityAuditClearWritesTombstoneBeforeSuccess(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := securityAuditFixture(t, dialect)
			start := common.GetTimestamp() - 500
			for i := range 5 {
				appendSecurityAuditRow(t, AuditLog{
					EventId: fmt.Sprintf("evt-clear-%d", i), UserId: 5, Username: "root", ActorRole: common.RoleRootUser,
					CreatedAt: start + int64(i)*10, Category: AuditCategoryOperation, Action: "channel.update",
					Ip: "203.0.113.30", Success: true, Status: 200,
				})
			}

			result, err := ClearSecurityAuditLogs(context.Background(), SecurityAuditClearRequest{
				Actor: SecurityAuditActor{UserId: 1, Username: "root", Role: common.RoleRootUser,
					Ip: "203.0.113.30", AuthMethod: "session", RequestId: "clear-request-1"},
			})
			require.NoError(t, err)
			require.EqualValues(t, 5, result.Deleted)

			var tombstone AuditLog
			require.NoError(t, db.Where("event_id = ?", result.TombstoneEventId).Take(&tombstone).Error)
			assert.Equal(t, SecurityAuditActionClear, tombstone.Action)
			require.NotNil(t, tombstone.Other.Op)
			params, err := common.Marshal(tombstone.Other.Op.Params)
			require.NoError(t, err)
			var decodedParams struct {
				Deleted        int64 `json:"deleted"`
				StartTimestamp int64 `json:"start_timestamp"`
				EndTimestamp   int64 `json:"end_timestamp"`
			}
			require.NoError(t, common.Unmarshal(params, &decodedParams))
			assert.EqualValues(t, 5, decodedParams.Deleted)
			assert.EqualValues(t, start, decodedParams.StartTimestamp)
			assert.EqualValues(t, start+40, decodedParams.EndTimestamp)
			assert.Contains(t, tombstone.Content, "5 rows")
			assert.True(t, tombstone.Success)
			assert.NotEmpty(t, tombstone.ChainHash, "the tombstone is a chained row of the new generation")
			assert.EqualValues(t, 1, tombstone.ChainSeq)

			var remaining int64
			require.NoError(t, db.Model(&AuditLog{}).Where("event_id LIKE 'evt-clear-%'").Count(&remaining).Error)
			assert.EqualValues(t, 0, remaining, "every business row is gone")

			// A second clear deletes the previous tombstone as a business row and
			// leaves exactly one new tombstone.
			again, err := ClearSecurityAuditLogs(context.Background(), SecurityAuditClearRequest{
				Actor: SecurityAuditActor{UserId: 1, Username: "root", Role: common.RoleRootUser,
					Ip: "203.0.113.30", AuthMethod: "session", RequestId: "clear-request-2"},
			})
			require.NoError(t, err)
			require.EqualValues(t, 1, again.Deleted)
			require.NotEqual(t, result.TombstoneEventId, again.TombstoneEventId)
			require.NoError(t, db.Model(&AuditLog{}).Where("action = ?", SecurityAuditActionClear).Count(&remaining).Error)
			assert.EqualValues(t, 1, remaining, "the newest tombstone always survives")

			var checkpoint int64
			require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", AuditChainCheckpointEventId).Count(&checkpoint).Error)
			assert.EqualValues(t, 1, checkpoint, "clear keeps the chain checkpoint row")

			verification, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.True(t, verification.Supported)
			assert.True(t, verification.Verifiable, "a clear starts a fresh verifiable generation: %+v", verification)
			assert.Zero(t, verification.MissingToSeq)
			assert.EqualValues(t, 1, verification.RetainedFromSeq)
			assert.EqualValues(t, 1, verification.RetainedToSeq)

			page := securityAuditQueryPage(t, SecurityAuditQuery{StartTimestamp: start, EndTimestamp: start + 40}, 1, 20)
			require.EqualValues(t, 0, page.Total, "internal rows are never listed as business events")
		})
	}
}

func TestSecurityAuditRetentionCutoff(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	assert.EqualValues(t, 0, SecurityAuditRetentionCutoff(0, now), "zero retention keeps every row")
	assert.EqualValues(t, now.Unix()-30*86400, SecurityAuditRetentionCutoff(30, now))
	assert.EqualValues(t, now.Unix()-SecurityAuditRetentionMaxDays*86400, SecurityAuditRetentionCutoff(SecurityAuditRetentionMaxDays+100, now),
		"a value above the maximum is clamped, never extended indefinitely")
}

func TestSecurityAuditRetentionAfterSegmentRecovery(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := securityAuditFixture(t, dialect)
			actor := SecurityAuditActor{UserId: 42, Role: common.RoleRootUser, Username: "operator"}
			now := common.GetTimestamp()
			appendSecurityAuditRow(t, AuditLog{CreatedAt: now - 30*86400, Category: AuditCategorySecurity})
			kept := appendSecurityAuditRow(t, AuditLog{CreatedAt: now - 5*86400, Category: AuditCategorySecurity, Content: "retained history"})
			common.CryptoSecret = "synthetic-audit-second"
			_, err := startSecurityAuditSegment(t.Context(), db, actor, 1)
			require.NoError(t, err)

			deleted, err := TrimSecurityAuditRetention(t.Context(), 10, actor)
			require.NoError(t, err)
			require.EqualValues(t, 1, deleted)
			state := GetSecurityAuditChainState(t.Context())
			require.True(t, state.Verifiable, state.Reason)
			assert.EqualValues(t, 1, state.PreviousKeyRows)
			assert.EqualValues(t, 2, state.VerifiedRows)
			var retained AuditLog
			require.NoError(t, db.Where("event_id = ?", kept.EventId).Take(&retained).Error)
			assert.Equal(t, kept.ChainHash, retained.ChainHash)

			deleted, err = TrimSecurityAuditRetention(t.Context(), 1, actor)
			require.NoError(t, err)
			assert.EqualValues(t, 1, deleted)
			state = GetSecurityAuditChainState(t.Context())
			require.True(t, state.Verifiable, state.Reason)
			assert.Zero(t, state.PreviousKeyRows)
			assert.EqualValues(t, 3, state.VerifiedRows)
			assert.Equal(t, state.VerifiedRows, state.TotalRows)
			deleted, err = TrimSecurityAuditRetention(t.Context(), 1, actor)
			require.NoError(t, err)
			assert.Zero(t, deleted)
		})
	}
}

func TestSecurityAuditRetentionTrimsPrefixOnly(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := securityAuditFixture(t, dialect)
			now := common.GetTimestamp()
			// The fixture spans the cutoff: four rows are older than 10 days and
			// three are inside it.
			for i := range 4 {
				appendSecurityAuditRow(t, AuditLog{
					EventId: fmt.Sprintf("evt-old-%d", i), UserId: 6, Username: "root", ActorRole: common.RoleRootUser,
					CreatedAt: now - int64(30-i*5)*86400, Category: AuditCategoryOperation, Action: "channel.update",
					Ip: "203.0.113.40", Success: true, Status: 200,
				})
			}
			for i := range 3 {
				appendSecurityAuditRow(t, AuditLog{
					EventId: fmt.Sprintf("evt-fresh-%d", i), UserId: 6, Username: "root", ActorRole: common.RoleRootUser,
					CreatedAt: now - int64(i+1)*86400, Category: AuditCategoryOperation, Action: "channel.update",
					Ip: "203.0.113.40", Success: true, Status: 200,
				})
			}

			deleted, err := TrimSecurityAuditRetention(context.Background(), 10, SecurityAuditActor{
				UserId: 1, Username: "root", Role: common.RoleRootUser, Ip: "203.0.113.40", AuthMethod: "session",
			})
			require.NoError(t, err)
			require.EqualValues(t, 4, deleted, "only the rows older than the cutoff are trimmed")

			var retained int64
			require.NoError(t, db.Model(&AuditLog{}).Where("action = ?", "channel.update").Count(&retained).Error)
			assert.EqualValues(t, 3, retained, "rows inside the retention window are untouched")

			verification, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.True(t, verification.Supported)
			assert.Greater(t, verification.RetainedFromSeq, int64(1), "a trimmed prefix is reported, not hidden")
			assert.True(t, verification.Verifiable, "a deleted prefix is a retention fact, not a break: %+v", verification)
			assert.Zero(t, verification.FirstBrokenSeq)
			assert.Zero(t, verification.MissingToSeq)

			var checkpoint int64
			require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", AuditChainCheckpointEventId).Count(&checkpoint).Error)
			assert.EqualValues(t, 1, checkpoint, "retention keeps the checkpoint that anchors the suffix")
		})
	}
}

func TestSecurityAuditSummaryAndChainState(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			securityAuditFixture(t, dialect)
			now := common.GetTimestamp()
			appendSecurityAuditRow(t, AuditLog{EventId: "evt-old", CreatedAt: now - 3*86400, Category: AuditCategoryOperation, Action: "channel.update", Success: true})
			appendSecurityAuditRow(t, AuditLog{EventId: "evt-recent", CreatedAt: now - 60, Category: AuditCategoryOperation, Action: "channel.update", Success: false})

			summary, err := GetSecurityAuditSummary(context.Background(), common.RoleRootUser)
			require.NoError(t, err)
			assert.EqualValues(t, 2, summary.Total, "internal checkpoint rows never inflate the business total")
			assert.EqualValues(t, 1, summary.Last24h)
			assert.True(t, summary.Chain.Supported)
			assert.True(t, summary.Chain.Verifiable)
			assert.EqualValues(t, 2, summary.Chain.VerifiedRows)

			settings := GetSecurityAuditSettings(context.Background())
			assert.Equal(t, SecurityAuditRetentionMaxDays, settings.RetentionMaxDays)
			assert.Equal(t, 0, settings.RetentionMinDays)
			assert.True(t, settings.Chain.Supported)
			assert.False(t, settings.Chain.Partial)
		})
	}
}

func TestSecurityAuditOverviewBucketsMatchTheRetainedWindow(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			securityAuditFixture(t, dialect)
			now := common.GetTimestamp()
			// One row per predicate so an off-by-one in the merged aggregate shows up.
			appendSecurityAuditRow(t, AuditLog{EventId: "evt-old-login-ok", CreatedAt: now - 3*86400, Category: AuditCategoryLogin, Action: "user.login", Ip: "192.0.2.10", Success: true})
			appendSecurityAuditRow(t, AuditLog{EventId: "evt-old-login-fail", CreatedAt: now - 2*86400, Category: AuditCategoryLogin, Action: "user.login", Ip: "192.0.2.10", Success: false})
			appendSecurityAuditRow(t, AuditLog{EventId: "evt-recent-login-ok", CreatedAt: now - 60, Category: AuditCategoryLogin, Action: "user.login", Ip: "192.0.2.11", Success: true})
			appendSecurityAuditRow(t, AuditLog{EventId: "evt-recent-login-fail", CreatedAt: now - 30, Category: AuditCategoryLogin, Action: "user.login", Ip: "192.0.2.11", Success: false})
			appendSecurityAuditRow(t, AuditLog{EventId: "evt-security-fail", CreatedAt: now - 120, Category: AuditCategorySecurity, Action: "user.password_change", Ip: "192.0.2.12", Success: false})
			appendSecurityAuditRow(t, AuditLog{EventId: "evt-operation", CreatedAt: now - 10, Category: AuditCategoryOperation, Action: "channel.update", Ip: "192.0.2.12", Success: true})

			overview, err := GetSecurityAuditOverviewFor(context.Background(), common.RoleRootUser, now, "7d")
			require.NoError(t, err)
			assert.EqualValues(t, 6, overview.Total)
			assert.Equal(t, SecurityAuditOutcomeCounts{Total: 4, Success: 2, Failure: 2}, overview.Last24h)
			assert.EqualValues(t, 2, overview.FailedLogins, "only login-category failures count as failed logins")
			assert.EqualValues(t, 3, overview.HighRisk, "login and security failures together")
			assert.Equal(t, now-3*86400, overview.Coverage.CoverageStartedAt, "coverage starts at the earliest visible business row, not at the window edge")
			assert.Equal(t, []SecurityAuditCategoryCount{
				{Category: AuditCategoryLogin, Count: 4, SuccessCount: 2, FailureCount: 2},
				{Category: AuditCategorySecurity, Count: 1, SuccessCount: 0, FailureCount: 1},
				{Category: AuditCategoryOperation, Count: 1, SuccessCount: 1, FailureCount: 0},
			}, overview.Categories)
			require.Len(t, overview.TopIPs, 3)
			for _, entry := range overview.TopIPs {
				assert.Equal(t, entry.Count-entry.FailureCount, entry.SuccessCount, "top IP totals keep success and failure summing to the count")
			}
			// Equal counts sort by IP ascending; the production order is kept.
			assert.Equal(t, SecurityAuditIPCount{IP: "192.0.2.10", Count: 2, SuccessCount: 1, FailureCount: 1}, overview.TopIPs[0])
			assert.Equal(t, SecurityAuditIPCount{IP: "192.0.2.11", Count: 2, SuccessCount: 1, FailureCount: 1}, overview.TopIPs[1])
			assert.Equal(t, SecurityAuditIPCount{IP: "192.0.2.12", Count: 2, SuccessCount: 1, FailureCount: 1}, overview.TopIPs[2])
		})
	}
}

func TestSecurityAuditOverviewCoverageStartsBeforeTheWindow(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	now := common.GetTimestamp()
	appendSecurityAuditRow(t, AuditLog{EventId: "evt-old-visible", CreatedAt: now - 10*86400, Category: AuditCategoryOperation, Action: "channel.update", Success: true})
	appendSecurityAuditRow(t, AuditLog{EventId: "evt-recent-visible", CreatedAt: now - 86400, Category: AuditCategoryOperation, Action: "channel.update", Success: true})

	overview, err := GetSecurityAuditOverviewFor(context.Background(), common.RoleRootUser, now, "7d")
	require.NoError(t, err)
	assert.EqualValues(t, 1, overview.Total, "only the row inside the 7-day window counts")
	assert.Equal(t, now-10*86400, overview.Coverage.CoverageStartedAt, "coverage still starts at the oldest visible row")

	// Only a row older than the window: zero counts, but coverage stays set.
	require.NoError(t, LOG_DB.Model(&AuditLog{}).Where("event_id = ?", "evt-recent-visible").Delete(&AuditLog{}).Error)
	overview, err = GetSecurityAuditOverviewFor(context.Background(), common.RoleRootUser, now, "7d")
	require.NoError(t, err)
	assert.EqualValues(t, 0, overview.Total)
	assert.Equal(t, now-10*86400, overview.Coverage.CoverageStartedAt, "coverage is not reset to zero when every row is outside the window")
}

func TestSecurityAuditAggregatesUseBoundBooleanParameters(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	// A PostgreSQL log database with a SQLite or MySQL primary keeps
	// commonTrueVal/commonFalseVal at 1/0; the aggregate must bind booleans
	// instead of splicing those literals into a boolean comparison. The
	// callback runs after the SQL is compiled and before it is logged, so the
	// captured statement still carries placeholders instead of rendered values.
	logDB := LOG_DB
	var compiled []string
	var capturedVars [][]any
	capture := func(tx *gorm.DB) {
		if tx.Statement != nil {
			compiled = append(compiled, tx.Statement.SQL.String())
			capturedVars = append(capturedVars, append([]any(nil), tx.Statement.Vars...))
		}
	}
	const callback = "test:security-audit-capture-sql"
	// The overview aggregate and top IP aggregate are Scan queries, which GORM
	// v1.25 runs through the Row callback; Count-based queries go through the
	// Query callback. Capture both so the two aggregates are always present.
	require.NoError(t, logDB.Callback().Query().After("gorm:query").Register(callback, capture))
	require.NoError(t, logDB.Callback().Row().After("gorm:row").Register(callback, capture))
	t.Cleanup(func() {
		assert.NoError(t, logDB.Callback().Query().Remove(callback))
		assert.NoError(t, logDB.Callback().Row().Remove(callback))
	})

	appendSecurityAuditRow(t, AuditLog{EventId: "evt-bound", CreatedAt: common.GetTimestamp() - 60, Category: AuditCategoryLogin, Action: "user.login", Ip: "192.0.2.13", Success: false})
	captured := len(compiled)
	_, err := GetSecurityAuditOverviewFor(context.Background(), common.RoleRootUser, common.GetTimestamp(), "7d")
	require.NoError(t, err)
	_, err = GetSecurityAuditSummary(context.Background(), common.RoleRootUser)
	require.NoError(t, err)

	overviewAggregate, topIPAggregate := false, false
	overviewBoolVars, topIPBoolVars := 0, 0
	for i, sql := range compiled[captured:] {
		lower := strings.ToLower(sql)
		if !strings.Contains(lower, "audit_logs") || strings.Contains(lower, "chain_seq") || strings.Contains(lower, "chain_generation") {
			continue
		}
		assert.NotContains(t, lower, "success = 1", "boolean columns must not be compared with a spliced literal")
		assert.NotContains(t, lower, "success = 0")
		assert.NotContains(t, lower, "success =  THEN", "an uninitialized boolean literal must not reach SQL")
		boolVars := 0
		for _, value := range capturedVars[captured+i] {
			if _, ok := value.(bool); ok {
				boolVars++
			}
		}
		switch {
		case strings.Contains(lower, "sum(case when") && strings.Contains(lower, "failed_logins"):
			overviewAggregate = true
			overviewBoolVars = boolVars
		case strings.Contains(lower, "sum(case when") && strings.Contains(lower, "failure_count") && strings.Contains(lower, "group by"):
			topIPAggregate = true
			topIPBoolVars = boolVars
		}
	}
	require.True(t, overviewAggregate, "the overview aggregate statement was captured through Scan: %v", compiled[captured:])
	require.True(t, topIPAggregate, "the top IP aggregate statement was captured through Scan: %v", compiled[captured:])
	// ok24h + 4 category successes + failed logins + high risk: all success
	// comparisons bind Go bools. The top IP failure_count predicate is checked
	// separately below.
	assert.GreaterOrEqual(t, overviewBoolVars, 7, "overview success comparisons must bind bool values")
	assert.GreaterOrEqual(t, topIPBoolVars, 1, "top IP failure_count must bind a bool value")
}

func TestSecurityAuditSummaryScansTheAuditTableOnce(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	now := common.GetTimestamp()
	appendSecurityAuditRow(t, AuditLog{EventId: "evt-recent", CreatedAt: now - 60, Category: AuditCategoryOperation, Action: "channel.update", Success: true})

	// Both paths verify the audit chain, and chain verification legitimately
	// runs its own Counts on audit_logs (TotalRows filters only the checkpoint
	// event id, not chain columns). Measure the chain baseline on this same
	// fixture through the exported settings call and subtract it, keeping a
	// strict assertion on business scans. The logger records the final rendered
	// SQL, which carries the lowercase count(*) GORM generates for Count() on
	// every dialect.
	var sqlLog strings.Builder
	listener := logger.New(log.New(&sqlLog, "", 0), logger.Config{LogLevel: logger.Info})
	previous := LOG_DB
	LOG_DB = previous.Session(&gorm.Session{Logger: listener})
	t.Cleanup(func() { LOG_DB = previous })
	businessScans := func() int {
		count := 0
		for _, line := range strings.Split(sqlLog.String(), "\n") {
			lower := strings.ToLower(line)
			if !strings.Contains(lower, "audit_logs") || strings.Contains(lower, "chain_seq") || strings.Contains(lower, "chain_generation") {
				continue
			}
			if strings.Contains(lower, "count(*)") {
				count++
			}
		}
		return count
	}
	verifyBaseline := func() int {
		sqlLog.Reset()
		_ = GetSecurityAuditSettings(context.Background())
		return businessScans()
	}
	base := verifyBaseline()

	sqlLog.Reset()
	summary, err := GetSecurityAuditSummary(context.Background(), common.RoleRootUser)
	require.NoError(t, err)
	assert.EqualValues(t, 1, summary.Total)
	assert.EqualValues(t, 1, summary.Last24h)
	assert.Equal(t, 1, businessScans()-base,
		"summary reads the business audit rows in one aggregate instead of one COUNT per window (chain baseline %d): %s", base, sqlLog.String())

	sqlLog.Reset()
	overview, err := GetSecurityAuditOverviewFor(context.Background(), common.RoleRootUser, now, "7d")
	require.NoError(t, err)
	assert.EqualValues(t, 1, overview.Total)
	assert.Equal(t, 2, businessScans()-base,
		"overview uses one aggregate plus the counting top IP GROUP BY, not one COUNT per bucket (chain baseline %d): %s", base, sqlLog.String())
}
