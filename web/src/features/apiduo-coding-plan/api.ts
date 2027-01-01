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

import { normalizeCodingPlanCurrencySetting } from './lib/currency'
import { normalizeWorkBuddyLinkTemplate } from './lib/workbuddy-deeplink'
import type {
  CodingPlanSeat,
  CodingPlanSeatListPayload,
  CodingPlanSeatCreatePayload,
  CodingPlanSeatUpdatePayload,
  CodingPlanScopedUsageQuery,
  CodingPlanScopedUsagePayload,
  CodingPlanScopedUsageLogsPayload,
  CodingPlanAdminPayload,
  CodingPlanInviteSelf,
  CodingPlanInviteTouch,
  CodingPlanInviteBinding,
  CodingPlanInviteClaim,
  CodingPlanInviteCoupons,
  CodingPlanInviteQuoteRequest,
  CodingPlanInviteQuote,
  CodingPlanCouponPaymentRequest,
  CodingPlanCouponPaymentResponse,
  CodingPlanInviteAdminSettings,
  CodingPlanInviteAdminRewards,
  CodingPlanInviteRewardFilters,
  CodingPlanReadiness,
  CodingPlanCatalogPayload,
  CodingPlanCreatePayload,
  CodingPlanLandingPayload,
  CodingPlanCurrentSubscription,
  CodingPlanUncertainPage,
  CodingPlanResolution,
  CodingPlanSettlement,
  CodingPlanGateRebuild,
  CodingPlanGateRebuildResult,
  CodingPlanConcurrencyResult,
  CodingPlanConcurrencyUpdate,
  CodingPlanGrantResetResult,
  CodingPlanSettingsPayload,
  CodingPlanSettingsUpdatePayload,
  CodingPlanStatusPayload,
  SitePoolBalanceReport,
  CodingPlanToken,
  CodingPlanTokenCreatePayload,
  CodingPlanTokenListPayload,
  CodingPlanTokenUpdatePayload,
  CodingPlanUsagePayload,
  CodingPlanSiteBranding,
  CodingPlanUpdatePayload,
  CodingPlanView,
} from './types'

function normalizeBranding(value: unknown): CodingPlanSiteBranding {
  const raw =
    value && typeof value === 'object'
      ? (value as Partial<CodingPlanSiteBranding>)
      : {}
  return {
    site_name: typeof raw.site_name === 'string' ? raw.site_name.trim() : '',
    logo: typeof raw.logo === 'string' ? raw.logo.trim() : '',
  }
}

type ApiResponse<T> = {
  success: boolean
  message?: string
  data?: T
}

export const CODING_PLAN_ADMIN_QUERY_KEY = ['coding-plan-admin-config']
export const CODING_PLAN_CATALOG_QUERY_KEY = ['coding-plan-catalog']
export const CODING_PLAN_STATUS_QUERY_KEY = ['coding-plan-status']
export const CODING_PLAN_SEATS_QUERY_KEY = ['coding-plan-seats']
export const CODING_PLAN_SCOPED_USAGE_QUERY_KEY = ['coding-plan-scoped-usage']
export const CODING_PLAN_SCOPED_LOGS_QUERY_KEY = [
  'coding-plan-scoped-usage-logs',
]
export const CODING_PLAN_USAGE_QUERY_KEY = ['coding-plan-usage']
export const CODING_PLAN_TOKENS_QUERY_KEY = ['coding-plan-tokens']
export const CODING_PLAN_LANDING_QUERY_KEY = ['coding-plan-landing-catalog']

