package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
)

// Token Plan 模型展示顺序（自定义优先列表）在 options 表里的键。
//
// 列表为空时按默认顺序展示：发布时间（release_date，新的在前）；未填发布时间
// 的模型退回平台上架时间（listed_at），两者都没有则沉底。非空时列表内的模型
// 优先按列表顺序展示，未列出的模型仍按默认顺序排在后面。后台模型网格、套餐卡、
// 落地页与控制台统一遵循该顺序。
const CodingPlanModelOrderOptionKey = "coding_plan_setting.model_order"

// NormalizeCodingPlanModelOrder 校验并规范化模型展示顺序列表（允许清空）。
func NormalizeCodingPlanModelOrder(values []string) ([]string, error) {
	normalized := codingplan.NormalizePrefixes(values)
	if len(normalized) == 0 {
		return []string{}, nil
	}
	if len(normalized) > codingplan.MaxModelPrefixes {
		return nil, fmt.Errorf("At most %d models can be ordered", codingplan.MaxModelPrefixes)
	}
	for _, name := range normalized {
		if strings.ContainsAny(name, "* \t\r\n") {
			return nil, errors.New(`Model name cannot contain "*" or spaces`)
		}
		if len([]rune(name)) > codingplan.MaxModelPrefixLength {
			return nil, fmt.Errorf("Model name must be %d characters or fewer", codingplan.MaxModelPrefixLength)
		}
	}
	return normalized, nil
}

// GetCodingPlanModelOrder 读取自定义模型展示顺序；未配置或脏数据回落空列表。
func GetCodingPlanModelOrder() []string {
	value, _, err := GetOptionRaw(CodingPlanModelOrderOptionKey)
	if err != nil {
		return []string{}
	}
	parsed, err := decodeCodingStringList(value)
	if err != nil {
		return []string{}
	}
	normalized, err := NormalizeCodingPlanModelOrder(parsed)
	if err != nil {
		return []string{}
	}
	return normalized
}

// CodingPlanModelListingInfo 是 Token Plan 模型默认展示排序使用的元数据子集。
type CodingPlanModelListingInfo struct {
	// ReleaseDate 是模型发布时间（YYYY-MM-DD），空表示未填写。
	ReleaseDate string
	// ListedAt 是平台上架时间（Unix 秒，取自模型元数据的 created_time）。
	ListedAt int64
}

// GetCodingPlanModelListingInfo 批量读取模型名的发布时间与上架时间。
//
// 复用模型广场的元数据解析规则（精确名 → 前缀 → 后缀 → 包含，最新记录优先）。
// 缺元数据行或查询失败时返回空表，调用方按全部缺失处理并退回版本号/名称兜底。
func GetCodingPlanModelListingInfo(names []string) map[string]CodingPlanModelListingInfo {
	result := make(map[string]CodingPlanModelListingInfo, len(names))
	if DB == nil || len(names) == 0 {
		return result
	}
	var records []Model
	if err := DB.Select("id", "model_name", "name_rule", "release_date", "created_time").
		Order("id DESC").
		Find(&records).Error; err != nil {
		return result
	}
	resolved := resolveModelMetadata(records, names)
	for _, name := range names {
		if meta := resolved[name]; meta != nil {
			result[name] = CodingPlanModelListingInfo{
				ReleaseDate: strings.TrimSpace(meta.ReleaseDate),
				ListedAt:    meta.CreatedTime,
			}
		}
	}
	return result
}
