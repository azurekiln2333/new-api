package service

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type TokenDetails struct {
	TextTokens  int
	AudioTokens int
	ImageTokens int
}

type QuotaInfo struct {
	InputDetails         TokenDetails
	OutputDetails        TokenDetails
	ModelName            string
	UsePrice             bool
	ModelPrice           float64
	ModelRatio           float64
	GroupRatio           float64
	CompletionRatio      float64
	AudioRatio           float64
	AudioCompletionRatio float64
	ImageRatio           float64
	UseFrozenRatios      bool
}

func hasCustomModelRatio(modelName string, currentRatio float64) bool {
	defaultRatio, exists := ratio_setting.GetDefaultModelRatioMap()[modelName]
	if !exists {
		return true
	}
	return currentRatio != defaultRatio
}

func calculateAudioQuota(info QuotaInfo) (int, *common.QuotaClamp) {
	if info.UsePrice {
		modelPrice := decimal.NewFromFloat(info.ModelPrice)
		quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		groupRatio := decimal.NewFromFloat(info.GroupRatio)

		quota := modelPrice.Mul(quotaPerUnit).Mul(groupRatio)
		return common.QuotaFromDecimalChecked(quota)
	}

	completionRatioValue := ratio_setting.GetCompletionRatio(info.ModelName)
	audioRatioValue := ratio_setting.GetAudioRatio(info.ModelName)
	audioCompletionRatioValue := ratio_setting.GetAudioCompletionRatio(info.ModelName)
	imageRatioValue, _ := ratio_setting.GetImageRatio(info.ModelName)
	if info.UseFrozenRatios {
		completionRatioValue = info.CompletionRatio
		audioRatioValue = info.AudioRatio
		audioCompletionRatioValue = info.AudioCompletionRatio
		imageRatioValue = info.ImageRatio
	}
	completionRatio := decimal.NewFromFloat(completionRatioValue)
	audioRatio := decimal.NewFromFloat(audioRatioValue)
	audioCompletionRatio := decimal.NewFromFloat(audioCompletionRatioValue)

	groupRatio := decimal.NewFromFloat(info.GroupRatio)
	modelRatio := decimal.NewFromFloat(info.ModelRatio)
	ratio := groupRatio.Mul(modelRatio)

	inputTextTokens := decimal.NewFromInt(int64(info.InputDetails.TextTokens))
	outputTextTokens := decimal.NewFromInt(int64(info.OutputDetails.TextTokens))
	inputAudioTokens := decimal.NewFromInt(int64(info.InputDetails.AudioTokens))
	outputAudioTokens := decimal.NewFromInt(int64(info.OutputDetails.AudioTokens))
	inputImageTokens := decimal.NewFromInt(int64(info.InputDetails.ImageTokens))
	outputImageTokens := decimal.NewFromInt(int64(info.OutputDetails.ImageTokens))

	quota := decimal.Zero
	quota = quota.Add(inputTextTokens)
	quota = quota.Add(outputTextTokens.Mul(completionRatio))
	quota = quota.Add(inputAudioTokens.Mul(audioRatio))
	quota = quota.Add(outputAudioTokens.Mul(audioRatio).Mul(audioCompletionRatio))
	quota = quota.Add(inputImageTokens.Mul(decimal.NewFromFloat(imageRatioValue)))
	quota = quota.Add(outputImageTokens.Mul(completionRatio))

	quota = quota.Mul(ratio)

	// If ratio is not zero and quota is less than or equal to zero, set quota to 1
	if !ratio.IsZero() && quota.LessThanOrEqual(decimal.Zero) {
		quota = decimal.NewFromInt(1)
	}

	return common.QuotaFromDecimalChecked(quota)
}

// RealtimeBilling keeps the accepted usage and cumulative session hold for one
// WebSocket. The final quota is settled once by PostWssConsumeQuota.
type RealtimeBilling struct {
	Usage dto.RealtimeUsage
	cost  int
}

