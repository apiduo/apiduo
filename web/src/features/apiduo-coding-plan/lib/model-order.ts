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

/** 自定义模型展示顺序的条数与单条长度上限（与后端 NormalizeCodingPlanModelOrder 同口径）。 */
export const MAX_MODEL_ORDER = 200
export const MAX_MODEL_ORDER_LENGTH = 128

/** 解析自定义模型展示顺序文本：每行一个模型名，去空、转小写、去重并保持顺序。 */
export function parseModelOrder(text: string): string[] {
  const result: string[] = []
  const seen = new Set<string>()
  for (const line of text.split(/\r?\n/)) {
    const name = line.trim().toLowerCase()
    if (!name || seen.has(name)) continue
    seen.add(name)
    result.push(name)
  }
  return result
}

/** 校验模型展示顺序；返回错误文案（同时是 i18n key 与后端错误文案），通过返回 null。 */
export function validateModelOrder(order: readonly string[]): string | null {
  if (order.length > MAX_MODEL_ORDER) {
    return 'At most 200 models can be ordered'
  }
  for (const name of order) {
    if (name.includes('*') || /\s/.test(name)) {
      return 'Model name cannot contain "*" or spaces'
    }
    if ([...name].length > MAX_MODEL_ORDER_LENGTH) {
      return 'Model name must be 128 characters or fewer'
    }
  }
  return null
}

/**
 * 按自定义优先列表重排目录：列表内命中的模型按列表顺序置前（名称大小写不敏感），
 * 其余模型保持目录原有顺序排在后面。
 */
export function effectiveModelOrder(
  catalog: readonly string[],
  customOrder: readonly string[]
): string[] {
  const byName = new Map(catalog.map((name) => [name.toLowerCase(), name]))
  const listed: string[] = []
  const seen = new Set<string>()
  for (const raw of customOrder) {
    const key = raw.trim().toLowerCase()
    const hit = byName.get(key)
    if (!hit || seen.has(key)) continue
    seen.add(key)
    listed.push(hit)
  }
  return [...listed, ...catalog.filter((name) => !seen.has(name.toLowerCase()))]
}
