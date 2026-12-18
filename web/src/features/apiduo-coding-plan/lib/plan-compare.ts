/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

/**
 * 落地页「套餐对比」派生：入门价锚点、相邻档位的模型继承关系与模型 × 套餐矩阵。
 *
 * 全部从公开目录数据计算，不依赖档位名或排序约定：
 * - 只在单月（duration_unit=month、duration_value=1）套餐之间做价格与额度比较，
 *   混合周期时宁可隐藏比较也不把年价当天价；
 * - 模型列表回退成前缀白名单时按通配语义判断包含关系，无法确认时返回 false；
 * - 数据异常（非正、非有限、空列表）一律返回 null / false。
 */
import { modelCoveredByPrefixes } from './draft'
import { planDisplayModels } from './models'
import { promoBaseTitle } from './promo'

type PlanShape = {
  id: number
  title: string
  coding_models?: string[] | null
  coding_model_prefixes?: string[] | null
}

export type PlanDurationShape = {
  duration_unit?: string | null
  duration_value?: number | null
}

/** 与 formatCodingPlanDuration 的缺省口径一致：缺省按 1 个月。 */
export function isMonthlyPlan(plan: PlanDurationShape): boolean {
  const unit = plan.duration_unit || 'month'
  const value = plan.duration_value || 1
  return unit === 'month' && value === 1
}

/**
 * 按基础档标价从低到高排列单月套餐（同价保持展示顺序）。
 * 展示顺序由运营 sort_order 决定，不代表档位高低 —— 入门档与「相邻更低档」
 * 必须按标价排序后取，不能假定首张卡就是最低档。
 */
export function rankMonthlyOffersByPrice<
  T extends { price_amount: number } & PlanDurationShape,
>(groups: readonly { base: T; promo?: T }[]): T[] {
  return groups
    .map((group, index) => ({ base: group.base, index }))
    .filter(({ base }) => isMonthlyPlan(base))
    .sort(
      (a, b) => a.base.price_amount - b.base.price_amount || a.index - b.index
    )
    .map(({ base }) => base)
}

export type EntryOfferAnchor = {
  /** 单月在售档位里的最低实际售价（首月特价优先）。 */
  priceAmount: number
  /** 最低价来自首月特价时的原价（用于划线）；否则为 null。 */
  originalPriceAmount: number | null
  /** 最低价是首月特价（合并促销 SKU 或独立的「… 首月特价」档位）。 */
  isFirstMonthOffer: boolean
}

/**
 * 落地页入门价锚点：取所有单月档位里最低的实际售价（有首月特价时按特价算），
 * 并回带该档原价与「是否首月特价」标记；没有有效单月价格返回 null。
 */
export function pickEntryOfferAnchor<
  T extends { price_amount: number; title?: string } & PlanDurationShape,
>(groups: readonly { base: T; promo?: T }[]): EntryOfferAnchor | null {
  let anchor: EntryOfferAnchor | null = null
  for (const group of groups) {
    const offer = group.promo ?? group.base
    if (!isMonthlyPlan(group.base) || !isMonthlyPlan(offer)) continue
    const price = offer.price_amount
    if (!Number.isFinite(price) || price <= 0) continue
    if (anchor === null || price < anchor.priceAmount) {
      const standalonePromo =
        typeof group.base.title === 'string' &&
        promoBaseTitle(group.base.title) !== null
      anchor = {
        priceAmount: price,
        originalPriceAmount: group.promo ? group.base.price_amount : null,
        isFirstMonthOffer: Boolean(group.promo) || standalonePromo,
      }
    }
  }
  return anchor
}

/**
 * 相对入门档的月额度倍数（月额度 ÷ 入门档月额度）。仅单月套餐可比较；
 * 不足 1.05 倍、非正或非有限值返回 null —— 不展示没有信息量的「1×」。
 */
