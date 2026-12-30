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
import { api } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import type {
  UserDomainActionDescriptor,
  UserDomainDescriptor,
  UserDomainDetailPayload,
  UserDomainRow,
} from './types'

export interface UsersWithDomainsParams {
  p: number
  page_size: number
  keyword?: string
  status?: string
  role?: string
  group?: string
  sort_by?: string
  sort_order?: string
  domainFilters?: Record<string, string>
}

export interface UsersWithDomainsPage {
  items: UserDomainRow[]
  total: number
  page: number
  page_size: number
  domains?: UserDomainDescriptor[]
}

export function buildDomainFilterParams(
  domainFilters?: Record<string, string>
): Record<string, string[]> {
  if (!domainFilters) return {}
  const values: string[] = []
  for (const [domainId, key] of Object.entries(domainFilters)) {
    if (key && key !== 'all') {
      values.push(`${domainId}=${key}`)
    }
  }
  return values.length > 0 ? { domain_filter: values } : {}
}

export async function getUserDomainDirectory(): Promise<
  UserDomainDescriptor[]
> {
  const res = await api.get('/api/user/domains')
  const body = requireServerSuccess(res.data) as {
    data?: { domains?: UserDomainDescriptor[] }
  }
  return body.data?.domains ?? []
}

export async function getUsersWithDomains(
  params: UsersWithDomainsParams
): Promise<UsersWithDomainsPage> {
  const search = new URLSearchParams()
  search.set('p', String(params.p))
  search.set('page_size', String(params.page_size))
  if (params.keyword) search.set('keyword', params.keyword)
  if (params.status) search.set('status', params.status)
  if (params.role) search.set('role', params.role)
  if (params.group) search.set('group', params.group)
  if (params.sort_by) search.set('sort_by', params.sort_by)
  if (params.sort_order) search.set('sort_order', params.sort_order)
  for (const v of buildDomainFilterParams(params.domainFilters).domain_filter ??
    []) {
    search.append('domain_filter', v)
  }

  const res = await api.get('/api/user/domains/list', { params: search })
  const body = requireServerSuccess(res.data) as {
    data?: UsersWithDomainsPage
  }
  if (!body.data) throw createServerError(body)
  return body.data
}

export async function getUserDomainDetail(
  domainId: string,
  userId: number
): Promise<UserDomainDetailPayload> {
  const res = await api.get(
    `/api/user/domains/${encodeURIComponent(domainId)}/user/${userId}`
  )
  const body = requireServerSuccess(res.data) as {
    data?: UserDomainDetailPayload
  }
  if (!body.data) throw createServerError(body)
  return body.data
}

export async function executeUserDomainAction(params: {
  domainId: string
  userId: number
  action: UserDomainActionDescriptor
  reason: string
  values: Record<string, unknown>
}): Promise<string> {
  const res = await api.post(
    `/api/user/domains/${encodeURIComponent(params.domainId)}/user/${params.userId}/actions/${encodeURIComponent(params.action.action_key)}`,
    {
      reason: params.reason,
      params: params.values,
    }
  )
  const body = requireServerSuccess(res.data) as {
    data?: { message?: string }
  }
  return body.data?.message || ''
}
