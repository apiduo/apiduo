package service

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

func ReconcileInviteCouponReservations(ctx context.Context) {
	trades, err := model.DueInviteCouponReservations(common.GetTimestamp())
	if err != nil {
		logger.LogWarn(ctx, common.LogText("failed to list reserved invite coupons: %v", err))
		return
	}
	for _, trade := range trades {
		if ctx.Err() != nil {
			return
		}
		order := model.GetSubscriptionOrderByTradeNo(trade)
		if order != nil && order.Status == common.TopUpStatusPending {
			if _, err := QueryAndSettleOfficialSubscriptionOrder(ctx, trade); err != nil {
				logger.LogWarn(ctx, common.LogText("invite coupon payment query failed for %s: %v", trade, err))
			}
		}
		// 查单未知或仍可支付时只续期，不能按本地 TTL 释放券。
		if err := model.RecheckInviteCouponReservation(trade); err != nil {
			logger.LogWarn(ctx, common.LogText("failed to reconcile reserved invite coupon for %s: %v", trade, err))
		}
	}
}
