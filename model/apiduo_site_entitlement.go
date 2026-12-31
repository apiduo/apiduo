package model

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/shopspring/decimal"
)

// SubscriptionModelRate is the purchase-time frozen credit price per 1M tokens for one target model.
type SubscriptionModelRate struct {
	TargetID     string  `json:"target_id"`
	PinCredits   float64 `json:"pin_credits"`
	POutCredits  float64 `json:"pout_credits"`
	PCrCredits   float64 `json:"pcr_credits"`
	PCcCredits   float64 `json:"pcc_credits"`
	PCc1hCredits float64 `json:"pcc1h_credits"`
	// AliasIDs are client-facing names mapped to TargetID for this site/subscription (metadata only).
	AliasIDs []string `json:"alias_ids,omitempty"`
}

// SubscriptionRates returns decoded purchase-time credit rates (nil for legacy subscriptions).
func (sub *UserSubscription) SubscriptionRates() map[string]SubscriptionModelRate {
	out := map[string]SubscriptionModelRate{}
	if sub == nil || sub.EntitlementVersion < 1 || strings.TrimSpace(sub.CodingModelRates) == "" {
		return out
	}
	var list []SubscriptionModelRate
	if err := common.UnmarshalJsonStr(sub.CodingModelRates, &list); err != nil {
		return out
	}
	for _, r := range list {
		if r.TargetID != "" {
			out[r.TargetID] = r
		}
	}
	return out
}

// IsSiteCreditSubscription reports whether this subscription uses site-scoped exact entitlement + credit unit.
func (sub *UserSubscription) IsSiteCreditSubscription() bool {
	return sub != nil && sub.EntitlementVersion >= 1 && strings.TrimSpace(sub.SiteKey) != "" && sub.QuotaPerCredit > 0
}

// siteQuotaPerCreditForPlan returns Q (quota per 1 credit unit) for a plan belonging to a site.
func siteQuotaPerCreditForPlan(siteKey string) int64 {
	if strings.TrimSpace(siteKey) == "" {
		return 0
	}
	doc := FindPublishedSiteByKey(siteKey)
	if doc != nil && doc.Unit.QuotaPerUnit > 0 {
		return doc.Unit.QuotaPerUnit
	}
	return 500000
}

