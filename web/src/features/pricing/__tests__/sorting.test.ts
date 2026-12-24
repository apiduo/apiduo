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
/* APIDUO:legacy-unmarked:BEGIN */
import { useSearch } from '@tanstack/react-router'
import { renderHook } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { SORT_OPTIONS } from '../constants'
// APIDUO:plaza:BEGIN
import {
  compareModelUsage,
  filterAndSortModels,
  getSortPrice,
  sortModels,
} from '../lib/filters'
import { useFilters } from '../hooks/use-filters'
import { calculateTokenPrice } from '../lib/price'
// APIDUO:plaza:END
import type { ModelOrder, PricingModel } from '../types'

vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  useSearch: vi.fn(() => ({})),
}))

afterEach(() => {
  vi.mocked(useSearch).mockReturnValue({})
})

function pricingModel(
  modelName: string,
  overrides: Partial<PricingModel>
): PricingModel {
  return {
    id: 1,
    model_name: modelName,
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 1,
    enable_groups: ['default'],
    ...overrides,
  }
}

const models = [
  pricingModel('legacy-ratio', { model_ratio: 1, completion_ratio: 4 }),
  pricingModel('legacy-per-call', { quota_type: 1, model_price: 0.05 }),
  pricingModel('expr-tokens', {
    billing_mode: 'tiered_expr',
    billing_expr: 'tier("base", p * 1 + c * 10)',
  }),
  pricingModel('expr-long-context', {
    billing_mode: 'tiered_expr',
    billing_expr:
      'len <= 200000 ? tier("standard", p * 3 + c * 15) : tier("long", p * 6 + c * 22.5)',
  }),
  pricingModel('expr-input-only', {
    billing_mode: 'tiered_expr',
    billing_expr: 'tier("base", p * 0.1)',
  }),
  pricingModel('expr-fixed', {
    billing_mode: 'tiered_expr',
    billing_expr: 'tier("request", fixed(0.02))',
  }),
  pricingModel('expr-task', {
    billing_mode: 'tiered_expr',
    billing_expr: 'tier("base", u("seconds") * 0.1)',
    billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
    billing_usage_examples: [{ label: '5s', facts: { seconds: 5 } }],
  }),
]

test('default order prioritizes positive ranks, then listing time and name', () => {
  const rows = [
    pricingModel('alpha', { release_date: '2030-01-01' }),
    pricingModel('beta', { sort_order: 0, listed_at: 100 }),
    pricingModel('zulu', { sort_order: 1, listed_at: 1 }),
    pricingModel('delta', { sort_order: 2, listed_at: 10 }),
    pricingModel('gamma', { sort_order: 2, listed_at: 20 }),
    pricingModel('echo', { sort_order: 2, listed_at: 20 }),
    pricingModel('theta', { listed_at: 200 }),
  ]
  expect(
    sortModels(rows, SORT_OPTIONS.DEFAULT).map((m) => m.model_name)
  ).toEqual(['zulu', 'echo', 'gamma', 'delta', 'theta', 'beta', 'alpha'])
  expect(sortModels(rows, SORT_OPTIONS.NAME)[0].model_name).toBe('alpha')
})

test('unknown sort values fall back to the default ordering', () => {
  const rows = [
    pricingModel('alpha', { listed_at: 100 }),
    pricingModel('zulu', { sort_order: 1, listed_at: 1 }),
    pricingModel('beta', { listed_at: 300 }),
  ]
  const expected = sortModels(rows, SORT_OPTIONS.DEFAULT).map(
    (m) => m.model_name
  )
  expect(sortModels(rows, 'unknown').map((m) => m.model_name)).toEqual(expected)
  expect(expected).toEqual(['zulu', 'beta', 'alpha'])
})

test.each([SORT_OPTIONS.DEFAULT, SORT_OPTIONS.NAME])(
  'exact model name takes priority under %s sorting',
  (sortBy) => {
    const rows = [
      pricingModel('a-demo', { sort_order: 1 }),
      pricingModel('demo', {}),
    ]
    const filtered = filterAndSortModels(rows, {
      search: 'DEMO',
      vendor: 'all',
      group: 'all',
      quotaType: 'all',
      endpointType: 'all',
      tag: 'all',
      sortBy,
    })
    expect(filtered.map((m) => m.model_name)).toEqual(['demo', 'a-demo'])
  }
)