/** 读取全部订阅计划的 Coding Plan 配置与全局开关。 */
export async function getCodingPlanAdminConfig(): Promise<CodingPlanAdminPayload> {
  const res = await api.get<ApiResponse<CodingPlanAdminPayload>>(
    '/api/apiduo/admin/coding/plans'
  )
  const data = requireServerSuccess(res.data).data
  return {
    enabled: data?.enabled ?? false,
    ledger_audit_enabled: data?.ledger_audit_enabled ?? false,
    display_name: data?.display_name ?? 'Token Plan',
    display_currency: normalizeCodingPlanCurrencySetting(
      data?.display_currency
    ),
    model_options: data?.model_options ?? [],
    common_model_prefixes: data?.common_model_prefixes ?? [],
    common_models: data?.common_models ?? [],
    model_order: data?.model_order ?? [],
    site_branding: normalizeBranding(data?.site_branding),
    workbuddy_link: normalizeWorkBuddyLinkTemplate(data?.workbuddy_link),
    plans: data?.plans ?? [],
  }
}

/** 仅提交本次变更的设置。 */
export async function updateCodingPlanSettings(
  payload: CodingPlanSettingsUpdatePayload
): Promise<CodingPlanSettingsPayload> {
  const res = await api.put<ApiResponse<CodingPlanSettingsPayload>>(
    '/api/apiduo/admin/coding/settings',
    payload
  )
  const data = requireServerSuccess(res.data).data
  return {
    enabled: data?.enabled ?? false,
    ledger_audit_enabled: data?.ledger_audit_enabled,
    display_name: data?.display_name ?? 'Token Plan',
    ...(data?.site_branding !== undefined
      ? { site_branding: normalizeBranding(data.site_branding) }
      : {}),
    ...(data?.workbuddy_link !== undefined
      ? { workbuddy_link: normalizeWorkBuddyLinkTemplate(data.workbuddy_link) }
      : {}),
    ...(data?.display_currency !== undefined
      ? {
          display_currency: normalizeCodingPlanCurrencySetting(
            data.display_currency
          ),
        }
      : {}),
    ...(data?.common_model_prefixes !== undefined
      ? { common_model_prefixes: data.common_model_prefixes }
      : {}),
    ...(data?.model_order !== undefined
      ? { model_order: data.model_order }
      : {}),
  }
}

/** 新建一个未上架的 Coding Plan 草稿，返回计划视图。 */
export async function createCodingPlanDraft(
  payload: CodingPlanCreatePayload
): Promise<CodingPlanView> {
  const res = await api.post<ApiResponse<CodingPlanView>>(
    '/api/apiduo/admin/coding/plans',
    payload
  )
  return requireServerSuccess(res.data).data as CodingPlanView
}

/** 保存单个订阅计划的 Coding Plan 配置，返回保存后的计划视图。 */
export async function updateCodingPlanAdmin(
  id: number,
  payload: CodingPlanUpdatePayload
): Promise<CodingPlanView> {
  const res = await api.put<ApiResponse<CodingPlanView>>(
    `/api/apiduo/admin/coding/plans/${id}`,
    payload
  )
  return requireServerSuccess(res.data).data as CodingPlanView
}

/** 删除从未被订阅或订单引用的计划（服务端最终裁定）。 */
export async function deleteCodingPlan(id: number): Promise<{ id: number }> {
  const res = await api.delete<ApiResponse<{ id: number }>>(
    `/api/apiduo/admin/coding/plans/${id}`
  )
  return requireServerSuccess(res.data).data as { id: number }
}

/** 读取用户侧在售的 Coding Plan 档位（全局开关关闭或未确认支付合规时为空）。 */
export async function getCodingPlanCatalog(): Promise<CodingPlanCatalogPayload> {
  const res = await api.get<ApiResponse<CodingPlanCatalogPayload>>(
    '/api/apiduo/coding-plans'
  )
  const data = requireServerSuccess(res.data).data
  return {
    enabled: data?.enabled ?? false,
    display_name: data?.display_name ?? 'Token Plan',
    plans: data?.plans ?? [],
  }
}

/** 匿名落地页公开计划列表：不登录即可看价；开关关闭或未确认合规时 plans 为空。 */
export async function getCodingPlanLandingCatalog(): Promise<CodingPlanLandingPayload> {
  const res = await api.get<ApiResponse<CodingPlanLandingPayload>>(
    '/api/apiduo/coding-plans/public'
  )
  const data = requireServerSuccess(res.data).data
  return {
    enabled: data?.enabled ?? false,
    display_name: data?.display_name ?? 'Token Plan',
    common_model_prefixes: data?.common_model_prefixes ?? [],
    common_models: data?.common_models ?? [],
    model_details: data?.model_details ?? {},
    plans: data?.plans ?? [],
  }
}

