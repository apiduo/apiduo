/* APIDUO:legacy-unmarked:BEGIN */
package console_setting

import "github.com/QuantumNous/new-api/setting/config"

type ConsoleSetting struct {
	ApiInfo              string `json:"api_info"`              // 控制台 API 信息 (JSON 数组字符串)
	UptimeKumaGroups     string `json:"uptime_kuma_groups"`    // Uptime Kuma 分组配置 (JSON 数组字符串)
	Announcements        string `json:"announcements"`         // 系统公告 (JSON 数组字符串)
	FAQ                  string `json:"faq"`                   // 常见问题 (JSON 数组字符串)
	PlazaScenes          string `json:"plaza_scenes"`          // 模型广场场景片 (JSON 数组字符串，见 plaza_scenes.go)
	ApiInfoEnabled       bool   `json:"api_info_enabled"`      // 是否启用 API 信息面板
	UptimeKumaEnabled    bool   `json:"uptime_kuma_enabled"`   // 是否启用 Uptime Kuma 面板
	AnnouncementsEnabled bool   `json:"announcements_enabled"` // 是否启用系统公告面板
	FAQEnabled           bool   `json:"faq_enabled"`           // 是否启用常见问答面板

	/* APIDUO:screen-display:BEGIN */
	// ScreenKey 是 TV 大屏的访问密钥：/display?k=<key>。
	// 大屏免登录（物理屏没法输密码），所以它必须是不可猜的长随机串；
	// 为空表示大屏未启用 —— 不生成默认值，避免上线即暴露一个公开页。
	ScreenKey string `json:"screen_key"`
	/* APIDUO:screen-display:END */

	/* APIDUO:plaza-banner:BEGIN */
	// 模型广场顶部横幅的自定义背景图（URL，浅色/深色各一张）。
	// 留空 = 前端沿用主题令牌算出的默认底色。
	PlazaBannerLight string `json:"plaza_banner_light"`
	PlazaBannerDark  string `json:"plaza_banner_dark"`
	/* APIDUO:plaza-banner:END */

	/* APIDUO:plaza-pricing:BEGIN */
	// PlazaHideOfferDisplay 隐藏模型广场的优惠展示：卡片 / 表格 / 详情上的
	// 折扣与加价票券（-80% | 2 折、+60% | 1.6×）以及划线标准价。
	// 默认 false：0.0.411 起这些票券是定价页面的一部分。以分组价对外报价、
	// 不想展示相对基准价折扣幅度的站点可在「模型广场」设置里打开。
	PlazaHideOfferDisplay bool `json:"plaza_hide_offer_display"`
	/* APIDUO:plaza-pricing:END */
}

// 默认配置
var defaultConsoleSetting = ConsoleSetting{
	ApiInfo:              "",
	UptimeKumaGroups:     "",
	Announcements:        "",
	FAQ:                  "",
	PlazaScenes:          "",
	ApiInfoEnabled:       true,
	UptimeKumaEnabled:    true,
	AnnouncementsEnabled: true,
	FAQEnabled:           true,
}

// 全局实例
var consoleSetting = defaultConsoleSetting

func init() {
	// 注册到全局配置管理器，键名为 console_setting
	config.GlobalConfig.Register("console_setting", &consoleSetting)
}

// GetConsoleSetting 获取 ConsoleSetting 配置实例
func GetConsoleSetting() *ConsoleSetting {
	return &consoleSetting
}

/* APIDUO:legacy-unmarked:END */
