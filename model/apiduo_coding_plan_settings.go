package model

import (
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	codingLedgerAuditOption = "coding_plan_setting.ledger_audit_enabled"
)

func codingPlanOptionEnabled(key string) bool {
	value, found, err := GetOptionRaw(key)
	return err == nil && found && (value == "true" || value == "1")
}

func CodingPlanLedgerAuditEnabled() bool { return codingPlanOptionEnabled(codingLedgerAuditOption) }

// CodingPlanSettingsUpdate 是一次设置保存里要提交的字段；nil 表示该字段未提交。
type CodingPlanSettingsUpdate struct {
	LedgerAuditEnabled  *bool
	Enabled             *bool
	DisplayName         *string
	DisplayCurrency     *CodingPlanCurrencySetting
	SiteBranding        *CodingPlanSiteBranding
	WorkBuddyLink       *CodingPlanWorkBuddyLink
	CommonModelPrefixes *[]string
	ModelOrder          *[]string
}

// ApplyCodingPlanSettings 先校验并规范化全部提交字段，再在一个数据库事务内原子写入。
//
// 此前控制器逐字段调用各自的 Set 函数：开关先落库，后续字段（如自定义币种）校验失败时，
// 接口回错但开关/显示名已经生效（半套配置）。这里任何字段非法都在写库前返回错误，
// 写入失败整体回滚，读侧不会看到部分生效的设置。
func ApplyCodingPlanSettings(update CodingPlanSettingsUpdate) error {
	values := map[string]string{}
	if update.LedgerAuditEnabled != nil {
		values[codingLedgerAuditOption] = strconv.FormatBool(*update.LedgerAuditEnabled)
	}
	if update.Enabled != nil {
		values[CodingPlanSwitchOptionKey] = strconv.FormatBool(*update.Enabled)
	}
	if update.DisplayName != nil {
		name, err := NormalizeCodingPlanDisplayName(*update.DisplayName)
		if err != nil {
			return common.NewMessage(err.Error())
		}
		values[CodingPlanDisplayNameOptionKey] = name
	}
	if update.DisplayCurrency != nil {
		normalized, err := NormalizeCodingPlanCurrencySetting(*update.DisplayCurrency)
		if err != nil {
			return common.NewMessage(err.Error())
		}
		encoded, err := common.Marshal(normalized)
		if err != nil {
			return err
		}
		values[CodingPlanCurrencyOptionKey] = string(encoded)
	}
	if update.SiteBranding != nil {
		normalized, err := NormalizeCodingPlanSiteBranding(*update.SiteBranding)
		if err != nil {
			return common.NewMessage(err.Error())
		}
		encoded, err := common.Marshal(normalized)
		if err != nil {
			return err
		}
		values[CodingPlanSiteBrandingOptionKey] = string(encoded)
	}
	if update.WorkBuddyLink != nil {
		normalized, err := NormalizeCodingPlanWorkBuddyLink(*update.WorkBuddyLink)
		if err != nil {
			return common.NewMessage(err.Error())
		}
		encoded, err := common.Marshal(normalized)
		if err != nil {
			return err
		}
		values[CodingPlanWorkBuddyLinkOptionKey] = string(encoded)
	}
	if update.CommonModelPrefixes != nil {
		normalized, err := NormalizeCodingPlanCommonModelPrefixes(*update.CommonModelPrefixes)
		if err != nil {
			return common.NewMessage(err.Error())
		}
		encoded, err := common.Marshal(normalized)
		if err != nil {
			return err
		}
		values[CodingPlanCommonModelPrefixesOptionKey] = string(encoded)
	}
	if update.ModelOrder != nil {
		normalized, err := NormalizeCodingPlanModelOrder(*update.ModelOrder)
		if err != nil {
			return common.NewMessage(err.Error())
		}
		encoded, err := common.Marshal(normalized)
		if err != nil {
			return err
		}
		values[CodingPlanModelOrderOptionKey] = string(encoded)
	}
	if len(values) == 0 {
		return nil
	}
	if DB == nil {
		return errors.New("database is not initialized")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		for key, value := range values {
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "key"}},
				DoUpdates: clause.AssignmentColumns([]string{"value"}),
			}).Create(&Option{Key: key, Value: value}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
