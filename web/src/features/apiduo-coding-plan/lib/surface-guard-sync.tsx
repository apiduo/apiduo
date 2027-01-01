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
import { useLocation, useNavigate } from '@tanstack/react-router'
import { useEffect } from 'react'

import { useSystemConfigStore } from '@/stores/system-config-store'

import { isCodingSurfacePathAllowed } from './surface'

/**
 * coding 门面迟到纠偏：
 * 首次访问且无本地 status 快照时，若 /api/status 超过守卫超时预算才返回 surface=coding，
 * 当前路径可能已按 full 渲染了非白名单页面（如 /pricing）。此组件订阅门面变化，
 * 一旦发现当前处于 coding 门面而路径不在白名单，立即重定向回 `/`。
 */
export function SurfaceGuardSync() {
  const surface = useSystemConfigStore((state) => state.config.surface)
  const pathname = useLocation({ select: (loc) => loc.pathname })
  const navigate = useNavigate()

  useEffect(() => {
    if (surface !== 'coding') return
    if (!isCodingSurfacePathAllowed(pathname)) {
      void navigate({ to: '/', replace: true })
    }
  }, [surface, pathname, navigate])

  return null
}
