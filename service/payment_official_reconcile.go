package service

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	officialPaymentReconcileInterval  = 1 * time.Minute
	officialPaymentReconcileBatchSize = 20
	officialPaymentMinPendingAge      = 30 * time.Second
)

var (
	officialPaymentReconcileOnce    sync.Once
	officialPaymentReconcileRunning atomic.Bool
)

// 对账游标：每轮从上一轮最后一个 id 之后取批，到尾部绕回。
// 固定按 create_time 取最老 20 条的旧实现里，长期未支付的订单（例如支付宝 WAP
// 链接没打开、查单永远返回 TRADE_NOT_EXIST）不会改变状态，会永久占满候选集，
// 后面真正漏回调的订单永远轮不到自动补单。
var officialReconcileCursors = struct {
	sync.Mutex
	topUpID        int
	subscriptionID int
}{}

// StartOfficialPaymentReconcileTask periodically queries the official Alipay /
// WeChat Pay gateways for pending orders so a missed callback still settles and
// a gateway-closed order is expired.
func StartOfficialPaymentReconcileTask() {
	officialPaymentReconcileOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			logger.LogInfo(context.Background(), common.LogText("official payment reconcile task started: tick=%s", officialPaymentReconcileInterval))
			ticker := time.NewTicker(officialPaymentReconcileInterval)
			defer ticker.Stop()
			for range ticker.C {
				ReconcileOfficialTopUps(context.Background())
			}
		})
	})
}

// ReconcileOfficialTopUps runs one reconciliation pass over pending official
// payment orders (wallet top-ups and subscription orders).
func ReconcileOfficialTopUps(ctx context.Context) {
	if !officialPaymentReconcileRunning.CompareAndSwap(false, true) {
		return
	}
	defer officialPaymentReconcileRunning.Store(false)

	reconcilePendingOfficialTopUps(ctx)
	reconcilePendingOfficialSubscriptionOrders(ctx)
	ReconcileInviteCouponReservations(ctx)
}

func reconcilePendingOfficialTopUps(ctx context.Context) {
	officialReconcileCursors.Lock()
	cursor := officialReconcileCursors.topUpID
	officialReconcileCursors.Unlock()
	topUps, err := model.ListPendingOfficialTopUps(officialPaymentReconcileBatchSize, cursor)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("official payment reconcile failed to list pending orders: %v", err))
		return
	}
	if len(topUps) == 0 && cursor > 0 {
		// 已扫到尾部：下一轮从头开始。
		cursor = 0
		topUps, err = model.ListPendingOfficialTopUps(officialPaymentReconcileBatchSize)
		if err != nil {
			logger.LogWarn(ctx, common.LogText("official payment reconcile failed to list pending orders: %v", err))
			return
		}
	}
	nextCursor := 0
	if len(topUps) > 0 {
		nextCursor = topUps[len(topUps)-1].Id
	}
	officialReconcileCursors.Lock()
	officialReconcileCursors.topUpID = nextCursor
	officialReconcileCursors.Unlock()
	now := time.Now()
	for _, topUp := range topUps {
		if now.Sub(time.Unix(topUp.CreateTime, 0)) < officialPaymentMinPendingAge {
			continue
		}
		if _, err := QueryAndSettleOfficialTopUp(ctx, topUp); err != nil {
			logger.LogWarn(ctx, common.LogText("official payment reconcile order failed trade_no=%s provider=%s error=%q", topUp.TradeNo, topUp.PaymentProvider, err.Error()))
		}
	}
}

func reconcilePendingOfficialSubscriptionOrders(ctx context.Context) {
	officialReconcileCursors.Lock()
	cursor := officialReconcileCursors.subscriptionID
	officialReconcileCursors.Unlock()
	orders, err := model.ListPendingOfficialSubscriptionOrders(officialPaymentReconcileBatchSize, cursor)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("official payment reconcile failed to list pending subscription orders: %v", err))
		return
	}
	if len(orders) == 0 && cursor > 0 {
		cursor = 0
		orders, err = model.ListPendingOfficialSubscriptionOrders(officialPaymentReconcileBatchSize)
		if err != nil {
			logger.LogWarn(ctx, common.LogText("official payment reconcile failed to list pending subscription orders: %v", err))
			return
		}
	}
	nextCursor := 0
	if len(orders) > 0 {
		nextCursor = orders[len(orders)-1].Id
	}
	officialReconcileCursors.Lock()
	officialReconcileCursors.subscriptionID = nextCursor
	officialReconcileCursors.Unlock()
	now := time.Now()
	for _, order := range orders {
		if now.Sub(time.Unix(order.CreateTime, 0)) < officialPaymentMinPendingAge {
			continue
		}
		if _, err := QueryAndSettleOfficialSubscriptionOrder(ctx, order.TradeNo); err != nil {
			logger.LogWarn(ctx, common.LogText("official payment reconcile subscription order failed trade_no=%s provider=%s error=%q", order.TradeNo, order.PaymentProvider, err.Error()))
		}
	}
}