// AddResponse includes a successfully completed upstream response even when
// its cumulative hold fails, so final accounting retains delivered usage.
func (session *RealtimeBilling) AddResponse(ctx *gin.Context, info *relaycommon.RelayInfo, part *dto.RealtimeUsage) (int, error) {
	if session == nil || ctx == nil || info == nil || part == nil {
		return 0, errors.New("invalid realtime billing input")
	}
	if err := session.AddUsage(part); err != nil {
		return 0, err
	}
	target, _ := realtimeQuota(info, info.GetBillingModelName(), &session.Usage)
	if target > 0 || info.QuotaClamp != nil {
		if apiErr := PreConsumeBilling(ctx, target, info); apiErr != nil {
			return 0, apiErr
		}
	}
	delta := max(0, target-session.cost)
	session.cost = max(session.cost, target)
	return delta, nil
}

// AddUsage accumulates validated response facts without reserving quota. It is
// used only when socket teardown cannot access request context for a final hold.
func (session *RealtimeBilling) AddUsage(part *dto.RealtimeUsage) error {
	if session == nil {
		return errors.New("invalid realtime billing session")
	}
	return addRealtimeUsage(&session.Usage, part)
}

// ErrInvalidRealtimeUsage marks unusable upstream facts, distinct from a
// reservation failure after valid usage was accepted.
var ErrInvalidRealtimeUsage = errors.New("invalid realtime usage")

func addRealtimeUsage(total, part *dto.RealtimeUsage) error {
	if total == nil || part == nil {
		return ErrInvalidRealtimeUsage
	}
	updated, err := normalizeRealtimeUsage(*total)
	if err != nil {
		return err
	}
	normalized, err := normalizeRealtimeUsage(*part)
	if err != nil {
		return err
	}
	part = &normalized
	for _, field := range [...]struct {
		dst   *int
		count int
	}{
		{&updated.TotalTokens, part.TotalTokens},
		{&updated.InputTokens, part.InputTokens},
		{&updated.OutputTokens, part.OutputTokens},
		{&updated.InputTokenDetails.CachedTokens, part.InputTokenDetails.CachedTokens},
		{&updated.InputTokenDetails.CachedCreationTokens, part.InputTokenDetails.CachedCreationTokens},
		{&updated.InputTokenDetails.CacheWriteTokens, part.InputTokenDetails.CacheWriteTokens},
		{&updated.InputTokenDetails.CacheCreationInputTokens, part.InputTokenDetails.CacheCreationInputTokens},
		{&updated.InputTokenDetails.TextTokens, part.InputTokenDetails.TextTokens},
		{&updated.InputTokenDetails.AudioTokens, part.InputTokenDetails.AudioTokens},
		{&updated.InputTokenDetails.ImageTokens, part.InputTokenDetails.ImageTokens},
		{&updated.OutputTokenDetails.TextTokens, part.OutputTokenDetails.TextTokens},
		{&updated.OutputTokenDetails.AudioTokens, part.OutputTokenDetails.AudioTokens},
		{&updated.OutputTokenDetails.ImageTokens, part.OutputTokenDetails.ImageTokens},
		{&updated.OutputTokenDetails.ReasoningTokens, part.OutputTokenDetails.ReasoningTokens},
	} {
		if err := addRealtimeUsageCount(field.dst, field.count); err != nil {
			return err
		}
	}
	if err := addRealtimeCachedTokenDetails(&updated.InputTokenDetails, part.InputTokenDetails.CachedTokensDetails); err != nil {
		return err
	}
	if err := addRealtimeCacheWriteDetails(&updated.InputTokenDetails, part.InputTokenDetails.CacheWriteTokensDetails); err != nil {
		return err
	}
	normalizedUpdated, err := normalizeRealtimeUsage(updated)
	if err != nil {
		return err
	}
	*total = normalizedUpdated
	return nil
}

