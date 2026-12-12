package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// sealSecurityAuditRetentionFixture seals the current generation so retention
// has a verifiable boundary to trim against.
func sealSecurityAuditRetentionFixture(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		head, err := LockAuditChain(tx)
		if err != nil {
			return err
		}
		return SealAuditChainGeneration(tx, head, "retention-test")
	}))
}

// Audit rows are ordered by chain sequence, not by wall clock. A row appended
// later can carry an older timestamp, so retention must trim the contiguous
// expired prefix and stop at the first retained row. Using MAX(seq) of expired
// rows instead would delete a newer row that sits at a lower sequence and leave
// a hole in the chain.
func TestSecurityAuditRetentionTrimsContiguousPrefix(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			securityAuditFixture(t, dialect)
			// Retention trims the current chain generation; a chain that has never
			// been sealed has no verifiable boundary and is left to a clear.
			sealSecurityAuditRetentionFixture(t)
			now := common.GetTimestamp()
			const days = 10
			old := now - int64(days+5)*86400
			fresh := now - 86400

			// Sequence 1..3 are expired, sequence 4 is retained, and sequences
			// 5..6 arrive afterwards with an older timestamp than sequence 4.
			// The expiry boundary must stop at sequence 4.
			for _, entry := range []struct {
				at      int64
				eventId string
			}{
				{old, "retention-old-1"},
				{old, "retention-old-2"},
				{old, "retention-old-3"},
				{fresh, "retention-fresh-4"},
				{old, "retention-late-old-5"},
				{old, "retention-late-old-6"},
			} {
				row := appendSecurityAuditRow(t, AuditLog{
					EventId: entry.eventId, CreatedAt: entry.at,
					Category: AuditCategoryOperation, Action: "option.update", Success: true, Content: entry.eventId,
				})
				require.NotNil(t, row)
			}
			var retainedBefore int64
			require.NoError(t, LOG_DB.Model(&AuditLog{}).Count(&retainedBefore).Error)

			deleted, err := TrimSecurityAuditRetention(t.Context(), days, SecurityAuditActor{
				Username: "retention-operator", AuthMethod: "session",
			})
			require.NoError(t, err)
			assert.EqualValues(t, 3, deleted, "only the contiguous expired prefix is trimmed")

			for _, eventId := range []string{"retention-fresh-4", "retention-late-old-5", "retention-late-old-6"} {
				var count int64
				require.NoError(t, LOG_DB.Model(&AuditLog{}).Where("event_id = ?", eventId).Count(&count).Error)
				assert.EqualValues(t, 1, count, "%s must survive: it follows a retained row in append order", eventId)
			}
			for _, eventId := range []string{"retention-old-1", "retention-old-2", "retention-old-3"} {
				var count int64
				require.NoError(t, LOG_DB.Model(&AuditLog{}).Where("event_id = ?", eventId).Count(&count).Error)
				assert.Zero(t, count, "%s belongs to the expired prefix", eventId)
			}

			// The retained suffix still verifies: trimming never re-signs.
			verification, err := VerifyAuditChain(t.Context())
			require.NoError(t, err)
			assert.True(t, verification.Supported)
			assert.True(t, verification.Verifiable, "reason: %s", verification.Reason)
			assert.Greater(t, verification.RetainedFromSeq, int64(3), "the trimmed prefix is reported as a retention fact")

			// A second run with nothing else expired is a no-op.
			again, err := TrimSecurityAuditRetention(t.Context(), days, SecurityAuditActor{Username: "retention-operator"})
			require.NoError(t, err)
			assert.Zero(t, again)

			var retainedAfter int64
			require.NoError(t, LOG_DB.Model(&AuditLog{}).Count(&retainedAfter).Error)
			assert.Equal(t, retainedBefore-int64(deleted)+1, retainedAfter, "one retention record is appended")
		})
	}
}

// Pre-chain legacy rows have no sequence, so retention leaves them untouched.
func TestSecurityAuditRetentionSkipsLegacyGeneration(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	now := common.GetTimestamp()
	require.NoError(t, LOG_DB.Create(&AuditLog{
		EventId: "retention-legacy", CreatedAt: now - 90*86400,
		Category: AuditCategoryOperation, Action: "option.update", Success: true,
	}).Error)
	deleted, err := TrimSecurityAuditRetention(t.Context(), 10, SecurityAuditActor{})
	require.NoError(t, err)
	assert.Zero(t, deleted)
	var count int64
	require.NoError(t, LOG_DB.Model(&AuditLog{}).Where("event_id = ?", "retention-legacy").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

// Retention is bounded: a value outside the supported range deletes nothing,
// and the cutoff never moves into the future for an out-of-range day value.
func TestSecurityAuditRetentionBounds(t *testing.T) {
	securityAuditFixture(t, "sqlite")
	now := time.Now()
	for _, days := range []int{0, -1} {
		deleted, err := TrimSecurityAuditRetention(t.Context(), days, SecurityAuditActor{})
		require.NoError(t, err)
		assert.Zero(t, deleted)
	}
	assert.Zero(t, SecurityAuditRetentionCutoff(0, now), "zero keeps every row")
	assert.Equal(t, now.Unix()-int64(SecurityAuditRetentionMaxDays)*86400,
		SecurityAuditRetentionCutoff(SecurityAuditRetentionMaxDays+1000, now),
		"an oversized value is clamped to the supported maximum instead of widening it")
}