func queryOfficialTradeState(ctx context.Context, provider string, tradeNo string) (*OfficialTradeState, error) {
	switch provider {
	case model.PaymentProviderAlipay:
		return QueryAlipayOfficialTrade(ctx, tradeNo)
	case model.PaymentProviderWechatPay:
		return QueryWechatOfficialTrade(ctx, tradeNo)
	}
	return nil, nil
}

func officialTradeStatePayload(provider string, state *OfficialTradeState) string {
	return common.GetJsonString(map[string]string{
		"provider":     provider,
		"trade_no":     state.TradeNo,
		"trade_status": state.TradeStatus,
		"total_amount": state.TotalAmount.StringFixed(2),
		"event_type":   "reconcile",
	})
}

// QueryAndSettleOfficialTopUp queries the official gateway for one pending
// order. A paid order is credited through the same atomic path as callbacks; a
// gateway-confirmed closed order is marked expired.
func QueryAndSettleOfficialTopUp(ctx context.Context, topUp *model.TopUp) (paid bool, err error) {
	if topUp == nil || topUp.Status != common.TopUpStatusPending {
		return false, nil
	}
	state, err := queryOfficialTradeState(ctx, topUp.PaymentProvider, topUp.TradeNo)
	if err != nil {
		return false, err
	}
	if state == nil {
		return false, nil
	}
	if state.Paid {
		alreadyDone, rechargeErr := model.RechargeOfficial(topUp.TradeNo, topUp.PaymentProvider, topUp.PaymentMethod, state.TotalAmount, "reconcile")
		if rechargeErr != nil {
			return false, rechargeErr
		}
		logger.LogInfo(ctx, common.LogText("Official top-up reconciled from gateway trade_no=%s provider=%s already_done=%t", topUp.TradeNo, topUp.PaymentProvider, alreadyDone))
		return true, nil
	}
	if state.Closed {
		if err := model.UpdatePendingTopUpStatus(topUp.TradeNo, topUp.PaymentProvider, common.TopUpStatusExpired); err != nil {
			logger.LogWarn(ctx, common.LogText("official payment reconcile failed to expire order trade_no=%s provider=%s error=%q", topUp.TradeNo, topUp.PaymentProvider, err.Error()))
		}
	}
	return false, nil
}

// QueryAndSettleOfficialSubscriptionOrder queries the official gateway for one
// pending subscription order. A paid order is completed through the same
// idempotent path as callbacks; a gateway-confirmed closed order is expired.
func QueryAndSettleOfficialSubscriptionOrder(ctx context.Context, tradeNo string) (paid bool, err error) {
	order := model.GetSubscriptionOrderByTradeNo(tradeNo)
	if order == nil || order.Status != common.TopUpStatusPending {
		return false, nil
	}
	state, err := queryOfficialTradeState(ctx, order.PaymentProvider, tradeNo)
	if err != nil {
		return false, err
	}
	if state == nil {
		return false, nil
	}
	if state.Paid {
		if err := model.CompleteOfficialSubscriptionOrder(tradeNo, officialTradeStatePayload(order.PaymentProvider, state), order.PaymentProvider, order.PaymentMethod, state.TotalAmount); err != nil {
			return false, err
		}
		logger.LogInfo(ctx, common.LogText("Official subscription order reconciled from gateway trade_no=%s provider=%s", tradeNo, order.PaymentProvider))
		return true, nil
	}
	if state.Closed {
		if err := model.ExpireSubscriptionOrder(tradeNo, order.PaymentProvider); err != nil {
			logger.LogWarn(ctx, common.LogText("official payment reconcile failed to expire subscription order trade_no=%s provider=%s error=%q", tradeNo, order.PaymentProvider, err.Error()))
		}
	}
	return false, nil
}