func normalizeRealtimeUsage(usage dto.RealtimeUsage) (dto.RealtimeUsage, error) {
	usage.InputTokenDetails = usage.InputTokenDetails.Clone()
	for _, count := range [...]int{
		usage.TotalTokens, usage.InputTokens, usage.OutputTokens,
		usage.InputTokenDetails.TextTokens, usage.InputTokenDetails.AudioTokens, usage.InputTokenDetails.ImageTokens,
		usage.InputTokenDetails.CachedTokens, usage.InputTokenDetails.CachedCreationTokens,
		usage.InputTokenDetails.CacheWriteTokens, usage.InputTokenDetails.CacheCreationInputTokens,
		usage.OutputTokenDetails.TextTokens, usage.OutputTokenDetails.AudioTokens,
		usage.OutputTokenDetails.ImageTokens, usage.OutputTokenDetails.ReasoningTokens,
	} {
		if count < 0 {
			return dto.RealtimeUsage{}, ErrInvalidRealtimeUsage
		}
	}
	if cached := usage.InputTokenDetails.CachedTokensDetails; cached != nil {
		cachedTotal := 0
		for _, field := range [...]struct {
			modality *int
			count    *int
		}{
			{&usage.InputTokenDetails.AudioTokens, cached.AudioTokens},
			{&usage.InputTokenDetails.ImageTokens, cached.ImageTokens},
			{nil, cached.TextTokens},
		} {
			if field.count == nil {
				continue
			}
			if err := addRealtimeUsageCount(&cachedTotal, *field.count); err != nil {
				return dto.RealtimeUsage{}, err
			}
			if field.modality != nil {
				*field.modality = max(*field.modality, *field.count)
			}
		}
		usage.InputTokenDetails.CachedTokens = max(usage.InputTokenDetails.CachedTokens, cachedTotal)
	}
	if writes := usage.InputTokenDetails.CacheWriteTokensDetails; writes != nil {
		writeTotal := 0
		if err := addRealtimeUsageCount(&writeTotal, writes.TTL30mTokens); err != nil {
			return dto.RealtimeUsage{}, err
		}
		if err := addRealtimeUsageCount(&writeTotal, writes.TTL12hTokens); err != nil {
			return dto.RealtimeUsage{}, err
		}
		usage.InputTokenDetails.CacheWriteTokens = max(usage.InputTokenDetails.CacheWriteTokens, writeTotal)
	}
	// Canonicalize the interchangeable cache-write totals before responses
	// are accumulated; otherwise mixed provider aliases across turns are maxed
	// instead of summed. The optional TTL split remains available for billing.
	cacheWrites := usage.InputTokenDetails.CacheCreationTokensTotal()
	if writes := usage.InputTokenDetails.CacheWriteTokensDetails; writes != nil {
		ttlTotal := writes.TTL30mTokens
		if err := addRealtimeUsageCount(&ttlTotal, writes.TTL12hTokens); err != nil {
			return dto.RealtimeUsage{}, err
		}
		cacheWrites = max(cacheWrites, ttlTotal)
	}
	usage.InputTokenDetails.CacheWriteTokens = cacheWrites
	usage.InputTokenDetails.CachedCreationTokens = 0
	usage.InputTokenDetails.CacheCreationInputTokens = 0
	inputModalities, outputModalities := 0, 0
	for _, count := range [...]int{usage.InputTokenDetails.TextTokens, usage.InputTokenDetails.AudioTokens, usage.InputTokenDetails.ImageTokens} {
		if err := addRealtimeUsageCount(&inputModalities, count); err != nil {
			return dto.RealtimeUsage{}, err
		}
	}
	for _, count := range [...]int{usage.OutputTokenDetails.TextTokens, usage.OutputTokenDetails.AudioTokens, usage.OutputTokenDetails.ImageTokens} {
		if err := addRealtimeUsageCount(&outputModalities, count); err != nil {
			return dto.RealtimeUsage{}, err
		}
	}
	usage.InputTokens = max(usage.InputTokens, inputModalities, usage.InputTokenDetails.CachedTokens, usage.InputTokenDetails.CacheWriteTokens)
	usage.OutputTokens = max(usage.OutputTokens, outputModalities, usage.OutputTokenDetails.ReasoningTokens)
	directionalTotal := usage.InputTokens
	if err := addRealtimeUsageCount(&directionalTotal, usage.OutputTokens); err != nil {
		return dto.RealtimeUsage{}, err
	}
	if usage.TotalTokens > directionalTotal {
		missingInput := usage.TotalTokens - directionalTotal
		if err := addRealtimeUsageCount(&usage.InputTokens, missingInput); err != nil {
			return dto.RealtimeUsage{}, err
		}
		directionalTotal = usage.TotalTokens
	}
	usage.TotalTokens = directionalTotal
	return usage, nil
}

func addRealtimeUsageCount(total *int, part int) error {
	if part < 0 || *total < 0 || part > math.MaxInt-*total {
		return ErrInvalidRealtimeUsage
	}
	*total += part
	return nil
}

