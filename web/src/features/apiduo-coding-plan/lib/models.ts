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

import type { CodingPlanModelDetail } from '../types'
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

/** 落地页模型展示区默认折叠时最多直接展示的卡片数（两列 × 三行）。 */
export const MODEL_SHOWCASE_PREVIEW_LIMIT = 6

/** 模型展示分类（与模型卡片页签顺序一致）：语言 / 向量化 / 视觉 / 语音。 */
export type CodingPlanModelCategory =
  | 'language'
  | 'embedding'
  | 'vision'
  | 'speech'

export const MODEL_CATEGORY_ORDER: CodingPlanModelCategory[] = [
  'language',
  'embedding',
  'vision',
  'speech',
]

function includesAny(values: string[], needles: string[]): boolean {
  return values.some((value) =>
    needles.some((needle) => value.includes(needle))
  )
}

/**
 * 按模型元数据（模态 / 能力）归类模型，缺元数据默认归语言模型。
 * 只用于落地页模型卡片页签分组，不影响准入与计费。
 */
export function modelCategoryOf(
  name: string,
  detail?: CodingPlanModelDetail | null
): CodingPlanModelCategory {
  const lower = name.trim().toLowerCase()
  const caps = (detail?.capabilities ?? []).map((item) =>
    item.trim().toLowerCase()
  )
  const modalities = [
    ...(detail?.input_modalities ?? []),
    ...(detail?.output_modalities ?? []),
  ].map((item) => item.trim().toLowerCase())
  if (
    includesAny(caps, ['speech', 'tts', 'asr', 'transcription', 'audio']) ||
    includesAny(modalities, ['audio', 'speech']) ||
    /(?:^|[-_.])(?:tts|asr|whisper|speech|audio)(?:[-_.]|$)/.test(lower)
  ) {
    return 'speech'
  }
  if (
    includesAny(caps, ['embed', 'rerank']) ||
    /(?:^|[-_.])(?:embed|embedding|rerank|bge|m3e)(?:[-_.]|$)/.test(lower)
  ) {
    return 'embedding'
  }
  if (
    includesAny(caps, ['vision', 'image']) ||
    includesAny(modalities, ['image', 'vision']) ||
    /(?:^|[-_.])(?:vision|vl)(?:[-_.]|$)/.test(lower)
  ) {
    return 'vision'
  }
  return 'language'
}

/** 去重并保持顺序的模型名列表（过滤空白）。 */
export function uniqueModels(names: readonly string[]): string[] {
  const seen = new Set<string>()
  const result: string[] = []
  for (const raw of names) {
    const name = raw.trim()
    if (!name || seen.has(name)) continue
    seen.add(name)
    result.push(name)
  }
  return result
}
