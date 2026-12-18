package model

import (
	"database/sql"
	"errors"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MySQL 默认可重复读会复用等预算锁之前的快照，漏算刚提交的奖励。
func inviteOrderTxOptions() *sql.TxOptions {
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		return &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	return nil
}

func claimInvitePurchaseTx(tx *gorm.DB, order *SubscriptionOrder, subId int, source string) (bool, error) {
	claim := ApiduoInvitePurchaseClaim{
		UserId: order.UserId, FirstOrderId: order.Id, FirstOrderTradeNo: order.TradeNo,
		FirstSubscriptionId: subId, Source: source, Provider: order.PaymentProvider,
		PaidFen: decimal.NewFromFloat(order.Money).Shift(2).Round(0).IntPart(), ClaimedAt: order.CompleteTime,
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claim)
	if result.Error != nil || result.RowsAffected != 1 {
		return false, result.Error
	}
	// 部分 MySQL 连接启用了 clientFoundRows，重复键的空更新也可能返回 1。
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) && source == "external" {
		var saved ApiduoInvitePurchaseClaim
		if err := tx.First(&saved, order.UserId).Error; err != nil {
			return false, err
		}
		return saved.FirstOrderId == order.Id, nil
	}
	return true, nil
}

func inviteOnBalanceOrderTx(tx *gorm.DB, order *SubscriptionOrder, plan *SubscriptionPlan, sub *UserSubscription) error {
	if !plan.CodingEnabled {
		return nil
	}
	_, err := claimInvitePurchaseTx(tx, order, sub.Id, "balance")
	return err
}

func inviteOnAdminSubscriptionTx(tx *gorm.DB, userId int, sub *UserSubscription) error {
	if !sub.CodingEnabled {
		return nil
	}
	_, err := claimInvitePurchaseTx(tx, &SubscriptionOrder{UserId: userId, CompleteTime: common.GetTimestamp()}, sub.Id, "admin")
	return err
}

