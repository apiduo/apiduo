package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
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

// 步骤落在任务渠道（8001）上同样要在保存期拦下：运行期的同步通路拿不到产物，
// 客户只会收到 502，读起来像上游故障。
func TestValidateImageEnhanceStepRejectsTaskOnlyChannel(t *testing.T) {
	channel := buildEnhanceChannel("vip", "super-resolution", "super-resolution")
	channel.Type = constant.ChannelTypeAdvancedAsync

	err := validateImageEnhanceSteps(channel)
	if err == nil {
		t.Fatal("validateImageEnhanceSteps() = nil, want a task-only rejection")
	}
	if !strings.Contains(err.Error(), "task-only") {
		t.Fatalf("error = %q, want a task-only explanation", err.Error())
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
