package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
)

// validateImageEnhanceSteps 检查编排每一步的模型能否在渠道自己的分组里选到渠道。
//
// 编排配在渠道上，执行却按「调用方分组 + 步骤模型」走正常选路：步骤模型挂在
// 别的分组时保存不报错，直到第一次客户请求才在基座出图并计费之后失败 ——
// 平台白付一次上游成本，客户还拿不到图。放在保存期拦下。
//
// 指向本渠道自己的步骤跳过选路查找：新增渠道时它还没进选路缓存，查必然为空，
// 但它自己的模型就是本渠道在服务。类型判据仍要过一遍。
func validateImageEnhanceSteps(channel *model.Channel) error {
	protocol := channel.GetOtherSettings().ImageProtocol
	if protocol == nil || protocol.Enhance == nil || !protocol.Enhance.Enabled {
		return nil
	}
	group := strings.TrimSpace(channel.Group)
	if group == "" {
		group = "default"
	}
	own := make(map[string]bool, len(channel.GetModels()))
	for _, name := range channel.GetModels() {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			own[trimmed] = true
		}
	}
	for _, step := range protocol.Enhance.Steps {
		name := strings.TrimSpace(step.Model)
		if name == "" {
			continue
		}
		selectedID, selectedType := channel.Id, channel.Type
		if !own[name] {
			selected, err := model.GetRandomSatisfiedChannel(group, name, 0, nil)
			if err != nil {
				return common.NewMessage("Invalid image enhance step: {{error}}", map[string]any{"error": err.Error()})
			}
			if selected == nil {
				return common.NewMessage(
					"Image enhance step model {{model}} has no available channel in group {{group}}",
					map[string]any{"model": name, "group": group},
				)
			}
			selectedID, selectedType = selected.Id, selected.Type
		}
		// 与运行期同一条判据：任务渠道（8001）拿不到同步产物，编排用不了。
		// 放在保存期是为了让运营看到「这条步骤跑不通」，而不是等客户 502。
		if err := relay.ImageStepChannelSupport(name, selectedID, selectedType); err != nil {
			return common.NewMessage("Invalid image enhance step: {{error}}", map[string]any{"error": err.Error()})
		}
	}
	return nil
}
