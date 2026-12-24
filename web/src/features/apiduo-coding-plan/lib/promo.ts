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
  coding_window_short_seconds?: number
  coding_window_long_seconds?: number
  coding_concurrency_limit: number
  coding_token_limit: number
  coding_team_seats?: number
  coding_seat_token_limit?: number
  coding_seat_concurrency_limit?: number
  coding_reset_limit: number
  coding_rpm_limit?: number
  coding_protocols: string[]
  coding_model_prefixes: string[]
  /** 有效期字段：旧夹具或旧接口缺省时按 1 个月、0 自定义秒处理。 */
  duration_unit?: string
  duration_value?: number
  custom_seconds?: number
  /** 控制台公开视图带限购字段；落地页匿名目录不带，缺省视为可购买。 */
  max_purchase_per_user?: number
  purchased_count?: number
  /** 首开计划：本计划账号终身仅可购买 1 次（按本计划历史订阅/成功订单判定）。 */
  first_purchase_only?: boolean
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

/** 逐项比较字符串数组：`join('|')` 会把 ['a','b|c'] 与 ['a','b','c'] 误判为相等。 */
function sameStringList(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false
  return a.every((value, index) => value === b[index])
}

/**
 * 权益等价判定：合并卡把促销 SKU 的权益当作基础档展示，因此有效期、窗口额度与时长、
 * 并发/令牌/重置/频控、协议与模型白名单任一不同都不能合并。
 */
function sameBenefits<T extends PlanOfferShape>(a: T, b: T): boolean {
  return (
    a.total_amount === b.total_amount &&
    a.coding_window_5h_quota === b.coding_window_5h_quota &&
    a.coding_window_week_quota === b.coding_window_week_quota &&
    (a.coding_window_short_seconds ?? 0) ===
      (b.coding_window_short_seconds ?? 0) &&
    (a.coding_window_long_seconds ?? 0) ===
      (b.coding_window_long_seconds ?? 0) &&
    a.coding_concurrency_limit === b.coding_concurrency_limit &&
    a.coding_token_limit === b.coding_token_limit &&
    (a.coding_team_seats ?? 0) === (b.coding_team_seats ?? 0) &&
    (a.coding_seat_token_limit ?? 0) === (b.coding_seat_token_limit ?? 0) &&
    (a.coding_seat_concurrency_limit ?? 0) ===
      (b.coding_seat_concurrency_limit ?? 0) &&
    a.coding_reset_limit === b.coding_reset_limit &&
    (a.coding_rpm_limit ?? 0) === (b.coding_rpm_limit ?? 0) &&
    (a.duration_unit || 'month') === (b.duration_unit || 'month') &&
    (a.duration_value || 1) === (b.duration_value || 1) &&
    (a.custom_seconds ?? 0) === (b.custom_seconds ?? 0) &&
    sameStringList(a.coding_protocols, b.coding_protocols) &&
    sameStringList(a.coding_model_prefixes, b.coding_model_prefixes)
  )
}

type PurchaseLimitShape = {
  max_purchase_per_user?: number
  purchased_count?: number
  first_purchase_only?: boolean
}

/** 限购上限：首开计划固定为对本计划终身 1 次；其余为 max_purchase_per_user（0 不限）。 */
export function codingPlanPurchaseLimit(plan: PurchaseLimitShape): number {
  if (plan.first_purchase_only) return 1
  return plan.max_purchase_per_user ?? 0
}

export function isCodingPlanPurchaseLimitReached(
  plan: PurchaseLimitShape
): boolean {
  const limit = codingPlanPurchaseLimit(plan)
  if (limit <= 0) return false
  return (plan.purchased_count ?? 0) >= limit
}

function isPurchasable(plan: PurchaseLimitShape): boolean {
  return !isCodingPlanPurchaseLimitReached(plan)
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
