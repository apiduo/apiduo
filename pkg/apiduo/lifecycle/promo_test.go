package lifecycle

import (
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPromoLabelAndGlobalGroups(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := Campaign{Name: "Holiday", Enabled: true, Kind: KindDiscount, Factor: 0.6, ScopeAll: true, EndAt: now.Unix() + 60, Groups: []string{}}
	for _, tc := range []struct{ copy, label string }{{"  VIP deal  ", "VIP deal"}, {"  ", "Holiday"}} {
		c.Copy = tc.copy
		p := ResolvePromo("x", "", NewPromo{}, []Campaign{c}, nil, now, Options{})
		require.NotNil(t, p)
		assert.Equal(t, tc.label, p.Label)
		raw, err := common.Marshal(p)
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"groups":null`)
	}
}

func TestCampaignEligibility(t *testing.T) {
	c := Campaign{ID: 9, Kind: KindDiscount, Factor: 0.7, Enabled: true, StartAt: 100, EndAt: 200, Models: []string{"x"}, Groups: []string{"vip", "pro"}, PerUserDayQuota: 30}
	for _, tc := range []struct {
		name   string
		groups []string
		at     int64
		want   bool
	}{
		{"x", []string{"vip"}, 99, false},
		{"x", []string{"default", "pro"}, 100, true},
		{"x", []string{"vip"}, 199, true},
		{"x", []string{"vip"}, 200, false},
		{"xy", []string{"vip"}, 120, false},
		{"x", nil, 120, false},
		{"x", []string{"default"}, 120, false},
	} {
		got := ResolvePromo(tc.name, "", NewPromo{}, []Campaign{c}, tc.groups, time.Unix(tc.at, 0), Options{})
		if (got != nil) != tc.want || got != nil && (got.CampaignID != 9 || got.EndsAt != 200 || got.PerUserDayQuota != 30 || got.Source != SourceCampaign) {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	c.ScopeAll = true
	c.Groups = nil
	for _, tc := range []struct {
		enabled bool
		factor  float64
		want    bool
	}{
		{false, 0.5, false}, {true, 1, true}, {true, 0.01, true}, {true, 0.001, false}, {true, 0, false}, {true, -1, false}, {true, 1.1, false}, {true, math.NaN(), false},
	} {
		c.Enabled, c.Factor = tc.enabled, tc.factor
		got := ResolvePromo("other", "", NewPromo{}, []Campaign{c}, nil, time.Unix(100, 0), Options{})
		if (got != nil) != tc.want {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
}

func TestNewPromo(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	for _, tc := range []struct {
		np   NewPromo
		age  time.Duration
		rate float64
	}{
		{NewPromo{}, -time.Second, 1},
		{NewPromo{}, 0, 0.8},
		{NewPromo{}, 7*day - time.Second, 0.8},
		{NewPromo{}, 7 * day, 1},
		{NewPromo{Kind: KindNone}, 0, 1},
		{NewPromo{Kind: "other"}, 0, 1},
		{NewPromo{Kind: KindFree, Factor: 0.5}, 0, 1},
		{NewPromo{Factor: 1.2}, 0, 0.8},
		{NewPromo{Factor: 0.001}, 0, 0.8},
		{NewPromo{Factor: 0.01}, 0, 0.01},
		{NewPromo{Factor: -1, Days: -1}, 0, 0.8},
		{NewPromo{Factor: 0.6, Days: 9}, 8 * day, 0.6},
	} {
		p := ResolvePromo("x", "2026-01-01", tc.np, nil, nil, start.Add(tc.age), Options{NewDays: 1})
		if PromoRate(p) != tc.rate || tc.rate == 1 && p != nil {
			t.Errorf("%+v: got %+v", tc, p)
		}
		if p != nil {
			assert.Equal(t, "上新特惠", p.Label)
			assert.Nil(t, p.Groups)
			days := tc.np.Days
			if days <= 0 {
				days = 7
			}
			if p.Source != SourceNewModel || p.Factor != tc.rate || p.EndsAt != start.Add(time.Duration(days)*day).Unix() || len(p.Groups) != 0 {
				t.Errorf("%+v: got %+v", tc, p)
			}
		}
	}
}

func TestBestPromo(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	campaigns := []Campaign{}
	for _, tc := range []struct {
		id       int64
		kind     string
		rate     float64
		priority int
		want     int64
	}{
		{1, KindDiscount, 0.9, 10, 0},
		{2, KindDiscount, 0.8, 0, 2},
		{5, KindDiscount, 0.7, 0, 5},
		{4, KindDiscount, 0.7, 1, 4},
		{3, KindDiscount, 0.7, 1, 3},
		{6, KindDiscount, 0.7, 1, 3},
		{7, KindFree, 1, 0, 3},
		{8, "unknown", 0, 9, 3},
	} {
		campaigns = append(campaigns, Campaign{ID: tc.id, Enabled: true, EndAt: now.Unix() + 1, ScopeAll: true, Kind: tc.kind, Factor: tc.rate, Priority: tc.priority})
		p := ResolvePromo("x", "2026-01-01", NewPromo{}, campaigns, nil, now, Options{})
		if p == nil || p.CampaignID != tc.want {
			t.Errorf("after %d: %+v", tc.id, p)
		}
	}
}

func TestFinalGroupRatio(t *testing.T) {
	promo := &Promo{Kind: KindDiscount, Factor: 0.5}
	free := &Promo{Kind: KindFree, Factor: 0.9}
	for _, tc := range []struct {
		p        *Promo
		personal float64
		has      bool
		want     float64
	}{
		{nil, 0.7, false, 0.8}, {nil, 0.9, true, 0.9}, {nil, 0.7, true, 0.7}, {nil, 0, true, 0.8},
		{promo, 0.3, false, 0.4}, {promo, 0.3, true, 0.3}, {promo, 0.4, true, 0.4}, {promo, 0.6, true, 0.4}, {promo, -1, true, 0.4},
		{free, 0.1, true, 0.1}, {free, 0, false, 0.8},
	} {
		if got := FinalGroupRatio(0.8, tc.p, tc.personal, tc.has); got != tc.want {
			t.Errorf("%+v: got %g", tc, got)
		}
	}
}

func TestSplitMultiplier(t *testing.T) {
	p := &Promo{Kind: KindDiscount, Factor: 0.5}
	for _, tc := range []struct {
		promo             *Promo
		personal          float64
		hasPersonal       bool
		final, factor     float64
		hasPromo, applied bool
	}{
		{nil, 0.6, false, 0.8, 0, false, false},
		{nil, 0, true, 0.8, 0, false, false},
		{nil, 0.9, true, 0.9, 0, false, true},
		{nil, 0.3, true, 0.3, 0, false, true},
		{p, 0.3, false, 0.4, 0.5, true, false},
		{p, -1, true, 0.4, 0.5, true, false},
		{p, 0.3, true, 0.3, 0, false, true},
		{p, 0.4, true, 0.4, 0.5, true, false},
		{p, 0.7, true, 0.4, 0.5, true, false},
		{&Promo{Kind: KindFree}, 0.3, true, 0.3, 0, false, true},
		{&Promo{Kind: KindDiscount, Factor: 0.001}, 0, false, 0.8, 0, false, false},
	} {
		final, factor, hasPromo, applied := SplitMultiplier(0.8, tc.promo, tc.personal, tc.hasPersonal)
		assert.Equal(t, tc.final, final)
		assert.Equal(t, tc.factor, factor)
		assert.Equal(t, tc.hasPromo, hasPromo)
		assert.Equal(t, tc.applied, applied)
	}
}

func TestSplitMultiplierBaseAndTie(t *testing.T) {
	final, factor, promo, personal := SplitMultiplier(0.75, &Promo{Kind: KindDiscount, Factor: 0.8}, 0.6, true)
	assert.InDelta(t, 0.6, final, 1e-12)
	assert.Equal(t, 0.8, factor)
	assert.True(t, promo)
	assert.False(t, personal)
	final, factor, promo, personal = SplitMultiplier(-0.5, &Promo{Kind: KindDiscount, Factor: 0.5}, 0, false)
	assert.Equal(t, -0.5, final)
	assert.Zero(t, factor)
	assert.False(t, promo)
	assert.False(t, personal)
}