func addRealtimeCachedTokenDetails(total *dto.InputTokenDetails, part *dto.CachedTokenDetails) error {
	if part == nil {
		return nil
	}
	if total.CachedTokensDetails == nil {
		total.CachedTokensDetails = &dto.CachedTokenDetails{}
	}
	for _, field := range [...]struct {
		dst   **int
		count *int
	}{
		{&total.CachedTokensDetails.TextTokens, part.TextTokens},
		{&total.CachedTokensDetails.ImageTokens, part.ImageTokens},
		{&total.CachedTokensDetails.AudioTokens, part.AudioTokens},
	} {
		if field.count == nil {
			continue
		}
		if *field.count < 0 {
			return ErrInvalidRealtimeUsage
		}
		if *field.dst == nil {
			value := *field.count
			*field.dst = &value
			continue
		}
		if err := addRealtimeUsageCount(*field.dst, *field.count); err != nil {
			return err
		}
	}
	return nil
}

func addRealtimeCacheWriteDetails(total *dto.InputTokenDetails, part *dto.CacheWriteTokenDetails) error {
	if part == nil {
		return nil
	}
	if total.CacheWriteTokensDetails == nil {
		total.CacheWriteTokensDetails = &dto.CacheWriteTokenDetails{}
	}
	if err := addRealtimeUsageCount(&total.CacheWriteTokensDetails.TTL30mTokens, part.TTL30mTokens); err != nil {
		return err
	}
	return addRealtimeUsageCount(&total.CacheWriteTokensDetails.TTL12hTokens, part.TTL12hTokens)
}

func realtimeQuota(info *relaycommon.RelayInfo, modelName string, usage *dto.RealtimeUsage) (int, *billingexpr.TieredResult) {
	if info == nil || usage == nil || usage.TotalTokens == 0 {
		return 0, nil
	}
	var usedVars map[string]bool
	if snap := info.TieredBillingSnapshot; snap != nil {
		usedVars = billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
	}
	params := BuildTieredTokenParams(&dto.Usage{
		PromptTokens: usage.InputTokens, CompletionTokens: usage.OutputTokens,
		PromptTokensDetails: usage.InputTokenDetails, CompletionTokenDetails: usage.OutputTokenDetails,
	}, false, usedVars)
	if ok, quota, result := TryTieredSettle(info, params); ok {
		if info.QuotaClamp != nil {
			if info.QuotaClamp.Kind == common.QuotaClampOverflow {
				return common.MaxQuota, result
			}
			return min(common.MaxQuota, max(0, info.FinalPreConsumedQuota)), nil
		}
		if quota < 0 {
			_, clamp := common.QuotaFromFloatChecked(math.NaN())
			noteQuotaClamp(info, clamp)
			return min(common.MaxQuota, max(0, info.FinalPreConsumedQuota)), nil
		}
		return quota, result
	}
	if info.QuotaClamp != nil {
		return min(common.MaxQuota, max(0, info.FinalPreConsumedQuota)), nil
	}
	price := info.PriceData
	for _, ratio := range [...]float64{price.ModelPrice, price.ModelRatio, price.GroupRatioInfo.GroupRatio,
		price.CompletionRatio, price.AudioRatio, price.AudioCompletionRatio, price.ImageRatio} {
		if ratio < 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
			_, clamp := common.QuotaFromFloatChecked(math.NaN())
			noteQuotaClamp(info, clamp)
			return min(common.MaxQuota, max(0, info.FinalPreConsumedQuota)), nil
		}
	}
	quota, clamp := calculateAudioQuota(QuotaInfo{
		// Realtime's aggregate totals include every modality. The audio
		// breakdown selects the audio price; the remainder retains the base
		// input/output price even when text details are missing or partial.
		InputDetails: TokenDetails{
			TextTokens:  usage.InputTokens - usage.InputTokenDetails.AudioTokens - usage.InputTokenDetails.ImageTokens,
			AudioTokens: usage.InputTokenDetails.AudioTokens,
			ImageTokens: usage.InputTokenDetails.ImageTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  usage.OutputTokens - usage.OutputTokenDetails.AudioTokens - usage.OutputTokenDetails.ImageTokens,
			AudioTokens: usage.OutputTokenDetails.AudioTokens,
			ImageTokens: usage.OutputTokenDetails.ImageTokens,
		},
		ModelName: modelName, UsePrice: price.UsePrice, ModelPrice: price.ModelPrice,
		ModelRatio: price.ModelRatio, GroupRatio: price.GroupRatioInfo.GroupRatio,
		CompletionRatio: price.CompletionRatio, AudioRatio: price.AudioRatio,
		AudioCompletionRatio: price.AudioCompletionRatio, ImageRatio: price.ImageRatio, UseFrozenRatios: true,
	})
	noteQuotaClamp(info, clamp)
	if clamp != nil && clamp.Kind != common.QuotaClampOverflow {
		return min(common.MaxQuota, max(0, info.FinalPreConsumedQuota)), nil
	}
	return quota, nil
}

func PostWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelName string,
	usage *dto.RealtimeUsage, extraContent []*common.Message) {
	if relayInfo == nil {
		return
	}
	if usage == nil {
		usage = &dto.RealtimeUsage{}
	}
	var normalized dto.RealtimeUsage
	usageErr := addRealtimeUsage(&normalized, usage)
	usage = &normalized
	billingModelName := relayInfo.GetBillingModelName()
	modelName = billingModelName
	quota, tieredResult := realtimeQuota(relayInfo, billingModelName, usage)
	if usageErr != nil {
		// Do not turn invalid upstream quantities into a credit or refund an
		// existing hold. No unvalidated counts reach statistics or the log.
		logger.LogError(ctx, common.LogText("invalid realtime usage at settlement"))
		var clamp *common.QuotaClamp
		quota, clamp = common.QuotaFromFloatChecked(float64(max(0, relayInfo.FinalPreConsumedQuota)))
		noteQuotaClamp(relayInfo, clamp)
	}

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	tokenName := ctx.GetString("token_name")
	completionRatio := relayInfo.PriceData.CompletionRatio
	audioRatio := relayInfo.PriceData.AudioRatio
	audioCompletionRatio := relayInfo.PriceData.AudioCompletionRatio

	modelRatio := relayInfo.PriceData.ModelRatio
	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelPrice := relayInfo.PriceData.ModelPrice
	usePrice := relayInfo.PriceData.UsePrice
	for _, ratio := range [...]*float64{&completionRatio, &audioRatio, &audioCompletionRatio, &modelRatio, &groupRatio, &modelPrice} {
		if math.IsNaN(*ratio) || math.IsInf(*ratio, 0) {
			*ratio = 0
		}
	}

	totalTokens := usage.TotalTokens
	var logContent []*common.Message
	if !usePrice {
		logContent = append(logContent, common.NewMessage("Model ratio {{model_ratio}}, completion ratio {{completion_ratio}}, audio ratio {{audio_ratio}}, audio completion ratio {{audio_completion_ratio}}, group ratio {{group_ratio}}", map[string]any{
			"model_ratio":            fmt.Sprintf("%.2f", modelRatio),
			"completion_ratio":       fmt.Sprintf("%.2f", completionRatio),
			"audio_ratio":            fmt.Sprintf("%.2f", audioRatio),
			"audio_completion_ratio": fmt.Sprintf("%.2f", audioCompletionRatio),
			"group_ratio":            fmt.Sprintf("%.2f", groupRatio),
		}))
	} else {
		logContent = append(logContent, common.NewMessage("Model price {{model_price}}, group ratio {{group_ratio}}", map[string]any{
			"model_price": fmt.Sprintf("%.2f", modelPrice),
			"group_ratio": fmt.Sprintf("%.2f", groupRatio),
		}))
	}

	// record all the consume log even if quota is 0
	if totalTokens == 0 && usageErr == nil {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		quota = 0
		logContent = append(logContent, common.NewMessage("Possibly an upstream timeout"))
		logger.LogError(ctx, common.LogText("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d",
			relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, modelName, relayInfo.FinalPreConsumedQuota))
	}
	// This occurrence belongs to this turn; request IDs can span many turns.
	// Audio/realtime logs report inclusive input and no separate cache totals.
	usageReport := PrepareRelayUsageReport(ctx, relayInfo, model.UsageEventSourceRelay,
		modelName, tokenName, usage.InputTokens, usage.OutputTokens, 0, 0, "openai", -1, quota)
	ConfirmRelayUsageReport(ctx, usageReport, model.UsageEventSourceReady, "relay_realtime_report")
	if totalTokens != 0 || quota > 0 {
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, quota)
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, quota)
	}

	if err := SettleBilling(ctx, relayInfo, quota); err != nil {
		logger.LogError(ctx, common.LogText("error settling billing: %s", err.Error()))
	}

	logModel := modelName
	logContent = append(logContent, extraContent...)
	other := GenerateWssOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio, audioRatio, audioCompletionRatio, modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	if tieredResult != nil {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)
	}
	attachQuotaSaturation(ctx, relayInfo, other)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		UsageReport:      usageReport,
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     usage.InputTokens,
		CompletionTokens: usage.OutputTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	})
}

