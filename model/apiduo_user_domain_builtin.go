package model

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"sync"
)

func init() {
	RegisterUserDomainProvider(&walletDomainProvider{})
	RegisterUserDomainProvider(&tokenPlanDomainProvider{})
}

// ---------------------------------------------------------------------------
// 内置业务域 1：钱包按量（wallet）
// ---------------------------------------------------------------------------

type walletDomainProvider struct{}

func (p *walletDomainProvider) Descriptor() UserDomainDescriptor {
	return UserDomainDescriptor{
		ID:            UserDomainKindWallet,
		Kind:          UserDomainKindWallet,
		Name:          "Wallet balance and pay-as-you-go usage",
		Icon:          "wallet",
		Order:         10,
		ColumnDefault: true,
		Enabled:       true,
		Filters: []UserDomainFilterOption{
			{Value: "low_balance", Label: "Wallet balance low (< $2)"},
			{Value: "has_balance", Label: "Wallet has balance"},
			{Value: "zero_balance", Label: "Wallet balance is zero"},
		},
	}
}

func walletLowBalanceThreshold() int64 {
	threshold := int64(2 * common.QuotaPerUnit)
	if threshold <= 0 {
		threshold = 1_000_000
	}
	return threshold
}

func (p *walletDomainProvider) Summaries(ctx context.Context, userIDs []int) map[int]*UserDomainSummary {
	out := make(map[int]*UserDomainSummary, len(userIDs))
	if len(userIDs) == 0 {
		return out
	}
	type walletRow struct {
		Id        int
		Quota     int64
		UsedQuota int64 `gorm:"column:used_quota"`
	}
	var rows []walletRow
	if err := DB.WithContext(ctx).Model(&User{}).Select("id, quota, used_quota").Where("id IN ?", userIDs).Scan(&rows).Error; err != nil {
		return out
	}
	// 若该用户有 Coding 订阅，需扣掉套餐已用得到纯钱包按量已用；这里用轻量子查询批量取。
	var codingUsed []struct {
		UserID int
		Used   int64
	}
	_ = DB.WithContext(ctx).Model(&UserSubscription{}).
		Select("user_id, COALESCE(SUM(amount_used),0) AS used").
		Where("user_id IN ? AND coding_enabled = ?", userIDs, true).
		Group("user_id").Scan(&codingUsed).Error
	codingMap := make(map[int]int64, len(codingUsed))
	for _, r := range codingUsed {
		codingMap[r.UserID] = r.Used
	}
	lowThreshold := walletLowBalanceThreshold()
	for _, r := range rows {
		walletUsed := r.UsedQuota - codingMap[r.Id]
		if walletUsed < 0 {
			walletUsed = 0
		}
		status := "ok"
		badge := ""
		if r.Quota <= 0 {
			status = "exhausted"
		} else if r.Quota < lowThreshold {
			status = "warning"
		}
		out[r.Id] = &UserDomainSummary{
			Domain:   UserDomainKindWallet,
			Headline: "Wallet",
			Kind:     UserDomainKindWallet,
			Active:   r.Quota > 0,
			Status:   status,
			Badge:    badge,
			Percent:  nil,
			Raw: map[string]int64{
				"balance":     r.Quota,
				"used":        walletUsed,
				"coding_used": codingMap[r.Id],
			},
		}
	}
	return out
}

