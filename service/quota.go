package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	// APIDUO:discount:BEGIN
	"github.com/QuantumNous/new-api/pkg/apiduo/discount"
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	// APIDUO:discount:END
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
}

type QuotaInfo struct {
	InputDetails  TokenDetails
	OutputDetails TokenDetails
	ModelName     string
	UsePrice      bool
	ModelPrice    float64
	ModelRatio    float64
	GroupRatio    float64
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

	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(info.ModelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(info.ModelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(info.ModelName))

	groupRatio := decimal.NewFromFloat(info.GroupRatio)
	modelRatio := decimal.NewFromFloat(info.ModelRatio)
	ratio := groupRatio.Mul(modelRatio)

	inputTextTokens := decimal.NewFromInt(int64(info.InputDetails.TextTokens))
	outputTextTokens := decimal.NewFromInt(int64(info.OutputDetails.TextTokens))
	inputAudioTokens := decimal.NewFromInt(int64(info.InputDetails.AudioTokens))
	outputAudioTokens := decimal.NewFromInt(int64(info.OutputDetails.AudioTokens))

	quota := decimal.Zero
	quota = quota.Add(inputTextTokens)
	quota = quota.Add(outputTextTokens.Mul(completionRatio))
	quota = quota.Add(inputAudioTokens.Mul(audioRatio))
	quota = quota.Add(outputAudioTokens.Mul(audioRatio).Mul(audioCompletionRatio))

	quota = quota.Mul(ratio)

	// If ratio is not zero and quota is less than or equal to zero, set quota to 1
	if !ratio.IsZero() && quota.LessThanOrEqual(decimal.Zero) {
		quota = decimal.NewFromInt(1)
	}

	return common.QuotaFromDecimalChecked(quota)
}

// PreWssConsumeQuota charges the usage of one Realtime response and returns
// the quota it charged.
func PreWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage) (int, error) {
	if relayInfo.UsePrice {
		return 0, nil
	}
	userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
	if err != nil {
		return 0, err
	}

	token, err := model.GetTokenByKey(strings.TrimPrefix(relayInfo.TokenKey, "sk-"), false)
	if err != nil {
		return 0, err
	}

	modelName := relayInfo.OriginModelName
	textInputTokens := usage.InputTokenDetails.TextTokens
	textOutTokens := usage.OutputTokenDetails.TextTokens
	audioInputTokens := usage.InputTokenDetails.AudioTokens
	audioOutTokens := usage.OutputTokenDetails.AudioTokens
	groupRatio := ratio_setting.GetGroupRatio(relayInfo.UsingGroup)
	modelRatio, _, _ := ratio_setting.GetModelRatio(modelName)

	autoGroup, exists := common.GetContextKey(ctx, constant.ContextKeyAutoGroup)
	if exists {
		groupRatio = ratio_setting.GetGroupRatio(autoGroup.(string))
		logger.LogDebug(ctx, "final group ratio: %f", groupRatio)
		relayInfo.UsingGroup = autoGroup.(string)
	}

	actualGroupRatio := groupRatio
	userGroupRatio, ok := ratio_setting.GetGroupGroupRatio(relayInfo.UserGroup, relayInfo.UsingGroup)
	if ok {
		actualGroupRatio = userGroupRatio
	}
	// APIDUO:discount:BEGIN
	if _, codingPlan := ctx.Get(model.CodingPlanTokenContextKey); !codingPlan {
		view, _ := relayInfo.ApiduoPromoView.(*model.PromoView)
		if view == nil {
			view = model.NewPromoView(relaycommon.PromoAdmissionTime(ctx))
			relayInfo.ApiduoPromoView = view
		}
		billingModel := relayInfo.GetBillingModelName()
		personalRate, hasPersonal := discount.Resolve(discount.Parse(relayInfo.UserSetting.ApiduoDiscounts), relayInfo.UsingGroup, billingModel, view.Now().Unix())
		promo := view.Resolve(billingModel, []string{relayInfo.UsingGroup})
		actualGroupRatio = lifecycle.FinalGroupRatio(actualGroupRatio, promo, personalRate, hasPersonal)
	}
	// APIDUO:discount:END

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  modelName,
		UsePrice:   relayInfo.UsePrice,
		ModelRatio: modelRatio,
		GroupRatio: actualGroupRatio,
	}

	quota, clamp := calculateAudioQuota(quotaInfo)
	noteQuotaClamp(relayInfo, clamp)

	// APIDUO:zero-quota:BEGIN
	if quota == 0 {
		return 0, nil
	}
	// APIDUO:zero-quota:END
	if userQuota < quota {
		return 0, fmt.Errorf("user quota is not enough, user quota: %s, need quota: %s", logger.FormatQuota(userQuota), logger.FormatQuota(quota))
	}

	if !token.UnlimitedQuota && token.RemainQuota < quota {
		return 0, fmt.Errorf("token quota is not enough, token remain quota: %s, need quota: %s", logger.FormatQuota(token.RemainQuota), logger.FormatQuota(quota))
	}

	// APIDUO:ws-lifecycle:BEGIN
	if session := socketBilling(ctx); session != nil {
		if quota > common.MaxWalletQuota-session.Charged(ctx.GetString(common.RequestIdKey)) {
			return 0, errors.New("realtime quota overflow")
		}
		session.Charge(ctx.GetString(common.RequestIdKey), relayInfo.UserId, relayInfo.ChannelId, 0)
		session.Attempt(ctx.GetString(common.RequestIdKey), "realtime", quota)
		session.Reserved(ctx.GetString(common.RequestIdKey), relayInfo.UserId, relayInfo.TokenId, relayInfo.SubscriptionId, relayInfo.FinalPreConsumedQuota, relayInfo.BillingSource)
	}
	if relayInfo.BillingSource == BillingSourceSubscription && relayInfo.SubscriptionId == 0 {
		return 0, errors.New("subscription id is missing")
	}
	// APIDUO:ws-lifecycle:END
	// APIDUO:ws-settlement:BEGIN
	applied, err := postConsumeQuotaWithResult(relayInfo, quota, 0, false)
	if ws := socketBilling(ctx); ws != nil && err != nil && common.BatchUpdateEnabled {
		out, confirmErr := confirmCharge(relayInfo, applied.FundingApplied, applied.TokenApplied, err)
		ws.RecordOutcome(ctx.GetString(common.RequestIdKey), out, confirmErr)
		applied.FundingApplied = out.Funding == "confirmed"
		err = confirmErr
	}
	// APIDUO:ws-settlement:END
	if err != nil {
		// APIDUO:ws-lifecycle:BEGIN
		if session := socketBilling(ctx); session != nil {
			id := ctx.GetString(common.RequestIdKey)
			if applied.FundingApplied {
				session.Charge(id, relayInfo.UserId, relayInfo.ChannelId, quota)
			}
			session.Result(id, applied.FundingApplied, err)
		}
		// APIDUO:ws-lifecycle:END
		return 0, err
	}
	// APIDUO:ws-lifecycle:BEGIN
	if session := socketBilling(ctx); session != nil {
		session.Charge(ctx.GetString(common.RequestIdKey), relayInfo.UserId, relayInfo.ChannelId, quota)
	}
	// APIDUO:ws-lifecycle:END
	logger.LogInfo(ctx, common.LogText("realtime streaming consume quota success, quota: %d", quota))
	return quota, nil
}

func PostWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelName string,
	usage *dto.RealtimeUsage, extraContent []*common.Message) {

	var tieredResult *billingexpr.TieredResult
	tieredOk, tieredQuota, tieredRes := TryTieredSettle(relayInfo, billingexpr.TokenParams{
		P:   float64(usage.InputTokens),
		C:   float64(usage.OutputTokens),
		Len: float64(usage.InputTokens),
	})
	if tieredOk {
		tieredResult = tieredRes
	}

	// APIDUO:latency-ms:BEGIN
	// 用毫秒计算，秒字段保留给既有消费方。
	// 原来用 Unix() 相减，1.9s 与 1.02s 都会记成 1 秒，
	// P95 落在 1s 时完全看不出差别。
	useTimeMs := int(time.Since(relayInfo.StartTime).Milliseconds())
	useTimeSeconds := useTimeMs / 1000
	// APIDUO:latency-ms:END
	textInputTokens := usage.InputTokenDetails.TextTokens
	textOutTokens := usage.OutputTokenDetails.TextTokens

	audioInputTokens := usage.InputTokenDetails.AudioTokens
	audioOutTokens := usage.OutputTokenDetails.AudioTokens

	tokenName := ctx.GetString("token_name")
	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(modelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(relayInfo.OriginModelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(modelName))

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
		ModelName:  modelName,
		UsePrice:   usePrice,
		ModelRatio: modelRatio,
		/* APIDUO:model-lifecycle:BEGIN */
		GroupRatio: relayInfo.PriceData.GroupRatioInfo.ModelMultiplier(),
		/* APIDUO:model-lifecycle:END */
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
	// APIDUO:settlement-accounting:BEGIN
	billable := totalTokens > 0
	if !billable {
		quota = 0
	}

	// APIDUO:ws-lifecycle:BEGIN
	// response.done 已实际扣款，最终只结算剩余差额；统计和消费日志仍使用会话总额。
	remaining := quota
	if session := socketBilling(ctx); session != nil {
		id := ctx.GetString(common.RequestIdKey)
		session.Observe(id, quota, relayInfo.FinalPreConsumedQuota, usage.InputTokens, usage.OutputTokens)
		if session.IsUncertain(id) {
			return
		}
		remaining -= session.Charged(ctx.GetString(common.RequestIdKey))
	}
	settled, settleErr := settleBillingWithCommit(ctx, relayInfo, remaining)
	// APIDUO:ws-lifecycle:END
	if settleErr != nil {
		logger.LogError(ctx, common.LogText("error settling billing: %s", settleErr.Error()))
	}
	if !settled {
		// 结算未提交、请求会走退款：不写用量统计和消费日志，避免残留。
		return
	}
	if !billable {
		if session := socketBilling(ctx); session != nil {
			session.LogResult(ctx.GetString(common.RequestIdKey), "no_usage")
		}
		return
	}
	model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, quota)
	model.UpdateChannelUsedQuota(relayInfo.ChannelId, quota)
	// APIDUO:settlement-accounting:END

	logModel := modelName
	logContent = append(logContent, extraContent...)
	other := GenerateWssOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	if tieredResult != nil {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)
	}
	attachQuotaSaturation(ctx, relayInfo, other)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     usage.InputTokens,
		CompletionTokens: usage.OutputTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		// APIDUO:latency-ms:BEGIN
		UseTimeMs: useTimeMs,
		// APIDUO:latency-ms:END
		// APIDUO:quota-log-format:BEGIN
		IsStream: relayInfo.IsStream,
		Group:    relayInfo.UsingGroup,
		Other:    other,
		// APIDUO:quota-log-format:END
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

