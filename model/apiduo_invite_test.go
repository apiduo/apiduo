package model

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type inviteFixture struct {
	plan    *SubscriptionPlan
	inviter int
	code    string
	cfg     InviteReferralConfig
}

func setupInvite(t *testing.T, dialect, asset string) inviteFixture {
	t.Helper()
	db := openCodingPlanMatrixDB(t, dialect)
	migrateCodingPlanMatrixTables(t, db)
	payment := operation_setting.GetPaymentSetting()
	oldConfirmed, oldVersion := payment.ComplianceConfirmed, payment.ComplianceTermsVersion
	payment.ComplianceConfirmed, payment.ComplianceTermsVersion = true, operation_setting.CurrentComplianceTermsVersion
	t.Cleanup(func() { payment.ComplianceConfirmed, payment.ComplianceTermsVersion = oldConfirmed, oldVersion })
	require.NoError(t, SetCodingPlanEnabled(true))
	_, err := SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: "CNY", Rate: 1})
	require.NoError(t, err)
	plan := codingPlanMatrixPlan("arbitrary title", 0)
	plan.Id, plan.PriceAmount = 7, 160
	require.NoError(t, db.Create(plan).Error)
	cfg := DefaultInviteReferralConfig()
	cfg.Enabled, cfg.Shadow, cfg.RewardAsset = true, false, asset
	if asset == InviteCoupon {
		cfg.CouponEligiblePlanIds = []int{7}
		cfg.Providers = []string{PaymentProviderAlipay, PaymentProviderWechatPay}
	}
	_, err = SetInviteReferralConfig(cfg)
	require.NoError(t, err)
	inviter := createCodingPlanMatrixUser(t, "Nora", 0)
	history := snapshotTestOrder("paid-history", inviter.Id, plan)
	history.Status, history.Money, history.CompleteTime = common.TopUpStatusSuccess, 5000, common.GetTimestamp()
	require.NoError(t, history.InsertWithPlanSnapshot(plan))
	code, err := ensureInviteCodeForUser(inviter.Id)
	require.NoError(t, err)
	return inviteFixture{plan, inviter.Id, code, cfg}
}

func (f inviteFixture) bind(t *testing.T, name string) int {
	t.Helper()
	id := createCodingPlanMatrixUser(t, name, 1000000000).Id
	masked, err := BindInvite(id, f.code)
	require.NoError(t, err)
	require.Contains(t, masked, "***")
	return id
}

func invitePay(t *testing.T, id int, p *SubscriptionPlan, trade string) []ApiduoInviteReward {
	t.Helper()
	order := snapshotTestOrder(trade, id, p)
	require.NoError(t, order.InsertWithPlanSnapshot(p))
	for range 2 {
		require.NoError(t, CompleteOfficialSubscriptionOrder(trade, "", PaymentProviderAlipay, "alipay", decimal.NewFromFloat(p.PriceAmount)))
	}
	var rows []ApiduoInviteReward
	require.NoError(t, DB.Where("source_order_id = ? AND kind = ?", order.Id, "grant").Order("id").Find(&rows).Error)
	return rows
}

func inviteGrant(t *testing.T, id int) ApiduoInviteReward {
	t.Helper()
	var row ApiduoInviteReward
	require.NoError(t, DB.First(&row, id).Error)
	return row
}

func inviteActivate(t *testing.T, r ApiduoInviteReward) {
	t.Helper()
	require.NoError(t, DB.Create(&CodingPlanReservation{RequestId: r.SourceTradeNo, UserSubscriptionId: r.SourceSubscriptionId, ReservedAt: r.SourceCompletedAt + 7*inviteDay, Status: "settled", SettledQuota: 50}).Error)
}

