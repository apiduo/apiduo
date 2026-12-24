package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	ErrInvalidUserQuotaAdjustment = errors.New("invalid user quota adjustment")
	ErrUserQuotaPermission        = errors.New("cannot adjust quota for this user role")
)

// UserQuotaAdjustment is the immutable database snapshot of a committed manual
// adjustment. Pending relay deductions in the quota cache are not part of it.
type UserQuotaAdjustment struct {
	UserID   int
	Username string
	Before   int
	After    int
}

func AdjustUserQuota(userID, operatorRole int, mode string, value int) (*UserQuotaAdjustment, error) {
	if userID <= 0 || (mode != "add" && mode != "subtract" && mode != "override") {
		return nil, ErrInvalidUserQuotaAdjustment
	}
	if mode != "override" && value <= 0 {
		return nil, ErrInvalidUserQuotaAdjustment
	}
	if value > common.MaxWalletQuota || value < -common.MaxWalletQuota {
		return nil, ErrWalletQuotaLimitExceeded
	}

	// APIDUO:wallet-sync:BEGIN
	// 分片锁显式在返回前释放：成功路径要先解锁再调用余额提醒恢复，
	// 提醒恢复的读取路径会再次获取同一把锁。
	var unlockWallet func()
	if common.RedisEnabled || common.BatchUpdateEnabled {
		g := walletLock(userID)
		g.Lock()
		unlockWallet = g.Unlock
	}
	// APIDUO:wallet-sync:END
	var adjustment UserQuotaAdjustment
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).First(&user, userID).Error; err != nil {
			return err
		}
		if operatorRole != common.RoleRootUser && operatorRole <= user.Role {
			return ErrUserQuotaPermission
		}
		if user.Quota > common.MaxWalletQuota || user.Quota < -common.MaxWalletQuota {
			return ErrWalletQuotaLimitExceeded
		}
		quota := decimal.NewFromInt(int64(value))
		switch mode {
		case "add":
			quota = decimal.NewFromInt(int64(user.Quota)).Add(quota)
		case "subtract":
			quota = decimal.NewFromInt(int64(user.Quota)).Sub(quota)
		}
		after, err := common.WalletQuotaFromDecimalStrict(quota)
		if err != nil {
			return ErrWalletQuotaLimitExceeded
		}
		// An unchanged override is a successful operation, including on MySQL
		// configurations that count only changed rows in RowsAffected.
		if after != user.Quota {
			result := tx.Model(&User{}).Where("id = ?", userID).Update("quota", after)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		adjustment = UserQuotaAdjustment{UserID: user.Id, Username: user.Username, Before: user.Quota, After: after}
		return nil
	})
	if err != nil {
		// APIDUO:wallet-sync:BEGIN
		if common.RedisEnabled && adjustment.UserID != 0 {
			walletRebuild.Store(userID, walletNeedsVerification)
		}
		if unlockWallet != nil {
			unlockWallet()
		}
		// APIDUO:wallet-sync:END
		return nil, err
	}

	// Apply only the committed difference, preserving outstanding reservations.
	// APIDUO:wallet-sync:BEGIN
	// 调额前已持有分片锁，不与冷读、预扣或批次冲刷交错。
	// Both balances are bounded above, so their difference fits in int64.
	delta := int64(adjustment.After) - int64(adjustment.Before)
	syncWalletDeltaLocked(userID, delta)
	if unlockWallet != nil {
		unlockWallet()
	}
	// APIDUO:wallet-sync:END
	// APIDUO:wallet-sync:BEGIN
	// 释放分片锁后再恢复低余额提醒；delta > 0 才可能把余额抬回阈值。
	if delta > 0 {
		rearmWalletQuotaReminderIfRecovered(userID)
	}
	// APIDUO:wallet-sync:END
	return &adjustment, nil
}
