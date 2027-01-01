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
import type { CodingPlanCurrencySetting } from './lib/currency'

/** 与 controller.CodingPlanAdminView 一一对应。 */
export type CodingPlanView = {
  id: number
  title: string
  subtitle: string
  price_amount: number
  currency: string
  total_amount: number
  enabled: boolean
  sort_order: number
  coding_enabled: boolean
  coding_protocols: string[]
  coding_model_prefixes: string[]
  coding_window_5h_quota: number
  coding_window_week_quota: number
  coding_concurrency_limit: number
  coding_token_limit: number
  /** 兼容尚未返回分组配置的旧管理端视图。 */
  coding_team_seats?: number
  coding_seat_token_limit?: number
  coding_seat_concurrency_limit?: number
  coding_rpm_limit: number
  coding_window_short_seconds: number
  coding_window_long_seconds: number
  coding_reset_limit: number
  /** 白名单解析到站点目录后的具体模型名（只读展示；缺省回退前缀）。 */
  coding_models?: string[]
  /** 超出通用模型的额外模型名（高阶套餐额外包含）。 */
  coding_extra_models?: string[]
  coding_version: string
  allow_balance_pay: boolean
  stripe_price_id: string
  creem_product_id: string
  waffo_pancake_product_id: string
  max_purchase_per_user: number
  /** 仅限账号首次购买本计划（本计划历史无订阅/成功订单，终身 1 次）。 */
  first_purchase_only?: boolean
  duration_unit: string
  duration_value: number
  custom_seconds: number
  updated_at: number
}

export type CodingPlanSiteBranding = { site_name: string; logo: string }

/** WorkBuddy 深链模板覆盖（空字符串表示该段使用前端内置默认）。 */
export type CodingPlanWorkBuddyLink = {
  url_template: string
  prompt_template: string
}

export type CodingPlanAdminPayload = {
  enabled: boolean
  ledger_audit_enabled?: boolean
  display_name: string
  display_currency: CodingPlanCurrencySetting
  site_branding: CodingPlanSiteBranding
  /** WorkBuddy 深链 URL/提示词模板覆盖；空模板回落内置默认。 */
  workbuddy_link?: CodingPlanWorkBuddyLink
  /** 站点可用模型名列表（配置页模型选择器数据源）；无数据时为空数组。 */
  model_options: string[]
  /** 通用模型前缀（对所有套餐生效）。 */
  common_model_prefixes?: string[]
  /** 通用模型前缀解析出的具体模型名。 */
  common_models?: string[]
  /** 自定义模型展示顺序（模型名列表，靠前优先）；空数组表示默认按发布时间/上架时间倒序。 */
  model_order?: string[]
  plans: CodingPlanView[]
}

/** PUT /api/apiduo/admin/coding/settings 的请求体（各字段都可单独提交）。 */
export type CodingPlanSettingsUpdatePayload = {
  enabled?: boolean
  ledger_audit_enabled?: boolean
  display_name?: string
  display_currency?: CodingPlanCurrencySetting
  site_branding?: CodingPlanSiteBranding
  workbuddy_link?: CodingPlanWorkBuddyLink
  common_model_prefixes?: string[]
  model_order?: string[]
}

export type CodingPlanSettingsPayload = {
  enabled: boolean
  ledger_audit_enabled?: boolean
  display_name: string
  display_currency?: CodingPlanCurrencySetting
  site_branding?: CodingPlanSiteBranding
  workbuddy_link?: CodingPlanWorkBuddyLink
  common_model_prefixes?: string[]
  model_order?: string[]
}

