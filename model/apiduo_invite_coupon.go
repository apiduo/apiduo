package model

import (
	"errors"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const inviteReservationTTL = 30 * 60

var (
	ErrInviteCouponUnavailable = errors.New("Coupon has expired or is unavailable")
	ErrInviteCouponPlan        = errors.New("Coupon is not applicable to this plan")
)

type InviteCouponView struct {
	Id              int   `json:"id"`
	FaceFen         int64 `json:"face_fen"`
	ExpiresAt       int64 `json:"expires_at"`
	EligiblePlanIds []int `json:"eligible_plan_ids"`
}

func InviteAvailableCoupons(userId, planId int) ([]InviteCouponView, error) {
	now := common.GetTimestamp()
	if err := MaterializeDueInviteRewards(now); err != nil {
		return nil, err
	}
	var rows []ApiduoInviteReward
	if err := DB.Where("beneficiary_user_id = ? AND kind = ? AND asset = ? AND status = ? AND expires_at > ?",
		userId, "grant", InviteCoupon, "available", now).
		Order("expires_at asc, id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	coupons := make([]InviteCouponView, 0, len(rows))
	for _, r := range rows {
		var plans []int
		if common.UnmarshalJsonStr(r.EligiblePlanIds, &plans) != nil || len(plans) == 0 || planId > 0 && !slices.Contains(plans, planId) {
			continue
		}
		coupons = append(coupons, InviteCouponView{Id: r.Id, FaceFen: r.FaceFen, ExpiresAt: r.ExpiresAt, EligiblePlanIds: plans})
	}
	return coupons, nil
}

type InviteQuote struct {
	ListFen     int64 `json:"list_fen"`
	DiscountFen int64 `json:"discount_fen"`
	PayableFen  int64 `json:"payable_fen"`
	CouponId    int   `json:"coupon_id"`
}

func quoteInvitePlan(db *gorm.DB, plan *SubscriptionPlan, userId int, couponId *int, reserve bool) (InviteQuote, error) {
	var quote InviteQuote
	if !plan.Enabled || !plan.CodingEnabled || !isCodingPlanEnabledTx(db) {
		return quote, ErrInviteCouponPlan
	}
	if err := validateCodingPlanConfigTx(db, plan); err != nil {
		return quote, err
	}
	price, err := codingPlanCNYChargeTx(db, plan)
	if err != nil {
		return quote, err
	}
	quote.ListFen = price.Shift(2).IntPart()
	if quote.ListFen <= 0 {
		return quote, ErrInviteCouponPlan
	}
	quote.PayableFen = quote.ListFen
	if couponId == nil {
		return quote, nil
	}
	if *couponId <= 0 {
		return quote, ErrInviteCouponUnavailable
	}
	if reserve {
		db = lockForUpdate(db)
	}
	var r ApiduoInviteReward
	if err := db.Where("id = ? AND beneficiary_user_id = ? AND kind = ? AND asset = ? AND status = ? AND expires_at > ?",
		*couponId, userId, "grant", InviteCoupon, "available", common.GetTimestamp()).
		Limit(1).Find(&r).Error; err != nil {
		return quote, err
	}
	if r.Id == 0 {
		return quote, ErrInviteCouponUnavailable
	}
	var eligible []int
	if common.UnmarshalJsonStr(r.EligiblePlanIds, &eligible) != nil || !slices.Contains(eligible, plan.Id) || r.FaceFen <= 0 || r.FaceFen >= quote.ListFen {
		return quote, ErrInviteCouponPlan
	}
	quote.CouponId, quote.DiscountFen, quote.PayableFen = r.Id, r.FaceFen, quote.ListFen-r.FaceFen
	return quote, nil
}

func QuoteInviteCoupon(userId, planId int, couponId *int) (InviteQuote, error) {
	if err := MaterializeDueInviteRewards(common.GetTimestamp()); err != nil {
		return InviteQuote{}, err
	}
	var plan SubscriptionPlan
	if planId <= 0 || DB.First(&plan, planId).Error != nil {
		return InviteQuote{}, ErrInviteCouponPlan
	}
	return quoteInvitePlan(DB, &plan, userId, couponId, false)
}

func InsertOfficialSubscriptionOrderWithCoupon(order *SubscriptionOrder, plan *SubscriptionPlan, userId, couponId int, chargeFen int64) (decimal.Decimal, error) {
	if order == nil || plan == nil || userId <= 0 || order.UserId != userId || plan.Id <= 0 || plan.Id != order.PlanId ||
		order.Status != common.TopUpStatusPending || order.TradeNo == "" ||
		!officialInviteProvider(order.PaymentProvider) || order.PaymentMethod == PaymentMethodBalance {
		return decimal.Zero, ErrInviteCouponPlan
	}
	var money decimal.Decimal
	err := DB.Transaction(func(tx *gorm.DB) error {
		var locked SubscriptionPlan
		if err := lockForUpdate(tx).First(&locked, plan.Id).Error; err != nil {
			return err
		}
		quote, err := quoteInvitePlan(tx, &locked, userId, &couponId, true)
		if err != nil {
			return err
		}
		if chargeFen != quote.ListFen {
			return ErrInviteCouponPlan
		}
		money = decimal.NewFromInt(quote.PayableFen).Shift(-2)
		order.Money = money.InexactFloat64()
		order.PlanSnapshot = EncodeSubscriptionPlanSnapshot(&locked)
		if order.PlanSnapshot == "" {
			return ErrInviteCouponPlan
		}
		now := common.GetTimestamp()
		if order.CreateTime == 0 {
			order.CreateTime = now
		}
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		result := tx.Model(&ApiduoInviteReward{}).Where("id = ? AND status = ? AND expires_at > ?", couponId, "available", now).Updates(map[string]any{
			"status": "reserved", "reserved_order_id": order.TradeNo, "reserved_until": now + inviteReservationTTL,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInviteCouponUnavailable
		}
		return nil
	})
	return money, err
}

func reservedInviteCoupon(tx *gorm.DB, tradeNo string) *gorm.DB {
	return tx.Model(&ApiduoInviteReward{}).
		Where("reserved_order_id = ? AND kind = ? AND asset = ? AND status = ?", tradeNo, "grant", InviteCoupon, "reserved")
}

func inviteApplyCouponTx(tx *gorm.DB, order *SubscriptionOrder) error {
	return reservedInviteCoupon(tx, order.TradeNo).Updates(map[string]any{
		"status": "applied", "applied_order_id": order.Id, "applied_at": common.GetTimestamp(),
		"reserved_order_id": "", "reserved_until": 0,
	}).Error
}

func inviteReleaseCouponForOrderTx(tx *gorm.DB, order *SubscriptionOrder) error {
	if !officialInviteProvider(order.PaymentProvider) {
		return nil
	}
	return reservedInviteCoupon(tx, order.TradeNo).Updates(map[string]any{
		"status":            gorm.Expr("CASE WHEN expires_at <= ? THEN ? ELSE ? END", common.GetTimestamp(), "expired", "available"),
		"reserved_order_id": "", "reserved_until": 0,
	}).Error
}

func DueInviteCouponReservations(now int64) ([]string, error) {
	var trades []string
	err := DB.Model(&ApiduoInviteReward{}).
		Where("kind = ? AND asset = ? AND status = ? AND reserved_until <= ?", "grant", InviteCoupon, "reserved", now).
		Order("reserved_until asc, id asc").Limit(100).Pluck("reserved_order_id", &trades).Error
	return trades, err
}

func RecheckInviteCouponReservation(tradeNo string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var order SubscriptionOrder
		if err := lockForUpdate(tx).Where("trade_no = ?", tradeNo).First(&order).Error; err != nil {
			return err
		}
		switch order.Status {
		case common.TopUpStatusSuccess:
			return inviteApplyCouponTx(tx, &order)
		case common.TopUpStatusPending:
			return reservedInviteCoupon(tx, tradeNo).Update("reserved_until", common.GetTimestamp()+inviteReservationTTL).Error
		default:
			return inviteReleaseCouponForOrderTx(tx, &order)
		}
	})
}
