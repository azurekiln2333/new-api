package model

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedSubscriptionResetPlan(t *testing.T, plan *SubscriptionPlan) {
	t.Helper()
	require.NoError(t, DB.Create(plan).Error)
}

func seedSubscriptionResetSub(t *testing.T, sub *UserSubscription) {
	t.Helper()
	require.NoError(t, DB.Create(sub).Error)
}

func getSubscriptionResetSub(t *testing.T, id int) UserSubscription {
	t.Helper()
	var sub UserSubscription
	require.NoError(t, DB.Where("id = ?", id).First(&sub).Error)
	return sub
}

func TestAdminResetUserSubscriptionsByPlanResetsAllActiveMatchesAndAdvancesTime(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:               9101,
		Title:            "Pro",
		PriceAmount:      10,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      1000,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	otherPlan := &SubscriptionPlan{
		Id:               9102,
		Title:            "Basic",
		PriceAmount:      1,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	seedSubscriptionResetPlan(t, plan)
	seedSubscriptionResetPlan(t, otherPlan)

	activeEnd := now + 30*24*3600
	expiredEnd := now - 1
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9201, UserId: 101, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 300, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 120})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9202, UserId: 101, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 500, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 120})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9203, UserId: 101, PlanId: otherPlan.Id, AmountTotal: 100, AmountUsed: 60, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 120})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9204, UserId: 101, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 700, StartTime: now - 7200, EndTime: expiredEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now - 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9205, UserId: 102, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 800, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 120})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9206, UserId: 101, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 900, StartTime: now - 3600, EndTime: activeEnd, Status: "cancelled", LastResetTime: now - 3600, NextResetTime: now + 120})

	beforeReset := GetDBTimestamp()
	result, err := AdminResetUserSubscriptionsByPlan(101, plan.Id, true)
	afterReset := GetDBTimestamp()

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, plan.Id, result.PlanId)
	assert.Equal(t, 2, result.MatchedCount)
	assert.Equal(t, 2, result.ResetCount)
	assert.Equal(t, 1, result.UserCount)
	assert.Equal(t, []int{101}, result.AffectedUserIds)
	assert.True(t, result.AdvanceResetTime)

	for _, id := range []int{9201, 9202} {
		sub := getSubscriptionResetSub(t, id)
		assert.Zero(t, sub.AmountUsed)
		assert.GreaterOrEqual(t, sub.LastResetTime, beforeReset)
		assert.LessOrEqual(t, sub.LastResetTime, afterReset)
		assert.Equal(t, calcNextResetTime(time.Unix(sub.LastResetTime, 0), plan, sub.EndTime), sub.NextResetTime)
	}
	assert.EqualValues(t, 60, getSubscriptionResetSub(t, 9203).AmountUsed)
	assert.EqualValues(t, 700, getSubscriptionResetSub(t, 9204).AmountUsed)
	assert.EqualValues(t, 800, getSubscriptionResetSub(t, 9205).AmountUsed)
	assert.EqualValues(t, 900, getSubscriptionResetSub(t, 9206).AmountUsed)
}

func TestAdminResetUserSubscriptionsByPlanKeepsResetTimes(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:               9301,
		Title:            "Team",
		PriceAmount:      20,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      2000,
		QuotaResetPeriod: SubscriptionResetMonthly,
	}
	seedSubscriptionResetPlan(t, plan)

	lastReset := now - 86400
	nextReset := now + 86400
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9302, UserId: 201, PlanId: plan.Id, AmountTotal: 2000, AmountUsed: 1200, StartTime: now - 172800, EndTime: now + 30*24*3600, Status: "active", LastResetTime: lastReset, NextResetTime: nextReset})

	result, err := AdminResetUserSubscriptionsByPlan(201, plan.Id, false)

	require.NoError(t, err)
	assert.False(t, result.AdvanceResetTime)
	sub := getSubscriptionResetSub(t, 9302)
	assert.Zero(t, sub.AmountUsed)
	assert.Equal(t, lastReset, sub.LastResetTime)
	assert.Equal(t, nextReset, sub.NextResetTime)
}

func TestAdminResetUserSubscriptionsByPlanNoActiveMatchReturnsError(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:            9401,
		Title:         "Expired",
		PriceAmount:   10,
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   1000,
	}
	seedSubscriptionResetPlan(t, plan)
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9402, UserId: 301, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 500, StartTime: now - 7200, EndTime: now - 1, Status: "active"})

	result, err := AdminResetUserSubscriptionsByPlan(301, plan.Id, true)

	require.Error(t, err)
	assert.Nil(t, result)
	assert.True(t, strings.Contains(err.Error(), "This user has no active subscription to this plan"))
}

