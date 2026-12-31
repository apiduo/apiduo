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
import { useMemo } from 'react'

import { formatQuota } from '@/lib/format'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
  type CurrencyConfig,
} from '@/stores/system-config-store'

import { formatPlanPrice } from './format'
import { useCurrentSiteContext } from './site-context'

/** 独立页面展示币种模式：inherit 跟随站点「货币与展示」设置。 */
export type CodingPlanCurrencyMode = 'inherit' | 'USD' | 'CNY' | 'CUSTOM'

export type CodingPlanCurrencySetting = {
  mode: CodingPlanCurrencyMode
  /** 仅 CUSTOM 使用，如 HK$。 */
  symbol?: string
  /** 1 USD 可兑换的目标币种数量；CNY 为 0 时沿用站点 USD 汇率。 */
  rate?: number
}

export const DEFAULT_CODING_PLAN_CURRENCY: CodingPlanCurrencySetting = {
  mode: 'inherit',
}

export const CODING_PLAN_CURRENCY_MAX_RATE = 1000000
export const CODING_PLAN_CURRENCY_MAX_SYMBOL_LENGTH = 8

function parseRate(value: unknown): number {
  if (typeof value === 'number' && Number.isFinite(value) && value >= 0) {
    return value
  }
  if (typeof value === 'string') {
    const parsed = Number(value)
    if (Number.isFinite(parsed) && parsed >= 0) return parsed
  }
  return 0
}

/** 解析 /api/status 或管理接口返回的展示币种配置；非法或缺省回落跟随站点。 */
export function normalizeCodingPlanCurrencySetting(
  value: unknown
): CodingPlanCurrencySetting {
  if (!value || typeof value !== 'object') {
    return { ...DEFAULT_CODING_PLAN_CURRENCY }
  }
  const record = value as Record<string, unknown>
  const rawMode =
    typeof record.mode === 'string' ? record.mode.trim().toLowerCase() : ''
  if (rawMode === 'usd') return { mode: 'USD' }
  if (rawMode === 'cny') {
    const rate = parseRate(record.rate)
    return rate > 0 && rate <= CODING_PLAN_CURRENCY_MAX_RATE
      ? { mode: 'CNY', rate }
      : { mode: 'CNY' }
  }
  if (rawMode === 'custom') {
    const symbol = typeof record.symbol === 'string' ? record.symbol.trim() : ''
    const rate = parseRate(record.rate)
    if (
      symbol &&
      [...symbol].length <= CODING_PLAN_CURRENCY_MAX_SYMBOL_LENGTH &&
      rate > 0 &&
      rate <= CODING_PLAN_CURRENCY_MAX_RATE
    ) {
      return { mode: 'CUSTOM', symbol, rate }
    }
  }
  return { ...DEFAULT_CODING_PLAN_CURRENCY }
}

type DisplaySpec =
  | { kind: 'currency'; currencyCode: 'USD' | 'CNY'; rate: number }
  | { kind: 'custom'; symbol: string; rate: number }

function resolveQuotaPerUnit(
  currency?: Partial<CurrencyConfig> | null
): number {
  const value = currency?.quotaPerUnit
  return typeof value === 'number' && Number.isFinite(value) && value > 0
    ? value
    : DEFAULT_CURRENCY_CONFIG.quotaPerUnit
}

function resolveDisplaySpec(
  setting: CodingPlanCurrencySetting,
  currency?: Partial<CurrencyConfig> | null
): DisplaySpec | null {
  if (setting.mode === 'USD') {
    return { kind: 'currency', currencyCode: 'USD', rate: 1 }
  }
  if (setting.mode === 'CNY') {
    const globalRate =
      typeof currency?.usdExchangeRate === 'number' &&
      Number.isFinite(currency.usdExchangeRate) &&
      currency.usdExchangeRate > 0
        ? currency.usdExchangeRate
        : DEFAULT_CURRENCY_CONFIG.usdExchangeRate
    const rate = setting.rate && setting.rate > 0 ? setting.rate : globalRate
    return { kind: 'currency', currencyCode: 'CNY', rate }
  }
  if (setting.mode === 'CUSTOM') {
    const symbol = setting.symbol?.trim()
    const rate = setting.rate && setting.rate > 0 ? setting.rate : 0
    if (symbol && rate > 0) return { kind: 'custom', symbol, rate }
  }
  return null
}