func TestInviteConfig(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteQuota)
	require.NoError(t, SetOptionRaw(InviteReferralOptionKey, "invalid"))
	assert.Equal(t, DefaultInviteReferralConfig(), GetInviteReferralConfig())
	c := f.cfg
	for _, cur := range []CodingPlanCurrencySetting{{Mode: "USD"}, {Mode: "CNY"}, {Mode: "CNY", Rate: 7}} {
		_, err := SetCodingPlanCurrencySetting(cur)
		require.NoError(t, err)
		_, err = SetInviteReferralConfig(c)
		require.ErrorContains(t, err, "exchange rate 1")
	}
	_, err := SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: "CNY", Rate: 1})
	require.NoError(t, err)
	operation_setting.GetPaymentSetting().ComplianceConfirmed = false
	_, err = SetInviteReferralConfig(c)
	require.ErrorContains(t, err, "compliance")
	operation_setting.GetPaymentSetting().ComplianceConfirmed = true
	c.Providers = []string{"stripe"}
	_, err = SetInviteReferralConfig(c)
	require.ErrorContains(t, err, "Only Alipay, WeChat Pay and Epay")
	c.Providers = []string{"epay"}
	_, err = SetInviteReferralConfig(c)
	require.NoError(t, err)
	c.Providers = []string{"wxpay"}
	c.RewardAsset = InviteCoupon
	_, err = SetInviteReferralConfig(c)
	require.ErrorContains(t, err, "eligible")
	c.Enabled = false
	_, err = SetInviteReferralConfig(c)
	require.NoError(t, err)
	c.Enabled = true
	c.CouponEligiblePlanIds = []int{7}
	c.Providers = []string{"alipay", "epay"}
	_, err = SetInviteReferralConfig(c)
	require.ErrorContains(t, err, "Coupons can only be earned with Alipay or WeChat Pay")
	c.Providers = []string{"wxpay"}
	for _, face := range []int64{0, 16000, 16001} {
		c.CouponFaceFenByPlan["7"] = face
		_, err = SetInviteReferralConfig(c)
		require.ErrorContains(t, err, "plan 7")
	}
	c.CouponFaceFenByPlan = map[string]int64{"7": 800}
	c.RateBPByPlan = map[string]int64{}
	_, err = SetInviteReferralConfig(c)
	require.NoError(t, err)
	assert.Equal(t, c, GetInviteReferralConfig())
	c.AllowInviterIds = []int{-1}
	_, err = SetInviteReferralConfig(c)
	require.Error(t, err)
}

func TestInviteAttribution(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteQuota)
	code, err := ensureInviteCodeForUser(f.inviter)
	require.NoError(t, err)
	assert.Equal(t, f.code, code)
	assert.Regexp(t, "^[0-9A-HJKMNP-TV-Z]{8}$", code)
	_, err = BindInvite(f.inviter, code)
	require.ErrorContains(t, err, "cannot bind yourself")
	buyer := f.bind(t, "new")
	_, err = BindInvite(buyer, strings.ToLower(" "+code[:3]+"- "+code[3:]))
	require.NoError(t, err)
	_, err = BindInvite(buyer, "BBBBBBBB")
	require.ErrorContains(t, err, "already have an inviter")
	for i, old := range []any{&UserSubscription{Status: "cancelled"}, &SubscriptionOrder{Status: "success", TradeNo: "legacy"}, &ApiduoInvitePurchaseClaim{Source: "admin"}} {
		id := createCodingPlanMatrixUser(t, fmt.Sprint("legacy", i), 0).Id
		switch v := old.(type) {
		case *UserSubscription:
			v.UserId = id
		case *SubscriptionOrder:
			v.UserId = id
		case *ApiduoInvitePurchaseClaim:
			v.UserId = id
		}
		require.NoError(t, DB.Create(old).Error)
		_, err = BindInvite(id, code)
		require.ErrorContains(t, err, "successful Coding purchase")
	}
	require.NoError(t, DB.Model(&User{}).Where("id = ?", f.inviter).Update("status", common.UserStatusDisabled).Error)
	assert.Empty(t, InviteCandidate(code, f.cfg))
}

func TestInviteQuotaSKUAndClaims(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteQuota)
	for _, tc := range []struct {
		id    int
		price float64
		face  int64
	}{{7, 160, 1600}, {11, 59, 590}, {8, 550, 2500}, {9, 1100, 2000}, {4, 9.90, 0}, {15, 2000, 0}} {
		p := *f.plan
		p.Id, p.PriceAmount = tc.id, tc.price
		if p.Id != 7 {
			require.NoError(t, DB.Create(&p).Error)
		}
		name := fmt.Sprintf("buyer%d", p.Id)
		id := f.bind(t, name)
		rows := invitePay(t, id, &p, name)
		if tc.face == 0 {
			require.Empty(t, rows)
			continue
		}
		require.Len(t, rows, 2)
		assert.Equal(t, "inviter", rows[0].Party)
		assert.Equal(t, f.inviter, rows[0].BeneficiaryUserId)
		assert.Equal(t, "invitee", rows[1].Party)
		assert.Equal(t, id, rows[1].BeneficiaryUserId)
		for _, r := range rows {
			assert.Equal(t, tc.face, r.FaceFen)
			assert.Equal(t, tc.face*5000, r.Quota)
			assert.Equal(t, "pending", r.Status)
			assert.EqualValues(t, 14*inviteDay, r.VestAt-r.SourceCompletedAt)
		}
		require.Empty(t, invitePay(t, id, f.plan, name+"repeat"))
	}
	for _, source := range []string{"balance", "admin", "disabled"} {
		id := f.bind(t, source)
		switch source {
		case "balance":
			require.NoError(t, PurchaseSubscriptionWithBalance(id, 7))
		case "admin":
			_, err := AdminBindSubscription(id, 7, "")
			require.NoError(t, err)
		case "disabled":
			_, err := SetInviteReferralConfig(DefaultInviteReferralConfig())
			require.NoError(t, err)
			require.Empty(t, invitePay(t, id, f.plan, "off"))
			_, err = SetInviteReferralConfig(f.cfg)
			require.NoError(t, err)
		}
		var claim ApiduoInvitePurchaseClaim
		require.NoError(t, DB.First(&claim, id).Error)
		require.Positive(t, claim.FirstSubscriptionId)
		if source == "balance" || source == "admin" {
			assert.Equal(t, source, claim.Source)
		}
		_, err := AdminDeleteUserSubscription(claim.FirstSubscriptionId)
		require.ErrorContains(t, err, "cannot be deleted")
		_, err = AdminInvalidateUserSubscription(claim.FirstSubscriptionId)
		require.NoError(t, err)
		require.Empty(t, invitePay(t, id, f.plan, source+"later"))
	}
}

