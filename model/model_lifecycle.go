package model

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const (
	ModelLifecycleSettingOptionKey    = "model_lifecycle_setting"
	ModelLifecycleIdleScanAtOptionKey = "model_lifecycle_idle_scan_at"
	// 每日巡检超过 48 小时未更新时关闭自动下架。
	lifecycleIdleScanMaxAge = 48 * time.Hour
)

type lifecycleWindow struct{ startAt, endAt int64 }

type lifecycleModelInput struct {
	releaseDate, sunsetDate     string
	listedAt, lastUsedAt        int64
	pinned, protected, fromRule bool
	protectWindows              []lifecycleWindow
	aliasOf                     string
	newPromo                    lifecycle.NewPromo
}

func (in lifecycleModelInput) promoEmpty() bool {
	return in.releaseDate == "" && in.newPromo == (lifecycle.NewPromo{})
}

type lifecycleSnapshot struct {
	inputs          map[string]lifecycleModelInput
	campaigns       []lifecycle.Campaign
	options         lifecycle.Options
	idleScanAt      int64
	ready           bool
	optionsFallback bool // 连续解码失败时，不能将临时默认值当作已验证配置。
}

func deriveLifecycleSnapshot(metaMap map[string]*Model, campaigns []lifecycle.Campaign, opts lifecycle.Options, idleScanAt int64, prefixes []string, protectAll bool) lifecycleSnapshot {
	snap := lifecycleSnapshot{
		inputs:    make(map[string]lifecycleModelInput, len(metaMap)),
		campaigns: campaigns, options: opts.Normalize(), idleScanAt: idleScanAt, ready: true,
	}
	for name, meta := range metaMap {
		if meta == nil {
			continue
		}
		in := lifecycleModelInput{
			releaseDate: meta.ReleaseDate, sunsetDate: meta.SunsetDate, listedAt: meta.CreatedTime, lastUsedAt: meta.LastUsedAt,
			fromRule: meta.NameRule != NameRuleExact, pinned: meta.AutoRetirePinned, aliasOf: meta.AliasOf,
			protected: protectAll || codingplan.MatchModel(prefixes, name),
			newPromo:  lifecycle.NewPromo{Kind: meta.NewPromoKind, Factor: meta.NewPromoFactor, Days: meta.NewPromoDays},
		}
		for _, c := range campaigns {
			if c.Enabled && c.Kind != lifecycle.KindFree && (c.ScopeAll || slices.Contains(c.Models, name)) {
				in.protectWindows = append(in.protectWindows, lifecycleWindow{c.StartAt, c.EndAt})
			}
		}
		snap.inputs[name] = in
	}
	return snap
}

// HasTable 会将查询错误也报告为 false，缺表时再核验一次，避免故障清空快照。
func lifecycleTableExists(name string) (bool, error) {
	if DB == nil {
		return false, nil
	}
	migrator := DB.Migrator()
	if migrator.HasTable(name) {
		return true, nil
	}
	tables, err := migrator.GetTables()
	if err != nil {
		return false, err
	}
	return slices.Contains(tables, name), nil
}

func logLifecycleLoadError(now time.Time, source string, err error) {
	if now.UnixNano() >= pricingRebuildBackoffUntil.Load() {
		common.SysError(common.LogText("lifecycle refresh failed loading %s, pricing not updated: %v", source, err))
	}
}

func loadLifecycleSettings(now time.Time) (opts lifecycle.Options, idleScanAt int64, fallback, ok bool) {
	opts = lifecycle.DefaultOptions()
	hasOptions, err := lifecycleTableExists("options")
	if err != nil {
		logLifecycleLoadError(now, "options table", err)
		return opts, 0, false, false
	}
	if hasOptions {
		raw, found, err := GetOptionRaw(ModelLifecycleIdleScanAtOptionKey)
		if err != nil {
			logLifecycleLoadError(now, ModelLifecycleIdleScanAtOptionKey, err)
			return opts, 0, false, false
		}
		if found {
			if scan, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
				idleScanAt = scan
			}
		}
		raw, found, err = GetOptionRaw(ModelLifecycleSettingOptionKey)
		if err != nil {
			logLifecycleLoadError(now, ModelLifecycleSettingOptionKey, err)
			return opts, 0, false, false
		}
		if found {
			err = common.UnmarshalJsonStr(raw, &opts)
			if err == nil && opts.AutoRetireMode != "" && opts.AutoRetireMode != lifecycle.ModeExecute && opts.AutoRetireMode != lifecycle.ModeRecommend {
				err = errors.New("invalid auto_retire_mode")
			}
			if err != nil {
				common.SysError(common.LogText("invalid lifecycle settings: %v", err))
				prev := pricingCache.Load()
				if prev != nil && prev.lifecycle.ready && !prev.lifecycle.optionsFallback && prev.lifecycle.options != (lifecycle.Options{}) {
					opts = prev.lifecycle.options
				} else {
					opts, idleScanAt, fallback = lifecycle.DefaultOptions(), 0, true
				}
			}
		}
	}
	return opts.Normalize(), idleScanAt, fallback, true
}

