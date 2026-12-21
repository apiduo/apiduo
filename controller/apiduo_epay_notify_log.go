package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// logSubscriptionEpayNotifyFailure 记录订阅易支付回调在配置缺失、验签、状态或订单完成
// 阶段的失败。
//
// 此前 notify 的每个失败分支都只回 "fail" 不写任何日志：用户已付款但订阅没开通时，
// 应用日志、巡检与告警都看不到痕迹。带订单号（SUB 前缀）的真实回调失败写固定标记
// epay_subscription_notify_failed 的 ERR 日志，由 preflight 第 13 节与 alert-check
// 扫描；无订单号的探测请求、非成功状态通知只写普通 SYS 日志，不触发告警。
func logSubscriptionEpayNotifyFailure(stage, tradeNo, detail string) {
	if strings.HasPrefix(tradeNo, "SUB") && stage != "trade_status" {
		common.SysError(common.LogText("epay_subscription_notify_failed stage=%s trade_no=%s detail=%s", stage, tradeNo, detail))
		return
	}
	common.SysLog(common.LogText("subscription epay notify skipped stage=%s trade_no=%s detail=%s", stage, tradeNo, detail))
}
