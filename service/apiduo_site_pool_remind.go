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

type sitePoolExpiryClaim struct {
	item model.SitePoolExpiryCandidate
	days int
}

// RunSitePoolRemindOnce sweeps all site pools (subscription, yearly, topup) for:
//  1. Expiry reminders at 7 days and 1 day before end_time (only pools with remaining balance > 0).
//  2. Low-balance reminders when remaining credits drop below 10% of pool total (rearmed on recharge/refund).
// Honors site-wide QuotaRemindEnabled and per-user QuotaWarningEnabled settings and each user's notify channel.
func RunSitePoolRemindOnce(ctx context.Context) (SitePoolRemindRunResult, error) {
	var res SitePoolRemindRunResult
	if !common.QuotaRemindEnabled {
		return res, nil
	}
	// Collect claimed items per user so multiple alerts in one pass send ONE combined notification
	// (the platform notification limit is ~2 emails per 10 minutes per user).
	byUserExp := map[int][]sitePoolExpiryClaim{}
	byUserLow := map[int][]model.PoolLowBalanceItem{}
	userOrder := []int{}

	for _, days := range []int{1, 7} {
		items, err := model.ClaimDueSitePoolExpiryReminders(ctx, days, sitePoolRemindBatchLimit)
		if err != nil {
			return res, err
		}
		for _, item := range items {
			if _, seen := byUserExp[item.Sub.UserId]; !seen {
				if _, hasLow := byUserLow[item.Sub.UserId]; !hasLow {
					userOrder = append(userOrder, item.Sub.UserId)
				}
			}
			byUserExp[item.Sub.UserId] = append(byUserExp[item.Sub.UserId], sitePoolExpiryClaim{item: item, days: days})
		}
	}

	lows, err := model.SweepSitePoolLowBalanceLatches(ctx, model.SitePoolLowBalanceRatio(), sitePoolRemindBatchLimit)
	if err != nil {
		return res, err
	}
	for _, item := range lows {
		if _, seen := byUserLow[item.Sub.UserId]; !seen {
			if _, hasExp := byUserExp[item.Sub.UserId]; !hasExp {
				userOrder = append(userOrder, item.Sub.UserId)
			}
		}
		byUserLow[item.Sub.UserId] = append(byUserLow[item.Sub.UserId], item)
	}

	for _, userId := range userOrder {
		exps := byUserExp[userId]
		lbs := byUserLow[userId]
		sent, attempted, counts := sendCombinedPoolRemindNotice(ctx, userId, exps, lbs)
		res.Expiry7dSent += counts[0]
		res.Expiry1dSent += counts[1]
		res.LowQuotaSent += counts[2]
		if !sent && !attempted {
			res.SkippedNoReach += len(exps) + len(lbs)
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

func releasePoolExpiryClaim(subId int, endTime int64, days int) {
	bit := 1
	if days <= 1 {
		bit = 2
	}
	_ = model.DB.Model(&model.SiteSubscriptionPoolMeta{}).
		Where("user_subscription_id = ? AND expiry_remind_end_time = ?", subId, endTime).
		Update("expiry_remind_stage", gorm.Expr("expiry_remind_stage & ~?", bit)).Error
}

// sendCombinedPoolRemindNotice merges all claimed reminders for one user into a single notification.
// Returns (sent, attempted, counts[exp7d, exp1d, low]).
func sendCombinedPoolRemindNotice(ctx context.Context, userId int, exps []sitePoolExpiryClaim, lbs []model.PoolLowBalanceItem) (bool, bool, [3]int) {
	counts := [3]int{}
	user, setting, ok := loadSitePoolNotifyTarget(ctx, userId)
	if !ok {
		return false, false, counts
	}
	if !userHasReachableNotifyChannel(user, setting) {
		// No reachable channel configured (e.g. phone-only user without email/webhook/bark/gotify):
		// do NOT burn notification rate-limit quota or mark the reminder as delivered. Release latches
		// so once the user binds an email or configures a channel they can still be reminded.
		for _, e := range exps {
			releasePoolExpiryClaim(e.item.Sub.Id, e.item.Sub.EndTime, e.days)
		}
		for _, l := range lbs {
			_ = model.DB.WithContext(ctx).Model(&model.SiteSubscriptionPoolMeta{}).
				Where("user_subscription_id = ?", l.Sub.Id).Update("low_balance_reminded", false).Error
		}
		return false, false, counts
	}
	lang := normalizePoolLang(setting.Language)
	type line struct{ text string }
	lines := []string{}
	c7, c1, cl := 0, 0, 0
	for _, e := range exps {
		subject, body := renderPoolExpiryText(e.item, e.days, lang)
		// First line of body for clean bullet summary
		lines = append(lines, "• "+subject+"："+strings.SplitN(body, "\n", 2)[0])
		if e.days == 1 {
			c1++
		} else {
			c7++
		}
	}
	for _, l := range lbs {
		_, body := renderPoolLowBalanceText(l, lang)
		lines = append(lines, "• "+body)
		cl++
	}
	if len(lines) == 0 {
		return false, false, counts
	}
	link := poolConsoleLink(expsFirstSiteKey(exps, lbs))
	var title string
	switch lang {
	case "zh-CN":
		title = fmt.Sprintf("积分池到期/余额提醒（共 %d 项）", len(lines))
	case "zh-TW":
		title = fmt.Sprintf("積分池到期／餘額提醒（共 %d 項）", len(lines))
	default:
		title = fmt.Sprintf("Credit pool expiry & balance reminders (%d)", len(lines))
	}
	if len(lines) == 1 {
		// Keep precise single-item subject when only one alert fires
		if len(exps) == 1 {
			title, _ = renderPoolExpiryText(exps[0].item, exps[0].days, lang)
		} else {
			title, _ = renderPoolLowBalanceText(lbs[0], lang)
		}
	}
	body := strings.Join(lines, "\n\n") + "\n\n" + link
	notify := dto.NewNotify(notifyTypeSitePoolRemind, title, body, nil)
	if err := sitePoolRemindNotifyFn(user.Id, user.Email, setting, notify); err != nil {
		common.SysLog(common.LogText("site pool remind notify failed for user %d: %s", user.Id, common.MaskSensitiveInfo(err.Error())))
		// Release claimed latches so a later run retries once the limit window resets.
		for _, e := range exps {
			releasePoolExpiryClaim(e.item.Sub.Id, e.item.Sub.EndTime, e.days)
		}
		for _, l := range lbs {
			_ = model.DB.WithContext(ctx).Model(&model.SiteSubscriptionPoolMeta{}).
				Where("user_subscription_id = ?", l.Sub.Id).Update("low_balance_reminded", false).Error
		}
		return false, true, counts
	}
	counts[0], counts[1], counts[2] = c7, c1, cl
	return true, true, counts
}

// userHasReachableNotifyChannel mirrors NotifyUser's channel routing without side effects,
// so we never consume rate-limit budget or mark a reminder sent when NotifyUser would no-op.
func userHasReachableNotifyChannel(user model.User, setting dto.UserSetting) bool {
	notifyType := setting.NotifyType
	if notifyType == "" {
		notifyType = dto.NotifyTypeEmail
	}
	switch notifyType {
	case dto.NotifyTypeEmail:
		email := setting.NotificationEmail
		if email == "" {
			email = user.Email
		}
		return strings.TrimSpace(email) != ""
	case dto.NotifyTypeWebhook:
		return strings.TrimSpace(setting.WebhookUrl) != ""
	case dto.NotifyTypeBark:
		return strings.TrimSpace(setting.BarkUrl) != ""
	case dto.NotifyTypeGotify:
		return strings.TrimSpace(setting.GotifyUrl) != "" && strings.TrimSpace(setting.GotifyToken) != ""
	default:
		return false
	}
}

func expsFirstSiteKey(exps []sitePoolExpiryClaim, lbs []model.PoolLowBalanceItem) string {
	if len(exps) > 0 {
		return exps[0].item.Sub.SiteKey
	}
	if len(lbs) > 0 {
		return lbs[0].Sub.SiteKey
	}
	return ""
}

const notifyTypeSitePoolRemind = "site_pool_remind"
