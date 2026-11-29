/* APIDUO:announcement:BEGIN */
import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'

import { isChangelog } from '@/features/dashboard/lib/announcement-category'
import { useStatus } from '@/hooks/use-status'
import { getConsoleAnnouncements } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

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
 */
export function useConsoleAnnouncements() {
  const { status } = useStatus()
  // status 还没到时按「未开启」处理，避免在未登录页面误发一次 401 请求
  const enabled = status ? status.announcements_enabled !== false : false

  const { data, isLoading } = useQuery({
    queryKey: ['console-announcements'],
    queryFn: async () =>
      requireServerSuccess(await getConsoleAnnouncements()),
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
      announcements: list.filter((item) => !isChangelog(item)).slice(0, MAX_ITEMS),
      changelogs: list.filter((item) => isChangelog(item)).slice(0, MAX_ITEMS),
      loading: enabled && isLoading,
    }
  }, [items, enabled, isLoading])
}
/* APIDUO:announcement:END */
