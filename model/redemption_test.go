package model

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSearchRedemptionsFiltersAndPaginates(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&Redemption{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Unscoped().Delete(&Redemption{}).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Unscoped().Delete(&Redemption{}).Error)
	})

	now := common.GetTimestamp()
	redemptions := []Redemption{
		{Id: 1, Name: "alpha-active", Key: "00000000000000000000000000000001", Status: common.RedemptionCodeStatusEnabled, ExpiredTime: 0},
		{Id: 2, Name: "alpha-future", Key: "00000000000000000000000000000002", Status: common.RedemptionCodeStatusEnabled, ExpiredTime: now + 3600},
		{Id: 3, Name: "alpha-expired", Key: "00000000000000000000000000000003", Status: common.RedemptionCodeStatusEnabled, ExpiredTime: now - 10},
		{Id: 4, Name: "beta-disabled", Key: "00000000000000000000000000000004", Status: common.RedemptionCodeStatusDisabled, ExpiredTime: 0},
		{Id: 5, Name: "beta-used", Key: "00000000000000000000000000000005", Status: common.RedemptionCodeStatusUsed, ExpiredTime: 0},
	}
	require.NoError(t, DB.Create(&redemptions).Error)

	tests := []struct {
		name      string
		keyword   string
		status    string
		startIdx  int
		num       int
		wantTotal int64
		wantIds   []int
	}{
		{
			name:      "no filters returns all rows",
			num:       10,
			wantTotal: 5,
			wantIds:   []int{5, 4, 3, 2, 1},
		},
		{
			name:      "keyword filters by name prefix",
			keyword:   "alpha",
			num:       10,
			wantTotal: 3,
			wantIds:   []int{3, 2, 1},
		},
		{
			name:      "enabled status excludes expired rows",
			status:    "1",
			num:       10,
			wantTotal: 2,
			wantIds:   []int{2, 1},
		},
		{
			name:      "expired status returns enabled expired rows",
			status:    "expired",
			num:       10,
			wantTotal: 1,
			wantIds:   []int{3},
		},
		{
			name:      "disabled status",
			status:    "2",
			num:       10,
			wantTotal: 1,
			wantIds:   []int{4},
		},
		{
			name:      "used status",
			status:    "3",
			num:       10,
			wantTotal: 1,
			wantIds:   []int{5},
		},
		{
			name:      "pagination keeps unpaged total",
			startIdx:  1,
			num:       2,
			wantTotal: 5,
			wantIds:   []int{4, 3},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, total, err := SearchRedemptions(tt.keyword, tt.status, tt.startIdx, tt.num)
			require.NoError(t, err)
			assert.Equal(t, tt.wantTotal, total)
			gotIds := make([]int, 0, len(rows))
			for _, row := range rows {
				gotIds = append(gotIds, row.Id)
			}
			assert.Equal(t, tt.wantIds, gotIds)
		})
	}
}

func setupRedeemFixture(t *testing.T, quota int) (userId int, key string) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&Redemption{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Unscoped().Delete(&Redemption{}).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Unscoped().Delete(&Redemption{}).Error)
		DB.Exec("DELETE FROM users")
		DB.Exec("DELETE FROM logs")
	})

	user := &User{Username: "redeem-user", Password: "password", Status: common.UserStatusEnabled, Quota: 0}
	require.NoError(t, DB.Create(user).Error)

	key = "10000000000000000000000000000001"
	redemption := &Redemption{
		Name:        "redeem-test",
		Key:         key,
		Status:      common.RedemptionCodeStatusEnabled,
		Quota:       quota,
		CreatedTime: common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(redemption).Error)
	return user.Id, key
}

