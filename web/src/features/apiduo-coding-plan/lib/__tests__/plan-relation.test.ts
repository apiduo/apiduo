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
import { describe, expect, it } from 'vitest'

import type {
  CodingPlanCurrentSubscription,
  CodingPlanPublicView,
} from '../../types'
import { resolveCodingPlanPurchaseContext } from '../plan-relation'

function makePlan(
  overrides: Partial<CodingPlanPublicView> = {}
): CodingPlanPublicView {
  return {
    id: 1,
    title: 'Lite',
    subtitle: '',
    price_amount: 39,
    currency: 'USD',
    total_amount: 22500000,
    sort_order: 40,
    coding_protocols: ['/v1/messages'],
    coding_model_prefixes: ['qwen3*'],
    coding_window_5h_quota: 22500000,
    coding_window_week_quota: 22500000,
    coding_concurrency_limit: 2,
    coding_token_limit: 2,
    coding_rpm_limit: 0,
    coding_window_short_seconds: 18000,
    coding_window_long_seconds: 604800,
    coding_reset_limit: 0,
    allow_balance_pay: true,
    supports_stripe: false,
    supports_creem: false,
    supports_waffo_pancake: false,
    max_purchase_per_user: 0,
    purchased_count: 0,
    duration_unit: 'month',
    duration_value: 1,
    custom_seconds: 0,
    ...overrides,
  }
}

const LITE = makePlan()
const ESSENTIAL = makePlan({
  id: 2,
  title: 'Essential',
  price_amount: 79,
  sort_order: 30,
})
const PRO = makePlan({ id: 3, title: 'Pro', price_amount: 312, sort_order: 10 })
const PLANS = [LITE, ESSENTIAL, PRO]

function makeSubscription(
  overrides: Partial<CodingPlanCurrentSubscription> = {}
): CodingPlanCurrentSubscription {
  return {
    user_subscription_id: 9,
    plan_id: LITE.id,
    plan_title: LITE.title,
    status: 'active',
    amount_total: LITE.total_amount,
    amount_used: 0,
    start_time: 1700000000,
    end_time: 1702592000,
    coding_protocols: LITE.coding_protocols,
    coding_model_prefixes: LITE.coding_model_prefixes,
    coding_window_5h_quota: LITE.coding_window_5h_quota,
    coding_window_week_quota: LITE.coding_window_week_quota,
    coding_concurrency_limit: LITE.coding_concurrency_limit,
    coding_token_limit: LITE.coding_token_limit,
    coding_rpm_limit: LITE.coding_rpm_limit,
    coding_window_short_seconds: LITE.coding_window_short_seconds,
    coding_window_long_seconds: LITE.coding_window_long_seconds,
    coding_version: 'v1',
    window_5h_used: 0,
    window_week_used: 0,
    concurrency_active: 0,
    rpm_used: 0,
    reset_total: 0,
    reset_used: 0,
    reset_remaining: 0,
    last_reset_at: 0,
    ...overrides,
  }
}

describe('resolveCodingPlanPurchaseContext', () => {
  it('is new when the user has no active subscription', () => {
    expect(resolveCodingPlanPurchaseContext(PRO, PLANS, [])).toEqual({
      relation: 'new',
    })
  })

  it('is renew for the same plan and carries its end time', () => {
    const context = resolveCodingPlanPurchaseContext(LITE, PLANS, [
      makeSubscription(),
    ])
    expect(context).toEqual({
      relation: 'renew',
      currentPlanTitle: 'Lite',
      currentEndTime: 1702592000,
    })
  })

  it('is upgrade when the target plan is priced higher than the held one', () => {
    const context = resolveCodingPlanPurchaseContext(PRO, PLANS, [
      makeSubscription(),
    ])
    expect(context).toEqual({
      relation: 'upgrade',
      currentPlanTitle: 'Lite',
      currentEndTime: 1702592000,
    })
  })

  it('is downgrade when the target plan is priced lower than the held one', () => {
    const context = resolveCodingPlanPurchaseContext(LITE, PLANS, [
      makeSubscription({ plan_id: PRO.id, plan_title: PRO.title }),
    ])
    expect(context.relation).toBe('downgrade')
    expect(context.currentPlanTitle).toBe('Pro')
  })

  it('compares against the highest priced active plan when several are held', () => {
    const context = resolveCodingPlanPurchaseContext(PRO, PLANS, [
      makeSubscription(),
      makeSubscription({
        user_subscription_id: 10,
        plan_id: ESSENTIAL.id,
        plan_title: ESSENTIAL.title,
        end_time: 1705184000,
      }),
    ])
    expect(context).toEqual({
      relation: 'upgrade',
      currentPlanTitle: 'Essential',
      currentEndTime: 1705184000,
    })
  })

  it('falls back to the plan title when the held plan is no longer on sale', () => {
    const context = resolveCodingPlanPurchaseContext(PRO, PLANS, [
      makeSubscription({ plan_id: 999, plan_title: 'Essential' }),
    ])
    expect(context.relation).toBe('upgrade')
    expect(context.currentPlanTitle).toBe('Essential')
  })

  it('degrades to new when the held plan cannot be matched in the catalog', () => {
    const context = resolveCodingPlanPurchaseContext(PRO, PLANS, [
      makeSubscription({ plan_id: 999, plan_title: 'Retired Plan' }),
    ])
    expect(context).toEqual({ relation: 'new' })
  })
})
