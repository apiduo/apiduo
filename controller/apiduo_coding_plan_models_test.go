package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCodingPlanModelsContext(recorder *httptest.ResponseRecorder, path, modelName string, withSubscription bool) *gin.Context {
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
	if modelName != "" {
		ctx.Params = gin.Params{{Key: "model", Value: modelName}}
	}
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "coding")
	if !withSubscription {
		return ctx
	}
	common.SetContextKey(ctx, constant.ContextKeyTokenGroup, "coding")
	ctx.Set(model.CodingPlanSubscriptionContextKey, &model.UserSubscription{
		CodingEnabled:       true,
		CodingModelPrefixes: model.EncodeCodingStringList([]string{"gpt-4o", "claude-sonnet-*"}),
	})
	return ctx
}

func TestListModelsCodingPlanFiltersBySubscriptionPrefixes(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "coding", Model: "gpt-4o", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "gpt-4o-mini", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "claude-sonnet-4-5", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "glm-5-4", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "qwen3.8-max", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ListModels(newCodingPlanModelsContext(recorder, "/v1/models", "", true), constant.ChannelTypeOpenAI)
	ids := decodeListModelsResponse(t, recorder)
	assert.Equal(t, map[string]struct{}{
		"gpt-4o":            {},
		"claude-sonnet-4-5": {},
	}, ids, "Coding Plan 令牌只看到 coding 分组内且命中快照前缀的模型")

	anthropicRecorder := httptest.NewRecorder()
	ListModels(newCodingPlanModelsContext(anthropicRecorder, "/v1/models", "", true), constant.ChannelTypeAnthropic)
	var anthropic struct {
		Data []dto.AnthropicModel `json:"data"`
	}
	require.NoError(t, json.Unmarshal(anthropicRecorder.Body.Bytes(), &anthropic))
	anthropicIDs := make([]string, 0, len(anthropic.Data))
	for _, item := range anthropic.Data {
		anthropicIDs = append(anthropicIDs, item.ID)
	}
	assert.ElementsMatch(t, []string{"gpt-4o", "claude-sonnet-4-5"}, anthropicIDs, "Anthropic 列表形状同样按订阅白名单收敛")

	ordinaryRecorder := httptest.NewRecorder()
	ordinaryCtx, _ := gin.CreateTestContext(ordinaryRecorder)
	ordinaryCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ordinaryCtx, constant.ContextKeyUserGroup, "default")
	ListModels(ordinaryCtx, constant.ChannelTypeOpenAI)
	ordinaryIDs := decodeListModelsResponse(t, ordinaryRecorder)
	assert.Equal(t, map[string]struct{}{"qwen3.8-max": {}}, ordinaryIDs, "普通令牌不受 Coding Plan 白名单影响")
}

// TestListModelsCodingPlanMergesCurrentCommonPrefixes 验证后台新增通用前缀后，
// 未重刷快照的存量订阅也能立即看到并检索到新模型，且不影响快照原有的可见范围。
func TestListModelsCodingPlanMergesCurrentCommonPrefixes(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	_, err := model.SetCodingPlanCommonModelPrefixes([]string{"glm-5*"})
	require.NoError(t, err)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "coding", Model: "gpt-4o", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "glm-5", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "deepseek-x", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ListModels(newCodingPlanModelsContext(recorder, "/v1/models", "", true), constant.ChannelTypeOpenAI)
	ids := decodeListModelsResponse(t, recorder)
	assert.Equal(t, map[string]struct{}{"gpt-4o": {}, "glm-5": {}}, ids,
		"后台新增通用前缀后存量订阅无需重刷快照即可见；快照原有前缀继续生效")

	allowedRecorder := httptest.NewRecorder()
	RetrieveModel(newCodingPlanModelsContext(allowedRecorder, "/v1/models/glm-5", "glm-5", true), constant.ChannelTypeOpenAI)
	var allowed dto.OpenAIModels
	require.NoError(t, json.Unmarshal(allowedRecorder.Body.Bytes(), &allowed))
	assert.Equal(t, "glm-5", allowed.Id)
}

// TestCodingPlanCurrentViewUsesEffectivePrefixes 验证用户订阅视图按生效前缀展示模型。
func TestCodingPlanCurrentViewUsesEffectivePrefixes(t *testing.T) {
	setupCodingPlanAdminAPI(t)
	_, err := model.SetCodingPlanCommonModelPrefixes([]string{"glm-5*"})
	require.NoError(t, err)
	sub := &model.UserSubscription{CodingModelPrefixes: model.EncodeCodingStringList([]string{"gpt-4o"})}

	view := buildCodingPlanCurrentView(sub, []string{"gpt-4o", "glm-5-4"}, "Pro", model.CodingPlanGateResult{})
	assert.Equal(t, []string{"glm-5*", "gpt-4o"}, view.CodingModelPrefixes)
	assert.Equal(t, []string{"gpt-4o", "glm-5-4"}, view.CodingModels)
}

