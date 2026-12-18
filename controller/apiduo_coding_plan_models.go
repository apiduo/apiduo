package controller

import (
	"sort"
	"strconv"
	"strings"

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

// filterCodingPlanModels 把模型列表收敛到订阅快照的模型前缀白名单内；普通令牌原样返回。
//
// 传入的是令牌所在分组（coding）的已启用模型，因此这里只按快照前缀过滤，与 relay
// 请求时的模型闸门同口径（codingplan.MatchModel）。
func filterCodingPlanModels(c *gin.Context, models []string) []string {
	subscription := codingPlanSubscriptionFromContext(c)
	if subscription == nil {
		return models
	}
	prefixes := model.DecodeCodingStringList(subscription.CodingModelPrefixes)
	visible := make([]string, 0, len(models))
	for _, name := range models {
		if codingplan.MatchModel(prefixes, name) {
			visible = append(visible, name)
		}
	}
	return visible
}

// codingPlanModelVisible 判断单个模型对当前请求是否可见：Coding Plan 令牌要求同时命中
// 订阅快照前缀白名单与当前分组的启用能力；普通令牌恒为 true。
func codingPlanModelVisible(c *gin.Context, modelName string) bool {
	subscription := codingPlanSubscriptionFromContext(c)
	if subscription == nil {
		return true
	}
	prefixes := model.DecodeCodingStringList(subscription.CodingModelPrefixes)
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
