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
import type { QueryClient } from '@tanstack/react-query'

import {
  mapStatusDataToConfig,
  readCachedStatus,
  statusQueryOptions,
  type StatusData,
} from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

/**
 * coding 门面抗弱网/接口故障回退。
 *
 * 背景：`__root.tsx` 的 beforeLoad 在每次冷启动都等待 `/api/status`。弱网慢响应期间组件树
 * 尚未拿到 `surface=coding`，或接口超时/5xx 时守卫把门面判成 `full`，会让独立站露出全站首页、
 * 全站壳或放行非白名单路由。
 *
 * 这里只信任 localStorage 中上次成功响应保存的门面快照：
 * - 快照为 `coding` 时，网络失败/超时一律保持 `coding` 门面与白名单约束；
 * - 快照为 `full` 时，只有网络请求失败才回落 `full`（避免把真正的全站实例误判成 coding）；
 * - 网络正常返回的 `status` 始终优先于本地快照（管理员改配置后正常刷新即可生效）。
 */

const SURFACE_GUARD_FETCH_TIMEOUT_MS = 2500

export interface ResolvedSurfaceForGuard {
  surface: 'full' | 'coding'
  source: 'network' | 'memory' | 'local-storage'
}

function toSurface(value: unknown): 'full' | 'coding' | null {
  if (value === 'coding') return 'coding'
  if (value === 'full') return 'full'
  return null
}

function applyStatusToStore(status: StatusData): void {
  try {
    useSystemConfigStore.getState().setConfig(mapStatusDataToConfig(status))
  } catch {
    // Zustand persist / storage failures must never break route resolution.
  }
}

/**
 * 在 React 首次渲染前用本地 `status` 快照同步预热 Zustand 与 QueryClient。
 * 返回是否有本地快照可用。
 */
export function primeStatusFromLocalSnapshot(
  _queryClient?: QueryClient
): StatusData | null {
  const cached = readCachedStatus()
  if (!cached || typeof cached !== 'object') return null
  applyStatusToStore(cached)
  return cached
}

/**
 * 带超时与本地快照回退地获取门面，供根路由 beforeLoad 使用。
 * 绝不因 /api/status 慢或失败而抛异常阻断路由，也不让 coding 站退化为 full。
 */
export async function resolveSurfaceForGuard(
  queryClient: QueryClient,
  timeoutMs: number = SURFACE_GUARD_FETCH_TIMEOUT_MS
): Promise<ResolvedSurfaceForGuard> {
  const localSnapshot = readCachedStatus()
  const localSurface = toSurface(localSnapshot?.surface)

  const memStatus = queryClient.getQueryData<StatusData | null>(
    statusQueryOptions.queryKey
  )
  const memSurface = toSurface(memStatus?.surface)
  if (
    memStatus &&
    memSurface &&
    queryClient.getQueryState(statusQueryOptions.queryKey)?.fetchStatus ===
      'idle'
  ) {
    applyStatusToStore(memStatus)
    return { surface: memSurface, source: 'memory' }
  }

  // 有本地快照时：只预热 Zustand 供首屏壳读取（绝不写入 React Query 缓存，否则 fetchQuery 会因 staleTime 命中假缓存而不发请求）；
  // 接口在超时预算内成功时以网络结果为准。
  if (localSnapshot) {
    applyStatusToStore(localSnapshot)
  }

  let timer: ReturnType<typeof setTimeout> | undefined
  const timeoutPromise = new Promise<null>((resolve) => {
    timer = setTimeout(() => resolve(null), Math.max(100, timeoutMs))
  })

  try {
    const fetched = await Promise.race([
      queryClient.fetchQuery(statusQueryOptions).catch(() => null),
      timeoutPromise,
    ])
    const networkSurface = toSurface(fetched?.surface)
    if (networkSurface && fetched) {
      applyStatusToStore(fetched)
      return { surface: networkSurface, source: 'network' }
    }
  } finally {
    if (timer !== undefined) clearTimeout(timer)
  }

  // 网络失败或超时：优先回退本地快照的门面；无快照按 full（与旧行为一致）。
  if (localSurface && localSnapshot) {
    applyStatusToStore(localSnapshot)
    return { surface: localSurface, source: 'local-storage' }
  }

  // 没有任何快照时，若实例环境变量在构建/预取中未给出 surface，保持 full 兼容通用部署。
  return { surface: 'full', source: 'local-storage' }
}
