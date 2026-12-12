package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The LIKE escape character must not be a backslash: MySQL treats a trailing
// backslash inside a string literal as a quote escape, so ESCAPE '\' is a syntax
// error there and every contains filter returns 500 on MySQL while SQLite and
// PostgreSQL pass. The pattern must also escape the chosen character itself, or
// a user value containing it would widen the match.
func TestSecurityAuditLikePatternUsesPortableEscape(t *testing.T) {
	assert.Equal(t, "!", securityAuditLikeEscape)

	assert.Equal(t, "%plain%", securityAuditLikePattern("plain"),
		"an ordinary value is wrapped in the contains wildcards")
	assert.Equal(t, `%!%%`, securityAuditLikePattern("%"),
		"a user % matches itself instead of widening the match",
	)
	assert.Equal(t, `%!_%`, securityAuditLikePattern("_"))
	assert.Equal(t, `%!!%`, securityAuditLikePattern("!"),
		"the escape character is escaped first and stays literal")
	assert.Equal(t, `%a!!b!%c!_d%`, securityAuditLikePattern("a!b%c_d"),
		"escape character, percent and underscore are each escaped exactly once")
}

// Every contains filter must produce a statement the current dialect accepts.
// The regression is MySQL-only, so the assertion is that the query runs and
// returns the expected rows on each configured real database.
func TestSecurityAuditContainsFiltersRunOnEveryDialect(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			securityAuditFixture(t, dialect)
			require.NoError(t, DB.Create(&AuditLog{
				EventId: "escape-fixture", UserId: 1, Username: "escape-owner",
				ActorEmail: "escape_50%@example.com", CreatedAt: common.GetTimestamp(),
				Category: AuditCategoryOperation, Action: "option.update percent % literal",
				Route: "/api/option/", Success: true, Content: "100% literal",
			}).Error)
			require.NoError(t, DB.Create(&AuditLog{
				EventId: "escape-control", UserId: 2, Username: "control",
				ActorEmail: "control@example.com", CreatedAt: common.GetTimestamp(),
				Category: AuditCategoryOperation, Action: "channel.update",
				Route: "/api/channel/", Success: true, Content: "control",
			}).Error)

			for _, filter := range []SecurityAuditQuery{
				{ActorEmail: "_50%"},
				{Action: "percent %"},
				{Query: "100%"},
			} {
				page, err := QuerySecurityAuditLogs(context.Background(), filter, 1, 20, common.RoleRootUser)
				require.NoError(t, err, "filter %+v must run on %s", filter, dialect)
				require.EqualValues(t, 1, page.Total, "filter %+v must match the literal row only", filter)
				assert.Equal(t, "escape-fixture", page.Items[0].EventId)
			}
		})
	}
}

// A clear must fence the outbox before the generation seal, and the fence must
// survive that seal. Writing it with a second LockAuditChain call returns a
// different head, and sealing that stale head rewrites the checkpoint metadata
// without the fence — exactly the "fence swallowed" failure that lets cleared
// history reappear on the next delivery.
func TestSecurityAuditClearFenceSurvivesSeal(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := securityAuditFixture(t, dialect)
			require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
			sealSecurityAuditFixture(t)

			historical := &AuditEventOutbox{
				EventId: common.NewRequestId(), Category: AuditCategoryOperation,
				Action: "option.update", CreatedAt: common.GetTimestamp(), Success: true,
				Content: "pre-clear history",
			}
			require.NoError(t, DB.Create(historical).Error)
			appendSecurityAuditRow(t, AuditLog{
				EventId: "clear-fence-history", UserId: 1, Username: "history",
				CreatedAt: common.GetTimestamp(), Category: AuditCategoryOperation,
				Action: "option.update", Success: true,
			})

			watermarkBefore, err := AuditClearWatermark(context.Background())
			require.NoError(t, err)
			require.Zero(t, watermarkBefore)

			result, err := ClearSecurityAuditLogs(context.Background(), SecurityAuditClearRequest{
				Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
			})
			require.NoError(t, err)
			assert.NotEmpty(t, result.TombstoneEventId, "the tombstone is the first row of the new generation")

			watermark, err := AuditClearWatermark(context.Background())
			require.NoError(t, err)
			assert.Equal(t, historical.Id, watermark,
				"the committed checkpoint keeps the fence after the generation seal")

			// The chain stays consistent: the seal and the tombstone append both
			// validated the same metadata.
			verification, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.True(t, verification.Verifiable, "reason: %s", verification.Reason)

			// A delivery of the fenced obligation is refused, so cleared history
			// cannot be written back into the fresh generation.
			require.ErrorIs(t, WriteAuditLogEntry(WithAuditOutboxId(context.Background(), historical.Id), AuditLog{
				EventId: historical.EventId, UserId: 1, Username: "history",
				CreatedAt: historical.CreatedAt, Category: AuditCategoryOperation,
				Action: "option.update", Success: true,
			}), ErrAuditEventCleared, "a cleared obligation cannot reappear after the seal")
			require.ErrorIs(t, WriteAuditLogEntry(WithAuditOutboxId(context.Background(), historical.Id), AuditLog{
				EventId: common.NewRequestId(), UserId: 1, Username: "history",
				CreatedAt: historical.CreatedAt, Category: AuditCategoryOperation,
				Action: "option.update", Success: true,
			}), ErrAuditEventCleared)
		})
	}
}

