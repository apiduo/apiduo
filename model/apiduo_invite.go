package model

import (
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	InviteReferralOptionKey = "coding_plan_setting.invite_referral"
	InviteQuota             = "coding_quota"
	InviteCoupon            = "coupon"
	inviteDay               = 86400
	inviteQuotaPerFen       = 5000
)

type ApiduoInviteCode struct {
	Id        int    `gorm:"primaryKey"`
	UserId    int    `gorm:"uniqueIndex"`
	Code      string `gorm:"type:varchar(16);uniqueIndex"`
	Status    string `gorm:"type:varchar(16);default:active"`
	CreatedAt int64
	UpdatedAt int64
}

type ApiduoInviteBinding struct {
	Id            int    `gorm:"primaryKey"`
	InviteeUserId int    `gorm:"uniqueIndex"`
	InviterUserId int    `gorm:"index"`
	Code          string `gorm:"type:varchar(16)"`
	Status        string `gorm:"type:varchar(16);default:active"`
	BoundAt       int64
	BoundSource   string `gorm:"type:varchar(16)"`
	CreatedAt     int64
	UpdatedAt     int64
}

type ApiduoInvitePurchaseClaim struct {
	UserId              int    `gorm:"primaryKey;autoIncrement:false"`
	FirstOrderId        int    `gorm:"default:0"`
	FirstOrderTradeNo   string `gorm:"type:varchar(64)"`
	FirstSubscriptionId int    `gorm:"default:0"`
	Source              string `gorm:"type:varchar(16)"`
	Provider            string `gorm:"type:varchar(32)"`
	PaidFen             int64  `gorm:"default:0"`
	ClaimedAt           int64
	CreatedAt           int64
}

type ApiduoInviteReward struct {
	Id                    int    `json:"id" gorm:"primaryKey"`
	InviterUserId         int    `json:"inviter_user_id" gorm:"index:idx_invite_created,priority:1"`
	InviteeUserId         int    `json:"invitee_user_id" gorm:"index"`
	BeneficiaryUserId     int    `json:"beneficiary_user_id" gorm:"index:idx_invite_beneficiary,priority:1"`
	BindingId             int    `json:"-"`
	Party                 string `json:"party" gorm:"type:varchar(16);uniqueIndex:uniq_invite_reward,priority:3"`
	Kind                  string `json:"kind" gorm:"type:varchar(16);uniqueIndex:uniq_invite_reward,priority:1"`
	Asset                 string `json:"asset" gorm:"type:varchar(16);uniqueIndex:uniq_invite_reward,priority:4;index:idx_invite_beneficiary,priority:2"`
	SourceOrderId         int    `json:"source_order_id" gorm:"uniqueIndex:uniq_invite_reward,priority:2"`
	SourceTradeNo         string `json:"source_trade_no" gorm:"type:varchar(64)"`
	SourceSubscriptionId  int    `json:"-" gorm:"index"`
	SourceCompletedAt     int64  `json:"-"`
	PlanId                int    `json:"plan_id"`
	PaidFen               int64  `json:"-"`
	RateBP                int64  `json:"-"`
	Quota                 int64  `json:"quota" gorm:"default:0"`
	FaceFen               int64  `json:"face_fen" gorm:"default:0"`
	EligiblePlanIds       string `json:"-" gorm:"type:text"`
	Status                string `json:"status" gorm:"type:varchar(16);index:idx_invite_due,priority:1;index:idx_invite_beneficiary,priority:3"`
	Shadow                bool   `json:"-"`
	VestAt                int64  `json:"-" gorm:"index:idx_invite_due,priority:2"`
	ExpiresAt             int64  `json:"expires_at"`
	ReservedOrderId       string `json:"-" gorm:"type:varchar(64);index"`
	ReservedUntil         int64  `json:"-"`
	AppliedOrderId        int    `json:"-"`
	AppliedSubscriptionId int    `json:"-"`
	AppliedAt             int64  `json:"applied_at"`
	Reason                string `json:"reason" gorm:"type:varchar(255)"`
	CreatedAt             int64  `json:"created_at" gorm:"index:idx_invite_created,priority:2;index"`
	UpdatedAt             int64  `json:"-"`
}