func GetLifecycleSettings() (opts lifecycle.Options, defaults lifecycle.Options, idleScanAt int64, trackingReady bool) {
	now := time.Now()
	opts, idleScanAt, _, _ = loadLifecycleSettings(now)
	return opts, lifecycle.DefaultOptions(), idleScanAt, lifecycleTrackingReady(idleScanAt, now)
}

func SaveLifecycleSettings(opts lifecycle.Options) (lifecycle.Options, error) {
	for _, threshold := range []struct {
		name string
		days int
	}{
		{"new_days", opts.NewDays}, {"warn_days", opts.WarnDays}, {"urgent_days", opts.UrgentDays},
		{"unused_days", opts.UnusedDays}, {"grace_days", opts.GraceDays},
	} {
		if threshold.days < 1 || threshold.days > 3650 {
			return lifecycle.Options{}, fmt.Errorf("%s must be between 1 and 3650", threshold.name)
		}
	}
	if opts.UrgentDays > opts.WarnDays {
		return lifecycle.Options{}, errors.New("urgent_days must not exceed warn_days")
	}
	switch opts.AutoRetireMode {
	case "":
		opts.AutoRetireMode = lifecycle.ModeExecute
	case lifecycle.ModeExecute, lifecycle.ModeRecommend:
	default:
		return lifecycle.Options{}, errors.New("auto_retire_mode must be execute or recommend")
	}
	raw, err := common.Marshal(opts)
	if err != nil {
		return lifecycle.Options{}, err
	}
	if err := saveLifecycleOption(ModelLifecycleSettingOptionKey, string(raw)); err != nil {
		return lifecycle.Options{}, err
	}
	InvalidatePricingCache()
	return opts, nil
}

func saveLifecycleOption(key, value string) error {
	if err := UpdateOption(key, value); err != nil {
		return err
	}
	// UpdateOption does not propagate every database write error.
	stored, found, err := GetOptionRaw(key)
	if err != nil {
		return err
	}
	if !found || stored != value {
		// Reconcile a failed write without overwriting a newer local update.
		common.OptionMapRWMutex.Lock()
		if common.OptionMap[key] == value {
			if found {
				common.OptionMap[key] = stored
			} else {
				delete(common.OptionMap, key)
			}
		}
		common.OptionMapRWMutex.Unlock()
		return fmt.Errorf("%s was not persisted", key)
	}
	return nil
}

func loadCodingPlanProtectionPrefixes(now int64) ([]string, error) {
	var prefixes []string
	for _, table := range []string{"subscription_plans", "user_subscriptions"} {
		exists, err := lifecycleTableExists(table)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		q := DB.Table(table).Where("coding_enabled = ?", true)
		if table == "subscription_plans" {
			q = q.Where("enabled = ?", true)
		} else {
			q = q.Where("status = ? AND end_time > ?", "active", now)
		}
		var lists []struct{ CodingModelPrefixes string }
		if err := q.Distinct("coding_model_prefixes").Find(&lists).Error; err != nil {
			return nil, err
		}
		for _, list := range lists {
			values, err := decodeCodingStringList(list.CodingModelPrefixes)
			if err != nil {
				return nil, fmt.Errorf("%s coding_model_prefixes: %w", table, err)
			}
			prefixes = append(prefixes, values...)
		}
		// 站点独立订阅（entitlement_version >= 1）的精确模型集合不并全局前缀，单独并入保护集。
		qSite := DB.Table(table).Where("coding_enabled = ?", true)
		if table == "subscription_plans" {
			qSite = qSite.Where("enabled = ? AND entitlement_version >= ?", true, 1)
		} else {
			qSite = qSite.Where("status = ? AND end_time > ? AND entitlement_version >= ?", "active", now, 1)
		}
		var siteLists []struct{ CodingModelPrefixes string }
		if err := qSite.Distinct("coding_model_prefixes").Find(&siteLists).Error; err == nil {
			for _, sl := range siteLists {
				if vals, err := decodeCodingStringList(sl.CodingModelPrefixes); err == nil {
					prefixes = append(prefixes, vals...)
				}
			}
		}
		// 与 EffectiveCodingModelPrefixes / EffectiveSubscriptionModelPrefixes 同口径：
		// 套餐与订阅的生效白名单都包含当前后台通用前缀；巡检保留读取错误。
		if len(lists) > 0 {
			hasOptions, err := lifecycleTableExists("options")
			if err != nil {
				return nil, err
			}
			if hasOptions {
				shared, err := loadCodingPlanCommonModelPrefixes(DB)
				if err != nil {
					return nil, err
				}
				prefixes = MergeCodingModelPrefixes(shared, prefixes)
			}
		}
	}
	return codingplan.NormalizePrefixes(prefixes), nil
}