func CalcOpenRouterCacheCreateTokens(usage dto.Usage, priceData types.PriceData) int {
	if priceData.CacheCreationRatio == 1 {
		return 0
	}
	quotaPrice := priceData.ModelRatio / common.QuotaPerUnit
	promptCacheCreatePrice := quotaPrice * priceData.CacheCreationRatio
	promptCacheReadPrice := quotaPrice * priceData.CacheRatio
	completionPrice := quotaPrice * priceData.CompletionRatio

	cost, _ := usage.Cost.(float64)
	totalPromptTokens := float64(usage.PromptTokens)
	completionTokens := float64(usage.CompletionTokens)
	promptCacheReadTokens := float64(usage.PromptTokensDetails.CachedTokens)

	value := (cost -
		totalPromptTokens*quotaPrice +
		promptCacheReadTokens*(quotaPrice-promptCacheReadPrice) -
		completionTokens*completionPrice) /
		(promptCacheCreatePrice - quotaPrice)
	quota, clamp := common.QuotaRoundChecked(value)
	if clamp != nil {
		return -1
	}
	return quota
}

func PostAudioConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, extraContent []*common.Message) {
	if usage == nil {
		usage = &dto.Usage{PromptTokens: relayInfo.GetEstimatePromptTokens(), TotalTokens: relayInfo.GetEstimatePromptTokens()}
	}

	var tieredUsedVars map[string]bool
	if snap := relayInfo.TieredBillingSnapshot; snap != nil {
		tieredUsedVars = billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
	}
	var tieredResult *billingexpr.TieredResult
	tieredOk, tieredQuota, tieredRes := TryTieredSettle(relayInfo, BuildTieredTokenParams(usage, false, tieredUsedVars))
	if tieredOk {
		tieredResult = tieredRes
	}
	fixedPriceBilling := tieredOk && isFixedPriceSettlement(relayInfo, tieredRes)

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	textInputTokens := usage.PromptTokensDetails.TextTokens
	textOutTokens := usage.CompletionTokenDetails.TextTokens

	audioInputTokens := usage.PromptTokensDetails.AudioTokens
	audioOutTokens := usage.CompletionTokenDetails.AudioTokens

	tokenName := ctx.GetString("token_name")
	billingModelName := relayInfo.GetBillingModelName()
	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(billingModelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(billingModelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(billingModelName))

	modelRatio := relayInfo.PriceData.ModelRatio
	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelPrice := relayInfo.PriceData.ModelPrice
	usePrice := relayInfo.PriceData.UsePrice

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  billingModelName,
		UsePrice:   usePrice,
		ModelRatio: modelRatio,
		GroupRatio: groupRatio,
	}

	quota, clamp := calculateAudioQuota(quotaInfo)
	noteQuotaClamp(relayInfo, clamp)
	if tieredOk {
		quota = tieredQuota
	}

	totalTokens := usage.TotalTokens
	var logContent []*common.Message
	if !usePrice {
		logContent = append(logContent, common.NewMessage("Model ratio {{model_ratio}}, completion ratio {{completion_ratio}}, audio ratio {{audio_ratio}}, audio completion ratio {{audio_completion_ratio}}, group ratio {{group_ratio}}", map[string]any{
			"model_ratio":            fmt.Sprintf("%.2f", modelRatio),
			"completion_ratio":       fmt.Sprintf("%.2f", completionRatio.InexactFloat64()),
			"audio_ratio":            fmt.Sprintf("%.2f", audioRatio.InexactFloat64()),
			"audio_completion_ratio": fmt.Sprintf("%.2f", audioCompletionRatio.InexactFloat64()),
			"group_ratio":            fmt.Sprintf("%.2f", groupRatio),
		}))
	} else {
		logContent = append(logContent, common.NewMessage("Model price {{model_price}}, group ratio {{group_ratio}}", map[string]any{
			"model_price": fmt.Sprintf("%.2f", modelPrice),
			"group_ratio": fmt.Sprintf("%.2f", groupRatio),
		}))
	}

	// record all the consume log even if quota is 0
	if totalTokens == 0 && !fixedPriceBilling {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		quota = 0
		logContent = append(logContent, common.NewMessage("Possibly an upstream timeout"))
		logger.LogError(ctx, common.LogText("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d",
			relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, billingModelName, relayInfo.FinalPreConsumedQuota))
	}
	usageReport := PrepareRelayUsageReport(ctx, relayInfo, model.UsageEventSourceRelay,
		billingModelName, tokenName, usage.PromptTokens, usage.CompletionTokens, 0, 0, "openai", -1, quota)
	ConfirmRelayUsageReport(ctx, usageReport, model.UsageEventSourceReady, "relay_audio_report")
	if totalTokens != 0 || fixedPriceBilling {
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, quota)
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, quota)
	}

	if err := SettleBilling(ctx, relayInfo, quota); err != nil {
		logger.LogError(ctx, common.LogText("error settling billing: %s", err.Error()))
	}

	logModel := billingModelName
	logContent = append(logContent, extraContent...)
	other := GenerateAudioOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	if tieredResult != nil {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)
	}
	attachQuotaSaturation(ctx, relayInfo, other)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		UsageReport:      usageReport,
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	})
	relayInfo.PerformanceOutputTokens = int64(usage.CompletionTokens)
}