type InviteReferralConfig struct {
	Enabled               bool             `json:"enabled"`
	Shadow                bool             `json:"shadow"`
	RewardAsset           string           `json:"reward_asset"`
	RateBPByPlan          map[string]int64 `json:"rate_bp_by_plan"`
	CapFenByPlan          map[string]int64 `json:"cap_fen_by_plan"`
	CouponFaceFenByPlan   map[string]int64 `json:"coupon_face_fen_by_plan"`
	CouponEligiblePlanIds []int            `json:"coupon_eligible_plan_ids"`
	CapFenPerOrder        int64            `json:"cap_fen_per_order"`
	HoldDays              int64            `json:"hold_days"`
	ActivationWindowDays  int64            `json:"activation_window_days"`
	CouponValidDays       int64            `json:"coupon_valid_days"`
	CreditValidDays       int64            `json:"credit_valid_days"`
	Inviter30dMaxGrants   int64            `json:"inviter_30d_max_grants"`
	Inviter30dMaxFaceFen  int64            `json:"inviter_30d_max_face_fen"`
	DailyGlobalFaceCapFen int64            `json:"daily_global_face_cap_fen"`
	MonthlyBudgetBP       int64            `json:"monthly_budget_bp"`
	Providers             []string         `json:"providers"`
	AllowInviterIds       []int            `json:"allow_inviter_ids"`
}

func DefaultInviteReferralConfig() InviteReferralConfig {
	return InviteReferralConfig{
		Shadow: true, RewardAsset: InviteQuota,
		RateBPByPlan:          map[string]int64{"11": 1000, "7": 1000, "8": 500, "9": 200},
		CapFenByPlan:          map[string]int64{"8": 2500, "9": 2000},
		CouponFaceFenByPlan:   map[string]int64{"11": 300, "7": 800},
		CouponEligiblePlanIds: []int{}, CapFenPerOrder: 3000, HoldDays: 14, ActivationWindowDays: 7,
		CouponValidDays: 75, CreditValidDays: 180, Inviter30dMaxGrants: 5, Inviter30dMaxFaceFen: 15000,
		DailyGlobalFaceCapFen: 100000, MonthlyBudgetBP: 1000,
		Providers: []string{PaymentProviderAlipay, PaymentProviderWechatPay, PaymentProviderEpay}, AllowInviterIds: []int{},
	}
}

// inviteRewardProvider：可计入邀请归因与奖励的支付渠道。易支付（epay）在生产是主要的
// 人民币收款渠道，订单 PaymentProvider 记作 epay；其成功支付同样发奖，也用于判定邀请人资格。
func inviteRewardProvider(provider string) bool {
	return provider == PaymentProviderAlipay || provider == PaymentProviderWechatPay || provider == PaymentProviderEpay
}

func inviteRewardProviders() []string {
	return []string{PaymentProviderAlipay, PaymentProviderWechatPay, PaymentProviderEpay}
}

// officialInviteProvider：仅官方直连渠道。复购券的下单与核销只存在于官方支付控制器，
// 易支付订单不能使用或核销复购券，因此券相关判定仍只认这两个渠道。
func officialInviteProvider(provider string) bool {
	return provider == PaymentProviderAlipay || provider == PaymentProviderWechatPay
}

func NormalizeInviteReferralConfig(c InviteReferralConfig) (InviteReferralConfig, error) {
	return normalizeInviteReferralConfigTx(DB, c)
}