func TestInviteEpayRewards(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteQuota)
	assert.Contains(t, DefaultInviteReferralConfig().Providers, PaymentProviderEpay)
	buyer := f.bind(t, "epaybuyer")
	order := snapshotTestOrder("epay-first", buyer, f.plan)
	order.PaymentProvider, order.PaymentMethod = PaymentProviderEpay, "alipay"
	require.NoError(t, order.InsertWithPlanSnapshot(f.plan))
	for range 2 {
		require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, "", PaymentProviderEpay, "alipay"))
	}
	var rows []ApiduoInviteReward
	require.NoError(t, DB.Where("source_order_id = ? AND kind = ?", order.Id, "grant").Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, "inviter", rows[0].Party)
	assert.Equal(t, f.inviter, rows[0].BeneficiaryUserId)
	assert.Equal(t, "invitee", rows[1].Party)
	assert.Equal(t, buyer, rows[1].BeneficiaryUserId)
	for _, r := range rows {
		assert.EqualValues(t, 1600, r.FaceFen)
		assert.EqualValues(t, 1600*inviteQuotaPerFen, r.Quota)
		assert.Equal(t, "pending", r.Status)
		assert.EqualValues(t, 16000, r.PaidFen)
	}
	var claim ApiduoInvitePurchaseClaim
	require.NoError(t, DB.First(&claim, buyer).Error)
	assert.Equal(t, "external", claim.Source)
	assert.Equal(t, PaymentProviderEpay, claim.Provider)
}

func TestInviteEpayQualificationAndProviderGate(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteQuota)
	inviter := createCodingPlanMatrixUser(t, "EpayInviter", 0)
	history := snapshotTestOrder("epay-history", inviter.Id, f.plan)
	history.PaymentProvider, history.PaymentMethod = PaymentProviderEpay, "wxpay"
	history.Status, history.Money, history.CompleteTime = common.TopUpStatusSuccess, 160, common.GetTimestamp()
	require.NoError(t, history.InsertWithPlanSnapshot(f.plan))
	code, err := ensureInviteCodeForUser(inviter.Id)
	require.NoError(t, err)
	assert.Equal(t, "E***r", InviteCandidate(code, f.cfg))
	require.NoError(t, DB.Model(&SubscriptionOrder{}).Where("id = ?", history.Id).Update("payment_method", PaymentMethodBalance).Error)
	assert.Empty(t, InviteCandidate(code, f.cfg))
	require.NoError(t, DB.Model(&SubscriptionOrder{}).Where("id = ?", history.Id).Updates(map[string]any{"payment_method": "wxpay", "payment_provider": "epay"}).Error)
	assert.Equal(t, "E***r", InviteCandidate(code, f.cfg))

	cfg := f.cfg
	cfg.Providers = []string{PaymentProviderAlipay}
	_, err = SetInviteReferralConfig(cfg)
	require.NoError(t, err)
	buyer := f.bind(t, "epayoff")
	order := snapshotTestOrder("epay-off", buyer, f.plan)
	order.PaymentProvider, order.PaymentMethod = PaymentProviderEpay, "alipay"
	require.NoError(t, order.InsertWithPlanSnapshot(f.plan))
	require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, "", PaymentProviderEpay, "alipay"))
	var claim ApiduoInvitePurchaseClaim
	require.NoError(t, DB.First(&claim, buyer).Error)
	assert.Equal(t, "external", claim.Source)
	var count int64
	require.NoError(t, DB.Model(&ApiduoInviteReward{}).Where("source_order_id = ?", order.Id).Count(&count).Error)
	assert.Zero(t, count)
}

