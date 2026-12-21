package types

import "net/http"

// claudeCodingPlanErrorType maps a Coding Plan gate rejection onto the Claude
// SDK error categories. The Claude envelope has no business-code field, so
// rate limits stay retryable while permission/quota rejections do not.
func claudeCodingPlanErrorType(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	}
	if status >= 400 && status < 500 {
		return "invalid_request_error"
	}
	return "api_error"
}
