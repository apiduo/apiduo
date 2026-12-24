package lifecycle

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNormalize(t *testing.T) {
	if got := (Options{NewDays: -1, UnusedDays: -1, AutoRetireMode: "unknown"}).Normalize(); got != DefaultOptions() {
		t.Fatal(got)
	}
	custom := Options{1, 2, 3, 4, 5, ModeRecommend}
	if got := custom.Normalize(); got != custom {
		t.Fatal(got)
	}
}

func TestRelease(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	for _, tc := range []struct {
		release string
		delta   time.Duration
		want    string
	}{
		{"2026-01-01", -time.Second, StatePending},
		{"2026-01-01", 0, StateNew},
		{"2026-01-01", 14*day - time.Second, StateNew},
		{"2026-01-01", 14 * day, StateSale},
		{"", 0, StateSale},
		{"2026-02-30", 0, StateSale},
	} {
		got := Derive(ModelInput{ReleaseDate: tc.release, SunsetDate: "bad"}, Options{}, start.Add(tc.delta))
		if got.State != tc.want || got.DaysLeft != nil || got.Source != "" {
			t.Errorf("%q + %v: got %+v, want %s", tc.release, tc.delta, got, tc.want)
		}
	}
}

func TestManualSunset(t *testing.T) {
	end := time.Date(2026, 3, 31, 23, 59, 59, 0, time.FixedZone("UTC+8", 8*3600))
	in := ModelInput{ReleaseDate: "2026-02-28", SunsetDate: "2026-03-31", IdleTrackingReady: true, LastUsedAt: 1}
	for _, tc := range []struct {
		left time.Duration
		want string
		days int
	}{
		{31 * day, StateNew, 31},
		{30 * day, StateWarn, 30},
		{7*day + time.Second, StateWarn, 8},
		{7 * day, StateUrgent, 7},
		{time.Second, StateUrgent, 1},
		{0, StateUrgent, 0},
		{-time.Second, StateRetired, 0},
	} {
		got := Derive(in, Options{}, end.Add(-tc.left))
		if got.State != tc.want || got.Source != SourceManual || got.EffectiveSunsetAt != end.Unix() || got.DaysLeft == nil || *got.DaysLeft != tc.days {
			t.Errorf("%v left: got %+v, want %s with %d days", tc.left, got, tc.want, tc.days)
		}
	}
}

func TestAutoRetire(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	in := ModelInput{ListedAt: start.Unix(), IdleTrackingReady: true}
	for _, tc := range []struct {
		age   time.Duration
		state string
		days  int
	}{
		{30 * day, StateAuto, 7}, {37*day - time.Second, StateAuto, 1}, {37 * day, StateRetired, 0},
	} {
		now := start.Add(tc.age)
		got := Derive(in, Options{}, now)
		if got.State != tc.state || got.Source != SourceAuto || got.DaysLeft == nil || *got.DaysLeft != tc.days || got.EffectiveSunsetAt != start.Add(37*day).Unix() {
			t.Errorf("execute at %v: %+v", tc.age, got)
		}
		rec := Derive(in, Options{AutoRetireMode: ModeRecommend}, now)
		if rec != (Status{State: StateSale, RecommendRetire: tc.age >= 30*day}) {
			t.Errorf("recommend at %v: %+v", tc.age, rec)
		}
	}
	in.LastUsedAt = start.Add(32 * day).Unix()
	got := Derive(in, Options{}, start.Add(37*day))
	if got.State != StateSale || got.EffectiveSunsetAt != start.Add(69*day).Unix() {
		t.Fatal(got)
	}
	// 最近成功调用早于上架时间时，仍以上架时间为起算点。
	in.LastUsedAt = 1
	if got := Derive(in, Options{}, start.Add(30*day)); got.State != StateAuto {
		t.Fatal(got)
	}
}

func TestIdleExemptions(t *testing.T) {
	for _, in := range []ModelInput{
		{LastUsedAt: 1},
		{LastUsedAt: 1, IdleTrackingReady: true, AutoRetirePinned: true},
		{LastUsedAt: 1, IdleTrackingReady: true, Protected: true},
		{ReleaseDate: "bad", IdleTrackingReady: true},
	} {
		for _, mode := range []string{ModeExecute, ModeRecommend} {
			got := Derive(in, Options{AutoRetireMode: mode}, time.Unix(10000000, 0))
			if got != (Status{State: StateSale}) {
				t.Errorf("%+v in %s: %+v", in, mode, got)
			}
		}
	}
}

func TestAutoRetireListingProtection(t *testing.T) {
	listed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// 官方发布日期远早于平台接入日：自动下架只从上架时间起算。
	in := ModelInput{ReleaseDate: "2020-01-01", ListedAt: listed.Unix(), LastUsedAt: 1, IdleTrackingReady: true}
	for _, mode := range []string{ModeExecute, ModeRecommend} {
		opts := Options{AutoRetireMode: mode}
		assert.Equal(t, Status{State: StateSale}, Derive(in, opts, listed))
		assert.Equal(t, Status{State: StateSale}, Derive(in, opts, listed.Add(30*day-time.Second)))
		got := Derive(in, opts, listed.Add(30*day))
		if mode == ModeRecommend {
			assert.True(t, got.RecommendRetire)
		} else {
			assert.Equal(t, StateAuto, got.State)
			assert.Equal(t, listed.Add(37*day).Unix(), got.EffectiveSunsetAt)
		}
	}
	// 没有平台上架时间时，不按官方发布日期推断上架时长。
	assert.Equal(t, Status{State: StateSale}, Derive(ModelInput{ReleaseDate: "2020-01-01", IdleTrackingReady: true}, Options{}, listed))
	in.ListedAt = 0
	assert.Equal(t, StateRetired, Derive(in, Options{}, listed).State)
}
