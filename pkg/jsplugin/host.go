package jsplugin

import (
	"context"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pluginkit"
)

// reservedRouteNamespaces are host paths a plugin route may never enter:
// console pages, assets and the generic task routes. The other host
// namespaces, such as /api, follow the outer router's static routes and are
// decided at admission.
var reservedRouteNamespaces = []string{
	"/assets",
	"/setup",
	"/v1/tasks",
	"/console",
	"/login",
	"/forbidden",
	"/sign-in",
	"/sign-up",
	"/forgot-password",
	"/oauth",
	"/otp",
	"/register",
	"/reset",
	"/privacy-policy",
	"/user-agreement",
	"/about",
	"/pricing",
	"/rankings",
	"/user",
	"/401",
	"/403",
	"/404",
	"/500",
	"/503",
	"/chat2link",
	// APIDUO:mcp-console-pages:BEGIN
	// MCP 控制台的两个页面前缀。插件路由不能占这一层，否则控制台会被
	// 插件的通配段接走。
	"/app",
	"/connect",
	// APIDUO:mcp-console-pages:END
	"/system-settings",
	"/channels",
	"/chat",
	"/dashboard",
	"/errors",
	// APIDUO:console-pages-growth-health:BEGIN
	// 前端新增的两个控制台页面。缺了这两条，插件路由就能占住 /growth 或
	// /service-health，把刷新页面接走。
	"/growth",
	"/service-health",
	// APIDUO:console-pages-growth-health:END
	"/keys",
	"/models",
	"/playground",
	"/profile",
	"/redemption-codes",
	"/request-processing",
	"/security",
	"/subscriptions",
	"/system-info",
	"/task-plugins",
	"/usage-logs",
	"/users",
	"/wallet",
	// APIDUO:console-pages-20261218:BEGIN
	// 2026-12-18 新增的三个控制台页面（公告、账单、Coding Plan 独立门面）。
	// 缺了这三条，插件路由就能占住同名路径，把整页刷新或直接访问接走。
	"/announcements",
	"/billing",
	"/coding-plan",
	// APIDUO:console-pages-20261218:END
}

// The settings are read on every use, so values loaded from the environment
// after this runs still apply.
func init() {
	pluginkit.Configure(pluginkit.Host{
		MemoryLimit:             func() int64 { return int64(max(constant.PluginMemoryLimitMB, 0)) << 20 },
		Concurrency:             func() int { return constant.PluginConcurrency },
		MaxParked:               func() int { return constant.PluginMaxParked },
		IdlePoolSize:            func() int { return constant.PluginIdlePoolSize },
		MaxRequestBodyBytes:     func() int { return constant.MaxRequestBodyMB << 20 },
		MaxStreamEventBytes:     func() int { return constant.StreamScannerMaxBufferMB << 20 },
		ReservedRouteNamespaces: reservedRouteNamespaces,
		ReservedKeys:            []string{"api"},
		Debug:                   logger.LogDebug,
	})
}

// ReplayFixture compiles a plugin, admits its routes as the registry does, and
// runs every fixture case in declaration order (pluginkit.ReplayFixture).
func ReplayFixture(ctx context.Context, source string, data []byte) (FixtureReport, error) {
	return pluginkit.ReplayFixtureWith(ctx, NewRegistry().Register, source, data)
}
