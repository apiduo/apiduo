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
import { afterEach, describe, expect, it } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { CodingPlanView } from '../../types'
import {
  buildUpdatePayload,
  draftFromPlan,
  modelCoveredByPrefixes,
  parseModelPrefixes,
  serializeDraft,
  splitWindowSeconds,
  validateCodingPlanDraft,
  validateCodingPlanDraftFields,
  parseDraftNumber,
} from '../draft'

afterEach(() => {
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
})

function plan(overrides: Partial<CodingPlanView> = {}): CodingPlanView {
  return {
    id: 1,
    title: 'Pro',
    subtitle: '',
    price_amount: 99,
    currency: 'USD',
    total_amount: 60000000,
    enabled: true,
    sort_order: 0,
    coding_enabled: true,
    coding_protocols: ['/v1/messages', '/v1/responses'],
    coding_model_prefixes: ['claude-sonnet-*', 'codex*'],
    coding_window_5h_quota: 6000000,
    coding_window_week_quota: 22500000,
    coding_window_short_seconds: 18000,
    coding_window_long_seconds: 604800,
    coding_reset_limit: 0,
    coding_concurrency_limit: 4,
    coding_token_limit: 4,
    coding_team_seats: 0,
    coding_seat_token_limit: 0,
    coding_seat_concurrency_limit: 0,
    coding_rpm_limit: 0,
    coding_version: 'v1',
    allow_balance_pay: true,
    stripe_price_id: '',
    creem_product_id: '',
    waffo_pancake_product_id: '',
    max_purchase_per_user: 0,
    duration_unit: 'month',
    duration_value: 1,
    custom_seconds: 0,
    updated_at: 0,
    ...overrides,
  }
}

