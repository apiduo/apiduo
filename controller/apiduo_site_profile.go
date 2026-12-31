package controller

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func siteActor(c *gin.Context) string {
	if name := c.GetString("username"); name != "" {
		return name
	}
	return strconv.Itoa(c.GetInt("id"))
}

// PublicGetSiteContext returns the resolved site profile for the request Host (public, non-sensitive).
func PublicGetSiteContext(c *gin.Context) {
	c.Header("Cache-Control", "no-store, private")
	c.Header("Vary", "Host")
	sc := model.PublicSiteContextForHost(c.Request.Host)
	common.ApiSuccess(c, gin.H{
		"site_context": sc,
		"surface":      common.ApiduoSurfaceForHost(c.Request.Host),
	})
}

// AdminListSiteProfiles lists all site profiles with draft and live docs.
func AdminListSiteProfiles(c *gin.Context) {
	items, err := model.ListSiteProfilesAdmin(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, items)
}

type createSiteRequest struct {
	SiteKey   string `json:"site_key"`
	Ecosystem string `json:"ecosystem"`
	Host      string `json:"host"`
	CloneFrom string `json:"clone_from"`
}

func AdminCreateSiteProfile(c *gin.Context) {
	var req createSiteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid request body")
		return
	}
	req.SiteKey = strings.ToLower(strings.TrimSpace(req.SiteKey))
	if req.Ecosystem == "" {
		req.Ecosystem = model.EcosystemWorkBuddy
	}
	p, doc, err := model.CreateSiteProfileDraft(c.Request.Context(), req.SiteKey, req.Ecosystem, req.Host, req.CloneFrom, siteActor(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"id": p.Id, "site_key": p.SiteKey, "lock_revision": p.LockRevision, "draft": doc,
	})
}

func AdminGetSiteProfile(c *gin.Context) {
	siteKey := c.Param("site_key")
	p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey)
	if err != nil {
		common.ApiErrorT(c, "Site not found")
		return
	}
	draft := model.SiteProfileDoc{}
	if strings.TrimSpace(p.DraftDoc) != "" {
		_ = json.Unmarshal([]byte(p.DraftDoc), &draft)
	}
	var liveDoc *model.SiteProfileDoc
	if p.LiveRevisionId > 0 {
		var rev model.SiteProfileRevision
		if err := model.DB.Where("id = ?", p.LiveRevisionId).First(&rev).Error; err == nil {
			var d model.SiteProfileDoc
			if json.Unmarshal([]byte(rev.Doc), &d) == nil {
				liveDoc = &d
			}
		}
	}
	revs, _ := model.ListSiteProfileRevisions(c.Request.Context(), siteKey)
	common.ApiSuccess(c, gin.H{
		"id":            p.Id,
		"site_key":      p.SiteKey,
		"enabled":       p.Enabled,
		"lock_revision": p.LockRevision,
		"live_version":  p.LiveVersion,
		"draft":         draft,
		"live":          liveDoc,
		"revisions":     revs,
	})
}

type saveSiteDraftRequest struct {
	Doc          model.SiteProfileDoc `json:"doc"`
	ExpectedLock int64                `json:"expected_lock_revision"`
}

func AdminSaveSiteProfileDraft(c *gin.Context) {
	siteKey := c.Param("site_key")
	var req saveSiteDraftRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid request body")
		return
	}
	newLock, norm, err := model.SaveSiteProfileDraft(c.Request.Context(), siteKey, req.ExpectedLock, req.Doc)
	if err != nil {
		if err == model.ErrSiteProfileVersionConflict {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error()})
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"lock_revision": newLock, "draft": norm})
}

type preflightSiteRequest struct {
	Doc        *model.SiteProfileDoc `json:"doc"`
	ForPublish bool                  `json:"for_publish"`
}

