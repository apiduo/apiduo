package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func codingPlanRetryAfterTestError(code string, status int, retryAfter string) *types.NewAPIError {
	apiErr := types.NewErrorWithStatusCode(
		assert.AnError,
		types.ErrorCode(code),
		status,
		types.ErrOptionWithSkipRetry(),
	)
	if retryAfter != "" {
		encoded, _ := json.Marshal(map[string]string{"retry_after": retryAfter})
		apiErr.Metadata = encoded
	}
	return apiErr
}

func TestApplyCodingPlanRetryAfterHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("sets header for coding 429 with metadata", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		apiErr := codingPlanRetryAfterTestError(codingplan.CodeConcurrencyExhausted, http.StatusTooManyRequests, "5")
		applyCodingPlanRetryAfterHeader(c, apiErr)
		assert.Equal(t, "5", recorder.Header().Get("Retry-After"))
	})

	t.Run("keeps an existing Retry-After value", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Header("Retry-After", "30")
		apiErr := codingPlanRetryAfterTestError(codingplan.Code5hWindowExhausted, http.StatusTooManyRequests, "60")
		applyCodingPlanRetryAfterHeader(c, apiErr)
		assert.Equal(t, "30", recorder.Header().Get("Retry-After"))
	})

	t.Run("ignores non-coding errors and missing metadata", func(t *testing.T) {
		for _, apiErr := range []*types.NewAPIError{
			nil,
			codingPlanRetryAfterTestError("insufficient_user_quota", http.StatusTooManyRequests, "5"),
			codingPlanRetryAfterTestError(codingplan.CodeWeekWindowExhausted, http.StatusTooManyRequests, ""),
		} {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			applyCodingPlanRetryAfterHeader(c, apiErr)
			assert.Empty(t, recorder.Header().Get("Retry-After"))
		}
	})

	t.Run("does nothing when apiErr is nil", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		require.NotPanics(t, func() { applyCodingPlanRetryAfterHeader(c, nil) })
		assert.Empty(t, recorder.Header().Get("Retry-After"))
	})
}
