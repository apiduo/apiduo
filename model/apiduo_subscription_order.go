package model

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 订阅订单权益快照与计划删除串行化。
//
// 下单与回调之间可能隔着几分钟到几十分钟。此前订单只记 plan_id，回调完成时
// 重新读取当前计划生成订阅快照：管理员在这段时间改价、改额度或删除计划，在途
// 订单就会按新配置交付甚至无法交付（已付款却拿不到订阅）。
//
// 现在下单时把计划序列化进 order.plan_snapshot，完成时以快照为准；下单与删除
// 计划都先对计划行加行锁，保证「计划被删后仍插入订单」不会发生。即使历史订单
// 没有快照，也仍回退到当前计划，保持向后兼容。

var (
	ErrSubscriptionPlanNotFound   = errors.New("subscription plan not found")
	ErrSubscriptionPlanReferenced = errors.New("subscription plan has subscriptions or orders and cannot be deleted")
)

// EncodeSubscriptionPlanSnapshot 把计划序列化为订单权益快照（JSON 文本）。
func EncodeSubscriptionPlanSnapshot(plan *SubscriptionPlan) string {
	if plan == nil {
		return ""
	}
	snapshot := *plan
	snapshot.NormalizeDefaults()
	raw, err := json.Marshal(&snapshot)
	if err != nil {
		return ""
	}
	return string(raw)
}

// orderCompletionPlan 返回订单交付订阅时应使用的计划：优先使用下单时冻结的快照，
// 没有快照（历史订单）或快照损坏时回退到读取当前计划。
func orderCompletionPlan(order *SubscriptionOrder) (*SubscriptionPlan, error) {
	if order != nil && strings.TrimSpace(order.PlanSnapshot) != "" {
		var plan SubscriptionPlan
		if err := json.Unmarshal([]byte(order.PlanSnapshot), &plan); err == nil {
			plan.Id = order.PlanId
			plan.NormalizeDefaults()
			return &plan, nil
		}
		common.SysLog(common.LogText("subscription order %s has an unreadable plan snapshot; falling back to the current plan", order.TradeNo))
	}
	return GetSubscriptionPlanById(order.PlanId)
}

// InsertWithPlanSnapshot 冻结计划权益快照并插入订单，插入前对计划行加行锁。
//
// 与 DeleteSubscriptionPlanIfUnreferenced 对同一计划行加锁：删除先提交则下单失败，
// 下单先提交则删除能看到该订单并拒绝，消除「计划删掉、订单还在」的竞态。
func (o *SubscriptionOrder) InsertWithPlanSnapshot(plan *SubscriptionPlan) error {
	if o == nil || plan == nil || plan.Id <= 0 || plan.Id != o.PlanId {
		return errors.New("invalid subscription plan for order")
	}
	o.PlanSnapshot = EncodeSubscriptionPlanSnapshot(plan)
	if o.CreateTime == 0 {
		o.CreateTime = common.GetTimestamp()
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var locked SubscriptionPlan
		if err := lockForUpdate(tx).Select("id").Where("id = ?", o.PlanId).First(&locked).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSubscriptionPlanNotFound
			}
			return err
		}
		return tx.Create(o).Error
	})
}

// DeleteSubscriptionPlanIfUnreferenced 在持有计划行锁的事务里检查订阅与订单引用并删除计划。
// 有任何订阅或订单（含在途未支付订单）引用时返回 ErrSubscriptionPlanReferenced。
func DeleteSubscriptionPlanIfUnreferenced(planId int) (*SubscriptionPlan, error) {
	if planId <= 0 {
		return nil, ErrSubscriptionPlanNotFound
	}
	var plan SubscriptionPlan
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).First(&plan, planId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSubscriptionPlanNotFound
			}
			return err
		}
		var subs int64
		if err := tx.Model(&UserSubscription{}).Where("plan_id = ?", planId).Count(&subs).Error; err != nil {
			return err
		}
		if subs > 0 {
			return ErrSubscriptionPlanReferenced
		}
		var orders int64
		if err := tx.Model(&SubscriptionOrder{}).Where("plan_id = ?", planId).Count(&orders).Error; err != nil {
			return err
		}
		if orders > 0 {
			return ErrSubscriptionPlanReferenced
		}
		return tx.Where("id = ?", planId).Delete(&SubscriptionPlan{}).Error
	})
	if err != nil {
		return nil, err
	}
	return &plan, nil
}
