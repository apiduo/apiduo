import type { QueryClient } from '@tanstack/react-query'

import { STATUS_QUERY_KEY } from '@/lib/status-query'

import {
  CODING_PLAN_SEATS_QUERY_KEY,
  CODING_PLAN_SCOPED_USAGE_QUERY_KEY,
  CODING_PLAN_SCOPED_LOGS_QUERY_KEY,
  CODING_PLAN_CATALOG_QUERY_KEY,
  CODING_PLAN_LANDING_QUERY_KEY,
  CODING_PLAN_STATUS_QUERY_KEY,
  CODING_PLAN_TOKENS_QUERY_KEY,
  CODING_PLAN_USAGE_QUERY_KEY,
} from '../api'

export const CODING_PLAN_INVITE_QUERY_KEY = ['coding-plan-invite-self']
export const CODING_PLAN_INVITE_COUPONS_QUERY_KEY = [
  'coding-plan-invite-coupons',
]
export const CODING_PLAN_INVITE_QUOTE_QUERY_KEY = ['coding-plan-invite-quote']

export const CODING_PLAN_PURCHASE_SELF_QUERY_KEY = ['coding-plan-purchase-self']

export function invalidateCodingPlanGroupQueries(queryClient: QueryClient) {
  for (const queryKey of [
    CODING_PLAN_SEATS_QUERY_KEY,
    CODING_PLAN_SCOPED_USAGE_QUERY_KEY,
    CODING_PLAN_SCOPED_LOGS_QUERY_KEY,
    CODING_PLAN_STATUS_QUERY_KEY,
    CODING_PLAN_TOKENS_QUERY_KEY,
  ]) {
    void queryClient.invalidateQueries({ queryKey })
  }
}

/**
 * 管理端保存配置/套餐后需要一起失效的读者查询。
 *
 * 这些页面可能已在后台缓存（站点状态里的展示币种/开关、落地页目录、控制台目录与
 * 订阅快照、概览用量与令牌列表、购买弹窗里读取的余额），只刷新管理页会让它们继续
 * 使用旧值直到 staleTime 过期（或下次手动刷新）。
 */
export function invalidateCodingPlanReaderQueries(
  queryClient: QueryClient,
  options?: { includeStatus?: boolean }
) {
  invalidateCodingPlanGroupQueries(queryClient)
  const keys = [
    CODING_PLAN_CATALOG_QUERY_KEY,
    CODING_PLAN_LANDING_QUERY_KEY,
    CODING_PLAN_USAGE_QUERY_KEY,
    CODING_PLAN_PURCHASE_SELF_QUERY_KEY,
    CODING_PLAN_INVITE_QUERY_KEY,
    CODING_PLAN_INVITE_COUPONS_QUERY_KEY,
    CODING_PLAN_INVITE_QUOTE_QUERY_KEY,
  ]
  for (const queryKey of keys) {
    void queryClient.invalidateQueries({ queryKey })
  }
  if (options?.includeStatus !== false) {
    void queryClient.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
  }
}
