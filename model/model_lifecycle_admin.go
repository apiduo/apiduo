package model

import (
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"gorm.io/gorm"
)

type AdminModelLifecycleRow struct {
	ModelName        string              `json:"model_name"`
	Lifecycle        *ModelLifecycleView `json:"lifecycle"`
	ListedAt         int64               `json:"listed_at"`
	LastUsedAt       int64               `json:"last_used_at"`
	AutoRetirePinned bool                `json:"auto_retire_pinned"`
	ReleaseDate      string              `json:"release_date"`
	SunsetDate       string              `json:"sunset_date"`
	NewPromoKind     string              `json:"new_promo_kind"`
	NewPromoFactor   float64             `json:"new_promo_factor"`
	NewPromoDays     int                 `json:"new_promo_days"`
	Protected        bool                `json:"protected"`
	Hidden           bool                `json:"hidden"`
	RecommendRetire  bool                `json:"recommend_retire"`
}

type ModelLifecycleSummary struct {
	Pending         int `json:"pending"`
	New             int `json:"new"`
	Sale            int `json:"sale"`
	Warn            int `json:"warn"`
	Urgent          int `json:"urgent"`
	Auto            int `json:"auto"`
	Retired         int `json:"retired"`
	RecommendRetire int `json:"recommend_retire"`
	Hidden          int `json:"hidden"`
	Protected       int `json:"protected"`
}

func AdminListModelLifecycle(now time.Time) ([]AdminModelLifecycleRow, *ModelLifecycleSummary, error) {
	snap := currentPricing().lifecycle
	if !snap.ready {
		return nil, nil, errors.New("model lifecycle snapshot unavailable")
	}
	summary := &ModelLifecycleSummary{}
	rows := make([]AdminModelLifecycleRow, 0, len(snap.inputs))
	for _, name := range slices.Sorted(maps.Keys(snap.inputs)) {
		in := snap.inputs[name]
		if in.fromRule {
			continue
		}
		status := snap.status(in, now)
		row := AdminModelLifecycleRow{
			ModelName: name, Lifecycle: (*ModelLifecycleView)(&status),
			ListedAt: in.listedAt, LastUsedAt: in.lastUsedAt, AutoRetirePinned: in.pinned,
			ReleaseDate: in.releaseDate, SunsetDate: in.sunsetDate,
			NewPromoKind: in.newPromo.Kind, NewPromoFactor: in.newPromo.Factor, NewPromoDays: in.newPromo.Days,
			Protected: in.protectedAt(now.Unix()), RecommendRetire: status.RecommendRetire,
			Hidden: status.State == lifecycle.StatePending || status.State == lifecycle.StateRetired,
		}
		switch status.State {
		case lifecycle.StatePending:
			summary.Pending++
		case lifecycle.StateNew:
			summary.New++
		case lifecycle.StateSale:
			summary.Sale++
		case lifecycle.StateWarn:
			summary.Warn++
		case lifecycle.StateUrgent:
			summary.Urgent++
		case lifecycle.StateAuto:
			summary.Auto++
		case lifecycle.StateRetired:
			summary.Retired++
		}
		if row.Protected {
			summary.Protected++
		}
		if row.Hidden {
			summary.Hidden++
		}
		if row.RecommendRetire {
			summary.RecommendRetire++
		}
		rows = append(rows, row)
	}
	return rows, summary, nil
}

func AdminLifecycleAction(action, modelName, date string, pinned *bool, now time.Time) (*Model, error) {
	var row Model
	err := metadataTransaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where("model_name = ? AND name_rule = ?", modelName, NameRuleExact).Order("id DESC").First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && row.ModelName != modelName) {
			return errors.New("model not found")
		}
		if err != nil {
			return err
		}
		var columns []string
		switch action {
		case "retire":
			if date == "" {
				date = now.Format(time.DateOnly)
			}
			row.SunsetDate = date
			if err := validateCatalogFields(&Model{ReleaseDate: row.ReleaseDate, SunsetDate: date}); err != nil {
				return err
			}
			columns = []string{"sunset_date"}
		case "restore":
			row.SunsetDate, row.LastUsedAt = "", now.Unix()
			columns = []string{"sunset_date", "last_used_at"}
			if pinned != nil {
				row.AutoRetirePinned = *pinned
				columns = append(columns, "auto_retire_pinned")
			}
		case "pin", "unpin":
			row.AutoRetirePinned = action == "pin" && (pinned == nil || *pinned)
			columns = []string{"auto_retire_pinned"}
		default:
			return errors.New("invalid lifecycle action")
		}
		return tx.Model(&row).Select(columns).Updates(&row).Error
	})
	if err != nil {
		return nil, err
	}
	InvalidatePricingCache()
	return &row, nil
}
