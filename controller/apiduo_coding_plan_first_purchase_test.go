package controller

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newFirstPurchaseTestUser(t *testing.T, username string, quota int) *model.User {
	t.Helper()
	user := &model.User{
		Username:    username,
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AffCode:     username,
		Quota:       quota,
		AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(user).Error)
	return user
}

func TestAdminCodingPlanFirstPurchaseOnlyRoundTrip(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/plans", map[string]any{"title": "Lite"}))
	require.True(t, envelope.Success, envelope.Message)
	var draft CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &draft))
	assert.False(t, draft.FirstPurchaseOnly)

	body := validCodingPlanBody()
	body["title"] = "Lite"
	body["enabled"] = true
	body["max_purchase_per_user"] = 1
	body["first_purchase_only"] = true
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(draft.Id), body))
	require.True(t, envelope.Success, envelope.Message)
	var saved CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &saved))
	assert.True(t, saved.FirstPurchaseOnly)
	assert.True(t, reloadCodingPlan(t, draft.Id).FirstPurchaseOnly)

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success, envelope.Message)
	var payload struct {
		Plans []CodingPlanAdminView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &payload))
	require.Len(t, payload.Plans, 1)
	assert.True(t, payload.Plans[0].FirstPurchaseOnly)

	// 省略 first_purchase_only 的部分更新保持原值，显式 false 才清除。
	reloaded := reloadCodingPlan(t, draft.Id)
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequestRaw(engine, http.MethodPut, "/plans/"+codingPlanID(draft.Id), map[string]any{
		"coding_version": reloaded.CodingVersion,
		"subtitle":       "first open only",
	}))
	require.True(t, envelope.Success, envelope.Message)
	assert.True(t, reloadCodingPlan(t, draft.Id).FirstPurchaseOnly, "省略字段不应清除首开标记")

	reloaded = reloadCodingPlan(t, draft.Id)
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequestRaw(engine, http.MethodPut, "/plans/"+codingPlanID(draft.Id), map[string]any{
		"coding_version":      reloaded.CodingVersion,
		"first_purchase_only": false,
	}))
	require.True(t, envelope.Success, envelope.Message)
	assert.False(t, reloadCodingPlan(t, draft.Id).FirstPurchaseOnly)
}

func TestUserListCodingPlansFirstPurchaseCountIsPerPlanHistory(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	pro := purchaseTestCodingPlan()
	pro.Title = "Pro"
	require.NoError(t, model.DB.Create(pro).Error)
	lite := purchaseTestCodingPlan()
	lite.Title = "Lite"
	lite.FirstPurchaseOnly = true
	lite.MaxPurchasePerUser = 1
	require.NoError(t, model.DB.Create(lite).Error)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	fresh := newFirstPurchaseTestUser(t, "fp-view-fresh", 0)
	proBuyer := newFirstPurchaseTestUser(t, "fp-view-pro-buyer", 0)
	liteExpired := newFirstPurchaseTestUser(t, "fp-view-lite-expired", 0)
	litePending := newFirstPurchaseTestUser(t, "fp-view-lite-pending", 0)

	now := common.GetTimestamp()
	require.NoError(t, model.DB.Create(&model.UserSubscription{
		UserId: proBuyer.Id, PlanId: pro.Id, StartTime: now - 3600, EndTime: now + 24*3600, Status: "active",
	}).Error)
	require.NoError(t, model.DB.Create(&model.UserSubscription{
		UserId: liteExpired.Id, PlanId: lite.Id, StartTime: now - 40*24*3600, EndTime: now - 24*3600, Status: "active",
	}).Error)
	require.NoError(t, model.DB.Create(&model.SubscriptionOrder{
		UserId: litePending.Id, PlanId: lite.Id, Money: 9.9, TradeNo: "fp-view-pending", Status: common.TopUpStatusPending,
	}).Error)

	readLite := func(userId int) CodingPlanPublicView {
		t.Helper()
		recorder := codingPlanUserRequest(engine, http.MethodGet, "/coding-plans", userId, nil)
		envelope := decodeCodingPlanEnvelope(t, recorder)
		require.True(t, envelope.Success, envelope.Message)
		var payload struct {
			Plans []CodingPlanPublicView `json:"plans"`
		}
		require.NoError(t, json.Unmarshal(envelope.Data, &payload))
		for _, plan := range payload.Plans {
			if plan.Id == lite.Id {
				return plan
			}
		}
		t.Fatalf("Lite plan not found in catalog: %+v", payload.Plans)
		return CodingPlanPublicView{}
	}

	view := readLite(fresh.Id)
	assert.True(t, view.FirstPurchaseOnly)
	assert.Equal(t, 0, view.PurchasedCount, "新账号未使用首开资格")

	view = readLite(proBuyer.Id)
	assert.Equal(t, 0, view.PurchasedCount, "买过其它档位不占用本档首开资格")

	view = readLite(liteExpired.Id)
	assert.Equal(t, 1, view.PurchasedCount, "已过期 Lite 订阅仍占用本档首开资格")
	view = readLite(litePending.Id)
	assert.Equal(t, 0, view.PurchasedCount, "未支付订单不占用首开资格")
}

