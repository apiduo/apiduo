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
// APIDUO:contact-support: frontend types & channel schema registry.
export interface ContactItem {
  id: string
  type: string
  enabled: boolean
  fields: Record<string, unknown>
}

export interface ContactSection {
  id: string
  title: string
  desc?: string
  icon?: string
  layout: 'cards' | 'hero-qr' | 'social-grid' | 'stack'
  cols: number
  accent: 'brand' | 'wecom' | 'ink' | string
  enabled: boolean
  scope?: string
  items: ContactItem[]
  origin?: 'global' | 'profile' | 'site'
  is_new_in_site?: boolean
  overridden?: boolean
}

export interface ContactPlacements {
  home: boolean
  contact_page: boolean
  header_link: boolean
  footer_icons: boolean
  console_help: boolean
}

export interface ContactInquiries {
  form_enabled: boolean
  wecom_webhook?: string
  ip_rate_limit_per_hr: number
}

export interface ContactLayer {
  fields?: Record<string, unknown>
  sections?: Record<string, ContactSection | null>
  order?: string[]
}

export interface ContactTree {
  global: ContactLayer
  profiles: Record<string, ContactLayer>
  sites: Record<string, ContactLayer>
}

export interface ContactPublicConfig {
  enabled: boolean
  site_key: string
  rolled_out: boolean
  profile_key?: string
  title: string
  subtitle: string
  fallback_email: string
  reply_hours: string
  biz_sla: string
  placements: ContactPlacements
  has_form: boolean
  sections: ContactSection[]
}

export interface ChannelFieldSpec {
  key: string
  label: string
  type: 'text' | 'url' | 'email' | 'number' | 'select' | 'textarea' | 'switch'
  required?: boolean
  span?: string
  options?: [string, string][]
  placeholder?: string
  hint?: string
  rows?: number
  max_len?: number
}

export interface ChannelTypeSpec {
  type: string
  label: string
  badge: string
  action: 'qr' | 'link' | 'copyEmail' | 'form' | 'openAI' | 'bannerLink' | 'none'
  brand_key?: string
  fields: ChannelFieldSpec[]
}

export interface ContactRelease {
  revision: number
  note: string
  operator: string
  published_at: number
  tree_json?: string
}

export interface BizInquiryNote {
  at: string
  by: string
  text: string
}

export interface BizInquiry {
  id: number
  ticket_no: string
  site_key: string
  inquiry_type: string
  company: string
  contact_name: string
  contact_way: string
  scale: string
  description: string
  status: string
  assignee: string
  created_at: string
  notes: BizInquiryNote[]
}

export interface AdminContactSettingResponse {
  draft: ContactTree
  draft_json: string
  published: ContactTree
  published_revision: number
  diff_summary: Record<string, string[]>
  channel_types: ChannelTypeSpec[]
  profiles: { key: string; label: string; target: string }[]
  rollout_site_keys: string[]
}

export interface ContactHealthCheck {
  name: string
  status: 'ok' | 'warn'
  detail: string
}

// 第一期前端只挂主站：site_key === 'main' 且 rolled_out=true 才显示。
export const MAIN_SITE_KEY = 'main'

export const CHANNEL_ACTION_LABEL: Record<string, string> = {
  qr: 'Open QR dialog',
  link: 'Open external link',
  copyEmail: 'Show email card',
  form: 'Open inquiry form',
  openAI: 'Open AI support entry',
  bannerLink: 'Open banner link',
  none: 'Display only',
}
