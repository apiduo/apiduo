package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const trustStepUpTokenHeader = "X-Trust-StepUp-Token"

func trustStepUpEnabled() bool {
	return strings.TrimSpace(strings.ToLower(common.GetEnvOrDefaultString("APIDUO_TRUST_STEPUP_ENABLED", "true"))) != "false"
}

// trustStepUpRouteKind classifies protected trust-anchor write routes.
func trustStepUpRouteKind(method, path string) string {
	if !trustStepUpEnabled() {
		return ""
	}
	if method != http.MethodPut && method != http.MethodPost && method != http.MethodDelete {
		return ""
	}
	p := strings.TrimSuffix(path, "/")
	switch p {
	case "/api/option":
		if method == http.MethodPut {
			return "option_single"
		}
	case "/api/option/batch":
		if method == http.MethodPut {
			return "option_batch"
		}
	}
	if p == "/api/custom-oauth-provider" || strings.HasPrefix(p, "/api/custom-oauth-provider/") {
		if p == "/api/custom-oauth-provider/discovery" {
			return ""
		}
		return "custom_oauth"
	}
	return ""
}

func peekTrustStepUpBody(c *gin.Context, maxBytes int64) ([]byte, bool) {
	if c.Request == nil || c.Request.Body == nil || c.Request.Body == http.NoBody {
		return nil, true
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBytes+1))
	_ = c.Request.Body.Close()
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || int64(len(raw)) > maxBytes {
		return nil, false
	}
	return raw, true
}