describe('coding plan draft helpers', () => {
  it('parses model prefixes line by line: trim, lowercase, dedupe, keep order', () => {
    expect(
      parseModelPrefixes('  Claude-Sonnet-* \n\ncodex*\nclaude-sonnet-*\n ')
    ).toEqual(['claude-sonnet-*', 'codex*'])
  })

  it('normalizes mixed paste separators while preserving wildcard order', () => {
    expect(parseModelPrefixes(' A*,b\uFF0CC;d\uFF1BE f\tg\r\na*,, B ')).toEqual(
      ['a*', 'b', 'c', 'd', 'e', 'f', 'g']
    )
  })

  it('treats whitespace and duplicate prefixes as not dirty', () => {
    const base = draftFromPlan(plan())
    const edited = {
      ...base,
      prefixesText: '  CLAUDE-SONNET-*  \nclaude-sonnet-*\ncodex*',
      title: ' Pro ',
    }
    expect(serializeDraft(edited)).toBe(serializeDraft(base))
  })

  it('preserves equal positive window quotas on save', () => {
    const draft = draftFromPlan(plan())
    draft.window5hQuota = draft.windowWeekQuota
    expect(validateCodingPlanDraft(draft)).toEqual([])
    const payload = buildUpdatePayload(draft)
    expect(payload.coding_window_5h_quota).toBe(
      payload.coding_window_week_quota
    )
  })

  it('builds a normalized update payload', () => {
    const draft = {
      ...draftFromPlan(plan()),
      title: '  Pro  ',
      prefixesText: 'Claude-Sonnet-*\ncodex*\nclaude-sonnet-*',
    }
    expect(buildUpdatePayload(draft)).toEqual({
      title: 'Pro',
      subtitle: '',
      price_amount: 99,
      total_amount: 60000000,
      enabled: true,
      sort_order: 0,
      coding_enabled: true,
      coding_model_prefixes: ['claude-sonnet-*', 'codex*'],
      coding_window_5h_quota: 6000000,
      coding_window_week_quota: 22500000,
      coding_window_short_seconds: 18000,
      coding_window_long_seconds: 604800,
      coding_reset_limit: 0,
      coding_concurrency_limit: 4,
      coding_token_limit: 4,
      coding_team_seats: 0,
      coding_seat_token_limit: 0,
      coding_seat_concurrency_limit: 0,
      coding_rpm_limit: 0,
      allow_balance_pay: true,
      stripe_price_id: '',
      creem_product_id: '',
      waffo_pancake_product_id: '',
      max_purchase_per_user: 0,
      first_purchase_only: false,
      duration_unit: 'month',
      duration_value: 1,
      custom_seconds: 0,
    })
  })

  it('edits quota fields in display currency and converts back to quota units', () => {
    const draft = draftFromPlan(plan())
    expect(draft.totalAmount).toBe('120')
    expect(draft.window5hQuota).toBe('12')
    expect(draft.windowWeekQuota).toBe('45')

    const payload = buildUpdatePayload({
      ...draft,
      totalAmount: '50',
      window5hQuota: '5',
      windowWeekQuota: '20',
    })
    expect(payload.total_amount).toBe(25000000)
    expect(payload.coding_window_5h_quota).toBe(2500000)
    expect(payload.coding_window_week_quota).toBe(10000000)
  })

  it('accepts a valid enabled draft', () => {
    expect(validateCodingPlanDraft(draftFromPlan(plan()))).toEqual([])
  })

  it('rejects invalid coding fields only while enabled', () => {
    const base = draftFromPlan(plan())

    expect(
      validateCodingPlanDraft({ ...base, prefixesText: ' \n ' })
    ).toContain('At least one model prefix is required')
    expect(validateCodingPlanDraft({ ...base, prefixesText: '*' })).toContain(
      'Model prefix "*" would allow every model'
    )
    expect(validateCodingPlanDraft({ ...base, totalAmount: '0' })).toContain(
      'Coding Plan requires a monthly quota greater than 0'
    )
    expect(validateCodingPlanDraft({ ...base, window5hQuota: '0' })).toContain(
      'short window quota must be greater than 0'
    )
    expect(
      validateCodingPlanDraft({ ...base, windowWeekQuota: '0' })
    ).toContain('Weekly window quota must be greater than 0')
    expect(validateCodingPlanDraft({ ...base, window5hQuota: '50' })).toContain(
      'short window quota cannot exceed long window quota'
    )
    expect(
      validateCodingPlanDraft({ ...base, concurrencyLimit: '0' })
    ).toContain('Concurrency limit must be at least 1')
    expect(validateCodingPlanDraft({ ...base, tokenLimit: '0' })).toContain(
      'Token limit must be at least 1'
    )

    const disabled = {
      ...base,
      enabled: false,
      codingEnabled: false,
      prefixesText: '',
      window5hQuota: '0',
      windowWeekQuota: '0',
      concurrencyLimit: '0',
      tokenLimit: '0',
    }
    expect(validateCodingPlanDraft(disabled)).toEqual([])
  })

  it('rejects a draft whose common plus extra prefixes exceed the limit', () => {
    const base = draftFromPlan(plan())
    const common = Array.from({ length: 200 }, (_, i) => `m${i}`)
    expect(
      validateCodingPlanDraft(
        { ...base, prefixesText: 'extra-model' },
        { hasCommonModels: true, commonPrefixes: common }
      )
    ).toContain('Common and extra model prefixes cannot exceed 200 in total')
    // 与通用模型重复的前缀不重复计数。
    expect(
      validateCodingPlanDraft(
        { ...base, prefixesText: 'm1' },
        { hasCommonModels: true, commonPrefixes: common }
      )
    ).toEqual([])
  })

  it('rejects a sale-enabled draft without coding config', () => {
    const draft = {
      ...draftFromPlan(plan()),
      codingEnabled: false,
      enabled: true,
    }
    expect(validateCodingPlanDraft(draft)).toContain(
      'Only Coding Plan plans can be enabled'
    )
  })

  it('rejects invalid sale fields', () => {
    const base = draftFromPlan(plan())
    expect(validateCodingPlanDraft({ ...base, priceAmount: '0' })).toContain(
      'Coding Plan price must be greater than 0'
    )
    expect(
      validateCodingPlanDraft({ ...base, maxPurchasePerUser: '-1' })
    ).toContain('Purchase limit cannot be negative')
    expect(
      validateCodingPlanDraft({ ...base, maxPurchasePerUser: '1.5' })
    ).toContain('Purchase limit must be a whole number')
    expect(
      validateCodingPlanDraft({ ...base, subtitle: '字'.repeat(257) })
    ).toContain('Subscription plan subtitle must be 256 characters or fewer')
  })

  it('builds sale and payment fields with trimmed values', () => {
    const draft = {
      ...draftFromPlan(plan()),
      subtitle: '  For heavy usage  ',
      sortOrder: '5',
      maxPurchasePerUser: '2',
      firstPurchaseOnly: true,
      allowBalancePay: false,
      stripePriceId: ' price_123 ',
      creemProductId: ' prod_456 ',
      waffoPancakeProductId: ' PROD_789 ',
    }
    expect(buildUpdatePayload(draft)).toMatchObject({
      subtitle: 'For heavy usage',
      sort_order: 5,
      max_purchase_per_user: 2,
      first_purchase_only: true,
      allow_balance_pay: false,
      stripe_price_id: 'price_123',
      creem_product_id: 'prod_456',
      waffo_pancake_product_id: 'PROD_789',
    })
  })

  it('still validates basic plan fields while disabled', () => {
    const disabled = {
      ...draftFromPlan(plan()),
      enabled: false,
      codingEnabled: false,
      title: '  ',
      priceAmount: '10000',
      totalAmount: '-1',
    }
    const errors = validateCodingPlanDraft(disabled)
    expect(errors).toContain('Subscription plan title cannot be empty')
    expect(errors).toContain('Price cannot exceed 9999')
    expect(errors).toContain('Total quota cannot be negative')
    expect(errors).not.toContain(
      'Subscription plan title must be 128 characters or fewer'
    )
  })

  it('counts title length in code points like the backend rune check', () => {
    const base = draftFromPlan(plan())
    expect(
      validateCodingPlanDraft({ ...base, title: '字'.repeat(128) })
    ).toEqual([])
    expect(
      validateCodingPlanDraft({ ...base, title: '字'.repeat(129) })
    ).toContain('Subscription plan title must be 128 characters or fewer')
  })

  it('round-trips quota fields with a non-integer custom currency display', () => {
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CUSTOM',
        customCurrencySymbol: '¤',
        customCurrencyExchangeRate: 0.92,
      },
    })

    const base = draftFromPlan(plan())
    expect(Number(base.totalAmount)).toBeCloseTo(110.4, 10)
    expect(Number(base.window5hQuota)).toBeCloseTo(11.04, 10)
    expect(Number(base.windowWeekQuota)).toBeCloseTo(41.4, 10)
    expect(buildUpdatePayload(base)).toMatchObject({
      total_amount: 60000000,
      coding_window_5h_quota: 6000000,
      coding_window_week_quota: 22500000,
    })
  })

  it('round-trips quota fields under CNY display with a custom quotaPerUnit', () => {
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 7.2,
        quotaPerUnit: 1_000_000,
      },
    })

    const base = draftFromPlan(plan())
    expect(Number(base.totalAmount)).toBeCloseTo(432, 10)
    expect(Number(base.window5hQuota)).toBeCloseTo(43.2, 10)
    expect(Number(base.windowWeekQuota)).toBeCloseTo(162, 10)
    expect(buildUpdatePayload(base)).toMatchObject({
      total_amount: 60000000,
      coding_window_5h_quota: 6000000,
      coding_window_week_quota: 22500000,
    })
    expect(buildUpdatePayload({ ...base, totalAmount: '100' })).toMatchObject({
      total_amount: 13888889,
      coding_window_5h_quota: 6000000,
      coding_window_week_quota: 22500000,
    })
  })

  it('round-trips quota fields in TOKENS display mode', () => {
    useSystemConfigStore.getState().setConfig({
      currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'TOKENS' },
    })

    const base = draftFromPlan(plan())
    expect(base.totalAmount).toBe('60000000')
    expect(base.window5hQuota).toBe('6000000')
    expect(base.windowWeekQuota).toBe('22500000')
    expect(validateCodingPlanDraft(base)).toEqual([])
    expect(
      buildUpdatePayload({ ...base, windowWeekQuota: '30000000' })
    ).toMatchObject({
      total_amount: 60000000,
      coding_window_5h_quota: 6000000,
      coding_window_week_quota: 30000000,
    })
  })

  it('rejects a display amount that rounds down to zero internal quota', () => {
    const base = draftFromPlan(plan())
    expect(
      validateCodingPlanDraft({ ...base, totalAmount: '0.0000001' })
    ).toContain('Coding Plan requires a monthly quota greater than 0')
  })

  it('validates and builds custom subscription duration', () => {
    const base = draftFromPlan(plan())
    expect(
      validateCodingPlanDraft({ ...base, durationUnit: 'week' })
    ).toContain('Invalid subscription duration unit')
    expect(
      validateCodingPlanDraft({
        ...base,
        durationUnit: 'day',
        durationValue: '0',
      })
    ).toContain('Subscription duration must be greater than 0')
    expect(
      validateCodingPlanDraft({
        ...base,
        durationUnit: 'custom',
        customSeconds: '0',
      })
    ).toContain('Custom subscription duration must be greater than 0 seconds')
    expect(
      validateCodingPlanDraft({
        ...base,
        durationUnit: 'custom',
        durationValue: '1.5',
        customSeconds: '3600',
      })
    ).toEqual([])
    expect(
      buildUpdatePayload({
        ...base,
        durationUnit: 'day',
        durationValue: '7',
        customSeconds: '7200',
      })
    ).toMatchObject({
      duration_unit: 'day',
      duration_value: 7,
      custom_seconds: 0,
    })
    expect(
      buildUpdatePayload({
        ...base,
        durationUnit: 'custom',
        durationValue: '1.5',
        customSeconds: '7200',
      })
    ).toMatchObject({
      duration_unit: 'custom',
      duration_value: 0,
      custom_seconds: 7200,
    })
  })

  it('splits window durations into exact units and round-trips back to seconds', () => {
    expect(splitWindowSeconds(18000)).toEqual({ value: 5, unit: 'hour' })
    expect(splitWindowSeconds(604800)).toEqual({ value: 1, unit: 'week' })
    expect(splitWindowSeconds(5400)).toEqual({ value: 90, unit: 'minute' })
    expect(splitWindowSeconds(90)).toEqual({ value: 90, unit: 'second' })
    expect(splitWindowSeconds(86400)).toEqual({ value: 1, unit: 'day' })
  })

  it('validates custom window durations into sensible bounds', () => {
    const base = draftFromPlan(plan())
    expect(
      validateCodingPlanDraft({ ...base, shortWindowValue: '0' })
    ).toContain('Window duration must be greater than 0')
    expect(
      validateCodingPlanDraft({
        ...base,
        shortWindowValue: '30',
        shortWindowUnit: 'second',
      })
    ).toContain('short window duration must be at least 60 seconds')
    expect(
      validateCodingPlanDraft({
        ...base,
        longWindowValue: '367',
        longWindowUnit: 'day',
      })
    ).toContain('long window duration cannot exceed 366 days')
    expect(
      validateCodingPlanDraft({
        ...base,
        shortWindowValue: '8',
        shortWindowUnit: 'day',
        longWindowValue: '7',
        longWindowUnit: 'day',
      })
    ).toContain(
      'short window duration must be shorter than long window duration'
    )
    expect(validateCodingPlanDraft({ ...base, resetLimit: '-1' })).toContain(
      'reset limit cannot be negative'
    )
    expect(validateCodingPlanDraft({ ...base, resetLimit: '101' })).toContain(
      'reset limit cannot exceed 100'
    )
    expect(
      validateCodingPlanDraft({
        ...base,
        shortWindowValue: '2',
        shortWindowUnit: 'hour',
        longWindowValue: '3',
        longWindowUnit: 'day',
        resetLimit: '5',
      })
    ).toEqual([])
  })

  it('builds custom window seconds and reset limit', () => {
    const base = draftFromPlan(plan())
    const payload = buildUpdatePayload({
      ...base,
      shortWindowValue: '2',
      shortWindowUnit: 'hour',
      longWindowValue: '3',
      longWindowUnit: 'day',
      resetLimit: '2',
    })
    expect(payload).toMatchObject({
      coding_window_short_seconds: 7200,
      coding_window_long_seconds: 259200,
      coding_reset_limit: 2,
    })
  })

  it('validates the per-minute rate limit range and keeps 0 as unlimited', () => {
    const base = draftFromPlan(plan({ coding_rpm_limit: 60 }))
    expect(base.rpmLimit).toBe('60')
    expect(validateCodingPlanDraft(base)).toEqual([])
    expect(validateCodingPlanDraft({ ...base, rpmLimit: '0' })).toEqual([])
    expect(validateCodingPlanDraft({ ...base, rpmLimit: '-1' })).toContain(
      'Requests per minute limit must be between 0 and 100000'
    )
    expect(validateCodingPlanDraft({ ...base, rpmLimit: '100001' })).toContain(
      'Requests per minute limit must be between 0 and 100000'
    )
    expect(validateCodingPlanDraft({ ...base, rpmLimit: '1.5' })).toContain(
      'Enter a whole number'
    )
  })

  it('matches models against exact and wildcard allowlist prefixes', () => {
    const prefixes = ['claude-sonnet-*', 'codex*', 'kimi-k2']
    expect(modelCoveredByPrefixes(prefixes, 'Claude-Sonnet-4-5')).toBe(true)
    expect(modelCoveredByPrefixes(prefixes, 'codex-mini')).toBe(true)
    expect(modelCoveredByPrefixes(prefixes, 'kimi-k2')).toBe(true)
    expect(modelCoveredByPrefixes(prefixes, 'kimi-k2-turbo')).toBe(false)
    expect(modelCoveredByPrefixes(prefixes, 'gpt-5-codex')).toBe(false)
    expect(modelCoveredByPrefixes(['*'], 'anything')).toBe(false)
  })

  it('allows an empty extra allowlist when common models are configured', () => {
    const base = draftFromPlan(plan())
    expect(validateCodingPlanDraft({ ...base, prefixesText: '' })).toContain(
      'At least one model prefix is required'
    )
    expect(
      validateCodingPlanDraft(
        { ...base, prefixesText: '' },
        { hasCommonModels: true }
      )
    ).toEqual([])
  })

  it('rejects oversized or too many model allowlist entries', () => {
    const base = draftFromPlan(plan())
    expect(
      validateCodingPlanDraft({
        ...base,
        prefixesText: 'a'.repeat(129),
      })
    ).toContain('Model prefix must be 128 characters or fewer')
    const tooMany = Array.from(
      { length: 201 },
      (_, index) => `m-${index}`
    ).join('\n')
    expect(
      validateCodingPlanDraft({ ...base, prefixesText: tooMany })
    ).toContain('At most 200 model prefixes are allowed')
  })
})