func buildLifecycleSnapshot(metaMap map[string]*Model, now time.Time) (lifecycleSnapshot, bool) {
	opts, idleScanAt, fallback, ok := loadLifecycleSettings(now)
	if !ok {
		return lifecycleSnapshot{}, false
	}
	campaigns, err := loadLifecycleCampaigns()
	if err != nil {
		logLifecycleLoadError(now, "promotions", err)
		return lifecycleSnapshot{}, false
	}
	prefixes, err := loadCodingPlanProtectionPrefixes(now.Unix())
	if err != nil {
		common.SysError(common.LogText("lifecycle protection lookup failed, protecting all models: %v", err))
	}
	snap := deriveLifecycleSnapshot(metaMap, campaigns, opts, idleScanAt, prefixes, err != nil)
	snap.optionsFallback = fallback
	return snap, true
}

func lifecycleCandidates(name string) [3]string {
	names := [3]string{name}
	if route := ratio_setting.RoutingMatchModelName(name); route != name {
		names[1] = route
	}
	if base, _, ok := strings.Cut(name, "@"); ok && base != names[1] {
		names[2] = base
	}
	return names
}

func (s *lifecycleSnapshot) lookup(name string) (string, lifecycleModelInput, bool) {
	for _, candidate := range lifecycleCandidates(name) {
		if in, ok := s.inputs[candidate]; candidate != "" && ok {
			return candidate, in, true
		}
	}
	return name, lifecycleModelInput{}, false
}

func lifecycleTrackingReady(scan int64, now time.Time) bool {
	return scan > 0 && now.Unix()-scan <= int64(lifecycleIdleScanMaxAge/time.Second) && now.Sub(time.Unix(scan, 0)) >= -5*time.Minute
}

func (in lifecycleModelInput) protectedAt(at int64) bool {
	return in.pinned || in.protected || slices.ContainsFunc(in.protectWindows, func(w lifecycleWindow) bool {
		return w.startAt <= at && at < w.endAt
	})
}

func (s *lifecycleSnapshot) derive(in lifecycleModelInput, now time.Time) lifecycle.Status {
	return lifecycle.Derive(lifecycle.ModelInput{
		ReleaseDate: in.releaseDate, SunsetDate: in.sunsetDate, ListedAt: in.listedAt, LastUsedAt: in.lastUsedAt,
		Protected: in.protectedAt(now.Unix()), IdleTrackingReady: lifecycleTrackingReady(s.idleScanAt, now),
	}, s.options, now)
}

var lifecycleSeverity = map[string]int{
	lifecycle.StateRetired: 6, lifecycle.StateUrgent: 5, lifecycle.StateWarn: 4, lifecycle.StateAuto: 3,
	lifecycle.StatePending: 2, lifecycle.StateNew: 1, lifecycle.StateSale: 0,
}

func (s *lifecycleSnapshot) status(in lifecycleModelInput, now time.Time) lifecycle.Status {
	own := s.derive(in, now)
	if in.aliasOf == "" {
		return own
	}
	_, main, ok := s.lookup(in.aliasOf)
	if !ok {
		return own
	}
	parent := s.derive(main, now)
	if parent.State == lifecycle.StatePending || lifecycleSeverity[parent.State] > lifecycleSeverity[own.State] ||
		(parent.State == own.State && parent.DaysLeft != nil && (own.DaysLeft == nil || *parent.DaysLeft < *own.DaysLeft)) {
		return parent
	}
	return own
}

