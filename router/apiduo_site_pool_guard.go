package router

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// SitePoolAdminWriteGuard intercepts admin invalidate / hard-delete on merged site credit pools before
// upstream handlers run. It is registered on apiRouter BEFORE upstream /subscription/admin routes are
// declared (via registerApiduoRoutes), so it inherits into their handler chain without touching upstream files.
//
// Rules (only apply when sub.site_key != ""):
//   - DELETE hard-delete: rejected with 409 SITE_POOL_DELETE_PROTECTED (use /adjust to deduct).
//   - POST invalidate / cancel: rejected with 409 SITE_POOL_CANCEL_PROTECTED unless body explicitly contains
//     {"scope": "entire_pool", "reason": "<non-empty>"} confirming the operator wants to wipe the ENTIRE merged pool.
//   - Unauthenticated requests (no Authorization header and no session cookie) pass through untouched so
//     downstream AdminAuth rejects them normally (zero information disclosure).
func SitePoolAdminWriteGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		method := c.Request.Method
		path := c.Request.URL.Path

		isUpstreamTarget := strings.HasPrefix(path, "/api/subscription/admin/user_subscriptions/") &&
			(method == http.MethodDelete || (method == http.MethodPost && strings.HasSuffix(path, "/invalidate")))
		isOwnCancel := method == http.MethodPost &&
			strings.HasPrefix(path, "/api/apiduo/admin/coding/subscriptions/") && strings.HasSuffix(path, "/cancel")

		if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions || (!isUpstreamTarget && !isOwnCancel) {
			c.Next()
			return
		}
		// Pass unauthenticated requests to downstream AdminAuth
		if strings.TrimSpace(c.GetHeader("Authorization")) == "" && len(c.Request.Cookies()) == 0 {
			c.Next()
			return
		}

		// Extract subscription ID from path segment after prefix
		var seg string
		if isUpstreamTarget {
			rest := strings.TrimPrefix(path, "/api/subscription/admin/user_subscriptions/")
			seg, _, _ = strings.Cut(rest, "/")
		} else {
			rest := strings.TrimPrefix(path, "/api/apiduo/admin/coding/subscriptions/")
			seg, _, _ = strings.Cut(rest, "/")
		}
		subId, err := strconv.Atoi(seg)
		if err != nil || subId <= 0 {
			c.Next()
			return
		}

		var sub model.UserSubscription
		if err := model.DB.Select("id", "site_key", "amount_total", "amount_used", "quota_per_credit").First(&sub, subId).Error; err != nil || strings.TrimSpace(sub.SiteKey) == "" {
			// Non-site subscription or missing row: leave upstream behavior untouched
			c.Next()
			return
		}

		if method == http.MethodDelete {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{
				"success": false,
				"code":    "SITE_POOL_DELETE_PROTECTED",
				"message": "合并积分池含多笔充值，禁止整池删除（会误删其余余额）。如需退单笔订单，请用「扣减池积分」。 / Use POST /api/apiduo/admin/site-pools/:id/adjust instead of hard-deleting a merged pool.",
				"data": gin.H{"user_subscription_id": sub.Id},
			})
			return
		}

		// Invalidate / cancel: require explicit scope=entire_pool and non-empty reason
		bodyBytes, _ := io.ReadAll(c.Request.Body)
		c.Request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		var body struct {
			Scope  string `json:"scope"`
			Reason string `json:"reason"`
		}
		_ = common.Unmarshal(bodyBytes, &body)
		if strings.TrimSpace(body.Scope) != "entire_pool" || strings.TrimSpace(body.Reason) == "" {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{
				"success": false,
				"code":    "SITE_POOL_CANCEL_PROTECTED",
				"message": "这是合并后的积分池，作废会使池内全部剩余积分立即失效！如只退一笔订单，请改用「扣减池积分」。确认清空整池才传 scope=\"entire_pool\" 和原因。 / Merged pool: invalidating wipes the ENTIRE merged balance.",
				"data": gin.H{"user_subscription_id": sub.Id, "safe_action": "/api/apiduo/admin/site-pools/" + strconv.Itoa(sub.Id) + "/adjust"},
			})
			return
		}
		c.Next()
	}
}

