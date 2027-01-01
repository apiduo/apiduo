package model

import (
	"context"
	"errors"
	"strconv"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Coding 用户筛选值（后台用户管理工具栏）。
const (
	UserCodingFilterAll         = ""
	UserCodingFilterActive      = "active"
	UserCodingFilterNone        = "none"
	UserCodingFilterNever       = "never"
	UserCodingFilterExpiredOnly = "expired_only"
	UserCodingFilterExhausted   = "exhausted"
	UserCodingFilterWindowHigh  = "window_high"
)

// UserCodingSummary 是后台用户列表每行附带的 Token Plan（Coding）轻量摘要。
// 所有额度值均为 raw quota，由前端按站点/Token Plan 展示币种换算。
type UserCodingSummary struct {
	ActiveCount       int    `json:"active_count"`
	TotalCount        int    `json:"total_count"`
	PlanTitles        string `json:"plan_titles"` // 生效中的套餐名，多份用 " + " 连接
	PrimarySubId      int    `json:"primary_sub_id"`
	PrimaryPlanId     int    `json:"primary_plan_id"`
	AmountTotal       int64  `json:"amount_total"` // 生效中订阅总额度之和；0 = 无上限
	AmountUsed        int64  `json:"amount_used"`  // 生效中订阅已用之和
	ShortWindowQuota  int64  `json:"short_window_quota"`
	ShortWindowUsed   int64  `json:"short_window_used"`
	ShortWindowSecs   int64  `json:"short_window_seconds"`
	ShortWindowPct    int    `json:"short_window_pct"`
	LongWindowQuota   int64  `json:"long_window_quota"`
	LongWindowUsed    int64  `json:"long_window_used"`
	LongWindowPct     int    `json:"long_window_pct"`
	WindowAvailable   bool   `json:"window_available"` // 生效订阅的 Gate 读取是否全部成功
	ConcurrencyLimit  int    `json:"concurrency_limit"`
	ConcurrencyActive int    `json:"concurrency_active"`
	TokenActive       int    `json:"token_active"`        // active + suspended 令牌数（配额口径）
	TokenLimit        int    `json:"token_limit"`         // 生效订阅令牌上限之和；0 = 不限制
	TeamSeats         int    `json:"team_seats"`          // 生效订阅席位上限之和；0 = 个人版
	SeatsUsed         int    `json:"seats_used"`          // active + suspended 席位占位数
	EndTime           int64  `json:"end_time"`            // 最早到期的生效订阅结束时间（默认扣费顺序）
	HasAnySub         bool   `json:"has_any_sub"`         // 含历史/已失效订阅
	AllTimeUsedQuota  int64  `json:"all_time_used_quota"` // 历史全部 Coding 订阅累计已用（含已过期），用于从 users.used_quota 中拆出钱包按量消费
	// 峰值窗口指标：滚动窗口按订阅隔离（不跨订阅相加），这里取该用户当前占用比例最高的窗口。
	PeakPlanTitle   string `json:"peak_plan_title"`
	PeakWindowKind  string `json:"peak_window_kind"` // short / long / total
	PeakWindowQuota int64  `json:"peak_window_quota"`
	PeakWindowUsed  int64  `json:"peak_window_used"`
	PeakWindowPct   int    `json:"peak_window_pct"`
	PeakWindowSecs  int64  `json:"peak_window_seconds"`
}

// UserGroupColumnName 返回按数据库方言转义后的 users.group 列名。
func UserGroupColumnName() string { return commonGroupCol }

// ApplyUserCodingFilter 在 users 查询上附加 Coding 状态与套餐过滤。
// planID 仅对 active 筛选生效（查看某套餐的生效订阅用户）。
func ApplyUserCodingFilter(query *gorm.DB, filter string, planID int, windowHighRatio float64) (*gorm.DB, error) {
	filter = strings.TrimSpace(filter)
	if filter == UserCodingFilterAll && planID <= 0 {
		return query, nil
	}
	if windowHighRatio <= 0 || windowHighRatio > 1 {
		windowHighRatio = 0.8
	}
	now := common.GetTimestamp()
	activeSubQuery := func() *gorm.DB {
		q := DB.Model(&UserSubscription{}).Select("user_id").
			Where("coding_enabled = ? AND status = ? AND end_time > ?", true, "active", now)
		if planID > 0 && filter != UserCodingFilterNone {
			q = q.Where("plan_id = ?", planID)
		}
		return q
	}

	switch filter {
	case UserCodingFilterActive:
		return query.Where("id IN (?)", activeSubQuery()), nil
	case UserCodingFilterNone:
		q := DB.Model(&UserSubscription{}).Select("user_id").
			Where("coding_enabled = ? AND status = ? AND end_time > ?", true, "active", now)
		return query.Where("id NOT IN (?)", q), nil
	case UserCodingFilterNever:
		q := DB.Model(&UserSubscription{}).Select("user_id").Where("coding_enabled = ?", true)
		return query.Where("id NOT IN (?)", q), nil
	case UserCodingFilterExpiredOnly:
		anySub := DB.Model(&UserSubscription{}).Select("user_id").Where("coding_enabled = ?", true)
		return query.Where("id IN (?)", anySub).Where("id NOT IN (?)", activeSubQuery()), nil
	}

	// exhausted / window_high / 指定 planID 的 All：先求用户 ID 集合再交给主查询分页。
	ids, err := userIDsForCodingPredicate(filter, planID, windowHighRatio, now)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		ids = []int{-1}
	}
	return query.Where("id IN ?", ids), nil
}