// APIDUO:settlement-proof:BEGIN
func PostAudioConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, extraContent []*common.Message) error {
	// APIDUO:settlement-proof:END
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

	// APIDUO:latency-ms:BEGIN
	// 用毫秒计算，秒字段保留给既有消费方。
	// 原来用 Unix() 相减，1.9s 与 1.02s 都会记成 1 秒，
	// P95 落在 1s 时完全看不出差别。
	useTimeMs := int(time.Since(relayInfo.StartTime).Milliseconds())
	useTimeSeconds := useTimeMs / 1000
	// APIDUO:latency-ms:END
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
		/* APIDUO:model-lifecycle:BEGIN */
		GroupRatio: relayInfo.PriceData.GroupRatioInfo.ModelMultiplier(),
		/* APIDUO:model-lifecycle:END */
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
	// APIDUO:settlement-accounting:BEGIN
	billable := true
	if totalTokens == 0 && !fixedPriceBilling {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		billable = false
		quota = 0
		logContent = append(logContent, common.NewMessage("Possibly an upstream timeout"))
		logger.LogError(ctx, common.LogText("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d",
			relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, billingModelName, relayInfo.FinalPreConsumedQuota))
	}

	settled, settleErr := settleBillingWithCommit(ctx, relayInfo, quota)
	if settleErr != nil {
		logger.LogError(ctx, common.LogText("error settling billing: %s", settleErr.Error()))
	}
	if !settled {
		// 结算未提交、请求会走退款：不写用量统计和消费日志，避免残留。
		// APIDUO:settlement-proof:BEGIN
		return settleErr
		// APIDUO:settlement-proof:END
	}
	if billable {
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, quota)
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, quota)
	}
	// APIDUO:settlement-accounting:END

	logModel := billingModelName
	logContent = append(logContent, extraContent...)
	other := GenerateAudioOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	if tieredResult != nil {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)
	}
	attachQuotaSaturation(ctx, relayInfo, other)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		// APIDUO:latency-ms:BEGIN
		UseTimeMs: useTimeMs,
		// APIDUO:latency-ms:END
		// APIDUO:quota-log-format:BEGIN
		IsStream: relayInfo.IsStream,
		Group:    relayInfo.UsingGroup,
		Other:    other,
		// APIDUO:quota-log-format:END
	})
	relayInfo.PerformanceOutputTokens = int64(usage.CompletionTokens)
	// APIDUO:settlement-proof:BEGIN
	return settleErr
	// APIDUO:settlement-proof:END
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
	// APIDUO:zero-quota:BEGIN
	if quota == 0 {
		return postConsumeQuotaResult{FundingApplied: true, TokenApplied: true}, nil
	}
	// APIDUO:zero-quota:END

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
		// APIDUO:billing-close:BEGIN
		err = model.SettleWalletDelta(relayInfo.UserId, -quota)
		// APIDUO:billing-close:END
		if err != nil {
			return result, err
		}
	}
	result.FundingApplied = true

	if !relayInfo.IsPlayground {
		// APIDUO:billing-close:BEGIN
		err = model.SettleTokenDelta(relayInfo.UserId, relayInfo.TokenId, relayInfo.TokenKey, -quota)
		// APIDUO:billing-close:END
		if err != nil {
			return result, err
		}
		result.TokenApplied = true
	}

	if sendEmail {
		if (quota + preConsumedQuota) != 0 {
			checkAndSendQuotaNotify(relayInfo)
		}
	}

	return result, nil
}

