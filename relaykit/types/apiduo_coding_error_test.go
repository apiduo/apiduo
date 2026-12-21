package types

import (
	"errors"
	"net/http"
	"testing"
)

func TestClaudeCodingPlanErrorType(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{http.StatusUnauthorized, "authentication_error"},
		{http.StatusForbidden, "permission_error"},
		{http.StatusTooManyRequests, "rate_limit_error"},
		{http.StatusBadRequest, "invalid_request_error"},
		{http.StatusServiceUnavailable, "api_error"},
	}
	for _, tc := range cases {
		if got := claudeCodingPlanErrorType(tc.status); got != tc.want {
			t.Fatalf("status %d: got %q want %q", tc.status, got, tc.want)
		}
	}
}

func TestToClaudeErrorMapsCodingPlanTypes(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		want   string
	}{
		{"coding_seat_concurrency_exhausted", http.StatusTooManyRequests, "rate_limit_error"},
		{"coding_seat_budget_exhausted", http.StatusForbidden, "permission_error"},
	} {
		apiErr := NewErrorWithStatusCode(errors.New("Coding Plan gate rejected"), ErrorCode(tc.code), tc.status)
		claudeErr := apiErr.ToClaudeError()
		if claudeErr.Type != tc.want {
			t.Fatalf("%s: got type %q want %q", tc.code, claudeErr.Type, tc.want)
		}
	}
}