// Subscription redemption must share the purchase snapshot and transaction,
// rather than creating a second entitlement or crediting the wallet.
func TestEnsureSubscriptionPlanTableSQLiteAddsRedeemOnlyToReleasedSchema(t *testing.T) {
	db := openRequestLogSQLite(t)
	previousDB, previousType := DB, common.MainDatabaseType()
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	initCol()
	t.Cleanup(func() {
		DB = previousDB
		common.SetMainDatabaseType(previousType)
		initCol()
	})
	releasedSchema := `CREATE TABLE subscription_plans (
		id integer PRIMARY KEY,
		title varchar(128) NOT NULL,
		subtitle varchar(255) DEFAULT '',
		price_amount decimal(10,6) NOT NULL,
		currency varchar(8) NOT NULL DEFAULT 'USD',
		duration_unit varchar(16) NOT NULL DEFAULT 'month',
		duration_value integer NOT NULL DEFAULT 1,
		custom_seconds bigint NOT NULL DEFAULT 0,
		enabled numeric DEFAULT 1,
		sort_order integer DEFAULT 0,
		allow_balance_pay numeric DEFAULT 1,
		allow_wallet_overflow numeric DEFAULT 1,
		stripe_price_id varchar(128) DEFAULT '',
		creem_product_id varchar(128) DEFAULT '',
		waffo_pancake_product_id varchar(128) DEFAULT '',
		max_purchase_per_user integer DEFAULT 0,
		upgrade_group varchar(64) DEFAULT '',
		downgrade_group varchar(64) DEFAULT '',
		total_amount bigint NOT NULL DEFAULT 0,
		quota_reset_period varchar(16) DEFAULT 'never',
		quota_reset_custom_seconds bigint DEFAULT 0,
		created_at bigint,
		updated_at bigint
	)`
	require.NoError(t, db.Exec(releasedSchema).Error)
	require.NoError(t, db.Exec(`INSERT INTO subscription_plans (id, title, price_amount, currency, duration_unit, duration_value, enabled, total_amount)
		VALUES (7, 'released plan', 2.5, 'USD', 'day', 7, 1, 5000)`).Error)
	for range 2 {
		require.NoError(t, ensureSubscriptionPlanTableSQLite())
	}
	columns, err := db.Migrator().ColumnTypes("subscription_plans")
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(columns, func(column gorm.ColumnType) bool { return column.Name() == "redeem_only" }))
	var stored SubscriptionPlan
	require.NoError(t, db.First(&stored, 7).Error)
	assert.Equal(t, "released plan", stored.Title)
	assert.Equal(t, 2.5, stored.PriceAmount)
	assert.False(t, stored.RedeemOnly, "released plans remain available for ordinary purchases")
}