func checkAndSendQuotaNotify(relayInfo *relaycommon.RelayInfo) {
	// APIDUO:quota-notify-gate:BEGIN
	if relayInfo == nil {
		return
	}
	userSetting := relayInfo.UserSetting
	threshold, on := quotaReminderThreshold(userSetting)
	if !on {
		return
	}
	// Snapshot the recipient before submitting: once the request settles,
	// relayInfo belongs to the caller again, so the task must not read it.
	// 余额与阈值判定改在 goroutine 内读取结算后余额（上游 walletQuotaReminderDue），
	// 仍保留提交前快照收件人与配置、阈值未开启不提交任务的门控。
	userId, userEmail := relayInfo.UserId, relayInfo.UserEmail
	gopool.Go(quotaNotifyAsyncWrap(func() {
		balanceAfter, due := walletQuotaReminderDue(userId, threshold)
		if !due {
			return
		}
		lang := userSetting.Language
		prompt := i18n.Translate(lang, i18n.MsgNotifyQuotaLowTitle)
		content, values := quotaNotifyContent(lang, userSetting.NotifyType, prompt, logger.FormatQuota(balanceAfter))
		err := NotifyUser(userId, userEmail, userSetting, dto.NewNotify(dto.NotifyTypeQuotaExceed, prompt, content, values))
		if err != nil {
			if !errors.Is(err, errNotificationLimitExceeded) {
				if clearErr := model.ClearWalletQuotaReminder(userId); clearErr != nil {
					common.SysLog(common.LogText("failed to clear the quota reminder mark of user %d: %s", userId, clearErr.Error()))
				}
			}
			common.SysError(common.LogText("failed to send quota notify to user %d: %s", userId, err.Error()))
		}
	}))
	// APIDUO:quota-notify-gate:END
}

