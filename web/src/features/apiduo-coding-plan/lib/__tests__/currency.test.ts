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
  DEFAULT_CURRENCY_CONFIG,
  type CurrencyConfig,
} from '@/stores/system-config-store'

import {
  normalizeCodingPlanCurrencySetting,
  resolveCodingPlanMoney,
} from '../currency'

const USD_CURRENCY: CurrencyConfig = {
  ...DEFAULT_CURRENCY_CONFIG,
  quotaPerUnit: 500000,
  usdExchangeRate: 7.2,
}

describe('normalizeCodingPlanCurrencySetting', () => {
  it('defaults to inherit for missing or malformed values', () => {
    expect(normalizeCodingPlanCurrencySetting(undefined)).toEqual({
      mode: 'inherit',
    })
    expect(normalizeCodingPlanCurrencySetting(null)).toEqual({
      mode: 'inherit',
    })
    expect(normalizeCodingPlanCurrencySetting({ mode: 'EUR' })).toEqual({
      mode: 'inherit',
    })
    expect(normalizeCodingPlanCurrencySetting({ mode: 'custom' })).toEqual({
      mode: 'inherit',
    })
  })

  it('accepts USD, CNY and custom settings', () => {
    expect(normalizeCodingPlanCurrencySetting({ mode: 'usd' })).toEqual({
      mode: 'USD',
    })
    expect(
      normalizeCodingPlanCurrencySetting({ mode: 'CNY', rate: 7.3 })
    ).toEqual({ mode: 'CNY', rate: 7.3 })
    expect(
      normalizeCodingPlanCurrencySetting({ mode: 'CNY', rate: 0 })
    ).toEqual({ mode: 'CNY' })
    expect(
      normalizeCodingPlanCurrencySetting({
        mode: 'custom',
        symbol: ' HK$ ',
        rate: 8,
      })
    ).toEqual({ mode: 'CUSTOM', symbol: 'HK$', rate: 8 })
    expect(
      normalizeCodingPlanCurrencySetting({
        mode: 'CUSTOM',
        symbol: '123456789',
        rate: 8,
      })
    ).toEqual({ mode: 'inherit' })
  })
})

describe('resolveCodingPlanMoney', () => {
  it('falls back to the site-wide formatters when inheriting', () => {
    const money = resolveCodingPlanMoney({ mode: 'inherit' }, USD_CURRENCY)
    expect(money.overridden).toBe(false)
    expect(money.formatPrice(29)).toBe('$29')
    expect(money.formatQuota(50000000)).toBe('$100')
    expect(money.formatPrice(null)).toBe('-')
    expect(money.formatQuota(undefined)).toBe('-')
  })

  it('formats prices and quotas in USD when overridden to USD', () => {
    const money = resolveCodingPlanMoney({ mode: 'USD' }, USD_CURRENCY)
    expect(money.overridden).toBe(true)
    expect(money.formatPrice(29)).toBe('$29')
    expect(money.formatQuota(50000000)).toBe('$100')
    expect(money.formatQuota(5000000)).toBe('$10')
  })

  it('uses the explicit CNY rate and falls back to the site exchange rate', () => {
    const explicit = resolveCodingPlanMoney(
      { mode: 'CNY', rate: 7.3 },
      USD_CURRENCY
    )
    expect(explicit.formatPrice(29)).toBe('¥211.7')
    expect(explicit.formatQuota(50000000)).toBe('¥730')

    const followSiteRate = resolveCodingPlanMoney({ mode: 'CNY' }, USD_CURRENCY)
    expect(followSiteRate.formatPrice(29)).toBe('¥208.8')
    expect(followSiteRate.formatQuota(5000000)).toBe('¥72')
  })

  it('formats custom currencies with a symbol and rate', () => {
    const money = resolveCodingPlanMoney(
      { mode: 'CUSTOM', symbol: 'HK$', rate: 8 },
      USD_CURRENCY
    )
    expect(money.overridden).toBe(true)
    expect(money.formatPrice(29)).toBe('HK$ 232')
    expect(money.formatQuota(50000000)).toBe('HK$ 800')
    expect(money.formatPrice(0.01)).toBe('HK$ 0.08')
  })
})