it.each([
  ['', null],
  ['  ', null],
  [null, null],
  ['invalid', null],
  ['Infinity', null],
  ['0x10', null],
  ['1,000', null],
  ['1_000', null],
  ['NaN', null],
  ['1e999', null],
  ['5', 5],
  [' 5 ', 5],
  ['5.0', 5],
  ['.5', 0.5],
  ['1.', 1],
  ['-2', -2],
  ['+3', 3],
  ['1e3', 1000],
  ['0', 0],
  ['1.5', 1.5],
])('parses draft number %s as %s', (value, expected) => {
  expect(parseDraftNumber(value as string)).toBe(expected)
})

it('compares numeric input by its value and keeps empty input distinct', () => {
  const base = draftFromPlan(plan())
  expect(serializeDraft({ ...base, rpmLimit: '' })).not.toBe(
    serializeDraft({ ...base, rpmLimit: '0' })
  )
  expect(serializeDraft({ ...base, rpmLimit: ' 5' })).toBe(
    serializeDraft({ ...base, rpmLimit: '5' })
  )
  expect(serializeDraft({ ...base, rpmLimit: '5.0' })).toBe(
    serializeDraft({ ...base, rpmLimit: '5' })
  )
  expect(serializeDraft({ ...base, shortWindowValue: '' })).not.toBe(
    serializeDraft({ ...base, shortWindowValue: '0' })
  )
  expect(
    serializeDraft({ ...base, longWindowValue: '1', longWindowUnit: 'week' })
  ).toBe(
    serializeDraft({ ...base, longWindowValue: '7', longWindowUnit: 'day' })
  )
})

