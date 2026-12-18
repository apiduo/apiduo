package controller

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const inviteCookieName = "__Host-tp_inv"

type inviteTouchPayload struct {
	Code  string `json:"code"`
	Exp   int64  `json:"exp"`
	Nonce string `json:"nonce"`
}

func inviteSignature(payload string) []byte {
	mac := hmac.New(sha256.New, []byte(common.SessionSecret))
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func readInviteCookie(c *gin.Context) inviteTouchPayload {
	var payload inviteTouchPayload
	cookie, err := c.Request.Cookie(inviteCookieName)
	if err != nil {
		return payload
	}
	encoded, signature, ok := strings.Cut(cookie.Value, ".")
	sig, err := hex.DecodeString(signature)
	if !ok || err != nil || !hmac.Equal(sig, inviteSignature(encoded)) {
		return payload
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || common.Unmarshal(raw, &payload) != nil || payload.Exp <= common.GetTimestamp() || payload.Nonce == "" || len(payload.Code) != 8 {
		return inviteTouchPayload{}
	}
	return payload
}

type inviteCodeRequest struct {
	Code string `json:"code"`
}

func UserInviteTouch(c *gin.Context) {
	var req inviteCodeRequest
	if c.ContentType() != gin.MIMEJSON || c.ShouldBindJSON(&req) != nil {
		common.ApiSuccess(c, gin.H{"valid": false})
		return
	}
	cfg := model.GetInviteReferralConfig()
	code := model.NormalizeInviteCode(req.Code)
	name := model.InviteCandidate(code, cfg)
	if name == "" {
		common.ApiSuccess(c, gin.H{"valid": false})
		return
	}
	if readInviteCookie(c).Code == "" {
		const ttl = 30 * 24 * 60 * 60
		var nonce [16]byte
		rand.Read(nonce[:])
		raw, err := common.Marshal(inviteTouchPayload{Code: code, Exp: common.GetTimestamp() + ttl, Nonce: hex.EncodeToString(nonce[:])})
		if err != nil {
			common.ApiError(c, err)
			return
		}
		encoded := base64.RawURLEncoding.EncodeToString(raw)
		http.SetCookie(c.Writer, &http.Cookie{
			Name:  inviteCookieName,
			Value: encoded + "." + hex.EncodeToString(inviteSignature(encoded)),
			Path:  "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: ttl,
		})
	}
	common.ApiSuccess(c, gin.H{"valid": true, "inviter_name": name, "asset": cfg.RewardAsset})
}

func UserInviteSelf(c *gin.Context) {
	cookie := readInviteCookie(c)
	data, err := model.InviteSelf(c.GetInt("id"), cookie.Code, cookie.Exp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, data)
}

func UserInviteBind(c *gin.Context) {
	var req inviteCodeRequest
	if c.ContentType() != gin.MIMEJSON || c.ShouldBindJSON(&req) != nil {
		common.ApiErrorT(c, "Invite code is invalid or expired")
		return
	}
	name, err := model.BindInvite(c.GetInt("id"), req.Code)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"linked": true, "inviter_name": name})
}

func UserInviteClaim(c *gin.Context) {
	result, err := model.InviteClaimQuota(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func UserInviteCoupons(c *gin.Context) {
	planId, _ := strconv.Atoi(c.Query("plan_id"))
	coupons, err := model.InviteAvailableCoupons(c.GetInt("id"), planId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"asset": model.InviteCoupon, "coupons": coupons})
}

func UserInviteQuote(c *gin.Context) {
	var req struct {
		PlanId   int  `json:"plan_id"`
		CouponId *int `json:"coupon_id"`
	}
	if c.ShouldBindJSON(&req) != nil || req.PlanId <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	quote, err := model.QuoteInviteCoupon(c.GetInt("id"), req.PlanId, req.CouponId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, quote)
}

func AdminGetInviteSettings(c *gin.Context) {
	common.ApiSuccess(c, model.GetInviteReferralConfig())
}

func AdminUpdateInviteSettings(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorT(c, "Only root users can change invite settings")
		return
	}
	cfg := model.DefaultInviteReferralConfig()
	cfg.RateBPByPlan, cfg.CapFenByPlan, cfg.CouponFaceFenByPlan = nil, nil, nil
	if c.ShouldBindJSON(&cfg) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	saved, err := model.SetInviteReferralConfig(cfg)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "coding_plan_invite.settings", gin.H{"enabled": saved.Enabled, "shadow": saved.Shadow, "reward_asset": saved.RewardAsset})
	common.ApiSuccess(c, saved)
}

func AdminListInviteRewards(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if page <= 0 || size <= 0 || size > 100 || page > 1<<30 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	items, total, err := model.ListInviteRewards(page, size, c.Query("status"), c.Query("kind"), c.Query("asset"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": items, "total": total})
}

func AdminVoidInviteReward(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.VoidInviteReward(id); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "coding_plan_invite.reward_void", gin.H{"id": id})
	common.ApiSuccess(c, gin.H{"id": id})
}