/** 读取全局开关与当前用户生效中的 Coding Plan 订阅快照。 */
export async function getCodingPlanStatus(): Promise<CodingPlanStatusPayload> {
  const res = await api.get<ApiResponse<CodingPlanStatusPayload>>(
    '/api/apiduo/coding-plan'
  )
  const data = requireServerSuccess(res.data).data
  const current = data?.current ?? null
  return {
    enabled: data?.enabled ?? false,
    display_name: data?.display_name ?? 'Token Plan',
    current,
    subscriptions: data?.subscriptions ?? (current ? [current] : []),
    pool_balances: data?.pool_balances,
  }
}

/** 分池余额、到期与近期消耗统计（订阅池/年付池/加量包池）。 */
export async function getSitePoolBalances(
  siteKey?: string
): Promise<SitePoolBalanceReport> {
  const suffix = siteKey
    ? `?site_key=${encodeURIComponent(siteKey)}`
    : ''
  const res = await api.get<ApiResponse<SitePoolBalanceReport>>(
    `/api/apiduo/coding-plan/pool-balances${suffix}`
  )
  const data = requireServerSuccess(res.data).data
  return {
    site_key: data?.site_key ?? siteKey ?? '',
    quota_per_credit: data?.quota_per_credit ?? 50000,
    total_amount: data?.total_amount ?? 0,
    total_used: data?.total_used ?? 0,
    total_remaining: data?.total_remaining ?? 0,
    subscription_remaining: data?.subscription_remaining ?? 0,
    yearly_remaining: data?.yearly_remaining ?? 0,
    topup_remaining: data?.topup_remaining ?? 0,
    expiring_soon_quota: data?.expiring_soon_quota ?? 0,
    expiring_soon_days: data?.expiring_soon_days ?? 0,
    next_expiry_at: data?.next_expiry_at ?? 0,
    recent_daily_avg: data?.recent_daily_avg ?? 0,
    pools: data?.pools ?? [],
  }
}

/**
 * 读取当前用户最近 days 天的 Token Plan 用量统计（每日趋势 / 模型分布 / 最近调用）。
 * tzOffsetMinutes 为调用方时区偏移（东为正，北京 480），让后端按用户本地日期切日。
 */
export async function getCodingPlanUsage(
  days: number,
  tzOffsetMinutes: number
): Promise<CodingPlanUsagePayload> {
  const query = new URLSearchParams({
    days: String(days),
    tz_offset_minutes: String(tzOffsetMinutes),
  })
  const res = await api.get<ApiResponse<CodingPlanUsagePayload>>(
    `/api/apiduo/coding-plan/usage?${query.toString()}`
  )
  const data = requireServerSuccess(res.data).data
  const summary = data?.summary
  return {
    days: data?.days ?? days,
    tz_offset_minutes: data?.tz_offset_minutes ?? tzOffsetMinutes,
    start_time: data?.start_time ?? 0,
    end_time: data?.end_time ?? 0,
    summary: {
      requests: summary?.requests ?? 0,
      prompt_tokens: summary?.prompt_tokens ?? 0,
      completion_tokens: summary?.completion_tokens ?? 0,
      consumed: summary?.consumed ?? 0,
    },
    series: data?.series ?? [],
    models: data?.models ?? [],
    recent: data?.recent ?? [],
  }
}

/** 列出当前用户的 Coding Plan 专用令牌（只含掩码前缀）。 */
export async function getCodingPlanTokens(): Promise<CodingPlanToken[]> {
  const res = await api.get<ApiResponse<CodingPlanTokenListPayload>>(
    '/api/apiduo/coding-plan/tokens'
  )
  return requireServerSuccess(res.data).data?.tokens ?? []
}