func CurrentModelLifecycle(name string, now time.Time) (lifecycle.Status, bool) {
	snap := currentPricing().lifecycle
	_, in, ok := snap.lookup(name)
	if !snap.ready || !ok {
		return lifecycle.Status{}, false
	}
	return snap.status(in, now), true
}

func IsModelRetired(name string, now time.Time) bool {
	snap := currentPricing().lifecycle
	if !snap.ready {
		return false
	}
	for _, candidate := range lifecycleCandidates(name) {
		if in, ok := snap.inputs[candidate]; candidate != "" && ok && snap.status(in, now).State == lifecycle.StateRetired {
			return true
		}
	}
	return false
}

type PromoView struct {
	snap lifecycleSnapshot
	now  time.Time
}

func NewPromoView(now time.Time) *PromoView {
	snap := currentPricing().lifecycle
	if !snap.ready {
		snap = lifecycleSnapshot{}
	}
	return &PromoView{snap: snap, now: now}
}

func (v *PromoView) Now() time.Time { return v.now }

func (v *PromoView) Resolve(name string, groups []string) *lifecycle.Promo {
	if !v.snap.ready {
		return nil
	}
	scopeName := name
	var in lifecycleModelInput
	for _, candidate := range lifecycleCandidates(name) {
		row, ok := v.snap.inputs[candidate]
		if candidate == "" || !ok {
			continue
		}
		scopeName = candidate
		if !row.promoEmpty() {
			in = row
			break
		}
	}
	return lifecycle.ResolvePromo(scopeName, in.releaseDate, in.newPromo, v.snap.campaigns, groups, v.now, v.snap.options)
}

func CurrentPromo(name string, groups []string, now time.Time) *lifecycle.Promo {
	return NewPromoView(now).Resolve(name, groups)
}

type ModelLifecycleView struct {
	State             string `json:"state"`
	Source            string `json:"source,omitempty"`
	DaysLeft          *int   `json:"days_left"`
	EffectiveSunsetAt int64  `json:"effective_sunset_at,omitempty"`
	RecommendRetire   bool   `json:"recommend_retire,omitempty"`
}

type ModelPriceView struct {
	BaseInput       float64 `json:"base_input"`
	BaseOutput      float64 `json:"base_output"`
	EffectiveInput  float64 `json:"effective_input"`
	EffectiveOutput float64 `json:"effective_output"`
}

type ModelPublicView struct {
	Lifecycle *ModelLifecycleView
	Promo     *lifecycle.Promo
	Price     *ModelPriceView
}

func IsModelHiddenFromPlaza(name string, now time.Time) bool {
	status, ok := CurrentModelLifecycle(name, now)
	return ok && (status.State == lifecycle.StatePending || status.State == lifecycle.StateRetired)
}

func PublicLifecycleViews(now time.Time, viewerGroups []string, names []string) map[string]ModelPublicView {
	snapshot := currentPricing()
	prices := make(map[string]*Pricing, len(snapshot.entries))
	for i := range snapshot.entries {
		p := &snapshot.entries[i]
		if p.QuotaType == 0 && !p.PriceMissing {
			prices[p.ModelName] = p
		}
	}
	// Keep the promotion and the base price on the same published snapshot.
	promos := PromoView{snap: snapshot.lifecycle, now: now}
	views := make(map[string]ModelPublicView, len(names))
	for _, name := range names {
		view := ModelPublicView{Promo: promos.Resolve(name, viewerGroups)}
		if snapshot.lifecycle.ready {
			_, in, _ := snapshot.lifecycle.lookup(name)
			status := snapshot.lifecycle.status(in, now)
			view.Lifecycle = (*ModelLifecycleView)(&status)
		}
		if p := prices[name]; p != nil {
			input := p.ModelRatio * 2
			output := input * p.CompletionRatio
			rate := lifecycle.PromoRate(view.Promo)
			if !(rate >= lifecycle.MinPromoFactor && rate <= 1) {
				rate = 1
			}
			view.Price = &ModelPriceView{BaseInput: input, BaseOutput: output, EffectiveInput: input * rate, EffectiveOutput: output * rate}
		}
		views[name] = view
	}
	return views
}
