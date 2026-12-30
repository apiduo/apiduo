package controller

func init() {
	// 渠道多 Key 的最少存活 Key 数属于路由/调度参数，管理员可改（非敏感字段）。
	// 从上游 channel_authz.go 迁到自有文件 init()，减少上游合并面。
	channelNonSensitiveFields["min_active_keys"] = struct{}{}
}
