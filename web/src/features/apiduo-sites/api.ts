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

export type SiteModelRateInput = {
  public_id: string
  target_id: string
  enabled: boolean
  pin_credits: number
  pout_credits: number
  pcr_credits: number
  pcc_credits: number
  pcc1h_credits?: number
  multiple?: number
}

export type SiteProfileDoc = {
  schema_version?: number
  site_key: string
  ecosystem: string
  template_key: string
  surface?: string
  hosts: string[]
  public_origin: string
  brand: {
    site_name: string
    logo: string
    primary_color: string
    icp_number: string
    brand_short: string
  }
  auth: {
    auth_methods: string[]
    mobile_register_enabled: boolean
    password_login_enabled: boolean
    wechat_login_enabled: boolean
  }
  unit: {
    kind: 'credits' | 'currency'
    unit_label: string
    quota_per_unit: number
  }
  settlement: {
    methods: string[]
    allow_balance_pay: boolean
  }
  hero: {
    badge: string
    title_a: string
    title_hl: string
    title_b: string
    lead: string
  }
  plan_ids: number[]
  models: SiteModelRateInput[]
  onboarding: Array<{
    kind: string
    target: string
    title: string
    summary: string
    endpoint?: string
    prompt_template?: string
    extra_notices?: string[]
  }>
  updated_at?: number
}

export type SiteProfileSummary = {
  id: number
  site_key: string
  kind?: string
  notify_only?: boolean
  enabled: boolean
  lock_revision: number
  live_version: number
  live_revision_id: number
  draft: SiteProfileDoc
  published_doc: SiteProfileDoc | null
  updated_at: number
  created_at: number
}

export type SiteDetailPayload = {
  id: number
  site_key: string
  enabled: boolean
  lock_revision: number
  live_version: number
  draft: SiteProfileDoc
  live: SiteProfileDoc | null
  revisions: Array<{
    id: number
    version: number
    publish_note: string
    published_by: string
    created_at: number
    content_hash: string
  }>
}

export type PreflightItem = {
  level: 'pass' | 'warn' | 'fail'
  code: string
  text: string
}

type ApiEnvelope<T> = { success?: boolean; message?: string; data?: T }

function unwrap<T>(payload: ApiEnvelope<T> | undefined): T {
  if (!payload || payload.success === false) {
    throw new Error(payload?.message || 'Request failed')
  }
  return payload.data as T
}

export const SITE_MATRIX_QUERY_KEY = ['apiduo-admin-site-matrix']

export async function listSiteProfiles(): Promise<SiteProfileSummary[]> {
  const res = await api.get<ApiEnvelope<SiteProfileSummary[]>>('/api/apiduo/admin/sites')
  return unwrap(res.data) ?? []
}

export async function getSiteProfile(siteKey: string): Promise<SiteDetailPayload> {
  const res = await api.get<ApiEnvelope<SiteDetailPayload>>(
    `/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}`
  )
  return unwrap(res.data)
}

export async function createSiteProfile(input: {
  site_key: string
  ecosystem: string
  host: string
  clone_from?: string
}) {
  const res = await api.post<ApiEnvelope<Record<string, unknown>>>('/api/apiduo/admin/sites', input)
  return unwrap(res.data)
}

export async function saveSiteDraft(
  siteKey: string,
  doc: SiteProfileDoc,
  expectedLock: number
) {
  const res = await api.put<ApiEnvelope<{ lock_revision: number; draft: SiteProfileDoc }>>(
    `/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}/draft`,
    { doc, expected_lock_revision: expectedLock }
  )
  return unwrap(res.data)
}

export async function preflightSite(
  siteKey: string,
  doc: SiteProfileDoc,
  forPublish: boolean
): Promise<{ ok: boolean; items: PreflightItem[]; doc: SiteProfileDoc }> {
  const res = await api.post<
    ApiEnvelope<{ ok: boolean; items: PreflightItem[]; doc: SiteProfileDoc }>
  >(`/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}/preflight`, {
    doc,
    for_publish: forPublish,
  })
  return unwrap(res.data)
}

export async function publishSite(
  siteKey: string,
  doc: SiteProfileDoc,
  expectedLock: number,
  note: string
) {
  const res = await api.post<ApiEnvelope<{ version: number; content_hash: string; doc: SiteProfileDoc }>>(
    `/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}/publish`,
    { doc, expected_lock_revision: expectedLock, note }
  )
  return unwrap(res.data)
}

export async function rollbackSite(siteKey: string, version: number, expectedLock: number) {
  const res = await api.post<ApiEnvelope<{ version: number }>>(
    `/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}/rollback`,
    { version, expected_lock_revision: expectedLock }
  )
  return unwrap(res.data)
}

export async function upsertSitePlan(
  siteKey: string,
  input: {
    plan_id?: number
    title: string
    subtitle?: string
    sale_price_cny: number
    credits: number
    window_short_credits?: number
    window_long_credits?: number
    concurrency?: number
    token_limit?: number
    enabled: boolean
    sort_order?: number
    pool_kind?: 'subscription' | 'yearly' | 'topup'
    validity_days?: number
    expected_lock_revision?: number
  }
) {
  const res = await api.post<ApiEnvelope<{ id: number; title: string }>>(
    `/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}/plans`,
    input
  )
  return unwrap(res.data)
}

export interface SiteNotifyConfig {
  site_key: string
  enabled: boolean
  expiry_days: number[]
  low_balance_percent: number
  daily_sms_limit_per_phone: number
  allow_sms: boolean
  allow_email: boolean
  allow_webhook: boolean
  sms_provider: 'inherit' | 'volc' | 'aliyun' | string
  volc_sms_account?: string
  volc_sign_name?: string
  volc_access_key_id?: string
  volc_sk_configured?: boolean
  aliyun_sign_name?: string
  aliyun_access_key_id?: string
  aliyun_sk_configured?: boolean
  expiry_template_id: string
  expiry_template_param_map: Record<string, string>
  low_balance_template_id: string
  low_balance_template_param_map: Record<string, string>
  custom_expiry_title?: string
  custom_expiry_body?: string
  custom_low_title?: string
  custom_low_body?: string
  revision: number
}

export interface SiteNotifyCapabilities {
  supported_providers: string[]
  default_api: string
  inheritable_ready: boolean
  inheritable_provider?: string
  inheritable_sign?: string
}

export async function getSiteNotifyConfig(siteKey: string) {
  const res = await api.get<
    ApiEnvelope<{
      config: SiteNotifyConfig
      revision: number
      sms_capabilities: SiteNotifyCapabilities
      variable_dictionary: Record<string, string>
    }>
  >(`/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}/notify-config`)
  return unwrap(res.data)
}

export async function saveSiteNotifyConfig(
  siteKey: string,
  body: Record<string, unknown> & { expected_revision?: number }
) {
  const res = await api.put<ApiEnvelope<{ config: SiteNotifyConfig; revision: number }>>(
    `/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}/notify-config`,
    body
  )
  return unwrap(res.data)
}

export async function testSiteNotifySms(
  siteKey: string,
  body: {
    phone?: string
    user_id?: number
    scene: 'expiry' | 'low_balance'
    dry_run: boolean
  }
) {
  const res = await api.post<ApiEnvelope<Record<string, unknown>>>(
    `/api/apiduo/admin/sites/${encodeURIComponent(siteKey)}/notify-config/test-sms`,
    body
  )
  return unwrap(res.data)
}