func AdminPreflightSiteProfile(c *gin.Context) {
	siteKey := c.Param("site_key")
	var req preflightSiteRequest
	_ = c.ShouldBindJSON(&req)
	var doc model.SiteProfileDoc
	if req.Doc != nil {
		doc = *req.Doc
		doc.SiteKey = siteKey
	} else {
		p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey)
		if err != nil {
			common.ApiErrorT(c, "Site not found")
			return
		}
		if err := json.Unmarshal([]byte(p.DraftDoc), &doc); err != nil {
			common.ApiErrorT(c, "Invalid draft JSON")
			return
		}
	}
	items, norm, err := model.PreflightSiteDoc(c.Request.Context(), doc, req.ForPublish)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	hasFail := false
	for _, it := range items {
		if it.Level == "fail" {
			hasFail = true
		}
	}
	common.ApiSuccess(c, gin.H{
		"ok":    !hasFail,
		"items": items,
		"doc":   norm,
	})
}

type publishSiteRequest struct {
	ExpectedLock int64                 `json:"expected_lock_revision"`
	Doc          *model.SiteProfileDoc `json:"doc"`
	Note         string                `json:"note"`
}

func AdminPublishSiteProfile(c *gin.Context) {
	siteKey := c.Param("site_key")
	var req publishSiteRequest
	_ = c.ShouldBindJSON(&req)
	docForPre := req.Doc
	if docForPre == nil {
		if p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey); err == nil {
			var d model.SiteProfileDoc
			if json.Unmarshal([]byte(p.DraftDoc), &d) == nil {
				docForPre = &d
			}
		}
	}
	if docForPre != nil {
		items, _, err := model.PreflightSiteDoc(c.Request.Context(), *docForPre, true)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		for _, it := range items {
			if it.Level == "fail" {
				c.JSON(http.StatusBadRequest, gin.H{
					"success": false,
					"message": "preflight failed: " + it.Text,
					"data":    gin.H{"items": items},
				})
				return
			}
		}
	}
	rev, pubDoc, err := model.PublishSiteProfile(c.Request.Context(), siteKey, req.ExpectedLock, req.Doc, req.Note, siteActor(c))
	if err != nil {
		if err == model.ErrSiteProfileVersionConflict {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error()})
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"version": rev.Version, "content_hash": rev.ContentHash, "doc": pubDoc})
}

type rollbackSiteRequest struct {
	Version      int   `json:"version"`
	ExpectedLock int64 `json:"expected_lock_revision"`
}

func AdminRollbackSiteProfile(c *gin.Context) {
	siteKey := c.Param("site_key")
	var req rollbackSiteRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Version <= 0 {
		common.ApiErrorT(c, "Invalid version")
		return
	}
	rev, err := model.RollbackSiteProfile(c.Request.Context(), siteKey, req.Version, req.ExpectedLock, siteActor(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"version": rev.Version, "content_hash": rev.ContentHash})
}

type setSiteEnabledRequest struct {
	Enabled bool `json:"enabled"`
}

func AdminSetSiteProfileEnabled(c *gin.Context) {
	var req setSiteEnabledRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid request body")
		return
	}
	if err := model.SetSiteProfileEnabled(c.Request.Context(), c.Param("site_key"), req.Enabled); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": req.Enabled})
}

// AdminUpsertSitePlan creates or updates a Coding Plan bound to this site (one-click from site editor).
type upsertSitePlanRequest struct {
	PlanID              int     `json:"plan_id"`
	Title               string  `json:"title"`
	Subtitle            string  `json:"subtitle"`
	SalePriceCNY        float64 `json:"sale_price_cny"`
	Credits             int64   `json:"credits"` // 套餐积分总数（界面口径）
	WindowShortCredits  int64   `json:"window_short_credits"`
	WindowLongCredits   int64   `json:"window_long_credits"`
	Concurrency         int     `json:"concurrency"`
	TokenLimit          int     `json:"token_limit"`
	RPMLimit            int     `json:"rpm_limit"`
	DurationUnit        string  `json:"duration_unit"` // month default
	DurationValue       int     `json:"duration_value"`
	Enabled             bool    `json:"enabled"`
	SortOrder           int     `json:"sort_order"`
	AllowBalancePay     *bool   `json:"allow_balance_pay"`
	AllowWalletOverflow *bool   `json:"allow_wallet_overflow"`
}