func PreConsumeTokenQuota(relayInfo *relaycommon.RelayInfo, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if relayInfo.IsPlayground {
		return nil
	}
	// 原子预扣：检查与扣减在同一操作中完成，并发请求不可能同时通过检查后超扣。
	reserved, err := model.TryReserveTokenQuota(relayInfo.TokenId, relayInfo.TokenKey, quota, relayInfo.TokenUnlimited)
	if err != nil {
		return err
	}
	if !reserved {
		remainQuota := 0
		if token, tokenErr := model.GetTokenByKey(relayInfo.TokenKey, false); tokenErr == nil && token != nil {
			remainQuota = token.RemainQuota
		}
		return fmt.Errorf("token quota is not enough, token remain quota: %s, need quota: %s", logger.FormatQuota(remainQuota), logger.FormatQuota(quota))
	}
	return nil
}

type postConsumeQuotaResult struct {
	FundingApplied bool
	TokenApplied   bool
}

func PostConsumeQuota(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool) error {
	_, err := postConsumeQuotaWithResult(relayInfo, quota, preConsumedQuota, sendEmail)
	return err
}

func postConsumeQuotaWithResult(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool) (result postConsumeQuotaResult, err error) {

	// 1) Consume from wallet quota OR subscription item
	if relayInfo != nil && relayInfo.BillingSource == BillingSourceSubscription {
		if relayInfo.SubscriptionId == 0 {
			return result, errors.New("subscription id is missing")
		}
		delta := int64(quota)
		if delta != 0 {
			if err := model.PostConsumeUserSubscriptionDelta(relayInfo.SubscriptionId, delta); err != nil {
				return result, err
			}
			relayInfo.SubscriptionPostDelta += delta
		}
	} else {
		// Wallet
		if quota > 0 {
			err = model.DecreaseUserQuota(relayInfo.UserId, quota, false)
		} else {
			err = model.IncreaseUserQuota(relayInfo.UserId, -quota, false)
		}
		if err != nil {
			return result, err
		}
	}
	result.FundingApplied = true

	if !relayInfo.IsPlayground {
		if quota > 0 {
			err = model.DecreaseTokenQuota(relayInfo.TokenId, relayInfo.TokenKey, quota)
		} else {
			err = model.IncreaseTokenQuota(relayInfo.TokenId, relayInfo.TokenKey, -quota)
		}
		if err != nil {
			return result, err
		}
		result.TokenApplied = true
	}

	if sendEmail {
		if (quota + preConsumedQuota) != 0 {
			checkAndSendQuotaNotify(relayInfo, quota, preConsumedQuota)
		}
	}

	return result, nil
}

