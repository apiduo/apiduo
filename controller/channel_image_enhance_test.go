package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	// APIDUO:image-step-support:BEGIN
	"github.com/stretchr/testify/require"
	// APIDUO:image-step-support:END
)

// buildEnhanceChannel 造一个只带编排配置的渠道；models 用逗号串，与库里同形。
func buildEnhanceChannel(group string, models string, steps ...string) *model.Channel {
	enhanceSteps := make([]dto.ImageEnhanceStep, 0, len(steps))
	for _, name := range steps {
		enhanceSteps = append(enhanceSteps, dto.ImageEnhanceStep{Model: name})
	}
	settings := dto.ChannelOtherSettings{ImageProtocol: &dto.ImageProtocolConfig{
		Enabled:  true,
		Upstream: dto.ImageUpstreamARK,
		Enhance:  &dto.ImageEnhanceConfig{Enabled: true, Steps: enhanceSteps},
	}}
	raw, _ := common.Marshal(settings)
	return &model.Channel{Group: group, Models: models, OtherSettings: string(raw)}
}

// 步骤模型挂在别的分组时必须保存失败：等到客户请求才失败，代价是基座已经
// 出图并计费（2026-12-02 apiduo.cn 的 500 就是这么来的）。
func TestValidateImageEnhanceStepWithoutChannelInGroup(t *testing.T) {
	previous := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previous })

	channel := buildEnhanceChannel("vip", "base-image", "no-such-model-in-any-group")
	err := validateImageEnhanceSteps(channel)
	if err == nil {
		t.Fatal("validateImageEnhanceSteps() = nil, want a missing-channel error")
	}
	for _, want := range []string{"no-such-model-in-any-group", "vip"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want substring %q", err.Error(), want)
		}
	}
}

// 指向本渠道自己的步骤必须放行：新建渠道还没进选路缓存，查必然为空。
func TestValidateImageEnhanceStepOnOwnModel(t *testing.T) {
	channel := buildEnhanceChannel("vip", "base-image,super-resolution", "super-resolution")
	if err := validateImageEnhanceSteps(channel); err != nil {
		t.Fatalf("validateImageEnhanceSteps() = %v, want nil for an own-model step", err)
	}
}

// 步骤落在没配内置驱动的任务渠道（8001）上要在保存期拦下：那种渠道的同步
// 产物只存在于 HTTP 入口，编排拿不到，客户只会收到 502。
func TestValidateImageEnhanceStepRejectsTaskOnlyChannel(t *testing.T) {
	// APIDUO:image-step-support:BEGIN
	previous := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previous })
	// APIDUO:image-step-support:END
	channel := buildEnhanceChannel("vip", "super-resolution", "super-resolution")
	channel.Type = constant.ChannelTypeAdvancedAsync

	err := validateImageEnhanceSteps(channel)
	if err == nil {
		t.Fatal("validateImageEnhanceSteps() = nil, want a driver-less rejection")
	}
	if !strings.Contains(err.Error(), "no built-in upstream driver") {
		t.Fatalf("error = %q, want a missing-driver explanation", err.Error())
	}
}

// 同一个 8001 渠道声明了内置驱动就必须放行：编排直接驱动协议层，
// 不建任务行也不计费。
func TestValidateImageEnhanceStepAllowsDriverBackedTaskChannel(t *testing.T) {
	channel := buildEnhanceChannel("vip", "super-resolution", "super-resolution")
	channel.Type = constant.ChannelTypeAdvancedAsync
	settings := dto.ChannelOtherSettings{
		ImageProtocol: &dto.ImageProtocolConfig{
			Enabled:  true,
			Upstream: dto.ImageUpstreamARK,
			Enhance:  &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{{Model: "super-resolution"}}},
		},
		AdvancedAsync: &dto.AdvancedAsyncConfig{Upstream: "mps"},
	}
	raw, _ := common.Marshal(settings)
	channel.OtherSettings = string(raw)

	if err := validateImageEnhanceSteps(channel); err != nil {
		t.Fatalf("validateImageEnhanceSteps() = %v, want nil for a driver-backed task channel", err)
	}
}

