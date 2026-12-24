package lifecycle

import (
	"math"
	"time"
)

const (
	StatePending = "pending"
	StateNew     = "new"
	StateSale    = "sale"
	StateWarn    = "warn"
	StateUrgent  = "urgent"
	StateAuto    = "auto"
	StateRetired = "retired"

	SourceManual    = "manual"
	SourceAuto      = "auto"
	ModeExecute     = "execute"
	ModeRecommend   = "recommend"
	day             = 24 * time.Hour
	maxDurationDays = int(math.MaxInt64 / day)
)

type Options struct {
	NewDays        int    `json:"new_days"`
	WarnDays       int    `json:"warn_days"`
	UrgentDays     int    `json:"urgent_days"`
	UnusedDays     int    `json:"unused_days"`
	GraceDays      int    `json:"grace_days"`
	AutoRetireMode string `json:"auto_retire_mode"`
}

func DefaultOptions() Options {
	return Options{NewDays: 14, WarnDays: 30, UrgentDays: 7, UnusedDays: 30, GraceDays: 7, AutoRetireMode: ModeExecute}
}

func (o Options) Normalize() Options {
	d := DefaultOptions()
	if o.NewDays <= 0 {
		o.NewDays = d.NewDays
	}
	if o.WarnDays <= 0 {
		o.WarnDays = d.WarnDays
	}
	if o.UrgentDays <= 0 {
		o.UrgentDays = d.UrgentDays
	}
	if o.UnusedDays <= 0 {
		o.UnusedDays = d.UnusedDays
	}
	if o.GraceDays <= 0 {
		o.GraceDays = d.GraceDays
	}
	if o.AutoRetireMode != ModeRecommend {
		o.AutoRetireMode = ModeExecute
	}
	return o
}

type ModelInput struct {
	ReleaseDate, SunsetDate string
	// ListedAt 是平台上架时间（Unix 秒，取自 models.created_time）；自动下架以它为起算点。
	ListedAt, LastUsedAt                           int64
	AutoRetirePinned, Protected, IdleTrackingReady bool
}

type Status struct {
	State             string `json:"state"`
	Source            string `json:"source"`
	DaysLeft          *int   `json:"days_left"`
	EffectiveSunsetAt int64  `json:"effective_sunset_at,omitempty"`
	RecommendRetire   bool   `json:"recommend_retire"`
}

func Derive(in ModelInput, opt Options, now time.Time) Status {
	opt = opt.Normalize()
	s := Status{State: StateSale}
	release, releaseErr := time.ParseInLocation(time.DateOnly, in.ReleaseDate, now.Location())
	if releaseErr == nil {
		if now.Before(release) {
			return Status{State: StatePending}
		}
		if int(now.Sub(release)/day) < opt.NewDays {
			s.State = StateNew
		}
	}

	if sunset, err := time.ParseInLocation(time.DateOnly, in.SunsetDate, now.Location()); err == nil {
		end := time.Date(sunset.Year(), sunset.Month(), sunset.Day(), 23, 59, 59, 0, now.Location())
		left := end.Sub(now).Hours() / 24
		s.Source = SourceManual
		s.EffectiveSunsetAt = end.Unix()
		s.DaysLeft = new(int(math.Ceil(left)))
		switch {
		case left < 0:
			s.State = StateRetired
		case left <= float64(opt.UrgentDays):
			s.State = StateUrgent
		case left <= float64(opt.WarnDays):
			s.State = StateWarn
		}
		return s
	}
	if !in.IdleTrackingReady || in.AutoRetirePinned || in.Protected {
		return s
	}
	// Ignore unrepresentable intervals instead of letting an overflow retire a model.
	if opt.UnusedDays > maxDurationDays || opt.GraceDays > maxDurationDays {
		return s
	}
	unused := time.Duration(opt.UnusedDays) * day
	// 自动下架从平台上架时间起算，与模型的官方发布日期无关；上架未满
	// UNUSED_DAYS 不进入自动规则，之后以最近一次成功调用为新的起算点。
	baseline := in.LastUsedAt
	if in.ListedAt > 0 {
		if now.Sub(time.Unix(in.ListedAt, 0)) < unused {
			return s
		}
		baseline = max(baseline, in.ListedAt)
	}
	if baseline <= 0 {
		return s
	}
	recommendAt := time.Unix(baseline, 0).Add(unused)
	if opt.AutoRetireMode == ModeRecommend {
		s.RecommendRetire = !now.Before(recommendAt)
		return s
	}
	end := recommendAt.Add(time.Duration(opt.GraceDays) * day)
	s.Source = SourceAuto
	s.EffectiveSunsetAt = end.Unix()
	s.DaysLeft = new(int(math.Ceil(end.Sub(now).Hours() / 24)))
	if !now.Before(end) {
		s.State = StateRetired
	} else if !now.Before(recommendAt) {
		s.State = StateAuto
	}
	return s
}
