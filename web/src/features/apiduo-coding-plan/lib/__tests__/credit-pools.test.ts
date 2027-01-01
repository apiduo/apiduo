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

import type { CodingPlanCurrentSubscription } from '../../types'
import {
  compareSitePoolKind,
  findActivePoolOfKind,
  resolveSitePoolKind,
  sortSitePoolsByDeductionOrder,
} from '../credit-pools'
import { resolveCodingPlanPurchaseContext } from '../plan-relation'
import type { CodingPlanPublicView } from '../../types'

function sub(id: number, poolKind: string, endTime: number): CodingPlanCurrentSubscription {
  return {
    user_subscription_id: id,
    plan_id: id,
    plan_title: `Pool #${id}`,
    pool_kind: poolKind,
    end_time: endTime,
  } as unknown as CodingPlanCurrentSubscription
}

function plan(id: number, poolKind: string): CodingPlanPublicView {
  return {
    id,
    title: `Plan #${id}`,
    price_amount: id * 10,
    pool_kind: poolKind,
  } as unknown as CodingPlanPublicView
}

describe('credit pool kinds (subscription / yearly / topup)', () => {
  it('resolves the three independent pool kinds', () => {
    expect(resolveSitePoolKind({ pool_kind: 'subscription' })).toBe('subscription')
    expect(resolveSitePoolKind({ pool_kind: 'yearly' })).toBe('yearly')
    expect(resolveSitePoolKind({ pool_kind: 'topup' })).toBe('topup')
  })

  it('orders deduction as monthly subscription -> yearly -> topup regardless of expiry', () => {
    // Topup expires soonest, yearly later, monthly latest — priority still monthly -> yearly -> topup
    const ordered = sortSitePoolsByDeductionOrder([
      sub(3, 'topup', 1000),
      sub(2, 'yearly', 5000),
      sub(1, 'subscription', 9000),
    ])
    expect(ordered.map((s) => s.pool_kind)).toEqual([
      'subscription',
      'yearly',
      'topup',
    ])
    expect(compareSitePoolKind({ pool_kind: 'topup', end_time: 1 }, { pool_kind: 'subscription', end_time: 99999 })).toBeGreaterThan(0)
  })

  it('treats purchasing within an existing pool_kind as renew, and other kinds as new', () => {
    const subs = [sub(11, 'subscription', 2000), sub(22, 'topup', 9000)]
    // Buying a different monthly plan merges into subscription pool => renew
    expect(resolveCodingPlanPurchaseContext(plan(12, 'subscription'), [], subs).relation).toBe('renew')
    expect(resolveCodingPlanPurchaseContext(plan(12, 'subscription'), [], subs).currentEndTime).toBe(2000)
    // Buying topup merges into topup pool => renew
    expect(resolveCodingPlanPurchaseContext(plan(31, 'topup'), [], subs).relation).toBe('renew')
    // Buying yearly when user only has monthly + topup => NEW independent pool (not upgrade/downgrade of topup!)
    expect(resolveCodingPlanPurchaseContext(plan(21, 'yearly'), [], subs).relation).toBe('new')
    expect(findActivePoolOfKind('yearly', subs)).toBeUndefined()
    expect(findActivePoolOfKind('topup', subs)?.user_subscription_id).toBe(22)
  })
})
