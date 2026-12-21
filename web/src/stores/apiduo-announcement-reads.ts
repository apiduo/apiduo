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
