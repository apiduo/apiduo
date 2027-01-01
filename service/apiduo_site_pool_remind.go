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
	return common.GetEnvOrDefaultBool("SITE_POOL_REMIND_TASK_ENABLED", true)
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
	Expiry7dSent     int `json:"expiry_7d_sent"` // alerts with threshold >= 7 days
	Expiry1dSent     int `json:"expiry_1d_sent"` // alerts with threshold < 7 days
	LowQuotaSent     int `json:"low_quota_sent"`
	SkippedNoReach   int `json:"skipped_no_reach"`
	SMSSent          int `json:"sms_sent"`
	SMSSkippedBudget int `json:"sms_skipped_budget"`
	SitesScanned     int `json:"sites_scanned"`
}

var (
	sitePoolRemindNotifyFn = NotifyUser
	siteSmsSendFn          = sendSiteSmsNotify
)

// RunSitePoolRemindOnce iterates every site that has active pools and executes THAT site's own
// notification config (expiry thresholds, low-balance %, SMS templates/mappings and channels).
func RunSitePoolRemindOnce(ctx context.Context) (SitePoolRemindRunResult, error) {
	return runSitePoolRemind(ctx, "")
}

// RunSitePoolRemindForSite runs reminder rules for one specific site_key.
func RunSitePoolRemindForSite(ctx context.Context, siteKey string) (SitePoolRemindRunResult, error) {
	return runSitePoolRemind(ctx, siteKey)
}

func runSitePoolRemind(ctx context.Context, onlySiteKey string) (SitePoolRemindRunResult, error) {
	var res SitePoolRemindRunResult
	if err := model.EnsureSiteNotifyTables(); err != nil {
		return res, err
	}
	now := model.GetDBTimestamp()
	q := model.DB.WithContext(ctx).Model(&model.UserSubscription{}).
		Where("site_key <> '' AND coding_enabled = ? AND status = ? AND end_time > ?", true, "active", now)
	if onlySiteKey != "" {
		q = q.Where("site_key = ?", onlySiteKey)
	}
	var siteKeys []string
	if err := q.Distinct().Pluck("site_key", &siteKeys).Error; err != nil {
		return res, err
	}
	if onlySiteKey != "" && len(siteKeys) == 0 {
		siteKeys = []string{onlySiteKey}
	}

	for _, siteKey := range siteKeys {
		if ctx.Err() != nil {
			break
		}
		cfg := model.LoadSiteNotifyConfig(siteKey)
		if !cfg.Enabled {
			continue
		}
		res.SitesScanned++
		exps, err := model.ClaimSitePoolExpiryAlertsForSite(ctx, siteKey, cfg, sitePoolRemindBatchLimit)
		if err != nil {
			common.SysLog(common.LogText("site %s expiry claim failed: %s", siteKey, common.MaskSensitiveInfo(err.Error())))
			continue
		}
		lows, err := model.ClaimSitePoolLowBalanceAlertsForSite(ctx, siteKey, cfg, sitePoolRemindBatchLimit)
		if err != nil {
			common.SysLog(common.LogText("site %s low-balance claim failed: %s", siteKey, common.MaskSensitiveInfo(err.Error())))
			continue
		}

		byUserExp := map[int][]model.SitePoolExpiryAlert{}
		byUserLow := map[int][]model.PoolLowBalanceItem{}
		userOrder := []int{}
		seenUser := map[int]bool{}
		for _, e := range exps {
			if !seenUser[e.Sub.UserId] {
				seenUser[e.Sub.UserId] = true
				userOrder = append(userOrder, e.Sub.UserId)
			}
			byUserExp[e.Sub.UserId] = append(byUserExp[e.Sub.UserId], e)
		}
		for _, l := range lows {
			if !seenUser[l.Sub.UserId] {
				seenUser[l.Sub.UserId] = true
				userOrder = append(userOrder, l.Sub.UserId)
			}
			byUserLow[l.Sub.UserId] = append(byUserLow[l.Sub.UserId], l)
		}

		smsCred, smsCredErr := model.ResolveSiteSMSCredentials(cfg)
		if smsCredErr != nil || smsCred == nil || !smsCred.ValidForNotify() {
			smsCred = nil
		}

		for _, uid := range userOrder {
			c := deliverSiteUserRemind(ctx, cfg, smsCred, uid, byUserExp[uid], byUserLow[uid], &res)
			res.Expiry7dSent += c[0]
			res.Expiry1dSent += c[1]
			res.LowQuotaSent += c[2]
		}
	}
	return res, nil
}

