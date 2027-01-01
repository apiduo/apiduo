package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// CodingPlanTokenContextKey marks a request authenticated by a Coding Plan token.
const CodingPlanTokenContextKey = "coding_plan_token_id"
const CodingPlanDelegatedKeyContextKey = "coding_plan_delegated_key"
const CodingPlanSeatContextKey = "coding_plan_seat_id"

// CodingPlanSubscriptionContextKey stores the subscription snapshot bound to the
// authenticated Coding Plan token for the distribution gate.
const CodingPlanSubscriptionContextKey = "coding_plan_subscription"

var (
	ErrCodingPlanSubscriptionMissing = errors.New("Coding Plan subscription not found")
	ErrCodingPlanSubscriptionExpired = errors.New("Coding Plan subscription expired")
)

// GetCodingPlanSubscriptionForToken loads and validates the subscription bound to
// a token. The token's binding is authoritative for authentication.
func GetCodingPlanSubscriptionForToken(token *CodingPlanToken, now int64) (*UserSubscription, error) {
	if token == nil || token.UserId <= 0 || token.UserSubscriptionId <= 0 {
		return nil, ErrCodingPlanSubscriptionMissing
	}

	var subscription UserSubscription
	if err := DB.First(&subscription, token.UserSubscriptionId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCodingPlanSubscriptionMissing
		}
		return nil, err
	}
	if subscription.UserId != token.UserId || !subscription.CodingEnabled {
		return nil, ErrCodingPlanSubscriptionMissing
	}
	// Site pool tokens (site_key non-empty, entitlement_version >= 1, personal non-seat):
	// - If the token's currently bound pool expired or has 0 remaining credits, fall back to another active pool of the same site.
	// - Attach union of active site pool prefixes/rates onto the returned context snapshot so model whitelist
	//   and frozen rate lookups cover BOTH the subscription pool and the top-up credit pool.
	if strings.TrimSpace(subscription.SiteKey) != "" && subscription.EntitlementVersion >= 1 && token.SeatId == 0 && subscription.CodingTeamSeats == 0 {
		return resolveSitePoolContextForToken(token, now, subscription), nil
	}
	if subscription.Status != "active" || subscription.EndTime <= now {
		return nil, ErrCodingPlanSubscriptionExpired
	}
	return &subscription, nil
}

// CodingPlanTokenLastUsed updates the best-effort usage timestamp without
// making authentication depend on a write succeeding.
//
// 正常使用按 60 秒节流；库中时间领先当前时间超过 60 秒时，允许一次写入来纠正时钟回拨或漂移。
func CodingPlanTokenLastUsed(tokenID int, now int64) error {
	if tokenID <= 0 {
		return nil
	}
	return DB.Model(&CodingPlanToken{}).
		Where("id = ? AND (last_used_at <= ? OR last_used_at > ?)", tokenID, now-60, now+60).
		Updates(map[string]any{
			"last_used_at": now,
			"updated_at":   common.GetTimestamp(),
		}).Error
}

// 保留独立的 Coding 标识，避免把两张令牌表中同号的 Key 归到一起。
func (log *Log) attributeCodingPlanRequest(c *gin.Context) {
	if _, ok := c.Get(CodingPlanTokenContextKey); !ok {
		return
	}
	ensureLogRequestId(log)
	log.CodingOriginRequestId = log.RequestId
	log.CodingEventKind = 1
	log.CodingTokenId = c.GetInt(CodingPlanTokenContextKey)
	log.CodingSeatId = c.GetInt(CodingPlanSeatContextKey)
	raw, _ := c.Get(CodingPlanSubscriptionContextKey)
	if sub, ok := raw.(*UserSubscription); ok && sub != nil {
		log.CodingSubscriptionId = sub.Id
	}
}

func CodingPlanDelegatedTaskAccessAllowed(c *gin.Context, t *Task) bool {
	return !c.GetBool(CodingPlanDelegatedKeyContextKey) || (t != nil && t.UserId == c.GetInt("id") && t.PrivateData.CodingSeatId > 0 && t.PrivateData.CodingSeatId == c.GetInt(CodingPlanSeatContextKey))
}

func GetScopedTask(c *gin.Context, userID int, taskID string) (*Task, bool, error) {
	t, found, err := GetByTaskId(userID, taskID)
	if found && !CodingPlanDelegatedTaskAccessAllowed(c, t) {
		return nil, false, nil
	}
	return t, found, err
}

// resolveSitePoolContextForToken returns a context-only copy of the effective pool to charge first,
// carrying the union of model allowlist and frozen credit rates from all active pools on the same site.
func resolveSitePoolContextForToken(token *CodingPlanToken, now int64, bound UserSubscription) *UserSubscription {
	var active []UserSubscription
	if err := DB.Where("user_id = ? AND site_key = ? AND coding_enabled = ? AND status = ? AND end_time > ? AND coding_team_seats = 0",
		token.UserId, bound.SiteKey, true, "active", now).
		Order("end_time asc, id asc").Find(&active).Error; err != nil || len(active) == 0 {
		if bound.Status != "active" || bound.EndTime <= now {
			// Keep expired marker for standard expired error handling
			return &bound
		}
		return &bound
	}
	// Determine preferred pool by FEFO (earliest expiry with remaining balance first)
	chosen := active[0]
	for _, p := range active {
		if p.AmountTotal-p.AmountUsed > 0 {
			chosen = p
			break
		}
	}
	// If bound pool is still active and has remaining balance, keep binding stable on auth (fine-grained
	// per-request cost fitting happens again in ApplySiteCreditBillingForRequest before pre-consume).
	if bound.Status == "active" && bound.EndTime > now && bound.AmountTotal-bound.AmountUsed > 0 {
		for _, p := range active {
			if p.Id == bound.Id {
				chosen = p
				break
			}
		}
	}
	out := chosen
	mergeSitePoolModelLists(&out, active)
	return &out
}
