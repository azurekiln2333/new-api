package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var prehashTestRunID = time.Now().UnixNano()

func prehashTestFingerprint(value string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", prehashTestRunID, value)))
	return hex.EncodeToString(sum[:])
}

// C4: a message hash confirmed as violating blocks the same content
// synchronously, without an AI call.
//
// Guardrail (PRD): only a self-contained violating message above the minimum
// length, or a root-confirmed message, may enter this global list. A contextual
// or multi-turn hit stays session/turn evidence and suspicion; a benign short
// continuation such as "continue" must never become a global block.
//
// The gate takes a reviewer verdict object (not a boolean the relay could forge)
// or a root actor resolved from the authenticated request. Message identity comes
// from R10; these tests pass fingerprints in directly because R10's hash API is
// not in this worktree yet, and the gate is independent of how the fingerprint
// was computed.

func prehashSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&PrehashBlockedMessage{}))
	previous := DB
	DB = db
	t.Cleanup(func() {
		DB = previous
		_ = sqlDB.Close()
	})
	return db
}

func TestPrehashReviewerVerdictGate(t *testing.T) {
	prehashSQLite(t)
	now := time.Now().Unix()

	// A contextual hit never enters the global list, whatever its length.
	err := AdmitPrehashMessage(PrehashAdmission{
		Fingerprint: prehashTestFingerprint("fp-contextual"), Source: PrehashSourceReviewer,
		Verdict: PrehashReviewerVerdict{SelfContained: false, Length: 4000, Category: "banned-word"},
		Now:     now,
	})
	require.ErrorIs(t, err, ErrPrehashNotSelfContained)

	// A self-contained but short message is a benign continuation candidate.
	err = AdmitPrehashMessage(PrehashAdmission{
		Fingerprint: prehashTestFingerprint("fp-short"), Source: PrehashSourceReviewer,
		Verdict: PrehashReviewerVerdict{SelfContained: true, Length: 8, Category: "banned-word"},
		Now:     now,
	})
	require.ErrorIs(t, err, ErrPrehashTooShort)

	// A self-contained message at the minimum is admitted.
	require.NoError(t, AdmitPrehashMessage(PrehashAdmission{
		Fingerprint: prehashTestFingerprint("fp-long"), Source: PrehashSourceReviewer,
		Verdict: PrehashReviewerVerdict{SelfContained: true, Length: PrehashMinimumSelfContainedRunes, Category: "banned-word"},
		Now:     now,
	}))
	entry, matched, err := MatchPrehashMessage(prehashTestFingerprint("fp-long"))
	require.NoError(t, err)
	require.True(t, matched)
	assert.Equal(t, "banned-word", entry.Category)
	assert.Equal(t, PrehashSourceReviewer, entry.Source)
	assert.Zero(t, entry.ConfirmedBy, "a reviewer admission names no administrator")
}

// TestPrehashRootConfirmationRequiresRealRoot is your ruling: a caller-supplied
// user id is not authority, and admin is not root.
func TestPrehashRootConfirmationRequiresRealRoot(t *testing.T) {
	prehashSQLite(t)
	now := time.Now().Unix()
	shortMessage := PrehashReviewerVerdict{SelfContained: false, Length: 3, Category: "banned-word"}

	for _, actor := range []struct {
		name string
		role int
		id   int
	}{
		{"anonymous", 0, 0},
		{"common user", common.RoleCommonUser, 5},
		{"admin, not root", common.RoleAdminUser, 2},
		{"root role without actor id", common.RoleRootUser, 0},
	} {
		err := AdmitPrehashMessage(PrehashAdmission{
			Fingerprint: prehashTestFingerprint("fp-root-" + actor.name), Source: PrehashSourceRoot,
			Verdict: shortMessage, ActorRole: actor.role, ActorUserID: actor.id, Now: now,
		})
		require.ErrorIs(t, err, ErrPrehashRootRequired, actor.name)
	}

	// A real root confirmation overrides both reviewer gates.
	require.NoError(t, AdmitPrehashMessage(PrehashAdmission{
		Fingerprint: prehashTestFingerprint("fp-root-real"), Source: PrehashSourceRoot,
		Verdict: shortMessage, ActorRole: common.RoleRootUser, ActorUserID: 1, Now: now,
	}))
	entry, matched, err := MatchPrehashMessage(prehashTestFingerprint("fp-root-real"))
	require.NoError(t, err)
	require.True(t, matched, "root may confirm a message the automatic gate rejects")
	assert.Equal(t, PrehashSourceRoot, entry.Source)
	assert.Equal(t, 1, entry.ConfirmedBy, "the confirming root actor is recorded")
}

