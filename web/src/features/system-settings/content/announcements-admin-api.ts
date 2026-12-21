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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type AnnouncementWritePayload = Record<string, unknown>

/**
 * 公告管理端单条写接口。
 *
 * 编辑器不再整包 PUT console_setting.announcements：两个管理员同时保存时，
 * 整包覆盖会让后保存的人静默删掉对方新增的公告。单条接口按 id 写，由服务端
 * 分配 id 与 updatedAt，也天然没有互相覆盖。
 */
export async function listAdminAnnouncements(): Promise<unknown[]> {
  const res = await api.get('/api/announcements')
  return (requireServerSuccess(res.data)?.data as unknown[]) ?? []
}

export async function createAdminAnnouncement(
  payload: AnnouncementWritePayload
): Promise<unknown> {
  const res = await api.post('/api/announcements', payload)
  return requireServerSuccess(res.data)?.data
}

export async function patchAdminAnnouncement(
  id: number,
  payload: AnnouncementWritePayload
): Promise<unknown> {
  const res = await api.patch(`/api/announcements/${id}`, payload)
  return requireServerSuccess(res.data)?.data
}

export async function deleteAdminAnnouncement(id: number): Promise<void> {
  // 别的管理员已经删掉的条目视为已达成目标，重试不该卡在 404 上。
  const res = await api.delete(`/api/announcements/${id}`, {
    validateStatus: (status) =>
      (status >= 200 && status < 300) || status === 404,
  })
  if (res.status === 404) return
  requireServerSuccess(res.data)
}
/* APIDUO:announcement:END */
