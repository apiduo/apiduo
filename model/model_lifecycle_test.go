package model

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func installLifecycleSnapshot(t *testing.T, snap lifecycleSnapshot) {
	t.Helper()
	prev := pricingCache.Swap(&pricingSnapshot{entries: []Pricing{{ModelName: "x"}}, lifecycle: snap, builtAt: time.Now()})
	t.Cleanup(func() { pricingCache.Store(prev) })
}

func TestLifecycleSnapshot(t *testing.T) {
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	meta := map[string]*Model{
		"x":         {SunsetDate: "2026-04-30", AutoRetirePinned: true},
		"idle":      {LastUsedAt: now.Add(-30 * 24 * time.Hour).Unix()},
		"old":       {CreatedTime: now.Add(-40 * 24 * time.Hour).Unix()},
		"protected": {ReleaseDate: "2025-01-01", CreatedTime: now.Add(-40 * 24 * time.Hour).Unix()},
		"new":       {ReleaseDate: "2026-04-20", NewPromoKind: "discount", NewPromoFactor: 0.4, NewPromoDays: 12},
		"missing":   nil,
	}
	c := lifecycle.Campaign{ID: 7, Enabled: true, Models: []string{"protected", "x"}, Groups: []string{"vip"}, StartAt: now.Unix(), EndAt: now.Unix() + 60, Kind: lifecycle.KindDiscount, Factor: 0.6}
	installLifecycleSnapshot(t, deriveLifecycleSnapshot(meta, []lifecycle.Campaign{c}, lifecycle.Options{}, now.Unix(), nil, false))
	idle, ok := CurrentModelLifecycle("idle", now)
	require.True(t, ok)
	assert.Equal(t, lifecycle.StateAuto, idle.State)
	assert.True(t, IsModelRetired("old", now))
	assert.True(t, IsModelRetired("protected", now.Add(-time.Second)))
	assert.False(t, IsModelRetired("protected", now))
	assert.True(t, IsModelRetired("protected", now.Add(time.Minute)))
	assert.True(t, IsModelRetired("x", now))
	assert.False(t, IsModelRetired("missing", now))
	_, ok = CurrentModelLifecycle("missing", now)
	assert.False(t, ok)
	assert.Nil(t, CurrentPromo("missing", []string{"vip"}, now))
	assert.Nil(t, CurrentPromo("x", []string{"default"}, now))
	view := NewPromoView(now)
	assert.Equal(t, now, view.Now())
	p := view.Resolve("x", []string{"vip"})
	require.NotNil(t, p)
	assert.EqualValues(t, 7, p.CampaignID)
	assert.Equal(t, 0.6, p.Factor)
	assert.Nil(t, CurrentPromo("x", []string{"vip"}, now.Add(time.Minute)))
	fresh := CurrentPromo("new@thinking:on", nil, now)
	require.NotNil(t, fresh)
	assert.Equal(t, lifecycle.SourceNewModel, fresh.Source)
	assert.Equal(t, 0.4, fresh.Factor)
	assert.Equal(t, now.Add(24*time.Hour).Unix(), fresh.EndsAt)
	installLifecycleSnapshot(t, deriveLifecycleSnapshot(meta, nil, lifecycle.Options{}, 0, nil, false))
	assert.Nil(t, CurrentPromo("x", []string{"vip"}, now))
	assert.Equal(t, p, view.Resolve("x", []string{"vip"}))
}

func TestIsModelRetiredCandidatesAndAlias(t *testing.T) {
	end := time.Date(2026, 4, 30, 23, 59, 59, 0, time.UTC)
	meta := map[string]*Model{
		"qwen3-max":              {SunsetDate: "2026-04-30"},
		"qwen3-max@thinking:off": {},
		"alias":                  {AliasOf: "qwen3-max"},
		"alias-mod":              {AliasOf: "qwen3-max@thinking:on"},
		"future":                 {ReleaseDate: "2026-05-20"},
		"alias-pending":          {AliasOf: "future", SunsetDate: "2026-05-02"},
		"missing-parent":         {AliasOf: "unknown", SunsetDate: "2026-04-30"},
		"early":                  {AliasOf: "qwen3-max", SunsetDate: "2026-04-29"},
	}
	installLifecycleSnapshot(t, deriveLifecycleSnapshot(meta, nil, lifecycle.Options{}, 0, nil, false))
	for _, name := range []string{"qwen3-max", "qwen3-max@thinking:on", "qwen3-max@thinking:off", "alias", "alias@thinking:on", "alias-mod", "missing-parent"} {
		assert.False(t, IsModelRetired(name, end.Add(-time.Second)), name)
		assert.True(t, IsModelRetired(name, end.Add(time.Second)), name)
	}
	pending, ok := CurrentModelLifecycle("alias-pending", end)
	require.True(t, ok)
	assert.Equal(t, lifecycle.StatePending, pending.State)
	exact, ok := CurrentModelLifecycle("qwen3-max@thinking:off", end.Add(time.Second))
	require.True(t, ok)
	assert.Equal(t, lifecycle.StateSale, exact.State)
	early, ok := CurrentModelLifecycle("early", end.Add(-72*time.Hour))
	require.True(t, ok)
	require.NotNil(t, early.DaysLeft)
	assert.Equal(t, 2, *early.DaysLeft)
	assert.Equal(t, lifecycle.SourceManual, early.Source)
}

