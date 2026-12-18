package middleware

import (
	"errors"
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
	if apiErr := CodingPlanModelAccessError(c, modelName); apiErr != nil {
		abortWithOpenAiMessage(
			c,
			http.StatusForbidden,
			"Coding Plan model is not allowed",
			types.ErrorCode(codingplan.CodeModelNotAllowed),
		)
		return false
	}
	return true
}

// CodingPlanModelAccessError 是模型白名单判定的只读形态，供不走 HTTP
// distributor 的入口复用：Responses WebSocket 的每个 response.create 自己选路，
// 只靠普通令牌的 TokenModelLimitEnabled（Coding 令牌不设置它），
// 不调用本函数就能用 Coding 令牌请求白名单外的模型。
func CodingPlanModelAccessError(c *gin.Context, modelName string) *types.NewAPIError {
	raw, exists := c.Get(model.CodingPlanSubscriptionContextKey)
	if !exists {
		return nil
	}
	subscription, ok := raw.(*model.UserSubscription)
	if !ok || subscription == nil {
		return nil
	}
	if strings.TrimSpace(modelName) == "" {
		return nil
	}
	prefixes := model.DecodeCodingStringList(subscription.CodingModelPrefixes)
	if codingplan.MatchModel(prefixes, modelName) {
		return nil
	}
	return types.NewErrorWithStatusCode(
		errors.New("Coding Plan model is not allowed"),
		types.ErrorCode(codingplan.CodeModelNotAllowed),
		http.StatusForbidden,
		types.ErrOptionWithSkipRetry(),
	)
}
