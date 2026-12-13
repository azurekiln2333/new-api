package model

import (
	"context"
	"crypto/hmac"
	"errors"
	"net"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	ErrPublicKeyUsageUnavailable = errors.New("public key usage is unavailable")
	ErrPublicKeyUsageStorage     = errors.New("public key usage storage is unavailable")
)

// PublicKeyUsageEnabled reads committed policy, not a node's delayed option map.
func PublicKeyUsageEnabled(ctx context.Context) (bool, error) {
	if ctx == nil || DB == nil {
		return false, ErrPublicKeyUsageStorage
	}
	var option Option
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where(map[string]any{"key": operation_setting.PublicKeyUsageEnabledOptionKey}).Take(&option).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil || operation_setting.ValidateTokenOption(option.Key, option.Value) != nil {
		return false, ErrPublicKeyUsageStorage
	}
	return option.Value == "true", nil
}

type PublicKeyUsage struct {
	RemainingQuota int                             `json:"remaining_quota"`
	UsedQuota      int                             `json:"used_quota"`
	Unlimited      bool                            `json:"unlimited"`
	ExpiresAt      *int64                          `json:"expires_at"`
	Status         string                          `json:"status"`
	QuotaSource    string                          `json:"quota_source"`
	AsOf           int64                           `json:"as_of"`
	Usage          map[string]PublicKeyUsageWindow `json:"usage"`
	RecentLogs     []PublicKeyUsageLog             `json:"recent_logs"`
}

type PublicKeyUsageWindow struct {
	ConsumeCount     int64                       `json:"consume_count"`
	Quota            int64                       `json:"quota"`
	RefundQuota      int64                       `json:"refund_quota"`
	PromptTokens     int64                       `json:"prompt_tokens"`
	CompletionTokens int64                       `json:"completion_tokens"`
	Coverage         UsageStatisticsCoverageView `json:"coverage"`
}

