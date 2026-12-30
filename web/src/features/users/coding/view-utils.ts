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

export function quotaPercent(used: number, total: number): number {
  if (total <= 0) return used > 0 ? 100 : 0
  return Math.min(100, Math.max(0, Math.round((used / total) * 100)))
}

export type ShortWindowMode = 'independent' | 'equal_to_long' | 'zero'

export function shortWindowMode(
  shortQuota: number,
  longQuota: number
): ShortWindowMode {
  if (shortQuota <= 0) return 'zero'
  // 与后端 Lua 准入条件 shortLimit > 0 and shortLimit < longLimit 严格一致：
  // 只有短窗配额严格小于长窗配额才独立限制短窗，否则豁免独立短窗。
  if (shortQuota < longQuota) return 'independent'
  return 'equal_to_long'
}

export function windowDurationText(seconds: number, t: TFunction): string {
  const s = Math.max(0, Math.floor(seconds))
  if (s % 604800 === 0 && s > 0) {
    const n = s / 604800
    return `${n} ${t('weeks')}`
  }
  if (s % 86400 === 0 && s > 0) {
    return `${s / 86400} ${t('days')}`
  }
  if (s % 3600 === 0 && s > 0) {
    return `${s / 3600} ${t('hours')}`
  }
  return `${Math.max(1, Math.round(s / 60))} ${t('minutes')}`
}

export function sourceLabelKey(source: string): string {
  switch (source) {
    case 'order':
      return 'Purchased (order)'
    case 'balance':
      return 'Balance payment'
    case 'admin':
      return 'Granted by admin'
    default:
      return source || '-'
  }
}
