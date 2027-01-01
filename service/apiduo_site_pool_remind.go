package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
)

// System task type registered via init() (OWN file; scheduled by system_tasks with per-type lease).
const SystemTaskTypeSitePoolRemind = "site_pool_remind"

const (
	defaultSitePoolRemindIntervalMinutes = 5
	sitePoolRemindBatchLimit             = 200
)

func init() {
	RegisterSystemTaskHandler(sitePoolRemindHandler{})
}

type sitePoolRemindHandler struct{}

func (sitePoolRemindHandler) Type() string { return SystemTaskTypeSitePoolRemind }

func (sitePoolRemindHandler) Enabled() bool {
	return common.GetEnvOrDefaultBool("SITE_POOL_REMIND_TASK_ENABLED", true) && common.QuotaRemindEnabled
}

func (sitePoolRemindHandler) Interval() time.Duration {
	m := common.GetEnvOrDefault("SITE_POOL_REMIND_TASK_INTERVAL_MINUTES", defaultSitePoolRemindIntervalMinutes)
	if m < 1 {
		m = defaultSitePoolRemindIntervalMinutes
	}
	return time.Duration(m) * time.Minute
}

func (sitePoolRemindHandler) NewPayload() any { return nil }

func (sitePoolRemindHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	res, err := RunSitePoolRemindOnce(ctx)
	status := model.SystemTaskStatusSucceeded
	errMsg := ""
	if err != nil {
		status = model.SystemTaskStatusFailed
		errMsg = err.Error()
	}
	if fErr := model.FinishSystemTask(task.TaskID, runnerID, status, res, errMsg); fErr != nil {
		common.SysLog(common.LogText("site pool remind task %s finish failed: %v", task.TaskID, fErr))
	}
}

// SitePoolRemindRunResult summarizes one reminder sweep.
type SitePoolRemindRunResult struct {
	Expiry7dSent   int `json:"expiry_7d_sent"`
	Expiry1dSent   int `json:"expiry_1d_sent"`
	LowQuotaSent   int `json:"low_quota_sent"`
	SkippedNoReach int `json:"skipped_no_reach"`
}

var sitePoolRemindNotifyFn = NotifyUser

// RunSitePoolRemindOnce sweeps all site pools (subscription, yearly, topup) for:
//  1. Expiry reminders at 7 days and 1 day before end_time (only pools with remaining balance > 0).
//  2. Low-balance reminders when remaining credits drop below 10% of pool total (rearmed on recharge/refund).
// Honors site-wide QuotaRemindEnabled and per-user QuotaWarningEnabled settings and each user's notify channel.
func RunSitePoolRemindOnce(ctx context.Context) (SitePoolRemindRunResult, error) {
	var res SitePoolRemindRunResult
	if !common.QuotaRemindEnabled {
		return res, nil
	}
	// 1-day expiry pass first (most urgent), then 7-day, then low balance.
	for _, days := range []int{1, 7} {
		items, err := model.ClaimDueSitePoolExpiryReminders(ctx, days, sitePoolRemindBatchLimit)
		if err != nil {
			return res, err
		}
		for _, item := range items {
			sent, attempted := sendPoolExpiryNotice(ctx, item, days)
			if sent {
				if days == 1 {
					res.Expiry1dSent++
				} else {
					res.Expiry7dSent++
				}
			}
			if !sent && !attempted {
				res.SkippedNoReach++
			}
		}
	}

	lows, err := model.SweepSitePoolLowBalanceLatches(ctx, model.SitePoolLowBalanceRatio(), sitePoolRemindBatchLimit)
	if err != nil {
		return res, err
	}
	for _, item := range lows {
		sent, attempted := sendPoolLowBalanceNotice(ctx, item)
		if sent {
			res.LowQuotaSent++
		}
		if !sent && !attempted {
			res.SkippedNoReach++
		}
	}
	return res, nil
}

