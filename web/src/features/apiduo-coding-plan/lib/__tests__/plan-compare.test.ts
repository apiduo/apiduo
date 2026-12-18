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
  buildCodingPlanModelMatrix,
  formatQuotaMultiple,
  isModelRule,
  isMonthlyPlan,
  pickEntryOfferAnchor,
  planCoversModels,
  planQuotaMultiple,
  rankMonthlyOffersByPrice,
} from '../plan-compare'

describe('pickEntryOfferAnchor', () => {
  it('picks the lowest effective price and prefers a promo offer', () => {
    expect(
      pickEntryOfferAnchor([
        { base: { price_amount: 39 }, promo: { price_amount: 9.9 } },
        { base: { price_amount: 20 } },
      ])
    ).toEqual({
      priceAmount: 9.9,
      originalPriceAmount: 39,
      isFirstMonthOffer: true,
    })
  })

  it('reports the struck-through original only when the cheapest offer is a promo', () => {
    expect(
      pickEntryOfferAnchor([
        { base: { price_amount: 39 } },
        { base: { price_amount: 20 } },
      ])
    ).toEqual({
      priceAmount: 20,
      originalPriceAmount: null,
      isFirstMonthOffer: false,
    })
  })

  it('ignores non-positive and non-finite prices and returns null without offers', () => {
    expect(pickEntryOfferAnchor([])).toBeNull()
    expect(
      pickEntryOfferAnchor([
        { base: { price_amount: 0 } },
        { base: { price_amount: Number.NaN } },
      ])
    ).toBeNull()
  })
})

describe('planQuotaMultiple', () => {
  it('returns the quota ratio against the entry plan', () => {
    expect(
      planQuotaMultiple({ total_amount: 450000 }, { total_amount: 200000 })
    ).toBe(2.25)
    expect(
      planQuotaMultiple({ total_amount: 1000 }, { total_amount: 100 })
    ).toBe(10)
  })

  it('returns null when the entry plan is missing, the ratio is flat or the data is invalid', () => {
    expect(planQuotaMultiple({ total_amount: 100 }, null)).toBeNull()
    expect(
      planQuotaMultiple({ total_amount: 100 }, { total_amount: 100 })
    ).toBeNull()
    expect(
      planQuotaMultiple({ total_amount: 104 }, { total_amount: 100 })
    ).toBeNull()
    expect(
      planQuotaMultiple({ total_amount: 0 }, { total_amount: 100 })
    ).toBeNull()
    expect(
      planQuotaMultiple(
        { total_amount: 500 },
        { total_amount: Number.POSITIVE_INFINITY }
      )
    ).toBeNull()
  })
})

describe('formatQuotaMultiple', () => {
  it.each([
    [2.25, '2.25'],
    [4, '4'],
    [12.5, '12.5'],
    [1.666666, '1.67'],
    [10.4, '10.4'],
    [99.6, '99.6'],
    [100, '100'],
    [0, ''],
    [Number.NaN, ''],
  ])('formats %s as %s', (input, expected) => {
    expect(formatQuotaMultiple(input)).toBe(expected)
  })
})

describe('planCoversModels', () => {
  it('is true only when every model of the lower plan appears in the higher plan', () => {
    const lite = {
      id: 1,
      title: 'Lite',
      coding_models: ['qwen3.8-max', 'glm-5-4'],
    }
    const pro = {
      id: 2,
      title: 'Pro',
      coding_models: ['qwen3.8-max', 'glm-5-4', 'deepseek-v4-pro'],
    }
    const alt = { id: 3, title: 'Alt', coding_models: ['qwen3.8-max'] }
    expect(planCoversModels(pro, lite)).toBe(true)
    expect(planCoversModels(alt, lite)).toBe(false)
  })

  it('returns false when either side has no model list', () => {
    const empty = { id: 1, title: 'Empty', coding_models: [] }
    const filled = { id: 2, title: 'Filled', coding_models: ['glm-5-4'] }
    expect(planCoversModels(empty, filled)).toBe(false)
    expect(planCoversModels(filled, empty)).toBe(false)
  })
})

describe('buildCodingPlanModelMatrix', () => {
  it('lists the model union in first-seen order and marks the plans containing each model', () => {
    const matrix = buildCodingPlanModelMatrix([
      { id: 1, title: 'Lite', coding_models: ['qwen3.8-max', 'glm-5-4'] },
      {
        id: 2,
        title: 'Pro',
        coding_models: ['qwen3.8-max', 'glm-5-4', 'deepseek-v4-pro'],
      },
      { id: 3, title: 'Max', coding_models: ['deepseek-v4-pro', 'kimi-k3'] },
    ])
    expect(matrix.columns).toEqual([
      { id: 1, title: 'Lite' },
      { id: 2, title: 'Pro' },
      { id: 3, title: 'Max' },
    ])
    expect(matrix.rows).toEqual([
      { model: 'qwen3.8-max', planIds: [1, 2] },
      { model: 'glm-5-4', planIds: [1, 2] },
      { model: 'deepseek-v4-pro', planIds: [2, 3] },
      { model: 'kimi-k3', planIds: [3] },
    ])
  })

  it('falls back to prefix allowlists when the catalog has no resolved model names', () => {
    const matrix = buildCodingPlanModelMatrix([
      { id: 1, title: 'Lite', coding_model_prefixes: ['qwen3*'] },
      { id: 2, title: 'Pro', coding_model_prefixes: ['qwen3*', 'glm-5*'] },
    ])
    expect(matrix.rows).toEqual([
      { model: 'qwen3*', planIds: [1, 2] },
      { model: 'glm-5*', planIds: [2] },
    ])
  })
})

