package controller

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type inviteAPI struct {
	engine   *gin.Engine
	id, role int
	cookie   *http.Cookie
}

func (a *inviteAPI) request(t *testing.T, method, path string, body any) (map[string]any, *http.Cookie) {
	t.Helper()
	raw, err := common.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148")
	if a.cookie != nil {
		req.AddCookie(a.cookie)
	}
	rec := httptest.NewRecorder()
	a.engine.ServeHTTP(rec, req)
	require.Equal(t, 200, rec.Code)
	var response map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
	var cookie *http.Cookie
	if cookies := rec.Result().Cookies(); len(cookies) > 0 {
		cookie = cookies[0]
	}
	return response, cookie
}

func (a *inviteAPI) success(t *testing.T, method, path string, body any) map[string]any {
	t.Helper()
	resp, _ := a.request(t, method, path, body)
	require.Equal(t, true, resp["success"], resp)
	return resp["data"].(map[string]any)
}

func setupInviteAPI(t *testing.T) *inviteAPI {
	t.Helper()
	e := setupCodingPurchaseAPI(t)
	require.NoError(t, model.DB.AutoMigrate(&model.CodingPlanReservation{}, &model.Log{}))
	require.NoError(t, model.SetCodingPlanEnabled(true))
	_, err := model.SetCodingPlanCurrencySetting(model.CodingPlanCurrencySetting{Mode: "CNY", Rate: 1})
	require.NoError(t, err)
	plan := purchaseTestCodingPlan()
	plan.Id, plan.PriceAmount, plan.MaxPurchasePerUser = 7, 160, 0
	require.NoError(t, model.DB.Create(plan).Error)
	for i, name := range []string{"Nora", "Ada", "Carol"} {
		require.NoError(t, model.DB.Create(&model.User{Id: i + 1, Username: name, Status: common.UserStatusEnabled, AffCode: "aff-" + name}).Error)
	}
	require.NoError(t, model.DB.Create(&model.SubscriptionOrder{UserId: 1, PlanId: 7, TradeNo: "original", PaymentProvider: "wxpay", PaymentMethod: "wxpay", Money: 160, Status: "success", CompleteTime: common.GetTimestamp(), PlanSnapshot: model.EncodeSubscriptionPlanSnapshot(plan)}).Error)
	a := &inviteAPI{engine: e, id: 1, role: common.RoleRootUser}
	e.Use(func(c *gin.Context) { c.Set("id", a.id); c.Set("role", a.role); c.Next() })
	e.GET("/settings", AdminGetInviteSettings)
	e.PUT("/settings", AdminUpdateInviteSettings)
	e.GET("/rewards", AdminListInviteRewards)
	e.POST("/rewards/:id/void", AdminVoidInviteReward)
	e.POST("/touch", UserInviteTouch)
	e.GET("/self", UserInviteSelf)
	e.POST("/bind", UserInviteBind)
	e.POST("/claim", UserInviteClaim)
	e.GET("/coupons", UserInviteCoupons)
	e.POST("/quote", UserInviteQuote)
	e.POST("/pay", SubscriptionRequestEpay)
	return a
}

