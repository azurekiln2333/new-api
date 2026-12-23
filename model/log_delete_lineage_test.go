package model

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDeleteOldLogBatchSkipsLineagePendingAndDeletesNonBilling proves卡点 a:
// without the installed usage read lineage marker the batch still reclaims
// the non-billing rows behind the unprovable consume/refund rows instead of
// returning ErrUsageStatisticsNotReady for the whole page.
func TestDeleteOldLogBatchSkipsLineagePendingAndDeletesNonBilling(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && os.Getenv(map[string]string{"mysql": "TEST_MYSQL_DSN", "postgres": "TEST_POSTGRES_DSN"}[dialect]) == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openTotalCapacityTestDB(t, dialect)
			resetTotalCapacityTestSettings(t)

			// No lineage installed: InstallUsageStatisticsLineage is never called.
			billing := createCapacityLinkedUsageLog(t, db, 3101, 1000)
			refund := Log{UserId: totalCapacityTestUser, CreatedAt: 1001, Type: LogTypeRefund, Username: "capacity-user",
				ModelName: "capacity-model", Group: "default", Quota: 4, Other: strings.Repeat("r", 200)}
			require.NoError(t, db.Create(&refund).Error)
			seedTotalCapacityLogs(t, db, 5, 1002, 300)

			deleted, err := DeleteOldLogBatch(t.Context(), 2000, 100)
			require.NoError(t, err, "an unprovable billing row must not turn the whole batch into an error")
			assert.EqualValues(t, 5, deleted, "the non-billing rows behind the unprovable rows are reclaimed")

			var billingLeft, refundLeft int64
			require.NoError(t, db.Model(&Log{}).Where("id = ?", billing.Log.Id).Count(&billingLeft).Error)
			require.NoError(t, db.Model(&Log{}).Where("id = ?", refund.Id).Count(&refundLeft).Error)
			assert.EqualValues(t, 1, billingLeft, "a consume row without lineage is never deleted")
			assert.EqualValues(t, 1, refundLeft, "a refund row without lineage is never deleted")

			var left int64
			require.NoError(t, db.Model(&Log{}).Count(&left).Error)
			assert.EqualValues(t, 2, left, "only the two unprovable billing rows remain")
		})
	}
}
