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

import { modelCoveredByPrefixes } from './draft'

/** 落地页套餐卡默认最多直接展示的模型数，超出折叠为「+N」。 */
export const PLAN_MODEL_PREVIEW_LIMIT = 6

/**
 * 套餐展示用的模型名列表：优先后端解析好的具体模型名 `coding_models`，
 * 为空（旧接口 / 站点目录不可用）时回退原始前缀白名单。
 */
export function planDisplayModels(plan: {
  coding_models?: string[] | null
  coding_model_prefixes?: string[] | null
}): string[] {
  const models = (plan.coding_models ?? []).filter(Boolean)
  if (models.length > 0) return models
  return (plan.coding_model_prefixes ?? []).filter(Boolean)
}

/**
 * 套餐卡折叠态的预览模型：每个白名单前缀（模型族）先各取一个代表，
 * 名额有剩余再按目录顺序补齐。避免按字母序截断时整卡只看到同一族模型。
 */
export function planModelPreview(
  plan: {
    coding_models?: string[] | null
    coding_model_prefixes?: string[] | null
  },
  limit: number = PLAN_MODEL_PREVIEW_LIMIT
): string[] {
  const models = planDisplayModels(plan)
  if (models.length <= limit) return models
  const picked: string[] = []
  const seen = new Set<string>()
  const take = (name: string) => {
    if (picked.length >= limit || seen.has(name)) return
    seen.add(name)
    picked.push(name)
  }
  for (const prefix of plan.coding_model_prefixes ?? []) {
    if (picked.length >= limit) break
    const representative = models.find((name) =>
      modelCoveredByPrefixes([prefix], name)
    )
    if (representative) take(representative)
  }
  for (const name of models) {
    if (picked.length >= limit) break
    take(name)
  }
  return picked
}