// 没开编排的渠道不查选路：否则每保存一个普通渠道都要访问一次渠道缓存。
func TestValidateImageEnhanceSkipsWhenDisabled(t *testing.T) {
	channel := buildEnhanceChannel("vip", "base-image", "no-such-model-in-any-group")
	settings := dto.ChannelOtherSettings{ImageProtocol: &dto.ImageProtocolConfig{
		Enabled:  true,
		Upstream: dto.ImageUpstreamARK,
		Enhance:  &dto.ImageEnhanceConfig{Enabled: false, Steps: []dto.ImageEnhanceStep{{Model: "no-such-model-in-any-group"}}},
	}}
	raw, _ := common.Marshal(settings)
	channel.OtherSettings = string(raw)

	if err := validateImageEnhanceSteps(channel); err != nil {
		t.Fatalf("validateImageEnhanceSteps() = %v, want nil when enhance is disabled", err)
	}
}

// 步骤声明了 group 就按声明查：渠道在 vip、超分只在 default 时，
// 不应该要求运营把超分渠道也暴露到 vip。
func TestValidateImageEnhanceStepUsesDeclaredGroup(t *testing.T) {
	previous := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previous })

	channel := buildEnhanceChannel("vip", "base-image")
	settings := dto.ChannelOtherSettings{ImageProtocol: &dto.ImageProtocolConfig{
		Enabled:  true,
		Upstream: dto.ImageUpstreamARK,
		Enhance: &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{
			{Model: "no-such-model-in-any-group", Group: "pipeline-internal"},
		}},
	}}
	raw, _ := common.Marshal(settings)
	channel.OtherSettings = string(raw)

	err := validateImageEnhanceSteps(channel)
	if err == nil {
		t.Fatal("validateImageEnhanceSteps() = nil, want a missing-channel error")
	}
	if !strings.Contains(err.Error(), "pipeline-internal") {
		t.Fatalf("error = %q, want the declared group to be queried", err.Error())
	}
	if strings.Contains(err.Error(), "group \"vip\"") {
		t.Fatalf("error = %q, want the caller group not to be used when a step declares one", err.Error())
	}
}

// 渠道接多个分组时逐组校验：只查一个会让另一组在第一次请求时失败，
// 而且是在基座已经出图并计费之后。
func TestValidateImageEnhanceStepChecksEveryChannelGroup(t *testing.T) {
	previous := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previous })

	channel := buildEnhanceChannel("default,vip", "base-image", "no-such-model-in-any-group")
	err := validateImageEnhanceSteps(channel)
	if err == nil {
		t.Fatal("validateImageEnhanceSteps() = nil, want a missing-channel error")
	}
	if !strings.Contains(err.Error(), "group default") {
		t.Fatalf("error = %q, want the first channel group to be checked", err.Error())
	}
}

// APIDUO:image-step-support:BEGIN
func TestValidateImageEnhanceEditGroups(t *testing.T) {
	previousDB, previousLog, previousCache := model.DB, model.LOG_DB, common.MemoryCacheEnabled
	t.Cleanup(func() { model.DB, model.LOG_DB, common.MemoryCacheEnabled = previousDB, previousLog, previousCache })
	db := setupModelListControllerTestDB(t)
	common.MemoryCacheEnabled = false
	channel := buildEnhanceChannel("default, vip ", "upscale", "upscale")
	channel.Type, channel.Status = constant.ChannelTypeOpenAI, common.ChannelStatusEnabled
	require.NoError(t, validateImageEnhanceSteps(channel))
	require.Equal(t, "default,vip", channel.Group)
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(db))
	found, err := model.GetRandomSatisfiedChannel("vip", "upscale", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, channel.Id, found.Id)

	channel.Group = "default"
	settings := channel.GetOtherSettings()
	settings.ImageProtocol.Enhance.Steps[0].Group = "vip"
	channel.SetOtherSettings(settings)
	require.ErrorContains(t, validateImageEnhanceSteps(channel), "group vip")
}

// APIDUO:image-step-support:END