/** 创建专用令牌；返回值的 plaintext 只在这一次响应里出现。 */
export async function createCodingPlanToken(
  payload: CodingPlanTokenCreatePayload
): Promise<CodingPlanToken> {
  const res = await api.post<ApiResponse<CodingPlanToken>>(
    '/api/apiduo/coding-plan/tokens',
    payload
  )
  return requireServerSuccess(res.data).data as CodingPlanToken
}

/** 修改令牌名称/协议范围/状态（暂停或恢复）。 */
export async function updateCodingPlanToken(
  id: number,
  payload: CodingPlanTokenUpdatePayload
): Promise<CodingPlanToken> {
  const res = await api.patch<ApiResponse<CodingPlanToken>>(
    `/api/apiduo/coding-plan/tokens/${id}`,
    payload
  )
  return requireServerSuccess(res.data).data as CodingPlanToken
}

/** 吊销令牌；重复吊销幂等。 */
export async function revokeCodingPlanToken(
  id: number
): Promise<CodingPlanToken> {
  const res = await api.post<ApiResponse<CodingPlanToken>>(
    `/api/apiduo/coding-plan/tokens/${id}/revoke`
  )
  return requireServerSuccess(res.data).data as CodingPlanToken
}

/** 消耗一次重置次数，清空指定订阅的短窗/长窗已用占用（不恢复月额度）。 */
export async function resetCodingPlanSubscription(
  subscriptionId: number
): Promise<CodingPlanCurrentSubscription> {
  const res = await api.post<ApiResponse<CodingPlanCurrentSubscription>>(
    `/api/apiduo/coding-plan/subscriptions/${subscriptionId}/reset`
  )
  return requireServerSuccess(res.data).data as CodingPlanCurrentSubscription
}

/** 管理端给指定订阅赠送窗口重置次数（活动赠送/客服补偿）。 */
export async function grantCodingPlanResets(
  subscriptionId: number,
  count: number
): Promise<CodingPlanGrantResetResult> {
  const res = await api.post<ApiResponse<CodingPlanGrantResetResult>>(
    `/api/apiduo/admin/coding/subscriptions/${subscriptionId}/resets`,
    { count }
  )
  return requireServerSuccess(res.data).data as CodingPlanGrantResetResult
}

/** POST /api/apiduo/admin/coding/subscriptions/:id/reset（代客刷一次清窗卡）的返回体。 */
export type CodingPlanAdminResetResult = {
  subscription: CodingPlanCurrentSubscription
  granted: boolean
  reset_total: number
  reset_used: number
  reset_remaining: number
  window_generation: number
}

/** 管理员代客消耗一次窗口重置次数清空短/长窗；grantIfEmpty 为 true 时无卡先自动赠送 1 次再消耗。 */
export async function adminResetCodingPlanSubscription(
  subscriptionId: number,
  payload: { grant_if_empty?: boolean; reason?: string } = {}
): Promise<CodingPlanAdminResetResult> {
  const res = await api.post<ApiResponse<CodingPlanAdminResetResult>>(
    `/api/apiduo/admin/coding/subscriptions/${subscriptionId}/reset`,
    payload
  )
  return requireServerSuccess(res.data).data as CodingPlanAdminResetResult
}

export async function updateCodingPlanConcurrency(
  subscriptionId: number,
  payload: CodingPlanConcurrencyUpdate
): Promise<CodingPlanConcurrencyResult> {
  const res = await api.patch<ApiResponse<CodingPlanConcurrencyResult>>(
    `/api/apiduo/admin/coding/subscriptions/${subscriptionId}/concurrency`,
    payload
  )
  const result = requireServerSuccess(res.data)
  if (!result.data) throw createServerError(result)
  return result.data
}

export const CODING_PLAN_READINESS_QUERY_KEY = ['coding-plan-readiness']

export async function getCodingPlanReadiness(): Promise<CodingPlanReadiness> {
  const res = await api.get<ApiResponse<CodingPlanReadiness>>(
    '/api/apiduo/admin/coding/readiness'
  )
  return requireServerSuccess(res.data).data as CodingPlanReadiness
}

