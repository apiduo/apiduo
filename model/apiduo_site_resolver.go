package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// init wires DB-published site profiles into common's surface and BrandSite resolvers.
// Registered at process init (snapshot is empty until EnsureSiteProfileSchema loads it).
func init() {
	common.RegisterSiteSurfaceResolver(func(normalizedHost string) string {
		snap := CurrentSiteSnapshot()
		if _, ok := snap.ByHost[normalizedHost]; ok {
			return common.SurfaceCoding
		}
		return ""
	})

	common.RegisterBrandSiteResolver(func(hostHeader string) *common.BrandSite {
		doc := FindPublishedSiteByHost(hostHeader)
		if doc == nil {
			return nil
		}
		brandName := doc.Brand.SiteName
		return &common.BrandSite{
			Hosts:                 append([]string(nil), doc.Hosts...),
			PublicOrigin:          doc.PublicOrigin,
			SiteName:              brandName,
			Logo:                  doc.Brand.Logo,
			Surface:               common.SurfaceCoding,
			ICPNumber:             doc.Brand.ICPNumber,
			AuthMethods:           append([]string(nil), doc.Auth.AuthMethods...),
			MobileRegisterEnabled: doc.Auth.MobileRegisterEnabled,
			PasswordLoginEnabled:  doc.Auth.PasswordLoginEnabled,
			PlanIDs:               append([]int(nil), doc.PlanIDs...),
		}
	})
}

// GetCodingPlanSiteBrandingForHost returns site branding for the specific Host:
// published DB site -> its Brand; otherwise global coding_plan_setting.site_branding.
func GetCodingPlanSiteBrandingForHost(host string) CodingPlanSiteBranding {
	if doc := FindPublishedSiteByHost(host); doc != nil {
		return CodingPlanSiteBranding{SiteName: doc.Brand.SiteName, Logo: doc.Brand.Logo}
	}
	return GetCodingPlanSiteBranding()
}

// PublicSiteContextForHost builds the public, non-sensitive site context exposed on /api/status.
func PublicSiteContextForHost(host string) map[string]any {
	doc := FindPublishedSiteByHost(host)
	if doc == nil {
		return nil
	}
	// Sanitize prompts: never expose template internals that aren't needed by anonymous visitors;
	// expose onboarding kinds & summaries so landing can render.
	onboardingPublic := make([]map[string]any, 0, len(doc.Onboarding))
	for _, ob := range doc.Onboarding {
		onboardingPublic = append(onboardingPublic, map[string]any{
			"kind":    ob.Kind,
			"target":  ob.Target,
			"title":   ob.Title,
			"summary": ob.Summary,
		})
	}
	modelsPublic := make([]map[string]any, 0, len(doc.Models))
	for _, m := range doc.Models {
		modelsPublic = append(modelsPublic, map[string]any{
			"public_id":     m.PublicID,
			"target_id":     m.TargetID,
			"pin_credits":   m.PinCredits,
			"pout_credits":  m.POutCredits,
			"pcr_credits":   m.PCrCredits,
			"multiple":      m.Multiple,
			"credits_label": FormatCreditMultiplierLabelForQ(m.PinCredits, doc.Unit.QuotaPerUnit),
		})
	}
	return map[string]any{
		"site_key":      doc.SiteKey,
		"ecosystem":     doc.Ecosystem,
		"template_key":  doc.TemplateKey,
		"surface":       doc.Surface,
		"public_origin": doc.PublicOrigin,
		"brand": map[string]any{
			"site_name":     doc.Brand.SiteName,
			"logo":          doc.Brand.Logo,
			"primary_color": doc.Brand.PrimaryColor,
			"icp_number":    doc.Brand.ICPNumber,
			"brand_short":   doc.Brand.BrandShort,
		},
		"unit": map[string]any{
			"kind":           doc.Unit.Kind,
			"unit_label":     doc.Unit.UnitLabel,
			"quota_per_unit": doc.Unit.QuotaPerUnit,
		},
		"settlement": map[string]any{
			"methods":           doc.Settlement.Methods,
			"allow_balance_pay": doc.Settlement.AllowBalancePay,
		},
		"hero":       doc.Hero,
		"plan_ids":   doc.PlanIDs,
		"models":     modelsPublic,
		"onboarding": onboardingPublic,
	}
}

// SiteQuotaPerUnitForSubscription returns Q for display conversion (falls back to common.QuotaPerUnit).
func SiteQuotaPerUnitForSubscription(sub *UserSubscription) int64 {
	if sub != nil && sub.QuotaPerCredit > 0 {
		return sub.QuotaPerCredit
	}
	return int64(common.QuotaPerUnit)
}

// NormalizeSiteKeyForPlan trims and validates optional site_key on plans.
func NormalizeSiteKeyForPlan(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return "", nil
	}
	if err := ValidateSiteKey(raw); err != nil {
		return "", err
	}
	return raw, nil
}
