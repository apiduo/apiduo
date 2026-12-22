package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// normalizeImageProtocolAdvancedCustom 在保存期把图片协议渠道的空 advanced_custom
// 归一成落库形态 {"advanced_routes":[]}，写回 channel.OtherSettings。
//
// 图片协议的五个入口默认接管、不要求路由表，管理前端空路由表保存出来的就是这一形
// 状；通过 API 省略 advanced_custom 时 ValidateSettings 只会在局部补一个空配置，不
// 写回的话请求期 resolve() 读到的仍是 nil：保存能过，第一次出图才 500
// advanced_custom is required。只补空配置，已有路由表与其它字段一个字节都不动。
func normalizeImageProtocolAdvancedCustom(channel *Channel, settings *dto.ChannelOtherSettings) error {
	if channel == nil || settings == nil || !imageProtocolOn(settings) {
		return nil
	}
	if settings.AdvancedCustom != nil && len(settings.AdvancedCustom.Routes) > 0 {
		return nil
	}
	var raw map[string]any
	if err := common.UnmarshalJsonStr(channel.OtherSettings, &raw); err != nil {
		return err
	}
	raw["advanced_custom"] = map[string]any{"advanced_routes": []any{}}
	encoded, err := common.Marshal(raw)
	if err != nil {
		return err
	}
	channel.OtherSettings = string(encoded)
	return nil
}
