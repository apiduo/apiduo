package service

import (
	"encoding/json"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// codingPlanGateAPIError 把 Coding Plan 准入闸门错误转换为中继错误响应。
//
// 状态码与稳定错误码来自 pkg/apiduo/codingplan 的语义表；429 额外把建议的退避秒数
// 写进 Metadata 的 retry_after，由 controller/relay.go 输出为 Retry-After 响应头。
func codingPlanGateAPIError(gateErr *model.CodingPlanGateError) *types.NewAPIError {
	apiErr := types.NewErrorWithStatusCode(
		errors.New(gateErr.Message),
		types.ErrorCode(gateErr.Code),
		gateErr.Status,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithNoRecordErrorLog(),
	)
	if gateErr.RetryAfter > 0 {
		if encoded, err := json.Marshal(map[string]string{
			"retry_after": strconv.Itoa(gateErr.RetryAfter),
		}); err == nil {
			apiErr.Metadata = encoded
		}
	}
	return apiErr
}
