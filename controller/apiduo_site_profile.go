package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func siteActor(c *gin.Context) string {
	if name := c.GetString("username"); name != "" {
		return name
	}
	return strconv.Itoa(c.GetInt("id"))
}

// siteAdminError maps domain errors to explicit non-200 HTTP status + stable machine code.
func siteAdminError(c *gin.Context, err error) {
	status := http.StatusBadRequest
	code := "SITE_INVALID_REQUEST"
	data := gin.H{}
	switch {
	case errors.Is(err, model.ErrTokenPlanNotifyOnly):
		status = http.StatusBadRequest
		code = "TOKENPLAN_NOTIFY_ONLY"
	case errors.Is(err, model.ErrSiteProfileVersionConflict):
		status = http.StatusConflict
		code = "SITE_REVISION_CONFLICT"
		siteKey := c.Param("site_key")
		if p, qerr := model.GetSiteProfileByKey(c.Request.Context(), siteKey); qerr == nil {
			data["current_revision"] = p.LockRevision
			data["current_lock_revision"] = p.LockRevision
			data["live_version"] = p.LiveVersion
		}
	case errors.Is(err, model.ErrSiteProfileNotFound), errors.Is(err, gorm.ErrRecordNotFound), strings.Contains(err.Error(), "site not found"):
		status = http.StatusNotFound
		code = "SITE_NOT_FOUND"
	case strings.Contains(err.Error(), "already exists"), strings.Contains(err.Error(), "already bound to site"), strings.Contains(err.Error(), "already belongs to site"):
		status = http.StatusConflict
		code = "SITE_ALREADY_EXISTS"
	case strings.Contains(err.Error(), "cannot be claimed"), strings.Contains(err.Error(), "cannot be modified"), strings.Contains(err.Error(), "cannot be claimed by a site"):
		status = http.StatusForbidden
		code = "SITE_PLAN_OWNERSHIP_FORBIDDEN"
	}
	common.ApiErrorStatus(c, status, err, gin.H{"code": code}, gin.H{"data": data})
}

func siteGetNotFound(c *gin.Context, err error) {
	code := "SITE_NOT_FOUND"
	status := http.StatusNotFound
	if err == nil {
		common.ApiSuccess(c, nil)
		return
	}
	common.ApiErrorStatus(c, status, err, gin.H{"code": code})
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
		siteAdminError(c, err)
		return
	}
	// Static Token Plan facade (APIDUO_CODING_HOSTS) is managed by env/surface, never a credit site profile;
	// surface it in Site Matrix as a notify-only entry so operators can configure its expiry reminders.
	// Defensive filter: reserved site_key='tokenplan' is served only as the virtual notification entry.
	filtered := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if sk, _ := item["site_key"].(string); model.IsTokenPlanNotifyScope(sk) {
			continue
		}
		filtered = append(filtered, item)
	}
	items = append(filtered, model.ListNotifySiteSummaries()...)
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
		siteAdminError(c, errors.New("invalid JSON body"))
		return
	}
	req.SiteKey = strings.ToLower(strings.TrimSpace(req.SiteKey))
	if model.IsTokenPlanNotifyScope(req.SiteKey) {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrTokenPlanNotifyOnly, gin.H{"code": "TOKENPLAN_NOTIFY_ONLY"})
		return
	}
	if req.Ecosystem == "" {
		req.Ecosystem = model.EcosystemWorkBuddy
	}
	p, doc, err := model.CreateSiteProfileDraft(c.Request.Context(), req.SiteKey, req.Ecosystem, req.Host, req.CloneFrom, siteActor(c))
	if err != nil {
		siteAdminError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"id": p.Id, "site_key": p.SiteKey, "lock_revision": p.LockRevision, "draft": doc,
	})
}

func AdminGetSiteProfile(c *gin.Context) {
	if model.IsTokenPlanNotifyScope(c.Param("site_key")) {
		draft := model.SiteProfileDoc{}
		if items := model.ListNotifySiteSummaries(); len(items) > 0 {
			if d, ok := items[0]["draft"].(model.SiteProfileDoc); ok {
				draft = d
			}
		}
		common.ApiSuccess(c, gin.H{
			"id":            0,
			"site_key":      model.TokenPlanNotifySiteKey,
			"enabled":       true,
			"lock_revision": 0,
			"live_version":  0,
			"kind":          "gateway_surface",
			"notify_only":   true,
			"draft":         draft,
			"live":          nil,
			"revisions":     []model.SiteProfileRevision{},
		})
		return
	}
	siteKey := c.Param("site_key")
	p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey)
	if err != nil || p == nil {
		siteGetNotFound(c, err)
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
	if model.IsTokenPlanNotifyScope(c.Param("site_key")) {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrTokenPlanNotifyOnly, gin.H{"code": "TOKENPLAN_NOTIFY_ONLY"})
		return
	}
	siteKey := c.Param("site_key")
	var req saveSiteDraftRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		siteAdminError(c, errors.New("invalid JSON body"))
		return
	}
	newLock, norm, err := model.SaveSiteProfileDraft(c.Request.Context(), siteKey, req.ExpectedLock, req.Doc)
	if err != nil {
		siteAdminError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"lock_revision": newLock, "draft": norm})
}