func TestBalancePayFirstPurchaseOnlyScopedToThisPlan(t *testing.T) {
	engine := setupCodingPurchaseAPI(t)
	existing := newFirstPurchaseTestUser(t, "fp-existing", 120000000)
	buyer := newFirstPurchaseTestUser(t, "fp-balance", 120000000)

	normalPlan := purchaseTestCodingPlan()
	normalPlan.Title = "Pro"
	normalPlan.PriceAmount = 49
	normalPlan.MaxPurchasePerUser = 1
	require.NoError(t, model.DB.Create(normalPlan).Error)

	lite := purchaseTestCodingPlan()
	lite.Title = "Lite"
	lite.PriceAmount = 9.9
	lite.MaxPurchasePerUser = 1
	lite.FirstPurchaseOnly = true
	require.NoError(t, model.DB.Create(lite).Error)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	// 已买过 Pro 的账号仍可首次购买 Lite（首开资格只按本计划历史判定）。
	recorder := codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", existing.Id, map[string]any{"plan_id": normalPlan.Id})
	envelope := decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	recorder = codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", existing.Id, map[string]any{"plan_id": lite.Id})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, "买过其它档位后仍可首开 Lite: "+envelope.Message)

	// 取消订阅后再次购买 Lite 被拒，且不再扣款。
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).
		Where("user_id = ? AND plan_id = ?", existing.Id, lite.Id).
		Update("status", "cancelled").Error)
	var before model.User
	require.NoError(t, model.DB.First(&before, existing.Id).Error)
	recorder = codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", existing.Id, map[string]any{"plan_id": lite.Id})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Purchase limit for this plan has been reached")
	var after model.User
	require.NoError(t, model.DB.First(&after, existing.Id).Error)
	assert.Equal(t, before.Quota, after.Quota, "首开拒绝时不得扣款")

	// 新账号首开 Lite 成功后取消，再买同样被拒；其它档位正常可买。
	recorder = codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", buyer.Id, map[string]any{"plan_id": lite.Id})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).
		Where("user_id = ? AND plan_id = ?", buyer.Id, lite.Id).
		Update("status", "cancelled").Error)
	recorder = codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", buyer.Id, map[string]any{"plan_id": lite.Id})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Purchase limit for this plan has been reached")

	recorder = codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", buyer.Id, map[string]any{"plan_id": normalPlan.Id})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, "买过 Lite 后仍可正常购买其它档位: "+envelope.Message)

	var liteCount int64
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).
		Where("user_id IN ? AND plan_id = ?", []int{existing.Id, buyer.Id}, lite.Id).
		Count(&liteCount).Error)
	assert.EqualValues(t, 2, liteCount, "两个账号各只产生一条 Lite 订阅")
}
