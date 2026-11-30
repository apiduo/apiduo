package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
)

// validateBuiltinUpstream 检查 advanced_async.upstream 指向的驱动能否解析配置。
//
// 放在 controller 而不是 model：asyncdriver 依赖 service（下载走 SSRF 保护
// 客户端），而 service 依赖 model，写进 model 会形成循环依赖。
func validateBuiltinUpstream(channel *model.Channel) error {
	config := channel.GetOtherSettings().AdvancedAsync
	if config == nil || strings.TrimSpace(config.Upstream) == "" {
		return nil
	}
	if _, _, err := asyncdriver.New(config.Upstream, config.UpstreamConfig); err != nil {
		return common.NewMessage("Invalid advanced async upstream: {{error}}", map[string]any{"error": err.Error()})
	}
	return nil
}
