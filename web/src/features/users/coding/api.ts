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
import type { User } from '@/features/users/types'
import { api } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import type { UserCodingDetail, UserCodingFilter } from './types'

export interface GetUsersWithCodingParams {
  p: number
  page_size: number
  keyword?: string
  status?: string
  role?: string
  group?: string
  sort_by?: string
  sort_order?: string
  coding_status?: UserCodingFilter
}

export interface UsersWithCodingPage {
  items: User[]
  total: number
  page: number
  page_size: number
}

export async function getUsersWithCoding(
  params: GetUsersWithCodingParams
): Promise<UsersWithCodingPage> {
  const res = await api.get('/api/user/admin-coding', {
    params: {
      p: params.p,
      page_size: params.page_size,
      keyword: params.keyword || undefined,
      status: params.status || undefined,
      role: params.role || undefined,
      group: params.group || undefined,
      sort_by: params.sort_by || undefined,
      sort_order: params.sort_order || undefined,
      coding_status: params.coding_status || undefined,
    },
  })
  const body = requireServerSuccess(res.data) as { data?: UsersWithCodingPage }
  if (!body.data) throw createServerError(body)
  return body.data
}

export async function getUserCodingDetail(
  userId: number
): Promise<UserCodingDetail> {
  const res = await api.get(`/api/user/admin-coding/${userId}`)
  const body = requireServerSuccess(res.data) as {
    data?: UserCodingDetail
  }
  if (!body.data) throw createServerError(body)
  return body.data
}

/** 用户详情抽屉专用开通接口：服务端额外校验 canManageTargetRole，非 Root 不能给同级/Root 开通。 */
export async function grantUserCodingPlan(
  userId: number,
  planId: number
): Promise<void> {
  const res = await api.post(
    `/api/apiduo/admin/coding/users/${userId}/subscriptions`,
    { plan_id: planId }
  )
  requireServerSuccess(res.data)
}

/** 用户详情抽屉专用作废接口：按订阅 ID 定位归属用户并校验 canManageTargetRole。 */
export async function invalidateUserCodingSubscription(
  subId: number,
  reason?: string,
  scope?: string
): Promise<string> {
  const res = await api.post(
    `/api/apiduo/admin/coding/subscriptions/${subId}/cancel`,
    { reason: reason || undefined, scope: scope || undefined }
  )
  requireServerSuccess(res.data)
  return typeof res.data?.message === 'string' ? res.data.message : ''
}