/** PUT /api/apiduo/admin/coding/plans/:id 的请求体。 */
export type CodingPlanUpdatePayload = {
  coding_version?: string
  title: string
  subtitle: string
  price_amount: number
  total_amount: number
  enabled: boolean
  sort_order: number
  coding_enabled: boolean
  coding_model_prefixes: string[]
  coding_window_5h_quota: number
  coding_window_week_quota: number
  coding_concurrency_limit: number
  coding_token_limit: number
  coding_team_seats?: number
  coding_seat_token_limit?: number
  coding_seat_concurrency_limit?: number
  coding_rpm_limit: number
  coding_window_short_seconds: number
  coding_window_long_seconds: number
  coding_reset_limit: number
  allow_balance_pay: boolean
  stripe_price_id: string
  creem_product_id: string
  waffo_pancake_product_id: string
  max_purchase_per_user: number
  first_purchase_only?: boolean
  duration_unit: string
  duration_value: number
  custom_seconds: number
  site_key?: string
  sale_price_fen?: number
  entitlement_version?: number
}

/** POST /api/apiduo/admin/coding/plans 的请求体：新建草稿默认按月，可同时指定时长。 */
export type CodingPlanCreatePayload = {
  coding_team_seats?: number
  coding_seat_token_limit?: number
  coding_seat_concurrency_limit?: number
  title: string
  duration_unit?: string
  duration_value?: number
  custom_seconds?: number
}

/** 与 controller.CodingPlanPublicView 一一对应：用户侧在售档位。 */
export type CodingPlanPublicView = {
  id: number
  title: string
  subtitle: string
  price_amount: number
  currency: string
  total_amount: number
  sort_order: number
  coding_protocols: string[]
  coding_model_prefixes: string[]
  coding_window_5h_quota: number
  coding_window_week_quota: number
  coding_concurrency_limit: number
  coding_token_limit: number
  coding_team_seats?: number
  coding_seat_token_limit?: number
  coding_seat_concurrency_limit?: number
  coding_rpm_limit: number
  coding_window_short_seconds: number
  coding_window_long_seconds: number
  coding_reset_limit: number
  coding_models?: string[]
  coding_extra_models?: string[]
  /** 购买接线：可用支付方式与限购计数（不含 provider 产品号等内部字段）。 */
  allow_balance_pay: boolean
  supports_stripe: boolean
  supports_creem: boolean
  supports_waffo_pancake: boolean
  max_purchase_per_user: number
  purchased_count: number
  /** 仅限账号首次购买本计划：purchased_count 取账号是否已购过本计划（0/1）。 */
  first_purchase_only?: boolean
  duration_unit: string
  duration_value: number
  custom_seconds: number
  site_key?: string
  sale_price_fen?: number
  entitlement_version?: number
  pool_kind?: 'subscription' | 'yearly' | 'topup' | string
}

export type CodingPlanCatalogPayload = {
  enabled: boolean
  display_name: string
  plans: CodingPlanPublicView[]
}

/** 与 controller.CodingPlanCurrentView 一一对应：购买时快照。 */
export type CodingPlanCurrentSubscription = {
  pool_kind?: 'subscription' | 'yearly' | 'topup' | string
  gate_available?: boolean
  user_subscription_id: number
  plan_id: number
  plan_title: string
  status: string
  amount_total: number
  amount_used: number
  start_time: number
  end_time: number
  coding_protocols: string[]
  coding_model_prefixes: string[]
  coding_window_5h_quota: number
  coding_window_week_quota: number
  coding_concurrency_limit: number
  coding_token_limit: number
  coding_team_seats?: number
  coding_seat_token_limit?: number
  coding_seat_concurrency_limit?: number
  coding_rpm_limit: number
  coding_window_short_seconds: number
  coding_window_long_seconds: number
  coding_version: string
  coding_models?: string[]
  window_5h_used: number
  window_week_used: number
  /** 滚动窗口释放/清空时间（秒级时间戳，0 = 无活跃占用或用量数据降级）。 */
  window_5h_release_at?: number
  window_5h_reset_at?: number
  window_week_release_at?: number
  window_week_reset_at?: number
  concurrency_active: number
  rpm_used: number
  reset_total: number
  reset_used: number
  reset_remaining: number
  last_reset_at: number
  site_key?: string
  quota_per_credit?: number
  entitlement_version?: number
}

