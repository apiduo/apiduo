package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
)

// validateImageEnhanceSteps 检查编排每一步的模型能否选到渠道。
//
// 选路分组：步骤声明了 group 就按它查；没声明则要求渠道接的**每个**分组都能
// 选到——渠道同时在 default 与 vip 时，只校验一个会让另一组在第一次请求时失败，
// 而且是在基座出图并计费之后。
//
// 指向本渠道自己的步骤跳过查找：新增渠道时它还没进选路缓存，查必然为空，
// 但它自己的模型就是本渠道在服务。类型判据仍要过一遍。
func validateImageEnhanceSteps(channel *model.Channel) error {
	protocol := channel.GetOtherSettings().ImageProtocol
	if protocol == nil || protocol.Enhance == nil || !protocol.Enhance.Enabled {
		return nil
	}
	channelGroups := splitChannelGroups(channel.Group)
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
		if own[name] {
			// 与运行期同一条判据：没配内置驱动的任务渠道拿不到同步产物。
			if err := relay.ImageStepChannelSupport(name, channel); err != nil {
				return common.NewMessage("Invalid image enhance step: {{error}}", map[string]any{"error": err.Error()})
			}
			continue
		}
		groups := channelGroups
		if declared := strings.TrimSpace(step.Group); declared != "" {
			groups = []string{declared}
		}
		for _, group := range groups {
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
			if err := relay.ImageStepChannelSupport(name, selected); err != nil {
				return common.NewMessage("Invalid image enhance step: {{error}}", map[string]any{"error": err.Error()})
			}
		}
	}
	return nil
}

// splitChannelGroups 把渠道的 group 列拆成一项一项。空值按 default 处理，
// 与选路侧对空分组的收敛一致。
func splitChannelGroups(raw string) []string {
	groups := make([]string, 0, 2)
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			groups = append(groups, trimmed)
		}
	}
	if len(groups) == 0 {
		return []string{"default"}
	}
	return groups
}
