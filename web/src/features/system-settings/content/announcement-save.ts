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
import {
  DEFAULT_PLACEMENTS,
  type Announcement,
  announcementRevised,
  editableAnnouncement,
} from './announcement-revision'

export interface StoredAnnouncements {
  announcements: Announcement[]
  /** 旧数据缺 id，编辑器按最大 id 之后临时补的编号；写回单条接口前要识别出来。 */
  synthesizedIds: number[]
}

/**
 * 把 option 里读出的公告数组规范成编辑器行。
 *
 * 旧记录可能缺少 id：按行号补齐会让一次编辑或删除同时命中两条，所以统一从
 * 现有最大 id 之后分配，并记下这些临时编号供保存计划判断。
 */
export function normalizeStoredAnnouncements(
  rows: unknown
): StoredAnnouncements {
  if (!Array.isArray(rows)) return { announcements: [], synthesizedIds: [] }
  const parsed = rows.filter(
    (row): row is Announcement =>
      !!row && typeof row === 'object' && !Array.isArray(row)
  )
  let nextId = Math.max(0, ...parsed.map((item) => Number(item.id) || 0))
  const synthesizedIds: number[] = []
  const announcements = parsed.map((item) => {
    const id = Number(item.id)
    if (id > 0) return id === item.id ? item : { ...item, id }
    const assigned = ++nextId
    synthesizedIds.push(assigned)
    return { ...item, id: assigned }
  })
  return { announcements, synthesizedIds }
}

export function parseStoredAnnouncements(data: string): StoredAnnouncements {
  try {
    return normalizeStoredAnnouncements(JSON.parse(data || '[]'))
  } catch {
    return { announcements: [], synthesizedIds: [] }
  }
}

export function toAnnouncementRow(
  value: unknown,
  fallbackId = 0
): Announcement {
  const row =
    value && typeof value === 'object' && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {}
  return {
    ...(row as unknown as Announcement),
    id: Number(row.id) || fallbackId,
  }
}

function trimmed(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

/**
 * 单条写入的请求体。
 *
 * patch 模式要显式带空串 / 空数组：后端 PATCH 是按字段合并，省略字段表示
 * 「保留旧值」，只有 `title: ""` 这种才表示清空。create 模式则省掉空字段，
 * 新 changelog 不落 type/placements/phases/expiresAt。
 */
export function buildAnnouncementWritePayload(
  item: Announcement,
  mode: 'create' | 'patch'
): Record<string, unknown> {
  const category = item.category === 'changelog' ? 'changelog' : 'announcement'
  const payload: Record<string, unknown> = {
    category,
    title: trimmed(item.title),
    content: typeof item.content === 'string' ? item.content : '',
    publishDate: typeof item.publishDate === 'string' ? item.publishDate : '',
    extra: trimmed(item.extra),
  }
  if (category === 'changelog') {
    payload.kind = trimmed(item.kind)
  } else {
    payload.type = typeof item.type === 'string' ? item.type : 'default'
    payload.kind = ''
    payload.expiresAt = typeof item.expiresAt === 'string' ? item.expiresAt : ''
    payload.placements =
      Array.isArray(item.placements) && item.placements.length
        ? item.placements
        : [...DEFAULT_PLACEMENTS]
    payload.phases = (Array.isArray(item.phases) ? item.phases : [])
      .filter((phase) => phase && typeof phase === 'object')
      .map((phase) => {
        const desc = trimmed(phase.desc)
        return {
          at: typeof phase.at === 'string' ? phase.at : '',
          title: trimmed(phase.title),
          ...(desc ? { desc } : {}),
        }
      })
  }
  if (mode === 'create') {
    for (const key of ['title', 'extra', 'kind', 'expiresAt']) {
      if (payload[key] === '') delete payload[key]
    }
    if (Array.isArray(payload.phases) && payload.phases.length === 0) {
      delete payload.phases
    }
  }
  return payload
}

export type AnnouncementSavePlan =
  | { kind: 'replace-all' }
  | {
      kind: 'diff'
      deletes: number[]
      patches: { id: number; payload: Record<string, unknown> }[]
      creates: { localId: number; payload: Record<string, unknown> }[]
    }

/**
 * 比较编辑前快照与当前草稿，产出最小写操作集合。
 *
 * 正常情况下走单条接口（删 / 改 / 增）。只有涉及缺 id 的旧记录被修改或删除时
 * 退回整包 PUT：单条接口按 id 定位，不能作用于没有 id 的存量行。
 */
export function planAnnouncementSave(
  original: Announcement[],
  current: Announcement[],
  synthesizedIds: ReadonlySet<number>
): AnnouncementSavePlan {
  const originalById = new Map(original.map((item) => [item.id, item]))
  const currentIds = new Set(current.map((item) => item.id))
  const deletes = original
    .filter((item) => !currentIds.has(item.id))
    .map((item) => item.id)
  if (deletes.some((id) => synthesizedIds.has(id))) {
    return { kind: 'replace-all' }
  }
  const patches: { id: number; payload: Record<string, unknown> }[] = []
  const creates: { localId: number; payload: Record<string, unknown> }[] = []
  for (const item of current) {
    const previous = originalById.get(item.id)
    if (!previous) {
      creates.push({
        localId: item.id,
        payload: buildAnnouncementWritePayload(item, 'create'),
      })
      continue
    }
    if (!announcementRevised(editableAnnouncement(previous), item)) continue
    if (synthesizedIds.has(item.id)) return { kind: 'replace-all' }
    patches.push({
      id: item.id,
      payload: buildAnnouncementWritePayload(item, 'patch'),
    })
  }
  return { kind: 'diff', deletes, patches, creates }
}
/* APIDUO:announcement:END */