// PublicKeyUsageLog is a numeric allowlist. Never add Log.Other or Content here.
type PublicKeyUsageLog struct {
	CreatedAt        int64 `json:"created_at"`
	Type             int   `json:"type"`
	Quota            int64 `json:"quota"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	UseTime          int64 `json:"use_time"`
	IsStream         bool  `json:"is_stream"`
}

// ReadPublicKeyUsage never authenticates a session, touches a quota counter or
// publishes a cache. Current SQL policy fences cached quota metadata.
func ReadPublicKeyUsage(ctx context.Context, key, clientIP string, asOf int64) (*PublicKeyUsage, error) {
	if ctx == nil || DB == nil || LOG_DB == nil || asOf <= 7*86400 {
		return nil, ErrPublicKeyUsageStorage
	}
	database := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	var token Token
	err := database.Where(map[string]any{"key": key}).Take(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrPublicKeyUsageUnavailable
	}
	if err != nil {
		return nil, ErrPublicKeyUsageStorage
	}
	// MySQL key collation can be case-insensitive. Credential equality is not.
	if !hmac.Equal([]byte(token.Key), []byte(key)) || token.UserId <= 0 || token.Id <= 0 ||
		(token.Status != common.TokenStatusEnabled && token.Status != common.TokenStatusExhausted) ||
		(token.ExpiredTime != -1 && token.ExpiredTime <= asOf) {
		return nil, ErrPublicKeyUsageUnavailable
	}
	if allowed := token.GetIpLimits(); len(allowed) > 0 && !common.IsIpInCIDRList(net.ParseIP(clientIP), allowed) {
		return nil, ErrPublicKeyUsageUnavailable
	}
	var owner User
	err = database.Select("id", "status").Where("id = ?", token.UserId).Take(&owner).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && owner.Status != common.UserStatusEnabled {
		return nil, ErrPublicKeyUsageUnavailable
	}
	if err != nil {
		return nil, ErrPublicKeyUsageStorage
	}
	result := &PublicKeyUsage{RemainingQuota: token.RemainQuota, UsedQuota: token.UsedQuota, Unlimited: token.UnlimitedQuota,
		Status: "enabled", QuotaSource: "database", AsOf: asOf, Usage: make(map[string]PublicKeyUsageWindow), RecentLogs: []PublicKeyUsageLog{}}
	if token.ExpiredTime != -1 {
		result.ExpiresAt = common.GetPointer(token.ExpiredTime)
	}
	if common.RedisEnabled {
		if common.RDB == nil {
			return nil, ErrPublicKeyUsageStorage
		}
		var cached Token
		err := common.RedisHGetObjWithContext(ctx, getTokenCacheKey(key), &cached, "Id", "UserId", "RemainQuota", "UsedQuota", "CacheMAC", "CacheExpiresAt")
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, ErrPublicKeyUsageStorage
		}
		if err == nil {
			cached.Key = key
			mac, macErr := cached.cacheMAC()
			if macErr != nil || !validAuthCacheMAC(mac, cached.CacheMAC, cached.CacheExpiresAt) || cached.Id != token.Id || cached.UserId != token.UserId {
				return nil, ErrPublicKeyUsageStorage
			}
			result.RemainingQuota, result.UsedQuota, result.QuotaSource = cached.RemainQuota, cached.UsedQuota, "redis"
		}
	}
	if result.RemainingQuota < -common.MaxWalletQuota || result.RemainingQuota > common.MaxWalletQuota || result.UsedQuota < 0 || result.UsedQuota > common.MaxWalletQuota {
		return nil, ErrPublicKeyUsageStorage
	}
	if token.Status == common.TokenStatusExhausted || !result.Unlimited && result.RemainingQuota <= 0 {
		result.Status = "exhausted"
	}
	windows, err := readPublicKeyUsageWindows(ctx, token.UserId, token.Id, asOf)
	if err != nil {
		return nil, ErrPublicKeyUsageStorage
	}
	result.Usage = windows
	query := LOG_DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&Log{}).
		Select("created_at", "type", "quota", "prompt_tokens", "completion_tokens", "use_time", "is_stream").
		Where("user_id = ? AND token_id = ? AND type IN ? AND created_at >= ? AND created_at <= ?",
			token.UserId, token.Id, []int{LogTypeConsume, LogTypeRefund, LogTypeError}, asOf-7*86400+1, asOf)
	order := "created_at DESC, id DESC"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	if err := query.Order(order).Limit(20).Find(&result.RecentLogs).Error; err != nil {
		return nil, ErrPublicKeyUsageStorage
	}
	for _, row := range result.RecentLogs {
		for _, value := range []int64{row.Quota, row.PromptTokens, row.CompletionTokens, row.UseTime} {
			if value < 0 || value > int64(common.MaxWalletQuota) {
				return nil, ErrPublicKeyUsageStorage
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ErrPublicKeyUsageStorage
	}
	// Cross-store reads do not hold an authorization row lock. Before disclosing
	// their result, reject a revoked key, disabled owner or changed token policy.
	var current Token
	if err := database.Where("id = ? AND user_id = ?", token.Id, token.UserId).Take(&current).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPublicKeyUsageUnavailable
		}
		return nil, ErrPublicKeyUsageStorage
	}
	if !hmac.Equal([]byte(current.Key), []byte(key)) || current.Status != token.Status || current.ExpiredTime != token.ExpiredTime ||
		current.UnlimitedQuota != token.UnlimitedQuota || strings.Join(current.GetIpLimits(), "\n") != strings.Join(token.GetIpLimits(), "\n") {
		return nil, ErrPublicKeyUsageUnavailable
	}
	owner = User{}
	if err := database.Select("id", "status").Where("id = ?", token.UserId).Take(&owner).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPublicKeyUsageUnavailable
		}
		return nil, ErrPublicKeyUsageStorage
	}
	if owner.Status != common.UserStatusEnabled {
		return nil, ErrPublicKeyUsageUnavailable
	}
	return result, nil
}

// Source-ready facts include unapplied projections. Diagnostic retention has no
// role in these totals; exact known token identity never falls back to its name.
func readPublicKeyUsageWindows(ctx context.Context, userID, tokenID int, asOf int64) (map[string]PublicKeyUsageWindow, error) {
	const identityKnown = UsageEventKnownUserID | UsageEventKnownTokenID
	const requiredKnown = identityKnown | UsageEventKnownQuota | UsageEventKnownPromptTokens | UsageEventKnownCompletionTokens
	var rows []struct {
		Kind       UsageEventKind
		Recent     int
		Count      int64
		Quota      int64
		Prompt     int64
		Completion int64
		Unknown    int64
	}
	dayStart, weekStart := asOf-86400+1, asOf-7*86400+1
	// Keep uncertain attribution in the same statement as numeric aggregation.
	// A known different user/token never widens the scope; a potentially matching
	// unknown identity makes the whole subtotal unavailable, not an omitted zero.
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&UsageEvent{}).
		Where("source_state = ? AND kind IN ? AND occurred_at >= ? AND occurred_at <= ?",
			UsageEventSourceReady, []UsageEventKind{UsageEventKindConsume, UsageEventKindRefund}, weekStart, asOf).
		Where("(user_id = ? OR (known_mask & ?) = 0) AND (token_id = ? OR (known_mask & ?) = 0)",
			userID, UsageEventKnownUserID, tokenID, UsageEventKnownTokenID).
		Select(`kind, CASE WHEN occurred_at >= ? THEN 1 ELSE 0 END AS recent,
			COUNT(*) AS count, COALESCE(SUM(quota_magnitude), 0) AS quota,
			COALESCE(SUM(prompt_tokens), 0) AS prompt, COALESCE(SUM(completion_tokens), 0) AS completion,
			COALESCE(SUM(CASE WHEN (known_mask & ?) <> ? THEN 1 ELSE 0 END), 0) AS unknown`, dayStart, requiredKnown, requiredKnown).
		Group("kind, recent").Scan(&rows).Error
	if err != nil {
		return nil, ErrPublicKeyUsageStorage
	}
	result := make(map[string]PublicKeyUsageWindow, 2)
	for _, window := range []struct {
		name  string
		start int64
	}{{"24h", dayStart}, {"7d", weekStart}} {
		coverage, err := GetUsageStatisticsCoverage(ctx, UsageStatisticsFacts, window.start, asOf)
		if err != nil {
			return nil, err
		}
		sample := PublicKeyUsageWindow{Coverage: coverage}
		for _, row := range rows {
			if window.name == "24h" && row.Recent == 0 {
				continue
			}
			if row.Unknown != 0 {
				return nil, ErrUsageStatisticsNotReady
			}
			if row.Kind == UsageEventKindRefund {
				sample.RefundQuota, err = checkedUsageAdd(sample.RefundQuota, row.Quota)
				if err != nil {
					return nil, err
				}
				continue
			}
			for _, field := range []struct {
				target *int64
				value  int64
			}{
				{&sample.ConsumeCount, row.Count}, {&sample.Quota, row.Quota}, {&sample.PromptTokens, row.Prompt}, {&sample.CompletionTokens, row.Completion},
			} {
				value, err := checkedUsageAdd(*field.target, field.value)
				if err != nil || value > int64(common.MaxWalletQuota) {
					return nil, ErrUsageEventOverflow
				}
				*field.target = value
			}
		}
		if sample.RefundQuota > int64(common.MaxWalletQuota) {
			return nil, ErrUsageEventOverflow
		}
		result[window.name] = sample
	}
	return result, nil
}