func TestPromoVirtualScope(t *testing.T) {
	now := time.Unix(100, 0)
	all := lifecycle.Campaign{Enabled: true, Kind: lifecycle.KindDiscount, ScopeAll: true, EndAt: 200, Factor: 0.7}
	scoped := all
	scoped.ScopeAll, scoped.Models, scoped.Factor = false, []string{"qwen3-max"}, 0.5
	for _, c := range []lifecycle.Campaign{all, scoped} {
		installLifecycleSnapshot(t, deriveLifecycleSnapshot(map[string]*Model{"qwen3-max": {}, "qwen3-max@thinking:on": {}}, []lifecycle.Campaign{c}, lifecycle.Options{}, 0, nil, false))
		p := CurrentPromo("qwen3-max@thinking:on", nil, now)
		require.NotNil(t, p)
		assert.Equal(t, c.Factor, p.Factor)
		if c.ScopeAll {
			assert.Equal(t, p, CurrentPromo("missing", nil, now))
		} else {
			assert.Nil(t, CurrentPromo("missing", nil, now))
		}
		assert.Nil(t, CurrentPromo("qwen3-max", nil, now.Add(100*time.Second)))
	}
}

func TestPromoVirtualEmptyRow(t *testing.T) {
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	meta := map[string]*Model{
		"base":              {ReleaseDate: "2026-05-01", NewPromoKind: "discount", NewPromoFactor: 0.6},
		"base@thinking:on":  {},
		"base@thinking:off": {NewPromoKind: "none"},
	}
	scoped := lifecycle.Campaign{Enabled: true, Kind: lifecycle.KindDiscount, Models: []string{"base"}, Groups: []string{"vip"}, Factor: 0.4, EndAt: now.Unix() + 60}
	installLifecycleSnapshot(t, deriveLifecycleSnapshot(meta, []lifecycle.Campaign{scoped}, lifecycle.Options{}, 0, nil, false))
	campaign := CurrentPromo("base@thinking:on", []string{"vip"}, now)
	require.NotNil(t, campaign)
	assert.Equal(t, lifecycle.SourceCampaign, campaign.Source)
	assert.Equal(t, 0.4, campaign.Factor)
	fresh := CurrentPromo("base@thinking:on", nil, now)
	require.NotNil(t, fresh)
	assert.Equal(t, lifecycle.SourceNewModel, fresh.Source)
	assert.Equal(t, 0.6, fresh.Factor)
	assert.Nil(t, CurrentPromo("base@thinking:off", []string{"vip"}, now))
}

func TestLifecycleScanFreshness(t *testing.T) {
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		scan int64
		want bool
	}{
		{0, false}, {now.Add(-48*time.Hour - time.Second).Unix(), false}, {now.Add(-48 * time.Hour).Unix(), true},
		{now.Add(5 * time.Minute).Unix(), true}, {now.Add(5*time.Minute + time.Second).Unix(), false},
	} {
		installLifecycleSnapshot(t, deriveLifecycleSnapshot(map[string]*Model{"old": {LastUsedAt: 1}}, nil, lifecycle.Options{}, tc.scan, nil, false))
		assert.Equal(t, tc.want, IsModelRetired("old", now))
	}
}