func TestAdminResetPlanSubscriptionsResetsAllActiveUsers(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:               9501,
		Title:            "Business",
		PriceAmount:      30,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      3000,
		QuotaResetPeriod: SubscriptionResetNever,
	}
	seedSubscriptionResetPlan(t, plan)

	activeEnd := now + 30*24*3600
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9502, UserId: 401, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1000, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9503, UserId: 401, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1100, StartTime: now - 3500, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9504, UserId: 402, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1200, StartTime: now - 3400, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9505, UserId: 403, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1300, StartTime: now - 7200, EndTime: now - 1, Status: "active", LastResetTime: now - 3600, NextResetTime: now - 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9506, UserId: 404, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1400, StartTime: now - 3600, EndTime: activeEnd, Status: "cancelled", LastResetTime: now - 3600, NextResetTime: now + 10})

	result, err := AdminResetPlanSubscriptionsForOperator(plan.Id, true, common.RoleRootUser, testManageTargetGuard)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, 3, result.MatchedCount)
	assert.Equal(t, 3, result.ResetCount)
	assert.Equal(t, 2, result.UserCount)
	assert.Equal(t, []int{401, 402}, result.AffectedUserIds)
	assert.Zero(t, result.SkippedUserCount)
	for _, id := range []int{9502, 9503, 9504} {
		sub := getSubscriptionResetSub(t, id)
		assert.Zero(t, sub.AmountUsed)
		assert.Zero(t, sub.LastResetTime)
		assert.Zero(t, sub.NextResetTime)
	}
	assert.EqualValues(t, 1300, getSubscriptionResetSub(t, 9505).AmountUsed)
	assert.EqualValues(t, 1400, getSubscriptionResetSub(t, 9506).AmountUsed)
}

func TestSubscriptionBalanceChargedQuota(t *testing.T) {
	for _, tc := range []struct {
		payload string
		want    int
		valid   bool
	}{
		{payload: "charged_quota=0", valid: true},
		{payload: " charged_quota=120 \n", want: 120, valid: true},
		{payload: fmt.Sprintf("charged_quota=%d", common.MaxWalletQuota), want: common.MaxWalletQuota, valid: true},
		{payload: ""},
		{payload: "120"},
		{payload: "charged_quota="},
		{payload: "charged_quota=-1"},
		{payload: "charged_quota=1.5"},
		{payload: "charged_quota=1e3"},
		{payload: "charged_quota= 120"},
		{payload: "charged_quota=120;refund=1"},
		{payload: fmt.Sprintf("charged_quota=%d", int64(common.MaxWalletQuota)+1)},
		{payload: "charged_quota=18446744073709551615"},
	} {
		t.Run(tc.payload, func(t *testing.T) {
			got, valid := parseSubscriptionBalanceChargedQuota(tc.payload)
			assert.Equal(t, tc.valid, valid)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSubscriptionBalanceUsedQuotaDatabaseMatrix(t *testing.T) {
	for _, engine := range []struct{ kind, env string }{
		{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"},
	} {
		t.Run(engine.kind, func(t *testing.T) {
			dsn := os.Getenv(engine.env)
			if engine.env != "" && dsn == "" {
				t.Skip("set " + engine.env + " to run this database")
			}
			db := openRequestLogStore(t, engine.kind, dsn)
			previousDB, previousType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(engine.kind))
			t.Cleanup(func() {
				DB = previousDB
				common.SetMainDatabaseType(previousType)
			})
			require.NoError(t, db.AutoMigrate(&SubscriptionOrder{}))
			versionQuery := "SELECT version()"
			if engine.kind == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("subscription balance store: %s %s", engine.kind, version)

			for i, row := range []struct {
				userID                   int
				method, provider, status string
				payload                  string
			}{
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusSuccess, "charged_quota=120"},
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusSuccess, "charged_quota=30"},
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusSuccess, "charged_quota=0"},
				{2, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusSuccess, fmt.Sprintf("charged_quota=%d", common.MaxWalletQuota)},
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusSuccess, "legacy payload"},
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusSuccess, "charged_quota=-1"},
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusSuccess, fmt.Sprintf("charged_quota=%d", int64(common.MaxWalletQuota)+1)},
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusPending, "charged_quota=999"},
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusExpired, "charged_quota=999"},
				{1, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusFailed, "charged_quota=999"},
				{1, "card", PaymentProviderBalance, common.TopUpStatusSuccess, "charged_quota=999"},
				{1, PaymentMethodBalance, "stripe", common.TopUpStatusSuccess, "charged_quota=999"},
				{99, PaymentMethodBalance, PaymentProviderBalance, common.TopUpStatusSuccess, "outside page"},
			} {
				require.NoError(t, db.Create(&SubscriptionOrder{
					UserId: row.userID, TradeNo: fmt.Sprintf("balance-projection-%d", i), Money: 99999,
					PaymentMethod: row.method, PaymentProvider: row.provider, Status: row.status, ProviderPayload: row.payload,
				}).Error)
			}

			used, malformed, err := GetSubscriptionBalanceUsedQuota(t.Context(), []int{1, 2, 3, 1, 0, -1})
			require.NoError(t, err)
			assert.Equal(t, map[int]int64{1: 150, 2: int64(common.MaxWalletQuota)}, used)
			assert.Equal(t, 3, malformed, "only malformed successful balance orders for listed users are counted")

			first := &User{Id: 1, Username: "first", Quota: 700, UsedQuota: 91}
			second := &User{Id: 2, Username: "second", Quota: 800, UsedQuota: 92}
			third := &User{Id: 3, Username: "no-orders", Quota: 900, UsedQuota: 93}
			items, malformed, err := BuildUserListItems(t.Context(), []*User{second, nil, first, third})
			require.NoError(t, err)
			require.Len(t, items, 3)
			assert.Equal(t, 3, malformed)
			encoded, err := common.Marshal(items)
			require.NoError(t, err)
			var projected []struct {
				ID                           int   `json:"id"`
				Quota                        int   `json:"quota"`
				UsedQuota                    int   `json:"used_quota"`
				SubscriptionBalanceUsedQuota int64 `json:"subscription_balance_used_quota"`
			}
			require.NoError(t, common.Unmarshal(encoded, &projected))
			require.Len(t, projected, 3)
			assert.Equal(t, []int{2, 1, 3}, []int{projected[0].ID, projected[1].ID, projected[2].ID})
			assert.Equal(t, []int64{int64(common.MaxWalletQuota), 150, 0}, []int64{projected[0].SubscriptionBalanceUsedQuota, projected[1].SubscriptionBalanceUsedQuota, projected[2].SubscriptionBalanceUsedQuota})
			assert.Equal(t, 700, projected[1].Quota, "historical subscription spending is not deducted again")
			assert.Equal(t, 91, projected[1].UsedQuota, "subscription spending stays separate from inference usage")
			assert.Equal(t, 700, first.Quota)
			assert.Equal(t, 91, first.UsedQuota)

			cancelled, cancel := context.WithCancel(t.Context())
			cancel()
			_, _, err = BuildUserListItems(cancelled, []*User{first})
			assert.ErrorIs(t, err, context.Canceled, "request cancellation reaches the aggregate query")
			empty, malformed, err := GetSubscriptionBalanceUsedQuota(cancelled, []int{0, -1})
			require.NoError(t, err, "an empty page does not query the database")
			assert.Empty(t, empty)
			assert.Zero(t, malformed)
			noItems, _, err := BuildUserListItems(cancelled, nil)
			require.NoError(t, err)
			assert.Empty(t, noItems)
		})
	}
}