func normalizeInviteReferralConfigTx(tx *gorm.DB, c InviteReferralConfig) (InviteReferralConfig, error) {
	if c.RewardAsset != InviteCoupon && c.RewardAsset != InviteQuota {
		return c, errors.New("Invalid invite reward asset")
	}
	if c.CapFenPerOrder < 0 || c.CapFenPerOrder > math.MaxInt64/inviteQuotaPerFen ||
		c.MonthlyBudgetBP < 1 || c.MonthlyBudgetBP > 10000 || c.DailyGlobalFaceCapFen < 0 ||
		c.Inviter30dMaxFaceFen < 0 || c.Inviter30dMaxGrants < 0 {
		return c, errors.New("Invalid invite reward limits")
	}
	for _, days := range []int64{c.HoldDays, c.ActivationWindowDays, c.CouponValidDays, c.CreditValidDays} {
		if days < 1 || days > 3650 {
			return c, errors.New("Invite durations must be between 1 and 3650 days")
		}
	}
	if len(c.Providers) == 0 {
		return c, errors.New("At least one payment provider is required")
	}
	for _, p := range c.Providers {
		if !inviteRewardProvider(p) {
			return c, errors.New("Only Alipay, WeChat Pay and Epay are supported")
		}
	}
	if c.RewardAsset == InviteCoupon && slices.Contains(c.Providers, PaymentProviderEpay) {
		return c, errors.New("Coupons can only be earned with Alipay or WeChat Pay")
	}
	for _, ids := range [][]int{c.AllowInviterIds, c.CouponEligiblePlanIds} {
		for _, id := range ids {
			if id <= 0 {
				return c, errors.New("Invite IDs must be positive integers")
			}
		}
	}
	for _, values := range []map[string]int64{c.RateBPByPlan, c.CapFenByPlan, c.CouponFaceFenByPlan} {
		for key, v := range values {
			id, err := strconv.Atoi(key)
			if err != nil || id <= 0 || strconv.Itoa(id) != key || v < 0 {
				return c, errors.New("Invalid invite plan ID or reward value")
			}
		}
	}
	if c.CouponEligiblePlanIds == nil {
		c.CouponEligiblePlanIds = []int{}
	}
	if c.AllowInviterIds == nil {
		c.AllowInviterIds = []int{}
	}
	if c.RateBPByPlan == nil {
		c.RateBPByPlan = map[string]int64{}
	}
	if c.CapFenByPlan == nil {
		c.CapFenByPlan = map[string]int64{}
	}
	if c.CouponFaceFenByPlan == nil {
		c.CouponFaceFenByPlan = map[string]int64{}
	}
	if !c.Enabled {
		return c, nil
	}
	currency := getCodingPlanCurrencySettingTx(tx)
	if currency.Mode != CodingPlanCurrencyCNY || currency.Rate != 1 {
		return c, errors.New("Enable CNY display currency with exchange rate 1 before turning on the invite program.")
	}
	if !operation_setting.IsPaymentComplianceConfirmed() {
		return c, errors.New("Payment compliance must be confirmed before enabling the invite program.")
	}
	if c.RewardAsset != InviteCoupon {
		return c, nil
	}
	if len(c.CouponEligiblePlanIds) == 0 {
		return c, errors.New("Select at least one eligible coupon plan")
	}
	for _, id := range c.CouponEligiblePlanIds {
		var plan SubscriptionPlan
		if err := tx.First(&plan, id).Error; err != nil || !plan.Enabled || !plan.CodingEnabled {
			return c, fmt.Errorf("Plan %d must be an enabled Coding plan", id)
		}
		face := c.CouponFaceFenByPlan[strconv.Itoa(id)]
		if face <= 0 {
			return c, fmt.Errorf("Coupon face value is not configured for plan %d", id)
		}
		charge, err := codingPlanCNYChargeTx(tx, &plan)
		if err != nil {
			return c, err
		}
		if decimal.NewFromInt(face).GreaterThanOrEqual(charge.Shift(2)) {
			return c, fmt.Errorf("Coupon face value must be less than the price of plan %d", id)
		}
	}
	return c, nil
}

func SetInviteReferralConfig(c InviteReferralConfig) (InviteReferralConfig, error) {
	c, err := NormalizeInviteReferralConfig(c)
	if err != nil {
		return c, err
	}
	raw, err := common.Marshal(c)
	if err != nil {
		return c, err
	}
	return c, SetOptionRaw(InviteReferralOptionKey, string(raw))
}

