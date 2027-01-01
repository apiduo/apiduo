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
import { useQuery, useQueryClient } from '@tanstack/react-query'

import { api } from '@/lib/api'

import type {
  AdminContactSettingResponse,
  BizInquiry,
  ContactHealthCheck,
  ContactPublicConfig,
  ContactRelease,
  ContactTree,
} from './types'

export const CONTACT_PUBLIC_QUERY_KEY = ['contact-support', 'public'] as const

export async function fetchPublicContact(): Promise<ContactPublicConfig | null> {
  const res = await api.get('/api/apiduo/contact', { skipErrorHandler: true })
  const payload = res?.data
  if (!payload?.success || !payload?.data) return null
  return payload.data as ContactPublicConfig
}

// usePublicContact 公共配置 hook：30s staleTime 与后端 Cache-Control 对齐，失败不跳 /500。
export function usePublicContact() {
  return useQuery({
    queryKey: CONTACT_PUBLIC_QUERY_KEY,
    queryFn: fetchPublicContact,
    staleTime: 30_000,
    retry: 1,
    meta: { errorPage: false },
  })
}

export async function fetchAdminContactSetting(): Promise<AdminContactSettingResponse> {
  const res = await api.get('/api/apiduo/admin/contact-setting')
  return res.data.data as AdminContactSettingResponse
}

export async function saveContactDraft(payload: {
  draft: ContactTree
  expected_published_revision: number
  base_draft_json: string
}) {
  const res = await api.put('/api/apiduo/admin/contact-setting/draft', payload, {
    skipErrorHandler: true,
  })
  return res.data.data
}

export async function previewContactDraft(payload: {
  draft: ContactTree
  site_key?: string
  profile_key?: string
  force_enable?: boolean
}) {
  const res = await api.post('/api/apiduo/admin/contact-setting/preview', payload)
  return res.data.data as { public_preview: ContactPublicConfig }
}

export async function publishContactDraft(payload: {
  expected_revision: number
  note: string
}) {
  const res = await api.post('/api/apiduo/admin/contact-setting/publish', payload, {
    skipErrorHandler: true,
  })
  return res.data.data as { revision: number }
}

export async function rollbackContactToRevision(payload: {
  target_revision: number
  expected_revision: number
}) {
  const res = await api.post('/api/apiduo/admin/contact-setting/rollback', payload, {
    skipErrorHandler: true,
  })
  return res.data.data as { revision: number }
}

export async function fetchContactReleases(page = 1) {
  const res = await api.get('/api/apiduo/admin/contact-setting/releases', {
    params: { page, page_size: 20 },
  })
  return res.data.data as { items: ContactRelease[]; total: number }
}

export async function fetchContactHealth() {
  const res = await api.get('/api/apiduo/admin/contact-setting/health')
  return res.data.data as { healthy: boolean; checks: ContactHealthCheck[] }
}

export async function submitPublicInquiry(
  body: {
    client_token: string
    inquiry_type: string
    company: string
    contact_name: string
    contact_way: string
    scale: string
    description: string
    website: string
  },
  turnstileToken?: string
) {
  const qs = turnstileToken ? `?turnstile=${encodeURIComponent(turnstileToken)}` : ''
  const res = await api.post(`/api/apiduo/contact-inquiries${qs}`, body, {
    skipErrorHandler: true,
  })
  return res.data.data as { ticket_no: string; status: string; duplicated?: boolean }
}

export async function fetchAdminInquiries(params: {
  status?: string
  page?: number
  page_size?: number
}) {
  const res = await api.get('/api/apiduo/admin/contact-inquiries', { params })
  return res.data.data as { items: BizInquiry[]; total: number; page: number }
}

export async function updateAdminInquiry(
  id: number,
  body: { status?: string; assignee?: string; note?: string }
) {
  const res = await api.patch(`/api/apiduo/admin/contact-inquiries/${id}`, body)
  return res.data.data as BizInquiry
}

export function useInvalidateContact() {
  const qc = useQueryClient()
  return () => {
    void qc.invalidateQueries({ queryKey: ['contact-support'] })
    void qc.invalidateQueries({ queryKey: CONTACT_PUBLIC_QUERY_KEY })
  }
}