// The checkpoint MAC covers the fence, so a fence cannot be lowered after the
// fact without the verification reporting a checkpoint fault.
func TestSecurityAuditClearFenceIsAuthenticated(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	require.NoError(t, DB.AutoMigrate(&AuditEventOutbox{}))
	sealSecurityAuditFixture(t)
	event := &AuditEventOutbox{
		EventId: common.NewRequestId(), Category: AuditCategoryOperation,
		Action: "option.update", CreatedAt: common.GetTimestamp(), Success: true,
	}
	require.NoError(t, DB.Create(event).Error)

	_, err := ClearSecurityAuditLogs(context.Background(), SecurityAuditClearRequest{
		Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
	})
	require.NoError(t, err)

	// Rewrite the stored fence without re-signing the checkpoint.
	var checkpoint AuditLog
	require.NoError(t, LOG_DB.Where("event_id = ?", AuditChainCheckpointEventId).Take(&checkpoint).Error)
	require.NotNil(t, checkpoint.Other.Chain)
	require.Equal(t, event.Id, checkpoint.Other.Chain.OutboxFenceSeq)
	lowered := *checkpoint.Other.Chain
	lowered.OutboxFenceSeq = 0
	require.NoError(t, LOG_DB.Model(&AuditLog{}).Where("id = ?", checkpoint.Id).
		Update("other", AuditOther{Chain: &lowered}).Error)

	require.Error(t, DB.Transaction(func(tx *gorm.DB) error {
		_, lockErr := LockAuditChain(tx)
		return lockErr
	}), "a lowered fence is a checkpoint fault the next writer must refuse")

	verification, err := VerifyAuditChain(context.Background())
	require.NoError(t, err)
	assert.False(t, verification.Verifiable, "an unauthenticated fence change is detectable")
}

// Retention records what it removed. The append refuses an entry without an
// event id and shares the delete's transaction, so a missing id rolls the whole
// trim back and retention silently deletes nothing forever.
func TestSecurityAuditRetentionAppendsTombstone(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			securityAuditFixture(t, dialect)
			sealSecurityAuditRetentionFixture(t)
			now := common.GetTimestamp()
			const days = 10
			appendSecurityAuditRow(t, AuditLog{
				EventId: "retention-tombstone-old", CreatedAt: now - int64(days+1)*86400,
				Category: AuditCategoryOperation, Action: "option.update", Success: true,
			})

			deleted, err := TrimSecurityAuditRetention(context.Background(), days, SecurityAuditActor{
				UserId: 1, Username: "retention-operator", Role: common.RoleRootUser,
			})
			require.NoError(t, err, "the retention append must not fail for a missing event id")
			assert.EqualValues(t, 1, deleted, "the trim commits instead of rolling back")

			var tombstone AuditLog
			require.NoError(t, LOG_DB.Where("action = ?", SecurityAuditActionRetention).Take(&tombstone).Error)
			assert.NotEmpty(t, tombstone.EventId, "the retention record carries a real event id")
			assert.Positive(t, tombstone.ChainSeq, "the retention record is chained, not a loose row")

			// A second run with the same cutoff is a no-op and never double-appends.
			again, err := TrimSecurityAuditRetention(context.Background(), days, SecurityAuditActor{})
			require.NoError(t, err)
			assert.Zero(t, again)
			var tombstones int64
			require.NoError(t, LOG_DB.Model(&AuditLog{}).Where("action = ?", SecurityAuditActionRetention).Count(&tombstones).Error)
			assert.EqualValues(t, 1, tombstones)
		})
	}
}