func TestRetrieveModelCodingPlanScopesToVisibleModels(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "coding", Model: "gpt-4o", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "glm-5-4", ChannelId: 1, Enabled: true},
	}).Error)

	allowedRecorder := httptest.NewRecorder()
	RetrieveModel(newCodingPlanModelsContext(allowedRecorder, "/v1/models/gpt-4o", "gpt-4o", true), constant.ChannelTypeOpenAI)
	var allowedBody dto.OpenAIModels
	require.NoError(t, json.Unmarshal(allowedRecorder.Body.Bytes(), &allowedBody))
	assert.Equal(t, "gpt-4o", allowedBody.Id, "白名单内且分组可用的模型可检索")

	deniedRecorder := httptest.NewRecorder()
	RetrieveModel(newCodingPlanModelsContext(deniedRecorder, "/v1/models/glm-5-4", "glm-5-4", true), constant.ChannelTypeOpenAI)
	var deniedBody struct {
		Error types.OpenAIError `json:"error"`
	}
	require.NoError(t, json.Unmarshal(deniedRecorder.Body.Bytes(), &deniedBody))
	assert.Equal(t, "model_not_found", deniedBody.Error.Code, "白名单外的模型按不存在处理")

	disabledRecorder := httptest.NewRecorder()
	require.NoError(t, db.Model(&model.Ability{}).
		Where("`group` = ? AND model = ?", "coding", "gpt-4o").
		Update("enabled", false).Error)
	RetrieveModel(newCodingPlanModelsContext(disabledRecorder, "/v1/models/gpt-4o", "gpt-4o", true), constant.ChannelTypeOpenAI)
	var disabledBody struct {
		Error types.OpenAIError `json:"error"`
	}
	require.NoError(t, json.Unmarshal(disabledRecorder.Body.Bytes(), &disabledBody))
	assert.Equal(t, "model_not_found", disabledBody.Error.Code, "分组能力停用后不再列出")
}

// TestCodingPlanModelListFollowsBoundSubscription 走真实 TokenAuth → ListModels/RetrieveModel，
// 验证模型发现接口按「令牌绑定的订阅快照」而不是按用户或普通分组收敛：同一用户的两个套餐令牌
// 各自只能看到自己套餐前缀内的模型。
func TestCodingPlanModelListFollowsBoundSubscription(t *testing.T) {
	withSelfUseModeEnabled(t)
	setupCodingPlanAdminAPI(t)
	db := model.DB
	require.NoError(t, model.SetCodingPlanEnabled(true))
	t.Cleanup(func() { _ = model.SetCodingPlanEnabled(false) })

	user := &model.User{
		Username:    "coding-models-e2e-user",
		Password:    "password-placeholder",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AffCode:     "coding-models-e2e-aff",
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "coding", Model: "gpt-4o", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "gpt-4o-mini", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "claude-sonnet-4-5", ChannelId: 1, Enabled: true},
		{Group: "coding", Model: "glm-5-4", ChannelId: 1, Enabled: true},
	}).Error)

	now := common.GetTimestamp()
	newSubscription := func(tokenLimit int, prefixes ...string) *model.UserSubscription {
		return &model.UserSubscription{
			UserId:                 user.Id,
			PlanId:                 1,
			AmountTotal:            1000,
			StartTime:              now - 60,
			EndTime:                now + 3600,
			Status:                 "active",
			CodingEnabled:          true,
			CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
			CodingModelPrefixes:    model.EncodeCodingStringList(prefixes),
			CodingWindow5hQuota:    100,
			CodingWindowWeekQuota:  200,
			CodingConcurrencyLimit: 2,
			CodingTokenLimit:       tokenLimit,
			CodingVersion:          "v1",
		}
	}
	lightSub := newSubscription(1, "gpt-4o")
	proSub := newSubscription(1, "claude-sonnet-*", "gpt-4o-mini")
	require.NoError(t, db.Create(lightSub).Error)
	require.NoError(t, db.Create(proSub).Error)
	_, lightKey, err := model.CreateCodingPlanToken(user.Id, lightSub.Id, 0, "light", 0, nil)
	require.NoError(t, err)
	_, proKey, err := model.CreateCodingPlanToken(user.Id, proSub.Id, 0, "pro", 0, nil)
	require.NoError(t, err)

	engine := gin.New()
	engine.Use(middleware.TokenAuth())
	engine.GET("/v1/models", func(c *gin.Context) { ListModels(c, constant.ChannelTypeOpenAI) })
	engine.GET("/v1/models/:model", func(c *gin.Context) { RetrieveModel(c, constant.ChannelTypeOpenAI) })

	get := func(path, key string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer "+key)
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		return recorder
	}

	lightIDs := decodeListModelsResponse(t, get("/v1/models", lightKey))
	assert.Equal(t, map[string]struct{}{"gpt-4o": {}}, lightIDs, "轻量套餐令牌只能看到自己套餐的模型")
	proIDs := decodeListModelsResponse(t, get("/v1/models", proKey))
	assert.Equal(t, map[string]struct{}{"claude-sonnet-4-5": {}, "gpt-4o-mini": {}}, proIDs, "Pro 套餐令牌看到自己套餐前缀内的模型")
	assert.NotContains(t, proIDs, "glm-5-4", "coding 分组里但不在套餐前缀内的模型不列出")

	allowed := get("/v1/models/gpt-4o-mini", proKey)
	require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
	var allowedBody dto.OpenAIModels
	require.NoError(t, json.Unmarshal(allowed.Body.Bytes(), &allowedBody))
	assert.Equal(t, "gpt-4o-mini", allowedBody.Id)

	denied := get("/v1/models/gpt-4o-mini", lightKey)
	var deniedBody struct {
		Error types.OpenAIError `json:"error"`
	}
	require.NoError(t, json.Unmarshal(denied.Body.Bytes(), &deniedBody))
	assert.Equal(t, "model_not_found", deniedBody.Error.Code, "其他套餐可用的模型对当前套餐令牌不可见")
}