// Subscription redemption must share the purchase snapshot and transaction,
// rather than creating a second entitlement or crediting the wallet.
func TestSubscriptionRedemptionDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect != "sqlite" && dsn == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openRequestLogStore(t, dialect, dsn)
			oldDB, oldLog := DB, LOG_DB
			oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
			oldRedis, oldQuotaPerUnit := common.RedisEnabled, common.QuotaPerUnit
			common.QuotaPerUnit = 500000
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
			initCol()
			common.RedisEnabled = false
			t.Cleanup(func() {
				DB, LOG_DB = oldDB, oldLog
				common.SetDatabaseTypes(oldMainType, oldLogType)
				initCol()
				common.RedisEnabled, common.QuotaPerUnit = oldRedis, oldQuotaPerUnit
				assert.NoError(t, PurgeSubscriptionPlanCache())
			})
			require.NoError(t, PurgeSubscriptionPlanCache())
			require.NoError(t, db.AutoMigrate(&User{}, &Redemption{}, &RedemptionBatchClaim{}, &SubscriptionPlan{}, &UserSubscription{}, &SubscriptionOrder{}, &TopUp{}, &Log{}))
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("subscription redemption engine=%s version=%s", dialect, version)
			buyer := User{Username: "code-buyer", AffCode: "code-buyer", Group: "default", Quota: 1000, Status: common.UserStatusEnabled}
			redeemer := User{Username: "code-redeemer", AffCode: "code-redeemer", Group: "default", Quota: 1000, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&buyer).Error)
			require.NoError(t, db.Create(&redeemer).Error)
			plan := SubscriptionPlan{Title: "Code plan", PriceAmount: 0.001, Enabled: true, DurationUnit: SubscriptionDurationDay, DurationValue: 7,
				TotalAmount: 5000, MaxPurchasePerUser: 1, UpgradeGroup: "pro", DowngradeGroup: "default",
				QuotaResetPeriod: SubscriptionResetDaily, AllowWalletOverflow: common.GetPointer(false)}
			require.NoError(t, db.Create(&plan).Error)
			quotaCodeOnly := SubscriptionPlan{Title: "Quota plan", PriceAmount: 0.001, Enabled: true, DurationUnit: SubscriptionDurationDay, DurationValue: 7, TotalAmount: 1, MaxPurchasePerUser: 1}
			require.NoError(t, db.Create(&quotaCodeOnly).Error)
			quotaOnlyUser := User{Username: "quota-only-purchase", AffCode: "quota-only-purchase", Group: "default", Quota: 1000}
			require.NoError(t, db.Create(&quotaOnlyUser).Error)
			require.NoError(t, PurchaseSubscriptionWithBalance(quotaOnlyUser.Id, quotaCodeOnly.Id), "ordinary plans remain purchasable through the balance path")
			require.NoError(t, PurchaseSubscriptionWithBalance(buyer.Id, plan.Id))
			code := Redemption{Name: "subscription", Key: common.GetUUID(), Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id, Quota: 0}
			require.NoError(t, code.Insert())
			quota, err := Redeem(code.Key, redeemer.Id)
			require.NoError(t, err)
			assert.Zero(t, quota, "a subscription redemption is not a wallet credit")
			var bought, redeemed UserSubscription
			require.NoError(t, db.Where("user_id = ?", buyer.Id).First(&bought).Error)
			require.NoError(t, db.Where("user_id = ?", redeemer.Id).First(&redeemed).Error)
			assert.Equal(t, "redemption", redeemed.Source)
			assert.Equal(t, bought.PlanId, redeemed.PlanId)
			assert.Equal(t, bought.EndTime-bought.StartTime, redeemed.EndTime-redeemed.StartTime)
			assert.Equal(t, bought.AmountTotal, redeemed.AmountTotal)
			assert.Equal(t, bought.AmountUsed, redeemed.AmountUsed)
			assert.Equal(t, bought.UpgradeGroup, redeemed.UpgradeGroup)
			assert.Equal(t, bought.DowngradeGroup, redeemed.DowngradeGroup)
			assert.Equal(t, bought.PrevUserGroup, redeemed.PrevUserGroup)
			assert.Equal(t, bought.AllowWalletOverflow, redeemed.AllowWalletOverflow)
			assert.Equal(t, bought.LastResetTime, bought.StartTime)
			assert.Equal(t, redeemed.LastResetTime, redeemed.StartTime)
			assert.Positive(t, redeemed.NextResetTime-redeemed.StartTime)
			assert.LessOrEqual(t, redeemed.NextResetTime-redeemed.StartTime, int64(24*60*60))
			require.NoError(t, db.First(&redeemer, redeemer.Id).Error)
			assert.Equal(t, "pro", redeemer.Group)
			assert.Equal(t, 1000, redeemer.Quota)
			require.NoError(t, db.First(&buyer, buyer.Id).Error)
			assert.Equal(t, 500, buyer.Quota, "the ordinary purchase still charges the configured plan price")
			_, err = AdminInvalidateUserSubscription(redeemed.Id)
			require.NoError(t, err)
			_, err = AdminInvalidateUserSubscription(bought.Id)
			require.NoError(t, err)
			require.NoError(t, db.First(&redeemer, redeemer.Id).Error)
			require.NoError(t, db.First(&buyer, buyer.Id).Error)
			assert.Equal(t, buyer.Group, redeemer.Group, "the shared cancellation/expiry group snapshot applies to code grants")
			assert.Equal(t, "default", redeemer.Group)
			_, err = Redeem(code.Key, redeemer.Id)
			assert.ErrorIs(t, err, ErrRedeemFailed)
			// A stale edit and an explicit status toggle must not reopen a
			// subscription code after its entitlement has already committed.
			staleCode := code
			staleCode.Name = "renamed after redemption"
			assert.Error(t, staleCode.Update(), "a stale edit cannot reopen a consumed subscription code")
			var consumed Redemption
			require.NoError(t, db.First(&consumed, code.Id).Error)
			assert.Equal(t, common.RedemptionCodeStatusUsed, consumed.Status)
			assert.Equal(t, redeemer.Id, consumed.UsedUserId)
			assert.Positive(t, consumed.RedeemedTime)
			staleCode.Status = common.RedemptionCodeStatusUsed
			require.NoError(t, staleCode.Update(), "an ordinary rename of a consumed code remains supported")
			require.NoError(t, staleCode.Update(), "a no-op edit remains successful on MySQL")
			staleCode.Status = common.RedemptionCodeStatusEnabled
			assert.Error(t, staleCode.SelectUpdate(), "status edits cannot reuse a consumed subscription code")
			_, err = Redeem(code.Key, buyer.Id)
			assert.ErrorIs(t, err, ErrRedeemFailed)
			blocked := Redemption{Name: "plan-limit", Key: common.GetUUID(), Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id, BatchId: "limit-batch"}
			require.NoError(t, blocked.Insert())
			_, err = Redeem(blocked.Key, redeemer.Id)
			assert.ErrorIs(t, err, ErrRedeemFailed)
			var saved Redemption
			require.NoError(t, db.First(&saved, blocked.Id).Error)
			assert.Equal(t, common.RedemptionCodeStatusEnabled, saved.Status)
			var claims int64
			require.NoError(t, db.Model(&RedemptionBatchClaim{}).Where("batch_id = ?", blocked.BatchId).Count(&claims).Error)
			assert.Zero(t, claims, "a rejected entitlement does not consume its batch allowance")

			// A code-only edit blocks new purchases but does not invalidate an
			// already accepted payment or an issued redemption code.
			pendingUser := User{Username: "code-pending", AffCode: "code-pending", Group: "default", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&pendingUser).Error)
			pending := SubscriptionOrder{UserId: pendingUser.Id, PlanId: plan.Id, TradeNo: "code-pending-order", PaymentMethod: PaymentMethodStripe, PaymentProvider: PaymentProviderStripe, Status: common.TopUpStatusPending}
			require.NoError(t, pending.Insert())
			require.NoError(t, db.Model(&plan).Update("redeem_only", true).Error)
			require.NoError(t, PurgeSubscriptionPlanCache())
			require.NoError(t, CompleteSubscriptionOrder(pending.TradeNo, "", PaymentProviderStripe, ""), "accepted orders still complete after a policy edit")
			err = PurchaseSubscriptionWithBalance(buyer.Id, plan.Id)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "redemption code")
			_, err = AdminBindSubscriptionWithBalance(buyer.Id, plan.Id, "")
			require.Error(t, err, "paid administrative grants cannot bypass a code-only plan")
			assert.Contains(t, err.Error(), "redemption code")
			adminGrantUser := User{Username: "code-only-admin-grant", AffCode: "code-only-admin-grant", Group: "default", Quota: 1000}
			require.NoError(t, db.Create(&adminGrantUser).Error)
			_, err = AdminBindSubscription(adminGrantUser.Id, plan.Id, "")
			require.NoError(t, err, "free administrative grants retain their existing non-purchase behavior")
			var adminGrant UserSubscription
			require.NoError(t, db.Where("user_id = ?", adminGrantUser.Id).First(&adminGrant).Error)
			assert.Equal(t, "admin", adminGrant.Source)
			require.NoError(t, db.First(&adminGrantUser, adminGrantUser.Id).Error)
			assert.Equal(t, 1000, adminGrantUser.Quota)
			freshOrder := SubscriptionOrder{UserId: buyer.Id, PlanId: plan.Id, TradeNo: "code-only-new-order", Status: common.TopUpStatusPending}
			assert.Error(t, freshOrder.Insert(), "cached purchase checks cannot bypass the persisted plan policy")
			premiumUser := User{Username: "paid-plan-disabled", AffCode: "paid-plan-disabled", Group: "default", Quota: 1000}
			require.NoError(t, db.Create(&premiumUser).Error)
			ordinaryDisabled := SubscriptionPlan{Title: "Disabled ordinary plan", PriceAmount: 0.001, Enabled: true, DurationUnit: SubscriptionDurationDay, DurationValue: 7}
			require.NoError(t, db.Create(&ordinaryDisabled).Error)
			// The released default:true tag replaces a false struct value on Create.
			require.NoError(t, db.Model(&ordinaryDisabled).Update("enabled", false).Error)
			require.NoError(t, db.First(&ordinaryDisabled, ordinaryDisabled.Id).Error)
			require.False(t, ordinaryDisabled.Enabled)
			assert.Error(t, PurchaseSubscriptionWithBalance(premiumUser.Id, ordinaryDisabled.Id), "ordinary disabled plans were already rejected and stay rejected")
			legacy := Redemption{Name: "legacy-quota", Key: common.GetUUID(), Quota: 50}
			require.NoError(t, legacy.Insert())
			quota, err = Redeem(legacy.Key, buyer.Id)
			require.NoError(t, err)
			assert.Equal(t, 50, quota)
			for i, kind := range []any{nil, ""} {
				oldCode := Redemption{Name: "released-quota", Key: common.GetUUID(), Quota: 25}
				require.NoError(t, oldCode.Insert())
				require.NoError(t, db.Table("redemptions").Where("id = ?", oldCode.Id).UpdateColumn("kind", kind).Error)
				result, err := RedeemCode(oldCode.Key, buyer.Id)
				require.NoError(t, err, "released kind variant %d", i)
				assert.Equal(t, RedemptionKindQuota, result.Kind)
				assert.Equal(t, 25, result.Quota)
				assert.Zero(t, result.SubscriptionPlanId)
			}
			require.NoError(t, db.First(&buyer, buyer.Id).Error)
			assert.Equal(t, 600, buyer.Quota, "legacy NULL/empty and current quota codes credit the same wallet")

			pool, err := db.DB()
			require.NoError(t, err)
			if dialect == "sqlite" {
				require.NoError(t, db.Exec("PRAGMA busy_timeout = 5000").Error)
				require.NoError(t, db.Exec("PRAGMA journal_mode = WAL").Error)
			}
			pool.SetMaxOpenConns(1)
			pool.SetMaxIdleConns(1)
			// Same-code and different-code plan-limit races have a deterministic
			// start barrier. Real MySQL/PostgreSQL use separate connections;
			// SQLite serializes writers on its dedicated connection.
			for _, sameCode := range []bool{true, false} {
				user := User{Username: fmt.Sprintf("code-race-%t", sameCode), AffCode: fmt.Sprintf("race-%t", sameCode), Group: "default", Status: common.UserStatusEnabled}
				require.NoError(t, db.Create(&user).Error)
				codes := []Redemption{{Name: "race", Key: common.GetUUID(), Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id}, {Name: "race", Key: common.GetUUID(), Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id}}
				for i := range codes {
					require.NoError(t, codes[i].Insert())
				}
				if dialect != "sqlite" {
					pool.SetMaxOpenConns(4)
				}
				start := make(chan struct{})
				results := make(chan error, 2)
				var workers sync.WaitGroup
				for i := range 2 {
					workers.Go(func() {
						<-start
						index := i
						if sameCode {
							index = 0
						}
						_, redeemErr := Redeem(codes[index].Key, user.Id)
						results <- redeemErr
					})
				}
				close(start)
				workers.Wait()
				close(results)
				successes := 0
				for redeemErr := range results {
					if redeemErr == nil {
						successes++
					}
				}
				assert.Equal(t, 1, successes)
				var count int64
				require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
				assert.EqualValues(t, 1, count)
			}

			// One code is also exclusive across different users/gateway nodes.
			sharedCode := Redemption{Name: "shared-race", Key: common.GetUUID(), Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id}
			require.NoError(t, sharedCode.Insert())
			claimants := []User{{Username: "code-claim-a", AffCode: "code-claim-a", Group: "default"}, {Username: "code-claim-b", AffCode: "code-claim-b", Group: "default"}}
			require.NoError(t, db.Create(&claimants).Error)
			start := make(chan struct{})
			results := make(chan error, 2)
			var workers sync.WaitGroup
			for i := range claimants {
				workers.Go(func() { <-start; _, err := Redeem(sharedCode.Key, claimants[i].Id); results <- err })
			}
			close(start)
			workers.Wait()
			close(results)
			successes := 0
			for err := range results {
				if err == nil {
					successes++
				} else {
					assert.ErrorIs(t, err, ErrRedeemFailed)
				}
			}
			assert.Equal(t, 1, successes)

			// A simultaneous balance purchase and redemption share the same
			// per-user allowance, even with repeatable-read MySQL snapshots.
			require.NoError(t, db.Model(&plan).Update("redeem_only", false).Error)
			require.NoError(t, PurgeSubscriptionPlanCache())
			mixedUser := User{Username: "mixed-grant", AffCode: "mixed-grant", Group: "default", Quota: 1000}
			require.NoError(t, db.Create(&mixedUser).Error)
			mixedCode := Redemption{Name: "mixed-grant", Key: common.GetUUID(), Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id}
			require.NoError(t, mixedCode.Insert())
			start, results = make(chan struct{}), make(chan error, 2)
			workers.Go(func() { <-start; results <- PurchaseSubscriptionWithBalance(mixedUser.Id, plan.Id) })
			workers.Go(func() { <-start; _, err := Redeem(mixedCode.Key, mixedUser.Id); results <- err })
			close(start)
			workers.Wait()
			close(results)
			successes = 0
			for err := range results {
				if err == nil {
					successes++
				}
			}
			assert.Equal(t, 1, successes)
			var mixedCount int64
			require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ?", mixedUser.Id).Count(&mixedCount).Error)
			assert.EqualValues(t, 1, mixedCount)

			if dialect != "sqlite" {
				pool.SetMaxOpenConns(1)
			}
			// NULL/empty released values remain quota and are included only in
			// the quota filter, never in a plan-selected export.
			require.NoError(t, db.Table("redemptions").Where("id = ?", legacy.Id).UpdateColumn("kind", nil).Error)
			for _, filter := range []CodeExportFilter{{Kind: RedemptionKindQuota}, {Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id}} {
				rows, total, err := SearchRedemptions("", "", 0, 100, filter)
				require.NoError(t, err)
				assert.EqualValues(t, len(rows), total)
				exported, err := ExportRedemptions(nil, "", 1, filter, 100)
				require.NoError(t, err)
				assert.Len(t, exported, len(rows))
				for i := range rows {
					assert.Equal(t, rows[i].Id, exported[i].Id)
				}
			}
			// Invalid/expired/disabled entitlements never consume their code or
			// batch, and reenabling a plan allows the original code to succeed.
			unavailableUser := User{Username: "code-unavailable", AffCode: "code-unavailable", Group: "default"}
			require.NoError(t, db.Create(&unavailableUser).Error)
			unavailable := Redemption{Name: "unavailable", Key: common.GetUUID(), Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id, BatchId: "unavailable-batch"}
			require.NoError(t, unavailable.Insert())
			require.NoError(t, db.Model(&plan).Update("enabled", false).Error)
			_, err = Redeem(unavailable.Key, unavailableUser.Id)
			assert.ErrorIs(t, err, ErrRedeemFailed)
			var unused Redemption
			require.NoError(t, db.First(&unused, unavailable.Id).Error)
			assert.Equal(t, common.RedemptionCodeStatusEnabled, unused.Status)
			require.NoError(t, db.Model(&plan).Update("enabled", true).Error)
			require.NoError(t, db.Model(&unavailable).Update("expired_time", common.GetTimestamp()-1).Error)
			_, err = Redeem(unavailable.Key, unavailableUser.Id)
			assert.ErrorIs(t, err, ErrRedeemFailed)
			require.NoError(t, db.Model(&RedemptionBatchClaim{}).Where("user_id = ?", unavailableUser.Id).Count(&claims).Error)
			assert.Zero(t, claims)
			require.NoError(t, db.Model(&unavailable).Update("expired_time", 0).Error)
			_, err = Redeem(unavailable.Key, unavailableUser.Id)
			require.NoError(t, err)

			rollbackUser := User{Username: "code-rollback", AffCode: "code-rollback", Group: "default", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&rollbackUser).Error)
			rollback := Redemption{Name: "rollback", Key: common.GetUUID(), Kind: RedemptionKindSubscription, SubscriptionPlanId: plan.Id, BatchId: "rollback-batch"}
			require.NoError(t, rollback.Insert())
			const callback = "test:reject_redeemed_subscription"
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*UserSubscription); ok {
					tx.AddError(fmt.Errorf("subscription insert rejected"))
				}
			}))
			_, err = Redeem(rollback.Key, rollbackUser.Id)
			assert.ErrorIs(t, err, ErrRedeemFailed)
			require.NoError(t, db.Callback().Create().Remove(callback))
			saved = Redemption{}
			require.NoError(t, db.First(&saved, rollback.Id).Error)
			assert.Equal(t, common.RedemptionCodeStatusEnabled, saved.Status)
			require.NoError(t, db.First(&rollbackUser, rollbackUser.Id).Error)
			assert.Equal(t, "default", rollbackUser.Group)
			require.NoError(t, db.Model(&RedemptionBatchClaim{}).Where("batch_id = ?", rollback.BatchId).Count(&claims).Error)
			assert.Zero(t, claims)
			_, err = Redeem(rollback.Key, rollbackUser.Id)
			require.NoError(t, err, "failed grants leave the same code available")
			var logs []Log
			require.NoError(t, db.Where("user_id = ?", rollbackUser.Id).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Contains(t, logs[0].Content, "Subscription redeemed")
			assert.NotContains(t, logs[0].Content, rollback.Key)
		})
	}
}

