package lifecycle

import (
	"slices"
	"strings"
	"time"
)

const (
	KindDiscount          = "discount"
	KindFree              = "free"
	KindNone              = "none"
	SourceCampaign        = "campaign"
	SourceNewModel        = "new_model"
	DefaultNewPromoKind   = KindDiscount
	DefaultNewPromoFactor = 0.8
	MinPromoFactor        = 0.01
	DefaultNewPromoDays   = 7
)

type Campaign struct {
	ID                           int64
	Name, Theme, Kind            string
	Copy                         string
	Factor                       float64
	ScopeAll                     bool
	Models, Groups               []string
	StartAt, EndAt               int64
	Enabled                      bool
	Priority                     int
	PerUserDayQuota, TotalBudget int64
}

type NewPromo struct {
	Kind   string
	Factor float64
	Days   int
}

type Promo struct {
	Source          string   `json:"source"`
	Kind            string   `json:"kind"`
	Factor          float64  `json:"factor"`
	CampaignID      int64    `json:"campaign_id,omitempty"`
	Name            string   `json:"name,omitempty"`
	Theme           string   `json:"theme,omitempty"`
	Label           string   `json:"label,omitempty"`
	Groups          []string `json:"groups"`
	EndsAt          int64    `json:"ends_at"`
	PerUserDayQuota int64    `json:"per_user_day_quota,omitempty"`
}

func MatchGroups(groups, groupsOfViewer []string) bool {
	if len(groups) == 0 {
		return true
	}
	for _, g := range groupsOfViewer {
		if slices.Contains(groups, g) {
			return true
		}
	}
	return false
}

func (c Campaign) ActiveFor(modelName string, now time.Time) bool {
	return c.Enabled && c.StartAt <= now.Unix() && now.Unix() < c.EndAt && (c.ScopeAll || slices.Contains(c.Models, modelName))
}

func (np NewPromo) at(releaseDate string, now time.Time) *Promo {
	if np.Kind == "" {
		np.Kind = DefaultNewPromoKind
	}
	// 免费促销需每日额度或总预算的原子预留与结算，预算账本落地前禁用。
	if releaseDate == "" || np.Kind != KindDiscount {
		return nil
	}
	release, err := time.ParseInLocation(time.DateOnly, releaseDate, now.Location())
	if err != nil || now.Before(release) {
		return nil
	}
	if np.Days <= 0 || np.Days > maxDurationDays {
		np.Days = DefaultNewPromoDays
	}
	end := release.Add(time.Duration(np.Days) * day)
	if !now.Before(end) {
		return nil
	}
	if !(np.Factor >= MinPromoFactor && np.Factor <= 1) {
		np.Factor = DefaultNewPromoFactor
	}
	return &Promo{
		Source: SourceNewModel, Kind: np.Kind, Factor: np.Factor,
		Name: "上新特惠", Label: "上新特惠", Theme: "上新", EndsAt: end.Unix(),
	}
}

func ResolvePromo(modelName, releaseDate string, np NewPromo, campaigns []Campaign, groupsOfViewer []string, now time.Time, opt Options) *Promo {
	best := np.at(releaseDate, now)
	priority := -1
	for _, c := range campaigns {
		if !c.ActiveFor(modelName, now) || !MatchGroups(c.Groups, groupsOfViewer) {
			continue
		}
		rate := c.Factor
		// 免费活动与免费上新共用预算护栏。
		if c.Kind != KindDiscount || !(rate >= MinPromoFactor && rate <= 1) {
			continue
		}
		if best != nil {
			if rate > best.Factor {
				continue
			}
			if rate == best.Factor && (c.Priority < priority || c.Priority == priority && c.ID >= best.CampaignID) {
				continue
			}
		}
		priority = c.Priority
		label := strings.TrimSpace(c.Copy)
		if label == "" {
			label = c.Name
		}
		best = &Promo{
			Source: SourceCampaign, Kind: c.Kind, Factor: rate, CampaignID: c.ID,
			Name: c.Name, Theme: c.Theme, Label: label, Groups: c.Groups,
			EndsAt: c.EndAt, PerUserDayQuota: c.PerUserDayQuota,
		}
	}
	if best != nil {
		best.Groups = append([]string(nil), best.Groups...)
	}
	return best
}

func PromoRate(p *Promo) float64 {
	if p == nil {
		return 1
	}
	if p.Kind == KindFree {
		return 0
	}
	return p.Factor
}

// SplitMultiplier returns the model charge multiplier and the winning discount path.
func SplitMultiplier(base float64, promo *Promo, personalRate float64, hasPersonal bool) (final, promoFactor float64, hasPromo, personalApplied bool) {
	if promo != nil && base > 0 {
		if rate := PromoRate(promo); rate >= MinPromoFactor && rate <= 1 {
			promoPath := base * rate
			// 同价（含浮点误差）优先促销，避免改写组倍率。
			if hasPersonal && personalRate > 0 && personalRate < promoPath-1e-9 {
				return personalRate, 0, false, true
			}
			return promoPath, rate, true, false
		}
	}
	if hasPersonal && personalRate > 0 {
		return personalRate, 0, false, true
	}
	return base, 0, false, false
}

func FinalGroupRatio(base float64, promo *Promo, personalRate float64, hasPersonal bool) float64 {
	final, _, _, _ := SplitMultiplier(base, promo, personalRate, hasPersonal)
	return final
}
