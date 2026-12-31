package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func forEachPaymentGuardDB(t *testing.T, fn func(t *testing.T, dialect string)) {
	t.Helper()
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			prevDB, prevLogDB := DB, LOG_DB
			prevRedis, prevBatch := common.RedisEnabled, common.BatchUpdateEnabled
			common.RedisEnabled, common.BatchUpdateEnabled = false, false
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			DB, LOG_DB = db, db
			t.Cleanup(func() {
				common.RedisEnabled, common.BatchUpdateEnabled = prevRedis, prevBatch
				DB, LOG_DB = prevDB, prevLogDB
				initCol()
			})
			fn(t, dialect)
		})
	}
}

func TestRechargeEpayMoneyGuard(t *testing.T) {
	forEachPaymentGuardDB(t, func(t *testing.T, _ string) {
		oldQ := common.QuotaPerUnit
		common.QuotaPerUnit = 500_000
		t.Cleanup(func() { common.QuotaPerUnit = oldQ })

		user := insertUserForPaymentGuardTest(t, 0, 1000)
		order := &TopUp{
			UserId: user.Id, Amount: 2, Money: 10.0, TradeNo: "GUARD-EPAY-MONEY-" + common.GetRandomString(8),
			PaymentMethod: "alipay", PaymentProvider: PaymentProviderEpay,
			CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
		}
		require.NoError(t, DB.Create(order).Error)

		for _, bad := range []string{"0.01", "0", "-5", "9.99", "10.02", "10.001"} {
			_, err := RechargeEpay(order.TradeNo, "alipay", "127.0.0.1", decimal.RequireFromString(bad))
			require.ErrorIs(t, err, ErrTopUpAmountMismatch, "money=%s must be rejected", bad)
			assert.Equal(t, 1000, getUserQuotaForPaymentGuardTest(t, user.Id))
			assert.Equal(t, common.TopUpStatusPending, getTopUpStatusForPaymentGuardTest(t, order.TradeNo))
		}

		done, err := RechargeEpay(order.TradeNo, "alipay", "127.0.0.1", decimal.RequireFromString("10.00"))
		require.NoError(t, err)
		assert.False(t, done)
		assert.Equal(t, 1000+1_000_000, getUserQuotaForPaymentGuardTest(t, user.Id))

		done, err = RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
		require.NoError(t, err)
		assert.True(t, done)
		assert.Equal(t, 1000+1_000_000, getUserQuotaForPaymentGuardTest(t, user.Id))
	})
}

func TestCompleteEpaySubscriptionOrderMoneyGuard(t *testing.T) {
	forEachPaymentGuardDB(t, func(t *testing.T, _ string) {
		user := insertUserForPaymentGuardTest(t, 0, 0)
		plan := insertSubscriptionPlanForPaymentGuardTest(t, 0)
		require.NoError(t, DB.Model(plan).Update("price_amount", 49.0).Error)

		order := &SubscriptionOrder{
			UserId: user.Id, PlanId: plan.Id, Money: 49.00, TradeNo: "SUBGUARD-" + common.GetRandomString(8),
			PaymentMethod: "alipay", PaymentProvider: PaymentProviderEpay,
			CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
		}
		require.NoError(t, order.InsertWithPlanSnapshot(plan))

		for _, bad := range []string{"0.01", "49.01", "0"} {
			err := CompleteSubscriptionOrder(order.TradeNo, `{}`, PaymentProviderEpay, "alipay", decimal.RequireFromString(bad))
			require.ErrorIs(t, err, ErrTopUpAmountMismatch, "subscription money=%s must be rejected", bad)
			assert.Zero(t, countUserSubscriptionsForPaymentGuardTest(t, user.Id))
			require.Equal(t, common.TopUpStatusPending, GetSubscriptionOrderByTradeNo(order.TradeNo).Status)
		}

		require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, `{}`, PaymentProviderEpay, "alipay", decimal.RequireFromString("49.00")))
		assert.Equal(t, int64(1), countUserSubscriptionsForPaymentGuardTest(t, user.Id))
	})
}

func TestManualCompleteTopUpIsIdempotentWithoutFakeLogs(t *testing.T) {
	forEachPaymentGuardDB(t, func(t *testing.T, _ string) {
		oldQ := common.QuotaPerUnit
		common.QuotaPerUnit = 500_000
		t.Cleanup(func() { common.QuotaPerUnit = oldQ })

		user := insertUserForPaymentGuardTest(t, 0, 0)
		tradeNo := "MANUAL-GUARD-" + common.GetRandomString(8)
		order := &TopUp{
			UserId: user.Id, Amount: 2, Money: 10.0, TradeNo: tradeNo,
			PaymentMethod: "alipay", PaymentProvider: PaymentProviderEpay,
			CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
		}
		require.NoError(t, DB.Create(order).Error)

		require.NoError(t, ManualCompleteTopUp(order.TradeNo, "127.0.0.1"))
		assert.Equal(t, 1_000_000, getUserQuotaForPaymentGuardTest(t, user.Id))

		var logsAfterFirst int64
		require.NoError(t, LOG_DB.Model(&Log{}).Where("type = ? AND user_id = ?", LogTypeTopup, user.Id).Count(&logsAfterFirst).Error)
		require.Greater(t, logsAfterFirst, int64(0), "first manual completion must write a topup log")

		require.NoError(t, ManualCompleteTopUp(order.TradeNo, "127.0.0.1"))
		require.NoError(t, ManualCompleteTopUp(order.TradeNo, "127.0.0.1"))
		assert.Equal(t, 1_000_000, getUserQuotaForPaymentGuardTest(t, user.Id))

		var totalTopupLogs int64
		require.NoError(t, LOG_DB.Model(&Log{}).Where("type = ?", LogTypeTopup).Count(&totalTopupLogs).Error)
		assert.Equal(t, logsAfterFirst, totalTopupLogs, "idempotent manual completion must not write extra topup logs")
		var fakeLogs int64
		require.NoError(t, LOG_DB.Model(&Log{}).Where("type = ? AND (user_id = 0 OR content LIKE ?)", LogTypeTopup, "%amount added: ＄0.000000%").Count(&fakeLogs).Error)
		assert.Zero(t, fakeLogs)
	})
}

func TestVerifyOrderPaidMoneyMatchesCheckoutRounding(t *testing.T) {
	// Order created with payMoney float64 = 2.675 was sent to Epay via
	// strconv.FormatFloat('f', 2) => "2.67". Gateway callback "2.67" must succeed.
	require.NoError(t, verifyOrderPaidMoney(2.675, decimalSlice("2.67")))
	require.ErrorIs(t, verifyOrderPaidMoney(2.675, decimalSlice("2.68")), ErrTopUpAmountMismatch)
	require.NoError(t, verifyOrderPaidMoney(12.300000000000001, decimalSlice("12.30")))
	require.ErrorIs(t, verifyOrderPaidMoney(10, decimalSlice("10.001")), ErrTopUpAmountMismatch)
}

func decimalSlice(s string) []decimal.Decimal {
	return []decimal.Decimal{decimal.RequireFromString(s)}
}
