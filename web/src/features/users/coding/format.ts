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
import type { UserCodingSummary } from './types'

export function ratioPercent(used: number, total: number): number {
  if (total <= 0) return used > 0 ? 100 : 0
  return Math.min(100, Math.max(0, Math.round((used / total) * 100)))
}

/**
 * 短窗是否有独立约束上限：只有当短窗配额严格小于长窗配额时，短窗才会先于长窗触发限制。
 * 短窗 = 长窗时，数学上长窗恒更紧，短窗不会更早拦住请求（尽管 5h 滚动先满时报错文案叫 5h）。
 */
export function hasIndependentShortWindow(
  shortQuota: number,
  longQuota: number
): boolean {
  return shortQuota > 0 && shortQuota < longQuota
}

/**
 * 把 users.used_quota 拆成「钱包按量已用」与「Coding 套餐累计已用」。
 * users.used_quota 在通用结算回调里对订阅扣费也会累加，直接展示会误当成钱包消费。
 * 差额漂移来自批量异步刷库 / 预扣结算时间差，单独返回 drift 供 tooltip 说明。
 */
export function splitWalletUsage(
  usedQuota: number,
  allCodingUsedQuota: number
): { walletUsed: number; drift: number } {
  const rawWallet = usedQuota - allCodingUsedQuota
  return {
    walletUsed: Math.max(0, rawWallet),
    drift: rawWallet < 0 ? -rawWallet : 0,
  }
}

/**
 * 列表主指标：展示「占用比例最高」的窗口（peak_window_*，按订阅独立计算后取峰值，绝不跨订阅平均）。
 * 返回 labelKind（short/long/total）与对应数值。
 */
export function summaryHeadlineMetric(
  s: UserCodingSummary,
  shortLabel: string,
  longLabel: string,
  totalLabel: string
): {
  kind: 'short' | 'long' | 'total'
  label: string
  percent: number
  used: number
  total: number
  planTitle: string
} | null {
  if (s.active_count <= 0) return null
  if (s.amount_total > 0 && s.amount_used >= s.amount_total) {
    return {
      kind: 'total',
      label: totalLabel,
      percent: ratioPercent(s.amount_used, s.amount_total),
      used: s.amount_used,
      total: s.amount_total,
      planTitle: s.plan_titles,
    }
  }
  const kind =
    s.peak_window_quota > 0 &&
    (s.peak_window_kind === 'short' || s.peak_window_kind === 'long')
      ? s.peak_window_kind
      : 'total'
  let label = totalLabel
  if (kind === 'short') label = shortLabel
  else if (kind === 'long') label = longLabel
  return {
    kind,
    label,
    percent:
      s.peak_window_quota > 0
        ? s.peak_window_pct
        : ratioPercent(s.amount_used, s.amount_total),
    used: s.peak_window_quota > 0 ? s.peak_window_used : s.amount_used,
    total: s.peak_window_quota > 0 ? s.peak_window_quota : s.amount_total,
    planTitle: s.peak_plan_title || s.plan_titles,
  }
}
