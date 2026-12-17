/* APIDUO:announcement:BEGIN */
import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'

import { isChangelog } from '@/features/dashboard/lib/announcement-category'
import { useStatus } from '@/hooks/use-status'
import { getConsoleAnnouncements } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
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
  const { status } = useStatus()
  const authenticated = useAuthStore((state) => Boolean(state.auth.user))
  // status 还没到、或访客未登录时都按「未开启」处理
  const enabled =
    authenticated && (status ? status.announcements_enabled !== false : false)

  const { data, isLoading } = useQuery({
    queryKey: ['console-announcements'],
    queryFn: async () => requireServerSuccess(await getConsoleAnnouncements()),
    enabled,
    staleTime: 1000 * 60,
  })

  // 用 data?.data 而不是展开后的空数组做依赖：后者每次 render 都是新引用，
  // useMemo 会永远重算，等于没 memo
  const items = data?.data

  return useMemo(() => {
    const list = (items ?? []) as Record<string, unknown>[]
    return {
      // 公告与功能更新共用同一个下发数组，按 category 分流。
      // 面板、铃铛、横幅都从这里取，保证三处看到的是同一份数据。
      announcements: list
        .filter((item) => !isChangelog(item))
        .slice(0, MAX_ITEMS),
      changelogs: list.filter((item) => isChangelog(item)).slice(0, MAX_ITEMS),
      loading: enabled && isLoading,
    }
  }, [items, enabled, isLoading])
}
/* APIDUO:announcement:END */