func parseInviteConfig(tx *gorm.DB, raw string) InviteReferralConfig {
	c := DefaultInviteReferralConfig()
	// JSON 解码会合并已有 map，显式保存的空表必须能关闭所有档位。
	c.RateBPByPlan, c.CapFenByPlan, c.CouponFaceFenByPlan = nil, nil, nil
	if common.UnmarshalJsonStr(raw, &c) != nil {
		return DefaultInviteReferralConfig()
	}
	defaults := DefaultInviteReferralConfig()
	if c.RateBPByPlan == nil {
		c.RateBPByPlan = defaults.RateBPByPlan
	}
	if c.CapFenByPlan == nil {
		c.CapFenByPlan = defaults.CapFenByPlan
	}
	if c.CouponFaceFenByPlan == nil {
		c.CouponFaceFenByPlan = defaults.CouponFaceFenByPlan
	}
	normalized, err := normalizeInviteReferralConfigTx(tx, c)
	if err != nil {
		return defaults
	}
	return normalized
}

func GetInviteReferralConfig() InviteReferralConfig {
	return getInviteReferralConfigTx(DB)
}

func getInviteReferralConfigTx(tx *gorm.DB) InviteReferralConfig {
	if tx != nil {
		raw, found, err := getOptionRawTx(tx, InviteReferralOptionKey)
		if err == nil && found {
			return parseInviteConfig(tx, raw)
		}
	}
	return DefaultInviteReferralConfig()
}

func NormalizeInviteCode(code string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '-' {
			return -1
		}
		return r
	}, code))
}

func ensureInviteCodeForUser(userId int) (string, error) {
	for range 4 {
		var existing ApiduoInviteCode
		result := DB.Where("user_id = ?", userId).Limit(1).Find(&existing)
		if result.Error != nil {
			return "", result.Error
		}
		if result.RowsAffected > 0 {
			if existing.Status != "active" {
				return "", nil
			}
			return existing.Code, nil
		}
		var b [5]byte
		rand.Read(b[:])
		code := base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").EncodeToString(b[:])
		row := ApiduoInviteCode{UserId: userId, Code: code}
		result = DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if result.Error != nil {
			return "", result.Error
		}
		if result.RowsAffected == 1 && row.Id > 0 {
			return code, nil
		}
	}
	return "", errors.New("Could not allocate an invite code")
}

func inviteName(u User) string {
	name := []rune(strings.TrimSpace(u.DisplayName))
	if len(name) == 0 {
		name = []rune(u.Username)
	}
	if len(name) == 0 {
		return "***"
	}
	if len(name) <= 2 {
		return string(name[:1]) + "***"
	}
	return string(name[:1]) + "***" + string(name[len(name)-1:])
}

func inviterQualified(tx *gorm.DB, userId int, c InviteReferralConfig) (bool, error) {
	if len(c.AllowInviterIds) > 0 && !slices.Contains(c.AllowInviterIds, userId) {
		return false, nil
	}
	var order SubscriptionOrder
	err := tx.Select("id").Where("user_id = ? AND status = ? AND payment_provider IN ? AND payment_method <> ? AND money > 0",
		userId, common.TopUpStatusSuccess, inviteRewardProviders(), PaymentMethodBalance).
		Limit(1).Find(&order).Error
	return order.Id > 0, err
}

func inviteUserProfile(tx *gorm.DB, id int) (User, error) {
	var user User
	err := tx.Select("id", "username", "display_name", "status").Where("id = ?", id).Limit(1).Find(&user).Error
	return user, err
}

func resolveInviteCode(tx *gorm.DB, code string, c InviteReferralConfig) (User, error) {
	var row ApiduoInviteCode
	if !c.Enabled || len(code) != 8 {
		return User{}, nil
	}
	if err := tx.Where("code = ? AND status = ?", code, "active").Limit(1).Find(&row).Error; err != nil {
		return User{}, err
	}
	if row.Id == 0 || row.Code != code {
		return User{}, nil
	}
	return inviteUserProfile(tx, row.UserId)
}