const invitePath = '/api/apiduo/coding-plan/invite'
const inviteAdminPath = '/api/apiduo/admin/coding/invite'

function inviteData<T>(response: ApiResponse<T>): T {
  if (!response?.success || response.data == null) {
    throw createServerError(response)
  }
  return response.data
}

export async function touchInvite(
  code: string
): Promise<CodingPlanInviteTouch> {
  const res = await api.post<ApiResponse<CodingPlanInviteTouch>>(
    `${invitePath}/touch`,
    { code },
    { skipAuthRefresh: true, skipErrorHandler: true, timeout: 8000 }
  )
  return inviteData(res.data)
}

export async function getInviteSelf(): Promise<CodingPlanInviteSelf> {
  const res = await api.get<ApiResponse<CodingPlanInviteSelf>>(
    `${invitePath}/self`,
    { disableDuplicate: true }
  )
  const data = inviteData(res.data)
  return { ...data, rewards: data.rewards ?? [] }
}

export async function bindInvite(
  code: string
): Promise<CodingPlanInviteBinding> {
  const res = await api.post<ApiResponse<CodingPlanInviteBinding>>(
    `${invitePath}/bind`,
    { code }
  )
  return inviteData(res.data)
}

export async function claimInviteQuota(): Promise<CodingPlanInviteClaim> {
  const res = await api.post<ApiResponse<CodingPlanInviteClaim>>(
    `${invitePath}/claim`,
    {}
  )
  return inviteData(res.data)
}

export async function getInviteCoupons(
  planId?: number
): Promise<CodingPlanInviteCoupons> {
  const res = await api.get<ApiResponse<CodingPlanInviteCoupons>>(
    `${invitePath}/coupons`,
    {
      params: { plan_id: planId },
      disableDuplicate: true,
    }
  )
  return inviteData(res.data)
}

export async function quoteInviteCoupon(
  data: CodingPlanInviteQuoteRequest
): Promise<CodingPlanInviteQuote> {
  const res = await api.post<ApiResponse<CodingPlanInviteQuote>>(
    `${invitePath}/quote`,
    data,
    { timeout: 8000 }
  )
  return inviteData(res.data)
}

export async function paySubscriptionEpayWithCoupon(
  data: CodingPlanCouponPaymentRequest
): Promise<CodingPlanCouponPaymentResponse> {
  const res = await api.post<CodingPlanCouponPaymentResponse>(
    '/api/subscription/epay/pay',
    data
  )
  return {
    ...res.data,
    url: res.data.url || (res as unknown as { url?: string }).url,
  }
}

export async function getInviteAdminSettings(): Promise<CodingPlanInviteAdminSettings> {
  const res = await api.get<ApiResponse<CodingPlanInviteAdminSettings>>(
    `${inviteAdminPath}/settings`,
    { disableDuplicate: true }
  )
  return inviteData(res.data)
}

export async function updateInviteAdminSettings(
  data: CodingPlanInviteAdminSettings
): Promise<CodingPlanInviteAdminSettings> {
  const res = await api.put<ApiResponse<CodingPlanInviteAdminSettings>>(
    `${inviteAdminPath}/settings`,
    data
  )
  return inviteData(res.data)
}

export async function getInviteAdminRewards(
  params: CodingPlanInviteRewardFilters
): Promise<CodingPlanInviteAdminRewards> {
  const res = await api.get<ApiResponse<CodingPlanInviteAdminRewards>>(
    `${inviteAdminPath}/rewards`,
    { params, disableDuplicate: true }
  )
  return inviteData(res.data)
}

export async function voidInviteReward(id: number): Promise<{ id: number }> {
  const res = await api.post<ApiResponse<{ id: number }>>(
    `${inviteAdminPath}/rewards/${id}/void`
  )
  return inviteData(res.data)
}

const subscriptionsPath = '/api/apiduo/coding-plan/subscriptions'

function subscriptionData<T>(response: ApiResponse<T>): T {
  const { data } = requireServerSuccess(response)
  if (data == null) throw createServerError(response)
  return data
}

