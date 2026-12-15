package model

import (
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	quotaLogger "github.com/QuantumNous/new-api/logger"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	RedemptionKindQuota        = "quota"
	RedemptionKindSubscription = "subscription"
)

// An absent kind is the released quota-code contract, including SQL NULL.
func (redemption *Redemption) IsSubscription() bool {
	return redemption.Kind == RedemptionKindSubscription
}

func (redemption *Redemption) ValidateReward() error {
	if redemption.Kind == "" {
		redemption.Kind = RedemptionKindQuota
	}
	if redemption.IsSubscription() {
		if redemption.SubscriptionPlanId <= 0 {
			return common.NewMessage("Select a subscription plan")
		}
		redemption.Quota = 0
		return nil
	}
	if redemption.Kind != RedemptionKindQuota || redemption.SubscriptionPlanId != 0 {
		return common.NewMessage("Invalid redemption code type")
	}
	if redemption.Quota <= 0 {
		return common.NewMessage("Redemption quota must be positive")
	}
	return common.ValidateWalletQuota(redemption.Quota)
}

type Redemption struct {
	Id                    int            `json:"id"`
	UserId                int            `json:"user_id"`
	Key                   string         `json:"key" gorm:"type:char(32);uniqueIndex"`
	Status                int            `json:"status" gorm:"default:1"`
	Name                  string         `json:"name" gorm:"index"`
	Quota                 int            `json:"quota" gorm:"default:100"`
	Kind                  string         `json:"kind" gorm:"type:varchar(16);<-:create"`
	SubscriptionPlanId    int            `json:"subscription_plan_id" gorm:"<-:create"`
	SubscriptionPlanTitle string         `json:"subscription_plan_title,omitempty" gorm:"-:all"`
	GenerationId          string         `json:"generation_id,omitempty" gorm:"-:all"`
	CreatedTime           int64          `json:"created_time" gorm:"bigint"`
	RedeemedTime          int64          `json:"redeemed_time" gorm:"bigint"`
	Count                 int            `json:"count" gorm:"-:all"` // only for api request
	UsedUserId            int            `json:"used_user_id"`
	DeletedAt             gorm.DeletedAt `gorm:"index"`
	ExpiredTime           int64          `json:"expired_time" gorm:"bigint"` // 过期时间，0 表示不过期
	BatchId               string         `json:"batch_id" gorm:"type:varchar(32);default:'';<-:create"`
	LimitPerUser          bool           `json:"limit_per_user,omitempty" gorm:"-:all"` // creation request only
}

// RedemptionBatchClaim survives code deletion so a user's batch allowance
// cannot be reset. The unique index enforces the limit across gateway nodes.
type RedemptionBatchClaim struct {
	Id           int
	BatchId      string `gorm:"type:varchar(32);not null;uniqueIndex:idx_redemption_batch_user"`
	UserId       int    `gorm:"not null;uniqueIndex:idx_redemption_batch_user"`
	RedemptionId int
	CreatedTime  int64 `gorm:"bigint"`
}

func GetAllRedemptions(startIdx int, num int) (redemptions []*Redemption, total int64, err error) {
	// 开始事务
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// 获取总数
	err = tx.Model(&Redemption{}).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 获取分页数据
	err = tx.Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err := populateRedemptionPlanTitles(tx, redemptions); err != nil {
		tx.Rollback()
		return nil, 0, err
	}
	// 提交事务
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return redemptions, total, nil
}

func SearchRedemptions(keyword string, status string, startIdx int, num int, filters ...CodeExportFilter) (redemptions []*Redemption, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&Redemption{})
	if len(filters) > 0 {
		query = applyRedemptionRewardFilter(query, filters[0])
	}

	if keyword != "" {
		if id, err := strconv.Atoi(keyword); err == nil {
			query = query.Where("id = ? OR name LIKE ?", id, keyword+"%")
		} else {
			query = query.Where("name LIKE ?", keyword+"%")
		}
	}

	if status != "" {
		now := common.GetTimestamp()
		switch status {
		case "expired":
			query = query.Where(
				"status = ? AND expired_time != 0 AND expired_time < ?",
				common.RedemptionCodeStatusEnabled,
				now,
			)
		case strconv.Itoa(common.RedemptionCodeStatusEnabled):
			query = query.Where(
				"status = ? AND (expired_time = 0 OR expired_time >= ?)",
				common.RedemptionCodeStatusEnabled,
				now,
			)
		case strconv.Itoa(common.RedemptionCodeStatusDisabled):
			query = query.Where("status = ?", common.RedemptionCodeStatusDisabled)
		case strconv.Itoa(common.RedemptionCodeStatusUsed):
			query = query.Where("status = ?", common.RedemptionCodeStatusUsed)
		}
	}

	// Get total count
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated data
	err = query.Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err := populateRedemptionPlanTitles(tx, redemptions); err != nil {
		tx.Rollback()
		return nil, 0, err
	}
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return redemptions, total, nil
}