func TestInviteMonthlyBudgetCountsEpayRevenue(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteQuota)
	now := common.GetTimestamp()
	require.NoError(t, DB.Model(&SubscriptionOrder{}).Where("user_id = ?", f.inviter).Update("status", common.TopUpStatusExpired).Error)
	cfg := f.cfg
	cfg.MonthlyBudgetBP = 1000
	allowed, err := inviteBudgetAllowsTx(DB, cfg, now, 1)
	require.NoError(t, err)
	assert.False(t, allowed)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: f.inviter, PlanId: 7, TradeNo: "epay-pending", PaymentProvider: PaymentProviderEpay, PaymentMethod: "alipay", Money: 1000, Status: common.TopUpStatusPending, CreateTime: now}).Error)
	allowed, err = inviteBudgetAllowsTx(DB, cfg, now, 1)
	require.NoError(t, err)
	assert.False(t, allowed)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: f.inviter, PlanId: 7, TradeNo: "epay-revenue", PaymentProvider: PaymentProviderEpay, PaymentMethod: "alipay", Money: 10, Status: common.TopUpStatusSuccess, CreateTime: now, CompleteTime: now}).Error)
	allowed, err = inviteBudgetAllowsTx(DB, cfg, now, 100)
	require.NoError(t, err)
	assert.True(t, allowed)
	allowed, err = inviteBudgetAllowsTx(DB, cfg, now, 101)
	require.NoError(t, err)
	assert.False(t, allowed)
}

func TestInviteCapsAndEligibility(t *testing.T) {
	for _, reason := range []string{"month_cap", "face_cap", "inviter_unqualified", "daily", "monthly"} {
		t.Run(reason, func(t *testing.T) {
			f := setupInvite(t, "sqlite", InviteQuota)
			id := f.bind(t, "purchaser")
			switch reason {
			case "month_cap":
				f.cfg.Inviter30dMaxGrants = 0
			case "face_cap":
				f.cfg.Inviter30dMaxFaceFen = 1599
			case "inviter_unqualified":
				require.NoError(t, DB.Model(&SubscriptionOrder{}).Where("user_id = ?", f.inviter).Update("payment_method", PaymentMethodBalance).Error)
				f.cfg.MonthlyBudgetBP = 10000
			case "daily":
				f.cfg.DailyGlobalFaceCapFen = 3199
			case "monthly":
				f.cfg.MonthlyBudgetBP = 1
			}
			_, err := SetInviteReferralConfig(f.cfg)
			require.NoError(t, err)
			rows := invitePay(t, id, f.plan, "caps")
			require.Len(t, rows, 2)
			assert.Equal(t, "void", rows[0].Status)
			switch reason {
			case "daily", "monthly":
				assert.Equal(t, "budget_cap", rows[0].Reason)
				assert.Equal(t, "budget_cap", rows[1].Reason)
				assert.Equal(t, "void", rows[1].Status)
			default:
				expected := "month_cap"
				if reason == "inviter_unqualified" {
					expected = reason
				}
				assert.Equal(t, expected, rows[0].Reason)
				assert.Equal(t, "pending", rows[1].Status)
			}
		})
	}
}

func TestInviteFreezeAndRefund(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteQuota)
	for _, mode := range []string{"unused", "refund", "cancel", "shadow", "late"} {
		f.cfg.Shadow = mode == "shadow"
		_, err := SetInviteReferralConfig(f.cfg)
		require.NoError(t, err)
		rows := invitePay(t, f.bind(t, mode), f.plan, mode)
		require.Len(t, rows, 2)
		r := rows[1]
		reason := "not_activated"
		switch mode {
		case "refund":
			inviteActivate(t, r)
			require.NoError(t, DB.AutoMigrate(&Task{}, &Channel{}))
			var sub UserSubscription
			require.NoError(t, DB.First(&sub, r.SourceSubscriptionId).Error)
			task := &Task{TaskID: r.SourceTradeNo, UserId: sub.UserId, Quota: 50, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: sub.Id, Execution: &TaskExecutionSnapshot{RequestID: r.SourceTradeNo}}}
			insertTask(t, task)
			delta, err := task.SettleQuota(t.Context(), 0)
			require.NoError(t, err)
			assert.Equal(t, -50, delta)
		case "cancel":
			_, err := AdminInvalidateUserSubscription(r.SourceSubscriptionId)
			require.NoError(t, err)
			reason = "subscription_cancelled"
		case "shadow":
			inviteActivate(t, r)
			reason = "shadow_mode"
		case "late":
			r.SourceCompletedAt++
			inviteActivate(t, r)
		}
		require.NoError(t, MaterializeDueInviteRewards(r.VestAt-1))
		if mode != "cancel" {
			assert.Equal(t, "pending", inviteGrant(t, r.Id).Status)
		}
		require.NoError(t, MaterializeDueInviteRewards(r.VestAt))
		for _, g := range rows {
			got := inviteGrant(t, g.Id)
			assert.Equal(t, "void", got.Status)
			assert.Equal(t, reason, got.Reason)
		}
	}
}

