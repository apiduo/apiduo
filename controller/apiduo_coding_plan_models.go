package controller

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/gin-gonic/gin"
)

// codingPlanSubscriptionFromContext 返回 Coding Plan 令牌请求绑定的订阅快照；普通令牌返回 nil。
func codingPlanSubscriptionFromContext(c *gin.Context) *model.UserSubscription {
	raw, ok := c.Get(model.CodingPlanSubscriptionContextKey)
	if !ok {
		return nil
	}
	subscription, ok := raw.(*model.UserSubscription)
	if !ok {
		return nil
	}
	return subscription
}

// filterCodingPlanModels 把模型列表收敛到订阅生效的模型前缀白名单内；普通令牌原样返回。
//
// 传入的是令牌所在分组（coding）的已启用模型，因此这里只按生效前缀（后台通用前缀 ∪
// 订阅快照）过滤，与 relay 请求时的模型闸门同口径（codingplan.MatchModel）。
func filterCodingPlanModels(c *gin.Context, models []string) []string {
	subscription := codingPlanSubscriptionFromContext(c)
	if subscription == nil {
		return models
	}
	prefixes := model.EffectiveSubscriptionModelPrefixes(model.DecodeCodingStringList(subscription.CodingModelPrefixes))
	visible := make([]string, 0, len(models))
	for _, name := range models {
		if codingplan.MatchModel(prefixes, name) {
			visible = append(visible, name)
		}
	}
	return visible
}

