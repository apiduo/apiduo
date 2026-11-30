package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

/*
Key 级模型映射：一张「客户名 → 目录名」的私有表。

解析发生在渠道选择与计价之前，目录名仍然是唯一的计费名与路由名，
别名只在入口活一层。设计见 docs/apiduo/key-model-mapping-design.md。

三条不变量，改动这个文件前先确认它们还成立：

  1. 不做多跳：目标必须是真实模型，不能是另一个别名；
  2. 未命中且非透传时拒绝，不按原名放行 —— 拼错一个字母不该悄悄按另一个模型计费；
  3. 账单、用量、报表只认目录名，别名只进日志与回包。
*/

const (
	// MaxModelMappingEntries 与 MaxModelMappingBytes 是硬上限：token 行会被
	// 整表读进缓存，不能当存储用。
	MaxModelMappingEntries = 100
	MaxModelMappingBytes   = 8 * 1024
	// MaxModelMappingNameLength 是键与值的长度上限，与设计稿的正则一致。
	MaxModelMappingNameLength = 64
)

// ErrModelNotMapped 表示严格模式下请求名不在映射表里。
// 调用方应当把它翻译成 400，并在文案里同时给出请求名与映射条数。
var ErrModelNotMapped = errors.New("model is not mapped on this key")

// modelMappingKeyPattern：键必须以字母或数字开头，允许 . _ / -，
// 不允许空格；也不允许 @ 前缀 —— 那是 pkg/endpoint 的合成路由名空间。
var modelMappingKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)

// ParseModelMapping 解析 token.ModelMapping 的 JSON。
//
// 空串返回空表（功能未启用），不报错 —— 老 key 的模型就是这个状态。
func ParseModelMapping(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]string{}, nil
	}
	if len(trimmed) > MaxModelMappingBytes {
		return nil, fmt.Errorf("model mapping exceeds %d bytes", MaxModelMappingBytes)
	}

	var mapping map[string]string
	if err := json.Unmarshal([]byte(trimmed), &mapping); err != nil {
		return nil, fmt.Errorf("invalid model mapping: %w", err)
	}
	if len(mapping) > MaxModelMappingEntries {
		return nil, fmt.Errorf("model mapping has more than %d entries", MaxModelMappingEntries)
	}
	for name, target := range mapping {
		if err := ValidateModelMappingPair(name, target); err != nil {
			return nil, err
		}
	}
	return mapping, nil
}

// ValidateModelMappingPair 校验单条映射的形状。
//
// 只校验「形状」，不校验目标是否存在于目录 —— 那是调用方（有数据库的那层）的事，
// 这里保持纯函数，方便单测。
func ValidateModelMappingPair(name, target string) error {
	if !modelMappingKeyPattern.MatchString(name) {
		return fmt.Errorf("invalid model alias %q: must start with a letter or digit and contain only A-Z a-z 0-9 . _ / -", name)
	}
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("model alias %q has an empty target", name)
	}
	if len(target) > MaxModelMappingNameLength || strings.ContainsAny(target, " \t\r\n") {
		return fmt.Errorf("invalid target %q for alias %q", target, name)
	}
	if name == target {
		// 自指没有意义，而且会让人以为「映射生效了」。
		return fmt.Errorf("model alias %q maps to itself", name)
	}
	return nil
}

// GetModelMappingMap 把这条 key 的映射解析成表。解析失败返回空表：
// 运行时宁可当作「未启用」，也不要因为一行坏 JSON 让整条 key 不可用。
func (token *Token) GetModelMappingMap() map[string]string {
	if token == nil {
		return map[string]string{}
	}
	mapping, err := ParseModelMapping(token.ModelMapping)
	if err != nil {
		return map[string]string{}
	}
	return mapping
}

// ResolveRequestModel 把客户写下的模型名换成目录名。
//
// 返回 (目录名, 是否命中映射, 错误)：
//   - 未启用映射：原样返回，hit=false，err=nil
//   - 命中：目标目录名，hit=true
//   - 未命中 + 透传：原样返回，hit=false
//   - 未命中 + 严格：ErrModelNotMapped
func (token *Token) ResolveRequestModel(requestModel string) (string, bool, error) {
	mapping := token.GetModelMappingMap()
	if len(mapping) == 0 {
		return requestModel, false, nil
	}
	if target, ok := mapping[requestModel]; ok && target != "" {
		return target, true, nil
	}
	if token.ModelMappingPassthrough {
		return requestModel, false, nil
	}
	return "", false, ErrModelNotMapped
}

// ModelMappingCount 返回映射条数，用于错误文案与列表列（「映射 N 条」）。
func (token *Token) ModelMappingCount() int {
	return len(token.GetModelMappingMap())
}

// ValidateModelMappingAgainstCatalog 校验映射的目标是目录里的真实模型。
//
// catalog 来自 GetEnabledModels()：有能力的模型才算「目录里有」。
// allowed 是 key 的白名单（model_limits 开启时传，否则 nil）—— 保存时就拦住
// 「映射到白名单外的模型」，比运行时 403 更早，也更像配置错误而不是权限错误。
//
// 多跳在这里一并拒绝：目标不能是另一个别名。链式映射会把「客户改名」变成
// 一套私有路由语言，排查时无法从日志还原。
func ValidateModelMappingAgainstCatalog(mapping map[string]string, catalog map[string]bool, allowed map[string]bool) error {
	if len(mapping) == 0 {
		return nil
	}
	targets := make(map[string]bool, len(mapping))
	for _, target := range mapping {
		targets[target] = true
	}
	// 多跳先查一遍再查目录：map 遍历无序，混在一起时报错会取决于遍历顺序，
	// 同一份配置两次保存可能收到不同的拒绝原因。
	for alias := range mapping {
		if targets[alias] {
			return fmt.Errorf("model alias %q is used as a mapping target by another entry; chained mappings are not allowed", alias)
		}
	}
	for alias, target := range mapping {
		if !catalog[target] {
			return fmt.Errorf("model alias %q maps to %q, which is not an available model", alias, target)
		}
		if allowed != nil && !allowed[target] {
			return fmt.Errorf("model alias %q maps to %q, which is outside this key's allowed models", alias, target)
		}
	}
	return nil
}
