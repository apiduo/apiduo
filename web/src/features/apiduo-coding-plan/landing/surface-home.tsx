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
import { lazy, Suspense } from 'react'

import { LoadingState } from '@/components/loading-state'

import { useCodingSurface } from '../lib/surface'
import { useCurrentSiteContext } from '../lib/site-context'

const Home = lazy(() =>
  import('@/features/home').then((module) => ({ default: module.Home }))
)
const CodingPlanLanding = lazy(() =>
  import('./coding-plan-landing').then((module) => ({
    default: module.CodingPlanLanding,
  }))
)
const CreditsSiteLanding = lazy(() =>
  import('./credits-site-landing').then((module) => ({
    default: module.CreditsSiteLanding,
  }))
)

/**
 * 根路径 `/` 的门面分发：
 * - coding 且站点模板为 credits-v1：积分制独立站皮肤（薄荷绿办公风）；
 * - coding：原 Coding Plan 独立运营落地页；
 * - full：apiduo 全站首页（保持原状）。
 */
export function SurfaceHome() {
  const surface = useCodingSurface()
  const siteContext = useCurrentSiteContext()
  let Page = Home
  if (surface === 'coding') {
    Page = siteContext?.template_key === 'credits-v1' ? CreditsSiteLanding : CodingPlanLanding
  }
  return (
    <Suspense fallback={<LoadingState />}>
      <Page />
    </Suspense>
  )
}
