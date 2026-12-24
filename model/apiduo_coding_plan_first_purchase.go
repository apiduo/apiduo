package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// hasPriorSubscriptionPurchaseTx 返回账号是否已有任意订阅或已支付订单。
//
// 首开优惠口径：以「账号历史」为准，不区分套餐与订阅状态——过期、取消的订阅以及
// 管理员绑定留下的订阅都算已使用过首开资格；未支付（pending/failed）的订单不算。
func hasPriorSubscriptionPurchaseTx(tx *gorm.DB, userId int) (bool, error) {
	if tx == nil {
		tx = DB
	}
	var subs int64
	if err := tx.Model(&UserSubscription{}).Where("user_id = ?", userId).Count(&subs).Error; err != nil {
		return false, err
	}
	if subs > 0 {
		return true, nil
	}
	var orders int64
	if err := tx.Model(&SubscriptionOrder{}).
		Where("user_id = ? AND status = ?", userId, common.TopUpStatusSuccess).
		Count(&orders).Error; err != nil {
		return false, err
	}
	return orders > 0, nil
}

// HasPriorSubscriptionPurchase 在事务外查询账号是否已使用过首开资格。
// 供支付下单前拦截与用户侧套餐视图展示限购状态使用。
func HasPriorSubscriptionPurchase(userId int) (bool, error) {
	if userId <= 0 {
		return false, nil
	}
	return hasPriorSubscriptionPurchaseTx(DB, userId)
}