func TestPromotionPricingRefresh(t *testing.T) {
	setupModelMetaGuardDB(t)
	t.Cleanup(func() { pricingCache.Store(nil) })
	campaigns, err := loadLifecycleCampaigns()
	require.NoError(t, err)
	require.Nil(t, campaigns)
	require.NoError(t, DB.AutoMigrate(&Promotion{}))
	require.NoError(t, DB.Create(&Channel{Id: 1, Type: 1, Name: "primary", Models: "x", Status: 1}).Error)
	require.NoError(t, DB.Create(&Ability{Group: "vip", Model: "x", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, DB.Create(&Model{ModelName: "x", LastUsedAt: 1}).Error)
	c := Promotion{ScopeModels: " x , y ", Groups: " vip, pro ", Kind: "discount", Factor: 0.65, Enabled: true, EndAt: 20000000000, PerUserDayQuota: 10, TotalBudget: 90}
	require.NoError(t, DB.Create(&c).Error)
	require.NoError(t, SetOptionRaw(ModelLifecycleIdleScanAtOptionKey, strconv.FormatInt(time.Now().Unix(), 10)))
	RefreshPricing()
	now := time.Now()
	status, ok := CurrentModelLifecycle("x", now)
	require.True(t, ok)
	assert.Equal(t, lifecycle.StateSale, status.State)
	p := CurrentPromo("x", []string{"pro"}, now)
	require.NotNil(t, p)
	assert.Equal(t, 0.65, p.Factor)
	assert.Equal(t, []string{"vip", "pro"}, p.Groups)
	assert.EqualValues(t, 10, p.PerUserDayQuota)
	require.NoError(t, DB.Model(&c).Update("enabled", false).Error)
	require.NoError(t, SetOptionRaw(ModelLifecycleSettingOptionKey, `{"auto_retire_mode":"recommend","unused_days":5}`))
	RefreshPricing()
	status, ok = CurrentModelLifecycle("x", now)
	require.True(t, ok)
	assert.True(t, status.RecommendRetire)
	assert.Nil(t, CurrentPromo("x", []string{"pro"}, now))
	require.NoError(t, DB.Create(&Model{ModelName: "manual", SunsetDate: "2000-01-01"}).Error)
	badConfigs := []string{`{"auto_retire_mode":"recommend","new_days":"bad"}`, `{"auto_retire_mode":"recomend"}`}
	for _, raw := range badConfigs {
		require.NoError(t, SetOptionRaw(ModelLifecycleSettingOptionKey, raw))
		InvalidatePricingCache()
		status, ok = CurrentModelLifecycle("x", now)
		require.True(t, ok)
		assert.True(t, status.RecommendRetire)
		assert.False(t, IsModelRetired("x", now))
	}
	for _, raw := range badConfigs {
		pricingCache.Store(nil)
		require.NoError(t, SetOptionRaw(ModelLifecycleSettingOptionKey, raw))
		for range 2 {
			RefreshPricing()
			status, ok = CurrentModelLifecycle("x", now)
			require.True(t, ok)
			assert.Equal(t, lifecycle.StateSale, status.State)
			assert.False(t, status.RecommendRetire)
			assert.True(t, IsModelRetired("manual", now))
		}
	}
	for _, raw := range []string{`{"auto_retire_mode":""}`, "{}"} {
		require.NoError(t, SetOptionRaw(ModelLifecycleSettingOptionKey, raw))
		RefreshPricing()
		assert.True(t, IsModelRetired("x", now))
	}
	require.NoError(t, SetOptionRaw(ModelLifecycleIdleScanAtOptionKey, "9223372036854775808"))
	RefreshPricing()
	assert.False(t, IsModelRetired("x", now))
}

func TestLifecycleRefreshFailure(t *testing.T) {
	setupModelMetaGuardDB(t)
	require.NoError(t, DB.AutoMigrate(&Promotion{}))
	require.NoError(t, DB.Create(&Ability{Group: "vip", Model: "x", ChannelId: 1, Enabled: true}).Error)
	prev, until := pricingCache.Swap(nil), pricingRebuildBackoffUntil.Swap(0)
	t.Cleanup(func() { pricingCache.Store(prev); pricingRebuildBackoffUntil.Store(until) })
	require.NoError(t, DB.Create(&Model{ModelName: "x", SunsetDate: "2000-01-01"}).Error)
	now := time.Now()
	campaign := Promotion{Enabled: true, Kind: lifecycle.KindDiscount, EndAt: now.Unix() + 60, Factor: 0.5}
	require.NoError(t, DB.Create(&campaign).Error)
	RefreshPricing()
	old := GetPricing()
	require.Len(t, old, 1)
	require.True(t, IsModelRetired("x", now))
	require.NotNil(t, CurrentPromo("x", nil, now))
	require.NoError(t, DB.Model(&Model{}).Where("model_name = ?", "x").Update("sunset_date", "").Error)
	require.NoError(t, DB.Model(&campaign).Update("enabled", false).Error)
	require.NoError(t, DB.Create(&Ability{Group: "default", Model: "y", ChannelId: 1, Enabled: true}).Error)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	db := DB
	DB = db.WithContext(ctx)
	_, loadErr := loadLifecycleCampaigns()
	_, loaded := buildLifecycleSnapshot(nil, now)
	DB = db
	require.Error(t, loadErr)
	assert.False(t, loaded)
	failTable := "promotions"
	failures := 0
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("fail_lifecycle_query", func(tx *gorm.DB) {
		if tx.Statement.Table == failTable {
			failures++
			tx.AddError(errors.New("lifecycle query failed"))
		}
	}))
	InvalidatePricingCache()
	assert.Equal(t, old, GetPricing())
	require.Equal(t, 1, failures)
	assert.Empty(t, GetModelEnableGroups("y"))
	assert.True(t, IsModelRetired("x", now))
	p := CurrentPromo("x", nil, now)
	require.NotNil(t, p)
	assert.Equal(t, 0.5, p.Factor)
	assert.Equal(t, old, GetPricing())
	assert.Equal(t, 1, failures)
	failTable = ""
	pricingRebuildBackoffUntil.Store(time.Now().Add(-time.Second).UnixNano())
	require.Len(t, GetPricing(), 2)
	assert.Equal(t, []string{"default"}, GetModelEnableGroups("y"))
	assert.False(t, IsModelRetired("x", now))
	assert.Nil(t, CurrentPromo("x", nil, now))
	require.NoError(t, DB.Model(&campaign).Update("enabled", true).Error)
	failTable = "options"
	InvalidatePricingCache()
	assert.Nil(t, CurrentPromo("x", nil, now))
	assert.Equal(t, 2, failures)
	pricingCache.Store(nil)
	RefreshPricing()
	assert.Nil(t, pricingCache.Load())
	failTable = ""
	RefreshPricing()
	assert.NotNil(t, CurrentPromo("x", nil, now))
	assert.Zero(t, pricingRebuildBackoffUntil.Load())
}

func TestValidatePromotion(t *testing.T) {
	base := Promotion{Name: " 活动 ", Kind: "discount", Factor: 0.8, StartAt: 1, EndAt: 2}
	for _, tc := range []struct {
		field string
		edit  func(*Promotion)
	}{
		{"free promotion requires the budget ledger and is disabled", func(p *Promotion) { p.Kind = "free" }},
		{"kind", func(p *Promotion) { p.Kind = "other" }},
		{"name", func(p *Promotion) { p.Name = "  " }},
		{"name", func(p *Promotion) { p.Name = strings.Repeat("折", 129) }},
		{"factor", func(p *Promotion) { p.Factor = 0.009 }},
		{"factor", func(p *Promotion) { p.Factor = 1.01 }},
		{"factor", func(p *Promotion) { p.Factor = math.NaN() }},
		{"start_at", func(p *Promotion) { p.StartAt = 0 }},
		{"end_at", func(p *Promotion) { p.EndAt = p.StartAt }},
		{"theme", func(p *Promotion) { p.Theme = strings.Repeat("折", 33) }},
		{"copy", func(p *Promotion) { p.Copy = strings.Repeat("折", 256) }},
		{"total_budget", func(p *Promotion) { p.TotalBudget = -1 }},
		{"per_user_day_quota", func(p *Promotion) { p.PerUserDayQuota = -1 }},
	} {
		p := base
		tc.edit(&p)
		require.ErrorContains(t, ValidatePromotion(&p), tc.field)
	}
	for _, tc := range []struct {
		n      int
		factor float64
	}{{1, 0.01}, {128, 1}} {
		p := base
		p.Name, p.Factor = " "+strings.Repeat("折", tc.n)+" ", tc.factor
		p.ScopeModels, p.Groups = "x, y ,x, , y", " vip, ,pro,vip "
		p.Theme, p.Copy, p.Priority = " new ", " offer ", -10
		require.NoError(t, ValidatePromotion(&p))
		assert.Equal(t, strings.Repeat("折", tc.n), p.Name)
		assert.Equal(t, "x,y", p.ScopeModels)
		assert.Equal(t, "vip,pro", p.Groups)
		assert.Equal(t, "new", p.Theme)
		assert.Equal(t, "offer", p.Copy)
	}
}

func TestPublicLifecycleViews(t *testing.T) {
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	meta := map[string]*Model{
		"future": {ReleaseDate: "2026-05-02"}, "past": {SunsetDate: "2026-04-30"},
		"alias": {AliasOf: "past"},
	}
	campaign := lifecycle.Campaign{Kind: "discount", Factor: 0.8, Enabled: true, Models: []string{"x"}, Groups: []string{"vip"}, EndAt: now.Unix() + 60}
	entries := []Pricing{{ModelName: "x", ModelRatio: 2.5, CompletionRatio: 2}, {ModelName: "fixed", QuotaType: 1}, {ModelName: "missing", PriceMissing: true}}
	prev := pricingCache.Swap(&pricingSnapshot{entries: entries, builtAt: time.Now()})
	t.Cleanup(func() { pricingCache.Store(prev) })
	names := []string{"x", "fixed", "missing", "future", "past"}
	assert.False(t, IsModelHiddenFromPlaza("past", now))
	assert.Nil(t, PublicLifecycleViews(now, nil, names)["x"].Lifecycle)
	snap := deriveLifecycleSnapshot(meta, []lifecycle.Campaign{campaign}, lifecycle.Options{}, 0, nil, false)
	pricingCache.Store(&pricingSnapshot{entries: entries, lifecycle: snap, builtAt: time.Now()})
	for _, name := range []string{"future", "past", "alias@thinking:on"} {
		assert.True(t, IsModelHiddenFromPlaza(name, now), name)
	}
	assert.False(t, IsModelHiddenFromPlaza("future", now.Add(24*time.Hour)))
	vip := PublicLifecycleViews(now, []string{"vip"}, names)
	require.NotNil(t, vip["x"].Lifecycle)
	assert.Equal(t, lifecycle.StateSale, vip["x"].Lifecycle.State)
	require.NotNil(t, vip["x"].Promo)
	assert.Equal(t, 0.8, vip["x"].Promo.Factor)
	assert.Equal(t, &ModelPriceView{BaseInput: 5, BaseOutput: 10, EffectiveInput: 4, EffectiveOutput: 8}, vip["x"].Price)
	assert.Nil(t, vip["fixed"].Price)
	assert.Nil(t, vip["missing"].Price)
	regular := PublicLifecycleViews(now, []string{"default"}, names)
	assert.Nil(t, regular["x"].Promo)
	assert.Equal(t, &ModelPriceView{BaseInput: 5, BaseOutput: 10, EffectiveInput: 5, EffectiveOutput: 10}, regular["x"].Price)
	assert.Nil(t, entries[0].Price)
	assert.Nil(t, entries[0].Promo)
}

func TestSaveLifecycleSettings(t *testing.T) {
	setupModelMetaGuardDB(t)
	prev, until := pricingCache.Swap(nil), pricingRebuildBackoffUntil.Swap(0)
	oldMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		common.OptionMap = oldMap
		pricingCache.Store(prev)
		pricingRebuildBackoffUntil.Store(until)
	})
	opts, defaults, scan, ready := GetLifecycleSettings()
	assert.Equal(t, lifecycle.DefaultOptions(), defaults)
	assert.Equal(t, defaults, opts)
	assert.Zero(t, scan)
	assert.False(t, ready)
	for _, edit := range []func(*lifecycle.Options){
		func(o *lifecycle.Options) { o.AutoRetireMode = "unknown" },
		func(o *lifecycle.Options) { o.NewDays = 0 },
		func(o *lifecycle.Options) { o.WarnDays = 3651 },
		func(o *lifecycle.Options) { o.UrgentDays = -1 },
		func(o *lifecycle.Options) { o.UnusedDays = 0 },
		func(o *lifecycle.Options) { o.GraceDays = 3651 },
		func(o *lifecycle.Options) { o.UrgentDays = o.WarnDays + 1 },
	} {
		invalid := defaults
		edit(&invalid)
		_, err := SaveLifecycleSettings(invalid)
		require.Error(t, err)
	}
	assert.NotContains(t, common.OptionMap, ModelLifecycleSettingOptionKey)
	opts.AutoRetireMode = ""
	saved, err := SaveLifecycleSettings(opts)
	require.NoError(t, err)
	assert.Equal(t, defaults, saved)
	opts.AutoRetireMode, opts.NewDays, opts.UnusedDays = lifecycle.ModeRecommend, 1, 3650
	saved, err = SaveLifecycleSettings(opts)
	require.NoError(t, err)
	assert.Equal(t, opts, saved)
	raw, found, err := GetOptionRaw(ModelLifecycleSettingOptionKey)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, raw, common.OptionMap[ModelLifecycleSettingOptionKey])
	now := time.Now()
	require.NoError(t, SetOptionRaw(ModelLifecycleIdleScanAtOptionKey, strconv.FormatInt(now.Unix(), 10)))
	snap, ok := buildLifecycleSnapshot(nil, now)
	require.True(t, ok)
	assert.Equal(t, opts, snap.options)
	current, _, scan, ready := GetLifecycleSettings()
	assert.Equal(t, opts, current)
	assert.Equal(t, now.Unix(), scan)
	assert.True(t, ready)

	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("fail_lifecycle_settings", func(tx *gorm.DB) {
		if tx.Statement.Table == "options" {
			tx.AddError(errors.New("injected settings failure"))
		}
	}))
	_, err = SaveLifecycleSettings(defaults)
	require.Error(t, err)
	assert.Equal(t, raw, common.OptionMap[ModelLifecycleSettingOptionKey])
	current, _, _, _ = GetLifecycleSettings()
	assert.Equal(t, opts, current)
}