it('assigns number and cross-field errors to the corresponding fields', () => {
  const base = draftFromPlan(plan())
  expect(validateCodingPlanDraftFields({ ...base, rpmLimit: '' })).toEqual([
    { field: 'rpmLimit', key: 'Enter a number' },
  ])
  expect(validateCodingPlanDraftFields({ ...base, rpmLimit: '0' })).toEqual([])
  expect(validateCodingPlanDraftFields({ ...base, rpmLimit: '1.5' })).toEqual([
    { field: 'rpmLimit', key: 'Enter a whole number' },
  ])
  expect(
    validateCodingPlanDraftFields({
      ...base,
      shortWindowValue: '1',
      shortWindowUnit: 'week',
      longWindowValue: '1',
      longWindowUnit: 'day',
      window5hQuota: '50',
    })
  ).toEqual([
    {
      field: 'windowDuration',
      key: 'short window duration must be shorter than long window duration',
    },
    {
      field: 'windowQuota',
      key: 'short window quota cannot exceed long window quota',
    },
  ])
})

it('ignores cleared custom seconds when switching back to a monthly plan', () => {
  const base = draftFromPlan(
    plan({ duration_unit: 'month', custom_seconds: 7200 })
  )
  const edited = { ...base, customSeconds: '' }
  expect(serializeDraft(edited)).toBe(serializeDraft(base))
  const custom = { ...edited, durationUnit: 'custom' }
  expect(serializeDraft(custom)).not.toBe(serializeDraft(base))
  expect(serializeDraft({ ...custom, durationUnit: 'month' })).toBe(
    serializeDraft(base)
  )
})

