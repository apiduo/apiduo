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
import {
  Crown,
  Layers,
  Rocket,
  Sparkles,
  UsersRound,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import type { CSSProperties, PointerEvent as ReactPointerEvent } from 'react'

/** 套餐档位皮肤：控制台与落地页共用同一套图标与强调色。 */
export type PlanTier = 'lite' | 'pro' | 'max' | 'ultra' | 'team' | 'default'

/**
 * 每个档位一组强调色（--cs-tier-a/b 供 CSS 渐变、光晕、描边共用）与徽章图标。
 * 只决定皮肤，不改变任何套餐数据或购买语义。
 */
export const TIER_VISUALS: Record<
  PlanTier,
  { icon: LucideIcon; from: string; to: string }
> = {
  lite: { icon: Sparkles, from: '#64d2ff', to: '#0a84ff' },
  pro: { icon: Zap, from: '#0a84ff', to: '#5e5ce6' },
  max: { icon: Rocket, from: '#bf5af2', to: '#ff375f' },
  ultra: { icon: Crown, from: '#ffd60a', to: '#ff9f0a' },
  team: { icon: UsersRound, from: '#5e5ce6', to: '#64d2ff' },
  default: { icon: Layers, from: '#0a84ff', to: '#5e5ce6' },
}

/** 套餐标题由运营配置，未知标题回落默认蓝紫强调色。 */
export function planTier(title: string): PlanTier {
  const name = title.toLowerCase()
  if (name.includes('ultra')) return 'ultra'
  if (name.includes('max')) return 'max'
  if (name.includes('pro')) return 'pro'
  if (
    name.includes('lite') ||
    name.includes('starter') ||
    name.includes('basic')
  ) {
    return 'lite'
  }
  return 'default'
}

export function tierStyle(tier: PlanTier, index: number): CSSProperties {
  const visual = TIER_VISUALS[tier]
  return {
    '--cs-tier-a': visual.from,
    '--cs-tier-b': visual.to,
    '--cs-i': index,
  } as CSSProperties
}

/** 指针位置写入 CSS 变量，由样式层驱动卡片聚光；不触发 React 重渲染。 */
export function trackSpotlight(event: ReactPointerEvent<HTMLElement>) {
  if (event.pointerType === 'touch') return
  const rect = event.currentTarget.getBoundingClientRect()
  event.currentTarget.style.setProperty(
    '--cs-mx',
    `${event.clientX - rect.left}px`
  )
  event.currentTarget.style.setProperty(
    '--cs-my',
    `${event.clientY - rect.top}px`
  )
}