// Populate only subscription rows, leaving quota-only installations/fixtures on
// their released read path and using one bounded plan query per result page.
func populateRedemptionPlanTitles(tx *gorm.DB, rows []*Redemption) error {
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.IsSubscription() {
			ids = append(ids, row.SubscriptionPlanId)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var plans []SubscriptionPlan
	if err := tx.Select("id", "title").Where("id IN ?", ids).Find(&plans).Error; err != nil {
		return err
	}
	titles := make(map[int]string, len(plans))
	for _, plan := range plans {
		titles[plan.Id] = plan.Title
	}
	for _, row := range rows {
		row.SubscriptionPlanTitle = titles[row.SubscriptionPlanId]
	}
	return nil
}

func GetRedemptionById(id int) (*Redemption, error) {
	if id == 0 {
		return nil, common.NewMessage("ID is empty")
	}
	redemption := Redemption{Id: id}
	var err error = nil
	err = DB.First(&redemption, "id = ?", id).Error
	if err == nil {
		err = populateRedemptionPlanTitles(DB, []*Redemption{&redemption})
	}
	return &redemption, err
}

type RedemptionResult struct {
	Quota              int
	Kind               string
	SubscriptionPlanId int
}

// Redeem preserves the numeric quota return contract for existing callers.
func Redeem(key string, userId int) (int, error) {
	result, err := RedeemCode(key, userId)
	if err != nil {
		return 0, err
	}
	return result.Quota, nil
}

func RedeemCode(key string, userId int) (*RedemptionResult, error) {
	if key == "" {
		return nil, errors.New("redemption code not provided")
	}
	if userId == 0 {
		return nil, errors.New("invalid user id")
	}
	redemption := &Redemption{}

	keyCol := "`key`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		keyCol = `"key"`
	}
	common.RandomSleep()
	var subscription *UserSubscription
	var planTitle string
	err := DB.Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		// Serialize the per-user plan allowance with purchases/admin grants.
		// SQLite takes its writer lock before the first read to avoid a stale
		// deferred read snapshot on concurrent redemptions.
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&User{}).Where("id = ?", userId).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		var user User
		if err := lockForUpdate(tx).Select("id").First(&user, userId).Error; err != nil {
			return err
		}
		err := lockForUpdate(tx).Where(keyCol+" = ?", key).First(redemption).Error
		if err != nil {
			return errors.New("invalid redemption code")
		}
		if redemption.Status != common.RedemptionCodeStatusEnabled {
			return errors.New("redemption code already used")
		}
		if redemption.ExpiredTime != 0 && redemption.ExpiredTime < common.GetTimestamp() {
			return errors.New("redemption code expired")
		}
		if redemption.BatchId != "" {
			claim := RedemptionBatchClaim{
				BatchId:      redemption.BatchId,
				UserId:       userId,
				RedemptionId: redemption.Id,
				CreatedTime:  common.GetTimestamp(),
			}
			// Insert, code consumption, and quota credit commit together. A
			// duplicate claim or failed credit leaves the code available.
			if err := tx.Create(&claim).Error; err != nil {
				return err
			}
		}
		// Compare-and-swap on status: only the transaction that flips
		// enabled -> used may credit quota, so a concurrent redeem of the
		// same code loses here even without a row lock (e.g. on SQLite).
		result := tx.Model(&Redemption{}).
			Where("id = ? AND status = ?", redemption.Id, common.RedemptionCodeStatusEnabled).
			Updates(map[string]any{
				"redeemed_time": common.GetTimestamp(),
				"status":        common.RedemptionCodeStatusUsed,
				"used_user_id":  userId,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errors.New("redemption code already used")
		}
		if redemption.IsSubscription() {
			if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
				if err := tx.Model(&SubscriptionPlan{}).Where("id = ?", redemption.SubscriptionPlanId).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
					return err
				}
			}
			var plan SubscriptionPlan
			// Serialize code eligibility with an administrator disabling the
			// plan, using this transaction's current row on every dialect.
			if err := lockForUpdate(tx).First(&plan, redemption.SubscriptionPlanId).Error; err != nil {
				return err
			}
			if !plan.Enabled {
				return common.NewMessage("Subscription plan is not enabled")
			}
			subscription, err = CreateUserSubscriptionFromPlanTx(tx, userId, &plan, "redemption")
			planTitle = plan.Title
			return err
		}
		if redemption.Kind != "" && redemption.Kind != RedemptionKindQuota {
			return ErrRedeemFailed
		}
		return creditTopUpQuota(tx, userId, redemption.Quota, nil)
	})
	if err != nil {
		// Driver errors can contain code values and must never reach logs.
		return nil, ErrRedeemFailed
	}
	if subscription != nil {
		if subscription.PrevUserGroup != "" {
			refreshSubscriptionUserGroupCache(userId, "subscription redemption")
		}
		// Code and sensitive state are server-only; the user-facing log stores
		// only the plan identity, not the usable credential.
		RecordLog(userId, LogTypeTopup, common.NewMessage("Subscription redeemed, plan: {{plan}}, code ID {{id}}", map[string]any{"plan": planTitle, "id": redemption.Id}))
		return &RedemptionResult{Kind: RedemptionKindSubscription, SubscriptionPlanId: redemption.SubscriptionPlanId}, nil
	}
	syncCreditUserQuotaCache(userId, redemption.Quota, common.LogText("redemption"))
	RecordLog(userId, LogTypeTopup, common.NewMessage("Topped up {{quota}} with a redemption code, code ID {{id}}", map[string]any{"quota": quotaLogger.FormatQuota(redemption.Quota), "id": redemption.Id}))
	return &RedemptionResult{Kind: RedemptionKindQuota, Quota: redemption.Quota}, nil
}

