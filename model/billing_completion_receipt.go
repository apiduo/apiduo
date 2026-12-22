package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

var ErrBillingStatementRetired = common.NewMessage("The billing statement archive has expired.")
var ErrBillingPendingDelivery = errors.New("billing statement has pending log delivery")

const BillingStatusRetired = "retired"

// 只保留用户、账期和签发证据，不保留用户名、请求明细或下载入口。
type BillingCompletionReceipt struct {
	Id          int    `gorm:"primaryKey"`
	Period      string `gorm:"type:varchar(7);not null;uniqueIndex:idx_billing_receipt_period_user,priority:1"`
	UserId      int    `gorm:"not null;uniqueIndex:idx_billing_receipt_period_user,priority:2"`
	StatementId int    `gorm:"not null"`
	Status      string `gorm:"type:varchar(16);not null"`
	IssuedAt    int64  `gorm:"not null"`
	RetiredAt   int64  `gorm:"not null"`
	TotalQuota  int64  `gorm:"not null"`
}

func BillingStatementRetired(ctx context.Context, period string, userID int) (bool, error) {
	var count int64
	err := DB.WithContext(ctx).Model(&BillingCompletionReceipt{}).Where("period = ? AND user_id = ? AND status IN ?", period, userID, []string{BillingStatusIssued, BillingStatusPaid}).Count(&count).Error
	return count > 0, err
}

func CompletedBillingUsers(ctx context.Context, period string) (map[int]bool, error) {
	db := DB.WithContext(ctx)
	var archived []int
	if err := db.Model(&BillingCompletionReceipt{}).Where("period = ? AND status IN ?", period, []string{BillingStatusIssued, BillingStatusPaid}).Pluck("user_id", &archived).Error; err != nil {
		return nil, err
	}
	var live []BillingStatement
	if err := db.Where("period = ?", period).Find(&live).Error; err != nil {
		return nil, err
	}
	if err := verifyBillingLines(db, live); err != nil {
		return nil, err
	}
	complete := make(map[int]bool, len(archived)+len(live))
	for _, id := range archived {
		complete[id] = true
	}
	for _, head := range live {
		complete[head.UserId] = head.IsIssued()
	}
	return complete, nil
}

