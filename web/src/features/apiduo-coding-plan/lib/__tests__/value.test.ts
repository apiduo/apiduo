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
  formatCodingPlanMultiplier,
  pickBestValuePlanId,
  resolveCodingPlanValue,
} from '../value'

describe('resolveCodingPlanValue', () => {
  it('derives the quota multiplier from monthly quota / 20 and savings from price', () => {
    // ¥20 额度（10,000,000 raw，QuotaPerUnit 500,000）→ 20/20 = 1
    const lite = resolveCodingPlanValue(
      { price_amount: 9.9, total_amount: 10000000 },
      500000
    )
    expect(lite).not.toBeNull()
    expect(lite?.multiplier).toBeCloseTo(1, 5)
    expect(lite?.savingsUSD).toBeCloseTo(10.1, 2)
    expect(lite?.savingsPercent).toBe(51)

    // ¥5,000 额度（2,500,000,000 raw）→ 5000/20 = 250
    const team = resolveCodingPlanValue(
      { price_amount: 1000, total_amount: 2500000000 },
      500000
    )
    expect(team?.multiplier).toBeCloseTo(250, 5)
    expect(team?.savingsUSD).toBeCloseTo(4000, 5)
    expect(team?.savingsPercent).toBe(80)
  })

  it('keeps the multiplier independent of price', () => {
    const cheap = resolveCodingPlanValue(
      { price_amount: 5, total_amount: 10000000 },
      500000
    )
    const expensive = resolveCodingPlanValue(
      { price_amount: 50, total_amount: 10000000 },
      500000
    )
    expect(cheap?.multiplier).toBeCloseTo(1, 5)
    expect(expensive?.multiplier).toBeCloseTo(1, 5)
    expect(cheap?.savingsPercent).toBe(75)
    expect(expensive?.savingsPercent).toBe(0)
  })

  it('clamps savings when the price exceeds the quota value', () => {
    const value = resolveCodingPlanValue(
      { price_amount: 30, total_amount: 5000000 },
      500000
    )
    expect(value?.multiplier).toBeCloseTo(0.5, 5)
    expect(value?.savingsUSD).toBe(0)
    expect(value?.savingsPercent).toBe(0)
  })

  it('returns null for invalid prices, quotas or quotaPerUnit', () => {
    expect(
      resolveCodingPlanValue(
        { price_amount: 0, total_amount: 10000000 },
        500000
      )
    ).toBeNull()
    expect(
      resolveCodingPlanValue({ price_amount: 9.9, total_amount: 0 }, 500000)
    ).toBeNull()
    expect(
      resolveCodingPlanValue({ price_amount: 9.9, total_amount: 10000000 }, 0)
    ).toBeNull()
    expect(
      resolveCodingPlanValue(
        { price_amount: Number.NaN, total_amount: 10000000 },
        500000
      )
    ).toBeNull()
  })
})

describe('formatCodingPlanMultiplier', () => {
  it('formats one decimal below 100 and rounds above', () => {
    expect(formatCodingPlanMultiplier(2.02)).toBe('2.0')
    expect(formatCodingPlanMultiplier(2.2)).toBe('2.2')
    expect(formatCodingPlanMultiplier(5)).toBe('5.0')
    expect(formatCodingPlanMultiplier(99.6)).toBe('99.6')
    expect(formatCodingPlanMultiplier(120.4)).toBe('120')
    expect(formatCodingPlanMultiplier(0)).toBe('')
  })
})

describe('pickBestValuePlanId', () => {
  const lite = { id: 4, price_amount: 9.9, total_amount: 10000000 }
  const standard = { id: 6, price_amount: 100, total_amount: 110000000 }
  const pro = { id: 7, price_amount: 160, total_amount: 200000000 }
  const team = { id: 9, price_amount: 1000, total_amount: 2500000000 }

  it('picks the plan with the strictly highest multiplier', () => {
    expect(pickBestValuePlanId([lite, standard, pro, team], 500000)).toBe(9)
    expect(pickBestValuePlanId([team, lite, standard, pro], 500000)).toBe(9)
  })

  it('returns null when plans tie or there is only one comparable plan', () => {
    const twin = { ...team, id: 10 }
    expect(pickBestValuePlanId([team, twin], 500000)).toBeNull()
    expect(pickBestValuePlanId([team], 500000)).toBeNull()
  })

  it('ignores plans without a real discount or with invalid data', () => {
    const bad = { id: 11, price_amount: 0, total_amount: 10000000 }
    const overpriced = { id: 12, price_amount: 2000, total_amount: 10000000 }
    expect(pickBestValuePlanId([bad, overpriced, pro], 500000)).toBeNull()
    expect(pickBestValuePlanId([bad, lite, pro], 0)).toBeNull()
  })
})
