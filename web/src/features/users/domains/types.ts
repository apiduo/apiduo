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
import type { UserCodingSummary } from '../coding/types'

/** 业务域类型：钱包按量 / 订阅窗口计划 / 多量纲站点账本 */
export type UserDomainKind = 'wallet' | 'plan' | 'ledger'

export interface UserDomainFilterOption {
  value: string
  label: string
}

export interface UserDomainActionField {
  name: string
  label: string
  type: 'number' | 'integer' | 'text' | 'select' | 'textarea'
  required: boolean
  min?: number
  max?: number
  placeholder?: string
  options?: string[]
}

export interface UserDomainActionDescriptor {
  action_key: string
  label: string
  description?: string
  style: 'default' | 'destructive' | string
  require_scope?: string
  fields?: UserDomainActionField[]
}

export interface UserDomainDescriptor {
  id: string
  kind: UserDomainKind
  name: string
  icon: string
  order: number
  column_default: boolean
  has_custom_panel: boolean
  enabled: boolean
  filters?: UserDomainFilterOption[]
  actions?: UserDomainActionDescriptor[]
}

export interface UserDomainMetric {
  label: string
  unit?: string
  value?: number
  limit?: number
  display_text?: string
}

export interface UserDomainSummary {
  domain: string
  kind: UserDomainKind
  active: boolean
  status: 'ok' | 'warning' | 'exhausted' | 'expired' | 'idle' | string
  badge?: string
  headline: string
  primary_text?: string
  percent: number | null
  sub_text?: string
  metrics?: UserDomainMetric[]
  end_time?: number
  raw?: unknown
}

export interface UserDomainPoolSection {
  site_id?: string
  pool_tier?: string
  unit_code: string
  title: string
  used: number
  held: number
  total: number
  percent: number
  expires_at?: number
  grant_type?: string
  pool_kind: string
  status: string
}

export interface UserDomainItemRow {
  title: string
  subtitle?: string
  status: string
  fields?: Record<string, string>
  percent?: number | null
}

export interface UserDomainDetailSection {
  kind: 'pools' | 'items' | string
  title: string
  note?: string
  pools?: UserDomainPoolSection[]
  items?: UserDomainItemRow[]
}

export interface UserDomainDetailPayload {
  domain_id: string
  summary?: UserDomainSummary | null
  stats?: UserDomainMetric[]
  sections?: UserDomainDetailSection[]
  notes?: string[]
  available: boolean
}

export type UserDomainRow = {
  id: number
  username: string
  display_name?: string
  email?: string
  remark?: string
  group?: string
  role: number
  status: number
  quota: number
  used_quota: number
  request_count: number
  created_at?: number
  last_login_at?: number
  aff_code?: string
  deleted_at?: string | null
  growth_quota_30d?: number
  growth_trend?: string
  growth_tier?: string
  coding?: UserCodingSummary | null
  domain_summaries?: Record<string, UserDomainSummary>
}