// TestEffectiveSubscriptionListDatabaseMatrix pins the admin listing to the
// server's status/end-time predicate, one-row-per-subscription pagination, and
// bounded page projection on every supported relational dialect.
func TestEffectiveSubscriptionListDatabaseMatrix(t *testing.T) {
	for _, engine := range []struct{ kind, env string }{
		{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"},
	} {
		t.Run(engine.kind, func(t *testing.T) {
			dsn := os.Getenv(engine.env)
			if engine.env != "" && dsn == "" {
				t.Skip("set " + engine.env + " to run this database")
			}
			db := openRequestLogStore(t, engine.kind, dsn)
			previousDB, previousType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(engine.kind))
			initCol()
			t.Cleanup(func() {
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				initCol()
			})
			require.NoError(t, db.AutoMigrate(&User{}, &SubscriptionPlan{}, &UserSubscription{}))
			versionQuery := "SELECT version()"
			if engine.kind == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("effective subscription store: %s %s", engine.kind, version)

			const now = int64(1_800_000_000)
			user := &User{
				Username:    "effective-owner",
				Password:    "fixture-password",
				DisplayName: "Effective Owner",
				Email:       "effective-owner@example.com",
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusEnabled,
				Group:       "default",
				AffCode:     "effective-owner-aff",
				Quota:       2300,
				UsedQuota:   19,
			}
			disabledUser := &User{
				Username:    "effective-disabled",
				Password:    "fixture-password",
				DisplayName: "Disabled Owner",
				Email:       "effective-disabled@example.com",
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusDisabled,
				Group:       "default",
				AffCode:     "effective-disabled-aff",
			}
			require.NoError(t, db.Create(user).Error)
			require.NoError(t, db.Create(disabledUser).Error)
			plan := &SubscriptionPlan{Title: "Effective Pro", PriceAmount: 1, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 100}
			otherPlan := &SubscriptionPlan{Title: "Effective Team", PriceAmount: 2, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 200}
			require.NoError(t, db.Create(plan).Error)
			require.NoError(t, db.Create(otherPlan).Error)

			eligible := []*UserSubscription{
				{UserId: user.Id, PlanId: plan.Id, StartTime: now + 300, EndTime: now + 900, Status: "active", Source: "admin", AmountTotal: 100, AmountUsed: 37, LastResetTime: now - 300, NextResetTime: now + 600, AllowWalletOverflow: false},
				{UserId: user.Id, PlanId: otherPlan.Id, StartTime: now - 100, EndTime: now + 900, Status: "active"},
				{UserId: disabledUser.Id, PlanId: plan.Id, StartTime: now + 200, EndTime: now + 1200, Status: "active"},
			}
			for _, sub := range eligible {
				require.NoError(t, db.Create(sub).Error)
			}
			ineligible := []*UserSubscription{
				{UserId: user.Id, PlanId: plan.Id, StartTime: now - 100, EndTime: now, Status: "active"},
				{UserId: user.Id, PlanId: plan.Id, StartTime: now - 100, EndTime: now - 1, Status: "active"},
				{UserId: user.Id, PlanId: plan.Id, StartTime: now - 100, EndTime: now + 900, Status: "expired"},
				{UserId: user.Id, PlanId: plan.Id, StartTime: now - 100, EndTime: now + 900, Status: "cancelled"},
				{UserId: user.Id, PlanId: plan.Id, StartTime: now - 100, EndTime: 0, Status: "active"},
			}
			for _, sub := range ineligible {
				require.NoError(t, db.Create(sub).Error)
			}

			items, total, err := ListEffectiveUserSubscriptions(t.Context(), now, 0, 2)
			require.NoError(t, err)
			assert.EqualValues(t, 3, total, "total counts matching subscription rows, not distinct users")
			require.Len(t, items, 2)
			assert.Equal(t, eligible[0].Id, items[0].SubscriptionId)
			assert.Equal(t, eligible[1].Id, items[1].SubscriptionId, "equal expiries use subscription ID as a stable tiebreaker")
			assert.Equal(t, "effective-owner", items[0].Username)
			assert.Equal(t, "Effective Owner", items[0].DisplayName)
			assert.Equal(t, "Effective Pro", items[0].PlanTitle)
			assert.Equal(t, now+300, items[0].StartTime, "the existing predicate does not filter future starts")
			assert.Equal(t, now+900, items[0].EndTime)

			lastPage, lastTotal, err := ListEffectiveUserSubscriptions(t.Context(), now, 2, 2)
			require.NoError(t, err)
			assert.EqualValues(t, 3, lastTotal)
			require.Len(t, lastPage, 1)
			assert.Equal(t, disabledUser.Id, lastPage[0].UserId, "account status is not an eligibility predicate")

			empty, emptyTotal, err := ListEffectiveUserSubscriptions(t.Context(), now, 3, 2)
			require.NoError(t, err)
			assert.Empty(t, empty)
			assert.EqualValues(t, 3, emptyTotal)
			filtered, filteredTotal, err := ListEffectiveUserSubscriptions(t.Context(), now, 0, 20, plan.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 2, filteredTotal, "the optional plan predicate filters the count with the rows")
			require.Len(t, filtered, 2)
			assert.Equal(t, []int{eligible[0].Id, eligible[2].Id}, []int{filtered[0].SubscriptionId, filtered[1].SubscriptionId})
			filteredPage, filteredPageTotal, err := ListEffectiveUserSubscriptions(t.Context(), now, 1, 1, plan.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 2, filteredPageTotal, "the filtered total is stable across pages")
			require.Len(t, filteredPage, 1)
			assert.Equal(t, eligible[2].Id, filteredPage[0].SubscriptionId)
			filteredEmpty, filteredEmptyTotal, err := ListEffectiveUserSubscriptions(t.Context(), now, 2, 2, plan.Id)
			require.NoError(t, err)
			assert.Empty(t, filteredEmpty)
			assert.EqualValues(t, 2, filteredEmptyTotal)
			_, _, err = ListEffectiveUserSubscriptions(t.Context(), now, -1, 2)
			assert.Error(t, err)
			_, _, err = ListEffectiveUserSubscriptions(t.Context(), now, 0, 0)
			assert.Error(t, err)
			for _, invalidPlanIDs := range [][]int{{0}, {-1}, {plan.Id, otherPlan.Id}} {
				_, _, err := ListEffectiveUserSubscriptions(t.Context(), now, 0, 2, invalidPlanIDs...)
				assert.Error(t, err, "invalid optional plan filter %v", invalidPlanIDs)
			}

			historyBefore, err := GetAllUserSubscriptions(user.Id)
			require.NoError(t, err)
			require.Len(t, historyBefore, 2+len(ineligible))
			storedBefore := make(map[int]UserSubscription, len(historyBefore))
			for _, record := range historyBefore {
				require.NotNil(t, record.Subscription)
				storedBefore[record.Subscription.Id] = *record.Subscription
			}
			ownerBefore, err := GetUserById(user.Id, true)
			require.NoError(t, err)

			beforeCancel := common.GetTimestamp()
			notice, err := AdminInvalidateUserSubscription(eligible[0].Id)
			afterCancel := common.GetTimestamp()
			require.NoError(t, err)
			assert.Nil(t, notice, "cancelling a plan without a group transition needs no downgrade notice")

			historyAfter, err := GetAllUserSubscriptions(user.Id)
			require.NoError(t, err)
			require.Len(t, historyAfter, len(historyBefore), "invalidate retains every historical subscription; it is not DELETE")
			for _, record := range historyAfter {
				require.NotNil(t, record.Subscription)
				saved := record.Subscription
				expected, exists := storedBefore[saved.Id]
				require.True(t, exists, "cancellation cannot replace a historical identity")
				if saved.Id == eligible[0].Id {
					assert.Equal(t, "cancelled", saved.Status)
					assert.GreaterOrEqual(t, saved.EndTime, beforeCancel)
					assert.LessOrEqual(t, saved.EndTime, afterCancel)
					assert.GreaterOrEqual(t, saved.UpdatedAt, beforeCancel)
					assert.LessOrEqual(t, saved.UpdatedAt, afterCancel)
					expected.Status = "cancelled"
					expected.EndTime = saved.EndTime
					expected.UpdatedAt = saved.UpdatedAt
				}
				assert.Equal(t, expected, *saved, "quota, reset schedule, source, start and sibling history remain unchanged")
			}
			remaining, remainingTotal, err := ListEffectiveUserSubscriptions(t.Context(), now, 0, 20)
			require.NoError(t, err)
			assert.EqualValues(t, 2, remainingTotal)
			require.Len(t, remaining, 2)
			assert.Equal(t, []int{eligible[1].Id, eligible[2].Id}, []int{remaining[0].SubscriptionId, remaining[1].SubscriptionId})
			activeAfter, err := GetAllActiveUserSubscriptions(user.Id)
			require.NoError(t, err)
			for _, record := range activeAfter {
				require.NotNil(t, record.Subscription)
				assert.NotEqual(t, eligible[0].Id, record.Subscription.Id, "the public active read excludes the retained cancelled row")
			}
			ownerAfter, err := GetUserById(user.Id, true)
			require.NoError(t, err)
			assert.Equal(t, ownerBefore, ownerAfter, "cancellation does not refund the wallet, add inference usage or change this user's group")

			for index, tc := range []struct {
				name, currentGroup, downgradeGroup, wantGroup string
				deleteAlternating                             bool
			}{
				{name: "cancel eleven restores the original group", currentGroup: "vip", wantGroup: "default"},
				{name: "mixed delete and cancel preserves the original group", currentGroup: "vip", wantGroup: "default", deleteAlternating: true},
				{name: "manual group override survives cancellation", currentGroup: "staff", wantGroup: "staff"},
				{name: "explicit downgrade still wins", currentGroup: "vip", downgradeGroup: "basic", wantGroup: "basic"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					owner := &User{
						Username: fmt.Sprintf("cancel-%d", index), AffCode: fmt.Sprintf("cancel-aff-%d", index),
						Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
						Group: tc.currentGroup, Quota: 2300, UsedQuota: 19, AuthVersion: 3,
					}
					require.NoError(t, db.Create(owner).Error)
					upgraded := make([]UserSubscription, 11)
					started := common.GetTimestamp() - 60
					for i := range upgraded {
						upgraded[i] = UserSubscription{
							UserId: owner.Id, PlanId: plan.Id, StartTime: started, EndTime: started + 86400,
							Status: "active", Source: "admin", AmountTotal: 100, AmountUsed: 37,
							UpgradeGroup: "vip", DowngradeGroup: tc.downgradeGroup,
						}
						if i == 0 {
							upgraded[i].PrevUserGroup = "default"
						}
						require.NoError(t, db.Create(&upgraded[i]).Error)
					}
					// The UI waits for the first ten requests before sending number
					// eleven. A surviving entitlement must keep the upgraded group.
					for i := range 10 {
						var notice *common.Message
						var err error
						if tc.deleteAlternating && i%2 == 0 {
							notice, err = AdminDeleteUserSubscription(upgraded[i].Id)
						} else {
							notice, err = AdminInvalidateUserSubscription(upgraded[i].Id)
						}
						require.NoError(t, err)
						assert.Nil(t, notice, "a remaining upgraded subscription prevents early downgrade")
						var savedOwner User
						require.NoError(t, db.First(&savedOwner, owner.Id).Error)
						assert.Equal(t, tc.currentGroup, savedOwner.Group)
					}
					_, err := AdminInvalidateUserSubscription(upgraded[10].Id)
					require.NoError(t, err)
					var savedOwner User
					require.NoError(t, db.First(&savedOwner, owner.Id).Error)
					assert.Equal(t, tc.wantGroup, savedOwner.Group, "ending the final entitlement must retain the original downgrade snapshot")
					assert.Equal(t, owner.Quota, savedOwner.Quota)
					assert.Equal(t, owner.UsedQuota, savedOwner.UsedQuota)
					assert.Equal(t, owner.AuthVersion, savedOwner.AuthVersion)
					history, err := GetAllUserSubscriptions(owner.Id)
					require.NoError(t, err)
					wantHistory := 11
					if tc.deleteAlternating {
						wantHistory -= 5
					}
					require.Len(t, history, wantHistory)
					for _, record := range history {
						assert.Equal(t, "cancelled", record.Subscription.Status)
						assert.Equal(t, "admin", record.Subscription.Source)
						assert.EqualValues(t, 100, record.Subscription.AmountTotal)
						assert.EqualValues(t, 37, record.Subscription.AmountUsed)
					}
				})
			}

			t.Run("cancel expiry and delete retain the remaining entitlement", func(t *testing.T) {
				owner := &User{
					Username: "cancel-expiry", AffCode: "cancel-expiry-aff", Role: common.RoleCommonUser,
					Status: common.UserStatusEnabled, Group: "vip", Quota: 2300, UsedQuota: 19,
				}
				require.NoError(t, db.Create(owner).Error)
				started := common.GetTimestamp() - 60
				upgraded := []UserSubscription{
					{UserId: owner.Id, PlanId: plan.Id, StartTime: started, EndTime: started + 86400, Status: "active", UpgradeGroup: "vip", PrevUserGroup: "default"},
					{UserId: owner.Id, PlanId: plan.Id, StartTime: started, EndTime: started + 86400, Status: "active", UpgradeGroup: "vip"},
					{UserId: owner.Id, PlanId: plan.Id, StartTime: started, EndTime: started + 1, Status: "active", UpgradeGroup: "vip"},
				}
				require.NoError(t, db.Create(&upgraded).Error)
				notice, err := AdminInvalidateUserSubscription(upgraded[0].Id)
				require.NoError(t, err)
				assert.Nil(t, notice)
				_, err = ExpireDueSubscriptions(200)
				require.NoError(t, err)
				var savedOwner User
				require.NoError(t, db.First(&savedOwner, owner.Id).Error)
				assert.Equal(t, "vip", savedOwner.Group, "expiry must not revoke the remaining entitlement")
				_, err = AdminDeleteUserSubscription(upgraded[1].Id)
				require.NoError(t, err)
				require.NoError(t, db.First(&savedOwner, owner.Id).Error)
				assert.Equal(t, "default", savedOwner.Group)
				assert.Equal(t, owner.Quota, savedOwner.Quota)
				assert.Equal(t, owner.UsedQuota, savedOwner.UsedQuota)
				history, err := GetAllUserSubscriptions(owner.Id)
				require.NoError(t, err)
				require.Len(t, history, 2, "only the explicitly deleted row is removed")
				assert.Equal(t, "cancelled", history[0].Subscription.Status)
				assert.Equal(t, "expired", history[1].Subscription.Status)
			})

			for _, allNatural := range []bool{false, true} {
				name := "expiry first then cancel and delete restores the original group"
				if allNatural {
					name = "all natural expiry restores the original group"
				}
				t.Run(name, func(t *testing.T) {
					owner := &User{
						Username: fmt.Sprintf("expiry-first-%t", allNatural), AffCode: fmt.Sprintf("expiry-first-aff-%t", allNatural),
						Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "vip",
						Quota: 2300, UsedQuota: 19, AuthVersion: 3,
					}
					require.NoError(t, db.Create(owner).Error)
					started := common.GetTimestamp() - 60
					upgraded := []UserSubscription{
						{UserId: owner.Id, PlanId: plan.Id, StartTime: started, EndTime: started + 1, Status: "active", UpgradeGroup: "vip", PrevUserGroup: "default"},
						{UserId: owner.Id, PlanId: plan.Id, StartTime: started, EndTime: started + 86400, Status: "active", UpgradeGroup: "vip"},
						{UserId: owner.Id, PlanId: plan.Id, StartTime: started, EndTime: started + 86401, Status: "active", UpgradeGroup: "vip"},
					}
					if allNatural {
						upgraded[1].EndTime = started + 2
						upgraded[2].EndTime = started + 3
					}
					require.NoError(t, db.Create(&upgraded).Error)
					_, err := ExpireDueSubscriptions(200)
					require.NoError(t, err)
					var savedOwner User
					require.NoError(t, db.First(&savedOwner, owner.Id).Error)
					wantHistory := 3
					if !allNatural {
						assert.Equal(t, "vip", savedOwner.Group, "expiry must retain both surviving entitlements")
						_, err = AdminInvalidateUserSubscription(upgraded[1].Id)
						require.NoError(t, err)
						require.NoError(t, db.First(&savedOwner, owner.Id).Error)
						assert.Equal(t, "vip", savedOwner.Group, "cancellation must retain the final entitlement")
						_, err = AdminDeleteUserSubscription(upgraded[2].Id)
						require.NoError(t, err)
						wantHistory = 2
					}
					require.NoError(t, db.First(&savedOwner, owner.Id).Error)
					assert.Equal(t, "default", savedOwner.Group)
					assert.Equal(t, owner.Quota, savedOwner.Quota)
					assert.Equal(t, owner.UsedQuota, savedOwner.UsedQuota)
					assert.Equal(t, owner.AuthVersion, savedOwner.AuthVersion)
					history, err := GetAllUserSubscriptions(owner.Id)
					require.NoError(t, err)
					require.Len(t, history, wantHistory)
					active, err := GetAllActiveUserSubscriptions(owner.Id)
					require.NoError(t, err)
					assert.Empty(t, active)
				})
			}

			t.Run("deleting cancelled history cannot transfer its snapshot into a new grant", func(t *testing.T) {
				owner := &User{
					Username: "history-cleanup", AffCode: "history-cleanup-aff", Role: common.RoleCommonUser,
					Status: common.UserStatusEnabled, Group: "vip", Quota: 2300, UsedQuota: 19, AuthVersion: 3,
				}
				require.NoError(t, db.Create(owner).Error)
				started := common.GetTimestamp() - 60
				old := &UserSubscription{
					UserId: owner.Id, PlanId: plan.Id, StartTime: started, EndTime: started + 86400,
					Status: "active", UpgradeGroup: "vip", PrevUserGroup: "default",
				}
				require.NoError(t, db.Create(old).Error)
				_, err := AdminInvalidateUserSubscription(old.Id)
				require.NoError(t, err)
				var savedOwner User
				require.NoError(t, db.First(&savedOwner, owner.Id).Error)
				require.Equal(t, "default", savedOwner.Group)
				require.NoError(t, db.Model(&User{}).Where("id = ?", owner.Id).UpdateColumn("group", "vip").Error)
				current := &UserSubscription{
					UserId: owner.Id, PlanId: plan.Id, StartTime: common.GetTimestamp(), EndTime: started + 86400,
					Status: "active", UpgradeGroup: "vip",
				}
				require.NoError(t, db.Create(current).Error)
				_, err = AdminDeleteUserSubscription(old.Id)
				require.NoError(t, err)
				_, err = AdminInvalidateUserSubscription(current.Id)
				require.NoError(t, err)
				require.NoError(t, db.First(&savedOwner, owner.Id).Error)
				assert.Equal(t, "vip", savedOwner.Group, "historical cleanup must preserve the administrator's later manual group")
				assert.Equal(t, owner.Quota, savedOwner.Quota)
				assert.Equal(t, owner.UsedQuota, savedOwner.UsedQuota)
				assert.Equal(t, owner.AuthVersion, savedOwner.AuthVersion)
				history, err := GetAllUserSubscriptions(owner.Id)
				require.NoError(t, err)
				require.Len(t, history, 1)
				assert.Equal(t, current.Id, history[0].Subscription.Id)
				assert.Equal(t, "cancelled", history[0].Subscription.Status)
			})

			cancelled, cancel := context.WithCancel(t.Context())
			cancel()
			_, _, err = ListEffectiveUserSubscriptions(cancelled, now, 0, 2)
			assert.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestAdminSubscriptionGrantBalanceDatabaseMatrix(t *testing.T) {
	previousQuotaPerUnit := common.QuotaPerUnit
	previousRedisEnabled, previousBatchUpdateEnabled := common.RedisEnabled, common.BatchUpdateEnabled
	common.QuotaPerUnit = 100
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
		common.RedisEnabled, common.BatchUpdateEnabled = previousRedisEnabled, previousBatchUpdateEnabled
	})

	for _, engine := range []struct{ kind, env string }{
		{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"},
	} {
		t.Run(engine.kind, func(t *testing.T) {
			dsn := os.Getenv(engine.env)
			if engine.env != "" && dsn == "" {
				t.Skip("set " + engine.env + " to run this database")
			}
			db := openRequestLogStore(t, engine.kind, dsn)
			// Subscription creation reads database time outside its transaction.
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(4)
			logs := openRequestLogSQLite(t)
			useRequestLogTestStores(t, db, logs, common.DatabaseType(engine.kind), common.DatabaseTypeSQLite)
			require.NoError(t, db.AutoMigrate(&User{}, &SubscriptionPlan{}, &UserSubscription{}))
			require.NoError(t, logs.AutoMigrate(&Log{}))
			require.NoError(t, PurgeSubscriptionPlanCache())
			t.Cleanup(func() { assert.NoError(t, PurgeSubscriptionPlanCache()) })

			versionQuery := "SELECT version()"
			if engine.kind == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("admin subscription grant store: %s %s", engine.kind, version)

			for index, tc := range []struct {
				name          string
				deductBalance bool
				startingQuota int
				wantQuota     int
				wantCharged   int
				wantSubs      int
				existingSub   bool
				disabledPlan  bool
				wantError     string
			}{
				{name: "free grant", startingQuota: 100, wantQuota: 100, wantSubs: 1},
				{name: "paid grant", deductBalance: true, startingQuota: 2000, wantQuota: 749, wantCharged: 1251, wantSubs: 1},
				{name: "paid admin grant retains disabled-plan behavior", deductBalance: true, startingQuota: 2000, wantQuota: 749, wantCharged: 1251, wantSubs: 1, disabledPlan: true},
				{name: "exact balance", deductBalance: true, startingQuota: 1251, wantCharged: 1251, wantSubs: 1},
				{name: "insufficient balance", deductBalance: true, startingQuota: 1250, wantQuota: 1250, wantError: "Insufficient balance"},
				{name: "subscription limit rolls back debit", deductBalance: true, startingQuota: 2000, wantQuota: 2000, wantSubs: 1, existingSub: true, wantError: "Purchase limit for this plan has been reached"},
				{name: "free admin grant retains disabled-plan behavior", startingQuota: 100, wantQuota: 100, wantSubs: 1, disabledPlan: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					user := &User{
						Username:  fmt.Sprintf("grant-%d", index),
						AffCode:   fmt.Sprintf("grant-aff-%d", index),
						Password:  "fixture-password",
						Role:      common.RoleCommonUser,
						Status:    common.UserStatusEnabled,
						Group:     "default",
						Quota:     tc.startingQuota,
						UsedQuota: 17,
					}
					require.NoError(t, db.Create(user).Error)
					allowBalancePay, allowWalletOverflow := false, false
					plan := &SubscriptionPlan{
						Title: "Admin grant", PriceAmount: 12.501,
						DurationUnit: SubscriptionDurationMonth, DurationValue: 1,
						TotalAmount: 1000, Enabled: !tc.disabledPlan, MaxPurchasePerUser: 1,
						AllowBalancePay: &allowBalancePay, AllowWalletOverflow: &allowWalletOverflow,
					}
					require.NoError(t, db.Create(plan).Error)
					if tc.existingSub {
						_, err := CreateUserSubscriptionFromPlanTx(db, user.Id, plan, "admin")
						require.NoError(t, err)
					}

					var err error
					if tc.deductBalance {
						var result *AdminBindSubscriptionResult
						result, err = AdminBindSubscriptionWithBalance(user.Id, plan.Id, "")
						if tc.wantError == "" {
							require.NotNil(t, result)
							assert.Equal(t, tc.wantCharged, result.ChargedQuota)
						} else {
							assert.Nil(t, result)
						}
					} else {
						_, err = AdminBindSubscription(user.Id, plan.Id, "")
					}
					if tc.wantError != "" {
						require.EqualError(t, err, tc.wantError)
					} else {
						require.NoError(t, err)
					}

					var savedUser User
					require.NoError(t, db.First(&savedUser, user.Id).Error)
					assert.Equal(t, tc.wantQuota, savedUser.Quota)
					assert.Equal(t, 17, savedUser.UsedQuota, "a grant does not count as inference usage")
					var subscriptions []UserSubscription
					require.NoError(t, db.Where("user_id = ?", user.Id).Find(&subscriptions).Error)
					require.Len(t, subscriptions, tc.wantSubs)
					if tc.wantError == "" {
						assert.Equal(t, plan.Id, subscriptions[0].PlanId)
						assert.Equal(t, "active", subscriptions[0].Status)
						assert.Equal(t, "admin", subscriptions[0].Source)
						assert.EqualValues(t, 1000, subscriptions[0].AmountTotal)
						assert.False(t, subscriptions[0].AllowWalletOverflow)
						assert.Greater(t, subscriptions[0].EndTime, subscriptions[0].StartTime)
					}
					var purchaseLogs []Log
					require.NoError(t, logs.Where("user_id = ?", user.Id).Find(&purchaseLogs).Error)
					if tc.wantCharged == 0 {
						assert.Empty(t, purchaseLogs, "a free or rejected grant writes no purchase log")
						return
					}
					require.Len(t, purchaseLogs, 1)
					assert.Equal(t, LogTypeTopup, purchaseLogs[0].Type)
					assert.Equal(t, "Subscription purchased with balance, plan: Admin grant, payment amount: 12.50, quota deducted: 1251", purchaseLogs[0].Content)
				})
			}
		})
	}
}

func TestAdminResetPlanSubscriptionsNoMatchSucceeds(t *testing.T) {
	truncateTables(t)

	plan := &SubscriptionPlan{
		Id:            9601,
		Title:         "Empty",
		PriceAmount:   10,
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   1000,
	}
	seedSubscriptionResetPlan(t, plan)

	result, err := AdminResetPlanSubscriptionsForOperator(plan.Id, true, common.RoleRootUser, testManageTargetGuard)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Zero(t, result.MatchedCount)
	assert.Zero(t, result.ResetCount)
	assert.Zero(t, result.UserCount)
	assert.Zero(t, result.SkippedUserCount)
	assert.Empty(t, result.AffectedUserIds)
}

// A non-root operator's plan-wide reset skips peers and higher tiers and
// reports how many users were skipped; root resets everyone.
// testManageTargetGuard mirrors the console hierarchy rule that
// controller.canManageTargetRole enforces: a root operator manages every role,
// a non-root administrator manages only strictly lower tiers.
func testManageTargetGuard(operatorRole int, targetRole int) bool {
	if operatorRole == common.RoleRootUser {
		return true
	}
	return common.IsAdminRole(operatorRole) && operatorRole > targetRole
}

func TestAdminResetPlanSubscriptionsForOperatorSkipsUnmanagedTiers(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:            9701,
		Title:         "Tiered",
		PriceAmount:   10,
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   1000,
	}
	seedSubscriptionResetPlan(t, plan)

	commonUser := &User{Username: "reset-common", AffCode: "reset-common-aff", Password: "fixture", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
	peerAdmin := &User{Username: "reset-peer", AffCode: "reset-peer-aff", Password: "fixture", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, Group: "default"}
	rootUser := &User{Username: "reset-root", AffCode: "reset-root-aff", Password: "fixture", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}
	for _, user := range []*User{commonUser, peerAdmin, rootUser} {
		require.NoError(t, DB.Create(user).Error)
	}
	activeEnd := now + 30*24*3600
	seedSubscriptionResetSub(t, &UserSubscription{UserId: commonUser.Id, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 500, StartTime: now - 3600, EndTime: activeEnd, Status: "active"})
	seedSubscriptionResetSub(t, &UserSubscription{UserId: peerAdmin.Id, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 600, StartTime: now - 3600, EndTime: activeEnd, Status: "active"})
	seedSubscriptionResetSub(t, &UserSubscription{UserId: rootUser.Id, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 700, StartTime: now - 3600, EndTime: activeEnd, Status: "active"})

	t.Run("admin operator skips peers and root", func(t *testing.T) {
		result, err := AdminResetPlanSubscriptionsForOperator(plan.Id, true, common.RoleAdminUser, testManageTargetGuard)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, 3, result.MatchedCount)
		assert.Equal(t, 1, result.ResetCount)
		assert.Equal(t, 1, result.UserCount)
		assert.Equal(t, []int{commonUser.Id}, result.AffectedUserIds)
		assert.Equal(t, 2, result.SkippedUserCount)

		var commonSub, peerSub, rootSub UserSubscription
		require.NoError(t, DB.Where("user_id = ?", commonUser.Id).First(&commonSub).Error)
		require.NoError(t, DB.Where("user_id = ?", peerAdmin.Id).First(&peerSub).Error)
		require.NoError(t, DB.Where("user_id = ?", rootUser.Id).First(&rootSub).Error)
		assert.Zero(t, commonSub.AmountUsed)
		assert.EqualValues(t, 600, peerSub.AmountUsed, "a peer admin's subscription stays untouched")
		assert.EqualValues(t, 700, rootSub.AmountUsed, "a root user's subscription stays untouched")
	})

	t.Run("root operator resets everyone", func(t *testing.T) {
		result, err := AdminResetPlanSubscriptionsForOperator(plan.Id, true, common.RoleRootUser, testManageTargetGuard)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, 3, result.MatchedCount)
		assert.Equal(t, 3, result.ResetCount)
		assert.Equal(t, 3, result.UserCount)
		assert.Equal(t, 0, result.SkippedUserCount)

		var peerSub, rootSub UserSubscription
		require.NoError(t, DB.Where("user_id = ?", peerAdmin.Id).First(&peerSub).Error)
		require.NoError(t, DB.Where("user_id = ?", rootUser.Id).First(&rootSub).Error)
		assert.Zero(t, peerSub.AmountUsed)
		assert.Zero(t, rootSub.AmountUsed)
	})
}
