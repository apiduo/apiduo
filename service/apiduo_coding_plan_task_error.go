package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/types"
)

// isCodingPlanAPIError reports gateway-owned Coding Plan admission rejections.
// They are local decisions (no upstream attempt), so task responses must not
// rewrite them as upstream saturation or feed them into channel retry loops.
func isCodingPlanAPIError(apiErr *types.NewAPIError) bool {
	return apiErr != nil && strings.HasPrefix(string(apiErr.GetErrorCode()), "coding_")
}

// codingPlanTaskRetryAfter extracts the Coding Plan backoff hint from error
// metadata so task responses can emit the same Retry-After header as relay.
func codingPlanTaskRetryAfter(apiErr *types.NewAPIError) string {
	if !isCodingPlanAPIError(apiErr) || len(apiErr.Metadata) == 0 {
		return ""
	}
	var metadata struct {
		RetryAfter string `json:"retry_after"`
	}
	if json.Unmarshal(apiErr.Metadata, &metadata) != nil {
		return ""
	}
	return metadata.RetryAfter
}