// TestPrehashSameShortMessageInTwoContexts is the guardrail's concrete case.
func TestPrehashSameShortMessageInTwoContexts(t *testing.T) {
	prehashSQLite(t)
	now := time.Now().Unix()
	// The same text, once as a contextual hit inside an abusive session.
	err := AdmitPrehashMessage(PrehashAdmission{
		Fingerprint: prehashTestFingerprint("fp-continue"), Source: PrehashSourceReviewer,
		Verdict: PrehashReviewerVerdict{SelfContained: false, Length: len("continue"), Category: "jailbreak"},
		Now:     now,
	})
	require.ErrorIs(t, err, ErrPrehashNotSelfContained)
	_, matched, err := MatchPrehashMessage(prehashTestFingerprint("fp-continue"))
	require.NoError(t, err)
	assert.False(t, matched, "a contextual hit must not block the same text standalone")
}

func TestPrehashMatchAndIdempotentAdmission(t *testing.T) {
	prehashSQLite(t)
	now := time.Now().Unix()
	admission := PrehashAdmission{
		Fingerprint: prehashTestFingerprint("fp-dup"), Source: PrehashSourceReviewer,
		Verdict:         PrehashReviewerVerdict{SelfContained: true, Length: PrehashMinimumSelfContainedRunes + 10, Category: "banned-word"},
		EvidenceEventID: "evt-1", Now: now,
	}
	require.NoError(t, AdmitPrehashMessage(admission))
	admission.Now = now + 60
	admission.EvidenceEventID = "evt-2"
	require.NoError(t, AdmitPrehashMessage(admission), "a repeated confirmation is not an error")

	entry, matched, err := MatchPrehashMessage(prehashTestFingerprint("fp-dup"))
	require.NoError(t, err)
	require.True(t, matched)
	assert.Equal(t, "evt-1", entry.EvidenceEventID, "the first decision keeps its provenance")
	assert.Equal(t, now, entry.CreatedAt)

	_, matched, err = MatchPrehashMessage(prehashTestFingerprint("fp-unknown"))
	require.NoError(t, err)
	assert.False(t, matched)
	_, matched, err = MatchPrehashMessage("")
	require.NoError(t, err)
	assert.False(t, matched, "a request without message identity is never blocked")
}

func TestPrehashRejectsInvalidInput(t *testing.T) {
	prehashSQLite(t)
	now := time.Now().Unix()
	for _, fingerprint := range []string{"", "  ", "not-a-hash", strings.Repeat("a", 63), strings.Repeat("g", 64)} {
		err := AdmitPrehashMessage(PrehashAdmission{
			Fingerprint: fingerprint, Source: PrehashSourceReviewer,
			Verdict: PrehashReviewerVerdict{SelfContained: true, Length: PrehashMinimumSelfContainedRunes},
			Now:     now,
		})
		require.ErrorIs(t, err, ErrPrehashFingerprintInvalid, "%q", fingerprint)
	}
	_, matched, err := MatchPrehashMessage(strings.Repeat("a", 64))
	require.NoError(t, err)
	assert.False(t, matched, "a syntactically valid but unlisted digest does not match")
	err = AdmitPrehashMessage(PrehashAdmission{Fingerprint: prehashTestFingerprint("fp-unknown-source"), Source: "auto", Now: now})
	require.ErrorIs(t, err, ErrPrehashSourceInvalid, "a bare caller boolean/source is not an admission path")
}

func TestPrehashStoresNoMessageText(t *testing.T) {
	db := prehashSQLite(t)
	now := time.Now().Unix()
	require.NoError(t, AdmitPrehashMessage(PrehashAdmission{
		Fingerprint: prehashTestFingerprint("fp-no-text"), Source: PrehashSourceReviewer,
		Verdict:         PrehashReviewerVerdict{SelfContained: true, Length: PrehashMinimumSelfContainedRunes, Category: "banned-word"},
		EvidenceEventID: "evt-2", Now: now,
	}))
	var stored PrehashBlockedMessage
	require.NoError(t, db.Where("fingerprint = ?", prehashTestFingerprint("fp-no-text")).Take(&stored).Error)
	encoded, err := common.Marshal(stored)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "\"text\"")
	assert.NotContains(t, string(encoded), "\"content\"")
	assert.NotContains(t, string(encoded), "fingerprint", "the fingerprint is not even serialized")
}

