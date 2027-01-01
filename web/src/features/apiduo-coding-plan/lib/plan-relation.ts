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
import type {
  CodingPlanCurrentSubscription,
  CodingPlanPublicView,
} from '../types'

/**
 * 候选套餐与当前生效订阅的关系（方案 A：新购即新建一条独立订阅、两条并存）。
 *
 * - new：暂无生效订阅；
 * - renew：已持有同档套餐（再次购买 = 新建一条同档订阅，不延长旧订阅）；
 * - upgrade：从更低档位升到更高档位（按标价比较，标价高者档次高）；
 * - downgrade：换到更低档位（同样新建订阅，不清退旧订阅）。
 */
export type CodingPlanRelation = 'new' | 'renew' | 'upgrade' | 'downgrade'

export type CodingPlanPurchaseContext = {
  relation: CodingPlanRelation
  /** 对比的当前订阅套餐名；无生效订阅或目录里匹配不到时为 undefined。 */
  currentPlanTitle?: string
  /** 对比的当前订阅到期时间（秒级时间戳），用于弹窗明示「保留至到期」。 */
  currentEndTime?: number
}

function findCatalogPlan(
  subscription: CodingPlanCurrentSubscription,
  plans: CodingPlanPublicView[]
): CodingPlanPublicView | undefined {
  const byId = plans.find((plan) => plan.id === subscription.plan_id)
  if (byId) return byId
  // 已下架/改名的计划不在在售目录里：按标题兜底匹配，仍匹配不到就跳过。
  const title = subscription.plan_title.trim()
  if (!title) return undefined
  return plans.find((plan) => plan.title.trim() === title)
}

/**
 * 计算购买某档套餐的上下文：关系判定 + 用于明示「旧订阅保留至到期」的信息。
 *
 * 判定顺序：已持有同档 → renew；无生效订阅 → new；否则与当前已购档位里
 * 标价最高的一档比较（更高 = upgrade，其余 = downgrade）。当前订阅在在售
 * 目录里完全找不到时退化为 new（不展示升级提示，避免误判）。
 */
export function resolveCodingPlanPurchaseContext(
  plan: CodingPlanPublicView,
  plans: CodingPlanPublicView[],
  subscriptions: CodingPlanCurrentSubscription[]
): CodingPlanPurchaseContext {
  // Credit-site pool model: pool_kind is explicit ('subscription' | 'yearly' | 'topup').
  // Purchase within a pool_kind merges into THAT pool (credits accumulate, validity extends, balance carries over).
  // Other pool_kinds are separate pools that coexist and never affect renew/upgrade/downgrade of this pool.
  if (plan.pool_kind) {
    const kind = plan.pool_kind
    let poolEnd = 0
    let poolTitle: string | undefined
    for (const sub of subscriptions) {
      const sk = sub.pool_kind || (kind === 'topup' ? 'topup' : sub.pool_kind)
      if (sk === kind && sub.end_time > poolEnd) {
        poolEnd = sub.end_time
        poolTitle = sub.plan_title || undefined
      }
    }
    if (poolEnd > 0) {
      return {
        relation: 'renew',
        currentPlanTitle: poolTitle || plan.title,
        currentEndTime: poolEnd,
      }
    }
    return { relation: 'new' }
  }

  let samePlanEnd = 0
  for (const subscription of subscriptions) {
    if (
      subscription.plan_id === plan.id &&
      subscription.end_time > samePlanEnd
    ) {
      samePlanEnd = subscription.end_time
    }
  }
  if (samePlanEnd > 0) {
    return {
      relation: 'renew',
      currentPlanTitle: plan.title,
      currentEndTime: samePlanEnd,
    }
  }
  if (subscriptions.length === 0) return { relation: 'new' }

  let best: { title: string; price: number; endTime: number } | undefined
  for (const subscription of subscriptions) {
    const catalogPlan = findCatalogPlan(subscription, plans)
    if (!catalogPlan) continue
    if (!best || catalogPlan.price_amount > best.price) {
      best = {
        title: subscription.plan_title || catalogPlan.title,
        price: catalogPlan.price_amount,
        endTime: subscription.end_time,
      }
    }
  }
  if (!best) return { relation: 'new' }
  return {
    relation: plan.price_amount > best.price ? 'upgrade' : 'downgrade',
    currentPlanTitle: best.title,
    currentEndTime: best.endTime,
  }
}