const adminSubscriptionsPath = '/api/apiduo/admin/coding/subscriptions'

export async function listCodingPlanUncertainReservations(
  subscriptionId: number,
  cursor = 0
): Promise<CodingPlanUncertainPage> {
  const res = await api.get<ApiResponse<CodingPlanUncertainPage>>(
    `${adminSubscriptionsPath}/${subscriptionId}/uncertain-reservations`,
    { params: { cursor, limit: 50 } }
  )
  return subscriptionData(res.data)
}

export async function resolveCodingPlanUncertainReservation(
  subscriptionId: number,
  requestId: string,
  payload: CodingPlanResolution
): Promise<CodingPlanSettlement> {
  const res = await api.post<ApiResponse<CodingPlanSettlement>>(
    `${adminSubscriptionsPath}/${subscriptionId}/uncertain-reservations/${encodeURIComponent(requestId)}/resolve`,
    payload
  )
  return subscriptionData(res.data)
}

export async function rebuildCodingPlanGate(
  subscriptionId: number,
  payload: CodingPlanGateRebuild
): Promise<CodingPlanGateRebuildResult> {
  const res = await api.post<ApiResponse<CodingPlanGateRebuildResult>>(
    `${adminSubscriptionsPath}/${subscriptionId}/gate/rebuild`,
    payload
  )
  const result = subscriptionData(res.data)
  if (
    !result.rebuilt ||
    !result.operation_id ||
    result.subscription_id !== subscriptionId
  ) {
    throw createServerError(res.data)
  }
  return result
}

export async function getCodingPlanSeats(subscriptionId: number) {
  const res = await api.get<ApiResponse<CodingPlanSeatListPayload>>(
    `${subscriptionsPath}/${subscriptionId}/seats`
  )
  return subscriptionData(res.data)
}

export async function createCodingPlanSeat(
  subscriptionId: number,
  payload: CodingPlanSeatCreatePayload
) {
  const res = await api.post<ApiResponse<CodingPlanSeat>>(
    `${subscriptionsPath}/${subscriptionId}/seats`,
    payload
  )
  return subscriptionData(res.data)
}

export async function updateCodingPlanSeat(
  subscriptionId: number,
  seatId: number,
  payload: CodingPlanSeatUpdatePayload
) {
  const res = await api.patch<ApiResponse<CodingPlanSeat>>(
    `${subscriptionsPath}/${subscriptionId}/seats/${seatId}`,
    payload
  )
  return subscriptionData(res.data)
}

async function changeSeatStatus(
  subscriptionId: number,
  seatId: number,
  action: 'suspend' | 'resume' | 'archive'
) {
  const res = await api.post<ApiResponse<CodingPlanSeat>>(
    `${subscriptionsPath}/${subscriptionId}/seats/${seatId}/${action}`
  )
  return subscriptionData(res.data)
}

export function suspendCodingPlanSeat(subscriptionId: number, seatId: number) {
  return changeSeatStatus(subscriptionId, seatId, 'suspend')
}

export function resumeCodingPlanSeat(subscriptionId: number, seatId: number) {
  return changeSeatStatus(subscriptionId, seatId, 'resume')
}

export function archiveCodingPlanSeat(subscriptionId: number, seatId: number) {
  return changeSeatStatus(subscriptionId, seatId, 'archive')
}

function usageParams(
  query: CodingPlanScopedUsageQuery & {
    limit?: number
    cursor?: string
    kind?: 'details'
  }
) {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(query)) {
    if (key === 'tz_offset_minutes') {
      if (Number.isFinite(value)) params.set(key, String(value))
    } else if (key === 'seat_id' || key === 'token_id' || key === 'limit') {
      if (
        typeof value === 'number' &&
        Number.isSafeInteger(value) &&
        value > 0
      ) {
        params.set(key, String(value))
      }
    } else if (typeof value === 'string' && value !== '') {
      params.set(key, value)
    }
  }
  return params.size ? `?${params.toString()}` : ''
}

