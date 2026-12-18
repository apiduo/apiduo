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
 * 套餐「额度价值」倍率基准：1x 对应 10 元（展示币种）月额度面值。
 *
 * 倍率按「月额度面值 / 10」计算，与套餐价格无关——同一档月额度无论定价多少
 * 都显示同一个倍率（价格差异由「省 XX%」折扣百分比体现）。
 */
export const CODING_PLAN_VALUE_UNIT = 10

/**
 * 套餐「额度价值」派生：月额度按固定基准（10 额度 = 1x）折算的倍率，以及相对月费的折扣。
 *
 * 只从配置数值计算，不看档位名、排序或标题，任意新增档位自动生效。
 * 月额度先按站点 QuotaPerUnit 还原为 USD 量纲后再除以基准，不随展示币种换算漂移；
 * 折扣百分比仍按「月费 / 月额度面值」计算。
 */
export type CodingPlanValue = {
  /** 月额度面值 / 10，例如月额度 ¥2,000 得 200。 */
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
  const multiplier = quotaUSD / CODING_PLAN_VALUE_UNIT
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
 * 仅在任何有效折扣（倍率 ≥ 1 且价格低于额度面值）、至少两档可比且最高档严格
 * 大于其余档位时返回 id；并列或数据异常返回 null，避免把角标发给说不清谁更好的套餐。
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
    if (!value || value.multiplier < 1 || value.savingsUSD <= 0) continue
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