func checkAndSendQuotaNotify(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int) {
	gopool.Go(func() {
		userSetting := relayInfo.UserSetting
		// UserQuota is the balance before this request; quota plus
		// preConsumedQuota is what the request finally cost.
		balanceAfter := relayInfo.UserQuota - (quota + preConsumedQuota)
		if !quotaReminderDue(userSetting, int64(relayInfo.UserQuota), int64(balanceAfter)) {
			return
		}
		lang := userSetting.Language
		prompt := i18n.Translate(lang, i18n.MsgNotifyQuotaLowTitle)
		content, values := quotaNotifyContent(lang, userSetting.NotifyType, prompt, logger.FormatQuota(balanceAfter))
		err := NotifyUser(relayInfo.UserId, relayInfo.UserEmail, relayInfo.UserSetting, dto.NewNotify(dto.NotifyTypeQuotaExceed, prompt, content, values))
		if err != nil {
			common.SysError(common.LogText("failed to send quota notify to user %d: %s", relayInfo.UserId, err.Error()))
		}
	})
}

func checkAndSendSubscriptionQuotaNotify(relayInfo *relaycommon.RelayInfo) {
	gopool.Go(func() {
		if relayInfo == nil {
			return
		}
		if relayInfo.SubscriptionId == 0 || relayInfo.SubscriptionAmountTotal <= 0 {
			return
		}

		userSetting := relayInfo.UserSetting
		usedBefore := relayInfo.SubscriptionAmountUsedAfterPreConsume - relayInfo.SubscriptionPreConsumed
		usedAfter := relayInfo.SubscriptionAmountUsedAfterPreConsume + relayInfo.SubscriptionPostDelta
		remaining := relayInfo.SubscriptionAmountTotal - usedAfter
		if !quotaReminderDue(userSetting, relayInfo.SubscriptionAmountTotal-usedBefore, remaining) {
			return
		}

		lang := userSetting.Language
		prompt := i18n.Translate(lang, i18n.MsgNotifySubscriptionQuotaLowTitle)
		content, values := quotaNotifyContent(lang, userSetting.NotifyType, prompt, logger.FormatQuota(int(remaining)))
		if err := NotifyUser(relayInfo.UserId, relayInfo.UserEmail, relayInfo.UserSetting, dto.NewNotify(dto.NotifyTypeQuotaExceed, prompt, content, values)); err != nil {
			common.SysError(common.LogText("failed to send subscription quota notify to user %d: %s", relayInfo.UserId, err.Error()))
		}
	})
}

// quotaReminderDue reports whether a charge that moved a balance (wallet or
// subscription) from before to after earns a low-balance reminder. The site
// and the user must both have reminders on, and the charge must cross the
// user's threshold, or the site default when the user set none. A balance
// already below the threshold earns nothing more until a top-up lifts it back
// above, so a user gets one reminder per drop.
func quotaReminderDue(userSetting dto.UserSetting, before int64, after int64) bool {
	if !common.QuotaRemindEnabled {
		return false
	}
	if userSetting.QuotaWarningEnabled != nil && !*userSetting.QuotaWarningEnabled {
		return false
	}
	threshold := float64(common.QuotaRemindThreshold)
	if userSetting.QuotaWarningThreshold != 0 {
		threshold = userSetting.QuotaWarningThreshold
	}
	return float64(before) >= threshold && float64(after) < threshold
}

// quotaNotifyContent renders a low-quota notice in the user's saved language.
// Bark and Gotify get plain text; email and webhook get HTML with the top-up
// link. values stay in the notify payload for webhook receivers.
func quotaNotifyContent(lang string, notifyType string, prompt string, remaining string) (string, []any) {
	switch notifyType {
	case dto.NotifyTypeBark:
		// Bark推送使用简短文本，不支持HTML
		return i18n.Translate(lang, i18n.MsgNotifyQuotaLowBark, map[string]any{"Prompt": prompt, "Quota": remaining}), []any{prompt, remaining}
	case dto.NotifyTypeGotify:
		return i18n.Translate(lang, i18n.MsgNotifyQuotaLowGotify, map[string]any{"Prompt": prompt, "Quota": remaining}), []any{prompt, remaining}
	default:
		topUpLink := PaymentReturnURL("/wallet")
		return i18n.Translate(lang, i18n.MsgNotifyQuotaLowEmail, map[string]any{"Prompt": prompt, "Quota": remaining, "Link": topUpLink}), []any{prompt, remaining, topUpLink, topUpLink}
	}
}