func checkAndSendSubscriptionQuotaNotify(relayInfo *relaycommon.RelayInfo) {
	// APIDUO:quota-notify-gate:BEGIN
	if relayInfo == nil {
		return
	}
	if relayInfo.SubscriptionId == 0 || relayInfo.SubscriptionAmountTotal <= 0 {
		return
	}

	userSetting := relayInfo.UserSetting
	// Snapshot the recipient before submitting; see checkAndSendQuotaNotify.
	userId, userEmail := relayInfo.UserId, relayInfo.UserEmail
	usedBefore := relayInfo.SubscriptionAmountUsedAfterPreConsume - relayInfo.SubscriptionPreConsumed
	usedAfter := relayInfo.SubscriptionAmountUsedAfterPreConsume + relayInfo.SubscriptionPostDelta
	// APIDUO:subscription-settle-snapshot:BEGIN
	// 并发结算下以事务后回读的已用额度为准；跌线前的余额按本次请求自身消耗还原。
	if relayInfo.SubscriptionSettledUsedKnown {
		usedAfter = relayInfo.SubscriptionSettledUsed
		consumed := relayInfo.SubscriptionPreConsumed + relayInfo.SubscriptionPostDelta
		if consumed < 0 {
			consumed = 0
		}
		usedBefore = usedAfter - consumed
	}
	// APIDUO:subscription-settle-snapshot:END
	remaining := relayInfo.SubscriptionAmountTotal - usedAfter
	// See checkAndSendQuotaNotify: the threshold is in-memory policy, so decide
	// before submitting the goroutine instead of one task per settled request.
	if !quotaReminderDue(userSetting, relayInfo.SubscriptionAmountTotal-usedBefore, remaining) {
		return
	}

	gopool.Go(quotaNotifyAsyncWrap(func() {
		lang := userSetting.Language
		prompt := i18n.Translate(lang, i18n.MsgNotifySubscriptionQuotaLowTitle)
		content, values := quotaNotifyContent(lang, userSetting.NotifyType, prompt, logger.FormatQuota(int(remaining)))
		if err := NotifyUser(userId, userEmail, userSetting, dto.NewNotify(dto.NotifyTypeQuotaExceed, prompt, content, values)); err != nil {
			common.SysError(common.LogText("failed to send subscription quota notify to user %d: %s", userId, err.Error()))
		}
	}))
	// APIDUO:quota-notify-gate:END
}

// walletQuotaReminderDue checks the settled wallet balance against threshold
// and claims the per-drop reminder latch on the first settlement below the
// line. Checking the settled balance instead of subtracting one request's cost
// from RelayInfo.UserQuota catches concurrent requests that cross the
// threshold together while still reminding once per drop.
func walletQuotaReminderDue(userId int, threshold float64) (int, bool) {
	balance, err := model.GetSettledUserQuota(userId)
	if err != nil {
		common.SysError(common.LogText("failed to read the balance for the quota reminder of user %d: %s", userId, err.Error()))
		return 0, false
	}
	due, err := model.ClaimWalletQuotaReminder(userId, float64(balance) < threshold)
	if err != nil {
		common.SysError(common.LogText("failed to record the quota reminder of user %d: %s", userId, err.Error()))
		return balance, false
	}
	return balance, due
}

// quotaReminderDue reports whether a charge that moved a subscription balance
// from before to after earns a low-balance reminder. The site and the user
// must both have reminders on, and the charge must cross the user's threshold,
// or the site default when the user set none. A balance already below the
// threshold earns nothing more until a top-up lifts it back above, so a user
// gets one reminder per drop.
func quotaReminderDue(userSetting dto.UserSetting, before int64, after int64) bool {
	threshold, on := quotaReminderThreshold(userSetting)
	return on && float64(before) >= threshold && float64(after) < threshold
}

// quotaReminderThreshold returns the active reminder threshold for a user and
// whether low-balance reminders are enabled by both the site and the user.
func quotaReminderThreshold(userSetting dto.UserSetting) (float64, bool) {
	if !common.QuotaRemindEnabled {
		return 0, false
	}
	if userSetting.QuotaWarningEnabled != nil && !*userSetting.QuotaWarningEnabled {
		return 0, false
	}
	threshold := float64(common.QuotaRemindThreshold)
	if userSetting.QuotaWarningThreshold != 0 {
		threshold = userSetting.QuotaWarningThreshold
	}
	return threshold, true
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
