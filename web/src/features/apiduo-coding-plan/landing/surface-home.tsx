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
import { Home } from '@/features/home'

import { useCodingSurface } from '../lib/surface'
import { CodingPlanLanding } from './coding-plan-landing'

/**
 * 根路径 `/` 的门面分发：
 * - coding：独立运营落地页；
 * - full：apiduo 全站首页（保持原状）。
 */
export function SurfaceHome() {
  const surface = useCodingSurface()
  if (surface === 'coding') return <CodingPlanLanding />
  return <Home />
}