type preflightSiteRequest struct {
	Doc        *model.SiteProfileDoc `json:"doc"`
	ForPublish bool                  `json:"for_publish"`
}

func AdminPreflightSiteProfile(c *gin.Context) {
	if model.IsTokenPlanNotifyScope(c.Param("site_key")) {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrTokenPlanNotifyOnly, gin.H{"code": "TOKENPLAN_NOTIFY_ONLY"})
		return
	}
	siteKey := c.Param("site_key")
	var req preflightSiteRequest
	_ = c.ShouldBindJSON(&req)
	var doc model.SiteProfileDoc
	if req.Doc != nil {
		doc = *req.Doc
		doc.SiteKey = siteKey
	} else {
		p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey)
		if err != nil || p == nil {
			siteGetNotFound(c, err)
			return
		}
		if err := json.Unmarshal([]byte(p.DraftDoc), &doc); err != nil {
			siteAdminError(c, errors.New("stored draft is not valid JSON"))
			return
		}
	}
	items, norm, err := model.PreflightSiteDoc(c.Request.Context(), doc, req.ForPublish)
	if err != nil {
		siteAdminError(c, err)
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
	if model.IsTokenPlanNotifyScope(c.Param("site_key")) {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrTokenPlanNotifyOnly, gin.H{"code": "TOKENPLAN_NOTIFY_ONLY"})
		return
	}
	siteKey := c.Param("site_key")
	var req publishSiteRequest
	_ = c.ShouldBindJSON(&req)
	docForPre := req.Doc
	if docForPre == nil {
		if p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey); err == nil && p != nil {
			var d model.SiteProfileDoc
			if json.Unmarshal([]byte(p.DraftDoc), &d) == nil {
				docForPre = &d
			}
		}
	}
	if docForPre != nil {
		items, _, err := model.PreflightSiteDoc(c.Request.Context(), *docForPre, true)
		if err != nil {
			siteAdminError(c, err)
			return
		}
		for _, it := range items {
			if it.Level == "fail" {
				common.ApiErrorStatus(c, http.StatusUnprocessableEntity, errors.New("preflight failed: "+it.Text),
					gin.H{"code": "SITE_PREFLIGHT_FAILED"}, gin.H{"data": gin.H{"failed_code": it.Code, "items": items}})
				return
			}
		}
	}
	rev, pubDoc, err := model.PublishSiteProfile(c.Request.Context(), siteKey, req.ExpectedLock, req.Doc, req.Note, siteActor(c))
	if err != nil {
		siteAdminError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"version": rev.Version, "content_hash": rev.ContentHash, "doc": pubDoc})
}

type rollbackSiteRequest struct {
	Version      int   `json:"version"`
	ExpectedLock int64 `json:"expected_lock_revision"`
}

func AdminRollbackSiteProfile(c *gin.Context) {
	if model.IsTokenPlanNotifyScope(c.Param("site_key")) {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrTokenPlanNotifyOnly, gin.H{"code": "TOKENPLAN_NOTIFY_ONLY"})
		return
	}
	siteKey := c.Param("site_key")
	var req rollbackSiteRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Version <= 0 {
		siteAdminError(c, errors.New("version must be a positive integer"))
		return
	}
	rev, err := model.RollbackSiteProfile(c.Request.Context(), siteKey, req.Version, req.ExpectedLock, siteActor(c))
	if err != nil {
		if strings.Contains(err.Error(), "target revision not found") {
			common.ApiErrorStatus(c, http.StatusNotFound, err, gin.H{"code": "SITE_REVISION_NOT_FOUND"})
			return
		}
		siteAdminError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"version": rev.Version, "content_hash": rev.ContentHash})
}

type setSiteEnabledRequest struct {
	Enabled      bool  `json:"enabled"`
	ExpectedLock int64 `json:"expected_lock_revision"`
}

func AdminSetSiteProfileEnabled(c *gin.Context) {
	if model.IsTokenPlanNotifyScope(c.Param("site_key")) {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrTokenPlanNotifyOnly, gin.H{"code": "TOKENPLAN_NOTIFY_ONLY"})
		return
	}
	var req setSiteEnabledRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		siteAdminError(c, errors.New("invalid JSON body"))
		return
	}
	newLock, err := model.SetSiteProfileEnabled(c.Request.Context(), c.Param("site_key"), req.Enabled, req.ExpectedLock)
	if err != nil {
		siteAdminError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": req.Enabled, "lock_revision": newLock})
}