func TestModelLifecyclePatch(t *testing.T) {
	setupModelMetaGuardDB(t)
	m := Model{ModelName: "x", LastUsedAt: 999, Status: 1}
	require.NoError(t, m.Insert())
	require.NoError(t, DB.First(&m, m.Id).Error)
	assert.Zero(t, m.LastUsedAt)
	require.NoError(t, DB.Model(&m).Update("last_used_at", 123).Error)
	for _, tc := range []struct {
		key   string
		value any
		want  string
	}{
		{"last_used_at", 1, "not patchable"},
		{"auto_retire_pinned", "true", "expected a boolean"},
		{"new_promo_factor", "0.8", "expected a number"},
		{"new_promo_kind", "free", `new_promo_kind contains unknown value "free"`},
		{"new_promo_kind", "sale", `new_promo_kind contains unknown value "sale"`},
		{"new_promo_factor", 0.005, "new_promo_factor must be 0 or between 0.01 and 1"},
		{"new_promo_factor", -0.1, "new_promo_factor must be 0 or between 0.01 and 1"},
		{"new_promo_factor", math.NaN(), "new_promo_factor must be 0 or between 0.01 and 1"},
		{"new_promo_factor", 1.1, "new_promo_factor must be 0 or between 0.01 and 1"},
		{"new_promo_days", -1, "new_promo_days must be between 0 and 366"},
		{"new_promo_days", 367, "new_promo_days must be between 0 and 366"},
	} {
		require.ErrorContains(t, m.Patch(map[string]any{tc.key: tc.value}), tc.want)
	}
	require.NoError(t, m.Patch(map[string]any{"auto_retire_pinned": true, "new_promo_kind": "discount", "new_promo_factor": 0.01, "new_promo_days": float64(366)}))
	legacy := Model{Id: m.Id, ModelName: "x", Status: 1, LastUsedAt: 999, ReleaseDate: "2026-05-01"}
	require.NoError(t, legacy.Update())
	assert.EqualValues(t, 123, legacy.LastUsedAt)
	var saved Model
	require.NoError(t, DB.First(&saved, m.Id).Error)
	assert.EqualValues(t, 123, saved.LastUsedAt)
	assert.True(t, saved.AutoRetirePinned)
	assert.Equal(t, "discount", saved.NewPromoKind)
	assert.Equal(t, 0.01, saved.NewPromoFactor)
	assert.Equal(t, 366, saved.NewPromoDays)
	require.NoError(t, m.Patch(map[string]any{"auto_retire_pinned": false, "new_promo_kind": "", "new_promo_factor": 0, "new_promo_days": 0}))
	var cleared Model
	require.NoError(t, DB.First(&cleared, m.Id).Error)
	assert.False(t, cleared.AutoRetirePinned)
	assert.Empty(t, cleared.NewPromoKind)
	assert.Zero(t, cleared.NewPromoFactor)
	assert.Zero(t, cleared.NewPromoDays)
	assert.EqualValues(t, 123, cleared.LastUsedAt)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	installLifecycleSnapshot(t, deriveLifecycleSnapshot(map[string]*Model{"x": &cleared}, nil, lifecycle.Options{}, now.Unix(), nil, false))
	status, ok := CurrentModelLifecycle("x", now)
	require.True(t, ok)
	assert.Equal(t, lifecycle.StateNew, status.State)
}

