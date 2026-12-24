package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// hasPriorPlanPurchaseTx 返回账号是否已购买过指定计划（同一 plan_id）。
//
// 首开优惠口径：按「账号 × 计划」的历史判定——该计划下已有任意订阅（过期、取消、
// 管理员绑定都算）或已支付成功订单即算买过；未支付（pending/failed）订单不算。
// 购买其它档位不影响本档的首开资格。
func hasPriorPlanPurchaseTx(tx *gorm.DB, userId, planId int) (bool, error) {
	if tx == nil {
		tx = DB
	}
	var subs int64
	if err := tx.Model(&UserSubscription{}).
		Where("user_id = ? AND plan_id = ?", userId, planId).
		Count(&subs).Error; err != nil {
		return false, err
	}
	if subs > 0 {
		return true, nil
	}
	var orders int64
	if err := tx.Model(&SubscriptionOrder{}).
		Where("user_id = ? AND plan_id = ? AND status = ?", userId, planId, common.TopUpStatusSuccess).
		Count(&orders).Error; err != nil {
		return false, err
	}
	return orders > 0, nil
}

// HasPriorPlanPurchase 在事务外查询账号是否已购买过指定计划。
// 供支付下单前拦截与用户侧套餐视图展示首开限购状态使用。
func HasPriorPlanPurchase(userId, planId int) (bool, error) {
	if userId <= 0 || planId <= 0 {
		return false, nil
	}
	return hasPriorPlanPurchaseTx(DB, userId, planId)
}
