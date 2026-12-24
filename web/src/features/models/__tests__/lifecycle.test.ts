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

import { toIntlLocale } from '@/i18n/languages'
import { parseTimestampFromInput } from '@/lib/format'

import {
  discountRate,
  localDateTime,
  lifecycleCounts,
  matchesLifecycle,
  promotionSchema,
  settingsSchema,
  splitScope,
  type LifecycleModel,
} from '../lib/lifecycle'

describe('promotion values', () => {
  it('preserves local wall time and whole Unix seconds', () => {
    const seconds = Math.floor(
      new Date(2026, 11, 24, 9, 7, 31).getTime() / 1000
    )
    expect(localDateTime(seconds)).toBe('2026-12-24T09:07:31')
    expect(parseTimestampFromInput(localDateTime(seconds))).toBe(seconds)
    expect(parseTimestampFromInput('2026-12-24T09:07:31.950')).toBe(seconds)
    expect(localDateTime(0)).toBe('')
  })
  it.each([
    ['zhCN', 0.8, '8'],
    ['zhTW', 0.85, '8.5'],
    ['zhCN', 0.812345, '8.12345'],
    ['zhCN', 0.07, '0.7'],
    ['zhTW', 1, '10'],
    ['fr', 0.8, '0,8'],
    ['ru', 0.8, '0,8'],
    ['ja', 0.8, '0.8'],
    ['vi', 0.8, '0,8'],
    ['en', 0.8, '0.8'],
    ['bad_locale', 0.8, '0.8'],
  ] as const)(
    'formats %s factor %s without rounding away precision',
    (lang, factor, expected) => {
      expect(discountRate(factor, toIntlLocale(lang) ?? 'en')).toBe(expected)
    }
  )
  it('normalizes repeated scopes and treats blank input as unrestricted', () => {
    expect(splitScope(' a, b\r\na，c, ,d ')).toEqual(['a', 'b', 'c', 'd'])
    expect(splitScope(' ,\n')).toEqual([])
  })
  const draft = {
    name: ' winter ',
    theme: '',
    copy: '',
    factor: 0.01,
    scope_models: '',
    groups: '',
    start_at: '2026-12-23T23:59',
    end_at: '2026-12-24T00:00',
    enabled: false,
    priority: 0,
    per_user_day_quota: 0,
    total_budget: 0,
  }
  it('accepts the minimum factor and trims the required name', () => {
    expect(promotionSchema.parse(draft).name).toBe('winter')
  })
  it.each([
    { name: ' ' },
    { factor: 0 },
    { factor: 1.01 },
    { priority: 1.5 },
    { total_budget: -1 },
    { start_at: '' },
    { end_at: draft.start_at },
  ])('rejects invalid promotion input %j', (patch) => {
    expect(promotionSchema.safeParse({ ...draft, ...patch }).success).toBe(
      false
    )
  })
})

describe('lifecycle policy', () => {
  it('allows equal notice periods and rejects invalid thresholds', () => {
    const options = {
      new_days: 1,
      unused_days: 3650,
      warn_days: 7,
      urgent_days: 7,
      grace_days: 1,
      auto_retire_mode: 'recommend',
    }
    expect(settingsSchema.safeParse(options).success).toBe(true)
    for (const patch of [
      { new_days: 0 },
      { unused_days: 3651 },
      { grace_days: 1.1 },
      { urgent_days: 8 },
      { auto_retire_mode: 'other' },
    ]) {
      expect(settingsSchema.safeParse({ ...options, ...patch }).success).toBe(
        false
      )
    }
  })
  it('counts the union of recommendations and warnings once and keeps hidden states separate', () => {
    const models: LifecycleModel[] = (
      ['warn', 'urgent', 'auto', 'new', 'retired', 'pending', 'sale'] as const
    ).map((state) => ({
      model_name: state,
      lifecycle: { state, days_left: null },
      listed_at: 0,
      last_used_at: 0,
      auto_retire_pinned: false,
      release_date: '',
      sunset_date: '',
      protected: state === 'sale',
      recommend_retire: state === 'warn' || state === 'new',
    }))
    const counts = lifecycleCounts({
      models,
      summary: {
        warn: 1,
        urgent: 1,
        auto: 1,
        new: 1,
        retired: 1,
        pending: 1,
        sale: 1,
        protected: 1,
        recommend_retire: 2,
      },
      scan: {
        at: 0,
        ready: false,
        status: {
          at: 0,
          total_calls: 0,
          active_models: 0,
          updated_models: 0,
          duration_ms: 0,
        },
      },
    })
    expect(counts).toMatchObject({ all: 7, attention: 4, warnings: 3 })
    expect(
      models
        .filter((row) => matchesLifecycle(row, 'attention'))
        .map((row) => row.model_name)
    ).toEqual(['warn', 'urgent', 'auto', 'new'])
    for (const filter of Object.keys(counts) as (keyof typeof counts)[]) {
      expect(
        models.filter((row) => matchesLifecycle(row, filter))
      ).toHaveLength(counts[filter])
    }
  })
})