// codingPlanModelVisible 判断单个模型对当前请求是否可见：Coding Plan 令牌要求同时命中
// 生效前缀白名单（后台通用前缀 ∪ 订阅快照）与当前分组的启用能力；普通令牌恒为 true。
func codingPlanModelVisible(c *gin.Context, modelName string) bool {
	subscription := codingPlanSubscriptionFromContext(c)
	if subscription == nil {
		return true
	}
	prefixes := model.EffectiveSubscriptionModelPrefixes(model.DecodeCodingStringList(subscription.CodingModelPrefixes))
	if !codingplan.MatchModel(prefixes, modelName) {
		return false
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	for _, enabled := range model.GetGroupEnabledModels(group) {
		if enabled == modelName {
			return true
		}
	}
	return false
}

type codingModelToken struct {
	text  string
	num   int64
	isNum bool
}

func isCodingModelSeparator(ch byte) bool {
	return ch == '-' || ch == '.' || ch == '_' || ch == '/' || ch == ':'
}

// splitCodingModelTokens 把模型名切成版本段：数字段、文字段交替，`-` `.` `_` `/` `:` 只作分隔。
func splitCodingModelTokens(name string) []codingModelToken {
	lower := strings.ToLower(name)
	tokens := make([]codingModelToken, 0, 8)
	for i := 0; i < len(lower); {
		ch := lower[i]
		switch {
		case isCodingModelSeparator(ch):
			i++
		case ch >= '0' && ch <= '9':
			j := i
			for j < len(lower) && lower[j] >= '0' && lower[j] <= '9' {
				j++
			}
			num, err := strconv.ParseInt(lower[i:j], 10, 64)
			if err != nil {
				num = 0
			}
			tokens = append(tokens, codingModelToken{num: num, isNum: true})
			i = j
		default:
			j := i
			for j < len(lower) && !isCodingModelSeparator(lower[j]) && (lower[j] < '0' || lower[j] > '9') {
				j++
			}
			tokens = append(tokens, codingModelToken{text: lower[i:j]})
			i = j
		}
	}
	return tokens
}

// compareCodingPlanModelVersion 比较两个模型名的版本新旧：数字段按数值、文字段按字典序，
// 数字段排在文字段之前（qwen4-max 比 qwen4.0-max-preview 更新）；公共前缀相同时段数多者
// 更新（kimi-k3-1-pro 比 kimi-k3 新）；连字符与点号两种写法切出的段完全相同，视为同版本。
func compareCodingPlanModelVersion(a, b string) int {
	at, bt := splitCodingModelTokens(a), splitCodingModelTokens(b)
	for i := 0; i < len(at) && i < len(bt); i++ {
		x, y := at[i], bt[i]
		if x.isNum != y.isNum {
			if x.isNum {
				return -1
			}
			return 1
		}
		if x.isNum {
			if x.num != y.num {
				if x.num > y.num {
					return 1
				}
				return -1
			}
			continue
		}
		if x.text != y.text {
			if x.text > y.text {
				return 1
			}
			return -1
		}
	}
	switch {
	case len(at) > len(bt):
		return 1
	case len(at) < len(bt):
		return -1
	}
	return 0
}

// sortCodingPlanModelsNewestFirst 按版本从新到旧排序，供套餐卡「先展示最新几个再折叠其余」；
// 版本相同的不同写法（连字符/点号）按名称升序兜底，保证顺序稳定。
func sortCodingPlanModelsNewestFirst(names []string) {
	sort.Slice(names, func(i, j int) bool {
		if c := compareCodingPlanModelVersion(names[i], names[j]); c != 0 {
			return c > 0
		}
		return names[i] < names[j]
	})
}

// sortCodingPlanModels 按 Token Plan 展示顺序排序：先按后台自定义顺序（model_order）
// 中列出的模型排前，未列出的模型按默认规则展示——发布时间（release_date）新的在前，
// 未填发布时间的模型退回上架时间（listed_at）；再用上架时间、版本号比较与名称兜底。
//
// 发布时间与上架时间来自模型元数据（模型广场同一份数据），缺失元数据时退回
// 版本号比较，保持与旧版一致的确定性顺序。
func sortCodingPlanModels(names []string, modelOrder []string, listing map[string]model.CodingPlanModelListingInfo) {
	rank := make(map[string]int, len(modelOrder))
	for i, name := range modelOrder {
		key := codingplan.NormalizeModelName(name)
		if _, exists := rank[key]; !exists {
			rank[key] = i
		}
	}
	freshness := func(name string) int64 {
		info := listing[name]
		if info.ReleaseDate != "" {
			if parsed, err := time.Parse("2006-01-02", info.ReleaseDate); err == nil {
				return parsed.Unix()
			}
		}
		if info.ListedAt > 0 {
			return info.ListedAt
		}
		return 0
	}
	sort.SliceStable(names, func(i, j int) bool {
		a, b := names[i], names[j]
		rankA, listedA := rank[codingplan.NormalizeModelName(a)]
		rankB, listedB := rank[codingplan.NormalizeModelName(b)]
		if listedA != listedB {
			return listedA
		}
		if listedA && rankA != rankB {
			return rankA < rankB
		}
		freshA, freshB := freshness(a), freshness(b)
		if freshA != freshB {
			return freshA > freshB
		}
		infoA, infoB := listing[a], listing[b]
		if infoA.ListedAt != infoB.ListedAt {
			return infoA.ListedAt > infoB.ListedAt
		}
		if c := compareCodingPlanModelVersion(a, b); c != 0 {
			return c > 0
		}
		return a < b
	})
}

// codingPlanCommonModels 返回所有在售套餐共同包含的模型（与 catalog 同序）。
func codingPlanCommonModels(effectivePrefixes [][]string, catalog []string) []string {
	common := make([]string, 0)
	if len(effectivePrefixes) == 0 {
		return common
	}
	for _, name := range catalog {
		shared := true
		for _, prefixes := range effectivePrefixes {
			if !codingplan.MatchModel(prefixes, name) {
				shared = false
				break
			}
		}
		if shared {
			common = append(common, name)
		}
	}
	return common
}

// codingPlanCommonModelList 返回通用模型清单：已配置通用前缀时按配置解析，
// 未配置时取所有在售套餐模型列表的交集（所有人都有 = 通用）。
func codingPlanCommonModelList(commonPrefixes []string, effectivePrefixes [][]string, catalog []string) []string {
	if len(commonPrefixes) > 0 {
		return codingPlanModelsForPrefixes(commonPrefixes, catalog)
	}
	return codingPlanCommonModels(effectivePrefixes, catalog)
}

// codingPlanExtraModels 返回套餐模型中超出通用模型的那部分（高阶套餐的额外模型）。
func codingPlanExtraModels(planModels, commonModels []string) []string {
	commonSet := make(map[string]struct{}, len(commonModels))
	for _, name := range commonModels {
		commonSet[name] = struct{}{}
	}
	extra := make([]string, 0)
	for _, name := range planModels {
		if _, ok := commonSet[name]; !ok {
			extra = append(extra, name)
		}
	}
	return extra
}

// CodingPlanModelDetail 是模型卡片展示用的只读元数据（描述、厂商、图标标识）。
type CodingPlanModelDetail struct {
	Description string `json:"description,omitempty"`
	VendorName  string `json:"vendor_name,omitempty"`
	Icon        string `json:"icon,omitempty"`
}

// codingPlanModelDetails 按模型名查模型元数据（描述/厂商/图标），供落地页模型卡片展示。
// 缺元数据行的模型省略，由前端按模型名回退厂商标识与通用描述。
func codingPlanModelDetails(names []string) map[string]CodingPlanModelDetail {
	details := make(map[string]CodingPlanModelDetail)
	if len(names) == 0 {
		return details
	}
	wanted := make(map[string]struct{}, len(names))
	for _, name := range names {
		wanted[name] = struct{}{}
	}
	metas, _, err := model.SearchModels("", "", "", "", 0, -1)
	if err != nil {
		common.SysLog(common.LogText("failed to load model metadata for Coding Plan: %s", err.Error()))
		return details
	}
	vendorNames := make(map[int]string)
	if vendors, err := model.GetAllVendors(0, -1); err == nil {
		for _, vendor := range vendors {
			vendorNames[vendor.Id] = vendor.Name
		}
	}
	for _, meta := range metas {
		if meta == nil {
			continue
		}
		if _, ok := wanted[meta.ModelName]; !ok {
			continue
		}
		detail := CodingPlanModelDetail{
			Description: strings.TrimSpace(meta.Description),
			VendorName:  strings.TrimSpace(vendorNames[meta.VendorID]),
			Icon:        strings.TrimSpace(meta.Icon),
		}
		if detail.Description == "" && detail.VendorName == "" && detail.Icon == "" {
			continue
		}
		details[meta.ModelName] = detail
	}
	return details
}
