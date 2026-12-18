/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { modelCoveredByPrefixes, parseModelPrefixes } from './draft'

export type ModelScopeState = {
  prefixes: string[]
  matched: string[]
  addable: string[]
}

export function mergeModelPrefixes(
  common: readonly string[],
  extra: readonly string[]
) {
  return parseModelPrefixes([...common, ...extra].join('\n'))
}

export function resolveModelScope(
  catalog: readonly string[],
  prefixes: readonly string[]
): ModelScopeState {
  const normalized = parseModelPrefixes(prefixes.join('\n'))
  const matched: string[] = [],
    addable: string[] = []
  for (const name of catalog) {
    if (modelCoveredByPrefixes(normalized, name)) matched.push(name)
    else addable.push(name)
  }
  return { prefixes: normalized, matched, addable }
}

/**
 * 模型名能否表示为单条精确前缀：不能含空白/逗号/分号（会被 parseModelPrefixes 拆成多条），
 * 也不能以 * 结尾（会被当成通配规则）。无法表示的名字不能直接加进前缀文本。
 */
export function isExactPrefixModel(model: string): boolean {
  const normalized = model.trim().toLowerCase()
  if (!normalized || normalized.endsWith('*')) return false
  const parsed = parseModelPrefixes(normalized)
  return parsed.length === 1 && parsed[0] === normalized
}

export function addModelToPrefixes(text: string, model: string) {
  const prefixes = parseModelPrefixes(text)
  if (!isExactPrefixModel(model)) return prefixes.join('\n')
  const normalized = model.trim().toLowerCase()
  if (!modelCoveredByPrefixes(prefixes, normalized)) {
    prefixes.push(normalized)
  }
  return prefixes.join('\n')
}

/**
 * 移除目录模型：精确名直接删；覆盖它的通配前缀展开成其余命中模型的精确名
 * （已被其他保留规则覆盖的不再展开，避免产生冗余规则）。
 * 若有需要展开的模型名无法表示为精确前缀，则原样返回，宁可不动也不静默改变授权范围。
 */
export function removeModelFromPrefixes(
  text: string,
  catalog: readonly string[],
  model: string
) {
  const original = parseModelPrefixes(text)
  const target = model.trim().toLowerCase()
  const kept: string[] = []
  const wildcardPrefixes: string[] = []
  for (const prefix of original) {
    if (prefix === target) continue
    if (modelCoveredByPrefixes([prefix], target)) wildcardPrefixes.push(prefix)
    else kept.push(prefix)
  }
  const expansions: string[] = []
  for (const prefix of wildcardPrefixes) {
    for (const name of catalog) {
      const normalized = name.trim().toLowerCase()
      if (normalized === target) continue
      if (!modelCoveredByPrefixes([prefix], name)) continue
      if (modelCoveredByPrefixes(kept, name)) continue
      if (modelCoveredByPrefixes(expansions, name)) continue
      if (!isExactPrefixModel(name)) return original.join('\n')
      expansions.push(normalized)
    }
  }
  return parseModelPrefixes([...kept, ...expansions].join('\n')).join('\n')
}

export type ModelSelection = 'common' | 'extra' | 'none'
export function modelSelections(
  catalog: readonly string[],
  commonPrefixes: readonly string[],
  extraPrefixes: readonly string[]
): Array<{ name: string; selection: ModelSelection }> {
  const common = parseModelPrefixes(commonPrefixes.join('\n'))
  const extra = parseModelPrefixes(extraPrefixes.join('\n'))
  return catalog.map((name) => {
    if (modelCoveredByPrefixes(common, name)) {
      return { name, selection: 'common' }
    }
    return {
      name,
      selection: modelCoveredByPrefixes(extra, name) ? 'extra' : 'none',
    }
  })
}