func userIDsForCodingPredicate(filter string, planID int, ratio float64, now int64) ([]int, error) {
	q := DB.Model(&UserSubscription{}).Where("coding_enabled = ? AND status = ? AND end_time > ?", true, "active", now)
	if planID > 0 {
		q = q.Where("plan_id = ?", planID)
	}
	var subs []UserSubscription
	if err := q.Find(&subs).Error; err != nil {
		return nil, err
	}
	gateBySub := make(map[int]CodingPlanGateResult)
	if filter == UserCodingFilterWindowHigh && len(subs) > 0 {
		res := GetCodingPlanGateUsages(context.Background(), subs)
		for i, r := range res {
			gateBySub[subs[i].Id] = r
		}
	}
	seen := make(map[int]struct{}, len(subs))
	for _, sub := range subs {
		ok := false
		switch filter {
		case UserCodingFilterExhausted:
			ok = sub.AmountTotal > 0 && sub.AmountUsed >= sub.AmountTotal
		case UserCodingFilterWindowHigh:
			if g, exists := gateBySub[sub.Id]; exists && g.Err == nil {
				// 短窗配额 >= 长窗配额时后端豁免独立短窗限制，不触发高水位告警。
				shortHit := sub.CodingWindow5hQuota > 0 && sub.CodingWindow5hQuota < sub.CodingWindowWeekQuota &&
					float64(g.Usage.Window5hUsed) >= ratio*float64(sub.CodingWindow5hQuota)
				longHit := sub.CodingWindowWeekQuota > 0 &&
					float64(g.Usage.WindowWeekUsed) >= ratio*float64(sub.CodingWindowWeekQuota)
				ok = shortHit || longHit
			}
		default:
			ok = true
		}
		if ok {
			seen[sub.UserId] = struct{}{}
		}
	}
	ids := make([]int, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	return ids, nil
}

// ListUserCodingSummaries 批量组装一页用户的 Coding 摘要，查询次数固定。
func ListUserCodingSummaries(ctx context.Context, userIDs []int) map[int]*UserCodingSummary {
	out := make(map[int]*UserCodingSummary, len(userIDs))
	if len(userIDs) == 0 {
		return out
	}
	now := common.GetTimestamp()

	var subs []UserSubscription
	if err := DB.WithContext(ctx).Where("user_id IN ? AND coding_enabled = ?", userIDs, true).
		Order("end_time asc, id asc").Find(&subs).Error; err != nil {
		common.SysLog(common.LogText("failed to load coding subscriptions for user list: %s", err.Error()))
		return out
	}
	planIDs := make([]int, 0)
	seenPlan := make(map[int]struct{})
	activeSubs := make([]UserSubscription, 0, len(subs))
	subIDs := make([]int, 0, len(subs))
	for _, sub := range subs {
		subIDs = append(subIDs, sub.Id)
		if _, ok := seenPlan[sub.PlanId]; !ok {
			seenPlan[sub.PlanId] = struct{}{}
			planIDs = append(planIDs, sub.PlanId)
		}
		if sub.Status == "active" && sub.EndTime > now {
			activeSubs = append(activeSubs, sub)
		}
	}
	titles := make(map[int]string, len(planIDs))
	if len(planIDs) > 0 {
		var rows []struct {
			Id    int
			Title string
		}
		if err := DB.WithContext(ctx).Model(&SubscriptionPlan{}).Select("id, title").Where("id IN ?", planIDs).Scan(&rows).Error; err == nil {
			for _, r := range rows {
				titles[r.Id] = r.Title
			}
		}
	}

	tokensBySub := make(map[int]int64)
	seatsBySub := make(map[int]int64)
	if len(subIDs) > 0 {
		var tokenRows []struct {
			UserSubscriptionId int
			Cnt                int64
		}
		_ = DB.WithContext(ctx).Model(&CodingPlanToken{}).
			Select("user_subscription_id, COUNT(*) AS cnt").
			Where("user_subscription_id IN ? AND status IN ?", subIDs, []string{CodingPlanTokenStatusActive, CodingPlanTokenStatusSuspended}).
			Group("user_subscription_id").Scan(&tokenRows).Error
		for _, r := range tokenRows {
			tokensBySub[r.UserSubscriptionId] = r.Cnt
		}

		var seatRows []struct {
			UserSubscriptionId int
			Cnt                int64
		}
		_ = DB.WithContext(ctx).Model(&CodingPlanSeat{}).
			Select("user_subscription_id, COUNT(*) AS cnt").
			Where("user_subscription_id IN ? AND status IN ?", subIDs, []string{CodingSeatActive, CodingSeatSuspended}).
			Group("user_subscription_id").Scan(&seatRows).Error
		for _, r := range seatRows {
			seatsBySub[r.UserSubscriptionId] = r.Cnt
		}
	}

	gateBySub := make(map[int]CodingPlanGateResult, len(activeSubs))
	for i, r := range GetCodingPlanGateUsages(ctx, activeSubs) {
		gateBySub[activeSubs[i].Id] = r
	}

	for _, sub := range subs {
		s := out[sub.UserId]
		if s == nil {
			s = &UserCodingSummary{HasAnySub: true, WindowAvailable: true}
			out[sub.UserId] = s
		}
		s.TotalCount++
		s.AllTimeUsedQuota += sub.AmountUsed
		if sub.Status != "active" || sub.EndTime <= now {
			continue
		}
		s.ActiveCount++
		if s.PrimarySubId == 0 {
			s.PrimarySubId = sub.Id
			s.PrimaryPlanId = sub.PlanId
			s.EndTime = sub.EndTime
		}
		title := titles[sub.PlanId]
		if title == "" {
			title = "#" + strconv.Itoa(sub.PlanId)
		}
		if s.PlanTitles == "" {
			s.PlanTitles = title
		} else {
			s.PlanTitles += " + " + title
		}
		s.AmountTotal += sub.AmountTotal
		s.AmountUsed += sub.AmountUsed
		s.ConcurrencyLimit += sub.CodingConcurrencyLimit
		s.TokenLimit += sub.CodingTokenLimit
		s.TeamSeats += sub.CodingTeamSeats
		s.SeatsUsed += int(seatsBySub[sub.Id])
		s.TokenActive += int(tokensBySub[sub.Id])

		shortSecs, _ := sub.CodingWindowSeconds()
		s.ShortWindowSecs = shortSecs
		// 配额上限来自 DB 订阅快照（不依赖 Redis Gate 可用性），已用占用才依赖 Gate 读取。
		s.ShortWindowQuota += sub.CodingWindow5hQuota
		s.LongWindowQuota += sub.CodingWindowWeekQuota
		g := gateBySub[sub.Id]
		if g.Err != nil {
			s.WindowAvailable = false
		} else {
			s.ShortWindowUsed += g.Usage.Window5hUsed
			s.LongWindowUsed += g.Usage.WindowWeekUsed
			s.ConcurrencyActive += g.Usage.ConcurrencyActive
		}
	}
	for _, s := range out {
		s.ShortWindowPct = codingQuotaPct(s.ShortWindowUsed, s.ShortWindowQuota)
		s.LongWindowPct = codingQuotaPct(s.LongWindowUsed, s.LongWindowQuota)
	}
	populateUserCodingPeakWindows(out, subs, titles, gateBySub, now)
	return out
}

// populateUserCodingPeakWindows 为每个用户选出当前占用比例最高的窗口。
// 注意滚动窗口是「每份订阅独立」的，绝不能把多份订阅的窗口额度相加当池子展示：
// 一把 sk-coding 令牌只扣绑定的那一份订阅，合并平均会掩盖单套餐 98% 快限流的信号。
func populateUserCodingPeakWindows(
	out map[int]*UserCodingSummary,
	subs []UserSubscription,
	titles map[int]string,
	gateBySub map[int]CodingPlanGateResult,
	now int64,
) {
	type candidate struct {
		userID    int
		planTitle string
		kind      string
		used      int64
		quota     int64
		permille  int64
		secs      int64
	}
	best := make(map[int]candidate, len(out))
	for _, sub := range subs {
		if sub.Status != "active" || sub.EndTime <= now {
			continue
		}
		title := titles[sub.PlanId]
		if title == "" {
			title = "#" + strconv.Itoa(sub.PlanId)
		}
		shortSecs, longSecs := sub.CodingWindowSeconds()
		trySet := func(kind string, used, quota, secs int64) {
			if quota <= 0 {
				return
			}
			pm := used * 1000 / quota
			cur, exists := best[sub.UserId]
			if !exists || pm > cur.permille {
				best[sub.UserId] = candidate{sub.UserId, title, kind, used, quota, pm, secs}
			}
		}
		g := gateBySub[sub.Id]
		if g.Err == nil {
			trySet("long", g.Usage.WindowWeekUsed, sub.CodingWindowWeekQuota, longSecs)
			// 只有短窗配额严格小于长窗配额时，短窗才构成独立约束（否则短窗额度相等时由长窗主导）。
			if sub.CodingWindow5hQuota > 0 && sub.CodingWindow5hQuota < sub.CodingWindowWeekQuota {
				trySet("short", g.Usage.Window5hUsed, sub.CodingWindow5hQuota, shortSecs)
			}
		}
		if sub.AmountTotal > 0 {
			trySet("total", sub.AmountUsed, sub.AmountTotal, 0)
		}
	}
	for userID, c := range best {
		s := out[userID]
		if s == nil {
			continue
		}
		s.PeakPlanTitle = c.planTitle
		s.PeakWindowKind = c.kind
		s.PeakWindowUsed = c.used
		s.PeakWindowQuota = c.quota
		s.PeakWindowPct = codingQuotaPct(c.used, c.quota)
		s.PeakWindowSecs = c.secs
	}
}

func codingQuotaPct(used, total int64) int {
	if total <= 0 || used <= 0 {
		return 0
	}
	pct := int(min(int64(100), int64(float64(used)*100/float64(total))))
	if pct == 0 {
		pct = 1
	}
	return pct
}

// ---- 单用户 Token Plan 详情 ----

type AdminUserSitePoolGroup struct {
	SiteKey        string                  `json:"site_key"`
	SiteName       string                  `json:"site_name"`
	QuotaPerCredit int64                   `json:"quota_per_credit"`
	UnitLabel      string                  `json:"unit_label"`
	Report         SitePoolBalanceReport   `json:"report"`
}

type UserCodingSubscriptionDetail struct {
	PoolKind             string           `json:"pool_kind"`
	Subscription         UserSubscription `json:"subscription"`
	PlanTitle            string           `json:"plan_title"`
	PlanEnabled          bool             `json:"plan_enabled"`
	PlanPriceAmount      float64          `json:"plan_price_amount"`
	EffectiveStatus      string           `json:"effective_status"` // active / expired / cancelled
	ShortWindowSeconds   int64            `json:"short_window_seconds"`
	LongWindowSeconds    int64            `json:"long_window_seconds"`
	ShortWindowUsed      int64            `json:"short_window_used"`
	LongWindowUsed       int64            `json:"long_window_used"`
	ShortWindowReleaseAt int64            `json:"short_window_release_at"`
	ShortWindowResetAt   int64            `json:"short_window_reset_at"`
	LongWindowReleaseAt  int64            `json:"long_window_release_at"`
	LongWindowResetAt    int64            `json:"long_window_reset_at"`
	ConcurrencyActive    int              `json:"concurrency_active"`
	RPMUsed              int              `json:"rpm_used"`
	GateAvailable        bool             `json:"gate_available"`
	ActiveTokenCount     int              `json:"active_token_count"` // active + suspended（令牌配额口径）
	UsedSeatCount        int              `json:"used_seat_count"`    // active + suspended（席位配额口径）
	Usage7dQuota         int64            `json:"usage_7d_quota"`     // 近 7 天 Coding 消费日志净额（按订阅）
	Usage7dRequests      int64            `json:"usage_7d_requests"`
}

type UserCodingTokenDetail struct {
	Id                 int    `json:"id"`
	UserSubscriptionId int    `json:"user_subscription_id"`
	PlanTitle          string `json:"plan_title"`
	SeatId             int    `json:"seat_id"`
	SeatName           string `json:"seat_name"`
	Name               string `json:"name"`
	TokenPrefix        string `json:"token_prefix"`
	Status             string `json:"status"` // 有效状态（叠加过期判定）
	RawStatus          string `json:"raw_status"`
	ExpiresAt          int64  `json:"expires_at"`
	LastUsedAt         int64  `json:"last_used_at"`
	CreatedAt          int64  `json:"created_at"`
	RiskState          string `json:"risk_state"`
}

type UserCodingWalletInfo struct {
	Quota               int   `json:"quota"`                 // 钱包剩余额度（raw quota）
	UsedQuota           int   `json:"used_quota"`            // users.used_quota（含 Coding 订阅消耗）
	RequestCount        int   `json:"request_count"`         // 账号总请求次数（含 Coding）
	AllCodingUsedQuota  int64 `json:"all_coding_used_quota"` // 全部 Coding 订阅累计已用（用于拆出钱包按量消耗）
	RegularTokensActive int   `json:"regular_tokens_active"` // 普通 tokens 表启用且未过期数量
	RegularTokensTotal  int   `json:"regular_tokens_total"`  // 普通 tokens 表未删除总数
}

type UserCodingDetail struct {
	SitePools        []AdminUserSitePoolGroup       `json:"site_pools"`
	Enabled          bool                           `json:"enabled"`
	DisplayName      string                         `json:"display_name"`
	ActiveCount      int                            `json:"active_count"`
	Subscriptions    []UserCodingSubscriptionDetail `json:"subscriptions"`
	Tokens           []UserCodingTokenDetail        `json:"tokens"`
	Wallet           UserCodingWalletInfo           `json:"wallet"`
	Usage7dQuota     int64                          `json:"usage_7d_quota"`
	Usage7dRequests  int64                          `json:"usage_7d_requests"`
	Usage7dAvailable bool                           `json:"usage_7d_available"`
}

func GetUserCodingDetail(ctx context.Context, userID int) (*UserCodingDetail, error) {
	if userID <= 0 {
		return nil, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	detail := &UserCodingDetail{
		Enabled:       IsCodingPlanEnabled(),
		DisplayName:   GetCodingPlanDisplayName(),
		Subscriptions: make([]UserCodingSubscriptionDetail, 0),
		Tokens:        make([]UserCodingTokenDetail, 0),
	}
	var u User
	if err := DB.WithContext(ctx).Select("id", "quota", "used_quota", "request_count").Where("id = ?", userID).First(&u).Error; err == nil {
		detail.Wallet.Quota = u.Quota
		detail.Wallet.UsedQuota = u.UsedQuota
		detail.Wallet.RequestCount = u.RequestCount
	}
	{
		type regTokenRow struct {
			Total  int64
			Active int64
		}
		var r regTokenRow
		_ = DB.WithContext(ctx).Model(&Token{}).Where("user_id = ? AND deleted_at IS NULL", userID).
			Select("COUNT(*) AS total, SUM(CASE WHEN status = ? AND (expired_time = -1 OR expired_time > ?) THEN 1 ELSE 0 END) AS active", common.TokenStatusEnabled, now).
			Scan(&r).Error
		detail.Wallet.RegularTokensTotal = int(r.Total)
		detail.Wallet.RegularTokensActive = int(r.Active)
	}
	var subs []UserSubscription
	if err := DB.WithContext(ctx).Where("user_id = ? AND coding_enabled = ?", userID, true).
		Order("CASE WHEN status = 'active' AND end_time > " + strconv.FormatInt(now, 10) + " THEN 0 ELSE 1 END, end_time asc, id asc").
		Find(&subs).Error; err != nil {
		return nil, err
	}

	poolKindMap := map[int]string{}
	if len(subs) > 0 {
		for id, k := range PoolKindsForUserSubscriptions(subs) {
			if k != "" {
				poolKindMap[id] = k
			}
		}
	}
	siteKeysSet := map[string]bool{}
	for _, sub := range subs {
		if strings.TrimSpace(sub.SiteKey) != "" && sub.Status == "active" && sub.EndTime > now {
			siteKeysSet[sub.SiteKey] = true
		}
	}
	if len(siteKeysSet) > 0 {
		siteKeys := make([]string, 0, len(siteKeysSet))
		for k := range siteKeysSet {
			siteKeys = append(siteKeys, k)
		}
		sort.Strings(siteKeys)
		for _, sk := range siteKeys {
			rep, err := GetSitePoolBalanceReport(ctx, userID, sk)
			if err != nil {
				continue
			}
			q := int64(0)
			unitLabel := "积分"
			for _, item := range rep.Pools {
				if item.QuotaPerCredit > 0 {
					q = item.QuotaPerCredit
					break
				}
			}
			siteName := sk
			if doc := FindPublishedSiteByKey(sk); doc != nil {
				if doc.Brand.SiteName != "" {
					siteName = doc.Brand.SiteName
				}
				if doc.Unit.UnitLabel != "" {
					unitLabel = doc.Unit.UnitLabel
				}
			}
			detail.SitePools = append(detail.SitePools, AdminUserSitePoolGroup{
				SiteKey: sk, SiteName: siteName, QuotaPerCredit: q, UnitLabel: unitLabel, Report: rep,
			})
		}
	}

	planIDs := make([]int, 0, len(subs))
	seenPlan := make(map[int]struct{})
	planInfo := make(map[int]planInfoLite)
	for _, sub := range subs {
		if _, ok := seenPlan[sub.PlanId]; !ok {
			seenPlan[sub.PlanId] = struct{}{}
			planIDs = append(planIDs, sub.PlanId)
		}
	}
	if len(planIDs) > 0 {
		var plans []SubscriptionPlan
		if err := DB.WithContext(ctx).Select("id", "title", "enabled", "price_amount").Where("id IN ?", planIDs).Find(&plans).Error; err == nil {
			for _, p := range plans {
				planInfo[p.Id] = planInfoLite{title: p.Title, enabled: p.Enabled, price: p.PriceAmount}
			}
		}
	}

	subIDs := make([]int, len(subs))
	planTitleBySub := make(map[int]string, len(subs))
	for i, s := range subs {
		subIDs[i] = s.Id
		title := planInfo[s.PlanId].title
		if title == "" {
			title = "#" + strconv.Itoa(s.PlanId)
		}
		planTitleBySub[s.Id] = title
	}

	gates := GetCodingPlanGateUsages(ctx, subs)
	subUsage7d := make(map[int][2]int64)
	if len(subIDs) > 0 && LOG_DB != nil {
		subUsage7d = queryCodingUsage7dBySubscription(ctx, subIDs, now-7*86400)
	}

	tokenCntMap := make(map[int]int)
	seatCntMap := make(map[int]int)
	if len(subIDs) > 0 {
		var tokenCounts []struct {
			UserSubscriptionId int
			Cnt                int64
		}
		_ = DB.WithContext(ctx).Model(&CodingPlanToken{}).
			Select("user_subscription_id, COUNT(*) AS cnt").
			Where("user_subscription_id IN ? AND status IN ?", subIDs, []string{CodingPlanTokenStatusActive, CodingPlanTokenStatusSuspended}).
			Group("user_subscription_id").Scan(&tokenCounts).Error
		for _, r := range tokenCounts {
			tokenCntMap[r.UserSubscriptionId] = int(r.Cnt)
		}
		var seatCounts []struct {
			UserSubscriptionId int
			Cnt                int64
		}
		_ = DB.WithContext(ctx).Model(&CodingPlanSeat{}).
			Select("user_subscription_id, COUNT(*) AS cnt").
			Where("user_subscription_id IN ? AND status IN ?", subIDs, []string{CodingSeatActive, CodingSeatSuspended}).
			Group("user_subscription_id").Scan(&seatCounts).Error
		for _, r := range seatCounts {
			seatCntMap[r.UserSubscriptionId] = int(r.Cnt)
		}
	}

	for i, sub := range subs {
		effStatus := sub.Status
		if sub.Status == "active" && sub.EndTime <= now {
			effStatus = "expired"
		}
		item := UserCodingSubscriptionDetail{
			Subscription:     sub,
			PlanTitle:        planTitleBySub[sub.Id],
			PlanEnabled:      planInfo[sub.PlanId].enabled,
			PlanPriceAmount:  planInfo[sub.PlanId].price,
			EffectiveStatus:  effStatus,
			GateAvailable:    gates[i].Err == nil,
			ActiveTokenCount: tokenCntMap[sub.Id],
			UsedSeatCount:    seatCntMap[sub.Id],
			Usage7dQuota:     subUsage7d[sub.Id][0],
			Usage7dRequests:  subUsage7d[sub.Id][1],
		}
		item.ShortWindowSeconds, item.LongWindowSeconds = sub.CodingWindowSeconds()
		if gates[i].Err == nil {
			u := gates[i].Usage
			item.ShortWindowUsed = u.Window5hUsed
			item.LongWindowUsed = u.WindowWeekUsed
			item.ShortWindowReleaseAt = u.ShortWindowReleaseAt
			item.ShortWindowResetAt = u.ShortWindowResetAt
			item.LongWindowReleaseAt = u.LongWindowReleaseAt
			item.LongWindowResetAt = u.LongWindowResetAt
			item.ConcurrencyActive = u.ConcurrencyActive
			item.RPMUsed = u.RPMUsed
		}
		item.PoolKind = poolKindMap[sub.Id]
		detail.Subscriptions = append(detail.Subscriptions, item)
		detail.Wallet.AllCodingUsedQuota += sub.AmountUsed
		if effStatus == "active" {
			detail.ActiveCount++
		}
	}

	tokens, err := ListCodingPlanTokensByUser(userID)
	if err == nil {
		for _, tok := range tokens {
			detail.Tokens = append(detail.Tokens, UserCodingTokenDetail{
				Id:                 tok.Id,
				UserSubscriptionId: tok.UserSubscriptionId,
				PlanTitle:          planTitleBySub[tok.UserSubscriptionId],
				SeatId:             tok.SeatId,
				SeatName:           tok.SeatName,
				Name:               tok.Name,
				TokenPrefix:        tok.TokenPrefix,
				Status:             EffectiveCodingPlanTokenStatus(&tok, now),
				RawStatus:          tok.Status,
				ExpiresAt:          tok.ExpiresAt,
				LastUsedAt:         tok.LastUsedAt,
				CreatedAt:          tok.CreatedAt,
				RiskState:          tok.RiskState,
			})
		}
	}

	if LOG_DB != nil {
		agg := struct {
			Consumed int64
			Requests int64
		}{}
		q := LOG_DB.WithContext(ctx).Table(logQueryTable()).
			Where("user_id = ? AND "+logGroupCol+" = ? AND created_at >= ?", userID, CodingPlanLogGroup, now-7*86400)
		var err error
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			err = q.Select("COALESCE(sumIf(quota, type = ?) - sumIf(quota, type = ?), 0) AS consumed, countIf(type = ? AND coding_event_kind != 2) AS requests",
				LogTypeConsume, LogTypeRefund, LogTypeConsume).Scan(&agg).Error
		} else {
			err = q.Select("COALESCE(SUM(CASE WHEN type = ? THEN quota ELSE -quota END), 0) AS consumed, SUM(CASE WHEN type = ? AND coding_event_kind <> 2 THEN 1 ELSE 0 END) AS requests",
				LogTypeConsume, LogTypeConsume).Scan(&agg).Error
		}
		if err == nil {
			detail.Usage7dQuota = agg.Consumed
			detail.Usage7dRequests = agg.Requests
			detail.Usage7dAvailable = true
		} else {
			common.SysLog(common.LogText("failed to load 7d coding usage for user %d: %s", userID, err.Error()))
		}
	}
	return detail, nil
}

type planInfoLite struct {
	title   string
	enabled bool
	price   float64
}

func queryCodingUsage7dBySubscription(ctx context.Context, subIDs []int, since int64) map[int][2]int64 {
	out := make(map[int][2]int64, len(subIDs))
	conn := LOG_DB.WithContext(ctx).Table(logQueryTable()).
		Where("coding_subscription_id IN ? AND type IN ? AND created_at >= ?", subIDs, []int{LogTypeConsume, LogTypeRefund}, since)
	rows := make([]struct {
		SubId    int64 `gorm:"column:coding_subscription_id"`
		Consumed int64
		Requests int64
	}, 0)
	var err error
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		err = conn.Select("coding_subscription_id, COALESCE(sumIf(quota, type = ?) - sumIf(quota, type = ?), 0) AS consumed, countIf(type = ? AND coding_event_kind != 2) AS requests",
			LogTypeConsume, LogTypeRefund, LogTypeConsume).Group("coding_subscription_id").Scan(&rows).Error
	} else {
		err = conn.Select("coding_subscription_id, COALESCE(SUM(CASE WHEN type = ? THEN quota ELSE -quota END), 0) AS consumed, SUM(CASE WHEN type = ? AND coding_event_kind <> 2 THEN 1 ELSE 0 END) AS requests",
			LogTypeConsume, LogTypeConsume).Group("coding_subscription_id").Scan(&rows).Error
	}
	if err != nil {
		common.SysLog(common.LogText("failed to aggregate coding usage by subscription: %s", err.Error()))
		return out
	}
	for _, r := range rows {
		out[int(r.SubId)] = [2]int64{r.Consumed, r.Requests}
	}
	return out
}
