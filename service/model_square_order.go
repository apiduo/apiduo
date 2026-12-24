package service

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// ModelSquareOrder lists model names for the model square sorts. Models
// missing from a list follow it by name. It holds no usage figures, because
// the model square can be public while the rankings page is off.
type ModelSquareOrder struct {
	Recommended []string `json:"recommended"`
	Requests    []string `json:"requests"`
	Tokens      []string `json:"tokens"`
}

type modelUsageCacheItem struct {
	expiresAt time.Time
	totals    []model.ModelUsageTotal
}

var (
	modelUsageCacheMu sync.Mutex
	modelUsageCache   = map[int]modelUsageCacheItem{}
)

// GetModelUsageTotals returns each model's usage over the last days, cached
// like the rankings. Without dashboard data there is no usage.
func GetModelUsageTotals(days int) ([]model.ModelUsageTotal, error) {
	if !common.DataExportEnabled {
		return nil, nil
	}
	now := time.Now()
	modelUsageCacheMu.Lock()
	item, ok := modelUsageCache[days]
	modelUsageCacheMu.Unlock()
	if ok && now.Before(item.expiresAt) {
		return item.totals, nil
	}

	totals, err := model.GetModelUsageTotals(now.AddDate(0, 0, -days).Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	modelUsageCacheMu.Lock()
	modelUsageCache[days] = modelUsageCacheItem{expiresAt: now.Add(rankingCacheTTL), totals: totals}
	modelUsageCacheMu.Unlock()
	return totals, nil
}

// BuildModelSquareOrder orders the listed models for the model square sorts.
// Names that are not listed are left out.
func BuildModelSquareOrder(pricing []model.Pricing) ModelSquareOrder {
	// APIDUO:model-square-alias:BEGIN
	// 广场会折叠别名行：排序数组只放主模型名，否则管理员选到的别名在列表里
	// 已被隐藏，置顶/推荐没有任何效果。
	folded := FoldedModelAliases(pricing)
	// APIDUO:model-square-alias:END
	listed := make(map[string]struct{}, len(pricing))
	for _, item := range pricing {
		// APIDUO:model-square-alias:BEGIN
		if _, isFolded := folded[item.ModelName]; isFolded {
			continue
		}
		// APIDUO:model-square-alias:END
		listed[item.ModelName] = struct{}{}
	}
	setting := operation_setting.GetModelSquareSetting()
	totals, err := GetModelUsageTotals(setting.SortDays)
	if err != nil {
		common.SysError(common.LogText("failed to load model usage for the model square: %s", err.Error()))
	}
	// APIDUO:model-square-alias:BEGIN
	totals = foldAliasUsageTotals(totals, folded)
	// APIDUO:model-square-alias:END
	order := ModelSquareOrder{
		Requests: modelNamesByUsage(totals, operation_setting.ModelSquareMetricRequests, listed),
		Tokens:   modelNamesByUsage(totals, operation_setting.ModelSquareMetricTokens, listed),
	}
	byMetric := order.Tokens
	if setting.SortMetric == operation_setting.ModelSquareMetricRequests {
		byMetric = order.Requests
	}
	if setting.SortMode == operation_setting.ModelSquareSortUsage {
		order.Recommended = byMetric
		return order
	}

	order.Recommended = make([]string, 0, len(setting.SortModels))
	for _, name := range setting.SortModels {
		// APIDUO:model-square-alias:BEGIN
		// 已保存的旧配置可能指向别名：归并到主模型，去重后仍能置顶。
		if main, ok := folded[name]; ok {
			name = main
		}
		// APIDUO:model-square-alias:END
		if _, ok := listed[name]; ok && !slices.Contains(order.Recommended, name) {
			order.Recommended = append(order.Recommended, name)
		}
	}
	if setting.SortMode == operation_setting.ModelSquareSortMixed {
		pinned := len(order.Recommended)
		for _, name := range byMetric {
			if !slices.Contains(order.Recommended[:pinned], name) {
				order.Recommended = append(order.Recommended, name)
			}
		}
	}
	return order
}

// modelNamesByUsage lists the listed models that have usage of the metric,
// most used first and equal usage in byte order, as the web console does.
func modelNamesByUsage(totals []model.ModelUsageTotal, metric string, listed map[string]struct{}) []string {
	usage := make(map[string]int64, len(totals))
	names := make([]string, 0, len(totals))
	for _, total := range totals {
		value := total.Tokens
		if metric == operation_setting.ModelSquareMetricRequests {
			value = total.Requests
		}
		if _, ok := listed[total.ModelName]; ok && value > 0 {
			usage[total.ModelName] = value
			names = append(names, total.ModelName)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(usage[b], usage[a]), strings.Compare(a, b))
	})
	return names
}

// APIDUO:model-square-alias:BEGIN
// FoldedModelAliases returns the alias -> main model map of the rows the model
// square hides: both names are listed, the target is not itself an alias and
// the alias differs from its target. Mirrors the web console fold rule.
func FoldedModelAliases(pricing []model.Pricing) map[string]string {
	listed := make(map[string]bool, len(pricing))
	aliasOf := make(map[string]string, len(pricing))
	for _, item := range pricing {
		listed[item.ModelName] = true
		if alias := strings.TrimSpace(item.AliasOf); alias != "" {
			aliasOf[item.ModelName] = alias
		}
	}
	folded := make(map[string]string)
	for name, target := range aliasOf {
		if target == name || !listed[name] || !listed[target] {
			continue
		}
		if _, targetIsAlias := aliasOf[target]; targetIsAlias {
			continue
		}
		folded[name] = target
	}
	return folded
}

// foldAliasUsageTotals merges the usage of folded aliases into their main model.
func foldAliasUsageTotals(totals []model.ModelUsageTotal, folded map[string]string) []model.ModelUsageTotal {
	if len(folded) == 0 {
		return totals
	}
	index := make(map[string]int, len(totals))
	merged := make([]model.ModelUsageTotal, 0, len(totals))
	for _, total := range totals {
		if main, ok := folded[total.ModelName]; ok {
			total.ModelName = main
		}
		if i, ok := index[total.ModelName]; ok {
			merged[i].Requests += total.Requests
			merged[i].Tokens += total.Tokens
			continue
		}
		index[total.ModelName] = len(merged)
		merged = append(merged, total)
	}
	return merged
}

// APIDUO:model-square-alias:END