// deliverSiteUserRemind delivers claimed expiry/low-balance alerts for one user on ONE site.
// Per scene: SMS first (if configured & phone bound & daily budget allows) -> NotifyUser fallback.
// Returns [expiry>=7d delivered, expiry<7d delivered, low delivered].
func deliverSiteUserRemind(ctx context.Context, cfg *model.SiteNotifyConfig, smsCred *model.ResolvedSiteSMSCredentials, userId int,
	exps []model.SitePoolExpiryAlert, lbs []model.PoolLowBalanceItem, res *SitePoolRemindRunResult) [3]int {
	out := [3]int{}
	if (len(exps) == 0 && len(lbs) == 0) || cfg == nil {
		return out
	}

	user, setting, ok := loadSitePoolNotifyTarget(ctx, userId)
	if !ok {
		releaseSiteRemindClaims(cfg, exps, lbs)
		res.SkippedNoReach += len(exps) + len(lbs)
		return out
	}

	expDone := false
	lowDone := false
	phone := ""
	phoneLoaded := false
	if smsCred != nil {
		getPhone := func() string {
			if !phoneLoaded {
				phone, _ = lookupUserPhoneE164(userId)
				phoneLoaded = true
			}
			return phone
		}
		if len(exps) > 0 && cfg.ExpiryTemplateID != "" {
			if ph := getPhone(); ph != "" {
				okBudget, bErr := model.ClaimSiteSmsDailyQuota(cfg.SiteKey, ph, cfg.DailySmsLimitPerPhone)
				if !okBudget || bErr != nil {
					res.SMSSkippedBudget++
				} else {
					params := buildTemplateParams(expiryVarsFromAlert(cfg.SiteKey, exps[0]), mustParseMap(cfg.ExpiryTemplateParamMap))
					sCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
					err := siteSmsSendFn(sCtx, smsCred, cfg.ExpiryTemplateID, params, ph)
					cancel()
					if err == nil {
						expDone = true
						res.SMSSent++
					} else {
						common.SysLog(common.LogText("site %s expiry SMS failed for user %d: %s", cfg.SiteKey, userId, common.MaskSensitiveInfo(err.Error())))
					}
				}
			}
		}
		if len(lbs) > 0 && cfg.LowTemplateID != "" {
			if ph := getPhone(); ph != "" {
				okBudget, bErr := model.ClaimSiteSmsDailyQuota(cfg.SiteKey, ph, cfg.DailySmsLimitPerPhone)
				if !okBudget || bErr != nil {
					res.SMSSkippedBudget++
				} else {
					params := buildTemplateParams(lowVarsFromAlert(cfg.SiteKey, lbs[0]), mustParseMap(cfg.LowTemplateParamMap))
					sCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
					err := siteSmsSendFn(sCtx, smsCred, cfg.LowTemplateID, params, ph)
					cancel()
					if err == nil {
						lowDone = true
						res.SMSSent++
					} else {
						common.SysLog(common.LogText("site %s low-balance SMS failed for user %d: %s", cfg.SiteKey, userId, common.MaskSensitiveInfo(err.Error())))
					}
				}
			}
		}
	}

	for _, e := range exps {
		if expDone {
			if e.Days >= 7 {
				out[0]++
			} else {
				out[1]++
			}
		}
	}
	if lowDone {
		out[2] += len(lbs)
	}

	remExps := exps
	if expDone {
		remExps = nil
	}
	remLows := lbs
	if lowDone {
		remLows = nil
	}
	if len(remExps) > 0 || len(remLows) > 0 {
		if userHasChannelForSiteConfig(cfg, user, setting) {
			if sendCombinedPoolRemindNotice(cfg, user, setting, remExps, remLows) {
				for _, e := range remExps {
					if e.Days >= 7 {
						out[0]++
					} else {
						out[1]++
					}
				}
				out[2] += len(remLows)
			} else {
				releaseSiteRemindClaims(cfg, remExps, remLows)
				res.SkippedNoReach += len(remExps) + len(remLows)
			}
		} else {
			releaseSiteRemindClaims(cfg, remExps, remLows)
			res.SkippedNoReach += len(remExps) + len(remLows)
		}
	}
	return out
}