// AdminUpsertSitePlan creates or updates a Coding Plan bound to this site (one-click from site editor).
type upsertSitePlanRequest struct {
	PlanID               int     `json:"plan_id"`
	Title                string  `json:"title"`
	Subtitle             string  `json:"subtitle"`
	SalePriceCNY         float64 `json:"sale_price_cny"`
	Credits              int64   `json:"credits"`
	WindowShortCredits   int64   `json:"window_short_credits"`
	WindowLongCredits    int64   `json:"window_long_credits"`
	Concurrency          int     `json:"concurrency"`
	TokenLimit           int     `json:"token_limit"`
	RPMLimit             int     `json:"rpm_limit"`
	DurationUnit         string  `json:"duration_unit"`
	DurationValue        int     `json:"duration_value"`
	ValidityDays         int     `json:"validity_days"`
	PoolKind             string  `json:"pool_kind"`
	Enabled              bool    `json:"enabled"`
	SortOrder            int     `json:"sort_order"`
	AllowBalancePay      *bool   `json:"allow_balance_pay"`
	AllowWalletOverflow  *bool   `json:"allow_wallet_overflow"`
	ExpectedLockRevision int64   `json:"expected_lock_revision"`
}

func AdminUpsertSitePlan(c *gin.Context) {
	if model.IsTokenPlanNotifyScope(c.Param("site_key")) {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrTokenPlanNotifyOnly, gin.H{"code": "TOKENPLAN_NOTIFY_ONLY"})
		return
	}
	siteKey := c.Param("site_key")
	var req upsertSitePlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		siteAdminError(c, errors.New("invalid JSON body"))
		return
	}
	doc := model.FindPublishedSiteByKey(siteKey)
	if doc == nil {
		p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey)
		if err != nil || p == nil {
			siteGetNotFound(c, err)
			return
		}
		var d model.SiteProfileDoc
		if err := common.UnmarshalJsonStr(p.DraftDoc, &d); err != nil {
			siteAdminError(c, errors.New("site draft not found"))
			return
		}
		doc = &d
	}
	q := doc.Unit.QuotaPerUnit
	if q <= 0 {
		q = 500000
	}
	if req.Credits <= 0 || req.SalePriceCNY <= 0 {
		siteAdminError(c, errors.New("credits and sale_price_cny must be greater than 0"))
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
	// PoolKind: "subscription" (monthly pool, month/1) | "yearly" (annual pool, year/1) | "topup" (credit pack pool, day/validity_days, default 365).
	// Three independent pool types coexist per user per site: subscription -> yearly -> topup deduction priority.
	if err := model.ValidateSitePlanPoolKindInput(req.PoolKind, req.DurationUnit, req.DurationValue); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err, gin.H{"code": "SITE_POOL_KIND_INVALID"})
		return
	}
	poolKind := model.ResolveSitePlanPoolKind(req.PoolKind, req.DurationUnit)
	if poolKind == model.CreditPoolKindSubscription || poolKind == model.CreditPoolKindYearly {
		if poolKind == model.CreditPoolKindYearly {
			req.DurationUnit = model.SubscriptionDurationYear
		} else {
			req.DurationUnit = model.SubscriptionDurationMonth
		}
		req.DurationValue = 1
	} else {
		if req.ValidityDays > 0 {
			req.DurationUnit = model.SubscriptionDurationDay
			req.DurationValue = req.ValidityDays
		} else if req.DurationUnit == "" || req.DurationValue <= 0 {
			req.DurationUnit = model.SubscriptionDurationDay
			req.DurationValue = model.CreditPackDefaultValidityDays
		}
	}
	req.PoolKind = poolKind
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

	targets := make([]string, 0, len(doc.Models))
	for _, m := range doc.Models {
		if m.Enabled {
			targets = append(targets, m.TargetID)
		}
	}

	savedPlan, lockRev, txErr := model.UpsertSiteCodingPlanWithLock(c.Request.Context(), siteKey, model.SitePlanUpsertInput{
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
		PoolKind:            poolKind,
		Enabled:             req.Enabled,
		SortOrder:           req.SortOrder,
		AllowBalancePay:     allowBal,
		AllowWalletOverflow: allowOverflow,
		TargetPrefixes:      targets,
	}, req.ExpectedLockRevision)
	if txErr != nil {
		siteAdminError(c, txErr)
		return
	}
	common.ApiSuccess(c, gin.H{
		"id":             savedPlan.Id,
		"title":          savedPlan.Title,
		"plan":           savedPlan,
		"plan_id":        savedPlan.Id,
		"pool_kind":      poolKind,
		"duration_unit":  savedPlan.DurationUnit,
		"duration_value": savedPlan.DurationValue,
		"site_key":       siteKey,
		"lock_revision":  lockRev,
		"draft_plan_ids": append([]int(nil), currentDraftPlanIDs(c, siteKey)...),
	})
}

func currentDraftPlanIDs(c *gin.Context, siteKey string) []int {
	if p, err := model.GetSiteProfileByKey(c.Request.Context(), siteKey); err == nil && p != nil {
		var d model.SiteProfileDoc
		if common.UnmarshalJsonStr(p.DraftDoc, &d) == nil {
			return d.PlanIDs
		}
	}
	return nil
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
				Credits:           model.FormatCreditMultiplierLabelForQ(pin, subscription.QuotaPerCredit),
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