describe('isMonthlyPlan', () => {
  it('treats missing duration fields as one month and rejects other periods', () => {
    expect(isMonthlyPlan({})).toBe(true)
    expect(isMonthlyPlan({ duration_unit: 'month', duration_value: 1 })).toBe(
      true
    )
    expect(isMonthlyPlan({ duration_unit: 'year', duration_value: 1 })).toBe(
      false
    )
    expect(isMonthlyPlan({ duration_unit: 'month', duration_value: 7 })).toBe(
      false
    )
    expect(
      isMonthlyPlan({ duration_unit: 'custom', custom_seconds: 86400 } as never)
    ).toBe(false)
  })
})

describe('pickEntryOfferAnchor with mixed durations', () => {
  it('ignores non-monthly offers so a cheap yearly plan is never shown as a monthly price', () => {
    expect(
      pickEntryOfferAnchor([
        {
          base: { price_amount: 9.9, duration_unit: 'year', duration_value: 1 },
        },
        {
          base: { price_amount: 39, duration_unit: 'month', duration_value: 1 },
        },
      ])
    ).toEqual({
      priceAmount: 39,
      originalPriceAmount: null,
      isFirstMonthOffer: false,
    })
    expect(
      pickEntryOfferAnchor([
        {
          base: {
            price_amount: 9.9,
            duration_unit: 'month',
            duration_value: 7,
          },
        },
      ])
    ).toBeNull()
  })

  it('flags a standalone first-month promo SKU as a first-month offer without a struck original', () => {
    expect(
      pickEntryOfferAnchor([
        { base: { title: 'Starter 首月特价', price_amount: 5 } },
        { base: { title: 'Pro', price_amount: 30 } },
      ])
    ).toEqual({
      priceAmount: 5,
      originalPriceAmount: null,
      isFirstMonthOffer: true,
    })
  })
})

describe('planQuotaMultiple with mixed durations', () => {
  it('returns null when either side is not a single-month plan', () => {
    expect(
      planQuotaMultiple(
        { total_amount: 1200000, duration_unit: 'year', duration_value: 1 },
        { total_amount: 100000, duration_unit: 'month', duration_value: 1 }
      )
    ).toBeNull()
    expect(
      planQuotaMultiple(
        { total_amount: 600000, duration_unit: 'month', duration_value: 1 },
        { total_amount: 100000, duration_unit: 'year', duration_value: 1 }
      )
    ).toBeNull()
  })
})

describe('rankMonthlyOffersByPrice', () => {
  it('orders monthly plans by list price regardless of display order and keeps ties stable', () => {
    const pro = { price_amount: 160, duration_unit: 'month', duration_value: 1 }
    const lite = {
      price_amount: 9.9,
      duration_unit: 'month',
      duration_value: 1,
    }
    const yearly = { price_amount: 5, duration_unit: 'year', duration_value: 1 }
    const tie = { price_amount: 160, duration_unit: 'month', duration_value: 1 }
    const ranked = rankMonthlyOffersByPrice([
      { base: pro },
      { base: yearly },
      { base: lite },
      { base: tie },
    ])
    expect(ranked.map((plan) => plan.price_amount)).toEqual([9.9, 160, 160])
    expect(ranked[1]).toBe(pro)
    expect(ranked[2]).toBe(tie)
  })
})

describe('isModelRule and wildcard coverage', () => {
  it('recognizes trailing-star allowlist rules only', () => {
    expect(isModelRule('qwen3*')).toBe(true)
    expect(isModelRule('qwen3.8-max')).toBe(false)
    expect(isModelRule('*')).toBe(false)
    expect(isModelRule('glm-*-flash')).toBe(false)
  })

  it('lets a broader prefix rule cover a narrower one in both directions', () => {
    const lite = {
      id: 1,
      title: 'Lite',
      coding_model_prefixes: ['qwen3*'],
    }
    const pro = { id: 2, title: 'Pro', coding_model_prefixes: ['qwen*'] }
    expect(planCoversModels(pro, lite)).toBe(true)
    expect(planCoversModels(lite, pro)).toBe(false)
  })

  it('does not claim coverage when one side is concrete and the other is a broad rule', () => {
    const concrete = {
      id: 1,
      title: 'Concrete',
      coding_models: ['qwen3.8-max'],
    }
    const rule = { id: 2, title: 'Rule', coding_model_prefixes: ['qwen*'] }
    expect(planCoversModels(concrete, rule)).toBe(false)
    // 具体模型列表里的模型确实被宽规则覆盖。
    expect(planCoversModels(rule, concrete)).toBe(true)
  })
})

describe('buildCodingPlanModelMatrix with prefix fallback', () => {
  it('marks a narrower rule row as included in the plan whose broader rule covers it', () => {
    const matrix = buildCodingPlanModelMatrix([
      { id: 1, title: 'Lite', coding_model_prefixes: ['qwen3*'] },
      { id: 2, title: 'Pro', coding_model_prefixes: ['qwen*'] },
    ])
    expect(matrix.rows).toEqual([
      { model: 'qwen3*', planIds: [1, 2] },
      { model: 'qwen*', planIds: [2] },
    ])
  })
})
