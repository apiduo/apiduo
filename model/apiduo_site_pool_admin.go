package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var (
	ErrSitePoolInvalidAdjustInput = errors.New("invalid pool quota adjustment input")
	ErrSitePoolRevisionConflict   = errors.New("pool quota changed since read; refresh and retry")
)

// SitePoolQuotaAdjustment records every manual or order-scoped credit deduction against a merged site pool.
// Keeping an append-only ledger with a unique IdempotencyKey prevents double-deduction on retries.
type SitePoolQuotaAdjustment struct {
	ID                 int64  `json:"id" gorm:"primaryKey"`
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"not null;index:idx_spqa_sub_created,priority:1"`
	UserId             int    `json:"user_id" gorm:"not null;index"`
	SiteKey            string `json:"site_key" gorm:"type:varchar(64);not null;index"`
	PoolKind           string `json:"pool_kind" gorm:"type:varchar(16);not null"`
	OperatorUserId     int    `json:"operator_user_id" gorm:"not null;default:0"`
	DeltaQuota         int64  `json:"delta_quota" gorm:"type:bigint;not null"` // negative = deducted from amount_total
	PrevAmountTotal    int64  `json:"prev_amount_total" gorm:"type:bigint;not null"`
	NewAmountTotal     int64  `json:"new_amount_total" gorm:"type:bigint;not null"`
	AmountUsed         int64  `json:"amount_used" gorm:"type:bigint;not null"`
	IdempotencyKey     string `json:"idempotency_key" gorm:"type:varchar(128);not null;uniqueIndex"`
	OrderId            string `json:"order_id" gorm:"type:varchar(255);not null;default:''"`
	Reason             string `json:"reason" gorm:"type:varchar(255);not null;default:''"`
	CreatedAt          int64  `json:"created_at" gorm:"index:idx_spqa_sub_created,priority:2"`
}

func (SitePoolQuotaAdjustment) TableName() string { return "apiduo_site_pool_quota_adjustments" }

func EnsureSitePoolQuotaAdjustmentTable() error {
	if DB == nil {
		return nil
	}
	return DB.AutoMigrate(&SitePoolQuotaAdjustment{})
}

// SitePoolAdjustSummary describes how much of a pool's total can safely be deducted.
type SitePoolAdjustSummary struct {
	SubscriptionId   int    `json:"subscription_id"`
	UserId           int    `json:"user_id"`
	SiteKey          string `json:"site_key"`
	PoolKind         string `json:"pool_kind"`
	Status           string `json:"status"`
	EndTime          int64  `json:"end_time"`
	QuotaPerCredit   int64  `json:"quota_per_credit"`
	AmountTotal      int64  `json:"amount_total"`
	AmountUsed       int64  `json:"amount_used"`
	InflightReserved int64  `json:"inflight_reserved"`
	MinSafeTotal     int64  `json:"min_safe_total"`       // floor for amount_total so in-flight settlements never fail
	RemainingQuota   int64  `json:"remaining_quota"`      // amount_total - amount_used
	MaxDeductible    int64  `json:"max_deductible_quota"` // amount_total - min_safe_total (clamped >= 0)
	CancelProtected  bool   `json:"cancel_protected"`     // whole-pool invalidate needs explicit scope=entire_pool
}

func inflightReservedQuotaTx(tx *gorm.DB, subId int) int64 {
	var sum struct{ S int64 }
	_ = tx.Model(&CodingPlanReservation{}).
		Select("COALESCE(SUM(reserved_quota), 0) AS s").
		Where("user_subscription_id = ? AND settled_at = 0 AND ((status = ? AND settlement_pending = ?) OR (status = ? AND settlement_delta < ?))",
			subId, CodingReservationStatusReserved, false, CodingReservationStatusRefunded, 0).
		Scan(&sum).Error
	return max(sum.S, 0)
}

func buildSitePoolAdjustSummaryTx(tx *gorm.DB, sub *UserSubscription, poolKind string) SitePoolAdjustSummary {
	// AmountUsed already includes reserved (pre-consumed) quota. Max deductible is exact remaining credits
	// (amount_total - amount_used). At write time, hitting exactly 0 lands on 1 quota so Gate never treats
	// amount_total == 0 ("unlimited" sentinel) as true.
	inflight := inflightReservedQuotaTx(tx, sub.Id)
	floorTotal := max(sub.AmountUsed, 0)
	maxDed := max(sub.AmountTotal-floorTotal, 0)
	return SitePoolAdjustSummary{
		SubscriptionId:   sub.Id,
		UserId:           sub.UserId,
		SiteKey:          sub.SiteKey,
		PoolKind:         poolKind,
		Status:           sub.Status,
		EndTime:          sub.EndTime,
		QuotaPerCredit:   sub.QuotaPerCredit,
		AmountTotal:      sub.AmountTotal,
		AmountUsed:       sub.AmountUsed,
		InflightReserved: inflight,
		MinSafeTotal:     floorTotal,
		RemainingQuota:   max(sub.AmountTotal-sub.AmountUsed, 0),
		MaxDeductible:    maxDed,
		CancelProtected:  strings.TrimSpace(sub.SiteKey) != "",
	}
}

func GetSitePoolAdjustSummary(subId int) (*SitePoolAdjustSummary, error) {
	if subId <= 0 || DB == nil {
		return nil, errors.New("invalid subscription id")
	}
	if err := EnsureSitePoolQuotaAdjustmentTable(); err != nil {
		return nil, err
	}
	var sub UserSubscription
	if err := DB.Where("id = ?", subId).First(&sub).Error; err != nil {
		return nil, err
	}
	pk := PoolKindOfSubscription(sub.Id)
	if pk == "" && strings.TrimSpace(sub.SiteKey) != "" {
		pk = CreditPoolKindTopup
	}
	s := buildSitePoolAdjustSummaryTx(DB, &sub, pk)
	return &s, nil
}

type SitePoolAdjustInput struct {
	UserSubscriptionId int
	OperatorUserId     int
	// Either DeductCredits (>0 credits, multiplied by pool Q) or DeductQuota (raw quota >0) must be provided.
	DeductCredits    float64
	DeductQuota      int64
	ExpectedTotal    *int64 // optimistic lock on current amount_total
	IdempotencyKey   string
	OrderId          string
	Reason           string
	ExpectedOperator int
}

func (in *SitePoolAdjustInput) normalizedDelta(sub *UserSubscription) (int64, error) {
	if sub == nil {
		return 0, ErrSitePoolInvalidAdjustInput
	}
	if in.DeductCredits > 0 {
		q := sub.QuotaPerCredit
		if q <= 0 {
			q = siteQuotaPerCreditForPlan(sub.SiteKey)
		}
		if q <= 0 {
			return 0, errors.New("pool quota_per_credit is invalid")
		}
		raw := int64(in.DeductCredits*float64(q) + 0.5)
		if raw <= 0 {
			return 0, ErrSitePoolInvalidAdjustInput
		}
		return raw, nil
	}
	if in.DeductQuota > 0 {
		return in.DeductQuota, nil
	}
	return 0, ErrSitePoolInvalidAdjustInput
}

// AdjustSitePoolQuota deducts (delta>0) or credits (delta<0, for refund restore if needed) a pool's amount_total
// safely inside a transaction, preserving AmountUsed and in-flight reserved quota.
func AdjustSitePoolQuota(ctx context.Context, in SitePoolAdjustInput) (*SitePoolAdjustSummary, *SitePoolQuotaAdjustment, error) {
	if in.UserSubscriptionId <= 0 || DB == nil {
		return nil, nil, ErrSitePoolInvalidAdjustInput
	}
	if err := EnsureSitePoolQuotaAdjustmentTable(); err != nil {
		return nil, nil, err
	}
	key := strings.TrimSpace(in.IdempotencyKey)
	if key == "" {
		return nil, nil, errors.New("idempotency_key is required for pool quota adjustment")
	}
	if len(key) > 128 {
		return nil, nil, errors.New("idempotency_key exceeds 128 chars")
	}
	reason := strings.TrimSpace(in.Reason)
	runes := []rune(reason)
	if len(runes) > 200 {
		reason = string(runes[:200])
	}
	var summary *SitePoolAdjustSummary
	var record *SitePoolQuotaAdjustment

	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", in.UserSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		pk := poolKindOfSubscriptionTx(tx, &sub)
		if strings.TrimSpace(sub.SiteKey) == "" {
			return errors.New("only independent site credit pools support quota adjustment")
		}

		// Idempotency check after row lock so two concurrent calls with same key serialize on the pool row.
		if key != "" {
			var existing SitePoolQuotaAdjustment
			qErr := tx.Where("idempotency_key = ?", key).First(&existing).Error
			if qErr == nil {
				if existing.UserSubscriptionId != sub.Id {
					return errors.New("idempotency_key already used on another pool")
				}
				s := buildSitePoolAdjustSummaryTx(tx, &sub, pk)
				summary = &s
				r := existing
				record = &r
				return nil
			}
			if !errors.Is(qErr, gorm.ErrRecordNotFound) {
				return qErr
			}
		}

		if in.ExpectedTotal != nil && sub.AmountTotal != *in.ExpectedTotal {
			return ErrSitePoolRevisionConflict
		}
		if sub.Status != "active" {
			return errors.New("pool is not active")
		}
		delta, err := in.normalizedDelta(&sub)
		if err != nil {
			return err
		}

		sBefore := buildSitePoolAdjustSummaryTx(tx, &sub, pk)
		// Never allow amount_total to drop below used + inflight reserved (or below 1).
		newTotal := sub.AmountTotal - delta
		if newTotal < sBefore.MinSafeTotal {
			return &SitePoolAdjustInsufficientError{MaxDeductible: sBefore.MaxDeductible, Requested: delta}
		}
		if sub.AmountTotal > 0 && newTotal <= 0 {
			newTotal = 1
		}

		now := common.GetTimestamp()
		if err := tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).
			Updates(map[string]any{"amount_total": newTotal, "updated_at": now}).Error; err != nil {
			return err
		}
		// Refresh balance reminder latches if the ratio moves above threshold
		_ = tx.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", sub.Id).
			Updates(map[string]any{"updated_at": now}).Error

		// Audit the ACTUAL change applied to amount_total (may differ from requested delta
		// when the >=1 floor guard clamps the deduction to avoid the amount_total=0 sentinel).
		actualDelta := newTotal - sub.AmountTotal
		rec := SitePoolQuotaAdjustment{
			UserSubscriptionId: sub.Id, UserId: sub.UserId, SiteKey: sub.SiteKey, PoolKind: pk,
			OperatorUserId: in.OperatorUserId, DeltaQuota: actualDelta,
			PrevAmountTotal: sub.AmountTotal, NewAmountTotal: newTotal, AmountUsed: sub.AmountUsed,
			IdempotencyKey: key, OrderId: strings.TrimSpace(in.OrderId), Reason: reason, CreatedAt: now,
		}
		if err := tx.Create(&rec).Error; err != nil {
			return err
		}
		if err := insertSitePoolGrantTx(tx, &SitePoolGrant{
			UserSubscriptionId: sub.Id, UserId: sub.UserId, SiteKey: sub.SiteKey, PoolKind: pk,
			PlanId: sub.PlanId, EventKind: "admin_adjust", EventKey: "admin_adjust:" + key,
			RequestedDeltaQuota: -delta, DeltaQuota: actualDelta,
			PrevAmountTotal: sub.AmountTotal, NewAmountTotal: newTotal,
			PrevEndTime: sub.EndTime, NewEndTime: sub.EndTime,
			SnapshotJson: buildSitePoolGrantSnapshotJSON(&sub, pk), CreatedAt: now,
		}); err != nil {
			return err
		}
		sub.AmountTotal = newTotal
		sAfter := buildSitePoolAdjustSummaryTx(tx, &sub, pk)
		summary = &sAfter
		record = &rec
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return summary, record, nil
}

type SitePoolAdjustInsufficientError struct {
	MaxDeductible int64
	Requested     int64
}

func (e *SitePoolAdjustInsufficientError) Error() string {
	return "deduction exceeds safe deductible pool balance"
}
