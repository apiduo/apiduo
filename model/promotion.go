package model

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"gorm.io/gorm"
)

type Promotion struct {
	Id              int64   `json:"id" gorm:"primaryKey"`
	Name            string  `json:"name" gorm:"type:varchar(128)"`
	Theme           string  `json:"theme" gorm:"type:varchar(32)"`
	Kind            string  `json:"kind" gorm:"type:varchar(16)"`
	Factor          float64 `json:"factor"`
	ScopeModels     string  `json:"scope_models" gorm:"type:text"`
	Groups          string  `json:"groups" gorm:"type:varchar(255)"`
	StartAt         int64   `json:"start_at"`
	EndAt           int64   `json:"end_at"`
	Enabled         bool    `json:"enabled"`
	Priority        int     `json:"priority"`
	Copy            string  `json:"copy" gorm:"type:varchar(255)"`
	PerUserDayQuota int64   `json:"per_user_day_quota"`
	TotalBudget     int64   `json:"total_budget"`
	CreatedTime     int64   `json:"created_time"`
	UpdatedTime     int64   `json:"updated_time"`
}

func (Promotion) TableName() string { return "promotions" }

func ListPromotions() ([]Promotion, error) {
	var rows []Promotion
	err := DB.Order("id ASC").Find(&rows).Error
	return rows, err
}

func GetPromotion(id int64) (*Promotion, error) {
	var row Promotion
	if err := DB.First(&row, id).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func promotionCSV(values string) string {
	parts := splitCSV(values)
	seen := make(map[string]bool, len(parts))
	unique := parts[:0]
	for _, part := range parts {
		if !seen[part] {
			unique = append(unique, part)
			seen[part] = true
		}
	}
	return strings.Join(unique, ",")
}

func ValidatePromotion(p *Promotion) error {
	p.Name = strings.TrimSpace(p.Name)
	p.Theme = strings.TrimSpace(p.Theme)
	p.Copy = strings.TrimSpace(p.Copy)
	switch {
	case p.Kind == lifecycle.KindFree:
		return errors.New("free promotion requires the budget ledger and is disabled")
	case p.Kind != lifecycle.KindDiscount:
		return errors.New("promotion kind must be discount")
	case p.Name == "" || utf8.RuneCountInString(p.Name) > 128:
		return errors.New("name must be between 1 and 128 characters")
	case !(p.Factor >= lifecycle.MinPromoFactor && p.Factor <= 1):
		return errors.New("factor must be between 0.01 and 1")
	case p.StartAt <= 0 || p.EndAt <= p.StartAt:
		return errors.New("start_at must be positive and end_at must be after start_at")
	case utf8.RuneCountInString(p.Theme) > 32:
		return errors.New("theme must not exceed 32 characters")
	case utf8.RuneCountInString(p.Copy) > 255:
		return errors.New("copy must not exceed 255 characters")
	case p.PerUserDayQuota < 0 || p.TotalBudget < 0:
		return errors.New("per_user_day_quota and total_budget must be non-negative")
	}
	p.ScopeModels = promotionCSV(p.ScopeModels)
	p.Groups = promotionCSV(p.Groups)
	return nil
}

func CreatePromotion(p *Promotion) error {
	if err := ValidatePromotion(p); err != nil {
		return err
	}
	p.CreatedTime = time.Now().Unix()
	p.UpdatedTime = p.CreatedTime
	return DB.Create(p).Error
}

func UpdatePromotion(p *Promotion) error {
	if err := ValidatePromotion(p); err != nil {
		return err
	}
	p.UpdatedTime = time.Now().Unix()
	result := DB.Model(p).Select("*").Omit("id", "created_time").Updates(p)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		// MySQL also reports zero when an identical PUT changes no columns.
		_, err := GetPromotion(p.Id)
		return err
	}
	return nil
}

func DeletePromotion(id int64) error {
	result := DB.Delete(&Promotion{}, id)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func loadLifecycleCampaigns() ([]lifecycle.Campaign, error) {
	hasTable, err := lifecycleTableExists(Promotion{}.TableName())
	if err != nil || !hasTable {
		return nil, err
	}
	rows, err := ListPromotions()
	if err != nil {
		return nil, err
	}
	campaigns := make([]lifecycle.Campaign, 0, len(rows))
	for _, row := range rows {
		models := splitCSV(row.ScopeModels)
		campaigns = append(campaigns, lifecycle.Campaign{
			ID: row.Id, Name: row.Name, Theme: row.Theme, Copy: row.Copy, Kind: row.Kind, Factor: row.Factor,
			ScopeAll: len(models) == 0, Models: models, Groups: splitCSV(row.Groups),
			StartAt: row.StartAt, EndAt: row.EndAt, Enabled: row.Enabled, Priority: row.Priority,
			PerUserDayQuota: row.PerUserDayQuota, TotalBudget: row.TotalBudget,
		})
	}
	return campaigns, nil
}
