package controller

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupCodingPlanModelOrderAPI(t *testing.T, names []string) *gin.Engine {
	t.Helper()
	engine := setupCodingPlanAdminAPI(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}))
	codingChannel := &model.Channel{Name: "coding-pool", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "coding"}
	require.NoError(t, model.DB.Create(codingChannel).Error)
	for _, name := range names {
		require.NoError(t, model.DB.Create(&model.Ability{
			Group: "coding", Model: name, ChannelId: codingChannel.Id, Enabled: true,
		}).Error)
	}
	return engine
}

func readCodingPlanAdminPayload(t *testing.T, engine *gin.Engine) struct {
	ModelOptions []string `json:"model_options"`
	CommonModels []string `json:"common_models"`
	ModelOrder   []string `json:"model_order"`
} {
	t.Helper()
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success, envelope.Message)
	var payload struct {
		ModelOptions []string `json:"model_options"`
		CommonModels []string `json:"common_models"`
		ModelOrder   []string `json:"model_order"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &payload))
	return payload
}

func TestCodingPlanModelOptionsDefaultOrderUsesReleaseAndListingTime(t *testing.T) {
	metas := []model.Model{
		{ModelName: "old-release", ReleaseDate: "2026-01-01", CreatedTime: 1797000000},
		{ModelName: "new-release", ReleaseDate: "2026-12-10", CreatedTime: 1000},
		{ModelName: "dec1-older-listed", ReleaseDate: "2026-12-01", CreatedTime: 1796400000},
		{ModelName: "dec1-newer-listed", ReleaseDate: "2026-12-01", CreatedTime: 1796500000},
		{ModelName: "no-release-new-listed", CreatedTime: 1797000000},
		{ModelName: "no-release-old-listed", CreatedTime: 1790000000},
		{ModelName: "tie-a"},
		{ModelName: "tie-b"},
		{ModelName: "no-metadata"},
	}
	names := make([]string, 0, len(metas))
	for _, meta := range metas {
		names = append(names, meta.ModelName)
	}
	engine := setupCodingPlanModelOrderAPI(t, names)
	for i := range metas {
		if metas[i].ReleaseDate == "" && metas[i].CreatedTime == 0 {
			continue
		}
		meta := metas[i]
		require.NoError(t, model.DB.Create(&meta).Error)
	}

	payload := readCodingPlanAdminPayload(t, engine)
	assert.Empty(t, payload.ModelOrder)
	assert.Equal(t, []string{
		"no-release-new-listed", // 无发布时间：退回上架时间，最新
		"new-release",           // 发布时间 2026-12-10
		"dec1-newer-listed",     // 发布时间 2026-12-01，上架时间较新
		"dec1-older-listed",     // 发布时间 2026-12-01，上架时间较旧
		"no-release-old-listed", // 无发布时间：上架时间
		"old-release",           // 发布时间 2026-01-01
		"tie-b",                 // 无元数据：版本号比较兜底
		"tie-a",
		"no-metadata",
	}, payload.ModelOptions, "默认按发布时间（缺失退回上架时间）倒序，再按上架时间、版本号与名称兜底")
}

func TestCodingPlanModelOrderCustomRoundTrip(t *testing.T) {
	engine := setupCodingPlanModelOrderAPI(t, []string{"glm-5-4", "kimi-k3.2-flash", "qwen4-max"})
	for _, meta := range []model.Model{
		{ModelName: "glm-5-4", ReleaseDate: "2026-11-23", CreatedTime: 1796083200},
		{ModelName: "kimi-k3.2-flash", ReleaseDate: "2026-12-22", CreatedTime: 1796083200},
		{ModelName: "qwen4-max", ReleaseDate: "2026-11-16", CreatedTime: 1796083200},
	} {
		require.NoError(t, model.DB.Create(&meta).Error)
	}

	payload := readCodingPlanAdminPayload(t, engine)
	assert.Empty(t, payload.ModelOrder)
	assert.Equal(t, []string{"kimi-k3.2-flash", "glm-5-4", "qwen4-max"}, payload.ModelOptions, "未设置自定义顺序时按发布时间倒序")

	// 保存：去空白、转小写、去重并保持顺序。
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"model_order": []string{" Qwen4-Max ", "kimi-k3.2-flash", "qwen4-max"},
	}))
	require.True(t, envelope.Success, envelope.Message)
	var saved struct {
		ModelOrder []string `json:"model_order"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &saved))
	assert.Equal(t, []string{"qwen4-max", "kimi-k3.2-flash"}, saved.ModelOrder)

	payload = readCodingPlanAdminPayload(t, engine)
	assert.Equal(t, []string{"qwen4-max", "kimi-k3.2-flash"}, payload.ModelOrder)
	assert.Equal(t, []string{"qwen4-max", "kimi-k3.2-flash", "glm-5-4"}, payload.ModelOptions, "自定义优先，其余按默认顺序跟随")

	// 公共目录与套餐视图同样遵循自定义顺序：通用模型解析结果按目录顺序输出。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"common_model_prefixes": []string{"kimi*", "glm*", "qwen*"},
	}))
	require.True(t, envelope.Success, envelope.Message)
	payload = readCodingPlanAdminPayload(t, engine)
	assert.Equal(t, []string{"qwen4-max", "kimi-k3.2-flash", "glm-5-4"}, payload.CommonModels)

	// 未知模型名保留在自定义列表里但不影响目录顺序。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"model_order": []string{"not-routable", "glm-5-4"},
	}))
	require.True(t, envelope.Success, envelope.Message)
	payload = readCodingPlanAdminPayload(t, engine)
	assert.Equal(t, []string{"not-routable", "glm-5-4"}, payload.ModelOrder)
	assert.Equal(t, []string{"glm-5-4", "kimi-k3.2-flash", "qwen4-max"}, payload.ModelOptions)

	// 非法条目整单拒绝，原顺序不被覆盖。
	for _, body := range []map[string]any{
		{"model_order": []string{"bad*name"}},
		{"model_order": []string{"has space"}},
	} {
		envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", body))
		assert.False(t, envelope.Success, "非法模型顺序应被拒绝")
		assert.Contains(t, envelope.Message, "Model name cannot contain")
	}
	tooMany := make([]string, 0, 201)
	for i := 0; i < 201; i++ {
		tooMany = append(tooMany, "model-"+string(rune('a'+i%26))+string(rune('0'+i/26)))
	}
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"model_order": tooMany,
	}))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "At most 200 models can be ordered")
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"model_order": []string{strings.Repeat("a", 129)},
	}))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Model name must be 128 characters or fewer")
	payload = readCodingPlanAdminPayload(t, engine)
	assert.Equal(t, []string{"not-routable", "glm-5-4"}, payload.ModelOrder, "被拒绝的更新不得污染已保存顺序")

	// 清空恢复默认顺序。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"model_order": []string{},
	}))
	require.True(t, envelope.Success, envelope.Message)
	payload = readCodingPlanAdminPayload(t, engine)
	assert.Empty(t, payload.ModelOrder)
	assert.Equal(t, []string{"kimi-k3.2-flash", "glm-5-4", "qwen4-max"}, payload.ModelOptions)
}