func TestLifecycleCodingProtection(t *testing.T) {
	setupModelMetaGuardDB(t)
	now := time.Now()
	require.NoError(t, SetOptionRaw(ModelLifecycleIdleScanAtOptionKey, strconv.FormatInt(now.Unix(), 10)))
	_, err := SetCodingPlanCommonModelPrefixes([]string{"shared-*"})
	require.NoError(t, err)
	meta := map[string]*Model{
		"plan-a": {LastUsedAt: 1}, "shared-x": {LastUsedAt: 1}, "snapshot": {LastUsedAt: 1},
		"other": {LastUsedAt: 1}, "manual": {SunsetDate: "2000-01-01"},
	}
	snap, ok := buildLifecycleSnapshot(meta, now)
	require.True(t, ok)
	assert.Equal(t, lifecycle.StateRetired, snap.status(snap.inputs["shared-x"], now).State)
	require.NoError(t, DB.AutoMigrate(&SubscriptionPlan{}, &UserSubscription{}))
	plan := SubscriptionPlan{Enabled: true, CodingEnabled: true, CodingModelPrefixes: `["plan-*"]`}
	require.NoError(t, DB.Create(&plan).Error)
	require.NoError(t, DB.Create(&SubscriptionPlan{Enabled: true, CodingModelPrefixes: "invalid"}).Error)
	require.NoError(t, DB.Create(&[]UserSubscription{
		{CodingEnabled: true, Status: "active", EndTime: now.Unix() + 1, CodingModelPrefixes: `["snapshot"]`},
		{CodingEnabled: true, Status: "active", EndTime: now.Unix(), CodingModelPrefixes: "invalid"},
		{CodingEnabled: true, Status: "expired", EndTime: now.Unix() + 1, CodingModelPrefixes: "invalid"},
		{Status: "active", EndTime: now.Unix() + 1, CodingModelPrefixes: "invalid"},
	}).Error)
	snap, ok = buildLifecycleSnapshot(meta, now)
	require.True(t, ok)
	for _, name := range []string{"plan-a", "shared-x", "snapshot"} {
		assert.Equal(t, lifecycle.StateSale, snap.status(snap.inputs[name], now).State, name)
	}
	assert.Equal(t, lifecycle.StateRetired, snap.status(snap.inputs["other"], now).State)
	require.NoError(t, DB.Model(&plan).Update("enabled", false).Error)
	prefixes, err := loadCodingPlanProtectionPrefixes(now.Unix())
	require.NoError(t, err)
	// Effective coding prefixes include the shared common prefixes (shared-*) alongside subscription-specific ones (snapshot).
	assert.Contains(t, prefixes, "snapshot")
	assert.Contains(t, prefixes, "shared-*")
	assert.Len(t, prefixes, 2)
	require.NoError(t, DB.Model(&plan).Updates(map[string]any{"enabled": true, "coding_model_prefixes": "invalid"}).Error)
	_, err = loadCodingPlanProtectionPrefixes(now.Unix())
	require.Error(t, err)
	snap, ok = buildLifecycleSnapshot(meta, now)
	require.True(t, ok)
	assert.True(t, snap.ready)
	assert.False(t, snap.optionsFallback)
	assert.Equal(t, lifecycle.StateSale, snap.status(snap.inputs["other"], now).State)
	assert.Equal(t, lifecycle.StateRetired, snap.status(snap.inputs["manual"], now).State)
}