// planSiteModelRates returns the enabled model entries from the site's published profile that belong to plan.
func planSiteModelRates(plan *SubscriptionPlan) []SiteModelRate {
	if plan == nil || strings.TrimSpace(plan.SiteKey) == "" {
		return nil
	}
	doc := FindPublishedSiteByKey(plan.SiteKey)
	if doc == nil {
		return nil
	}
	extra := DecodeCodingStringList(plan.CodingModelPrefixes)
	var out []SiteModelRate
	for _, m := range doc.Models {
		if !m.Enabled {
			continue
		}
		// If plan specifies extra target prefixes, require match on target_id OR public_id;
		// otherwise the plan inherits the site's full published model catalog.
		if len(extra) > 0 {
			if !codingplan.MatchModel(extra, m.TargetID) && !codingplan.MatchModel(extra, m.PublicID) {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

// snapshotModelPrefixesForPlan builds the frozen target_id model list for purchase.
func snapshotModelPrefixesForPlan(plan *SubscriptionPlan) []string {
	if plan == nil || plan.EntitlementVersion < 1 || strings.TrimSpace(plan.SiteKey) == "" {
		return EffectiveCodingModelPrefixes(DecodeCodingStringList(plan.CodingModelPrefixes))
	}
	models := planSiteModelRates(plan)
	targets := make([]string, 0, len(models))
	for _, m := range models {
		targets = append(targets, m.TargetID)
	}
	// Do NOT merge global common prefixes for site-scoped subscriptions.
	return codingplan.NormalizePrefixes(targets)
}

// snapshotModelRatesForPlanJSON freezes the credit unit prices for each target model at purchase time.
func snapshotModelRatesForPlanJSON(plan *SubscriptionPlan) string {
	if plan == nil || plan.EntitlementVersion < 1 || strings.TrimSpace(plan.SiteKey) == "" {
		return ""
	}
	models := planSiteModelRates(plan)
	rates := make([]SubscriptionModelRate, 0, len(models))
	for _, m := range models {
		alias := m.PublicID
		rates = append(rates, SubscriptionModelRate{
			TargetID:     m.TargetID,
			PinCredits:   m.PinCredits,
			POutCredits:  m.POutCredits,
			PCrCredits:   m.PCrCredits,
			PCcCredits:   m.PCcCredits,
			PCc1hCredits: m.PCc1hCredits,
			AliasIDs:     []string{alias},
		})
	}
	if len(rates) == 0 {
		return ""
	}
	encoded, err := common.Marshal(rates)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// EffectiveSubscriptionModelPrefixesForSub returns the exact allowlist for a subscription.
// entitlement_version >= 1 subscriptions use ONLY their snapshot prefixes (no global common prefix merge),
// preventing cross-site model leakage when global common models change.
func EffectiveSubscriptionModelPrefixesForSub(sub *UserSubscription) []string {
	if sub == nil {
		return nil
	}
	snap := DecodeCodingStringList(sub.CodingModelPrefixes)
	if sub.EntitlementVersion >= 1 && strings.TrimSpace(sub.SiteKey) != "" {
		return codingplan.NormalizePrefixes(snap)
	}
	return EffectiveSubscriptionModelPrefixes(snap)
}

// SitePlanVisibilityForHost returns true if plan should be listed on pages served under host.
func SitePlanVisibilityForHost(host string, plan *SubscriptionPlan) bool {
	if plan == nil {
		return false
	}
	siteDoc := FindPublishedSiteByHost(host)
	planSite := strings.TrimSpace(plan.SiteKey)
	if siteDoc == nil {
		// Not a published independent site (e.g. main full surface): only show unassigned default plans.
		return planSite == ""
	}
	if siteDoc.Unit.Kind == "credits" || siteDoc.Ecosystem == EcosystemWorkBuddy && siteDoc.TemplateKey == SiteTemplateCreditsV1 {
		// Credits site: only show plans explicitly bound to this site_key
		return planSite == siteDoc.SiteKey && containsInt(siteDoc.PlanIDs, plan.Id)
	}
	// Legacy currency site profile: show unassigned plans or plans bound to itself
	return planSite == "" || planSite == siteDoc.SiteKey
}

func containsInt(list []int, target int) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

// FilterPublicPlansForHost filters public subscription plans by requesting Host site ownership.
func FilterPublicPlansForHost(host string, plans []SubscriptionPlan) []SubscriptionPlan {
	out := make([]SubscriptionPlan, 0, len(plans))
	for _, p := range plans {
		if SitePlanVisibilityForHost(host, &p) {
			out = append(out, p)
		}
	}
	return out
}

// FilterUserSubscriptionsForHost filters a user's active subscriptions to those belonging to the current site host.
// For site profiles with kind=currency, only unassigned or matching subscriptions are shown in primary view.
func FilterUserSubscriptionsForHost(host string, subs []UserSubscription) []UserSubscription {
	siteDoc := FindPublishedSiteByHost(host)
	if siteDoc == nil {
		out := make([]UserSubscription, 0, len(subs))
		for _, s := range subs {
			if strings.TrimSpace(s.SiteKey) == "" {
				out = append(out, s)
			}
		}
		return out
	}
	out := make([]UserSubscription, 0, len(subs))
	for _, s := range subs {
		sk := strings.TrimSpace(s.SiteKey)
		if siteDoc.Unit.Kind == "credits" {
			if sk == siteDoc.SiteKey {
				out = append(out, s)
			}
		} else if sk == "" || sk == siteDoc.SiteKey {
			out = append(out, s)
		}
	}
	return out
}

// FilterUserSubscriptionsForUser is for user status API: only subscriptions belonging to current request Host.
func FilterUserSubscriptionsForUser(host string, subs []UserSubscription) []UserSubscription {
	if siteDoc := FindPublishedSiteByHost(host); siteDoc != nil {
		return FilterUserSubscriptionsForHost(host, subs)
	}
	// On non-site hosts, show only default unassigned subscriptions
	out := make([]UserSubscription, 0, len(subs))
	for _, s := range subs {
		if strings.TrimSpace(s.SiteKey) == "" {
			out = append(out, s)
		}
	}
	return out
}

// ApplySiteSubscriptionModelMapping injects token_model_mapping into gin context for site subscriptions.
// Strict mode (passthrough=false) maps every site PublicID -> TargetID plus self-mapping for allowed TargetIDs,
// so only models in the subscription's frozen catalog can be invoked and downstream whitelist/channel selection
// always sees canonical target IDs.
func ApplySiteSubscriptionModelMapping(c interface{ Set(string, any) }, sub *UserSubscription) {
	if sub == nil || sub.EntitlementVersion < 1 || strings.TrimSpace(sub.SiteKey) == "" {
		return
	}
	prefixes := EffectiveSubscriptionModelPrefixesForSub(sub)
	mapping := map[string]string{}
	// Self-map canonical target IDs so clients that use target_id directly are allowed within catalog
	for _, t := range prefixes {
		if !strings.HasSuffix(t, "*") {
			mapping[t] = t
		}
	}
	// Map site public IDs (aliases) to TargetIDs if target passes allowlist
	if doc := FindPublishedSiteByKey(sub.SiteKey); doc != nil {
		for _, m := range doc.Models {
			if m.Enabled && codingplan.MatchModel(prefixes, m.TargetID) {
				mapping[m.PublicID] = m.TargetID
			}
		}
	}
	// Also map alias_ids stored in frozen model rate snapshot
	for _, r := range sub.SubscriptionRates() {
		if codingplan.MatchModel(prefixes, r.TargetID) {
			for _, alias := range r.AliasIDs {
				if alias != "" {
					mapping[alias] = r.TargetID
				}
			}
		}
	}
	if len(mapping) > 0 {
		c.Set("token_model_mapping", mapping)
		// Strict mode: unmapped model names are rejected by distributor BEFORE allowlist check.
		c.Set("token_model_mapping_passthrough", false)
	}
}

// SiteCreditExpressionForRate builds a linear token pricing expression representing the frozen credit prices.
// Because quota = exprOutput / 1e6 * QuotaPerUnit, we set coefficients = creditPricePerMillion * (Q / QuotaPerUnit)
// so that the settled quota equals credits * Q exactly.
func SiteCreditExpressionForRate(rate SubscriptionModelRate, quotaPerCredit int64) (string, error) {
	if quotaPerCredit <= 0 {
		return "", fmt.Errorf("quota_per_credit must be positive")
	}
	scale := decimal.NewFromInt(quotaPerCredit).Div(decimal.NewFromInt(int64(common.QuotaPerUnit)))
	coef := func(v float64) string {
		return decimal.NewFromFloat(v).Mul(scale).String()
	}
	// Include cr, cc, cc1h variables explicitly so cached reads and cache writes are priced at their own rates
	// and excluded from base input 'p' by the token normalizer.
	return fmt.Sprintf("p * %s + c * %s + cr * %s + cc * %s + cc1h * %s",
		coef(rate.PinCredits), coef(rate.POutCredits), coef(rate.PCrCredits), coef(rate.PCcCredits), coef(rate.PCc1hCredits)), nil
}

// BuildSiteCreditBillingSnapshot constructs a BillingSnapshot from a frozen subscription model rate.
func BuildSiteCreditBillingSnapshot(sub *UserSubscription, billingModelName string, promptTokens int, preConsumeMult float64) (*billingexpr.BillingSnapshot, error) {
	if sub == nil || !sub.IsSiteCreditSubscription() {
		return nil, nil
	}
	rates := sub.SubscriptionRates()
	r, ok := rates[billingModelName]
	if !ok {
		// Client-facing alias (e.g. public_id before mapping, or an explicit alias_ids entry):
		// resolve to the frozen target rate so billing never falls back to catalog prices.
		for _, candidate := range rates {
			if codingplan.MatchModel([]string{candidate.TargetID}, billingModelName) {
				r, ok = candidate, true
				break
			}
			for _, alias := range candidate.AliasIDs {
				if alias != "" && codingplan.MatchModel([]string{alias}, billingModelName) {
					r, ok = candidate, true
					break
				}
			}
			if ok {
				break
			}
		}
	}
	if !ok {
		return nil, nil
	}
	expr, err := SiteCreditExpressionForRate(r, sub.QuotaPerCredit)
	if err != nil {
		return nil, err
	}
	hash := billingexpr.ExprHashString(expr)
	rawCost, trace, err := billingexpr.RunExprByHashWithRequest(expr, hash, billingexpr.TokenParams{
		P: float64(promptTokens), C: 0, Len: float64(promptTokens),
	}, billingexpr.RequestInput{})
	if err != nil {
		return nil, err
	}
	mult := preConsumeMult
	if mult <= 0 {
		mult = 1.0
	}
	if trace.BillingUnit != billingexpr.BillingUnitToken {
		mult = 1.0
	}
	quotaBeforeGroup := rawCost / 1_000_000 * float64(common.QuotaPerUnit)
	preConsumed := billingexpr.QuotaRound(quotaBeforeGroup * mult)
	return &billingexpr.BillingSnapshot{
		GroupRatio:                1.0,
		BillingMode:               "tiered_expr",
		ModelName:                 billingModelName,
		ExprString:                expr,
		ExprHash:                  hash,
		EstimatedPromptTokens:     promptTokens,
		EstimatedCompletionTokens: 0,
		PreConsumeMultiplier:      mult,
		EstimatedQuotaBeforeGroup: quotaBeforeGroup,
		EstimatedQuotaAfterGroup:  preConsumed,
		EstimatedTier:             trace.MatchedTier,
		EstimatedBillingUnit:      trace.BillingUnit,
		QuotaPerUnit:              float64(common.QuotaPerUnit),
		ExprVersion:               billingexpr.ExprVersion(expr),
	}, nil
}

// FormatCreditMultiplierLabel returns standard WorkBuddy credits label e.g. "0.53x".
// Anchor is fixed in real token price: 1.0x = 20 credits per 1M input tokens at Q=500,000,
// i.e. 10,000,000 quota per 1M tokens. Normalizing by quotaPerCredit (Q) keeps the displayed
// multiplier identical to actual quota burn speed regardless of the site's credit scale Q.
func FormatCreditMultiplierLabel(pinCredits float64) string {
	return FormatCreditMultiplierLabelForQ(pinCredits, 500000)
}

func FormatCreditMultiplierLabelForQ(pinCredits float64, quotaPerCredit int64) string {
	if quotaPerCredit <= 0 {
		quotaPerCredit = 500000
	}
	if pinCredits <= 0 {
		pinCredits = 0.01 * 20.0 * (500000.0 / float64(quotaPerCredit))
	}
	// Anchor pin for 1.0x: 20 * (500000 / Q)
	anchorPin := 20.0 * (500000.0 / float64(quotaPerCredit))
	mult := pinCredits / anchorPin
	// Round to 2 decimals, ensure >= 0.01 so never displayed as 0.00x free
	if mult < 0.01 {
		mult = 0.01
	}
	s := strconv.FormatFloat(mult, 'f', 2, 64)
	return s + "x"
}

// AllowBalancePayValue returns normalized AllowBalancePay (nil -> true for legacy, false when explicitly false).
func (p *SubscriptionPlan) AllowBalancePayValue() bool {
	if p == nil || p.AllowBalancePay == nil {
		return p != nil && strings.TrimSpace(p.SiteKey) == ""
	}
	return *p.AllowBalancePay
}