func AdminUpsertSitePlan(c *gin.Context) {
	siteKey := c.Param("site_key")
	var req upsertSitePlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid request body")
		return
	}
	doc := model.FindPublishedSiteByKey(siteKey)
	if doc == nil {
		p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey)
		if err != nil {
			common.ApiErrorT(c, "Site not found")
			return
		}
		var d model.SiteProfileDoc
		if err := common.UnmarshalJsonStr(p.DraftDoc, &d); err != nil {
			common.ApiErrorT(c, "Site draft not found")
			return
		}
		doc = &d
	}
	q := doc.Unit.QuotaPerUnit
	if q <= 0 {
		q = 500000
	}
	if req.Credits <= 0 || req.SalePriceCNY <= 0 {
		common.ApiErrorT(c, "Credits and CNY sale price must be greater than 0")
		return
	}
	if req.WindowShortCredits <= 0 {
		req.WindowShortCredits = req.Credits / 5
		if req.WindowShortCredits <= 0 {
			req.WindowShortCredits = 1
		}
	}
	if req.WindowLongCredits <= 0 {
		req.WindowLongCredits = req.Credits / 2
		if req.WindowLongCredits < req.WindowShortCredits {
			req.WindowLongCredits = req.WindowShortCredits
		}
	}
	if req.WindowLongCredits > req.Credits {
		req.WindowLongCredits = req.Credits
	}
	if req.WindowShortCredits > req.WindowLongCredits {
		req.WindowShortCredits = req.WindowLongCredits
	}
	if req.Concurrency <= 0 {
		req.Concurrency = 3
	}
	if req.TokenLimit <= 0 {
		req.TokenLimit = 5
	}
	if req.DurationUnit == "" {
		req.DurationUnit = model.SubscriptionDurationMonth
	}
	if req.DurationValue <= 0 {
		req.DurationValue = 1
	}
	salePrice := float64(int64(req.SalePriceCNY*100+0.5)) / 100.0
	saleFen := int64(salePrice*100 + 0.5)

	allowBal := false
	allowOverflow := false
	if req.AllowBalancePay != nil {
		allowBal = *req.AllowBalancePay
	}
	if req.AllowWalletOverflow != nil {
		allowOverflow = *req.AllowWalletOverflow
	}

	// Target prefixes: restrict plan to site targets if site has models, else fill placeholder then set after models configured.
	targets := make([]string, 0, len(doc.Models))
	for _, m := range doc.Models {
		if m.Enabled {
			targets = append(targets, m.TargetID)
		}
	}

	savedPlan, txErr := model.UpsertSiteCodingPlanTx(c.Request.Context(), siteKey, model.SitePlanUpsertInput{
		PlanID:              req.PlanID,
		Title:               strings.TrimSpace(req.Title),
		Subtitle:            strings.TrimSpace(req.Subtitle),
		SalePriceCNY:        salePrice,
		SalePriceFen:        saleFen,
		TotalQuota:          req.Credits * q,
		WindowShortQuota:    req.WindowShortCredits * q,
		WindowLongQuota:     req.WindowLongCredits * q,
		Concurrency:         req.Concurrency,
		TokenLimit:          req.TokenLimit,
		RPMLimit:            req.RPMLimit,
		DurationUnit:        req.DurationUnit,
		DurationValue:       req.DurationValue,
		Enabled:             req.Enabled,
		SortOrder:           req.SortOrder,
		AllowBalancePay:     allowBal,
		AllowWalletOverflow: allowOverflow,
		TargetPrefixes:      targets,
	})
	if txErr != nil {
		common.ApiError(c, txErr)
		return
	}
	common.ApiSuccess(c, savedPlan)
}