func setupLifecycleScanDB(t *testing.T) {
	t.Helper()
	logs := newLogStatsTestDB(t)
	setupModelMetaGuardDB(t)
	require.NoError(t, DB.AutoMigrate(&SystemTaskLock{}))
	oldMap, oldCache, oldBackoff := common.OptionMap, pricingCache.Swap(nil), pricingRebuildBackoffUntil.Swap(0)
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		common.OptionMap = oldMap
		pricingCache.Store(oldCache)
		pricingRebuildBackoffUntil.Store(oldBackoff)
		conn, err := logs.DB()
		require.NoError(t, err)
		require.NoError(t, conn.Close())
	})
}

func TestLifecycleIdleScan(t *testing.T) {
	setupLifecycleScanDB(t)
	now := time.Now().Unix()
	require.NoError(t, DB.Create(&[]Model{
		{ModelName: "main", LastUsedAt: 1, UpdatedTime: 42},
		{ModelName: "alias", AliasOf: "main"},
		{ModelName: "main@exact"},
		{ModelName: "restored", LastUsedAt: now},
		{ModelName: "old", LastUsedAt: 1},
		{ModelName: "gpt-4-gizmo-*"},
	}).Error)
	require.NoError(t, DB.Create(&Ability{Group: "default", Model: "main", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, LOG_DB.Create(&[]Log{
		{Type: LogTypeConsume, ModelName: "main", CreatedAt: now - 100},
		{Type: LogTypeConsume, ModelName: "alias@custom", CreatedAt: now - 20},
		{Type: LogTypeConsume, ModelName: "alias@custom", CreatedAt: now - 30},
		{Type: LogTypeConsume, ModelName: "main@exact", CreatedAt: now - 10},
		{Type: LogTypeConsume, ModelName: "restored", CreatedAt: now - 15},
		{Type: LogTypeConsume, ModelName: "gpt-4-gizmo-123", CreatedAt: now - 25},
		{Type: LogTypeConsume, ModelName: "unknown", CreatedAt: now},
		{Type: LogTypeError, ModelName: "main", CreatedAt: now},
		{Type: LogTypeConsume, ModelName: "old", CreatedAt: now - 30*86400 - 1},
		{Type: LogTypeConsume, CreatedAt: now},
	}).Error)
	RefreshPricing()
	assert.False(t, IsModelRetired("old", time.Now()))
	result, err := RunModelLifecycleIdleScan(t.Context())
	require.NoError(t, err)
	assert.Empty(t, result.Skipped)
	assert.EqualValues(t, 7, result.TotalCalls)
	assert.Equal(t, 4, result.ActiveModels)
	assert.Equal(t, 3, result.UpdatedModels)
	status, found, at, ready := GetModelLifecycleScanStatus()
	assert.True(t, found)
	assert.True(t, ready)
	assert.Equal(t, result.At, at)
	assert.Equal(t, result, status)
	assert.True(t, IsModelRetired("old", time.Now()))
	main, ok := CurrentModelLifecycle("main", time.Now())
	require.True(t, ok)
	assert.Equal(t, lifecycle.StateSale, main.State)
	assert.Equal(t, now-20+37*86400, main.EffectiveSunsetAt)
	for name, want := range map[string]int64{"main": now - 20, "alias": 0, "main@exact": now - 10, "restored": now, "old": 1, "gpt-4-gizmo-*": now - 25} {
		var row Model
		require.NoError(t, DB.Where("model_name = ?", name).First(&row).Error)
		assert.Equal(t, want, row.LastUsedAt, name)
		if name == "main" {
			assert.EqualValues(t, 42, row.UpdatedTime)
		}
	}
	result, err = RunModelLifecycleIdleScan(t.Context())
	require.NoError(t, err)
	assert.Empty(t, result.Skipped)
	assert.Zero(t, result.UpdatedModels)
}

func TestLifecycleScanGuards(t *testing.T) {
	setupLifecycleScanDB(t)
	require.NoError(t, SetOptionRaw(ModelLifecycleIdleScanAtOptionKey, "100"))
	lock := SystemTaskLock{Type: lifecycleScanTaskType, TaskID: "other", LockedBy: "node", LockedUntil: time.Now().Unix() + 60}
	require.NoError(t, DB.Create(&lock).Error)
	result, err := RunModelLifecycleIdleScan(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "locked", result.Skipped)
	_, found, at, ready := GetModelLifecycleScanStatus()
	assert.False(t, found)
	assert.EqualValues(t, 100, at)
	assert.False(t, ready)
	require.NoError(t, DB.Model(&lock).Update("locked_until", 1).Error)
	result, err = RunModelLifecycleIdleScan(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "no_traffic", result.Skipped)
	status, found, at, ready := GetModelLifecycleScanStatus()
	assert.True(t, found)
	assert.Equal(t, result, status)
	assert.EqualValues(t, 100, at)
	assert.False(t, ready)
	LOG_DB = DB // 主库没有 logs 表。
	_, err = RunModelLifecycleIdleScan(t.Context())
	require.Error(t, err)
	status, found, at, ready = GetModelLifecycleScanStatus()
	assert.True(t, found)
	assert.Equal(t, result, status)
	assert.EqualValues(t, 100, at)
	assert.False(t, ready)
	var count int64
	require.NoError(t, DB.Model(&SystemTaskLock{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestLifecycleAdminActions(t *testing.T) {
	setupModelMetaGuardDB(t)
	now := time.Date(2026, 6, 1, 0, 30, 0, 0, time.FixedZone("UTC+8", 8*3600))
	require.NoError(t, DB.Create(&[]Model{
		{ModelName: "a", ReleaseDate: "2026-01-01", LastUsedAt: 1, NewPromoKind: "discount", NewPromoDays: 3, NewPromoFactor: 0.6},
		{ModelName: "alias", AliasOf: "a"},
		{ModelName: "b", AutoRetirePinned: true, LastUsedAt: 1},
		{ModelName: "c", ReleaseDate: "2026-06-02"},
		{ModelName: "d", LastUsedAt: 1},
		{ModelName: "prefix-", NameRule: NameRulePrefix},
	}).Error)
	require.NoError(t, DB.Create(&Ability{Group: "default", Model: "prefix-1", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, SetOptionRaw(ModelLifecycleIdleScanAtOptionKey, strconv.FormatInt(now.Unix(), 10)))
	require.NoError(t, SetOptionRaw(ModelLifecycleSettingOptionKey, `{"auto_retire_mode":"recommend"}`))
	installLifecycleSnapshot(t, lifecycleSnapshot{})
	row, err := AdminLifecycleAction("retire", "a", "", nil, now)
	require.NoError(t, err)
	assert.Equal(t, "2026-06-01", row.SunsetDate)
	row, err = AdminLifecycleAction("retire", "a", "2026-05-01", nil, now)
	require.NoError(t, err)
	assert.Equal(t, "2026-05-01", row.SunsetDate)
	for _, date := range []string{"2026-02-30", "2026-01-01", "2025-12-31"} {
		_, err = AdminLifecycleAction("retire", "a", date, nil, now)
		require.ErrorContains(t, err, "sunset_date")
	}
	rows, summary, err := AdminListModelLifecycle(now)
	require.NoError(t, err)
	require.Len(t, rows, 5)
	assert.Equal(t, ModelLifecycleSummary{Pending: 1, Retired: 2, Sale: 2, Protected: 1, Hidden: 3, RecommendRetire: 1}, *summary)
	assert.Equal(t, "a", rows[0].ModelName)
	assert.Equal(t, "2026-05-01", rows[0].SunsetDate)
	assert.Equal(t, "alias", rows[1].ModelName)
	assert.True(t, rows[1].Hidden)
	assert.Equal(t, "retired", rows[1].Lifecycle.State)
	assert.True(t, rows[2].Protected)
	assert.True(t, rows[3].Hidden)
	assert.True(t, rows[4].RecommendRetire)
	_, err = AdminLifecycleAction("restore", "a", "", new(true), now)
	require.NoError(t, err)
	var saved Model
	require.NoError(t, DB.Where("model_name = ?", "a").First(&saved).Error)
	assert.Empty(t, saved.SunsetDate)
	assert.Equal(t, now.Unix(), saved.LastUsedAt)
	assert.True(t, saved.AutoRetirePinned)
	assert.Equal(t, 0.6, saved.NewPromoFactor)
	for _, tc := range []struct {
		action string
		pin    *bool
		want   bool
	}{
		{"unpin", new(true), false}, {"pin", nil, true}, {"pin", new(false), false},
	} {
		row, err = AdminLifecycleAction(tc.action, "a", "", tc.pin, now)
		require.NoError(t, err)
		assert.Equal(t, tc.want, row.AutoRetirePinned)
		assert.Equal(t, now.Unix(), row.LastUsedAt)
	}
	for _, name := range []string{"missing", "prefix-"} {
		_, err = AdminLifecycleAction("retire", name, "", nil, now)
		require.EqualError(t, err, "model not found")
	}
	_, err = AdminLifecycleAction("delete", "a", "", nil, now)
	require.ErrorContains(t, err, "invalid")
}