func RetireBillingStatements(ctx context.Context, ids []int, cutoff string) (int64, int64, error) {
	var exports, lines int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var heads []BillingStatement
		if err := lockForUpdate(tx).Where("id IN ? AND period < ? AND status <> ?", ids, cutoff, BillingStatusBuilding).Find(&heads).Error; err != nil {
			return err
		}
		if len(heads) != len(ids) {
			return errors.New("billing statements changed during retirement")
		}
		if err := checkRetirementPending(tx, heads); err != nil {
			return err
		}
		if err := verifyBillingLines(tx, heads); err != nil {
			return err
		}
		now := time.Now().Unix()
		receipts := make([]BillingCompletionReceipt, 0, len(heads))
		for _, h := range heads {
			if !h.IsIssued() {
				continue
			}
			receipts = append(receipts, BillingCompletionReceipt{Period: h.Period, UserId: h.UserId, StatementId: h.Id, Status: h.Status, IssuedAt: h.IssuedAt, RetiredAt: now, TotalQuota: h.TotalQuota})
		}
		if len(receipts) > 0 {
			if err := tx.CreateInBatches(receipts, 100).Error; err != nil {
				return err
			}
		}
		removed := tx.Where("statement_id IN ?", ids).Delete(&BillingStatementExport{})
		if removed.Error != nil {
			return removed.Error
		}
		exports = removed.RowsAffected
		removed = tx.Where("statement_id IN ?", ids).Delete(&BillingStatementLine{})
		if removed.Error != nil {
			return removed.Error
		}
		lines = removed.RowsAffected
		removed = tx.Where("id IN ?", ids).Delete(&BillingStatement{})
		if removed.Error != nil {
			return removed.Error
		}
		if removed.RowsAffected != int64(len(ids)) {
			return errors.New("incomplete billing statement retirement")
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return exports, lines, nil
}

// 历史 issued 头可能在明细之前提交。按账单聚合，避免逐用户扫描和依赖头部状态。
func verifyBillingLines(tx *gorm.DB, heads []BillingStatement) error {
	type summary struct {
		StatementId                        int
		MinUser, MaxUser                   int
		Earliest, Latest                   int64
		Rows                               int64 `gorm:"column:rows_total"`
		Requests, Errors, Refunds, Invalid int64
		TotalQuota                         int64
	}
	for len(heads) > 0 {
		batch := heads[:min(len(heads), 200)]
		heads = heads[len(batch):]
		ids := make([]int, 0, len(batch))
		for _, h := range batch {
			if h.IsIssued() {
				ids = append(ids, h.Id)
			}
		}
		if len(ids) == 0 {
			continue
		}
		var totals []summary
		err := tx.Model(&BillingStatementLine{}).Select(`statement_id, MIN(user_id) AS min_user, MAX(user_id) AS max_user,
 MIN(created_at) AS earliest, MAX(created_at) AS latest, COUNT(*) AS rows_total,
 SUM(CASE WHEN type IN (?,?) THEN 1 ELSE 0 END) AS requests,
 SUM(CASE WHEN type=? THEN 1 ELSE 0 END) AS errors,
 SUM(CASE WHEN type=? THEN 1 ELSE 0 END) AS refunds,
 SUM(CASE WHEN user_id IS NULL OR created_at IS NULL OR quota IS NULL OR (type=? AND quota<0) OR (type=? AND quota>0) THEN 1 ELSE 0 END) AS invalid,
 SUM(CASE WHEN type=? THEN 0 ELSE quota END) AS total_quota`,
			LogTypeConsume, LogTypeError, LogTypeError, LogTypeRefund, LogTypeConsume, LogTypeRefund, LogTypeError).
			Where("statement_id IN ?", ids).Group("statement_id").Scan(&totals).Error
		if err != nil {
			return err
		}
		byID := make(map[int]summary, len(totals))
		for _, s := range totals {
			byID[s.StatementId] = s
		}
		for _, h := range batch {
			if !h.IsIssued() {
				continue
			}
			s := byID[h.Id]
			first, err := time.ParseInLocation("2006-01", h.Period, time.FixedZone("CST", 8*3600))
			if err != nil || s.Rows == 0 || s.Invalid != 0 || s.MinUser != h.UserId || s.MaxUser != h.UserId || s.Earliest < first.Unix() || s.Latest >= first.AddDate(0, 1, 0).Unix() ||
				s.Requests != int64(h.Requests) || s.Errors != int64(h.Errors) || s.Refunds != int64(h.Refunds) || s.Rows != s.Requests+s.Refunds || s.Requests+s.Refunds <= s.Errors || s.TotalQuota != h.TotalQuota {
				common.SysError(common.LogText("Billing statement %d for %s is incomplete or inconsistent", h.Id, h.Period))
				return common.NewMessage("Billing is incomplete for {{period}}.", map[string]any{"period": h.Period})
			}
		}
	}
	return nil
}

func checkRetirementPending(tx *gorm.DB, heads []BillingStatement) error {
	type key struct {
		period string
		user   int
	}
	affected := make(map[key]bool, len(heads))
	for _, h := range heads {
		affected[key{h.Period, h.UserId}] = true
	}
	rows, err := tx.Model(&TaskBillingLogOutbox{}).Where("delivered_at = 0").Select("payload").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	zone := time.FixedZone("CST", 8*3600)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var p taskBillingPayload
		if err := common.UnmarshalJsonStr(raw, &p); err != nil {
			return errors.New("invalid pending billing payload")
		}
		for _, event := range []*Log{&p.Delta, p.Fallback} {
			if event == nil || (event == &p.Delta && p.ConsumeDisabled) {
				continue
			}
			if event.CreatedAt <= 0 || event.UserId <= 0 {
				return errors.New("incomplete pending billing identity")
			}
			if affected[key{time.Unix(event.CreatedAt, 0).In(zone).Format("2006-01"), event.UserId}] {
				return ErrBillingPendingDelivery
			}
		}
	}
	return rows.Err()
}