func TestInviteClaimAndClawback(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteQuota)
	id := f.bind(t, "buyer")
	rows := invitePay(t, id, f.plan, "activate")
	require.Len(t, rows, 2)
	inviteActivate(t, rows[0])
	require.NoError(t, MaterializeDueInviteRewards(rows[0].VestAt))
	result, err := InviteClaimQuota(f.inviter)
	require.NoError(t, err)
	assert.Zero(t, result)
	held := inviteGrant(t, rows[0].Id)
	assert.Equal(t, "vested", held.Status)
	assert.Equal(t, held.VestAt+180*inviteDay, held.ExpiresAt)
	result, err = InviteClaimQuota(id)
	require.NoError(t, err)
	assert.Equal(t, InviteClaimResult{1, 8000000, 1600}, result)
	result, err = InviteClaimQuota(id)
	require.NoError(t, err)
	assert.Zero(t, result)
	var sub UserSubscription
	require.NoError(t, DB.First(&sub, held.SourceSubscriptionId).Error)
	assert.Equal(t, f.plan.TotalAmount+8000000, sub.AmountTotal)
	_, err = AdminInvalidateUserSubscription(sub.Id)
	require.NoError(t, err)
	assert.Equal(t, "void", inviteGrant(t, held.Id).Status)
	_, err = AdminDeleteUserSubscription(sub.Id)
	require.ErrorContains(t, err, "cannot be deleted")
	_, err = AdminInvalidateUserSubscription(sub.Id)
	require.NoError(t, err)
	var debts []ApiduoInviteReward
	require.NoError(t, DB.Where("kind = ?", "clawback").Find(&debts).Error)
	require.Len(t, debts, 1)
	assert.EqualValues(t, -8000000, debts[0].Quota)
	assert.EqualValues(t, -1600, debts[0].FaceFen)
	assert.Equal(t, "vested", debts[0].Status)
	code, err := ensureInviteCodeForUser(id)
	require.NoError(t, err)
	f.code = code
	f.plan.PriceAmount = 59
	next := invitePay(t, f.bind(t, "second"), f.plan, "second")
	require.Len(t, next, 2)
	assert.Equal(t, "clawed_back", next[0].Reason)
	assert.EqualValues(t, -1010, inviteGrant(t, debts[0].Id).FaceFen)
	f.plan.PriceAmount = 160
	next = invitePay(t, f.bind(t, "third"), f.plan, "third")
	require.Len(t, next, 2)
	assert.EqualValues(t, 590, next[0].FaceFen)
	assert.EqualValues(t, 2950000, next[0].Quota)
	assert.Equal(t, "applied", inviteGrant(t, debts[0].Id).Status)
}

func TestInviteAutomaticQuota(t *testing.T) {
	for _, source := range []string{"external", "balance", "admin", "expired"} {
		t.Run(source, func(t *testing.T) {
			f := setupInvite(t, "sqlite", InviteQuota)
			rows := invitePay(t, f.bind(t, "buyer"), f.plan, "auto")
			require.Len(t, rows, 2)
			inviteActivate(t, rows[0])
			require.NoError(t, MaterializeDueInviteRewards(rows[0].VestAt))
			switch source {
			case "external":
				require.Empty(t, invitePay(t, f.inviter, f.plan, "next"))
			case "balance":
				require.NoError(t, DB.Model(&User{}).Where("id = ?", f.inviter).Update("quota", 1000000000).Error)
				require.NoError(t, PurchaseSubscriptionWithBalance(f.inviter, 7))
			case "admin":
				_, err := AdminBindSubscription(f.inviter, 7, "")
				require.NoError(t, err)
			case "expired":
				require.NoError(t, MaterializeDueInviteRewards(rows[0].VestAt+180*inviteDay))
				assert.Equal(t, "expired", inviteGrant(t, rows[0].Id).Status)
				return
			}
			r := inviteGrant(t, rows[0].Id)
			assert.Equal(t, "applied", r.Status)
			var sub UserSubscription
			require.NoError(t, DB.First(&sub, r.AppliedSubscriptionId).Error)
			assert.Equal(t, f.inviter, sub.UserId)
			assert.Equal(t, f.plan.TotalAmount+8000000, sub.AmountTotal)
		})
	}
}

func TestInviteCouponDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			f := setupInvite(t, dialect, InviteCoupon)
			id := f.bind(t, "buyer")
			rows := invitePay(t, id, f.plan, "paid")
			require.Len(t, rows, 2)
			inviteActivate(t, rows[0])
			require.NoError(t, MaterializeDueInviteRewards(rows[0].VestAt))
			r := inviteGrant(t, rows[1].Id)
			require.Equal(t, "available", r.Status)
			assert.Equal(t, r.VestAt+75*inviteDay, r.ExpiresAt)
			other := *f.plan
			other.Id = 11
			require.NoError(t, DB.Create(&other).Error)
			f.cfg.CouponEligiblePlanIds = []int{11}
			_, err := SetInviteReferralConfig(f.cfg)
			require.NoError(t, err)
			coupons, err := InviteAvailableCoupons(id, 7)
			require.NoError(t, err)
			require.Len(t, coupons, 1)
			assert.Equal(t, []int{7}, coupons[0].EligiblePlanIds)
			coupons, err = InviteAvailableCoupons(id, 11)
			require.NoError(t, err)
			assert.Empty(t, coupons)
			q, err := QuoteInviteCoupon(id, 7, nil)
			require.NoError(t, err)
			assert.Equal(t, InviteQuote{16000, 0, 16000, 0}, q)
			q, err = QuoteInviteCoupon(id, 7, &r.Id)
			require.NoError(t, err)
			assert.Equal(t, InviteQuote{16000, 800, 15200, r.Id}, q)
			_, err = QuoteInviteCoupon(id, 11, &r.Id)
			require.ErrorIs(t, err, ErrInviteCouponPlan)
			_, err = QuoteInviteCoupon(f.inviter, 7, &r.Id)
			require.ErrorIs(t, err, ErrInviteCouponUnavailable)
			orders := []*SubscriptionOrder{snapshotTestOrder("race1", id, f.plan), snapshotTestOrder("race2", id, f.plan)}
			var errs [2]error
			var wg sync.WaitGroup
			for i := range orders {
				wg.Go(func() { _, errs[i] = InsertOfficialSubscriptionOrderWithCoupon(orders[i], f.plan, id, r.Id, 16000) })
			}
			wg.Wait()
			require.NotEqual(t, errs[0] == nil, errs[1] == nil, "one reservation must succeed: %v", errs)
			for _, err := range errs {
				if err != nil {
					require.ErrorIs(t, err, ErrInviteCouponUnavailable)
				}
			}
			reserved := inviteGrant(t, r.Id)
			assert.Equal(t, "reserved", reserved.Status)
			assert.Greater(t, reserved.ReservedUntil, common.GetTimestamp())
			require.Error(t, VoidInviteReward(r.Id))
			require.NoError(t, DB.Model(&ApiduoInviteReward{}).Where("id = ?", r.Id).Update("reserved_until", 1).Error)
			due, err := DueInviteCouponReservations(common.GetTimestamp())
			require.NoError(t, err)
			assert.Equal(t, []string{reserved.ReservedOrderId}, due)
			require.NoError(t, RecheckInviteCouponReservation(reserved.ReservedOrderId))
			assert.Greater(t, inviteGrant(t, r.Id).ReservedUntil, common.GetTimestamp())
			require.NoError(t, ExpireSubscriptionOrder(reserved.ReservedOrderId, PaymentProviderAlipay))
			assert.Equal(t, "available", inviteGrant(t, r.Id).Status)
			order := snapshotTestOrder("discount", id, f.plan)
			money, err := InsertOfficialSubscriptionOrderWithCoupon(order, f.plan, id, r.Id, 16000)
			require.NoError(t, err)
			assert.Equal(t, "152.00", money.StringFixed(2))
			assert.EqualValues(t, 152, order.Money)
			var original SubscriptionPlan
			require.NoError(t, common.UnmarshalJsonStr(order.PlanSnapshot, &original))
			assert.EqualValues(t, 160, original.PriceAmount)
			_, err = InsertOfficialSubscriptionOrderWithCoupon(snapshotTestOrder("double", id, f.plan), f.plan, id, r.Id, 16000)
			require.ErrorIs(t, err, ErrInviteCouponUnavailable)
			require.ErrorIs(t, CompleteOfficialSubscriptionOrder("discount", "", PaymentProviderAlipay, "", decimal.NewFromInt(160)), ErrTopUpAmountMismatch)
			for range 2 {
				require.NoError(t, CompleteOfficialSubscriptionOrder("discount", "", PaymentProviderAlipay, "", money))
			}
			applied := inviteGrant(t, r.Id)
			assert.Equal(t, "applied", applied.Status)
			assert.Equal(t, order.Id, applied.AppliedOrderId)
			assert.Empty(t, applied.ReservedOrderId)
			require.Error(t, VoidInviteReward(r.Id))
			_, err = AdminDeleteUserSubscription(r.SourceSubscriptionId)
			require.ErrorContains(t, err, "cannot be deleted")
			assert.Equal(t, "applied", inviteGrant(t, r.Id).Status)
			_, err = AdminInvalidateUserSubscription(r.SourceSubscriptionId)
			require.NoError(t, err)
			assert.Equal(t, "void", inviteGrant(t, rows[0].Id).Status)
			var debt ApiduoInviteReward
			require.NoError(t, DB.Where("kind = ? AND beneficiary_user_id = ?", "clawback", id).First(&debt).Error)
			assert.EqualValues(t, -800, debt.FaceFen)
			assert.Equal(t, InviteCoupon, debt.Asset)
			require.Error(t, VoidInviteReward(debt.Id))
		})
	}
}