/** Per-pool balance, expiry and burn-pace statistics (GET /api/apiduo/coding-plan/pool-balances). */
export type SitePoolBalanceItem = {
  subscription_id: number
  plan_id: number
  plan_title: string
  pool_kind: string
  quota_per_credit: number
  amount_total: number
  amount_used: number
  remaining: number
  percent_used: number
  start_time: number
  end_time: number
  days_remaining: number
  expiring_soon: boolean
  expiring_soon_quota: number
  recent_consumed: number
  recent_window_days: number
  daily_avg: number
  estimated_days_left: number
  priority_rank: number
}

export type SitePoolBalanceReport = {
  site_key: string
  quota_per_credit: number
  total_amount: number
  total_used: number
  total_remaining: number
  subscription_remaining: number
  yearly_remaining: number
  topup_remaining: number
  expiring_soon_quota: number
  expiring_soon_days: number
  next_expiry_at: number
  recent_daily_avg: number
  pools: SitePoolBalanceItem[]
}

export type CodingPlanPoolBalancesSummary = {
  site_key?: string
  quota_per_credit?: number
  total_remaining?: number
  subscription_remaining?: number
  yearly_remaining?: number
  topup_remaining?: number
  expiring_soon_quota?: number
  expiring_soon_days?: number
  next_expiry_at?: number
  recent_daily_avg?: number
}

export type CodingPlanStatusPayload = {
  enabled: boolean
  display_name: string
  current: CodingPlanCurrentSubscription | null
  /** 全部生效中的 Coding 订阅（按 end_time asc）；current 保留为第一条。 */
  subscriptions?: CodingPlanCurrentSubscription[]
  pool_balances?: CodingPlanPoolBalancesSummary
}

export type CodingPlanConcurrencyUpdate = {
  coding_concurrency_limit: number
  expected_concurrency_limit: number
  reason: string
}

export type CodingPlanConcurrencyResult = {
  user_subscription_id: number
  user_id: number
  plan_id: number
  previous_concurrency_limit: number
  coding_concurrency_limit: number
  changed: boolean
}

/** POST /api/apiduo/admin/coding/subscriptions/:id/resets 的返回体。 */
export type CodingPlanGrantResetResult = {
  user_subscription_id: number
  reset_total: number
  reset_used: number
  reset_remaining: number
}

/** 与 controller.CodingPlanTokenView 一一对应；plaintext 只在创建成功时出现一次。 */
export type CodingPlanToken = {
  seat_id?: number
  seat_name?: string
  id: number
  user_subscription_id: number
  name: string
  token_prefix: string
  protocols: string[]
  status: string
  expires_at: number
  revoked_at: number
  last_used_at: number
  created_at: number
  updated_at: number
  plaintext?: string
}

export type CodingPlanTokenListPayload = {
  tokens: CodingPlanToken[]
}

/** POST /api/apiduo/coding-plan/tokens 的请求体。 */
export type CodingPlanTokenCreatePayload = {
  seat_id?: number
  name: string
  subscription_id?: number
  expires_at?: number
  protocols?: string[]
}

/** PATCH /api/apiduo/coding-plan/tokens/:id 的请求体。 */
export type CodingPlanTokenUpdatePayload = {
  name?: string
  expires_at?: number
  protocols?: string[]
  status?: string
}

