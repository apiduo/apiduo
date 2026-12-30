package middleware

import (
	"net/http"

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

// RecordChannelKeyViewIfOK increments the per-user sliding window only after
// the downstream handler actually returned HTTP 200.
func RecordChannelKeyViewIfOK(c *gin.Context, channelID int) {
	if c.Writer.Status() == http.StatusOK {
		service.CommitChannelKeyViewQuota(c.GetInt("id"), channelID)
	}
}
