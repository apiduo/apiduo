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
	if paidMoney.LessThanOrEqual(decimal.Zero) {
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
		if !paidMoney.Round(2).Equal(decimal.NewFromFloat(order.Money).Round(2)) {
			return ErrTopUpAmountMismatch
		}
	}
	if actualPaymentMethod == "" {
		actualPaymentMethod = order.PaymentMethod
	}
	return CompleteSubscriptionOrder(tradeNo, providerPayload, expectedProvider, actualPaymentMethod)
}

// ListPendingOfficialSubscriptionOrders returns pending subscription orders
// paid through the official gateways, oldest first, for reconciliation.
func ListPendingOfficialSubscriptionOrders(limit int) ([]*SubscriptionOrder, error) {
	if limit <= 0 {
		limit = 20
	}
	var orders []*SubscriptionOrder
	err := DB.Where("status = ? AND payment_provider IN ?", common.TopUpStatusPending,
		[]string{PaymentProviderAlipay, PaymentProviderWechatPay}).
		Order("create_time ASC").
		Limit(limit).
		Find(&orders).Error
	if err != nil {
		return nil, err
	}
	return orders, nil
}
