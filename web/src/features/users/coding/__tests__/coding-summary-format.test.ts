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
import { createInstance } from 'i18next'
import { describe, expect, it } from 'vitest'

import {
  hasIndependentShortWindow,
  ratioPercent,
  splitWalletUsage,
  summaryHeadlineMetric,
} from '../format'
import type { UserCodingSummary } from '../types'
import {
  shortWindowMode,
  sourceLabelKey,
  windowDurationText,
} from '../view-utils'

function makeSummary(
  patch: Partial<UserCodingSummary> = {}
): UserCodingSummary {
  return {
    active_count: 1,
    total_count: 1,
    plan_titles: 'Pro',
    primary_sub_id: 4,
    primary_plan_id: 4,
    amount_total: 100000000,
    amount_used: 99978117,
    short_window_quota: 100000000,
    short_window_used: 50000000,
    short_window_seconds: 18000,
    short_window_pct: 50,
    long_window_quota: 100000000,
    long_window_used: 50000000,
    long_window_pct: 50,
    window_available: true,
    concurrency_limit: 8,
    concurrency_active: 0,
    token_active: 1,
    token_limit: 8,
    team_seats: 0,
    seats_used: 0,
    end_time: 1790000000,
    has_any_sub: true,
    all_time_used_quota: 99978117,
    peak_plan_title: 'Pro',
    peak_window_kind: 'long',
    peak_window_quota: 100000000,
    peak_window_used: 50000000,
    peak_window_pct: 50,
    peak_window_seconds: 604800,
    ...patch,
  }
}

describe('wallet vs Token Plan usage split', () => {
  it('subtracts Token Plan consumption from users.used_quota to isolate wallet billing', () => {
    expect(splitWalletUsage(1151523726, 1151523726)).toEqual({
      walletUsed: 0,
      drift: 0,
    })
    expect(splitWalletUsage(75500000 + 108286, 108286)).toEqual({
      walletUsed: 75500000,
      drift: 0,
    })
  })

  it('clamps transient batch-sync drift to zero and reports drift amount', () => {
    expect(splitWalletUsage(1000, 1300)).toEqual({
      walletUsed: 0,
      drift: 300,
    })
  })
})

describe('short window independence logic', () => {
  it('detects an independent short window only when short quota is strictly smaller than long quota', () => {
    expect(hasIndependentShortWindow(2500000, 25000000)).toBe(true)
    expect(hasIndependentShortWindow(100000000, 100000000)).toBe(false)
    expect(shortWindowMode(100000000, 100000000)).toBe('equal_to_long')
    expect(shortWindowMode(2500000, 25000000)).toBe('independent')
  })

  it('uses peak_window_* per-subscription peak instead of averaging multiple plans', () => {
    const indep = summaryHeadlineMetric(
      makeSummary({
        peak_window_kind: 'short',
        peak_window_quota: 10,
        peak_window_used: 2,
        peak_window_pct: 20,
        peak_plan_title: 'Pro',
      }),
      'S',
      'L',
      'T'
    )
    expect(indep?.kind).toBe('short')
    expect(indep?.label).toBe('S')
    expect(indep?.planTitle).toBe('Pro')

    const equal = summaryHeadlineMetric(
      makeSummary({
        peak_window_kind: 'long',
        peak_window_pct: 42,
        peak_plan_title: 'Max',
      }),
      'S',
      'L',
      'T'
    )
    expect(equal?.kind).toBe('long')
    expect(equal?.percent).toBe(42)
  })

  it('prioritizes plan total quota when period quota is exhausted', () => {
    const m = summaryHeadlineMetric(
      makeSummary({ amount_used: 100000000, amount_total: 100000000, peak_window_pct: 12, peak_window_quota: 50000000, peak_window_used: 6000000 }),
      'S',
      'L',
      'T'
    )
    expect(m?.kind).toBe('total')
    expect(m?.label).toBe('T')
    expect(m?.percent).toBe(100)
  })

  it('falls back to period quota when peak_window_quota is zero and returns null without active plan', () => {
    const noGate = summaryHeadlineMetric(
      makeSummary({ peak_window_quota: 0, amount_used: 50, amount_total: 200 }),
      'S',
      'L',
      'T'
    )
    expect(noGate?.label).toBe('T')
    expect(noGate?.percent).toBe(25)
    expect(
      summaryHeadlineMetric(makeSummary({ active_count: 0 }), 'S', 'L', 'T')
    ).toBeNull()
  })
})

describe('formatting helpers', () => {
  it('formats window durations using translated units and ratioPercent clamps bounds', () => {
    const i18n = createInstance()
    void i18n.init({
      lng: 'en',
      resources: { en: { translation: { hours: 'h', weeks: 'w' } } },
      initAsync: false,
    })
    expect(windowDurationText(18000, i18n.t.bind(i18n))).toBe('5 h')
    expect(windowDurationText(604800, i18n.t.bind(i18n))).toBe('1 w')
    expect(ratioPercent(150, 100)).toBe(100)
    expect(ratioPercent(0, 0)).toBe(0)
    expect(sourceLabelKey('balance')).toBe('Balance payment')
    expect(sourceLabelKey('')).toBe('-')
  })
})