func releaseSiteRemindClaims(cfg *model.SiteNotifyConfig, exps []model.SitePoolExpiryAlert, lows []model.PoolLowBalanceItem) {
	for _, e := range exps {
		model.ReleaseSitePoolExpiryAlertBit(cfg, e.Sub.Id, e.Sub.EndTime, e.Days)
	}
	for _, l := range lows {
		_ = model.DB.Model(&model.SiteSubscriptionPoolMeta{}).
			Where("user_subscription_id = ?", l.Sub.Id).Update("low_balance_reminded", false).Error
	}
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

func userHasChannelForSiteConfig(cfg *model.SiteNotifyConfig, user model.User, setting dto.UserSetting) bool {
	notifyType := setting.NotifyType
	if notifyType == "" {
		notifyType = dto.NotifyTypeEmail
	}
	switch notifyType {
	case dto.NotifyTypeEmail:
		if !cfg.AllowEmail {
			return false
		}
		email := setting.NotificationEmail
		if email == "" {
			email = user.Email
		}
		return strings.TrimSpace(email) != ""
	case dto.NotifyTypeWebhook:
		return cfg.AllowWebhook && strings.TrimSpace(setting.WebhookUrl) != ""
	case dto.NotifyTypeBark:
		return strings.TrimSpace(setting.BarkUrl) != ""
	case dto.NotifyTypeGotify:
		return strings.TrimSpace(setting.GotifyUrl) != "" && strings.TrimSpace(setting.GotifyToken) != ""
	default:
		return false
	}
}

func mustParseMap(raw string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(raw) != "" {
		_ = common.Unmarshal([]byte(raw), &out)
	}
	return out
}

func renderSiteCustomTemplate(tmpl string, vars siteNotifyVars) string {
	if strings.TrimSpace(tmpl) == "" {
		return ""
	}
	return strings.NewReplacer(
		"{{site_name}}", vars.SiteName,
		"{{pool_name}}", vars.PoolName,
		"{{credits}}", vars.Credits,
		"{{days}}", vars.Days,
		"{{expire_date}}", vars.ExpireDate,
	).Replace(tmpl)
}

func expiryVarsFromAlert(siteKey string, e model.SitePoolExpiryAlert) siteNotifyVars {
	siteName := siteKey
	if doc := model.FindPublishedSiteByKey(siteKey); doc != nil && doc.Brand.SiteName != "" {
		siteName = doc.Brand.SiteName
	}
	days := int((e.Sub.EndTime - time.Now().Unix() + 86399) / 86400)
	if days < 1 {
		days = 1
	}
	return siteNotifyVars{
		SiteName:   siteName,
		PoolName:   sitePoolKindLabelZh(e.PoolKind),
		Credits:    creditsText(e.RemQuota, e.Sub.QuotaPerCredit),
		Days:       fmt.Sprintf("%d", days),
		ExpireDate: time.Unix(e.Sub.EndTime, 0).Format("2006-01-02"),
		Scene:      "expiry",
	}
}

func lowVarsFromAlert(siteKey string, l model.PoolLowBalanceItem) siteNotifyVars {
	siteName := siteKey
	if doc := model.FindPublishedSiteByKey(siteKey); doc != nil && doc.Brand.SiteName != "" {
		siteName = doc.Brand.SiteName
	}
	days := int(time.Until(time.Unix(l.Sub.EndTime, 0)).Hours() / 24)
	if days < 0 {
		days = 0
	}
	return siteNotifyVars{
		SiteName:   siteName,
		PoolName:   sitePoolKindLabelZh(l.PoolKind),
		Credits:    creditsText(l.RemQuota, l.Sub.QuotaPerCredit),
		Days:       fmt.Sprintf("%d", days),
		ExpireDate: time.Unix(l.Sub.EndTime, 0).Format("2006-01-02"),
		Scene:      "low_balance",
	}
}

func sitePoolKindLabelZh(kind string) string {
	switch kind {
	case model.CreditPoolKindSubscription:
		return "月付池"
	case model.CreditPoolKindYearly:
		return "年付池"
	default:
		return "加量包池"
	}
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
	return strings.TrimRight(system_setting.ServerAddress, "/") + "/coding-plan/console?tab=plans"
}

func renderPoolExpiryText(item model.SitePoolExpiryCandidate, days int, lang string) (string, string) {
	lang = normalizePoolLang(lang)
	kindName := poolKindDisplayName(item.PoolKind, lang)
	credits := creditsText(item.RemQuota, item.Sub.QuotaPerCredit)
	date := time.Unix(item.Sub.EndTime, 0).Format("2006-01-02 15:04")
	link := poolConsoleLink(item.Sub.SiteKey)
	switch lang {
	case "zh-CN":
		title := fmt.Sprintf("您的%s即将到期", kindName)
		content := fmt.Sprintf("%s（到期时间：%s）即将到期，当前剩余 %s 积分。请及时续期或充值，避免未使用积分失效。\n前往处理：%s", kindName, date, credits, link)
		if days == 1 {
			title = fmt.Sprintf("【紧急】您的%s将于 24 小时内到期", kindName)
		}
		return title, content
	case "zh-TW":
		title := fmt.Sprintf("您的%s即將到期", kindName)
		content := fmt.Sprintf("%s（到期時間：%s）即將到期，目前剩餘 %s 積分。請及時續期或儲值，避免未使用積分失效。\n前往處理：%s", kindName, date, credits, link)
		if days == 1 {
			title = fmt.Sprintf("【緊急】您的%s將於 24 小時內到期", kindName)
		}
		return title, content
	default:
		title := fmt.Sprintf("Your %s is expiring soon", kindName)
		content := fmt.Sprintf("Your %s (expires at %s) is expiring soon with %s credits remaining. Renew or top up before expiry to avoid losing unused credits.\nManage: %s", kindName, date, credits, link)
		return title, content
	}
}

func renderPoolLowBalanceText(item model.PoolLowBalanceItem, cfg *model.SiteNotifyConfig, lang string) (string, string) {
	lang = normalizePoolLang(lang)
	kindName := poolKindDisplayName(item.PoolKind, lang)
	credits := creditsText(item.RemQuota, item.Sub.QuotaPerCredit)
	link := poolConsoleLink(item.Sub.SiteKey)
	pct := 10
	if cfg != nil && cfg.LowBalancePercent > 0 {
		pct = int(cfg.LowBalancePercent)
	}
	switch lang {
	case "zh-CN":
		return fmt.Sprintf("您的%s剩余积分不足", kindName),
			fmt.Sprintf("您的%s当前仅剩余 %s 积分（低于池总额 %d%%）。加量包池可在积分站随时充值补充，续期订阅池也可合并结转。\n前往充值：%s", kindName, credits, pct, link)
	case "zh-TW":
		return fmt.Sprintf("您的%s剩餘積分不足", kindName),
			fmt.Sprintf("您的%s目前僅剩餘 %s 積分（低於池總額 %d%%）。加量包池可隨時儲值補充，續期訂閱池也可合併結轉。\n前往儲值：%s", kindName, credits, pct, link)
	default:
		return fmt.Sprintf("Low credits in your %s", kindName),
			fmt.Sprintf("Your %s has only %s credits remaining (below %d%% of pool total). Recharge your top-up pool anytime or renew your subscription pool to merge and extend.\nTop up: %s", kindName, credits, pct, link)
	}
}

func sendCombinedPoolRemindNotice(cfg *model.SiteNotifyConfig, user model.User, setting dto.UserSetting,
	exps []model.SitePoolExpiryAlert, lbs []model.PoolLowBalanceItem) bool {
	lang := normalizePoolLang(setting.Language)
	lines := []string{}
	siteKey := ""
	for _, e := range exps {
		siteKey = e.Sub.SiteKey
		cand := model.SitePoolExpiryCandidate{Sub: e.Sub, PoolKind: e.PoolKind, Stage: e.Days, RemQuota: e.RemQuota}
		subject, body := renderPoolExpiryText(cand, e.Days, lang)
		vars := expiryVarsFromAlert(e.Sub.SiteKey, e)
		if cfg != nil && cfg.CustomExpiryTitle != "" {
			subject = renderSiteCustomTemplate(cfg.CustomExpiryTitle, vars)
		}
		if cfg != nil && cfg.CustomExpiryBody != "" {
			body = renderSiteCustomTemplate(cfg.CustomExpiryBody, vars) + "\n" + poolConsoleLink(e.Sub.SiteKey)
		}
		lines = append(lines, "• "+subject+"："+strings.SplitN(body, "\n", 2)[0])
	}
	for _, l := range lbs {
		siteKey = l.Sub.SiteKey
		_, body := renderPoolLowBalanceText(l, cfg, lang)
		vars := lowVarsFromAlert(l.Sub.SiteKey, l)
		if cfg != nil && cfg.CustomLowBody != "" {
			body = renderSiteCustomTemplate(cfg.CustomLowBody, vars) + "\n" + poolConsoleLink(l.Sub.SiteKey)
		}
		lines = append(lines, "• "+body)
	}
	if len(lines) == 0 {
		return false
	}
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
		if len(exps) == 1 {
			cand := model.SitePoolExpiryCandidate{Sub: exps[0].Sub, PoolKind: exps[0].PoolKind, Stage: exps[0].Days, RemQuota: exps[0].RemQuota}
			title, _ = renderPoolExpiryText(cand, exps[0].Days, lang)
		} else {
			title, _ = renderPoolLowBalanceText(lbs[0], cfg, lang)
		}
		if cfg != nil && ((len(exps) == 1 && cfg.CustomExpiryTitle != "") || (len(lbs) == 1 && cfg.CustomLowTitle != "")) {
			if len(exps) == 1 {
				title = renderSiteCustomTemplate(cfg.CustomExpiryTitle, expiryVarsFromAlert(siteKey, exps[0]))
			} else {
				title = renderSiteCustomTemplate(cfg.CustomLowTitle, lowVarsFromAlert(siteKey, lbs[0]))
			}
		}
	}
	body := strings.Join(lines, "\n\n") + "\n\n" + poolConsoleLink(siteKey)
	notify := dto.NewNotify(notifyTypeSitePoolRemind, title, body, nil)
	if err := sitePoolRemindNotifyFn(user.Id, user.Email, setting, notify); err != nil {
		common.SysLog(common.LogText("site pool remind notify failed for user %d: %s", user.Id, common.MaskSensitiveInfo(err.Error())))
		return false
	}
	return true
}

const notifyTypeSitePoolRemind = "site_pool_remind"