func TestCodingPlanModelOptionsUsesCodingGroupNewestFirst(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	codingChannel := &model.Channel{Name: "coding-pool", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "coding"}
	require.NoError(t, model.DB.Create(codingChannel).Error)
	for _, name := range []string{
		"qwen3.8-max", "qwen4-max", "qwen4.0-max-preview",
		"glm-5-3-flash", "glm-5-4", "kimi-k3", "kimi-k3-1-pro",
		"minimax-m3", "minimax-m3.1-flash", "minimax-m4",
	} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: "coding", Model: name, ChannelId: codingChannel.Id, Enabled: true}).Error)
	}
	// 分组内停用的模型、其他分组的模型、内部路由名一律不列入。
	require.NoError(t, model.DB.Create(&model.Ability{Group: "coding", Model: "qwen4-mini", ChannelId: codingChannel.Id, Enabled: false}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "coding", Model: "@files/upload/batch", ChannelId: codingChannel.Id, Enabled: true}).Error)
	otherChannel := &model.Channel{Name: "default-pool", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "default"}
	require.NoError(t, model.DB.Create(otherChannel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "glm-5-9", ChannelId: otherChannel.Id, Enabled: true}).Error)

	admin := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, admin.Success, admin.Message)
	var payload struct {
		ModelOptions []string `json:"model_options"`
	}
	require.NoError(t, json.Unmarshal(admin.Data, &payload))
	assert.Equal(t, []string{
		"qwen4-max", "qwen4.0-max-preview", "qwen3.8-max",
		"minimax-m4", "minimax-m3.1-flash", "minimax-m3",
		"kimi-k3-1-pro", "kimi-k3",
		"glm-5-4", "glm-5-3-flash",
	}, payload.ModelOptions, "只含 coding 分组启用模型，按版本从新到旧排序")
}

func TestCompareCodingPlanModelVersion(t *testing.T) {
	assert.Greater(t, compareCodingPlanModelVersion("qwen4-max", "qwen3.8-max"), 0)
	assert.Greater(t, compareCodingPlanModelVersion("qwen4-max", "qwen4.0-max-preview"), 0)
	assert.Greater(t, compareCodingPlanModelVersion("glm-5-4", "glm-5-3-flash"), 0)
	assert.Greater(t, compareCodingPlanModelVersion("kimi-k3-1-pro", "kimi-k3"), 0)
	assert.Greater(t, compareCodingPlanModelVersion("minimax-m4", "minimax-m3.1-flash"), 0)
	assert.Greater(t, compareCodingPlanModelVersion("deepseek-v4-1-flash-1214", "deepseek-v4-1-flash-1017"), 0)
	assert.Equal(t, 0, compareCodingPlanModelVersion("kimi-k3-1-pro", "kimi-k3.1-pro"), "连字符与点号写法视为同版本")
	names := []string{"glm-5-4", "qwen4-max", "glm-5.3-flash"}
	sortCodingPlanModelsNewestFirst(names)
	assert.Equal(t, []string{"qwen4-max", "glm-5-4", "glm-5.3-flash"}, names)
}
