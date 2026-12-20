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
    phases: item.phases?.map((phase) => ({
      ...phase,
      desc: typeof phase.desc === 'string' ? phase.desc : undefined,
    })),
  }
}

function normalized(item: AnnouncementItem) {
  return {
    title: item.title?.trim() || '',
    content: item.content,
    publishDate: item.publishDate,
    expiresAt: item.expiresAt || '',
    extra: item.extra?.trim() || '',
    category: item.category || 'announcement',
    type: item.type ?? 'default',
    kind: item.kind || '',
    placements: [...new Set(item.placements ?? DEFAULT_PLACEMENTS)].sort(),
    phases: (item.phases ?? [])
      .map((phase) => ({
        at: phase.at,
        title: phase.title.trim(),
        desc: phase.desc?.trim() || '',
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
