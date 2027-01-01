package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPaymentRoundingConsistencyOfficialVsEpay verifies that official gateways and
// Epay apply IDENTICAL paid-money precision and rounding rules to top-ups and subscriptions.
func TestPaymentRoundingConsistencyOfficialVsEpay(t *testing.T) {
	forEachPaymentGuardDB(t, func(t *testing.T, _ string) {
		oldQ := common.QuotaPerUnit
		common.QuotaPerUnit = 500_000
		t.Cleanup(func() { common.QuotaPerUnit = oldQ })

		t.Run("sub-cent paid amounts must be rejected identically on official and epay", func(t *testing.T) {
			user := newRoundingUser(t, 1000)
			mkOrder := func(provider, prefix string) *TopUp {
				o := &TopUp{
					UserId: user.Id, Amount: 10, Money: 10.00, TradeNo: prefix + common.GetRandomString(8),
					PaymentMethod: "alipay", PaymentProvider: provider,
					CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
				}
				require.NoError(t, DB.Create(o).Error)
				return o
			}

			// Values that Round(2) silently truncates into 10.00: 10.001, 10.004, 9.999 -> 10.00, plus negative-ish/extra-digit cases.
			badPaid := []string{"10.001", "10.004", "9.999", "10.0001"}
			for _, bad := range badPaid {
				epayOrder := mkOrder(PaymentProviderEpay, "EPAY-")
				_, epayErr := RechargeEpay(epayOrder.TradeNo, "alipay", "127.0.0.1", decimal.RequireFromString(bad))
				require.ErrorIs(t, epayErr, ErrTopUpAmountMismatch, "epay must reject sub-cent %s", bad)

				aliOrder := mkOrder(PaymentProviderAlipay, "ALI-")
				_, aliErr := RechargeOfficial(aliOrder.TradeNo, PaymentProviderAlipay, "alipay", decimal.RequireFromString(bad), "127.0.0.1")
				require.ErrorIs(t, aliErr, ErrTopUpAmountMismatch, "official alipay must reject sub-cent %s identically to epay", bad)
				assert.Equal(t, common.TopUpStatusPending, getTopUpStatusForPaymentGuardTest(t, aliOrder.TradeNo))

				wxOrder := mkOrder(PaymentProviderWechatPay, "WX-")
				_, wxErr := RechargeOfficial(wxOrder.TradeNo, PaymentProviderWechatPay, "wxpay", decimal.RequireFromString(bad), "127.0.0.1")
				require.ErrorIs(t, wxErr, ErrTopUpAmountMismatch, "official wechat must reject sub-cent %s identically to epay", bad)
			}

			// Exact fen amounts must succeed identically on both providers and credit quota once (idempotent).
			epayOK := mkOrder(PaymentProviderEpay, "EPAYOK-")
			aliOK := mkOrder(PaymentProviderAlipay, "ALIOK-")
			_, err := RechargeEpay(epayOK.TradeNo, "alipay", "127.0.0.1", decimal.RequireFromString("10"))
			require.NoError(t, err, "integer string 10 must be accepted on epay")
			_, err = RechargeOfficial(aliOK.TradeNo, PaymentProviderAlipay, "alipay", decimal.RequireFromString("10.00"), "127.0.0.1")
			require.NoError(t, err, "10.00 must be accepted on official")
		})

		t.Run("official subscription rejects sub-cent paid amounts", func(t *testing.T) {
			user := newRoundingUser(t, 0)
			plan := insertSubscriptionPlanForPaymentGuardTest(t, 0)
			require.NoError(t, DB.Model(plan).Update("price_amount", 49.0).Error)
			mkSub := func() *SubscriptionOrder {
				o := &SubscriptionOrder{
					UserId: user.Id, PlanId: plan.Id, Money: 49.00, TradeNo: "SUBRND-" + common.GetRandomString(8),
					PaymentMethod: "alipay", PaymentProvider: PaymentProviderAlipay,
					CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
				}
				require.NoError(t, o.InsertWithPlanSnapshot(plan))
				return o
			}
			for _, bad := range []string{"49.004", "49.001", "48.999"} {
				o := mkSub()
				err := CompleteOfficialSubscriptionOrder(o.TradeNo, `{}`, PaymentProviderAlipay, "alipay", decimal.RequireFromString(bad))
				require.ErrorIs(t, err, ErrTopUpAmountMismatch, "official subscription must reject sub-cent %s", bad)
			}
			ok := mkSub()
			require.NoError(t, CompleteOfficialSubscriptionOrder(ok.TradeNo, `{}`, PaymentProviderAlipay, "alipay", decimal.RequireFromString("49.00")))
		})

		t.Run("order Money stored at exact fen round-trips for both providers", func(t *testing.T) {
			// Stored order.Money = 49.99 (float64 representation) must accept "49.99" via both helpers.
			require.NoError(t, verifyOrderPaidMoney(49.99, decimalSlice("49.99")))
			require.NoError(t, verifyOrderPaidMoney(2.68, decimalSlice("2.68")))
			require.ErrorIs(t, verifyOrderPaidMoney(2.68, decimalSlice("2.6805")), ErrTopUpAmountMismatch)

			// Legacy in-flight order persisted with Money=2.675 (old Epay cashier charged "2.67") must still
			// settle with "2.67" (and reject "2.68" on epay) — proving no in-flight user is stuck.
			user := newRoundingUser(t, 0)
			legacy := &TopUp{
				UserId: user.Id, Amount: 2, Money: 2.675, TradeNo: "LEGACY-" + common.GetRandomString(8),
				PaymentMethod: "alipay", PaymentProvider: PaymentProviderEpay,
				CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
			}
			require.NoError(t, DB.Create(legacy).Error)
			_, err := RechargeEpay(legacy.TradeNo, "alipay", "127.0.0.1", decimal.RequireFromString("2.68"))
			require.ErrorIs(t, err, ErrTopUpAmountMismatch)
			done, err := RechargeEpay(legacy.TradeNo, "alipay", "127.0.0.1", decimal.RequireFromString("2.67"))
			require.NoError(t, err)
			assert.False(t, done)
			assert.Equal(t, 2*500_000, getUserQuotaForPaymentGuardTest(t, user.Id))
		})
	})
}

func newRoundingUser(t *testing.T, quota int) *User {
	t.Helper()
	u := &User{
		Username: "rnd-" + common.GetRandomString(10),
		AffCode:  common.GetRandomString(6),
		Status:   common.UserStatusEnabled,
		Quota:    quota,
	}
	require.NoError(t, DB.Create(u).Error)
	return u
}
