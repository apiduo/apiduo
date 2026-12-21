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
/* APIDUO:announcement:BEGIN */
import { useQuery } from '@tanstack/react-query'
import { useMemo, useEffect } from 'react'

import { isChangelog } from '@/features/dashboard/lib/announcement-category'
import { useStatus } from '@/hooks/use-status'
import { getConsoleAnnouncements } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { pruneAnnouncementReads } from '@/stores/apiduo-announcement-reads'
import { useAuthStore } from '@/stores/auth-store'

const MAX_ITEMS = 20

/**
 * 控制台公告的唯一数据源。
 *
 * 以前读的是 `/api/status` 的 `announcements` 字段，那个接口匿名可读，
 * 等于把计费变更和内部运营信息发给了未登录访客。现在走需要登录的
 * `/api/announcements/feed`，`/api/status` 里只留下 `announcements_enabled`
 * 这个开关。
 *
 * `announcements_enabled` 仍然是站点级配置，所以还从 status 读；关掉时
 * 连请求都不发 —— 运营关掉面板之后，网络面板里不该还有一条公告请求。
 *
 * 未登录访客同样不发：面板会挂在公开页的 PublicHeader 上（useNotifications），
 * 匿名打 /api/announcements/feed 会 401，而全局拦截器把 401 当会话过期处理，
 * 会尝试续期并把整页跳到 /sign-in —— 表现为「匿名首页一打开就变登录页」。
 */
export function useConsoleAnnouncements() {
  const { status, loading: statusLoading } = useStatus()
  const authenticated = useAuthStore((state) => Boolean(state.auth.user))
  // status 还没到、或访客未登录时都按「未开启」处理
  const enabled =
    authenticated && (status ? status.announcements_enabled !== false : false)

  const { data, isLoading, isSuccess, isLoadingError, refetch } = useQuery({
    queryKey: ['console-announcements'],
    queryFn: async () => requireServerSuccess(await getConsoleAnnouncements()),
    enabled,
    meta: { errorPage: false, errorToast: false },
    staleTime: 1000 * 60,
  })

  // 禁用查询仍可能有登录期间的缓存，不能继续展示或用它回收已读记录。
  const items = enabled && Array.isArray(data?.data) ? data.data : undefined
  useEffect(() => {
    if (isSuccess && items) pruneAnnouncementReads(items)
  }, [items, isSuccess])

  const outlets = useMemo(() => {
    const list = items ?? []
    const notices = list.filter((item) => !isChangelog(item))
    const inPlace = (place: 'dashboard' | 'popover') =>
      notices
        .filter(
          (item) =>
            item.placements === undefined ||
            (Array.isArray(item.placements) && item.placements.includes(place))
        )
        .slice(0, MAX_ITEMS)
    return {
      announcements: inPlace('dashboard'),
      popover: inPlace('popover'),
      critical: notices.filter((item) => item.type === 'error'),
      changelogs: list.filter(isChangelog).slice(0, MAX_ITEMS),
    }
  }, [items])
  return {
    ...outlets,
    retry: enabled && isLoadingError ? () => void refetch() : undefined,
    loading: authenticated && (statusLoading || (enabled && isLoading)),
  }
}
/* APIDUO:announcement:END */
