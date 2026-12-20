import { getAnnouncementKey } from '@/lib/announcement-key'

import { useNotificationStore } from './notification-store'

// 旧版持久化数据也等有效 feed 到达再裁剪。当前条目最多 100 条，另保留最近 100 条离线记录。
export function pruneAnnouncementReads(items: Record<string, unknown>[]): void {
  const { readAnnouncementKeys: keys } = useNotificationStore.getState()
  const current = new Set(items.map(getAnnouncementKey))
  const ids = new Set(
    items.filter((item) => item.id != null).map((item) => String(item.id))
  )
  let history = 0
  const kept = [...keys].reverse().filter((key) => {
    if (current.has(key)) return true
    if (key.startsWith('id:') && ids.has(key.split(':', 2)[1])) return false
    return ++history <= 100
  })
  if (kept.length !== keys.length) {
    useNotificationStore.setState({ readAnnouncementKeys: kept.reverse() })
  }
}
