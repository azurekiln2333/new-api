package model

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDeleteOldLogBatchKeepsScanningPastAllBlockedPage proves 卡点 c: when the
// oldest page is entirely unprovable, the batch still reaches and deletes the
// deletable non-billing rows behind it instead of returning an error.
func TestDeleteOldLogBatchKeepsScanningPastAllBlockedPage(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && os.Getenv(map[string]string{"mysql": "TEST_MYSQL_DSN", "postgres": "TEST_POSTGRES_DSN"}[dialect]) == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openTotalCapacityTestDB(t, dialect)
			resetTotalCapacityTestSettings(t)

			// 100 unprovable refund rows fill the oldest page exactly.
			blocked := make([]Log, 0, 100)
			for i := range 100 {
				blocked = append(blocked, Log{UserId: totalCapacityTestUser, CreatedAt: 1000 + int64(i), Type: LogTypeRefund,
					Username: "capacity-user", ModelName: "capacity-model", Group: "default", Quota: 1,
					Other: strings.Repeat("b", 120)})
			}
			require.NoError(t, db.Create(&blocked).Error)
			seedTotalCapacityLogs(t, db, 20, 2000, 200)

			deleted, err := DeleteOldLogBatch(t.Context(), 3000, 100)
			require.NoError(t, err, "an all-blocked oldest page must not fail the batch")
			assert.EqualValues(t, 20, deleted, "the deletable rows after the blocked page are removed")

			var left int64
			require.NoError(t, db.Model(&Log{}).Where("user_id = ?", totalCapacityTestUser).Count(&left).Error)
			assert.EqualValues(t, 100, left, "the unprovable billing rows are skipped, not deleted")
			var nonBillingLeft int64
			require.NoError(t, db.Model(&Log{}).Where("user_id = ? AND type = ?", totalCapacityTestUser, LogTypeError).Count(&nonBillingLeft).Error)
			assert.Zero(t, nonBillingLeft)

			// A second call over the same blocked rows must be a no-op, not an
			// error and never a deletion of the blocked rows.
			again, err := DeleteOldLogBatch(t.Context(), 3000, 100)
			require.NoError(t, err)
			assert.Zero(t, again)
		})
	}
}