func InviteCandidate(code string, c InviteReferralConfig) string {
	user, err := resolveInviteCode(DB, code, c)
	if err != nil || user.Status != common.UserStatusEnabled {
		return ""
	}
	ok, err := inviterQualified(DB, user.Id, c)
	if err != nil || !ok {
		return ""
	}
	return inviteName(user)
}

func inviteHistory(tx *gorm.DB, id int) (ApiduoInviteBinding, string, error) {
	var b ApiduoInviteBinding
	if err := tx.Where("invitee_user_id = ?", id).Limit(1).Find(&b).Error; err != nil {
		return b, "", err
	}
	if b.Id != 0 {
		return b, "already_bound", nil
	}
	for _, query := range []*gorm.DB{
		tx.Model(&ApiduoInvitePurchaseClaim{}).Where("user_id = ?", id),
		tx.Model(&SubscriptionOrder{}).Where("user_id = ? AND status = ?", id, common.TopUpStatusSuccess),
		tx.Model(&UserSubscription{}).Where("user_id = ?", id),
	} {
		var count int64
		if err := query.Count(&count).Error; err != nil {
			return b, "", err
		}
		if count > 0 {
			return b, "has_purchase", nil
		}
	}
	return b, "", nil
}

func BindInvite(userId int, code string) (string, error) {
	code = NormalizeInviteCode(code)
	var name string
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Select("id").First(&User{}, userId).Error; err != nil {
			return err
		}
		b, reason, err := inviteHistory(tx, userId)
		if err != nil {
			return err
		}
		if b.Id != 0 {
			if b.Status != "active" || b.Code != code {
				return errors.New("You already have an inviter")
			}
			user, err := inviteUserProfile(tx, b.InviterUserId)
			name = inviteName(user)
			return err
		}
		c := getInviteReferralConfigTx(tx)
		inviter, err := resolveInviteCode(tx, code, c)
		if err != nil {
			return err
		}
		if inviter.Id == userId {
			return errors.New("You cannot bind yourself as inviter")
		}
		if reason != "" {
			return errors.New("You already have a successful Coding purchase")
		}
		if inviter.Status != common.UserStatusEnabled {
			return errors.New("Invite code is invalid or expired")
		}
		ok, err := inviterQualified(tx, inviter.Id, c)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("Invite code is invalid or expired")
		}
		name = inviteName(inviter)
		return tx.Create(&ApiduoInviteBinding{
			InviteeUserId: userId, InviterUserId: inviter.Id, Code: code,
			BoundAt: common.GetTimestamp(), BoundSource: "link",
		}).Error
	})
	return name, err
}

type InviteSelfReward struct {
	Id            int    `json:"id"`
	Asset         string `json:"asset"`
	Party         string `json:"party"`
	Kind          string `json:"kind"`
	Status        string `json:"status"`
	FaceFen       int64  `json:"face_fen"`
	Quota         int64  `json:"quota"`
	ExpiresAt     int64  `json:"expires_at"`
	CreatedAt     int64  `json:"created_at"`
	AppliedAt     int64  `json:"applied_at"`
	Reason        string `json:"reason"`
	PlanId        int    `json:"plan_id"`
	InviteeName   string `json:"invitee_name" gorm:"-"`
	InviteeUserId int    `json:"-"`
}

type InviteStats struct {
	Confirmed int64 `json:"confirmed"`
	Pending   int   `json:"pending"`
	Available int   `json:"available"`
	Applied   int   `json:"applied"`
}