func loadSitePoolNotifyTarget(ctx context.Context, userId int) (model.User, dto.UserSetting, bool) {
	var user model.User
	if err := model.DB.WithContext(ctx).Select("id", "email", "setting", "status").Where("id = ? AND status = ?", userId, common.UserStatusEnabled).First(&user).Error; err != nil {
		return user, dto.UserSetting{}, false
	}
	setting := user.GetSetting()
	if setting.QuotaWarningEnabled != nil && !*setting.QuotaWarningEnabled {
		return user, setting, false
	}
	return user, setting, true
}

func poolKindDisplayName(kind, lang string) string {
	switch lang {
	case "zh-CN", "zh-TW":
		trad := lang == "zh-TW"
		switch kind {
		case model.CreditPoolKindSubscription:
			if trad {
				return "月度訂閱池"
			}
			return "月度订阅池"
		case model.CreditPoolKindYearly:
			if trad {
				return "年度訂閱池"
			}
			return "年度订阅池"
		default:
			if trad {
				return "積分加量包池"
			}
			return "积分加量包池"
		}
	default:
		switch kind {
		case model.CreditPoolKindSubscription:
			return "Monthly subscription pool"
		case model.CreditPoolKindYearly:
			return "Annual subscription pool"
		default:
			return "Credit top-up pool"
		}
	}
}

func creditsText(quota, q int64) string {
	if q <= 0 {
		q = 50000
	}
	c := float64(quota) / float64(q)
	if c >= 100 {
		return fmt.Sprintf("%.0f", c)
	}
	s := fmt.Sprintf("%.2f", c)
	s = strings.TrimRight(strings.TrimSuffix(s, "0"), ".")
	return s
}

func normalizePoolLang(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch {
	case strings.HasPrefix(l, "zh-tw"), strings.HasPrefix(l, "zh-hk"), strings.HasPrefix(l, "zh-hant"):
		return "zh-TW"
	case strings.HasPrefix(l, "zh"):
		return "zh-CN"
	default:
		return "en"
	}
}

func poolConsoleLink(siteKey string) string {
	if doc := model.FindPublishedSiteByKey(siteKey); doc != nil {
		origin := strings.TrimRight(strings.TrimSpace(doc.PublicOrigin), "/")
		if origin != "" {
			return origin + "/coding-plan/console?tab=plans"
		}
	}
	base := strings.TrimRight(system_setting.ServerAddress, "/")
	return base + "/coding-plan/console?tab=plans"
}

func renderPoolExpiryText(item model.SitePoolExpiryCandidate, days int, lang string) (string, string) {
	lang = normalizePoolLang(lang)
	kindName := poolKindDisplayName(item.PoolKind, lang)
	credits := creditsText(item.RemQuota, item.Sub.QuotaPerCredit)
	date := time.Unix(item.Sub.EndTime, 0).Format("2006-01-02 15:04")
	link := poolConsoleLink(item.Sub.SiteKey)
	switch lang {
	case "zh-CN":
		title := fmt.Sprintf("您的%s将于 %d 天后到期", kindName, days)
		content := fmt.Sprintf("%s（到期时间：%s）即将到期，当前剩余 %s 积分。请及时续期或充值，避免未使用积分失效。\n前往处理：%s", kindName, date, credits, link)
		if days == 1 {
			title = fmt.Sprintf("【紧急】您的%s将于 24 小时内到期", kindName)
		}
		return title, content
	case "zh-TW":
		title := fmt.Sprintf("您的%s將於 %d 天後到期", kindName, days)
		content := fmt.Sprintf("%s（到期時間：%s）即將到期，目前剩餘 %s 積分。請及時續期或儲值，避免未使用積分失效。\n前往處理：%s", kindName, date, credits, link)
		if days == 1 {
			title = fmt.Sprintf("【緊急】您的%s將於 24 小時內到期", kindName)
		}
		return title, content
	default:
		title := fmt.Sprintf("Your %s expires in %d day(s)", kindName, days)
		content := fmt.Sprintf("Your %s (expires at %s) is expiring soon with %s credits remaining. Renew or top up before expiry to avoid losing unused credits.\nManage: %s", kindName, date, credits, link)
		if days == 1 {
			title = "Urgent: your " + kindName + " expires within 24 hours"
		}
		return title, content
	}
}

