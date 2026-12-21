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
import type { AnnouncementItem } from '@/features/dashboard/types'

export const DEFAULT_PLACEMENTS: NonNullable<AnnouncementItem['placements']> = [
  'dashboard',
  'popover',
]

export type Announcement = AnnouncementItem & {
  id: number
  publishDate: string
}

// 只在表格和编辑表单中忽略旧版允许的非字符串字段，不修改未编辑行的原始数据。
export function editableAnnouncement(item: Announcement): Announcement {
  return {
    ...item,
    title: typeof item.title === 'string' ? item.title : undefined,
    type: typeof item.type === 'string' ? item.type : undefined,
    extra: typeof item.extra === 'string' ? item.extra : undefined,
    expiresAt: typeof item.expiresAt === 'string' ? item.expiresAt : undefined,
    updatedAt: typeof item.updatedAt === 'string' ? item.updatedAt : undefined,
    phases: Array.isArray(item.phases)
      ? item.phases
          .filter((phase) => phase && typeof phase === 'object')
          .map((phase) => ({
            ...phase,
            desc: typeof phase.desc === 'string' ? phase.desc : undefined,
          }))
      : undefined,
  }
}

function normalized(item: AnnouncementItem) {
  const placements = Array.isArray(item.placements)
    ? item.placements
    : DEFAULT_PLACEMENTS
  const phases = Array.isArray(item.phases) ? item.phases : []
  return {
    title: typeof item.title === 'string' ? item.title.trim() : '',
    content: typeof item.content === 'string' ? item.content : '',
    publishDate: typeof item.publishDate === 'string' ? item.publishDate : '',
    expiresAt: typeof item.expiresAt === 'string' ? item.expiresAt : '',
    extra: typeof item.extra === 'string' ? item.extra.trim() : '',
    category:
      typeof item.category === 'string' && item.category
        ? item.category
        : 'announcement',
    type: typeof item.type === 'string' ? item.type : 'default',
    kind: typeof item.kind === 'string' ? item.kind : '',
    placements: [...new Set(placements)].sort(),
    phases: phases
      .filter((phase) => phase && typeof phase === 'object')
      .map((phase) => ({
        at: typeof phase.at === 'string' ? phase.at : '',
        title: typeof phase.title === 'string' ? phase.title.trim() : '',
        desc: typeof phase.desc === 'string' ? phase.desc.trim() : '',
      }))
      .sort((a, b) => Date.parse(a.at) - Date.parse(b.at)),
  }
}

export function announcementRevised(
  previous: AnnouncementItem,
  next: AnnouncementItem
): boolean {
  return (
    JSON.stringify(normalized(previous)) !== JSON.stringify(normalized(next))
  )
}