/** 匿名落地页可见的公开档位（与 controller.CodingPlanLandingView 一一对应）。 */
export type CodingPlanLandingPlan = {
  id: number
  title: string
  subtitle: string
  price_amount: number
  currency: string
  total_amount: number
  sort_order: number
  coding_protocols: string[]
  coding_model_prefixes: string[]
  coding_window_5h_quota: number
  coding_window_week_quota: number
  coding_window_short_seconds: number
  coding_window_long_seconds: number
  coding_concurrency_limit: number
  coding_token_limit: number
  coding_team_seats?: number
  coding_seat_token_limit?: number
  coding_seat_concurrency_limit?: number
  coding_rpm_limit: number
  coding_reset_limit: number
  /** 仅限账号首次购买本计划（落地页展示首开优惠标识）。 */
  first_purchase_only?: boolean
  coding_models?: string[]
  coding_extra_models?: string[]
  duration_unit: string
  duration_value: number
  custom_seconds: number
  site_key?: string
  sale_price_fen?: number
  entitlement_version?: number
  pool_kind?: 'subscription' | 'yearly' | 'topup' | string
}

/** 落地页模型卡片的只读元数据（来自模型广场的模型元数据行）。 */
export type CodingPlanModelDetail = {
  description?: string
  vendor_name?: string
  icon?: string
  input_modalities?: string[]
  output_modalities?: string[]
  capabilities?: string[]
}

/** GET /api/apiduo/coding-plans/public 的返回体。 */
export type CodingPlanLandingPayload = {
  enabled: boolean
  display_name: string
  /** 通用模型前缀（对所有套餐生效）。 */
  common_model_prefixes?: string[]
  /** 通用模型解析出的具体模型名（所有在售套餐共同包含）。 */
  common_models?: string[]
  /** 模型名 → 展示元数据（描述/厂商/图标/模态能力）。 */
  model_details?: Record<string, CodingPlanModelDetail>
  plans: CodingPlanLandingPlan[]
}

/** 用量统计（套餐概览看板）：请求数、输入/输出 token 与折算额度消耗的合计。 */
export type CodingPlanUsageSummary = {
  requests: number
  prompt_tokens: number
  completion_tokens: number
  consumed: number
}

/** 趋势图上的一天（无调用的日期由后端补零）。 */
export type CodingPlanUsageDay = CodingPlanUsageSummary & {
  date: string
}

/** 按模型聚合的用量。 */
export type CodingPlanUsageModel = CodingPlanUsageSummary & {
  model: string
}

/** 最近一条调用记录。 */
export type CodingPlanUsageRecent = {
  created_at: number
  model: string
  token_name: string
  prompt_tokens: number
  completion_tokens: number
  consumed: number
  use_time_ms: number
}

/** GET /api/apiduo/coding-plan/usage 的返回体（后端 model.CodingPlanUsage）。 */
export type CodingPlanUsagePayload = {
  days: number
  tz_offset_minutes: number
  start_time: number
  end_time: number
  summary: CodingPlanUsageSummary
  series: CodingPlanUsageDay[]
  models: CodingPlanUsageModel[]
  recent: CodingPlanUsageRecent[]
}

export type CodingPlanReadiness = {
  ready: boolean
  issues: string[]
  checks: {
    payment_compliance_confirmed: boolean
    coding_plan_enabled: boolean
    redis_ready: boolean
    group_ratio_coding: boolean
    on_sale_plans: number
    coding_channels: number
  }
}

export type CodingPlanInviteAsset = 'coding_quota' | 'coupon'

export type CodingPlanInviteRewardStatus =
  | 'pending'
  | 'vested'
  | 'available'
  | 'reserved'
  | 'applied'
  | 'void'
  | 'expired'

export type CodingPlanInviteReward = {
  id: number
  asset: CodingPlanInviteAsset
  party: 'inviter' | 'invitee'
  kind: 'grant' | 'clawback'
  status: CodingPlanInviteRewardStatus
  face_fen: number
  quota: number
  expires_at: number
  created_at: number
  applied_at: number
  reason: string
  plan_id: number
  invitee_name?: string
}

export type CodingPlanInviteConfig = {
  hold_days: number
  activation_window_days: number
  coupon_valid_days: number
  credit_valid_days: number
  cap_fen_per_order: number
  rate_bp_by_plan: Record<string, number>
  cap_fen_by_plan: Record<string, number>
  coupon_face_fen_by_plan: Record<string, number>
  coupon_eligible_plan_ids: number[]
  inviter_30d_max_grants: number
  inviter_30d_max_face_fen: number
  providers: string[]
}

