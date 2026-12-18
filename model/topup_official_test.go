package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createOfficialTestOrder(t *testing.T, userId int, tradeNo string, provider string, status string) TopUp {
	t.Helper()
	topUp := TopUp{
		UserId:          userId,
		Amount:          2,
		Money:           10.0,
		TradeNo:         tradeNo,
		PaymentMethod:   "alipay",
		PaymentProvider: provider,
		CreateTime:      common.GetTimestamp(),
		Status:          status,
	}
	require.NoError(t, DB.Create(&topUp).Error)
	return topUp
}

func TestRechargeOfficialCreditsQuotaExactlyOnce(t *testing.T) {
	truncateTables(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	user := insertUserForPaymentGuardTest(t, 601, 0)
	order := createOfficialTestOrder(t, user.Id, "ALIPAYTESTONCE", PaymentProviderAlipay, common.TopUpStatusPending)

	alreadyDone, err := RechargeOfficial(order.TradeNo, PaymentProviderAlipay, "alipay", decimal.RequireFromString("10.00"), "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, alreadyDone)
	assert.Equal(t, 2*500000, getUserQuotaForPaymentGuardTest(t, user.Id))

	reloaded := GetTopUpByTradeNo(order.TradeNo)
	require.NotNil(t, reloaded)
	assert.Equal(t, common.TopUpStatusSuccess, reloaded.Status)
	assert.NotZero(t, reloaded.CompleteTime)

	alreadyDone, err = RechargeOfficial(order.TradeNo, PaymentProviderAlipay, "alipay", decimal.RequireFromString("10.00"), "127.0.0.1")
	require.NoError(t, err)
	assert.True(t, alreadyDone)
	assert.Equal(t, 2*500000, getUserQuotaForPaymentGuardTest(t, user.Id))
}

func TestRechargeOfficialRejectsMismatchedProviderAmountAndStatus(t *testing.T) {
	truncateTables(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	user := insertUserForPaymentGuardTest(t, 602, 7)

	t.Run("order from another payment provider", func(t *testing.T) {
		order := createOfficialTestOrder(t, user.Id, "ALITESTPROVIDER", PaymentProviderWechatPay, common.TopUpStatusPending)
		_, err := RechargeOfficial(order.TradeNo, PaymentProviderAlipay, "alipay", decimal.RequireFromString("10.00"), "127.0.0.1")
		assert.ErrorIs(t, err, ErrPaymentMethodMismatch)
		assert.Equal(t, 7, getUserQuotaForPaymentGuardTest(t, user.Id))
	})

	t.Run("callback amount lower than the order", func(t *testing.T) {
		order := createOfficialTestOrder(t, user.Id, "ALITESTAMOUNT", PaymentProviderAlipay, common.TopUpStatusPending)
		_, err := RechargeOfficial(order.TradeNo, PaymentProviderAlipay, "alipay", decimal.RequireFromString("0.01"), "127.0.0.1")
		assert.ErrorIs(t, err, ErrTopUpAmountMismatch)
		assert.Equal(t, 7, getUserQuotaForPaymentGuardTest(t, user.Id))
		reloaded := GetTopUpByTradeNo(order.TradeNo)
		require.NotNil(t, reloaded)
		assert.Equal(t, common.TopUpStatusPending, reloaded.Status)
	})

	t.Run("non-positive paid amount", func(t *testing.T) {
		order := createOfficialTestOrder(t, user.Id, "ALITESTZERO", PaymentProviderAlipay, common.TopUpStatusPending)
		_, err := RechargeOfficial(order.TradeNo, PaymentProviderAlipay, "alipay", decimal.Zero, "127.0.0.1")
		assert.ErrorIs(t, err, ErrTopUpAmountMismatch)
	})

	t.Run("order that is not pending", func(t *testing.T) {
		order := createOfficialTestOrder(t, user.Id, "ALITESTEXPIRED", PaymentProviderAlipay, common.TopUpStatusExpired)
		_, err := RechargeOfficial(order.TradeNo, PaymentProviderAlipay, "alipay", decimal.RequireFromString("10.00"), "127.0.0.1")
		assert.ErrorIs(t, err, ErrTopUpStatusInvalid)
		assert.Equal(t, 7, getUserQuotaForPaymentGuardTest(t, user.Id))
	})

	t.Run("missing order", func(t *testing.T) {
		_, err := RechargeOfficial("ALITESTMISSING", PaymentProviderAlipay, "alipay", decimal.RequireFromString("10.00"), "127.0.0.1")
		assert.ErrorIs(t, err, ErrTopUpNotFound)
	})
}

func TestListPendingOfficialTopUps(t *testing.T) {
	truncateTables(t)

	user := insertUserForPaymentGuardTest(t, 603, 0)
	createOfficialTestOrder(t, user.Id, "ALITESTPENDING1", PaymentProviderAlipay, common.TopUpStatusPending)
	createOfficialTestOrder(t, user.Id, "WXTESTPENDING2", PaymentProviderWechatPay, common.TopUpStatusPending)
	createOfficialTestOrder(t, user.Id, "ALITESTDONE3", PaymentProviderAlipay, common.TopUpStatusSuccess)
	createOfficialTestOrder(t, user.Id, "EPAYPENDING4", PaymentProviderEpay, common.TopUpStatusPending)

	pending, err := ListPendingOfficialTopUps(10)
	require.NoError(t, err)
	require.Len(t, pending, 2)
	tradeNos := map[string]bool{}
	for _, order := range pending {
		tradeNos[order.TradeNo] = true
	}
	assert.True(t, tradeNos["ALITESTPENDING1"])
	assert.True(t, tradeNos["WXTESTPENDING2"])
}
