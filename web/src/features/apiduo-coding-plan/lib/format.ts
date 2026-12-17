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
