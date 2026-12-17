package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// enforceCodingPlanModelGate 校验 Coding Plan 令牌请求的模型是否落在订阅快照的模型前缀白名单内。
//
// 只对携带 Coding Plan 令牌上下文的请求生效；普通请求直接放行。
// 模型名称为空时交给下游既有逻辑处理（返回原有的「缺少模型名」错误），本闸门不抢先拒绝。
func enforceCodingPlanModelGate(c *gin.Context, modelName string) bool {
	raw, exists := c.Get(model.CodingPlanSubscriptionContextKey)
	if !exists {
		return true
	}
	subscription, ok := raw.(*model.UserSubscription)
	if !ok || subscription == nil {
		return true
	}
	if strings.TrimSpace(modelName) == "" {
		return true
	}
	prefixes := model.DecodeCodingStringList(subscription.CodingModelPrefixes)
	if codingplan.MatchModel(prefixes, modelName) {
		return true
	}
	abortWithOpenAiMessage(
		c,
		http.StatusForbidden,
		"Coding Plan model is not allowed",
		types.ErrorCode(codingplan.CodeModelNotAllowed),
	)
	return false
}