func TestInviteCouponCancellationAndExpiry(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteCoupon)
	id := f.bind(t, "buyer")
	rows := invitePay(t, id, f.plan, "source")
	require.Len(t, rows, 2)
	inviteActivate(t, rows[0])
	require.NoError(t, MaterializeDueInviteRewards(rows[0].VestAt))
	for _, r := range rows {
		order := snapshotTestOrder(r.Party, r.BeneficiaryUserId, f.plan)
		_, err := InsertOfficialSubscriptionOrderWithCoupon(order, f.plan, r.BeneficiaryUserId, r.Id, 16000)
		require.NoError(t, err)
	}
	require.NoError(t, DB.Model(&ApiduoInviteReward{}).Where("id = ?", rows[0].Id).Update("expires_at", common.GetTimestamp()).Error)
	require.NoError(t, ExpireSubscriptionOrder("inviter", PaymentProviderAlipay))
	assert.Equal(t, "expired", inviteGrant(t, rows[0].Id).Status)
	_, err := QuoteInviteCoupon(f.inviter, 7, &rows[0].Id)
	require.ErrorIs(t, err, ErrInviteCouponUnavailable)
	_, err = AdminInvalidateUserSubscription(rows[1].SourceSubscriptionId)
	require.NoError(t, err)
	assert.Equal(t, common.TopUpStatusExpired, GetSubscriptionOrderByTradeNo("invitee").Status)
	cancelled := inviteGrant(t, rows[1].Id)
	assert.Equal(t, "void", cancelled.Status)
	assert.Zero(t, cancelled.ReservedUntil)
	assert.Empty(t, cancelled.ReservedOrderId)
}

func TestInviteAdminVoid(t *testing.T) {
	setupInvite(t, "sqlite", InviteQuota)
	for i, status := range []string{"pending", "available", "vested", "reserved", "applied", "expired", "void"} {
		row := ApiduoInviteReward{SourceOrderId: i + 1, Kind: "grant", Party: "inviter", Asset: InviteQuota, Status: status}
		require.NoError(t, DB.Create(&row).Error)
		err := VoidInviteReward(row.Id)
		if i < 3 {
			require.NoError(t, err)
			assert.Equal(t, "admin_void", inviteGrant(t, row.Id).Reason)
			require.Error(t, VoidInviteReward(row.Id))
		} else {
			require.ErrorContains(t, err, "Only pending or unused rewards")
			assert.Equal(t, status, inviteGrant(t, row.Id).Status)
		}
	}
}

func TestInviteConcurrentFirstPurchaseDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			f := setupInvite(t, dialect, InviteQuota)
			user := createCodingPlanMatrixUser(t, "race", 0)
			order := snapshotTestOrder("racepay", user.Id, f.plan)
			require.NoError(t, order.InsertWithPlanSnapshot(f.plan))
			var bindErr, payErr error
			var wg sync.WaitGroup
			wg.Go(func() { _, bindErr = BindInvite(user.Id, f.code) })
			wg.Go(func() { payErr = CompleteSubscriptionOrder(order.TradeNo, "", PaymentProviderAlipay, "") })
			wg.Wait()
			require.NoError(t, payErr)
			var count int64
			require.NoError(t, DB.Model(&ApiduoInviteReward{}).Where("invitee_user_id = ?", user.Id).Count(&count).Error)
			_, err := BindInvite(user.Id, f.code)
			if bindErr == nil {
				require.NoError(t, err)
				assert.EqualValues(t, 2, count)
			} else {
				require.ErrorContains(t, bindErr, "successful Coding purchase")
				require.ErrorContains(t, err, "successful Coding purchase")
				assert.Zero(t, count)
			}
			require.Empty(t, invitePay(t, user.Id, f.plan, "second"))
		})
	}
}

func TestInviteConcurrentCapsDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			f := setupInvite(t, dialect, InviteQuota)
			second := createCodingPlanMatrixUser(t, "second", 0)
			history := snapshotTestOrder("other-paid", second.Id, f.plan)
			history.Status, history.CompleteTime = "success", common.GetTimestamp()
			require.NoError(t, history.InsertWithPlanSnapshot(f.plan))
			otherCode, err := ensureInviteCodeForUser(second.Id)
			require.NoError(t, err)
			for _, capType := range []string{"month_cap", "budget_cap"} {
				f.cfg.Inviter30dMaxGrants = 1
				if capType == "budget_cap" {
					f.cfg.Inviter30dMaxGrants = 5
					// 上轮共三份，本轮只够一笔双边奖励。
					f.cfg.DailyGlobalFaceCapFen = 5 * 1600
				}
				_, err = SetInviteReferralConfig(f.cfg)
				require.NoError(t, err)
				var orders [2]*SubscriptionOrder
				for i := range orders {
					name := fmt.Sprintf("%s%d", capType, i)
					if capType == "budget_cap" && i == 1 {
						f.code = otherCode
					}
					orders[i] = snapshotTestOrder(name, f.bind(t, name), f.plan)
					require.NoError(t, orders[i].InsertWithPlanSnapshot(f.plan))
				}
				var wg sync.WaitGroup
				var errs [2]error
				start := make(chan struct{})
				for i, o := range orders {
					wg.Go(func() { <-start; errs[i] = CompleteSubscriptionOrder(o.TradeNo, "", PaymentProviderAlipay, "") })
				}
				close(start)
				wg.Wait()
				for _, err := range errs {
					require.NoError(t, err)
				}
				var rows []ApiduoInviteReward
				require.NoError(t, DB.Where("source_order_id IN ?", []int{orders[0].Id, orders[1].Id}).Find(&rows).Error)
				require.Len(t, rows, 4)
				voided := 0
				for _, r := range rows {
					if r.Status == "void" {
						assert.Equal(t, capType, r.Reason)
						if capType == "month_cap" {
							assert.Equal(t, "inviter", r.Party)
						}
						voided++
					}
				}
				if capType == "month_cap" {
					assert.Equal(t, 1, voided)
				} else {
					assert.Equal(t, 2, voided)
				}
			}
		})
	}
}

func TestInviteActivationWindowAndClaimDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			f := setupInvite(t, dialect, InviteQuota)
			f.cfg.HoldDays = 2
			_, err := SetInviteReferralConfig(f.cfg)
			require.NoError(t, err)
			id := f.bind(t, "early")
			rows := invitePay(t, id, f.plan, "early-pay")
			require.Len(t, rows, 2)
			r := rows[1]
			require.NoError(t, MaterializeDueInviteRewards(r.VestAt))
			assert.Equal(t, "pending", inviteGrant(t, r.Id).Status)
			inviteActivate(t, r)
			require.NoError(t, MaterializeDueInviteRewards(r.SourceCompletedAt+7*inviteDay))
			assert.Equal(t, "vested", inviteGrant(t, r.Id).Status)
			var wg sync.WaitGroup
			var result [2]InviteClaimResult
			var errs [2]error
			for i := range result {
				wg.Go(func() { result[i], errs[i] = InviteClaimQuota(id) })
			}
			wg.Wait()
			require.NoError(t, errs[0])
			require.NoError(t, errs[1])
			assert.Equal(t, 1, result[0].AppliedCount+result[1].AppliedCount)
			var sub UserSubscription
			require.NoError(t, DB.First(&sub, r.SourceSubscriptionId).Error)
			assert.Equal(t, f.plan.TotalAmount+8000000, sub.AmountTotal)
		})
	}
}

func TestInviteDiscountedFirstOrderRollbackAndRetry(t *testing.T) {
	f := setupInvite(t, "sqlite", InviteCoupon)
	id := f.bind(t, "discounted")
	coupon := ApiduoInviteReward{
		Kind: "grant", Party: "inviter", Asset: InviteCoupon, Status: "available", BeneficiaryUserId: id,
		SourceOrderId: 700, FaceFen: 800, EligiblePlanIds: "[7]", ExpiresAt: common.GetTimestamp() + 3600,
	}
	require.NoError(t, DB.Create(&coupon).Error)
	order := snapshotTestOrder("discounted-first", id, f.plan)
	money, err := InsertOfficialSubscriptionOrderWithCoupon(order, f.plan, id, coupon.Id, 16000)
	require.NoError(t, err)
	f.cfg.RewardAsset = InviteQuota
	_, err = SetInviteReferralConfig(f.cfg)
	require.NoError(t, err)
	// 模拟第二侧写入冲突，验证订单、首购、第一侧奖励和券核销共同回滚。
	conflict := ApiduoInviteReward{Kind: "grant", SourceOrderId: order.Id, Party: "invitee", Asset: InviteQuota, Status: "void"}
	require.NoError(t, DB.Create(&conflict).Error)
	require.Error(t, CompleteOfficialSubscriptionOrder(order.TradeNo, "", PaymentProviderAlipay, "", money))
	assert.Equal(t, "pending", GetSubscriptionOrderByTradeNo(order.TradeNo).Status)
	assert.Equal(t, "reserved", inviteGrant(t, coupon.Id).Status)
	var count int64
	for _, row := range []any{&UserSubscription{}, &ApiduoInvitePurchaseClaim{}, &TopUp{}} {
		require.NoError(t, DB.Model(row).Where("user_id = ?", id).Count(&count).Error)
		assert.Zero(t, count)
	}
	require.NoError(t, DB.Delete(&conflict).Error)
	require.NoError(t, CompleteOfficialSubscriptionOrder(order.TradeNo, "", PaymentProviderAlipay, "", money))
	assert.Equal(t, "applied", inviteGrant(t, coupon.Id).Status)
	var grants []ApiduoInviteReward
	require.NoError(t, DB.Where("source_order_id = ?", order.Id).Find(&grants).Error)
	require.Len(t, grants, 2)
	for _, r := range grants {
		assert.EqualValues(t, 15200, r.PaidFen)
		assert.EqualValues(t, 1600, r.FaceFen)
		assert.EqualValues(t, 8000000, r.Quota)
	}
}