describe('price sorting', () => {
  test.each([
    [
      SORT_OPTIONS.INPUT_PRICE_LOW,
      [
        'expr-input-only',
        'expr-tokens',
        'legacy-ratio',
        'expr-long-context',
        'legacy-per-call',
        'expr-fixed',
        'expr-task',
      ],
    ],
    [
      SORT_OPTIONS.INPUT_PRICE_HIGH,
      [
        'expr-long-context',
        'legacy-ratio',
        'expr-tokens',
        'expr-input-only',
        'legacy-per-call',
        'expr-fixed',
        'expr-task',
      ],
    ],
    [
      SORT_OPTIONS.OUTPUT_PRICE_LOW,
      [
        'legacy-ratio',
        'expr-tokens',
        'expr-long-context',
        'legacy-per-call',
        'expr-input-only',
        'expr-fixed',
        'expr-task',
      ],
    ],
    [
      SORT_OPTIONS.REQUEST_PRICE_HIGH,
      [
        'expr-task',
        'legacy-per-call',
        'expr-fixed',
        'legacy-ratio',
        'expr-tokens',
        'expr-long-context',
        'expr-input-only',
      ],
    ],
  ])(
    '%s compares base prices across legacy and expression billing and keeps unpriced models last',
    (sortBy, expected) => {
      expect(sortModels(models, sortBy).map((m) => m.model_name)).toEqual(
        expected
      )
    }
  )
})

test('sorts a plugin model by the token price its ordinary requests pay', () => {
  // Ratio 0.25 is $0.5 / 1M input tokens; the plugin has no price.
  const dualUse = pricingModel('dual-use', {
    model_ratio: 0.25,
    completion_ratio: 4,
    billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
    ordinary_pricing: true,
    billing_plugin_variants: [
      {
        plugin_key: 'alpha',
        plugin_name: 'Alpha',
        billing_mode: 'tiered_expr',
        billing_expr: '',
        billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
      },
    ],
  })
  expect(
    sortModels([...models, dualUse], SORT_OPTIONS.INPUT_PRICE_LOW).map(
      (m) => m.model_name
    )
  ).toEqual([
    'expr-input-only',
    'dual-use',
    'expr-tokens',
    'legacy-ratio',
    'expr-long-context',
    'legacy-per-call',
    'expr-fixed',
    'expr-task',
  ])
})

test('sorts by popularity with unknown usage last', () => {
  // 调用量来自日志聚合：新上架或日志缺失的模型没有这个字段，必须沉底而不是
  // 被当成 0 混在末尾按名字排列（那样看起来像"有个模型没人用"）。
  const traffic = [
    pricingModel('quiet', { usage_tokens: 10 }),
    pricingModel('unknown', {}),
    pricingModel('busy', { usage_tokens: 900 }),
    pricingModel('mid', { usage_tokens: 100 }),
  ]
  expect(
    sortModels(traffic, SORT_OPTIONS.POPULAR).map((m) => m.model_name)
  ).toEqual(['busy', 'mid', 'quiet', 'unknown'])
})

// APIDUO:plaza:BEGIN
test('newest falls back to listing time when release_date is missing and stays stable', () => {
  const rows = [
    pricingModel('old-listed', { listed_at: 100 }),
    pricingModel('same-listed', { listed_at: 300 }),
    pricingModel('new-listed', { listed_at: 300 }),
    pricingModel('released', { release_date: '2030-01-01', listed_at: 1 }),
    pricingModel('undated', {}),
  ]
  const expected = [
    'released',
    'new-listed',
    'same-listed',
    'old-listed',
    'undated',
  ]
  expect(
    sortModels(rows, SORT_OPTIONS.NEWEST).map((m) => m.model_name)
  ).toEqual(expected)
  // 排列顺序变化不应改变结果：缺失 release_date 时绝不能依赖输入数组的随机顺序。
  expect(
    sortModels([...rows].reverse(), SORT_OPTIONS.NEWEST).map(
      (m) => m.model_name
    )
  ).toEqual(expected)
})

test('breaks equal input prices by name so a page shows the same models after a reload', () => {
  // 0.125 是线上最常见的一档（gpt-5-mini / gemini-x-flash 系列都在这档）。
  // 并列时没有次级判据，翻页与刷新会给出不同顺序，用户会在两页里同时看到
  // 或同时错过同一个模型。
  const later = pricingModel('zeta-model', {
    model_ratio: 0.125,
    completion_ratio: 8,
  })
  const earlier = pricingModel('alpha-model', {
    model_ratio: 0.125,
    completion_ratio: 8,
  })
  expect(
    sortModels([later, earlier], SORT_OPTIONS.INPUT_PRICE_LOW).map(
      (m) => m.model_name
    )
  ).toEqual(['alpha-model', 'zeta-model'])
})

