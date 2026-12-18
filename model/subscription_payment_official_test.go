package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompleteOfficialSubscriptionOrderGuards(t *testing.T) {
	truncateTables(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	insertUserForPaymentGuardTest(t, 701, 0)
	plan := insertSubscriptionPlanForPaymentGuardTest(t, 402)

	t.Run("non-official expected provider", func(t *testing.T) {
		insertSubscriptionOrderForPaymentGuardTest(t, "SUB-ALI-EPAY", 701, plan.Id, PaymentProviderAlipay)
		err := CompleteOfficialSubscriptionOrder("SUB-ALI-EPAY", `{}`, PaymentProviderEpay, "alipay", decimal.RequireFromString("9.99"))
		assert.ErrorIs(t, err, ErrPaymentMethodMismatch)
	})

	t.Run("order from another payment provider", func(t *testing.T) {
		insertSubscriptionOrderForPaymentGuardTest(t, "SUB-ALI-WX", 701, plan.Id, PaymentProviderWechatPay)
		err := CompleteOfficialSubscriptionOrder("SUB-ALI-WX", `{}`, PaymentProviderAlipay, "alipay", decimal.RequireFromString("9.99"))
		assert.ErrorIs(t, err, ErrPaymentMethodMismatch)
		order := GetSubscriptionOrderByTradeNo("SUB-ALI-WX")
		require.NotNil(t, order)
		assert.Equal(t, common.TopUpStatusPending, order.Status)
	})

	t.Run("callback amount lower than the order price", func(t *testing.T) {
		insertSubscriptionOrderForPaymentGuardTest(t, "SUB-ALI-AMOUNT", 701, plan.Id, PaymentProviderAlipay)
		err := CompleteOfficialSubscriptionOrder("SUB-ALI-AMOUNT", `{}`, PaymentProviderAlipay, "alipay", decimal.RequireFromString("0.01"))
		assert.ErrorIs(t, err, ErrTopUpAmountMismatch)
		order := GetSubscriptionOrderByTradeNo("SUB-ALI-AMOUNT")
		require.NotNil(t, order)
		assert.Equal(t, common.TopUpStatusPending, order.Status)
		assert.Zero(t, countUserSubscriptionsForPaymentGuardTest(t, 701))
	})

	t.Run("missing order", func(t *testing.T) {
		err := CompleteOfficialSubscriptionOrder("SUB-MISSING", `{}`, PaymentProviderAlipay, "alipay", decimal.RequireFromString("9.99"))
		assert.ErrorIs(t, err, ErrSubscriptionOrderNotFound)
	})
}

func TestListPendingOfficialSubscriptionOrders(t *testing.T) {
	truncateTables(t)

	user := insertUserForPaymentGuardTest(t, 702, 0)
	plan := insertSubscriptionPlanForPaymentGuardTest(t, 403)

	insertSubscriptionOrderForPaymentGuardTest(t, "SUB-PEND-ALI", user.Id, plan.Id, PaymentProviderAlipay)
	insertSubscriptionOrderForPaymentGuardTest(t, "SUB-PEND-WX", user.Id, plan.Id, PaymentProviderWechatPay)
	insertSubscriptionOrderForPaymentGuardTest(t, "SUB-PEND-EPAY", user.Id, plan.Id, PaymentProviderEpay)
	paid := SubscriptionOrder{
		UserId:          user.Id,
		PlanId:          plan.Id,
		Money:           9.99,
		TradeNo:         "SUB-DONE-ALI",
		PaymentMethod:   "alipay",
		PaymentProvider: PaymentProviderAlipay,
		CreateTime:      common.GetTimestamp(),
		Status:          common.TopUpStatusSuccess,
	}
	require.NoError(t, DB.Create(&paid).Error)

	pending, err := ListPendingOfficialSubscriptionOrders(10)
	require.NoError(t, err)
	require.Len(t, pending, 2)
	tradeNos := map[string]bool{}
	for _, order := range pending {
		tradeNos[order.TradeNo] = true
	}
	assert.True(t, tradeNos["SUB-PEND-ALI"])
	assert.True(t, tradeNos["SUB-PEND-WX"])
}