func TestRedeemCreditsQuotaExactlyOnce(t *testing.T) {
	userId, key := setupRedeemFixture(t, 500)

	quota, err := Redeem(key, userId)
	require.NoError(t, err)
	assert.Equal(t, 500, quota)

	var user User
	require.NoError(t, DB.First(&user, "id = ?", userId).Error)
	assert.Equal(t, 500, user.Quota)

	var redemption Redemption
	require.NoError(t, DB.First(&redemption, "name = ?", "redeem-test").Error)
	assert.Equal(t, common.RedemptionCodeStatusUsed, redemption.Status)
	assert.Equal(t, userId, redemption.UsedUserId)

	// Redeeming the same code again must fail and must not credit quota.
	_, err = Redeem(key, userId)
	require.Error(t, err)
	require.NoError(t, DB.First(&user, "id = ?", userId).Error)
	assert.Equal(t, 500, user.Quota)
}

func TestRedeemRejectsWalletOverflow(t *testing.T) {
	userId, key := setupRedeemFixture(t, 11)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("quota", common.MaxWalletQuota-10).Error)

	_, err := Redeem(key, userId)
	require.ErrorIs(t, err, ErrRedeemFailed)

	var user User
	require.NoError(t, DB.First(&user, "id = ?", userId).Error)
	assert.Equal(t, common.MaxWalletQuota-10, user.Quota)

	var redemption Redemption
	require.NoError(t, DB.First(&redemption, "key = ?", key).Error)
	assert.Equal(t, common.RedemptionCodeStatusEnabled, redemption.Status)
}

