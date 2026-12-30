package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// AbortChannelKeyViewGuard writes the shared JSON error contract for blocked
// channel key disclosures.
func AbortChannelKeyViewGuard(c *gin.Context, code, msg string) {
	c.Set("security_error_code", code)
	status := http.StatusForbidden
	if code == "CHANNEL_KEY_QUOTA_EXCEEDED" {
		status = http.StatusTooManyRequests
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "code": code, "message": msg})
}

// RecordChannelKeyViewIfOK finalizes the atomic reservation made by
// CheckChannelKeyViewQuotaPrecheck. It keeps the slot only when a real key was
// disclosed (HTTP 200 with success:true) and releases it on any business error
// (common.ApiError returns HTTP 200 with success:false) or handler panic.
func RecordChannelKeyViewIfOK(c *gin.Context, channelID int) {
	_ = channelID
	disclosed := false
	if c.Writer.Status() == http.StatusOK {
		if body, ok := capturedAuditBody(c.Writer); ok {
			var parsed struct {
				Success *bool `json:"success"`
			}
			if err := common.Unmarshal(body, &parsed); err == nil && parsed.Success != nil && *parsed.Success {
				disclosed = true
			}
		} else {
			// No audit wrapper (e.g. unit test without AdminAuth): status 200 is enough.
			disclosed = true
		}
	}
	service.FinalizeChannelKeyViewQuota(c, disclosed)
}

func capturedAuditBody(w http.ResponseWriter) ([]byte, bool) {
	if aw, ok := w.(*auditResponseWriter); ok && aw.body != nil {
		return aw.body.Bytes(), true
	}
	if unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
		return capturedAuditBody(unwrapper.Unwrap())
	}
	return nil, false
}
