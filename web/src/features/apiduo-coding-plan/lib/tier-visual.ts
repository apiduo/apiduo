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
 * 每个档位三组颜色：
 * - from / to：强调色，只用于描边、光晕、进度条、图标等图形（--cs-tier-a/b）；
 * - ctaFrom / ctaTo + ink：承载文字的渐变底色与文字色（--cs-tier-cta-a/b、--cs-tier-ink），
 *   每一组都按 WCAG AA（≥4.5:1）算过：亮色渐变（Lite 青蓝、Max 紫红、Ultra 金橙）配深墨字，
 *   深色渐变（Pro、Team、默认）配白字。改色时必须重新核对 ink 对比度。
 * 只决定皮肤，不改变任何套餐数据或购买语义。
 */
export const TIER_VISUALS: Record<
  PlanTier,
  {
    icon: LucideIcon
    from: string
    to: string
    ctaFrom: string
    ctaTo: string
    ink: string
  }
> = {
  lite: {
    icon: Sparkles,
    from: '#64d2ff',
    to: '#0a84ff',
    ctaFrom: '#64d2ff',
    ctaTo: '#3aa0ff',
    ink: '#04121f',
  },
  pro: {
    icon: Zap,
    from: '#0a84ff',
    to: '#5e5ce6',
    ctaFrom: '#0a6cf2',
    ctaTo: '#4f46e5',
    ink: '#ffffff',
  },
  max: {
    icon: Rocket,
    from: '#bf5af2',
    to: '#ff375f',
    ctaFrom: '#bf5af2',
    ctaTo: '#ff375f',
    ink: '#12041a',
  },
  ultra: {
    icon: Crown,
    from: '#ffd60a',
    to: '#ff9f0a',
    ctaFrom: '#ffd60a',
    ctaTo: '#ff9f0a',
    ink: '#1a1000',
  },
  team: {
    icon: UsersRound,
    from: '#5e5ce6',
    to: '#64d2ff',
    ctaFrom: '#4f46e5',
    ctaTo: '#0b74d1',
    ink: '#ffffff',
  },
  default: {
    icon: Layers,
    from: '#0a84ff',
    to: '#5e5ce6',
    ctaFrom: '#0a6cf2',
    ctaTo: '#4f46e5',
    ink: '#ffffff',
  },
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
    '--cs-tier-cta-a': visual.ctaFrom,
    '--cs-tier-cta-b': visual.ctaTo,
    '--cs-tier-ink': visual.ink,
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