it('keeps team settings in the payload while Coding stays enabled, including a toggle back before save', () => {
  const base = draftFromPlan(
    plan({
      coding_team_seats: 4,
      coding_seat_token_limit: 3,
      coding_seat_concurrency_limit: 2,
    })
  )
  const disabled = { ...base, codingEnabled: false, enabled: false }
  expect(buildUpdatePayload(disabled)).toMatchObject({
    coding_team_seats: 0,
    coding_seat_token_limit: 0,
    coding_seat_concurrency_limit: 0,
  })
  for (const draft of [
    { ...base, title: 'New title' },
    { ...base, enabled: false },
    { ...disabled, codingEnabled: true },
  ]) {
    const payload = buildUpdatePayload(draft)
    expect(payload).toMatchObject({
      coding_team_seats: 4,
      coding_seat_token_limit: 3,
      coding_seat_concurrency_limit: 2,
    })
  }
})

it('reads team fields and emits them in the update payload', () => {
  const draft = draftFromPlan(
    plan({
      coding_team_seats: 10,
      coding_seat_token_limit: 3,
      coding_seat_concurrency_limit: 2,
      coding_concurrency_limit: 4,
      coding_token_limit: 30,
    })
  )
  expect(draft.teamSeats).toBe('10')
  expect(draft.seatTokenLimit).toBe('3')
  expect(draft.seatConcurrencyLimit).toBe('2')
  expect(validateCodingPlanDraft(draft)).toEqual([])
  expect(buildUpdatePayload(draft)).toMatchObject({
    coding_team_seats: 10,
    coding_seat_token_limit: 3,
    coding_seat_concurrency_limit: 2,
    coding_token_limit: 30,
  })
  // Team 值从有到无：清成 0 仍会随 payload 提交（后端据此把套餐改回个人版）。
  expect(
    buildUpdatePayload({ ...draft, teamSeats: '0', seatConcurrencyLimit: '0' })
  ).toMatchObject({
    coding_team_seats: 0,
    coding_seat_concurrency_limit: 0,
  })
})