export function planQuotaMultiple(
  plan: { total_amount: number } & PlanDurationShape,
  entry: ({ total_amount: number } & PlanDurationShape) | null | undefined
): number | null {
  if (!entry) return null
  if (!isMonthlyPlan(plan) || !isMonthlyPlan(entry)) return null
  if (!Number.isFinite(plan.total_amount) || plan.total_amount <= 0) return null
  if (!Number.isFinite(entry.total_amount) || entry.total_amount <= 0) {
    return null
  }
  const multiple = plan.total_amount / entry.total_amount
  if (!Number.isFinite(multiple) || multiple < 1.05) return null
  return multiple
}

/** 月额度倍数文案：100 及以上取整，其余保留至多两位小数并去掉尾零（2.25 / 4 / 12.5）。 */
export function formatQuotaMultiple(multiple: number): string {
  if (!Number.isFinite(multiple) || multiple <= 0) return ''
  if (multiple >= 100) return String(Math.round(multiple))
  return String(Math.round(multiple * 100) / 100)
}

/**
 * 模型清单里的条目是不是白名单通配规则（仅末尾 `*` 且长度大于 1 视为规则，
 * 如 `qwen3*`）。仅当后端没解析出具体模型名、前端回退到前缀时出现。
 */
export function isModelRule(token: string): boolean {
  const normalized = token.trim().toLowerCase()
  return normalized.endsWith('*') && normalized.length > 1
}

/** 规则 cover 是否覆盖规则 target：只有裸通配后缀能判定（`qwen*` 覆盖 `qwen3*`）。 */
function ruleCoversRule(cover: string, target: string): boolean {
  const a = cover.trim().toLowerCase()
  const b = target.trim().toLowerCase()
  if (!isModelRule(a) || !isModelRule(b)) return false
  return b.slice(0, -1).startsWith(a.slice(0, -1))
}

/**
 * 套餐的展示条目（具体模型名或回退规则）是否包含 token：
 * - 同串直接命中；
 * - token 是规则：套餐里必须有覆盖它的更宽规则（具体模型列表无法证明「全部」）；
 * - token 是具体模型：套餐里的规则按后端通配口径匹配。
 */
export function planIncludesToken(
  planModels: readonly string[],
  token: string
): boolean {
  if (planModels.includes(token)) return true
  if (isModelRule(token)) {
    return planModels.some(
      (model) => isModelRule(model) && ruleCoversRule(model, token)
    )
  }
  return planModels.some(
    (model) => isModelRule(model) && modelCoveredByPrefixes([model], token)
  )
}

/**
 * 低档位展示的条目是否全部被当前档位覆盖。任一方列表为空返回 false，
 * 避免把「未配置」误判成「包含全部」。
 */
export function planCoversModels(plan: PlanShape, lower: PlanShape): boolean {
  const mine = planDisplayModels(plan)
  const lowerModels = planDisplayModels(lower)
  if (mine.length === 0 || lowerModels.length === 0) return false
  return lowerModels.every((token) => planIncludesToken(mine, token))
}

export type CodingPlanModelMatrix = {
  columns: { id: number; title: string }[]
  rows: { model: string; planIds: number[] }[]
}

/**
 * 模型 × 套餐矩阵：行是各套餐展示条目并集（按套餐顺序首次出现排序、
 * 保持目录族聚拢），列顺序与套餐展示顺序一致；包含判定走 planIncludesToken，
 * 前缀回退与具体模型混用时也按通配语义判断。
 */
export function buildCodingPlanModelMatrix(
  plans: readonly PlanShape[]
): CodingPlanModelMatrix {
  const columns = plans.map((plan) => ({ id: plan.id, title: plan.title }))
  const perPlan = plans.map((plan) => planDisplayModels(plan))
  const rows: CodingPlanModelMatrix['rows'] = []
  const seen = new Set<string>()
  for (const models of perPlan) {
    for (const model of models) {
      if (seen.has(model)) continue
      seen.add(model)
      const planIds: number[] = []
      perPlan.forEach((otherModels, index) => {
        if (planIncludesToken(otherModels, model)) {
          planIds.push(plans[index].id)
        }
      })
      rows.push({ model, planIds })
    }
  }
  return { columns, rows }
}