export type CodingPlanInviteCandidate = {
  code: string
  inviter_name: string
  asset: CodingPlanInviteAsset
  expires_at: number
}

export type CodingPlanInviteSelf = {
  enabled: boolean
  shadow: boolean
  asset: CodingPlanInviteAsset
  code: string
  linked: boolean
  inviter: { name: string; bound_at: number } | null
  candidate: CodingPlanInviteCandidate | null
  eligible_to_invite: boolean
  eligible_to_be_invited: boolean
  ineligible_reason: string
  stats: {
    confirmed: number
    pending: number
    available: number
    applied: number
  }
  rewards: CodingPlanInviteReward[]
  config: CodingPlanInviteConfig
}

export type CodingPlanInviteTouch = {
  valid: boolean
  inviter_name?: string
  asset?: CodingPlanInviteAsset
}

export type CodingPlanInviteBinding = { linked: true; inviter_name: string }

export type CodingPlanInviteClaim = {
  applied_count: number
  applied_quota: number
  applied_face_fen: number
}

export type CodingPlanInviteCoupon = {
  id: number
  face_fen: number
  expires_at: number
  eligible_plan_ids: number[]
}

export type CodingPlanInviteCoupons = {
  asset: CodingPlanInviteAsset
  coupons: CodingPlanInviteCoupon[]
}

export type CodingPlanInviteQuoteRequest = {
  plan_id: number
  coupon_id?: number
}

export type CodingPlanInviteQuote = {
  list_fen: number
  discount_fen: number
  payable_fen: number
  coupon_id?: number
}

export type CodingPlanCouponPaymentRequest = {
  plan_id: number
  payment_method: string
  coupon_id: number
}

export type CodingPlanCouponPaymentResponse = {
  success?: boolean
  message?: string
  data?: unknown
  url?: string
}

export type CodingPlanInviteAdminSettings = CodingPlanInviteConfig & {
  enabled: boolean
  shadow: boolean
  reward_asset: CodingPlanInviteAsset
  daily_global_face_cap_fen: number
  monthly_budget_bp: number
  allow_inviter_ids: number[]
}

export type CodingPlanInviteAdminReward = Omit<
  CodingPlanInviteReward,
  'invitee_name'
> & {
  inviter_user_id: number
  invitee_user_id: number
  beneficiary_user_id: number
  source_order_id: number
  source_trade_no: string
}

export type CodingPlanInviteRewardFilters = {
  page: number
  page_size: number
  status?: CodingPlanInviteRewardStatus | ''
  kind?: CodingPlanInviteReward['kind'] | ''
  asset?: CodingPlanInviteAsset | ''
}

export type CodingPlanInviteAdminRewards = {
  items: CodingPlanInviteAdminReward[]
  total: number
}

export type CodingPlanForbiddenCode =
  | 'coding_scope_not_allowed'
  | 'coding_seat_budget_exhausted'

export type CodingPlanSeat = {
  usage_available: boolean
  id: number
  user_subscription_id: number
  name: string
  kind: 'personal' | 'project' | 'service'
  status: 'active' | 'suspended' | 'archived'
  budget_mode: 'shared' | 'soft' | 'enforced'
  budget_quota: number
  concurrency_limit: number
  effective_concurrency_limit: number
  active_concurrency: number
  concurrency_available: boolean
  note: string
  version: number
  created_at: number
  updated_at: number
  archived_at: number
  token_count: number
  active_token_count: number
  used_quota: number
  reserved_quota: number
  occupied_quota: number
  last_used_at: number
}