func (p *walletDomainProvider) FilterUserIDs(ctx context.Context, filterValue string) ([]int, error) {
	q := DB.WithContext(ctx).Model(&User{}).Unscoped().Select("id").Where("deleted_at IS NULL")
	switch filterValue {
	case "low_balance":
		q = q.Where("quota < ? AND quota > 0", walletLowBalanceThreshold())
	case "has_balance":
		q = q.Where("quota > 0")
	case "zero_balance":
		q = q.Where("quota <= 0")
	default:
		return nil, nil
	}
	ids := make([]int, 0)
	if err := q.Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func (p *walletDomainProvider) Detail(ctx context.Context, userID int) (*UserDomainDetailPayload, error) {
	// 钱包在详情抽屉中有专属面板（复用 Token Plan 抽屉顶部的钱包卡），这里提供通用区块供独立使用。
	var u User
	if err := DB.WithContext(ctx).Select("id", "quota", "used_quota", "request_count", "aff_quota").Where("id = ?", userID).First(&u).Error; err != nil {
		return nil, err
	}
	return &UserDomainDetailPayload{
		DomainID:  UserDomainKindWallet,
		Available: true,
		Stats: []UserDomainMetric{
			{Label: "Wallet balance", Unit: "quota", Value: int64(u.Quota)},
			{Label: "Total quota used (incl. plans)", Unit: "quota", Value: int64(u.UsedQuota)},
			{Label: "Invited affiliate quota", Unit: "quota", Value: int64(u.AffQuota)},
		},
	}, nil
}

func (p *walletDomainProvider) ExecuteAction(ctx context.Context, actx *UserDomainActionContext) (string, error) {
	return "", ErrDomainActionNotSupported
}

// ---------------------------------------------------------------------------
// 内置业务域 2：Token Plan（token_plan）—— 桥接现有完整的 Coding 摘要与专属详情面板
// ---------------------------------------------------------------------------

type tokenPlanDomainProvider struct{}

func (p *tokenPlanDomainProvider) Descriptor() UserDomainDescriptor {
	// Descriptor() 必须保持纯内存无副作用（init() 阶段调用时 DB 尚未初始化）。
	enabled := IsCodingPlanEnabled()
	filters := []UserDomainFilterOption{
		{Value: UserCodingFilterActive, Label: "Active Token Plan"},
		{Value: UserCodingFilterExhausted, Label: "Plan quota exhausted"},
		{Value: UserCodingFilterWindowHigh, Label: "Window usage ≥ 80%"},
		{Value: UserCodingFilterExpiredOnly, Label: "Expired plans only (churn risk)"},
		{Value: UserCodingFilterNone, Label: "No active plan (all)"},
		{Value: UserCodingFilterNever, Label: "Never subscribed (pay-as-you-go only)"},
	}
	// Token Plan 关闭时也允许管理员筛「从未订阅」等，但列默认不开启，避免无关业务线占屏。
	return UserDomainDescriptor{
		ID:             "token_plan",
		Kind:           UserDomainKindPlan,
		Name:           GetCodingPlanDisplayName(),
		Icon:           "zap",
		Order:          20,
		ColumnDefault:  enabled,
		HasCustomPanel: true,
		Enabled:        enabled,
		Filters:        filters,
	}
}

func (p *tokenPlanDomainProvider) Summaries(ctx context.Context, userIDs []int) map[int]*UserDomainSummary {
	codingMap := ListUserCodingSummaries(ctx, userIDs)
	out := make(map[int]*UserDomainSummary, len(codingMap))
	for uid, c := range codingMap {
		out[uid] = TokenPlanSummaryFromCoding(c)
	}
	return out
}

// TokenPlanSummaryFromCoding 把 Token Plan 专属摘要转为通用业务域摘要（纯函数，不查库）。
func TokenPlanSummaryFromCoding(c *UserCodingSummary) *UserDomainSummary {
	if c == nil {
		return &UserDomainSummary{Domain: "token_plan", Kind: UserDomainKindPlan, Status: "idle", SubText: "Pay-as-you-go only", Headline: "Token Plan"}
	}
	s := &UserDomainSummary{
		Domain: "token_plan", Kind: UserDomainKindPlan, Active: c.ActiveCount > 0,
		Status: "idle", EndTime: c.EndTime, SubText: c.PlanTitles, Headline: c.PlanTitles, Raw: c,
	}
	switch {
	case c.ActiveCount == 0:
		if c.HasAnySub {
			s.Status = "expired"
			s.Badge = "Plan expired"
			s.PrimaryText = c.PlanTitles
		}
	default:
		if c.AmountTotal > 0 && c.AmountUsed >= c.AmountTotal {
			s.Status = "exhausted"
			s.Badge = "Plan quota exhausted"
			pct := int(min64(100, c.AmountUsed*100/max64(1, c.AmountTotal)))
			s.Percent = &pct
		} else if c.PeakWindowQuota > 0 {
			pct := c.PeakWindowPct
			s.Percent = &pct
			if c.PeakWindowPct >= 90 {
				s.Status = "warning"
			} else {
				s.Status = "ok"
			}
		} else {
			s.Status = "ok"
		}
	}
	return s
}

func (p *tokenPlanDomainProvider) FilterUserIDs(ctx context.Context, filterValue string) ([]int, error) {
	switch filterValue {
	case "", "all":
		return nil, nil
	}
	switch filterValue {
	case UserCodingFilterActive, UserCodingFilterNone, UserCodingFilterNever,
		UserCodingFilterExpiredOnly, UserCodingFilterExhausted, UserCodingFilterWindowHigh:
	default:
		return nil, nil
	}
	// 统一复用 ApplyUserCodingFilter，保证 coding_status 与 domain_filter=token_plan=... 两条入口口径完全一致。
	q, err := ApplyUserCodingFilter(
		DB.WithContext(ctx).Model(&User{}).Unscoped().Select("users.id").Where("deleted_at IS NULL"),
		filterValue, 0, 0.8,
	)
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0)
	if err := q.Pluck("users.id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func (p *tokenPlanDomainProvider) Detail(ctx context.Context, userID int) (*UserDomainDetailPayload, error) {
	// Token Plan 使用专属前端面板（直接读顶层 coding detail），此处返回通用摘要兜底。
	sum := ListUserCodingSummaries(ctx, []int{userID})[userID]
	return &UserDomainDetailPayload{
		DomainID:  "token_plan",
		Summary:   &UserDomainSummary{Domain: "token_plan", Raw: sum},
		Available: true,
	}, nil
}

func (p *tokenPlanDomainProvider) ExecuteAction(ctx context.Context, actx *UserDomainActionContext) (string, error) {
	return "", ErrDomainActionNotSupported
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

var codingDomainPresence struct {
	value bool
	mu    sync.Mutex
	ts    int64
}

// tokenPlanAdminDomainVisible 决定用户管理是否展示 Token Plan 业务域：
// 前台售卖开启，或曾经配置/售卖过 Coding 套餐与订阅时为 true（关售卖只停新购，不影响存量客户管理）。
func tokenPlanAdminDomainVisible() bool {
	return IsCodingPlanEnabled() || hasAnyCodingPlanData()
}

func hasAnyCodingPlanData() bool {
	if DB == nil {
		return false
	}
	now := common.GetTimestamp()
	codingDomainPresence.mu.Lock()
	defer codingDomainPresence.mu.Unlock()
	// 只缓存「已存在 Token Plan 业务」的正结果（此后永不会变无，新装未开业务的实例实时 COUNT 也很轻）。
	if codingDomainPresence.value && codingDomainPresence.ts > 0 {
		return true
	}
	var cnt int64
	found := DB.Model(&UserSubscription{}).Where("coding_enabled = ?", true).Limit(1).Count(&cnt).Error == nil && cnt > 0
	if !found {
		found = DB.Model(&SubscriptionPlan{}).Where("coding_enabled = ?", true).Limit(1).Count(&cnt).Error == nil && cnt > 0
	}
	codingDomainPresence.value = found
	codingDomainPresence.ts = now
	return found
}