func TestPrehashDeleteAndClearRequireRoot(t *testing.T) {
	db := prehashSQLite(t)
	now := time.Now().Unix()
	for _, fingerprint := range []string{"fp-a", "fp-b", "fp-c"} {
		require.NoError(t, AdmitPrehashMessage(PrehashAdmission{
			Fingerprint: prehashTestFingerprint(fingerprint), Source: PrehashSourceReviewer,
			Verdict: PrehashReviewerVerdict{SelfContained: true, Length: PrehashMinimumSelfContainedRunes},
			Now:     now,
		}))
	}
	for _, role := range []int{0, common.RoleCommonUser, common.RoleAdminUser} {
		_, err := DeletePrehashMessages([]string{prehashTestFingerprint("fp-a")}, role)
		require.ErrorIs(t, err, ErrPrehashRootRequired, "role %d may not delete", role)
		_, err = ClearPrehashMessages(role)
		require.ErrorIs(t, err, ErrPrehashRootRequired, "role %d may not clear", role)
	}
	var count int64
	require.NoError(t, db.Model(&PrehashBlockedMessage{}).Count(&count).Error)
	assert.EqualValues(t, 3, count, "refused deletions change nothing")

	deleted, err := DeletePrehashMessages([]string{prehashTestFingerprint("fp-a"), prehashTestFingerprint("fp-missing")}, common.RoleRootUser)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted, "only existing entries count")
	_, matched, err := MatchPrehashMessage(prehashTestFingerprint("fp-a"))
	require.NoError(t, err)
	assert.False(t, matched)

	cleared, err := ClearPrehashMessages(common.RoleRootUser)
	require.NoError(t, err)
	assert.EqualValues(t, 2, cleared)
	entries, err := ListPrehashMessages(10)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// TestPrehashGateDatabaseMatrix runs the admission and match path on real SQLite,
// MySQL and PostgreSQL, fresh and migrated twice, independent of R10.
func TestPrehashGateDatabaseMatrix(t *testing.T) {
	for _, test := range []struct {
		name string
		env  string
		db   common.DatabaseType
	}{
		{name: "sqlite", db: common.DatabaseTypeSQLite},
		{name: "mysql", env: "TEST_MYSQL_DSN", db: common.DatabaseTypeMySQL},
		{name: "postgres", env: "TEST_POSTGRES_DSN", db: common.DatabaseTypePostgreSQL},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := openPrehashDatabase(t, test.name, test.env, test.db)
			previous := DB
			table := fmt.Sprintf("prehash_test_%d_%s", prehashTestRunID, test.name)
			testDB := db.Table(table)
			DB = testDB
			t.Cleanup(func() { DB = previous })
			t.Cleanup(func() { assert.NoError(t, testDB.Migrator().DropTable(table)) })
			for range 2 {
				require.NoError(t, testDB.AutoMigrate(&PrehashBlockedMessage{}), "migration must be idempotent")
			}
			var version string
			query := "SELECT version()"
			if test.db == common.DatabaseTypeSQLite {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, testDB.Raw(query).Scan(&version).Error)
			t.Logf("C4 prehash store: %s %s", test.name, version)

			now := time.Now().Unix()
			require.NoError(t, AdmitPrehashMessage(PrehashAdmission{
			Fingerprint: prehashTestFingerprint(fmt.Sprintf("fp-%s-long", test.name)), Source: PrehashSourceReviewer,
				Verdict: PrehashReviewerVerdict{SelfContained: true, Length: PrehashMinimumSelfContainedRunes, Category: "banned-word"},
				Now:     now,
			}))
			require.NoError(t, AdmitPrehashMessage(PrehashAdmission{
				Fingerprint: prehashTestFingerprint(fmt.Sprintf("fp-%s-long", test.name)), Source: PrehashSourceReviewer,
				Verdict: PrehashReviewerVerdict{SelfContained: true, Length: PrehashMinimumSelfContainedRunes, Category: "banned-word"},
				Now:     now + 30,
			}), "duplicate admission is idempotent on every engine")
			require.ErrorIs(t, AdmitPrehashMessage(PrehashAdmission{
				Fingerprint: prehashTestFingerprint(fmt.Sprintf("fp-%s-short", test.name)), Source: PrehashSourceReviewer,
				Verdict: PrehashReviewerVerdict{SelfContained: true, Length: 4, Category: "banned-word"},
				Now:     now,
			}), ErrPrehashTooShort)

			entry, matched, err := MatchPrehashMessage(prehashTestFingerprint(fmt.Sprintf("fp-%s-long", test.name)))
			require.NoError(t, err)
			require.True(t, matched)
			assert.Equal(t, now, entry.CreatedAt, "the original row survives a duplicate")
			var count int64
			require.NoError(t, testDB.Model(&PrehashBlockedMessage{}).
				Where("fingerprint = ?", prehashTestFingerprint(fmt.Sprintf("fp-%s-long", test.name))).Count(&count).Error)
			assert.EqualValues(t, 1, count, "no duplicate row was created")
			_, matched, err = MatchPrehashMessage(prehashTestFingerprint("fp-never-admitted"))
			require.NoError(t, err)
			assert.False(t, matched)
		})
	}
}

func openPrehashDatabase(t *testing.T, name, env string, databaseType common.DatabaseType) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector
	switch name {
	case "sqlite":
		driver = sqlite.Open(":memory:")
	default:
		dsn := strings.TrimSpace(os.Getenv(env))
		if dsn == "" {
			t.Skip(env + " is not configured")
		}
		if name == "mysql" {
			driver = mysql.Open(dsn)
		} else {
			driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
		}
	}
	db, err := gorm.Open(driver, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if databaseType == common.DatabaseTypeSQLite {
		sqlDB.SetMaxOpenConns(1)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}