func computeTrustStepUpContext(kind string, c *gin.Context, body []byte) (*service.TrustStepUpContext, error) {
	switch kind {
	case "option_single":
		var req struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, nil
		}
		return service.BuildOptionTrustStepUpContext(map[string]any{req.Key: req.Value})
	case "option_batch":
		var req struct {
			Options map[string]any `json:"options"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, nil
		}
		return service.BuildOptionTrustStepUpContext(req.Options)
	case "custom_oauth":
		return service.BuildCustomOAuthTrustStepUpContext(c.Request.Method, c.Request.URL.Path, body)
	}
	return nil, nil
}

// tryInterceptTrustStepUp performs pure pre-checking WITHOUT calling c.Next() or authHelper.
// Returns (handled, mayProceed):
//   - handled=false, mayProceed=true  -> normal chain should run
//   - handled=true,  mayProceed=false -> response already written and aborted
//   - handled=false, mayProceed=true with flag set -> normal chain runs under a wrapped writer
func tryInterceptTrustStepUp(c *gin.Context) bool {
	kind := trustStepUpRouteKind(c.Request.Method, c.Request.URL.Path)
	if kind == "" {
		return false
	}

	// Fast pre-filter: if this request cannot be a high-privilege root action, skip body parsing.
	rawAuth := strings.TrimSpace(c.GetHeader("Authorization"))
	if rawAuth == "" {
		return false
	}

	callerUID, isBrowserSession, isRootOrPATRoot := resolveTrustStepUpCaller(c, strings.TrimSpace(strings.TrimPrefix(rawAuth, "Bearer ")))
	if !isRootOrPATRoot {
		// Non-root user or anonymous -> route's RootAuth will reject normally.
		return false
	}

	body, ok := peekTrustStepUpBody(c, 2<<20)
	if !ok {
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "message": "Request body too large"})
		return true
	}

	ctxInfo, err := computeTrustStepUpContext(kind, c, body)
	if err != nil || ctxInfo == nil {
		// Not changing any trust anchor (e.g. batch save only touching ratios) -> allow normally.
		return false
	}

	// Trust-anchor change: browser session strictly required (no PAT).
	if !isBrowserSession {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"code":    service.TrustStepUpPATForbidden,
			"message": "Changing security trust anchors requires a browser session with step-up verification, not a personal access token.",
		})
		return true
	}

	identity, ok := sessionIdentityForRequest(c, callerUID)
	if !ok {
		return false // session will fail RootAuth downstream
	}

	rawToken := strings.TrimSpace(c.GetHeader(trustStepUpTokenHeader))
	if rawToken == "" || service.ValidateTrustStepUpToken(rawToken, identity, ctxInfo) != nil {
		methods, _, merr := service.TrustStepUpMethods(identity)
		if merr == nil {
			ctxInfo.Methods = methods
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"code":    service.TrustStepUpRequiredCode,
			"message": "Additional verification is required to change security settings.",
			"context": ctxInfo,
		})
		return true
	}

	reservation, err := service.AcquireTrustStepUpReservation(c.Request.Context(), rawToken)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"code":    service.TrustStepUpRequiredCode,
			"message": "Verification was already used or is being processed; please verify again.",
			"context": ctxInfo,
		})
		return true
	}

	// Wrap writer and record reservation; caller's defer finalizes after chain completes.
	rec := &trustStepUpObserverWriter{ResponseWriter: c.Writer}
	c.Writer = rec
	c.Set("trust_stepup_observer_recorder", rec)
	c.Set("trust_stepup_reservation_id", reservation)
	return false
}

// finalizeTrustStepUpAfterDownstream is called via defer by SecurityIngressGuard after c.Next().
func finalizeTrustStepUpAfterDownstream(c *gin.Context) {
	reservation := c.GetString("trust_stepup_reservation_id")
	if reservation == "" {
		return
	}
	c.Set("trust_stepup_reservation_id", "")
	succeeded := false
	if rec, ok := c.Get("trust_stepup_observer_recorder"); ok {
		if rw, ok := rec.(*trustStepUpObserverWriter); ok {
			succeeded = rw.businessSuccess()
		}
	}
	if !succeeded {
		// Fallback: if downstream wrote only status without body
		succeeded = c.Writer.Status() >= 200 && c.Writer.Status() < 300
	}
	service.FinalizeTrustStepUpReservation(context.Background(), reservation, succeeded)
}

type trustStepUpObserverWriter struct {
	gin.ResponseWriter
	buf bytes.Buffer
}

func (w *trustStepUpObserverWriter) Write(data []byte) (int, error) {
	if w.buf.Len() < 64*1024 {
		remaining := 64*1024 - w.buf.Len()
		if len(data) > remaining {
			w.buf.Write(data[:remaining])
		} else {
			w.buf.Write(data)
		}
	}
	return w.ResponseWriter.Write(data)
}

func (w *trustStepUpObserverWriter) WriteString(s string) (int, error) {
	if w.buf.Len() < 64*1024 {
		remaining := 64*1024 - w.buf.Len()
		if len(s) > remaining {
			w.buf.WriteString(s[:remaining])
		} else {
			w.buf.WriteString(s)
		}
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *trustStepUpObserverWriter) businessSuccess() bool {
	if w.Status() < 200 || w.Status() >= 300 {
		return false
	}
	raw := bytes.TrimSpace(w.buf.Bytes())
	if len(raw) == 0 {
		return true
	}
	var parsed struct {
		Success *bool `json:"success"`
	}
	if err := json.Unmarshal(raw, &parsed); err == nil && parsed.Success != nil {
		return *parsed.Success
	}
	return true
}

// resolveTrustStepUpCaller classifies the Authorization header read-only (no audit side effects).
// Returns (userID, isBrowserSession, isRootOrPATRoot).
func resolveTrustStepUpCaller(c *gin.Context, rawToken string) (int, bool, bool) {
	// Test override or already-populated session context
	if sess, ok := GetSessionAuthIdentity(c); ok && sess.UserID > 0 {
		return sess.UserID, true, isRootUserID(sess.UserID)
	}
	if rawToken == "" {
		return 0, false, false
	}
	ident, internal, err := service.ParseDashboardAccessToken(rawToken)
	if internal {
		if err != nil {
			return 0, false, false
		}
		_, user, err := service.ValidateLoginSession(ident)
		if err != nil || user == nil || user.Status != common.UserStatusEnabled || user.Role < common.RoleRootUser {
			return ident.UserID, true, false
		}
		return ident.UserID, true, true
	}
	// Opaque token: scoped PAT (nap_...) or legacy PAT
	if strings.HasPrefix(rawToken, model.AccessTokenPrefix) {
		token, err := model.FindUserAccessTokenByHash(model.AccessTokenFingerprint(rawToken))
		if err != nil || token == nil || token.Expired(common.GetTimestamp()) {
			return 0, false, false
		}
		u, err := model.GetUserCache(token.UserId)
		if err != nil || u == nil || u.Status != common.UserStatusEnabled || u.Role < common.RoleRootUser {
			return token.UserId, false, false
		}
		if token.AuthVersion != 0 && token.AuthVersion != u.AuthVersion {
			return token.UserId, false, false
		}
		return token.UserId, false, true
	}
	// Legacy access token (users.access_token) -> returns user if valid
	u, err := model.ValidateAccessToken(rawToken)
	if err != nil || u == nil || u.Status != common.UserStatusEnabled || u.Role < common.RoleRootUser {
		return 0, false, false
	}
	return u.Id, false, true
}

func sessionIdentityForRequest(c *gin.Context, uid int) (service.AuthIdentity, bool) {
	if sess, ok := GetSessionAuthIdentity(c); ok && sess.UserID == uid {
		return sess, true
	}
	raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(c.GetHeader("Authorization")), "Bearer "))
	ident, internal, err := service.ParseDashboardAccessToken(raw)
	if internal && err == nil && ident.UserID == uid {
		return ident, true
	}
	return service.AuthIdentity{}, false
}

func isRootUserID(uid int) bool {
	if uid <= 0 || model.DB == nil {
		return false
	}
	var row struct {
		Role   int
		Status int
	}
	err := model.DB.Table("users").Select("role", "status").Where("id = ?", uid).First(&row).Error
	return err == nil && row.Status == common.UserStatusEnabled && row.Role >= common.RoleRootUser
}

func init() {
	// Trust-anchor step-up token minting is browser-session-only (PAT forbidden).
	accessTokenRouteRules["POST /api/apiduo/security/trust-stepup"] = accessTokenSessionRule
}