func inviteOnOrderSuccessTx(tx *gorm.DB, order *SubscriptionOrder, plan *SubscriptionPlan, sub *UserSubscription) error {
	if !sub.CodingEnabled {
		return nil
	}
	if officialInviteProvider(order.PaymentProvider) {
		if err := inviteApplyCouponTx(tx, order); err != nil {
			return err
		}
	}
	source := "other"
	if order.PaymentMethod == PaymentMethodBalance {
		source = "balance"
	} else if order.Money > 0 {
		source = "external"
	}
	first, err := claimInvitePurchaseTx(tx, order, sub.Id, source)
	if err != nil || !first || source != "external" || !officialInviteProvider(order.PaymentProvider) {
		return err
	}
	var b ApiduoInviteBinding
	if err := tx.Where("invitee_user_id = ? AND status = ?", order.UserId, "active").Limit(1).Find(&b).Error; err != nil || b.Id == 0 {
		return err
	}

	var code ApiduoInviteCode
	if err := lockForUpdate(tx).Where("user_id = ?", b.InviterUserId).Limit(1).Find(&code).Error; err != nil {
		return err
	}
	// 同一活动配置行串行化不同邀请人的日/月预算，锁内重读配置。
	var option Option
	if err := lockForUpdate(tx).Where(commonKeyCol+" = ?", InviteReferralOptionKey).Limit(1).Find(&option).Error; err != nil || option.Value == "" {
		return err
	}
	c := parseInviteConfig(tx, option.Value)
	if !c.Enabled || !slices.Contains(c.Providers, order.PaymentProvider) {
		return nil
	}
	key := strconv.Itoa(plan.Id)
	face, rate := c.CapFenPerOrder, int64(0)
	eligible := ""
	if c.RewardAsset == InviteCoupon {
		face = min(face, c.CouponFaceFenByPlan[key])
		raw, err := common.Marshal(c.CouponEligiblePlanIds)
		if err != nil {
			return err
		}
		eligible = string(raw)
	} else {
		rate = c.RateBPByPlan[key]
		if rate <= 0 {
			return nil
		}
		charge, err := codingPlanCNYChargeTx(tx, plan)
		if err != nil {
			return err
		}
		if !charge.IsPositive() {
			return nil
		}
		if capFen := c.CapFenByPlan[key]; capFen > 0 {
			face = min(face, capFen)
		}
		amount := charge.Shift(2).Mul(decimal.NewFromInt(rate)).Shift(-4).Floor()
		if amount.LessThan(decimal.NewFromInt(face)) {
			face = amount.IntPart()
		}
	}
	if face <= 0 {
		return nil
	}

	now := common.GetTimestamp()
	completed := order.CompleteTime
	if completed == 0 {
		completed = now
	}
	base := ApiduoInviteReward{
		InviterUserId: b.InviterUserId, InviteeUserId: b.InviteeUserId, BindingId: b.Id,
		Kind: "grant", Asset: c.RewardAsset, SourceOrderId: order.Id, SourceTradeNo: order.TradeNo,
		SourceSubscriptionId: sub.Id, SourceCompletedAt: completed, PlanId: plan.Id,
		PaidFen: decimal.NewFromFloat(order.Money).Shift(2).Round(0).IntPart(), RateBP: rate,
		FaceFen: face, Quota: face * inviteQuotaPerFen, EligiblePlanIds: eligible, Status: "pending", Shadow: c.Shadow,
		VestAt: completed + c.HoldDays*inviteDay, CreatedAt: now,
	}
	inviter, invitee := base, base
	inviter.Party, inviter.BeneficiaryUserId = "inviter", b.InviterUserId
	invitee.Party, invitee.BeneficiaryUserId = "invitee", b.InviteeUserId
	user, err := inviteUserProfile(tx, b.InviterUserId)
	if err != nil {
		return err
	}
	ok, err := inviterQualified(tx, b.InviterUserId, c)
	if err != nil {
		return err
	}
	if !ok || user.Status != common.UserStatusEnabled || code.Status != "active" {
		inviter.Status, inviter.Reason = "void", "inviter_unqualified"
	} else {
		var rolling struct{ Grants, Amount int64 }
		if err := tx.Model(&ApiduoInviteReward{}).
			Select("COUNT(*) AS grants, COALESCE(SUM(face_fen),0) AS amount").
			Where("inviter_user_id = ? AND created_at > ? AND kind = ? AND party = ? AND status <> ?",
				b.InviterUserId, now-30*inviteDay, "grant", "inviter", "void").
			Scan(&rolling).Error; err != nil {
			return err
		}
		if rolling.Grants >= c.Inviter30dMaxGrants || rolling.Amount > c.Inviter30dMaxFaceFen-face {
			inviter.Status, inviter.Reason = "void", "month_cap"
		}
	}
	cost := face
	if inviter.Status != "void" {
		cost += face
	}
	allowed, err := inviteBudgetAllowsTx(tx, c, now, cost)
	if err != nil {
		return err
	}
	for _, r := range []*ApiduoInviteReward{&inviter, &invitee} {
		if !allowed {
			r.Status, r.Reason = "void", "budget_cap"
		} else if r.Status != "void" && !r.Shadow {
			if err := r.offsetDebt(tx); err != nil {
				return err
			}
		}
		if err := tx.Create(r).Error; err != nil {
			return err
		}
	}
	return nil
}

func inviteBudgetAllowsTx(tx *gorm.DB, c InviteReferralConfig, now, cost int64) (bool, error) {
	bj := time.Unix(now, 0).In(time.FixedZone("CST", 8*3600))
	day := time.Date(bj.Year(), bj.Month(), bj.Day(), 0, 0, 0, 0, bj.Location()).Unix()
	month := time.Date(bj.Year(), bj.Month(), 1, 0, 0, 0, 0, bj.Location()).Unix()
	var spent struct{ Daily, Monthly int64 }
	if err := tx.Model(&ApiduoInviteReward{}).
		Select("COALESCE(SUM(CASE WHEN created_at >= ? THEN face_fen ELSE 0 END),0) AS daily, COALESCE(SUM(face_fen),0) AS monthly", day).
		Where("kind = ? AND status <> ? AND created_at >= ?", "grant", "void", month).Scan(&spent).Error; err != nil {
		return false, err
	}
	if spent.Daily > c.DailyGlobalFaceCapFen-cost {
		return false, nil
	}
	var revenue decimal.Decimal
	if err := tx.Model(&SubscriptionOrder{}).
		Select("COALESCE(SUM(ROUND(money * 100)),0)").
		Where("status = ? AND payment_provider IN ? AND complete_time >= ?",
			common.TopUpStatusSuccess, []string{PaymentProviderAlipay, PaymentProviderWechatPay}, month).Row().
		Scan(&revenue); err != nil {
		return false, err
	}
	budget := revenue.Mul(decimal.NewFromInt(c.MonthlyBudgetBP)).Shift(-4).Floor()
	return decimal.NewFromInt(spent.Monthly).Add(decimal.NewFromInt(cost)).LessThanOrEqual(budget), nil
}