// UserGetWorkBuddyClientConfig returns ready-to-import models.json entries for WorkBuddy
// with credits labels derived from the subscription's frozen model rate snapshot.
func UserGetWorkBuddyClientConfig(c *gin.Context) {
	subscription := codingPlanSubscriptionFromContext(c)
	if subscription == nil {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Coding Plan token required"})
		return
	}
	scheme := "https"
	if c.Request.TLS == nil {
		scheme = "http"
		if proto := c.GetHeader("X-Forwarded-Proto"); proto != "" {
			scheme = strings.ToLower(strings.TrimSpace(strings.Split(proto, ",")[0]))
		}
	}
	// Prefer public origin configured for the site of this subscription, fallback to request host.
	baseOrigin := scheme + "://" + c.Request.Host
	if sub := subscription; sub.SiteKey != "" {
		if doc := model.FindPublishedSiteByKey(sub.SiteKey); doc != nil && doc.PublicOrigin != "" {
			baseOrigin = strings.TrimRight(doc.PublicOrigin, "/")
		}
	}
	baseURL := baseOrigin + "/v1"

	// Extract plaintext token from Authorization header for injection into models.json
	key := strings.TrimSpace(c.GetHeader("Authorization"))
	if strings.HasPrefix(strings.ToLower(key), "bearer ") {
		key = strings.TrimSpace(key[7:])
	}

	type wbModel struct {
		ID                string `json:"id"`
		Name              string `json:"name"`
		URL               string `json:"url"`
		APIKey            string `json:"apiKey"`
		Credits           string `json:"credits"`
		SupportsToolCall  bool   `json:"supportsToolCall"`
		SupportsReasoning bool   `json:"supportsReasoning,omitempty"`
	}

	out := make([]wbModel, 0)
	prefixes := model.EffectiveSubscriptionModelPrefixesForSub(subscription)
	seen := map[string]bool{}

	if doc := model.FindPublishedSiteByKey(subscription.SiteKey); doc != nil && subscription.EntitlementVersion >= 1 {
		rates := subscription.SubscriptionRates()
		for _, m := range doc.Models {
			if !m.Enabled || seen[m.PublicID] {
				continue
			}
			if !containsMatch(prefixes, m.TargetID) {
				continue
			}
			pin := m.PinCredits
			if r, ok := rates[m.TargetID]; ok {
				pin = r.PinCredits
			}
			seen[m.PublicID] = true
			out = append(out, wbModel{
				ID:                m.PublicID,
				Name:              m.PublicID,
				URL:               baseURL,
				APIKey:            key,
				Credits:           model.FormatCreditMultiplierLabel(pin),
				SupportsToolCall:  true,
				SupportsReasoning: true,
			})
		}
	} else {
		// Legacy subscription: list visible target models with catalog-based credits label
		for _, t := range prefixes {
			if strings.HasSuffix(t, "*") || seen[t] {
				continue
			}
			seen[t] = true
			out = append(out, wbModel{
				ID:               t,
				Name:             t,
				URL:              baseURL,
				APIKey:           key,
				Credits:          "1.00x",
				SupportsToolCall: true,
			})
		}
	}

	common.ApiSuccess(c, gin.H{
		"base_url":             baseURL,
		"models":               out,
		"deeplink_prompt_hint": "将返回的 models 数组写入 wb-models 导入输入（保留每项 credits 字段）",
	})
}

func containsMatch(prefixes []string, target string) bool {
	for _, p := range prefixes {
		if p == target {
			return true
		}
		if strings.HasSuffix(p, "*") && strings.HasPrefix(strings.ToLower(target), strings.ToLower(strings.TrimSuffix(p, "*"))) {
			return true
		}
	}
	return false
}