export type CodingPlanSeatListPayload = {
  usage_available: boolean
  subscription_id: number
  plan_title: string
  team_enabled: boolean
  coding_team_seats: number
  coding_seat_token_limit: number
  coding_seat_concurrency_limit: number
  concurrency_available: boolean
  coding_token_limit: number
  used_seat_slots: number
  seats: CodingPlanSeat[]
}

export type CodingPlanSeatCreatePayload = Pick<
  CodingPlanSeat,
  'name' | 'note' | 'budget_mode' | 'budget_quota'
> & {
  kind: CodingPlanSeat['kind']
  concurrency_limit?: number
}
export type CodingPlanSeatUpdatePayload = Partial<
  Omit<CodingPlanSeatCreatePayload, 'kind'>
> & { expected_version?: number }

export type CodingPlanScopedUsageRow = CodingPlanUsageRecent & {
  request_id?: string
  gross_consumed?: number
  has_adjustment?: boolean
  token_id: number
  seat_id: number
  seat_name: string
}

export type CodingPlanScopedUsageLogsPayload = {
  rows: CodingPlanScopedUsageRow[]
  next_cursor: string
}

export type CodingPlanScopedUsagePayload = Omit<
  CodingPlanUsagePayload,
  'recent'
> & {
  subscription_id: number
  plan_title: string
  is_team: boolean
  series_baseline_consumed: number
  options?: {
    models: string[]
    seats: {
      seat_id: number
      seat_name: string
      status: CodingPlanSeat['status']
      kind: CodingPlanSeat['kind']
    }[]
    tokens: {
      token_id: number
      token_name: string
      seat_id: number
      seat_name: string
      status: string
    }[]
  }
  range: 'cycle' | '7d' | '14d' | '30d'
  cycle: { start_time: number; end_time: number }
  filters: { seat_id: number; token_id: number; model: string }
  budget: {
    gate_available: boolean
    amount_total: number
    amount_used: number
    remaining: number
    percent_used: number
    window_5h_used: number
    window_week_used: number
    coding_window_5h_quota: number
    coding_window_week_quota: number
    coding_window_short_seconds: number
    coding_window_long_seconds: number
    concurrency_active: number
    coding_concurrency_limit: number
    days_total: number
    days_elapsed: number
    days_remaining: number
    period_elapsed_percent: number
    cycle_consumed: number
    daily_avg: number
    estimated_days_left: number
    pace_diff: number
    pool_kind?: string
    recent_window_days?: number
  }
  seats: (CodingPlanUsageSummary & {
    occupied_quota: number
    seat_id: number
    seat_name: string
    seat_kind: CodingPlanSeat['kind']
    budget_mode: CodingPlanSeat['budget_mode']
    budget_quota: number
  })[]
  tokens: (CodingPlanUsageSummary & {
    token_id: number
    token_name: string
    token_prefix: string
    seat_id: number
    seat_name: string
    status: string
    last_used_at: number
  })[]
}

export type CodingPlanScopedUsageQuery = Partial<
  CodingPlanScopedUsagePayload['filters'] &
    Pick<CodingPlanScopedUsagePayload, 'range' | 'tz_offset_minutes'>
>

export type CodingPlanUncertainReservation = {
  id: number
  request_id: string
  user_id: number
  token_id: number
  seat_id: number
  model_name: string
  reserved_quota: number
  execution_state: string
  settlement_pending: boolean
  reserved_at: number
  updated_at: number
  revision: number
}

export type CodingPlanUncertainPage = {
  items: CodingPlanUncertainReservation[]
  next_cursor: number
}

export type CodingPlanResolution = {
  actual_quota: number
  expected_revision: number
  reason: string
  evidence: string
}

export type CodingPlanSettlement = {
  subscription_id: number
  request_id: string
  reserved_quota: number
  settled_quota: number
  delta: number
  revision: number
}

export type CodingPlanGateRebuild = {
  operation_id?: string
  reason?: string
}

export type CodingPlanGateRebuildResult = {
  subscription_id: number
  rebuilt: boolean
  operation_id: string
}
