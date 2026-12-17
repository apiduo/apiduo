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
import { describe, expect, it } from 'vitest'

import { isCodingSurfacePathAllowed } from '@/features/apiduo-coding-plan/lib/surface'

/**
 * 独立运营门面（surface=coding）路由白名单的回归。
 *
 * 根路由 `__root.tsx` 的 beforeLoad 用同一个判断做唯一总闸：
 * 白名单外一律重定向 `/`。这里逐条锁住验收清单里的放行与拦截页面。
 */
describe('coding surface route guard', () => {
  it('keeps the minimal closure reachable', () => {
    const allowed = [
      '/',
      '/console',
      '/sign-in',
      '/sign-up',
      '/forgot-password',
      '/reset',
      '/oauth',
      '/oauth/github',
      '/security',
      '/privacy-policy',
      '/user-agreement',
      '/setup',
      '/403',
      '/404',
      '/500',
      '/system-settings/site/coding-plan',
    ]
    for (const path of allowed) {
      expect(isCodingSurfacePathAllowed(path), path).toBe(true)
    }
  })

  it('blocks every full-console page named in the acceptance list', () => {
    const blocked = [
      '/wallet',
      '/playground',
      '/pricing',
      '/dashboard/overview',
      '/usage-logs/common',
      '/keys',
      '/billing',
      '/task-plugins',
      '/rankings',
      '/about',
      '/connect/claude',
      '/announcements',
      '/users',
      '/channels',
      '/models/metadata',
      '/system-settings/site/plaza',
      '/subscriptions',
    ]
    for (const path of blocked) {
      expect(isCodingSurfacePathAllowed(path), path).toBe(false)
    }
  })
})