test('price sorting follows the selected group, keeps zero and puts missing prices last', () => {
  const missing = pricingModel('missing', {
    model_ratio: 37.5,
    price_missing: true,
  })
  const discounted = pricingModel('personal', {
    enable_groups: ['default', 'vip'],
    group_ratio: { default: 1, vip: 2 },
    user_discount_ratios: { vip: { personal: 0.4 } },
  })
  const ordinary = pricingModel('ordinary', { model_ratio: 0.5 })
  const free = pricingModel('free', { group_ratio: { default: 0 } })
  const rows = [missing, ordinary, discounted, free]
  expect(getSortPrice(missing, 'input')).toBeUndefined()
  expect(calculateTokenPrice(missing, 'input', 1)).toBeNaN()
  expect(sortModels(rows, SORT_OPTIONS.INPUT_PRICE_LOW)).toEqual([
    free,
    discounted,
    ordinary,
    missing,
  ])
  expect(sortModels(rows, SORT_OPTIONS.INPUT_PRICE_HIGH, 'default')).toEqual([
    discounted,
    ordinary,
    free,
    missing,
  ])
})
test('applies the effective ratio once to dynamic, per-request and example prices', () => {
  const prices = models.map((m) => ({ ...m, group_ratio: { default: 0.5 } }))
  expect(getSortPrice(prices[2], 'output')).toBe(5)
  expect(getSortPrice(prices[1], 'request')).toBe(0.025)
  expect(getSortPrice(prices[5], 'request')).toBe(0.01)
  expect(getSortPrice(prices[6], 'request')).toBe(0.25)
})
// APIDUO:plaza:END
/* APIDUO:legacy-unmarked:END */
describe('model order sorting', () => {
  const squareModels = ['beta', 'Alpha', 'delta', 'gamma'].map((name) =>
    pricingModel(name, {})
  )
  const order: ModelOrder = {
    recommended: ['retired', 'gamma', 'beta'],
    requests: ['delta', 'gamma'],
    tokens: [],
  }
  const nameOrder = ['Alpha', 'beta', 'delta', 'gamma']

  test.each([
    [SORT_OPTIONS.RECOMMENDED, order, ['gamma', 'beta', 'Alpha', 'delta']],
    [SORT_OPTIONS.MOST_REQUESTS, order, ['delta', 'gamma', 'Alpha', 'beta']],
    [SORT_OPTIONS.MOST_TOKENS, order, nameOrder],
    [SORT_OPTIONS.RECOMMENDED, undefined, nameOrder],
  ])(
    '%s puts listed models first and the rest by name',
    (sortBy, modelOrder, expected) => {
      expect(
        // APIDUO:plaza-tests:BEGIN
        // apiduo 的 sortModels 第 3/4 参是 selectedGroup/now，modelOrder 追加在末尾。
        sortModels(squareModels, sortBy, undefined, undefined, modelOrder).map(
          (m) => m.model_name
        )
        // APIDUO:plaza-tests:END
      ).toEqual(expected)
    }
  )

  // APIDUO:plaza-tests:BEGIN
  // apiduo 保留原有默认排序（Default），上游「推荐」作为可选排序；用例按 apiduo 的
  // URL 驱动方式（地址栏为真源）与 useFilters 五参签名改写。
  test('keeps the apiduo default order without a sort in the link', () => {
    const { result } = renderHook(() =>
      useFilters(squareModels, undefined, undefined, true, order)
    )

    expect(result.current.sortBy).toBe(SORT_OPTIONS.DEFAULT)
    expect(result.current.filteredModels.map((m) => m.model_name)).toEqual(
      nameOrder
    )
  })

  test('uses the server recommended order when sort=recommended is linked', () => {
    window.history.replaceState(null, '', '/pricing?sort=recommended')
    try {
      const { result } = renderHook(() =>
        useFilters(squareModels, undefined, undefined, true, order)
      )

      expect(result.current.sortBy).toBe(SORT_OPTIONS.RECOMMENDED)
      expect(result.current.filteredModels.map((m) => m.model_name)).toEqual([
        'gamma',
        'beta',
        'Alpha',
        'delta',
      ])
    } finally {
      window.history.replaceState(null, '', '/')
    }
  })

  test('keeps name order for old links with sort=name', () => {
    window.history.replaceState(null, '', '/pricing?sort=name')
    try {
      const { result } = renderHook(() =>
        useFilters(squareModels, undefined, undefined, true, order)
      )

      expect(result.current.filteredModels.map((m) => m.model_name)).toEqual(
        nameOrder
      )
    } finally {
      window.history.replaceState(null, '', '/')
    }
  })

  // APIDUO:plaza-tests:END

  test('breaks usage ties like the server and lists unused models by name', () => {
    const rows = [
      { name: 'gamma', usage: 5 },
      { name: 'Zeta', usage: 0 },
      { name: 'Kappa', usage: 5 },
      { name: 'beta', usage: 0 },
      { name: 'delta', usage: 9 },
    ]

    // The server lists Kappa before gamma (byte order); unused models
    // follow the name sort, which puts beta before Zeta.
    expect(rows.sort(compareModelUsage).map((row) => row.name)).toEqual([
      'delta',
      'Kappa',
      'gamma',
      'beta',
      'Zeta',
    ])
  })
})