func TestInviteSettingsAndAttributionAPI(t *testing.T) {
	a := setupInviteAPI(t)
	a.role = common.RoleAdminUser
	defaults := a.success(t, "GET", "/settings", nil)
	assert.Equal(t, false, defaults["enabled"])
	assert.Equal(t, true, defaults["shadow"])
	cfg := model.DefaultInviteReferralConfig()
	cfg.Enabled, cfg.Shadow = true, false
	resp, _ := a.request(t, "PUT", "/settings", cfg)
	assert.Equal(t, "Only root users can change invite settings", resp["message"])
	a.role = common.RoleRootUser
	saved := a.success(t, "PUT", "/settings", cfg)
	assert.Equal(t, saved, a.success(t, "GET", "/settings", nil))
	self := a.success(t, "GET", "/self", nil)
	code := self["code"].(string)
	require.Len(t, code, 8)
	assert.Equal(t, true, self["eligible_to_invite"])
	assert.Equal(t, false, self["eligible_to_be_invited"])
	assert.NotContains(t, self["config"], "allow_inviter_ids")
	assert.Equal(t, code, a.success(t, "GET", "/self", nil)["code"])
	a.id = 2
	input := gin.H{"code": strings.ToLower(" " + code[:3] + "- " + code[3:])}
	resp, cookie := a.request(t, "POST", "/touch", input)
	require.Equal(t, true, resp["success"])
	assert.Equal(t, gin.H{"valid": true, "inviter_name": "N***a", "asset": "coding_quota"}, gin.H(resp["data"].(map[string]any)))
	require.NotNil(t, cookie)
	assert.Equal(t, "__Host-tp_inv", cookie.Name)
	assert.True(t, cookie.Secure && cookie.HttpOnly)
	assert.Equal(t, "/", cookie.Path)
	assert.Empty(t, cookie.Domain)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	assert.Equal(t, 2592000, cookie.MaxAge)
	a.cookie = cookie
	self = a.success(t, "GET", "/self", nil)
	assert.Equal(t, true, self["eligible_to_be_invited"])
	assert.Equal(t, code, self["candidate"].(map[string]any)["code"])
	require.NoError(t, model.DB.Create(&model.ApiduoInviteCode{UserId: 3, Code: "ABCDEFGH"}).Error)
	invalid := map[string]any{"valid": false}
	for _, bad := range []string{"ABCDEFGH", "invalid"} {
		assert.Equal(t, invalid, a.success(t, "POST", "/touch", gin.H{"code": bad}))
	}
	require.NoError(t, model.DB.Create(&model.SubscriptionOrder{UserId: 3, TradeNo: "second", PaymentProvider: "alipay", PaymentMethod: "alipay", Money: 160, Status: "success"}).Error)
	resp, replacement := a.request(t, "POST", "/touch", gin.H{"code": "ABCDEFGH"})
	assert.Equal(t, true, resp["data"].(map[string]any)["valid"])
	assert.Nil(t, replacement)
	assert.Equal(t, code, a.success(t, "GET", "/self", nil)["candidate"].(map[string]any)["code"])
	cfg.AllowInviterIds = []int{1}
	a.success(t, "PUT", "/settings", cfg)
	assert.Equal(t, invalid, a.success(t, "POST", "/touch", gin.H{"code": "ABCDEFGH"}))
	require.NoError(t, model.DB.Model(&model.ApiduoInviteCode{}).Where("user_id = ?", 1).Update("status", "disabled").Error)
	assert.Equal(t, invalid, a.success(t, "POST", "/touch", input))
	require.NoError(t, model.DB.Model(&model.ApiduoInviteCode{}).Where("user_id = ?", 1).Update("status", "active").Error)
	expired, err := common.Marshal(inviteTouchPayload{Code: code, Nonce: "test", Exp: common.GetTimestamp() - 1})
	require.NoError(t, err)
	part := base64.RawURLEncoding.EncodeToString(expired)
	for _, value := range []string{cookie.Value + "ff", part + "." + hex.EncodeToString(inviteSignature(part))} {
		a.cookie = &http.Cookie{Name: inviteCookieName, Value: value}
		assert.Nil(t, a.success(t, "GET", "/self", nil)["candidate"])
		_, replacement = a.request(t, "POST", "/touch", input)
		assert.NotNil(t, replacement)
	}
	a.cookie = cookie
	assert.Equal(t, true, a.success(t, "POST", "/bind", input)["linked"])
	self = a.success(t, "GET", "/self", nil)
	assert.Equal(t, "N***a", self["inviter"].(map[string]any)["name"])
	assert.Nil(t, self["candidate"])
	assert.Equal(t, "already_bound", self["ineligible_reason"])
	assert.EqualValues(t, 0, a.success(t, "POST", "/claim", nil)["applied_count"])
	assert.EqualValues(t, 16000, a.success(t, "POST", "/quote", gin.H{"plan_id": 7})["payable_fen"])
	order := model.SubscriptionOrder{PlanId: 7, UserId: 2, TradeNo: "paid", PaymentProvider: "wxpay", PaymentMethod: "wxpay", Money: 160, Status: "pending"}
	plan, err := model.GetSubscriptionPlanById(7)
	require.NoError(t, err)
	require.NoError(t, order.InsertWithPlanSnapshot(plan))
	require.NoError(t, model.CompleteOfficialSubscriptionOrder("paid", "", "wxpay", "", decimal.NewFromInt(160)))
	a.id = 1
	self = a.success(t, "GET", "/self", nil)
	stats := self["stats"].(map[string]any)
	assert.EqualValues(t, 1, stats["confirmed"])
	assert.EqualValues(t, 1, stats["pending"])
	reward := self["rewards"].([]any)[0].(map[string]any)
	assert.Equal(t, "A***a", reward["invitee_name"])
	assert.NotContains(t, reward, "source_trade_no")
	assert.NotContains(t, reward, "invitee_user_id")
	list := a.success(t, "GET", "/rewards?page=2&page_size=1&status=pending&kind=grant&asset=coding_quota", nil)
	assert.EqualValues(t, 2, list["total"])
	items := list["items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, reward["id"], items[0].(map[string]any)["id"])
	resp, _ = a.request(t, "POST", "/rewards/"+strconv.Itoa(int(reward["id"].(float64)))+"/void", nil)
	assert.Equal(t, true, resp["success"])
	assert.Equal(t, reward["id"], resp["data"].(map[string]any)["id"])
	var actions []string
	require.NoError(t, model.DB.Model(&model.AuditLog{}).Order("id asc").Pluck("action", &actions).Error)
	assert.Equal(t, []string{"coding_plan_invite.settings", "coding_plan_invite.settings", "coding_plan_invite.reward_void"}, actions)
}

func TestInviteCouponOfficialAlipayAPI(t *testing.T) {
	a := setupInviteAPI(t)
	cfg := model.DefaultInviteReferralConfig()
	cfg.Enabled, cfg.Shadow, cfg.RewardAsset, cfg.CouponEligiblePlanIds = true, false, model.InviteCoupon, []int{7}
	cfg.Providers = []string{model.PaymentProviderAlipay, model.PaymentProviderWechatPay}
	bad := cfg
	bad.Providers = []string{model.PaymentProviderAlipay, model.PaymentProviderEpay}
	resp, _ := a.request(t, "PUT", "/settings", bad)
	assert.Equal(t, "Coupons can only be earned with Alipay or WeChat Pay", resp["message"])
	a.success(t, "PUT", "/settings", cfg)
	a.id = 2
	r := model.ApiduoInviteReward{SourceOrderId: 1, Party: "invitee", BeneficiaryUserId: 2, Kind: "grant", Asset: "coupon", Status: "available", FaceFen: 800, EligiblePlanIds: "[7]", ExpiresAt: common.GetTimestamp() + 3600}
	require.NoError(t, model.DB.Create(&r).Error)
	coupons := a.success(t, "GET", "/coupons?plan_id=7", nil)
	assert.Len(t, coupons["coupons"], 1)
	body := gin.H{"coupon_id": r.Id, "plan_id": 7, "payment_method": "epay"}
	quote := a.success(t, "POST", "/quote", body)
	assert.EqualValues(t, 15200, quote["payable_fen"])
	resp, _ = a.request(t, "POST", "/pay", body)
	assert.Equal(t, "Coupon is only supported for Alipay or WeChat Pay", resp["message"])
	payment := operation_setting.GetPaymentSetting()
	old, methods := *payment, operation_setting.PayMethods
	t.Cleanup(func() { *payment = old; operation_setting.PayMethods = methods })
	payment.AlipayAppId = "2026000000000042"
	payment.AlipayPrivateKey, payment.AlipayPublicKey = generateOfficialPaymentTestKeys(t)
	operation_setting.PayMethods = []map[string]string{{"name": "Alipay", "type": "alipay"}}
	body["payment_method"] = "alipay"
	resp, _ = a.request(t, "POST", "/pay", body)
	require.Equal(t, "success", resp["message"])
	data := resp["data"].(map[string]any)
	assert.Equal(t, "152.00", data["amount"])
	link, err := url.Parse(data["pay_url"].(string))
	require.NoError(t, err)
	var biz struct {
		TotalAmount string `json:"total_amount"`
	}
	require.NoError(t, common.UnmarshalJsonStr(link.Query().Get("biz_content"), &biz))
	assert.Equal(t, "152.00", biz.TotalAmount)
	order := model.GetSubscriptionOrderByTradeNo(data["trade_no"].(string))
	require.NotNil(t, order)
	assert.EqualValues(t, 152, order.Money)
	require.NoError(t, model.DB.Model(&r).Update("reserved_until", 1).Error)
	payment.AlipayAppId = ""
	service.ReconcileInviteCouponReservations(t.Context())
	require.NoError(t, model.DB.First(&r, r.Id).Error)
	assert.Equal(t, "reserved", r.Status)
	assert.Greater(t, r.ReservedUntil, common.GetTimestamp())
	require.NoError(t, model.CompleteOfficialSubscriptionOrder(order.TradeNo, "", "alipay", "", decimal.NewFromInt(152)))
	require.NoError(t, model.DB.First(&r, r.Id).Error)
	assert.Equal(t, "applied", r.Status)
}

func TestInvitePATScopeAndSession(t *testing.T) {
	user, legacy := setupAccessTokenAudit(t)
	wallet, _ := createScopedAccessToken(t, user.Id, 0, "wallet:read", "wallet:write")
	billing, _ := createScopedAccessToken(t, user.Id, 0, "billing:read")
	_, session := createAccessTokenTestSession(t, user.Id, "invite-browser")
	engine := gin.New()
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	const base = "/api/apiduo/coding-plan/invite"
	const admin = "/api/apiduo/admin/coding/invite"
	engine.GET(base+"/self", middleware.UserAuth(), ok)
	engine.POST(base+"/quote", middleware.UserAuth(), ok)
	engine.POST(base+"/claim", middleware.UserAuth(), ok)
	engine.POST(base+"/bind", middleware.UserAuth(), ok)
	engine.GET(admin+"/settings", middleware.AdminAuth(), ok)
	engine.PUT(admin+"/settings", middleware.AdminAuth(), ok)
	for _, path := range []string{"/claim", "/bind"} {
		for _, credential := range []string{wallet, legacy} {
			rec := accessTokenRequest(engine, "POST", base+path, credential, "", "{}")
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Contains(t, rec.Body.String(), "AUTH_SESSION_REQUIRED")
		}
		assert.Equal(t, http.StatusNoContent, accessTokenRequest(engine, "POST", base+path, session, "", "{}").Code)
	}
	for _, tc := range []struct {
		method, path, credential string
		status                   int
	}{
		{"GET", base + "/self", wallet, 204}, {"POST", base + "/quote", wallet, 204},
		{"POST", base + "/quote", billing, 403}, {"GET", admin + "/settings", billing, 204},
		{"PUT", admin + "/settings", billing, 403}, {"GET", admin + "/settings", wallet, 403},
	} {
		rec := accessTokenRequest(engine, tc.method, tc.path, tc.credential, "", "{}")
		assert.Equal(t, tc.status, rec.Code, "%s %s", tc.method, tc.path)
	}
}