it('treats whitespace and leading zeros in team fields as not dirty', () => {
  const base = draftFromPlan(
    plan({ coding_team_seats: 10, coding_seat_token_limit: 3 })
  )
  const edited = {
    ...base,
    teamSeats: ' 010 ',
    seatTokenLimit: '3 ',
    seatConcurrencyLimit: ' 0 ',
  }
  expect(serializeDraft(edited)).toBe(serializeDraft(base))
})

it('validates team and per-group limits like the backend', () => {
  const base = draftFromPlan(
    plan({
      coding_team_seats: 10,
      coding_seat_token_limit: 3,
      coding_token_limit: 30,
    })
  )
  expect(validateCodingPlanDraft({ ...base, teamSeats: '1' })).toContain(
    'Coding Plan team seats must be 0 or between 2 and 100'
  )
  expect(validateCodingPlanDraft({ ...base, teamSeats: '101' })).toContain(
    'Coding Plan team seats must be 0 or between 2 and 100'
  )
  expect(validateCodingPlanDraft({ ...base, teamSeats: '2' })).toEqual([])
  expect(
    validateCodingPlanDraft({ ...base, teamSeats: '100', tokenLimit: '100' })
  ).toEqual([])
  expect(validateCodingPlanDraft({ ...base, teamSeats: '2.5' })).toContain(
    'Enter a whole number'
  )
  expect(
    validateCodingPlanDraft({ ...base, seatTokenLimit: '1001' })
  ).toContain('Coding Plan seat token limit must be between 0 and 1000')
  expect(validateCodingPlanDraft({ ...base, seatTokenLimit: '-1' })).toContain(
    'Coding Plan seat token limit must be between 0 and 1000'
  )
  expect(
    validateCodingPlanDraft({ ...base, seatConcurrencyLimit: '1001' })
  ).toContain('Coding Plan seat concurrency limit must be between 0 and 1000')
  // 席位并发上限需要团队分组，且不能超过订阅并发上限。
  expect(
    validateCodingPlanDraft({
      ...base,
      teamSeats: '0',
      seatConcurrencyLimit: '2',
    })
  ).toContain('Coding Plan seat concurrency limit requires team seats')
  expect(
    validateCodingPlanDraft({ ...base, seatConcurrencyLimit: '5' })
  ).toContain(
    'Coding Plan seat concurrency limit cannot exceed the subscription concurrency limit'
  )
  expect(
    validateCodingPlanDraft({ ...base, seatConcurrencyLimit: '4' })
  ).toEqual([])
  // Key 总数上限不能低于团队分组数或每组 Key 上限。
  expect(validateCodingPlanDraft({ ...base, tokenLimit: '4' })).toContain(
    'Coding Plan token limit cannot be lower than team seats or the seat token limit'
  )
  expect(
    validateCodingPlanDraft({
      ...base,
      teamSeats: '0',
      seatTokenLimit: '5',
      tokenLimit: '4',
    })
  ).toContain(
    'Coding Plan token limit cannot be lower than team seats or the seat token limit'
  )
  // 关闭 Coding 时清零三项（既有行为）且不再校验 Team 字段。
  const disabled = {
    ...base,
    enabled: false,
    codingEnabled: false,
    teamSeats: '1',
    seatTokenLimit: '9',
  }
  expect(validateCodingPlanDraft(disabled)).toEqual([])
  expect(buildUpdatePayload(disabled)).toMatchObject({
    coding_team_seats: 0,
    coding_seat_token_limit: 0,
    coding_seat_concurrency_limit: 0,
  })
})
