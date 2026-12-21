package service

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingPlanGateAPIErrorCarriesRetryAfterMetadata(t *testing.T) {
	apiErr := codingPlanGateAPIError(&model.CodingPlanGateError{
		Code:       codingplan.CodeConcurrencyExhausted,
		Message:    "Coding Plan concurrency limit reached",
		Status:     http.StatusTooManyRequests,
		Retryable:  true,
		RetryAfter: 5,
	})
	assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCode(codingplan.CodeConcurrencyExhausted), apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr))
	var metadata map[string]string
	require.NoError(t, json.Unmarshal(apiErr.Metadata, &metadata))
	assert.Equal(t, "5", metadata["retry_after"])

	noRetry := codingPlanGateAPIError(&model.CodingPlanGateError{
		Code:    codingplan.CodeMonthlyQuotaExhausted,
		Message: "Coding Plan monthly quota exhausted",
		Status:  http.StatusForbidden,
	})
	assert.Equal(t, http.StatusForbidden, noRetry.StatusCode)
	assert.Empty(t, noRetry.Metadata, "非 429 错误不下发 retry_after")
}

func TestTaskErrorFromAPIErrorPreservesCodingPlanRetryAfter(t *testing.T) {
	apiErr := codingPlanGateAPIError(&model.CodingPlanGateError{
		Code:       codingplan.CodeSeatConcurrencyExhausted,
		Message:    "Coding Plan seat concurrency limit reached",
		Status:     http.StatusTooManyRequests,
		Retryable:  true,
		RetryAfter: 5,
	})
	taskErr := TaskErrorFromAPIError(apiErr)
	require.NotNil(t, taskErr)
	assert.Equal(t, codingplan.CodeSeatConcurrencyExhausted, taskErr.Code)
	assert.Equal(t, http.StatusTooManyRequests, taskErr.StatusCode)
	assert.True(t, taskErr.LocalError, "Coding Plan admission rejection is local, not an upstream 429")
	assert.Equal(t, "5", taskErr.RetryAfter)

	other := TaskErrorFromAPIError(types.NewErrorWithStatusCode(assert.AnError, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden))
	require.NotNil(t, other)
	assert.False(t, other.LocalError)
	assert.Empty(t, other.RetryAfter)
}
