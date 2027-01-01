package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// CompleteOfficialSubscriptionOrder completes a subscription order paid
// through an official gateway (Alipay / WeChat Pay). The callback payload is
// already signature-verified by the caller; this function binds the order to
// the expected provider and requires the paid amount to equal the order price
// before delegating to CompleteSubscriptionOrder, which creates the
// subscription snapshot idempotently.
func CompleteOfficialSubscriptionOrder(tradeNo string, providerPayload string, expectedProvider string, actualPaymentMethod string, paidMoney decimal.Decimal) error {
	if tradeNo == "" {
		return errors.New("tradeNo is empty")
	}
	if expectedProvider != PaymentProviderAlipay && expectedProvider != PaymentProviderWechatPay {
		return ErrPaymentMethodMismatch
	}
	if paidMoney.LessThanOrEqual(decimal.Zero) || !paidMoney.Equal(paidMoney.Round(2)) {
		return ErrTopUpAmountMismatch
	}
	order := GetSubscriptionOrderByTradeNo(tradeNo)
	if order == nil {
		return ErrSubscriptionOrderNotFound
	}
	if order.PaymentProvider != expectedProvider {
		return ErrPaymentMethodMismatch
	}
	if order.Status != common.TopUpStatusSuccess {
		if order.Status != common.TopUpStatusPending {
			return ErrSubscriptionOrderStatusInvalid
		}
		if err := verifyOrderPaidMoney(order.Money, []decimal.Decimal{paidMoney}); err != nil {
			return err
		}
	}
	if actualPaymentMethod == "" {
		actualPaymentMethod = order.PaymentMethod
	}
	return CompleteSubscriptionOrder(tradeNo, providerPayload, expectedProvider, actualPaymentMethod)
}

// ListPendingOfficialSubscriptionOrders returns pending subscription orders
// paid through the official gateways, in id order, for reconciliation.
// afterID（可选）只返回 id 更大的行，供对账游标轮转避免队头饥饿。
func ListPendingOfficialSubscriptionOrders(limit int, afterID ...int) ([]*SubscriptionOrder, error) {
	if limit <= 0 {
		limit = 20
	}
	query := DB.Where("status = ? AND payment_provider IN ?", common.TopUpStatusPending,
		[]string{PaymentProviderAlipay, PaymentProviderWechatPay})
	if len(afterID) > 0 && afterID[0] > 0 {
		query = query.Where("id > ?", afterID[0])
	}
	var orders []*SubscriptionOrder
	err := query.Order("id ASC").Limit(limit).Find(&orders).Error
	if err != nil {
		return nil, err
	}
	return orders, nil
}
