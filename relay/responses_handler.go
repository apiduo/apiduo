package relay

import (
	// APIDUO:billing-recovery:BEGIN
	"errors"
	// APIDUO:billing-recovery:END
	"fmt"
	"net/http"
	"strings"

	// APIDUO:billing-recovery:BEGIN
	"github.com/QuantumNous/new-api/model"
	// APIDUO:billing-recovery:END
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// APIDUO:settlement-proof:BEGIN
func responsesSettlementError(err error) *types.NewAPIError {
	if err == nil {
		return nil
	}
	if !errors.Is(err, service.ErrSettlementPending) && !errors.Is(err, model.ErrQuotaCommitUnknown) {
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return apiErr
		}
		return types.NewErrorWithStatusCode(err, types.ErrorCodeUpdateDataError, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(service.ErrSettlementPending, types.ErrorCodeUpdateDataError, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
}

// APIDUO:settlement-proof:END
func ResponsesHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	var responsesReq *dto.OpenAIResponsesRequest
	switch req := info.Request.(type) {
	case *dto.OpenAIResponsesRequest:
		responsesReq = req
	case *dto.OpenAIResponsesCompactionRequest:
		// Only fields documented for POST /v1/responses/compact are forwarded:
		// model, input, instructions, previous_response_id, prompt_cache_key,
		// prompt_cache_options, prompt_cache_retention, service_tier.
		// Undocumented Codex-parity fields (tools, reasoning, text) are parsed
		// for client compatibility but intentionally not sent upstream.
		responsesReq = &dto.OpenAIResponsesRequest{
			Model:                req.Model,
			Input:                req.Input,
			Instructions:         req.Instructions,
			PreviousResponseID:   req.PreviousResponseID,
			ParallelToolCalls:    req.ParallelToolCalls,
			ServiceTier:          req.ServiceTier,
			PromptCacheKey:       req.PromptCacheKey,
			PromptCacheOptions:   req.PromptCacheOptions,
			PromptCacheRetention: req.PromptCacheRetention,
		}
	default:
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected dto.OpenAIResponsesRequest or dto.OpenAIResponsesCompactionRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	adaptor, requestBody, closer, apiErr := PrepareResponsesRequest(c, info, responsesReq)
	if apiErr != nil {
		return apiErr
	}
	defer closer.Close()

	// APIDUO:settlement-proof:BEGIN
	// 上游连接阶段的 SSE 心跳也会提交响应头。
	helper.DeclareBillingTrailer(c)
	// APIDUO:settlement-proof:END
	var httpResp *http.Response
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	if resp != nil {
		httpResp = resp.(*http.Response)

		if httpResp.StatusCode != http.StatusOK {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			// reset status code 重置状态码
			service.ResetStatusCode(newAPIError, statusCodeMappingStr)
			return newAPIError
		}
	}

	usage, newAPIError := adaptor.DoResponse(c, httpResp, info)
	if newAPIError == nil {
		newAPIError = WaiveEmptyStreamFailure(c, info)
	}
	if newAPIError != nil {
		// reset status code 重置状态码
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return newAPIError
	}

	usageDto := usage.(*dto.Usage)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		originModelName := info.OriginModelName
		originPriceData := info.PriceData

		_, err := helper.ModelPriceHelper(c, info, info.GetEstimatePromptTokens(), &types.TokenCountMeta{})
		if err != nil {
			info.OriginModelName = originModelName
			info.PriceData = originPriceData
			return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry(), types.ErrOptionWithStatusCode(http.StatusBadRequest))
		}
		// APIDUO:settlement-proof:BEGIN
		settleErr := service.PostTextConsumeQuota(c, info, usageDto, nil)
		// APIDUO:settlement-proof:END

		info.OriginModelName = originModelName
		info.PriceData = originPriceData
		// APIDUO:settlement-proof:BEGIN
		return responsesSettlementError(settleErr)
		// APIDUO:settlement-proof:END
	}

	// APIDUO:settlement-proof:BEGIN
	return responsesSettlementError(ConsumeResponsesQuota(c, info, usageDto))
	// APIDUO:settlement-proof:END
}

// ConsumeResponsesQuota applies the same settlement dispatch to HTTP and
// WebSocket Responses usage. Compact requests keep their separate repricing.
// APIDUO:settlement-proof:BEGIN
func ConsumeResponsesQuota(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) error {
	if strings.HasPrefix(info.OriginModelName, "gpt-4o-audio") {
		return service.PostAudioConsumeQuota(c, info, usage, nil)
	}
	return service.PostTextConsumeQuota(c, info, usage, nil)
	// APIDUO:settlement-proof:END
}