// A non-root viewer of the security audit API must see exactly the projection
// /api/audit already serves: root-actor rows are hidden and root_info is
// stripped. Without it, an admin holding only audit:read could list and open
// records the existing audit endpoint deliberately withholds.
func TestSecurityAuditViewerProjectionMatchesExistingAuditRead(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	appendSecurityAuditRow(t, AuditLog{
		EventId: "viewer-admin-row", UserId: 2, Username: "admin-actor", ActorRole: common.RoleAdminUser,
		CreatedAt: common.GetTimestamp(), Category: AuditCategorySecurity, Action: "channel.update", Success: true,
		Other: AuditOther{
			AdminInfo: &AuditAdminInfo{AdminID: 2, AdminUsername: "admin-actor", AdminRole: common.RoleAdminUser},
			RootInfo:  AuditFields{"root_secret_note": "root only"},
		},
	})
	appendSecurityAuditRow(t, AuditLog{
		EventId: "viewer-root-row", UserId: 1, Username: "root-actor", ActorRole: common.RoleRootUser,
		CreatedAt: common.GetTimestamp(), Category: AuditCategorySecurity, Action: "option.update", Success: true,
		Other: AuditOther{RootInfo: AuditFields{"root_secret_note": "root only"}},
	})

	adminPage := securityAuditQueryPageForAdmin(t, SecurityAuditQuery{}, 1, 20)
	require.EqualValues(t, 1, adminPage.Total, "an admin viewer never lists root-actor records")
	require.Len(t, adminPage.Items, 1)
	assert.Equal(t, "viewer-admin-row", adminPage.Items[0].EventId)
	assert.Nil(t, adminPage.Items[0].Other.RootInfo, "root_info is stripped for an admin viewer")
	assert.NotNil(t, adminPage.Items[0].Other.AdminInfo, "admin_info stays, matching the existing audit projection")

	_, err := GetSecurityAuditDetail(context.Background(), "viewer-root-row", false, common.RoleAdminUser)
	require.ErrorIs(t, err, ErrSecurityAuditRowNotFound,
		"opening a root-actor record by id is not a way around the list filter")

	adminDetail, err := GetSecurityAuditDetail(context.Background(), "viewer-admin-row", false, common.RoleAdminUser)
	require.NoError(t, err)
	assert.Nil(t, adminDetail.Other.RootInfo)

	rootPage := securityAuditQueryPage(t, SecurityAuditQuery{}, 1, 20)
	assert.EqualValues(t, 2, rootPage.Total, "root keeps the complete view")
	adminSummary, err := GetSecurityAuditSummary(context.Background(), common.RoleAdminUser)
	require.NoError(t, err)
	assert.EqualValues(t, 1, adminSummary.Total, "audit:read aggregates exclude root-actor rows")
	rootSummary, err := GetSecurityAuditSummary(context.Background(), common.RoleRootUser)
	require.NoError(t, err)
	assert.EqualValues(t, 2, rootSummary.Total, "root sees the complete aggregate")
	rootDetail, err := GetSecurityAuditDetail(context.Background(), "viewer-root-row", false, common.RoleRootUser)
	require.NoError(t, err)
	assert.NotNil(t, rootDetail.Other.RootInfo, "root still receives root_info")

	// The export must apply the same projection, or the download becomes the
	// bypass the list filter closes.
	var exported []string
	count, err := StreamSecurityAuditLogs(context.Background(), SecurityAuditQuery{}, common.RoleAdminUser,
		func(row *SecurityAuditExportRow) error {
			exported = append(exported, row.EventId)
			return nil
		})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.Equal(t, []string{"viewer-admin-row"}, exported)
}
