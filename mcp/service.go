package mcp

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// ParamStat 是一个参数取值的观察结果：成功几次、被拒几次。
type ParamStat struct {
	Param string `json:"param"`
	Value string `json:"value"`
	OK    int64  `json:"ok"`
	Fail  int64  `json:"fail"`
}

// ParamSpec 是受控参数的约束。enum/min/max/default 是够用的最小公共子集，
// 与 MCP 契约 v4 的 paramSpec 一致，避免每个客户端实现一套 JSON Schema 解释器。
type ParamSpec struct {
	Enum    []any    `json:"enum,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Default any      `json:"default,omitempty"`
	// Note 是给 agent 读的一句约束说明，随 models.list 下发、并在参数被拒时附在错误里。
	//
	// 有些边界表达不进 enum：「1080P 这个档位存在，但当前号池开不了」。
	// 只列可选值会让 agent 以为声明漏了，于是换个措辞继续试探同一个方向；
	// 写清原因，它才会换模型或接受 720P。
	Note string `json:"note,omitempty"`
	// Extended contract fields (omitted when unset so legacy JSON is unchanged).
	Type           string                       `json:"type,omitempty"`
	ItemType       string                       `json:"item_type,omitempty"`
	MinChars       *int                         `json:"min_chars,omitempty"`
	MaxChars       *int                         `json:"max_chars,omitempty"`
	MinItems       *int                         `json:"min_items,omitempty"`
	MaxItems       *int                         `json:"max_items,omitempty"`
	Pattern        string                       `json:"pattern,omitempty"`
	ValueFormat    string                       `json:"value_format,omitempty"`
	Semantic       string                       `json:"semantic,omitempty"`
	EnumLabels     map[string]map[string]string `json:"enum_labels,omitempty"`
	Required       bool                         `json:"required,omitempty"`
	Properties     map[string]ParamSpec         `json:"properties,omitempty"`
	UIControl      string                       `json:"ui_control,omitempty"`
	Example        any                          `json:"example,omitempty"`
	EnumOpen       bool                         `json:"enum_open,omitempty"`
	MinPixels      *int64                       `json:"min_pixels,omitempty"`
	MaxPixels      *int64                       `json:"max_pixels,omitempty"`
	MaxAspectRatio *float64                     `json:"max_aspect_ratio,omitempty"`
	MinSidePixels  *int64                       `json:"min_side_pixels,omitempty"`
	MaxSidePixels  *int64                       `json:"max_side_pixels,omitempty"`
}

// paramNameRe 限制参数名，因为它要拼进 SQL 路径。
// 允许的名字来自白名单或管理员填的 JSON key，但仍然必须校验 ——
// 拼进 SQL 的东西不能信任来源。
var paramNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func observationDays(days int) int {
	if days <= 0 || days > 90 {
		return 7
	}
	return days
}

// Observations 汇总某个模型近 days 天的参数分布。
//
// 数据源是 model.LOG_DB（线上为 ClickHouse），不新建表：
// logs.other 里的 admin_info.param_snapshot 就是 MCP 协议层写入的快照，
// 只读它。查询必须带 model_name 与时间范围 —— CH 靠分区裁剪，漏了范围会扫全表。
func Observations(p ModelProfile, days int) ([]ParamStat, error) {
	return observations(context.Background(), p, days)
}

func observations(ctx context.Context, p ModelProfile, days int) ([]ParamStat, error) {
	if model.LOG_DB == nil {
		return nil, userErrf("日志库未初始化，观察与巡检暂不可用")
	}
	days = observationDays(days)
	since := time.Now().AddDate(0, 0, -days).Unix()

	names := make([]string, 0, 8)
	for _, name := range ParamNames(p) {
		// 参数名要拼进 JSON 路径，来源不可信就必须校验。
		if paramNameRe.MatchString(name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	ctx, cancel := model.HeavyLogRead(ctx)
	defer cancel()
	out, err := queryParams(model.LOG_DB.WithContext(ctx), p.ModelId, names, since)
	if err != nil {
		return nil, err
	}
	sortStats(out)
	return out, nil
}

// queryParams 取出所有声明参数的取值分布。
//
// 每个参数一条 SQL 会把同一段日志扫 N 遍（N = 声明参数个数）。线上 ClickHouse
// 用 ARRAY JOIN 一次展开全部键；SQLite 本来就在应用层解析，顺手一起计数；
// MySQL 低版本没有 JSON_TABLE，只能按参数逐条查 —— 参数个数是个位数，可接受。
func queryParams(db *gorm.DB, modelId string, names []string, since int64) ([]ParamStat, error) {
	switch {
	case db.Dialector.Name() == "sqlite" || db.Dialector.Name() == "postgres":
		return queryParamsStream(db, modelId, names, since)
	case common.UsingLogDatabase(common.DatabaseTypeClickHouse):
		return queryParamsClickHouse(db, modelId, names, since)
	default:
		return queryParamsMySQL(db, modelId, names, since)
	}
}

// queryParamsClickHouse 用一条 SQL 展开全部参数。
// FINAL 在聚合前折叠日志写入器的重放副本，避免后台合并前重复计数。
//
// 分组口径与逐参数查询完全一致：2026-11-12 拿线上 flux-3-image 的 7 天数据
// 逐行比对过，10 行结果一字不差。压缩的只是扫描次数，不是统计规则。
func queryParamsClickHouse(db *gorm.DB, modelId string, names []string, since int64) ([]ParamStat, error) {
	const sql = `
		SELECT param,
		       JSONExtractString(snap, param) AS value,
		       countIf(type IN (?, ?)) AS ok,
		       countIf(type = ? AND blamed = param) AS fail
		FROM (
		    SELECT type,
		           JSONExtractRaw(other, 'admin_info', 'param_snapshot') AS snap,
		           JSONExtractString(other, 'admin_info', 'failed_param') AS blamed
		    FROM logs FINAL
		    WHERE model_name = ? AND created_at >= ? AND type IN (?, ?, ?)
		)
		ARRAY JOIN arrayFilter(k -> k IN ?, JSONExtractKeys(snap)) AS param
		GROUP BY param, value`
	rows := make([]ParamStat, 0, 16)
	if err := db.Raw(sql, logTypeConsume, logTypeMCPObservation, logTypeError, modelId, since, logTypeConsume, logTypeMCPObservation, logTypeError, names).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return cleanStats(rows, names), nil
}

// queryParamsMySQL 按参数逐条查。
//
// 一条 SQL 展开 JSON 键需要 JSON_TABLE（MySQL 8.0+），低版本没有；
// 参数个数是个位数，多扫几次换兼容性，值得。
func queryParamsMySQL(db *gorm.DB, modelId string, names []string, since int64) ([]ParamStat, error) {
	out := make([]ParamStat, 0, 16)
	for _, name := range names {
		sql := fmt.Sprintf(`
			SELECT '%s' AS param, JSON_UNQUOTE(JSON_EXTRACT(other, '$.admin_info.param_snapshot.%s')) AS value,
			       SUM(type IN (?, ?)) AS ok,
			       SUM(type = ? AND
			           JSON_UNQUOTE(JSON_EXTRACT(other, '$.admin_info.failed_param')) = '%s') AS fail
			FROM logs
			WHERE model_name = ? AND created_at >= ?
			  AND type IN (?, ?, ?) AND other IS NOT NULL AND other <> '' AND JSON_VALID(other)
			GROUP BY value`, name, name, name)
		rows := make([]ParamStat, 0, 8)
		if err := db.Raw(sql, logTypeConsume, logTypeMCPObservation, logTypeError, modelId, since, logTypeConsume, logTypeMCPObservation, logTypeError).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("查询参数 %s 失败: %w", name, err)
		}
		out = append(out, cleanStats(rows, []string{name})...)
	}
	return out, nil
}

// PostgreSQL 的历史 other 可能包含非法 JSON，逐行解码，避免整列强转失败。
func queryParamsStream(db *gorm.DB, modelId string, names []string, since int64) ([]ParamStat, error) {
	q := db.Table("logs").Select("COALESCE(other,''), type").Where("model_name = ? AND created_at >= ? AND type IN ?", modelId, since, []int{logTypeConsume, logTypeMCPObservation, logTypeError})
	if db.Dialector.Name() == "sqlite" {
		q = q.Order("id DESC").Limit(20000)
	}
	rows, err := q.Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]map[string]*ParamStat, len(names))
	for rows.Next() {
		var other string
		var typ int
		if err := rows.Scan(&other, &typ); err != nil {
			return nil, err
		}
		snap, blamed := snapshotOf(other)
		if len(snap) == 0 {
			continue
		}
		for _, name := range names {
			v := snap[name]
			if v == "" || v == "null" || typ == logTypeError && blamed != name {
				continue
			}
			per := counts[name]
			if per == nil {
				per = make(map[string]*ParamStat, 4)
				counts[name] = per
			}
			st := per[v]
			if st == nil {
				st = &ParamStat{Param: name, Value: v}
				per[v] = st
			}
			if typ == logTypeError {
				st.Fail++
			} else {
				st.OK++
			}
		}
	}

	out := make([]ParamStat, 0, 16)
	for _, per := range counts {
		for _, st := range per {
			out = append(out, *st)
		}
	}
	return out, rows.Err()
}

// cleanStats 只保留声明过的参数，并丢掉「这次没传」的空值。
func cleanStats(rows []ParamStat, names []string) []ParamStat {
	allowed := make(map[string]bool, len(names))
	for _, n := range names {
		allowed[n] = true
	}
	out := rows[:0]
	for _, r := range rows {
		if !allowed[r.Param] || r.OK+r.Fail == 0 {
			continue
		}
		v := strings.TrimSpace(r.Value)
		// 空值与字符串 "null" 都是「这次调用没传该参数」，不是一种取值。
		if v == "" || v == "null" {
			continue
		}
		r.Value = v
		out = append(out, r)
	}
	return out
}

// snapshotOf 解析一次 other，给出参数快照与该次失败的归因参数。
//
// 归因由写入侧算好（failed_param），这里不重复判断：读取侧再猜一遍，
// 三套方言就会各有一套结论，而线上误报正是这么来的。
//
// SQLite 路径要按行遍历所有参数，逐参数再 Unmarshal 一遍纯属浪费；
// 结构对不上就返回空，调用方按「这条日志没有快照」处理。
func snapshotOf(other string) (map[string]string, string) {
	if strings.TrimSpace(other) == "" {
		return nil, ""
	}
	var doc struct {
		AdminInfo struct {
			ParamSnapshot map[string]any `json:"param_snapshot"`
			FailedParam   string         `json:"failed_param"`
		} `json:"admin_info"`
	}
	if err := common.UnmarshalJsonStr(other, &doc); err != nil {
		return nil, ""
	}
	vals := make(map[string]string, len(doc.AdminInfo.ParamSnapshot))
	for k, v := range doc.AdminInfo.ParamSnapshot {
		if v != nil {
			vals[k] = strings.TrimSpace(fmt.Sprint(v))
		}
	}
	return vals, doc.AdminInfo.FailedParam
}

// mentionsParam 判断错误文本里是否把这个参数当成独立标识符提到。
//
// 必须按词边界匹配：n 这种单字母参数用子串匹配会在 "insufficient"、
// "/images/generations" 里到处命中，等于没有过滤。
//
// 不用正则：这段每个样本的每个参数都要跑一次，编译开销没必要。
func mentionsParam(errText, name string) bool {
	if name == "" {
		return false
	}
	text := strings.ToLower(errText)
	needle := strings.ToLower(name)
	for offset := 0; offset <= len(text)-len(needle); {
		i := strings.Index(text[offset:], needle)
		if i < 0 {
			return false
		}
		start := offset + i
		end := start + len(needle)
		if !isWordByte(text, start-1) && !isWordByte(text, end) {
			return true
		}
		offset = start + 1
	}
	return false
}

// isWordByte 判断下标处是否属于 ASCII 标识符字符。越界视为边界。
func isWordByte(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	c := s[i]
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')
}

// snapshotError 取日志里的 upstream_error 原文。
func snapshotError(other string) string {
	if strings.TrimSpace(other) == "" {
		return ""
	}
	var doc struct {
		AdminInfo struct {
			UpstreamError string `json:"upstream_error"`
		} `json:"admin_info"`
	}
	if err := common.UnmarshalJsonStr(other, &doc); err != nil {
		return ""
	}
	return doc.AdminInfo.UpstreamError
}

// 日志类型值与 model.LogTypeConsume / model.LogTypeError 对齐。
const (
	logTypeConsume = 2
	logTypeError   = 5
)

func sortStats(stats []ParamStat) {
	sort.SliceStable(stats, func(i, j int) bool {
		if stats[i].Param != stats[j].Param {
			return stats[i].Param < stats[j].Param
		}
		a, aok := asFloat(stats[i].Value)
		b, bok := asFloat(stats[j].Value)
		if aok && bok && a != b {
			return a < b
		}
		if aok != bok {
			return aok
		}
		return stats[i].Value < stats[j].Value
	})
}

func asFloat(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v, err == nil
}

// ParseSpecs 解析模型声明的参数约束。解析失败按「未声明」处理，
// 不阻断查询 —— 声明错是保存时要拦的事，不该让面板整页打不开。
func ParseSpecs(raw string) map[string]ParamSpec {
	out := map[string]ParamSpec{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var m map[string]ParamSpec
	if err := common.UnmarshalJsonStr(raw, &m); err != nil {
		return out
	}
	return m
}

// AuditLevel 表示巡检结论的严重度。
type AuditLevel string

const (
	AuditConflict AuditLevel = "conflict" // 声明与观察矛盾，需要人裁决
	AuditPending  AuditLevel = "pending"  // 观察到但未声明，可以定为约束
	AuditUnprobed AuditLevel = "unprobed" // 有声明但无样本，只有文档依据
	AuditOK       AuditLevel = "ok"
)

// AuditSuggestion 是一条可以直接写回能力声明的建议。
//
// 只在「观察到了明确边界」时给出：数值参数给 max，字符串参数给 enum。
// 其余情况一律 nil —— 巡检是让人裁决，不是替人猜；猜错会把本来能用的值挡掉。
type AuditSuggestion struct {
	Param string   `json:"param"`
	Max   *float64 `json:"max,omitempty"`
	Enum  []string `json:"enum,omitempty"`
}

// AuditIssue 是一条巡检结论。
type AuditIssue struct {
	Level      AuditLevel       `json:"level"`
	Title      string           `json:"title"`
	Object     string           `json:"object"`
	Detail     string           `json:"detail"`
	Suggestion *AuditSuggestion `json:"suggestion,omitempty"`
}

// Audit 对比「声明」与「观察」，产出需要人裁决的条目。
//
// 只报不确定的东西：一致的不列，避免巡检变成一张永远全绿的表 ——
// 全绿的表没人看第二次。
func Audit(p ModelProfile, stats []ParamStat) []AuditIssue {
	issues := make([]AuditIssue, 0, 8)
	specs := ParseSpecs(p.Parameters)

	byParam := map[string][]ParamStat{}
	for _, s := range stats {
		byParam[s.Param] = append(byParam[s.Param], s)
	}

	names := make([]string, 0, len(specs)+len(byParam))
	seen := map[string]bool{}
	for k := range specs {
		if !seen[k] {
			seen[k] = true
			names = append(names, k)
		}
	}
	for k := range byParam {
		if !seen[k] {
			seen[k] = true
			names = append(names, k)
		}
	}
	sort.Strings(names)

	for _, name := range names {
		spec, declared := specs[name]
		// 参考图上限不是 parameters 里的一个参数，而是 ModelProfile.MaxRefImages。
		// 不在这里对齐的话，巡检会把它当成「未声明的参数」，
		// 对着一个明明声明过上上限的模型报「观察到未声明的边界，建议定为上限 N」。
		if name == "reference_images" && p.MaxRefImages != nil {
			max := float64(*p.MaxRefImages)
			spec = ParamSpec{Max: &max}
			declared = true
		}
		rows := byParam[name]

		if len(rows) == 0 {
			if declared {
				issues = append(issues, AuditIssue{
					Level:  AuditUnprobed,
					Title:  "参数从未探测",
					Object: p.ModelId + " · " + name,
					Detail: "有声明但近 7 天无调用样本，目前只有文档依据",
				})
			}
			continue
		}

		// 声明了上限，却有不超过上限的值被上游拒绝 —— 这是声明错了。
		if declared && spec.Max != nil {
			var rejected []string
			var maxOK float64
			var hasOK bool
			for _, r := range rows {
				v, ok := asFloat(r.Value)
				if !ok {
					continue
				}
				if r.Fail > 0 && v <= *spec.Max {
					rejected = append(rejected, r.Value)
				}
				if r.OK > 0 && (!hasOK || v > maxOK) {
					maxOK, hasOK = v, true
				}
			}
			if len(rejected) > 0 {
				detail := fmt.Sprintf("声明上限 %g，但 %s 被拒过 %s；成功过 %s",
					*spec.Max, strings.Join(rejected, " / "), describeRejects(rows, rejected), describeMaxOK(rows))
				issues = append(issues, AuditIssue{
					Level:  AuditConflict,
					Title:  "声明与观察不一致",
					Object: p.ModelId + " · " + name,
					Detail: detail,
				})
				continue
			}
			if hasOK && maxOK < *spec.Max {
				issues = append(issues, AuditIssue{
					Level:  AuditPending,
					Title:  "上限可能偏大",
					Object: p.ModelId + " · " + name,
					Detail: fmt.Sprintf("声明上限 %g，但观察到最大成功值只有 %g，建议核实", *spec.Max, maxOK),
				})
				continue
			}
		}

		// 没声明上限，但观察到被拒 —— 说明上游有边界，值得固化。
		// 没声明也没被拒 —— 不报，属于「未声明即不拦截」的正常状态。
		if !declared {
			var rejected []string
			for _, r := range rows {
				if r.Fail > 0 {
					rejected = append(rejected, r.Value)
				}
			}
			if len(rejected) > 0 {
				issues = append(issues, AuditIssue{
					Level:      AuditPending,
					Title:      "观察到未声明的边界",
					Object:     p.ModelId + " · " + name,
					Detail:     fmt.Sprintf("%s 被拒，建议定为上限 %s", strings.Join(rejected, " / "), suggestMax(rows)),
					Suggestion: suggestForParam(name, rows, rejected),
				})
			}
		}
	}
	return issues
}

func describeRejects(rows []ParamStat, values []string) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		for _, r := range rows {
			if r.Value == v {
				parts = append(parts, fmt.Sprintf("%s（%d 次）", v, r.Fail))
			}
		}
	}
	return strings.Join(parts, "、")
}

func describeMaxOK(rows []ParamStat) string {
	best := 0.0
	found := false
	for _, r := range rows {
		if r.OK == 0 {
			continue
		}
		if v, ok := asFloat(r.Value); ok && (!found || v > best) {
			best, found = v, true
		}
	}
	if !found {
		return "无"
	}
	return strconv.FormatFloat(best, 'f', -1, 64)
}

// suggestForParam 把「被拒过的取值」翻译成一条可写回的约束。
//
// 数值参数：最小被拒值减一当上限。字符串参数：成功过的取值收成枚举 ——
// 只留成功值等于「把已知会被拒的值排除掉」，比拍一个上限更贴近事实。
// 两者都拿不到（例如所有样本都被拒）就返回 nil：信息不足以定约束，
// 硬写一条只会把还没试过的合法值一起挡掉。
func suggestForParam(name string, rows []ParamStat, rejected []string) *AuditSuggestion {
	minRejected, numeric := 0.0, true
	for _, v := range rejected {
		f, ok := asFloat(v)
		if !ok {
			numeric = false
			break
		}
		if minRejected == 0 || f < minRejected {
			minRejected = f
		}
	}
	if numeric && minRejected > 0 {
		max := minRejected - 1
		return &AuditSuggestion{Param: name, Max: &max}
	}
	okValues := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.OK > 0 {
			okValues = append(okValues, r.Value)
		}
	}
	if len(okValues) > 0 {
		return &AuditSuggestion{Param: name, Enum: okValues}
	}
	return nil
}

// suggestMax 用「最小被拒值减一」推建议上限。这是保守估计：
// 只保证不会把已知被拒的值当成合法值，不代表上限就是它。
func suggestMax(rows []ParamStat) string {
	minRejected := 0.0
	found := false
	for _, r := range rows {
		if r.Fail == 0 {
			continue
		}
		if v, ok := asFloat(r.Value); ok && (!found || v < minRejected) {
			minRejected, found = v, true
		}
	}
	if !found {
		return "待核实"
	}
	return strconv.FormatFloat(minRejected-1, 'f', -1, 64)
}

// ModelCard 是给 agent 看的能力摘要。它不是新的事实来源，
// 而是把声明与观察拼成一句话 —— 少了它，agent 只能靠模型 ID 猜差别。
func ModelCard(p ModelProfile) map[string]any {
	return viewFromProfile(p).card()
}