func InviteSelf(userId int, code string, expiresAt int64) (map[string]any, error) {
	now := common.GetTimestamp()
	if err := MaterializeDueInviteRewards(now); err != nil {
		return nil, err
	}
	c := GetInviteReferralConfig()
	eligible, err := inviterQualified(DB, userId, c)
	if err != nil {
		return nil, err
	}
	ownCode := ""
	if eligible && c.Enabled {
		ownCode, err = ensureInviteCodeForUser(userId)
		if err != nil {
			return nil, err
		}
	}
	binding, reason, err := inviteHistory(DB, userId)
	if err != nil {
		return nil, err
	}
	var inviter, candidate map[string]any
	if binding.Status == "active" {
		u, err := inviteUserProfile(DB, binding.InviterUserId)
		if err != nil {
			return nil, err
		}
		inviter = map[string]any{"name": inviteName(u), "bound_at": binding.BoundAt}
	} else if reason == "" && expiresAt > now {
		if name := InviteCandidate(code, c); name != "" {
			candidate = map[string]any{"code": code, "inviter_name": name, "asset": c.RewardAsset, "expires_at": expiresAt}
		}
	}
	var stats InviteStats
	if err := DB.Model(&ApiduoInviteBinding{}).Where("inviter_user_id = ? AND status = ?", userId, "active").Count(&stats.Confirmed).Error; err != nil {
		return nil, err
	}
	var rewards []InviteSelfReward
	if err := DB.Model(&ApiduoInviteReward{}).Where("beneficiary_user_id = ?", userId).Order("id desc").Find(&rewards).Error; err != nil {
		return nil, err
	}
	ids := make([]int, 0)
	for _, r := range rewards {
		if r.Party == "inviter" {
			ids = append(ids, r.InviteeUserId)
		}
		if r.Kind != "grant" {
			continue
		}
		switch r.Status {
		case "pending":
			stats.Pending++
		case "vested", "available":
			if r.ExpiresAt > now {
				stats.Available++
			}
		case "applied":
			stats.Applied++
		}
	}
	if len(ids) > 0 {
		var users []User
		if err := DB.Select("id", "username", "display_name").Where("id IN ?", ids).Find(&users).Error; err != nil {
			return nil, err
		}
		names := make(map[int]string, len(users))
		for _, u := range users {
			names[u.Id] = inviteName(u)
		}
		for i, r := range rewards {
			if r.Party == "inviter" {
				rewards[i].InviteeName = names[r.InviteeUserId]
			}
		}
	}
	return map[string]any{
		"enabled": c.Enabled, "shadow": c.Shadow, "asset": c.RewardAsset, "code": ownCode,
		"linked": inviter != nil, "inviter": inviter, "candidate": candidate,
		"eligible_to_invite": eligible, "eligible_to_be_invited": reason == "", "ineligible_reason": reason,
		"stats": stats, "rewards": rewards,
		"config": map[string]any{
			"hold_days": c.HoldDays, "activation_window_days": c.ActivationWindowDays,
			"coupon_valid_days": c.CouponValidDays, "credit_valid_days": c.CreditValidDays,
			"cap_fen_per_order": c.CapFenPerOrder, "rate_bp_by_plan": c.RateBPByPlan,
			"cap_fen_by_plan": c.CapFenByPlan, "coupon_face_fen_by_plan": c.CouponFaceFenByPlan,
			"coupon_eligible_plan_ids": c.CouponEligiblePlanIds, "inviter_30d_max_grants": c.Inviter30dMaxGrants,
			"inviter_30d_max_face_fen": c.Inviter30dMaxFaceFen, "providers": c.Providers,
		},
	}, nil
}

func ListInviteRewards(page, size int, status, kind, asset string) ([]ApiduoInviteReward, int64, error) {
	if err := MaterializeDueInviteRewards(common.GetTimestamp()); err != nil {
		return nil, 0, err
	}
	q := DB.Model(&ApiduoInviteReward{}).Where(&ApiduoInviteReward{Status: status, Kind: kind, Asset: asset})
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return nil, 0, err
	}
	var rows []ApiduoInviteReward
	err := q.Order("id desc").Offset((page - 1) * size).Limit(size).Find(&rows).Error
	return rows, count, err
}

func VoidInviteReward(id int) error {
	result := DB.Model(&ApiduoInviteReward{}).
		Where("id = ? AND kind = ? AND status IN ?", id, "grant", []string{"pending", "vested", "available"}).
		Updates(map[string]any{"status": "void", "reason": "admin_void"})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("Only pending or unused rewards can be voided")
	}
	return nil
}
