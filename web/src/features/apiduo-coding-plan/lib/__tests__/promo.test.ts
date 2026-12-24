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

import {
  codingPlanPurchaseLimit,
  groupCodingPlanOffers,
  isCodingPlanPurchaseLimitReached,
  promoBaseTitle,
} from '../promo'

type Offer = {
  id: number
  title: string
  price_amount: number
  total_amount: number
  coding_window_5h_quota: number
  coding_window_week_quota: number
  coding_concurrency_limit: number
  coding_token_limit: number
  coding_team_seats?: number
  coding_seat_token_limit?: number
  coding_seat_concurrency_limit?: number
  coding_reset_limit: number
  coding_protocols: string[]
  coding_model_prefixes: string[]
  coding_window_short_seconds?: number
  coding_window_long_seconds?: number
  coding_rpm_limit?: number
  duration_unit?: string
  duration_value?: number
  max_purchase_per_user?: number
  purchased_count?: number
}

function makeOffer(overrides: Partial<Offer> = {}): Offer {
  return {
    id: 1,
    title: 'Standard 10x',
    price_amount: 100,
    total_amount: 110000000,
    coding_window_5h_quota: 11000000,
    coding_window_week_quota: 110000000,
    coding_concurrency_limit: 4,
    coding_token_limit: 4,
    coding_reset_limit: 1,
    coding_protocols: ['/v1/messages', '/v1/responses'],
    coding_model_prefixes: ['qwen3*', 'glm-5*'],
    max_purchase_per_user: 1,
    purchased_count: 0,
    ...overrides,
  }
}

function makePromo(overrides: Partial<Offer> = {}): Offer {
  return makeOffer({
    id: 2,
    title: 'Standard 10x 首月特价',
    price_amount: 59,
    ...overrides,
  })
}

describe('promoBaseTitle', () => {
  it('recognizes the promo suffix and returns the base title', () => {
    expect(promoBaseTitle('Standard 10x 首月特价')).toBe('Standard 10x')
    expect(promoBaseTitle('  Standard 10x 首月特价  ')).toBe('Standard 10x')
  })

  it('returns null for regular titles and empty bases', () => {
    expect(promoBaseTitle('Standard 10x')).toBeNull()
    expect(promoBaseTitle('首月特价')).toBeNull()
  })
})

describe('groupCodingPlanOffers', () => {
  it('merges a matching promo SKU into its base plan and keeps order', () => {
    const lite = makeOffer({
      id: 4,
      title: 'Lite 1x',
      price_amount: 9.9,
      total_amount: 10000000,
      coding_window_5h_quota: 1000000,
      coding_window_week_quota: 10000000,
      coding_reset_limit: 0,
      coding_concurrency_limit: 2,
      coding_token_limit: 2,
    })
    const base = makeOffer()
    const promo = makePromo()
    const pro = makeOffer({ id: 7, title: 'Pro 20x', price_amount: 160 })

    const groups = groupCodingPlanOffers([lite, base, promo, pro])
    expect(groups.map((group) => group.base.id)).toEqual([4, 1, 7])
    expect(groups[1].promo?.id).toBe(2)
    expect(groups[1].promoPlan?.id).toBe(2)
    expect(groups[0].promo).toBeUndefined()
    expect(groups[0].promoPlan).toBeUndefined()
    expect(groups[2].promo).toBeUndefined()
  })

  it('does not merge when the promo is not cheaper', () => {
    const groups = groupCodingPlanOffers([
      makeOffer(),
      makePromo({ price_amount: 100 }),
    ])
    expect(groups).toHaveLength(2)
    expect(groups[1].promo).toBeUndefined()
  })

  it('does not merge when benefits differ', () => {
    const groups = groupCodingPlanOffers([
      makeOffer(),
      makePromo({ total_amount: 100000000 }),
    ])
    expect(groups).toHaveLength(2)
    expect(groups[0].promo).toBeUndefined()
  })

  it('leaves an exhausted promo SKU out of the merged card', () => {
    const groups = groupCodingPlanOffers([
      makeOffer(),
      makePromo({ max_purchase_per_user: 1, purchased_count: 1 }),
    ])
    // 促销不可购时不再挂到卡上，也不单独展示（避免出现第二个同权益卡）。
    expect(groups).toHaveLength(1)
    expect(groups[0].base.id).toBe(1)
    expect(groups[0].promo).toBeUndefined()
    // 但仍记录促销 SKU 身份，用于识别「当前订阅买的是首月特价」。
    expect(groups[0].promoPlan?.id).toBe(2)
  })

  it('keeps an orphan promo SKU as its own card', () => {
    const orphan = makePromo({ title: 'Ghost 首月特价' })
    const groups = groupCodingPlanOffers([makeOffer(), orphan])
    expect(groups.map((group) => group.base.id)).toEqual([1, 2])
    expect(groups[0].promo).toBeUndefined()
  })

  it('does not merge when the period, windows or rate limit differ', () => {
    for (const override of [
      { duration_unit: 'week', duration_value: 1 },
      { duration_value: 2 },
      { coding_window_short_seconds: 3600 },
      { coding_window_long_seconds: 86400 },
      { coding_rpm_limit: 60 },
      { coding_team_seats: 2 },
      { coding_seat_token_limit: 3 },
      { coding_seat_concurrency_limit: 2 },
    ]) {
      const groups = groupCodingPlanOffers([makeOffer(), makePromo(override)])
      expect(groups).toHaveLength(2)
      expect(groups[0].promo).toBeUndefined()
    }
  })

  it('compares allowlists by element instead of a joined string', () => {
    const groups = groupCodingPlanOffers([
      makeOffer({ coding_model_prefixes: ['a', 'b', 'c'] }),
      makePromo({ coding_model_prefixes: ['a', 'b|c'] }),
    ])
    expect(groups).toHaveLength(2)
    expect(groups[0].promo).toBeUndefined()
  })
})

describe('first-purchase-only purchase limit', () => {
  it('treats first-purchase-only plans as one lifetime purchase', () => {
    expect(
      codingPlanPurchaseLimit({
        first_purchase_only: true,
        max_purchase_per_user: 0,
      })
    ).toBe(1)
    expect(
      isCodingPlanPurchaseLimitReached({
        first_purchase_only: true,
        purchased_count: 0,
      })
    ).toBe(false)
    expect(
      isCodingPlanPurchaseLimitReached({
        first_purchase_only: true,
        purchased_count: 1,
        max_purchase_per_user: 0,
      })
    ).toBe(true)
  })

  it('keeps max_purchase_per_user semantics for regular plans', () => {
    expect(codingPlanPurchaseLimit({ max_purchase_per_user: 2 })).toBe(2)
    expect(
      isCodingPlanPurchaseLimitReached({
        max_purchase_per_user: 2,
        purchased_count: 1,
      })
    ).toBe(false)
    expect(
      isCodingPlanPurchaseLimitReached({
        max_purchase_per_user: 2,
        purchased_count: 2,
      })
    ).toBe(true)
    expect(
      isCodingPlanPurchaseLimitReached({
        max_purchase_per_user: 0,
        purchased_count: 9,
      })
    ).toBe(false)
  })
})
