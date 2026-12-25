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
import { formatNumber } from '@/lib/format'

/**
 * 「折」是中文市场的固定说法（0.32 → 3.2 折），其他语言只展示百分比，
 * 不做直译。因此只有 zh / zh-TW 走折数文本。
 */
export function usesFoldNotation(language: string | undefined): boolean {
  return (language ?? '').toLowerCase().startsWith('zh')
}

/**
 * 折数文本：折 = 倍率 × 10，最多两位小数并去掉尾零（0.32 → 3.2，0.4 → 4）。
 * 极小正倍率不四舍五入成「0 折」，接近 1 的倍率也不溢出成「10 折」。
 */
export function formatFold(ratio: number): string {
  const fold = ratio * 10
  if (!Number.isFinite(fold) || fold <= 0) return '0'
  if (fold < 0.01) return '<0.01'
  const rounded = Math.round(fold * 100) / 100
  if (rounded >= 10) return '9.99'
  return String(rounded)
}

/**
 * 优惠幅度的绝对值文本（不带正负号，输入为百分点）。
 * 沿用活动徽标的防舍入规则：极小优惠显示 <0.1、接近全免显示 >99.9，
 * 绝不让非零优惠四舍五入成「免费」或「没优惠」。数字按界面语言格式化
 * （法/俄/越等用逗号作小数分隔符）。
 */
export function formatPercentMagnitude(
  rawPercent: number,
  isIncrease: boolean,
  locale?: Intl.LocalesArgument
): string {
  const fmt = (value: number) => formatNumber(value, locale)
  if (!Number.isFinite(rawPercent)) return fmt(0)
  if (!isIncrease) {
    if (rawPercent > 0 && rawPercent < 0.1) return `<${fmt(0.1)}`
    if (rawPercent > 99.9 && rawPercent < 100) return `>${fmt(99.9)}`
  }
  if (rawPercent >= 10) {
    const rounded = Math.round(rawPercent)
    // 99.5–99.9 的优惠不向上取整成 100%，改保留一位小数（99.7）。
    if (!isIncrease && rounded >= 100 && rawPercent < 100) {
      return fmt(Math.round(rawPercent * 10) / 10)
    }
    return fmt(rounded)
  }
  // 小于 10% 时保留一位小数（0.5% 不会因浮点误差被舍成 1%）。
  const tenths = Math.round(rawPercent * 10) / 10
  if (tenths <= 0) return `<${fmt(0.1)}`
  if (tenths >= 10) return fmt(10)
  return fmt(tenths)
}