func renderPoolLowBalanceText(item model.PoolLowBalanceItem, lang string) (string, string) {
	lang = normalizePoolLang(lang)
	kindName := poolKindDisplayName(item.PoolKind, lang)
	credits := creditsText(item.RemQuota, item.Sub.QuotaPerCredit)
	link := poolConsoleLink(item.Sub.SiteKey)
	switch lang {
	case "zh-CN":
		return fmt.Sprintf("您的%s剩余积分不足", kindName),
			fmt.Sprintf("您的%s当前仅剩余 %s 积分（低于池总额 10%%）。加量包池可在积分站随时充值补充，续期订阅池也可合并结转。\n前往充值：%s", kindName, credits, link)
	case "zh-TW":
		return fmt.Sprintf("您的%s剩餘積分不足", kindName),
			fmt.Sprintf("您的%s目前僅剩餘 %s 積分（低於池總額 10%%）。加量包池可隨時儲值補充，續期訂閱池也可合併結轉。\n前往儲值：%s", kindName, credits, link)
	default:
		return fmt.Sprintf("Low credits in your %s", kindName),
			fmt.Sprintf("Your %s has only %s credits remaining (below 10%% of pool total). Recharge your top-up pool anytime or renew your subscription pool to merge and extend.\nTop up: %s", kindName, credits, link)
	}
}

func sendPoolExpiryNotice(ctx context.Context, item model.SitePoolExpiryCandidate, days int) (sent bool, attempted bool) {
	user, setting, ok := loadSitePoolNotifyTarget(ctx, item.Sub.UserId)
	if !ok {
		return false, false
	}
	subject, body := renderPoolExpiryText(item, days, setting.Language)
	notify := dto.NewNotify(notifyTypeSitePoolRemind, subject, body, nil)
	if err := sitePoolRemindNotifyFn(user.Id, user.Email, setting, notify); err != nil {
		common.SysLog(common.LogText("site pool expiry notify failed for user %d pool %d: %s", user.Id, item.Sub.Id, common.MaskSensitiveInfo(err.Error())))
		// If rate-limited or failed, release the claimed bit so next tick can retry.
		releasePoolExpiryClaim(item.Sub.Id, item.Sub.EndTime, days)
		return false, true
	}
	return true, true
}

func sendPoolLowBalanceNotice(ctx context.Context, item model.PoolLowBalanceItem) (sent bool, attempted bool) {
	user, setting, ok := loadSitePoolNotifyTarget(ctx, item.Sub.UserId)
	if !ok {
		return false, false
	}
	subject, body := renderPoolLowBalanceText(item, setting.Language)
	notify := dto.NewNotify(notifyTypeSitePoolRemind, subject, body, nil)
	if err := sitePoolRemindNotifyFn(user.Id, user.Email, setting, notify); err != nil {
		common.SysLog(common.LogText("site pool low balance notify failed for user %d pool %d: %s", user.Id, item.Sub.Id, common.MaskSensitiveInfo(err.Error())))
		// Clear low_balance_reminded latch so next sweep retries.
		_ = model.DB.WithContext(ctx).Model(&model.SiteSubscriptionPoolMeta{}).
			Where("user_subscription_id = ?", item.Sub.Id).
			Update("low_balance_reminded", false).Error
		return false, true
	}
	return true, true
}

func releasePoolExpiryClaim(subId int, endTime int64, days int) {
	bit := 1
	if days <= 1 {
		bit = 2
	}
	_ = model.DB.Model(&model.SiteSubscriptionPoolMeta{}).
		Where("user_subscription_id = ? AND expiry_remind_end_time = ?", subId, endTime).
		Update("expiry_remind_stage", gorm.Expr("expiry_remind_stage & ~?", bit)).Error
}

const notifyTypeSitePoolRemind = "site_pool_remind"