func TestRedemptionQuotaRejectsWalletOverflow(t *testing.T) {
	setupRedeemFixture(t, 500)

	redemption := &Redemption{
		Name:        "overflow-redemption",
		Key:         "10000000000000000000000000000002",
		Status:      common.RedemptionCodeStatusEnabled,
		Quota:       common.MaxWalletQuota + 1,
		CreatedTime: common.GetTimestamp(),
	}
	require.Error(t, redemption.Insert())
}

// Exactly one of several concurrent redeems of the same code may win, and
// quota must be credited exactly once.
func TestRedeemConcurrentSingleSuccess(t *testing.T) {
	userId, key := setupRedeemFixture(t, 300)

	const goroutines = 5
	successes := make([]bool, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := range goroutines {
		go func(idx int) {
			defer wg.Done()
			if _, err := Redeem(key, userId); err == nil {
				successes[idx] = true
			}
		}(i)
	}
	wg.Wait()

	successCount := 0
	for _, ok := range successes {
		if ok {
			successCount++
		}
	}
	assert.Equal(t, 1, successCount, "exactly one concurrent redeem should succeed")

	var user User
	require.NoError(t, DB.First(&user, "id = ?", userId).Error)
	assert.Equal(t, 300, user.Quota, "quota must be credited exactly once")
}