func ValidateSubscriptionRedemptionPlanTx(tx *gorm.DB, planId int) error {
	if tx == nil || planId <= 0 {
		return errors.New("invalid subscription redemption plan")
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if err := tx.Model(&SubscriptionPlan{}).Where("id = ?", planId).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
			return err
		}
	}
	var plan SubscriptionPlan
	if err := lockForUpdate(tx).Select("id", "enabled").First(&plan, planId).Error; err != nil {
		return common.NewMessage("Select a subscription plan")
	}
	if !plan.Enabled {
		return common.NewMessage("Subscription plan is not enabled")
	}
	return nil
}

func (redemption *Redemption) BeforeCreate(tx *gorm.DB) error {
	if !redemption.IsSubscription() {
		return nil
	}
	if err := redemption.ValidateReward(); err != nil {
		return err
	}
	return ValidateSubscriptionRedemptionPlanTx(tx, redemption.SubscriptionPlanId)
}

func (redemption *Redemption) Insert() error {
	if err := redemption.ValidateReward(); err != nil {
		return err
	}
	return DB.Create(redemption).Error
}

func (redemption *Redemption) SelectUpdate() error {
	if redemption.IsSubscription() {
		return redemption.updateSubscriptionCode("status")
	}
	// This can update zero values.
	return DB.Model(redemption).Select("redeemed_time", "status").Updates(redemption).Error
}

// Update Make sure your token's fields is completed, because this will update non-zero values
func (redemption *Redemption) Update() error {
	if err := redemption.ValidateReward(); err != nil {
		return err
	}
	if redemption.IsSubscription() {
		return redemption.updateSubscriptionCode("name", "status", "quota", "expired_time")
	}
	return DB.Model(redemption).Select("name", "status", "quota", "redeemed_time", "expired_time").Updates(redemption).Error
}

// Subscription entitlement consumption is final. Guard the actual write so an
// administrator's stale form cannot reenable a code after a concurrent claim.
// Redemption timestamps/claimants remain owned by the grant transaction.
func (redemption *Redemption) updateSubscriptionCode(columns ...string) error {
	if redemption.Id <= 0 {
		return common.NewMessage("ID is empty")
	}
	writer := DB.Model(redemption).Where("kind = ?", RedemptionKindSubscription)
	if redemption.Status != common.RedemptionCodeStatusUsed {
		writer = writer.Where("status <> ?", common.RedemptionCodeStatusUsed)
	}
	result := writer.Select(columns).Updates(redemption)
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	// MySQL reports zero changed rows for a valid no-op edit. Read back only
	// in that case; the guarded write above is the single-use boundary.
	var stored Redemption
	if err := DB.Select("id", "kind", "status").First(&stored, redemption.Id).Error; err != nil {
		return err
	}
	if !stored.IsSubscription() || stored.Status == common.RedemptionCodeStatusUsed && redemption.Status != common.RedemptionCodeStatusUsed {
		return ErrRedeemFailed
	}
	return nil
}

func (redemption *Redemption) Delete() error {
	var err error
	err = DB.Delete(redemption).Error
	return err
}

func DeleteRedemptionById(id int) (err error) {
	if id == 0 {
		return common.NewMessage("ID is empty")
	}
	redemption := Redemption{Id: id}
	err = DB.Where(redemption).First(&redemption).Error
	if err != nil {
		return err
	}
	return redemption.Delete()
}

func DeleteInvalidRedemptions() (int64, error) {
	now := common.GetTimestamp()
	result := DB.Where("status IN ? OR (status = ? AND expired_time != 0 AND expired_time < ?)", []int{common.RedemptionCodeStatusUsed, common.RedemptionCodeStatusDisabled}, common.RedemptionCodeStatusEnabled, now).Delete(&Redemption{})
	return result.RowsAffected, result.Error
}

// BatchDeleteRedemptions soft-deletes the selected codes in one statement.
func BatchDeleteRedemptions(ids []int) (int64, error) {
	if len(ids) == 0 || len(ids) > 1000 {
		return 0, errors.New("select between 1 and 1000 redemption codes")
	}
	for _, id := range ids {
		if id <= 0 {
			return 0, errors.New("redemption IDs must be positive")
		}
	}
	result := DB.Where("id IN ?", ids).Delete(&Redemption{})
	return result.RowsAffected, result.Error
}
