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

/**
 * 首月特价 SKU 合并展示。
 *
 * 运营做法：新建一条独立计划（例：`Standard 10x 首月特价`），权益与基础档完全一致、
 * 价格更低，按标题后缀约定（`<基础档标题> 首月特价`）关联到基础档。
 * 前端不把促销 SKU 渲染成第二张卡（权益行完全重复），而是合并成基础档卡上的
 * 「首月特价」价格与角标；购买时仍然下单促销 SKU。
 *
 * 仅当：标题后缀匹配、权益字段完全一致、促销价严格更低、且促销 SKU 仍可购买时合并；
 * 任一不满足则促销 SKU 独立成卡，避免把错的计划挂到基础档上。
 */
export const FIRST_MONTH_PROMO_SUFFIX = ' 首月特价'

type PlanOfferShape = {
  id: number
  title: string
  price_amount: number
  total_amount: number
  coding_window_5h_quota: number
  coding_window_week_quota: number
  coding_concurrency_limit: number
  coding_token_limit: number
  coding_reset_limit: number
  coding_protocols: string[]
  coding_model_prefixes: string[]
  /** 控制台公开视图带限购字段；落地页匿名目录不带，缺省视为可购买。 */
  max_purchase_per_user?: number
  purchased_count?: number
}

export type CodingPlanOfferGroup<T> = {
  base: T
  /** 合并到该档位展示的首月特价 SKU（购买时用它下单）；限购用尽后为 undefined。 */
  promo?: T
  /** 匹配到的首月特价 SKU，不论是否还能购买：用于识别「当前订阅买的是这档的首月特价」。 */
  promoPlan?: T
}

/** 从促销标题还原基础档标题；不是促销标题返回 null。 */
export function promoBaseTitle(title: string): string | null {
  const trimmed = title.trim()
  if (!trimmed.endsWith(FIRST_MONTH_PROMO_SUFFIX)) return null
  const base = trimmed.slice(0, -FIRST_MONTH_PROMO_SUFFIX.length).trim()
  return base || null
}

function sameBenefits<T extends PlanOfferShape>(a: T, b: T): boolean {
  return (
    a.total_amount === b.total_amount &&
    a.coding_window_5h_quota === b.coding_window_5h_quota &&
    a.coding_window_week_quota === b.coding_window_week_quota &&
    a.coding_concurrency_limit === b.coding_concurrency_limit &&
    a.coding_token_limit === b.coding_token_limit &&
    a.coding_reset_limit === b.coding_reset_limit &&
    a.coding_protocols.join('|') === b.coding_protocols.join('|') &&
    a.coding_model_prefixes.join('|') === b.coding_model_prefixes.join('|')
  )
}

function isPurchasable(plan: {
  max_purchase_per_user?: number
  purchased_count?: number
}): boolean {
  const max = plan.max_purchase_per_user ?? 0
  if (max <= 0) return true
  return (plan.purchased_count ?? 0) < max
}

export function groupCodingPlanOffers<T extends PlanOfferShape>(
  plans: readonly T[]
): CodingPlanOfferGroup<T>[] {
  const promoForBase = new Map<number, T>()
  const promoPlanForBase = new Map<number, T>()
  const hiddenPromoIds = new Set<number>()
  for (const base of plans) {
    if (promoBaseTitle(base.title) !== null) continue
    const promo = plans.find(
      (candidate) =>
        promoBaseTitle(candidate.title) === base.title.trim() &&
        sameBenefits(candidate, base) &&
        candidate.price_amount < base.price_amount
    )
    if (!promo) continue
    hiddenPromoIds.add(promo.id)
    promoPlanForBase.set(base.id, promo)
    // 促销已购满（限购用尽）时不再挂到卡上，但也不把它当独立档位再展示一次。
    if (isPurchasable(promo)) promoForBase.set(base.id, promo)
  }
  return plans
    .filter((plan) => !hiddenPromoIds.has(plan.id))
    .map((base) => ({
      base,
      promo: promoForBase.get(base.id),
      promoPlan: promoPlanForBase.get(base.id),
    }))
}
