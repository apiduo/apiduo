package model

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 初始预扣和同一请求的普通订阅补扣共用一个退款标记。Coding 预扣仍走自己的 reservation。
func RefundSubscriptionReservation(requestID string, extra int64) error {
	if strings.TrimSpace(requestID) == "" || extra < 0 {
		return errors.New("invalid subscription refund")
	}
	var record SubscriptionPreConsumeRecord
	prepared := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("request_id = ?", requestID).First(&record).Error; err != nil {
			return err
		}
		if record.RequestId != requestID {
			return errors.New("subscription request identity mismatch")
		}
		if record.Status == "refunded" {
			return nil
		}
		if record.Status != "consumed" || record.PreConsumed < 0 || record.PreConsumed > math.MaxInt64-extra || record.UserId <= 0 {
			return errors.New("invalid subscription reservation")
		}
		if amount := record.PreConsumed + extra; amount > 0 {
			if err := postSubscriptionDeltaTx(tx, record.UserSubscriptionId, record.UserId, -amount); err != nil {
				return err
			}
		}
		result := tx.Model(&record).Where("status = ?", "consumed").Update("status", "refunded")
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("subscription reservation changed")
		}
		prepared = true
		return nil
	})
	if err == nil || !prepared {
		return err
	}

	// 锁定同一幂等记录，等待原写事务结束。其他请求能同时改变总用量，不能用一次余额比较代替请求身份。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx := DB.WithContext(ctx).Begin()
	if tx.Error != nil {
		return errors.Join(ErrQuotaCommitUnknown, err, tx.Error)
	}
	defer tx.Rollback()
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if e := tx.Model(&SubscriptionPreConsumeRecord{}).Where("id = ?", record.Id).UpdateColumn("id", gorm.Expr("id")).Error; e != nil {
			return errors.Join(ErrQuotaCommitUnknown, err, e)
		}
	}
	var current SubscriptionPreConsumeRecord
	if e := lockForUpdate(tx).Where("request_id = ?", requestID).First(&current).Error; e != nil {
		return errors.Join(ErrQuotaCommitUnknown, err, e)
	}
	if current.Id != record.Id || current.RequestId != requestID || current.UserId != record.UserId || current.UserSubscriptionId != record.UserSubscriptionId || current.PreConsumed != record.PreConsumed {
		return errors.Join(ErrQuotaCommitUnknown, err)
	}
	switch current.Status {
	case "refunded":
		return nil
	case "consumed":
		return err
	default:
		return errors.Join(ErrQuotaCommitUnknown, err)
	}
}