func consumeInviteDebtTx(tx *gorm.DB, beneficiaryId int, asset string, faceFen, quota *int64) error {
	var debts []ApiduoInviteReward
	if err := lockForUpdate(tx).
		Where("beneficiary_user_id = ? AND asset = ? AND kind = ? AND status = ?", beneficiaryId, asset, "clawback", "vested").
		Order("id asc").Find(&debts).Error; err != nil {
		return err
	}
	for i := range debts {
		if *faceFen <= 0 {
			break
		}
		d := &debts[i]
		if d.FaceFen >= 0 || d.Quota > 0 || d.FaceFen == math.MinInt64 || d.Quota == math.MinInt64 {
			return errors.New("Invalid invite clawback balance")
		}
		paid := min(*faceFen, -d.FaceFen)
		paidQuota := min(*quota, -d.Quota, paid*inviteQuotaPerFen)
		*faceFen -= paid
		*quota -= paidQuota
		d.FaceFen += paid
		d.Quota += paidQuota
		if d.FaceFen == 0 {
			d.Status, d.AppliedAt = "applied", common.GetTimestamp()
		}
		if err := tx.Save(d).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *ApiduoInviteReward) offsetDebt(tx *gorm.DB) error {
	if err := consumeInviteDebtTx(tx, r.BeneficiaryUserId, r.Asset, &r.FaceFen, &r.Quota); err != nil {
		return err
	}
	if r.FaceFen <= 0 || r.Asset == InviteQuota && r.Quota <= 0 {
		r.Status, r.Reason = "void", "clawed_back"
	}
	return nil
}

func inviteOnSubscriptionCancelledTx(tx *gorm.DB, sub *UserSubscription) error {
	if !sub.CodingEnabled {
		return nil
	}
	var grants []ApiduoInviteReward
	if err := tx.Where("source_subscription_id = ? AND kind = ? AND status IN ?",
		sub.Id, "grant", []string{"pending", "vested", "available", "reserved", "applied"}).
		Order("id asc").Find(&grants).Error; err != nil {
		return err
	}
	for _, initial := range grants {
		// 与支付回调同序，预占时先锁订单再复查券。
		var order SubscriptionOrder
		if initial.Status == "reserved" {
			if err := lockForUpdate(tx).Where("trade_no = ?", initial.ReservedOrderId).First(&order).Error; err != nil {
				return err
			}
		}
		var r ApiduoInviteReward
		if err := lockForUpdate(tx).First(&r, initial.Id).Error; err != nil {
			return err
		}
		if r.Status == "reserved" {
			if r.ReservedOrderId != order.TradeNo || !officialInviteProvider(order.PaymentProvider) {
				return errors.New("Coupon reservation changed, retry cancellation")
			}
			if order.Status == common.TopUpStatusSuccess {
				if err := inviteApplyCouponTx(tx, &order); err != nil {
					return err
				}
				r.Status = "applied"
			} else if order.Status == common.TopUpStatusPending {
				order.Status, order.CompleteTime = common.TopUpStatusExpired, common.GetTimestamp()
				if err := tx.Save(&order).Error; err != nil {
					return err
				}
			}
			r.ReservedOrderId, r.ReservedUntil = "", 0
		}
		switch r.Status {
		case "pending", "vested", "available", "reserved":
			r.Status, r.Reason = "void", "subscription_cancelled"
			if err := tx.Save(&r).Error; err != nil {
				return err
			}
		case "applied":
			debt := ApiduoInviteReward{
				InviterUserId: r.InviterUserId, InviteeUserId: r.InviteeUserId, BeneficiaryUserId: r.BeneficiaryUserId,
				BindingId: r.BindingId, Party: r.Party, Kind: "clawback", Asset: r.Asset,
				SourceOrderId: r.SourceOrderId, SourceTradeNo: r.SourceTradeNo, SourceSubscriptionId: r.SourceSubscriptionId,
				SourceCompletedAt: r.SourceCompletedAt, PlanId: r.PlanId, FaceFen: -r.FaceFen, Quota: -r.Quota,
				Status: "vested", Reason: "subscription_cancelled",
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&debt).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func MaterializeDueInviteRewards(now int64) error {
	if err := DB.Model(&ApiduoInviteReward{}).
		Where("kind = ? AND status IN ? AND expires_at > 0 AND expires_at <= ?", "grant", []string{"available", "vested"}, now).
		Update("status", "expired").Error; err != nil {
		return err
	}
	var due []ApiduoInviteReward
	if err := DB.Select("id", "source_subscription_id").
		Where("kind = ? AND status = ? AND vest_at <= ?", "grant", "pending", now).
		Order("id asc").Limit(200).Find(&due).Error; err != nil {
		return err
	}
	if len(due) == 0 {
		return nil
	}
	c := GetInviteReferralConfig()
	for _, item := range due {
		err := DB.Transaction(func(tx *gorm.DB) error {
			var sub UserSubscription
			if err := lockForUpdate(tx).Select("id", "status").Where("id = ?", item.SourceSubscriptionId).Limit(1).Find(&sub).Error; err != nil {
				return err
			}
			var r ApiduoInviteReward
			if err := lockForUpdate(tx).First(&r, item.Id).Error; err != nil {
				return err
			}
			if r.Status != "pending" || r.VestAt > now {
				return nil
			}
			switch {
			case r.Shadow:
				r.Status, r.Reason = "void", "shadow_mode"
			case sub.Id == 0 || sub.Status == "cancelled":
				r.Status, r.Reason = "void", "subscription_cancelled"
			default:
				deadline := r.SourceCompletedAt + c.ActivationWindowDays*inviteDay
				var net int64
				if err := tx.Model(&CodingPlanReservation{}).
					Select("COALESCE(SUM(settled_quota),0)").
					Where("user_subscription_id = ? AND status = ? AND reserved_at > 0 AND reserved_at >= ? AND reserved_at <= ?",
						sub.Id, "settled", r.SourceCompletedAt, deadline).Row().
					Scan(&net); err != nil {
					return err
				}
				if net <= 0 {
					if now < deadline {
						return nil
					}
					r.Status, r.Reason = "void", "not_activated"
				} else {
					if err := r.offsetDebt(tx); err != nil {
						return err
					}
					if r.Status != "void" {
						r.Status, r.ExpiresAt = "vested", now+c.CreditValidDays*inviteDay
						if r.Asset == InviteCoupon {
							r.Status, r.ExpiresAt = "available", now+c.CouponValidDays*inviteDay
						}
					}
				}
			}
			return tx.Save(&r).Error
		})
		if err != nil {
			common.SysError(common.LogText("failed to materialize invite reward %d: %v", item.Id, err))
		}
	}
	return nil
}

type InviteClaimResult struct {
	AppliedCount   int   `json:"applied_count"`
	AppliedQuota   int64 `json:"applied_quota"`
	AppliedFaceFen int64 `json:"applied_face_fen"`
}

func InviteClaimQuota(userId int) (InviteClaimResult, error) {
	var result InviteClaimResult
	now := common.GetTimestamp()
	if err := MaterializeDueInviteRewards(now); err != nil {
		return result, err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Select("id").First(&User{}, userId).Error; err != nil {
			return err
		}
		var sub UserSubscription
		if err := lockForUpdate(tx).
			Where("user_id = ? AND status = ? AND end_time > ? AND coding_enabled = ?", userId, "active", common.GetTimestamp(), true).
			Order("end_time asc, id asc").Limit(1).Find(&sub).Error; err != nil {
			return err
		}
		var err error
		result, err = inviteApplyHeldQuotaCreditsTx(tx, userId, &sub)
		return err
	})
	if err != nil {
		return InviteClaimResult{}, err
	}
	return result, nil
}

func inviteApplyHeldQuotaCreditsTx(tx *gorm.DB, userId int, sub *UserSubscription) (InviteClaimResult, error) {
	var result InviteClaimResult
	if sub.Id != 0 && !sub.CodingEnabled {
		return result, nil
	}
	now := common.GetTimestamp()
	var grants []ApiduoInviteReward
	if err := lockForUpdate(tx).
		Where("beneficiary_user_id = ? AND asset = ? AND kind = ? AND status = ? AND expires_at > ?",
			userId, InviteQuota, "grant", "vested", now).
		Order("id asc").Find(&grants).Error; err != nil {
		return result, err
	}
	for i := range grants {
		r := &grants[i]
		if err := r.offsetDebt(tx); err != nil {
			return result, err
		}
		if r.Status != "void" && sub.Id != 0 && sub.EndTime > now {
			if sub.AmountTotal > math.MaxInt64-r.Quota || result.AppliedQuota > math.MaxInt64-r.Quota {
				return result, errors.New("Subscription quota limit exceeded")
			}
			sub.AmountTotal += r.Quota
			result.AppliedCount++
			result.AppliedQuota += r.Quota
			result.AppliedFaceFen += r.FaceFen
			r.Status, r.AppliedSubscriptionId, r.AppliedAt = "applied", sub.Id, now
		}
		if err := tx.Save(r).Error; err != nil {
			return result, err
		}
	}
	if result.AppliedCount > 0 {
		return result, tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_total", sub.AmountTotal).Error
	}
	return result, nil
}