/** 与上游 formatCurrencyValue 相同的展示口径：>=1 用大额小数位，<1 用小额小数位。 */
function formatAmount(
  value: number,
  spec: DisplaySpec,
  digitsLarge: number,
  digitsSmall: number
): string {
  if (!Number.isFinite(value)) return '-'
  const converted = value * spec.rate
  const abs = Math.abs(converted)
  const digits = abs >= 1 ? digitsLarge : digitsSmall
  const threshold = 10 ** -digits
  let adjusted = converted
  if (converted !== 0 && abs < threshold) {
    adjusted = converted > 0 ? threshold : -threshold
  }

  if (spec.kind === 'currency') {
    return new Intl.NumberFormat(undefined, {
      style: 'currency',
      currency: spec.currencyCode,
      currencyDisplay: 'narrowSymbol',
      minimumFractionDigits: 0,
      maximumFractionDigits: digits,
    }).format(adjusted)
  }

  const decimal = new Intl.NumberFormat(undefined, {
    minimumFractionDigits: 0,
    maximumFractionDigits: digits,
  }).format(adjusted)
  return `${spec.symbol} ${decimal}`
}

export type CodingPlanMoney = {
  /** true 表示独立页面配置了覆盖币种；false 时沿用站点全局币种格式。 */
  overridden: boolean
  displaySpec?: DisplaySpec
  /** 站点每 1 USD 对应的 raw quota（与 formatQuota 同一口径，供额度倍率派生使用）。 */
  quotaPerUnit: number
  formatPrice: (amountUSD: number | null | undefined) => string
  formatQuota: (quota: number | null | undefined) => string
}

/**
 * 解析 Token Plan 独立页面（落地页 / 控制台）的金额与额度格式化器。
 *
 * - inherit（默认）或脏值：直接复用站点全局 formatPlanPrice / formatQuota。
 * - USD / CNY / CUSTOM：仅影响页面展示，换算为 USD 后再按覆盖币种输出。
 */
export function resolveCodingPlanMoney(
  setting?: CodingPlanCurrencySetting | null,
  currency?: Partial<CurrencyConfig> | null
): CodingPlanMoney {
  const normalized = normalizeCodingPlanCurrencySetting(setting)
  const spec = resolveDisplaySpec(normalized, currency)
  const perUnit = resolveQuotaPerUnit(currency)
  if (!spec) {
    return {
      overridden: false,
      quotaPerUnit: perUnit,
      formatPrice: (amountUSD) =>
        amountUSD == null ? '-' : formatPlanPrice(amountUSD),
      formatQuota: (quota) => (quota == null ? '-' : formatQuota(quota)),
    }
  }
  return {
    overridden: true,
    displaySpec: spec,
    quotaPerUnit: perUnit,
    formatPrice: (amountUSD) =>
      amountUSD == null ? '-' : formatAmount(amountUSD, spec, 2, 2),
    formatQuota: (quota) =>
      quota == null ? '-' : formatAmount(quota / perUnit, spec, 2, 4),
  }
}

/** 订阅展示币种配置与站点全局货币配置；配置加载完成后自动刷新格式。 */
export function useCodingPlanMoney(): CodingPlanMoney & {
  creditMode: boolean
  unitLabel: string
} {
  const setting = useSystemConfigStore(
    (state) => state.config.codingPlanCurrency
  )
  const currency = useSystemConfigStore((state) => state.config.currency)
  const siteContext = useCurrentSiteContext()
  const baseMoney = useMemo(
    () => resolveCodingPlanMoney(setting, currency),
    [setting, currency]
  )
  return useMemo(() => {
    if (siteContext && siteContext.unit.kind === 'credits') {
      const q =
        siteContext.unit.quota_per_unit > 0
          ? siteContext.unit.quota_per_unit
          : 500000
      const unitLabel = siteContext.unit.unit_label || '积分'
      const fmtUnit = (n: number) => {
        const rounded = Math.round(n * 100) / 100
        return `${rounded.toLocaleString(undefined, { maximumFractionDigits: 2 })} ${unitLabel}`
      }
      return {
        overridden: true,
        creditMode: true,
        unitLabel,
        quotaPerUnit: q,
        // Price is ALWAYS RMB sale price (never converted to credits).
        formatPrice: (amountUSD) =>
          amountUSD == null || !Number.isFinite(amountUSD)
            ? '-'
            : `¥${Number(amountUSD.toFixed(2)).toLocaleString()}`,
        // Quota is internal quota -> divide by Q to display credits.
        formatQuota: (quota) =>
          quota == null || !Number.isFinite(quota) ? '-' : fmtUnit(quota / q),
      }
    }
    return {
      ...baseMoney,
      creditMode: false,
      unitLabel: '元额度',
    }
  }, [baseMoney, siteContext])
}
