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
import type { TFunction } from 'i18next'

import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { formatTimestampToDate } from '@/lib/format'

import { DEFAULT_SHORT_WINDOW_SECONDS } from './draft'

/** 计划价格按系统计费货币格式展示（金额以 USD 存储，不随配额展示切到 token）。 */
export function formatPlanPrice(amount: number): string {
  return formatBillingCurrencyFromUSD(amount, {
    digitsLarge: 2,
    digitsSmall: 2,
    abbreviate: false,
  })
}

/** 订阅时长（有效期）展示，口径与订阅管理页的 formatDuration 一致。 */
export function formatCodingPlanDuration(
  plan: {
    duration_unit?: string
    duration_value?: number
    custom_seconds?: number
  },
  t: TFunction
): string {
  const unit = plan.duration_unit || 'month'
  const value = plan.duration_value || 1
  if (unit === 'custom') {
    const seconds = plan.custom_seconds || 0
    if (seconds >= 86400) return `${Math.floor(seconds / 86400)} ${t('days')}`
    if (seconds >= 3600) return `${Math.floor(seconds / 3600)} ${t('hours')}`
    return `${seconds} ${t('seconds')}`
  }
  const unitLabels: Record<string, string> = {
    year: t('years'),
    month: t('months'),
    day: t('days'),
    hour: t('hours'),
  }
  return `${value} ${unitLabels[unit] || unit}`
}

// 仅在能确认两窗额度为同一正整数时省略短窗数值，异常快照保留原展示。
export function formatCodingShortWindowExemption(
  snapshot: {
    coding_window_5h_quota: number
    coding_window_week_quota: number
    coding_window_short_seconds: number
  },
  t: TFunction
): string | null {
  const quota = snapshot.coding_window_5h_quota
  if (
    !Number.isSafeInteger(quota) ||
    quota <= 0 ||
    quota !== snapshot.coding_window_week_quota
  ) {
    return null
  }
  return snapshot.coding_window_short_seconds === DEFAULT_SHORT_WINDOW_SECONDS
    ? t('No 5-hour limit')
    : t('No separate short window limit')
}

/** 滚动窗口时长展示（如 5 hours / 7 days / 90 minutes / 45 seconds）。 */
export function formatCodingWindowDuration(
  seconds: number,
  t: TFunction
): string {
  const total = Math.max(0, Math.floor(seconds || 0))
  if (total > 0 && total % 604800 === 0) {
    return `${total / 604800} ${t('weeks')}`
  }
  if (total > 0 && total % 86400 === 0) {
    return `${total / 86400} ${t('days')}`
  }
  if (total > 0 && total % 3600 === 0) {
    return `${total / 3600} ${t('hours')}`
  }
  if (total > 0 && total % 60 === 0) {
    return `${total / 60} ${t('minutes')}`
  }
  return `${total} ${t('seconds')}`
}

/**
 * 倒计时用的紧凑时长文案（如 2d 3h / 2h 15m / 45m / 30s）。
 * 只返回时长本身，句子由调用方用 t('Starts recovering in {{time}}', { time }) 拼装。
 */
export function formatShortDuration(seconds: number, t: TFunction): string {
  const total = Math.max(0, Math.floor(seconds || 0))
  if (total <= 0) return t('under 1 minute')
  const days = Math.floor(total / 86400)
  const hours = Math.floor((total % 86400) / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  if (total < 60) return t('{{seconds}}s', { seconds: total })
  if (days > 0) {
    return hours > 0
      ? t('{{days}}d {{hours}}h', { days, hours })
      : t('{{days}}d', { days })
  }
  if (hours > 0) {
    return minutes > 0
      ? t('{{hours}}h {{minutes}}m', { hours, minutes })
      : t('{{hours}}h', { hours })
  }
  return t('{{minutes}}m', { minutes })
}

/** Token 数量紧凑展示（1,234 → 1.2K，1,234,567 → 1.23M），用于图表与列表。 */
export function formatCompactCount(value: number): string {
  if (!Number.isFinite(value)) return '0'
  const abs = Math.abs(value)
  if (abs < 1000) return String(Math.round(value))
  if (abs < 1_000_000) {
    const n = value / 1000
    return `${n >= 100 ? Math.round(n) : n.toFixed(1).replace(/\.0$/, '')}K`
  }
  if (abs < 1_000_000_000) {
    const n = value / 1_000_000
    return `${n >= 100 ? Math.round(n) : n.toFixed(2).replace(/\.?0+$/, '')}M`
  }
  const n = value / 1_000_000_000
  return `${n.toFixed(2).replace(/\.?0+$/, '')}B`
}

/** 用量面板里的时间戳：MM-DD HH:mm（本地时区）。 */
export function formatUsageTime(timestamp: number): string {
  const text = formatTimestampToDate(timestamp)
  return text === '-' ? '-' : text.slice(5, 16)
}

/** 单次调用耗时：<1s 用毫秒，否则保留一位小数秒。 */
export function formatLatency(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '-'
  if (ms < 1000) return `${Math.round(ms)} ms`
  return `${(ms / 1000).toFixed(ms >= 10_000 ? 0 : 1)} s`
}