export async function getCodingPlanSubscriptionUsage(
  subscriptionId: number,
  query: CodingPlanScopedUsageQuery
) {
  const res = await api.get<ApiResponse<CodingPlanScopedUsagePayload>>(
    `${subscriptionsPath}/${subscriptionId}/usage${usageParams(query)}`
  )
  return subscriptionData(res.data)
}

export async function getCodingPlanSubscriptionUsageLogs(
  subscriptionId: number,
  query: CodingPlanScopedUsageQuery & { limit?: number; cursor?: string }
) {
  const res = await api.get<ApiResponse<CodingPlanScopedUsageLogsPayload>>(
    `${subscriptionsPath}/${subscriptionId}/usage/logs${usageParams(query)}`
  )
  return subscriptionData(res.data)
}

export async function exportCodingPlanSubscriptionUsage(
  subscriptionId: number,
  query: CodingPlanScopedUsageQuery & { kind: 'details' }
) {
  const res = await api.get<ApiResponse<{ filename: string; content: string }>>(
    `${subscriptionsPath}/${subscriptionId}/usage/export${usageParams(query)}`
  )
  return subscriptionData(res.data)
}

export async function getUserSiteRemindPref(
  siteKey?: string
): Promise<{ site_key: string; remind_enabled: boolean }> {
  const q = siteKey ? `?site_key=${encodeURIComponent(siteKey)}` : ''
  const res = await api.get<ApiResponse<{ site_key: string; remind_enabled: boolean }>>(
    `/api/apiduo/coding-plan/remind-pref${q}`
  )
  const data = requireServerSuccess(res.data).data
  return {
    site_key: data?.site_key ?? siteKey ?? '',
    remind_enabled: data?.remind_enabled !== false,
  }
}

export async function updateUserSiteRemindPref(
  siteKey: string,
  remindEnabled: boolean
): Promise<{ site_key: string; remind_enabled: boolean }> {
  const res = await api.put<ApiResponse<{ site_key: string; remind_enabled: boolean }>>(
    '/api/apiduo/coding-plan/remind-pref',
    { site_key: siteKey, remind_enabled: remindEnabled }
  )
  const data = requireServerSuccess(res.data).data
  return {
    site_key: data?.site_key ?? siteKey,
    remind_enabled: data?.remind_enabled !== false,
  }
}

export interface SitePoolAdjustSummary {
  subscription_id: number
  user_id: number
  site_key: string
  pool_kind: string
  status: string
  end_time: number
  quota_per_credit: number
  amount_total: number
  amount_used: number
  inflight_reserved: number
  min_safe_total: number
  remaining_quota: number
  max_deductible_quota: number
  cancel_protected: boolean
}

export interface SitePoolRecentOrder {
  id: number
  trade_no: string
  plan_id: number
  money: number
  complete_time: number
  pool_kind: string
  credits: number
}

export async function getAdminSitePoolSummary(subscriptionId: number): Promise<{
  summary: SitePoolAdjustSummary
  recent_orders: SitePoolRecentOrder[]
}> {
  const res = await api.get<
    ApiResponse<{
      summary: SitePoolAdjustSummary
      recent_orders: SitePoolRecentOrder[]
    }>
  >(`/api/apiduo/admin/site-pools/${subscriptionId}/summary`)
  return requireServerSuccess(res.data).data as {
    summary: SitePoolAdjustSummary
    recent_orders: SitePoolRecentOrder[]
  }
}

export async function adjustAdminSitePoolQuota(
  subscriptionId: number,
  body: {
    deduct_credits?: number
    deduct_quota?: number
    expected_total?: number
    idempotency_key: string
    order_id?: string
    reason: string
  }
): Promise<{ summary: SitePoolAdjustSummary }> {
  const res = await api.post<
    ApiResponse<{ summary: SitePoolAdjustSummary }>
  >(`/api/apiduo/admin/site-pools/${subscriptionId}/adjust`, body)
  return requireServerSuccess(res.data).data as { summary: SitePoolAdjustSummary }
}
