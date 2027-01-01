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
export interface UserCodingSummary {
  active_count: number
  total_count: number
  plan_titles: string
  primary_sub_id: number
  primary_plan_id: number
  amount_total: number
  amount_used: number
  short_window_quota: number
  short_window_used: number
  short_window_seconds: number
  short_window_pct: number
  long_window_quota: number
  long_window_used: number
  long_window_pct: number
  window_available: boolean
  concurrency_limit: number
  concurrency_active: number
  token_active: number
  token_limit: number
  team_seats: number
  seats_used: number
  end_time: number
  has_any_sub: boolean
  all_time_used_quota: number
  peak_plan_title: string
  peak_window_kind: 'short' | 'long' | 'total' | string
  peak_window_quota: number
  peak_window_used: number
  peak_window_pct: number
  peak_window_seconds: number
}

export type UserWithCodingSummary = {
  id: number
  username: string
  display_name?: string
  coding?: UserCodingSummary | null
}

export type CodingSubscriptionSnapshot = {
  id: number
  user_id: number
  plan_id: number
  amount_total: number
  amount_used: number
  start_time: number
  end_time: number
  status: string
  source: string
  next_reset_time?: number
  coding_enabled: boolean
  coding_reset_pending?: boolean
  coding_window_5h_quota: number
  coding_window_week_quota: number
  coding_concurrency_limit: number
  coding_token_limit: number
  coding_team_seats: number
  coding_seat_token_limit: number
  coding_seat_concurrency_limit: number
  coding_rpm_limit: number
  coding_reset_total: number
  coding_reset_used: number
  coding_gate_recovery: boolean
  coding_last_reset_at: number
  site_key?: string
  quota_per_credit?: number
}

export interface UserCodingSubscriptionDetail {
  pool_kind?: string
  subscription: CodingSubscriptionSnapshot
  plan_title: string
  plan_enabled: boolean
  plan_price_amount: number
  effective_status: 'active' | 'expired' | 'cancelled' | string
  short_window_seconds: number
  long_window_seconds: number
  short_window_used: number
  long_window_used: number
  short_window_release_at: number
  short_window_reset_at: number
  long_window_release_at: number
  long_window_reset_at: number
  concurrency_active: number
  rpm_used: number
  gate_available: boolean
  active_token_count: number
  used_seat_count: number
  usage_7d_quota: number
  usage_7d_requests: number
}

export interface UserCodingTokenDetail {
  id: number
  user_subscription_id: number
  plan_title: string
  seat_id: number
  seat_name: string
  name: string
  token_prefix: string
  status: string
  raw_status: string
  expires_at: number
  last_used_at: number
  created_at: number
  risk_state: string
}

export interface UserCodingWalletInfo {
  quota: number
  used_quota: number
  request_count: number
  all_coding_used_quota: number
  regular_tokens_active: number
  regular_tokens_total: number
}

export interface AdminUserSitePoolGroup {
  site_key: string
  site_name: string
  quota_per_credit: number
  unit_label: string
  report: import('@/features/apiduo-coding-plan/types').SitePoolBalanceReport
}

export interface UserCodingDetail {
  site_pools?: AdminUserSitePoolGroup[]
  enabled: boolean
  display_name: string
  active_count: number
  subscriptions: UserCodingSubscriptionDetail[]
  tokens: UserCodingTokenDetail[]
  wallet: UserCodingWalletInfo
  usage_7d_quota: number
  usage_7d_requests: number
  usage_7d_available: boolean
}

export type UserCodingFilter =
  | ''
  | 'active'
  | 'none'
  | 'never'
  | 'expired_only'
  | 'exhausted'
  | 'window_high'
