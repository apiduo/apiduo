package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type trustStepUpVerifyRequest struct {
	Context           service.TrustStepUpContext `json:"context"`
	Method            string                     `json:"method"`
	Password          string                     `json:"password,omitempty"`
	PasswordEncrypted string                     `json:"password_encrypted,omitempty"`
	EncryptionKeyID   string                     `json:"encryption_key_id,omitempty"`
	Code              string                     `json:"code,omitempty"`
}

// IssueTrustStepUp mints a 5-minute, single-use step-up token for a browser Root session.
func IssueTrustStepUp(c *gin.Context) {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Trust-anchor verification requires a browser session"), gin.H{
			"code": service.TrustStepUpPATForbidden,
		})
		return
	}
	var req trustStepUpVerifyRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if req.Context.Kind == "" || req.Context.PayloadHash == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Missing trust step-up context"), gin.H{
			"code": service.ErrTrustStepUpContext.Error(),
		})
		return
	}

	token, expiresAt, err := service.VerifyAndIssueTrustStepUp(
		identity, &req.Context, strings.TrimSpace(req.Method),
		req.Password, req.PasswordEncrypted, req.EncryptionKeyID, req.Code,
	)
	if err != nil {
		status := http.StatusForbidden
		code := "TRUST_STEPUP_INVALID"
		switch {
		case errors.Is(err, service.ErrTrustStepUpPATForbidden):
			code = service.TrustStepUpPATForbidden
		case errors.Is(err, service.ErrTrustStepUpMethod):
			code = "TRUST_STEPUP_METHOD_UNAVAILABLE"
		}
		// Count repeated wrong-password/2FA attempts on the shared secure endpoint limiter.
		recordManageAudit(c, "security.trust_stepup_failed", map[string]any{"method": strings.TrimSpace(req.Method)})
		common.ApiErrorStatus(c, status, common.NewMessage("Verification failed, please try again"), gin.H{"code": code})
		return
	}

	recordManageAudit(c, "security.trust_stepup_granted", map[string]any{
		"method": strings.TrimSpace(req.Method),
		"kind":   req.Context.Kind,
		"fields": req.Context.Summary,
	})
	common.ApiSuccess(c, gin.H{
		"token":      token,
		"expires_at": expiresAt,
	})
}
