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

/**
 * 套餐「额度价值」派生：刷满整档月额度时，用户拿到的额度面值是月费的多少倍。
 *
 * 只从配置数值计算（月额度 / 价格），不看档位名、排序或标题，任意新增档位自动生效。
 * 价格与额度都是同一套 USD 量纲：额度先按站点 QuotaPerUnit 还原为 USD 再与价格相比；
 * 展示币种如何换算不影响倍数（两边同比例缩放）。
 */
export type CodingPlanValue = {
  /** 额度面值 / 月费，例如 2.02 表示花 ¥9.9 拿 ¥20 额度。 */
  multiplier: number
  /** 刷满时省下的金额（USD 量纲，交给 money.formatPrice 按展示币种输出）。 */
  savingsUSD: number
  /** 刷满时省下的百分比（四舍五入到整数，至少 0）。 */
  savingsPercent: number
}

export function resolveCodingPlanValue(
  plan: { price_amount: number; total_amount: number },
  quotaPerUnit: number
): CodingPlanValue | null {
  if (!Number.isFinite(plan.price_amount) || plan.price_amount <= 0) return null
  if (!Number.isFinite(plan.total_amount) || plan.total_amount <= 0) return null
  if (!Number.isFinite(quotaPerUnit) || quotaPerUnit <= 0) return null
  const quotaUSD = plan.total_amount / quotaPerUnit
  const multiplier = quotaUSD / plan.price_amount
  const savingsUSD = Math.max(quotaUSD - plan.price_amount, 0)
  const savingsPercent = Math.max(
    0,
    Math.min(100, Math.round((1 - plan.price_amount / quotaUSD) * 100))
  )
  return { multiplier, savingsUSD, savingsPercent }
}

/** 倍率展示为一位小数（2.02 → 2.0，2.2 → 2.2，4 → 4.0）；≥100 取整。 */
export function formatCodingPlanMultiplier(multiplier: number): string {
  if (!Number.isFinite(multiplier) || multiplier <= 0) return ''
  if (multiplier >= 100) return String(Math.round(multiplier))
  return (Math.round(multiplier * 10) / 10).toFixed(1)
}

/**
 * 在所有在售档位里挑出额度倍率最高的一档（用于「最超值」角标）。
 *
 * 仅在倍率 ≥ 1（确有折扣）、至少两档可比且最高档严格大于其余档位时返回 id；
 * 并列或数据异常返回 null，避免把角标发给说不清谁更好的套餐。
 */
export function pickBestValuePlanId(
  plans: ReadonlyArray<{
    id: number
    price_amount: number
    total_amount: number
  }>,
  quotaPerUnit: number
): number | null {
  if (plans.length < 2) return null
  let bestId: number | null = null
  let best = 0
  let runnerUp = 0
  let qualifying = 0
  for (const plan of plans) {
    const value = resolveCodingPlanValue(plan, quotaPerUnit)
    if (!value || value.multiplier < 1) continue
    qualifying++
    if (value.multiplier > best) {
      if (bestId !== null) runnerUp = Math.max(runnerUp, best)
      best = value.multiplier
      bestId = plan.id
    } else if (value.multiplier > runnerUp) {
      runnerUp = value.multiplier
    }
  }
  if (qualifying < 2 || bestId === null || best <= runnerUp) return null
  return bestId
}
