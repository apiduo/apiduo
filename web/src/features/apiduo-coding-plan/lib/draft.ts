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
import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import type { CodingPlanUpdatePayload, CodingPlanView } from '../types'

/** 后端未返回 protocol_options 时的兜底协议列表（与 pkg/apiduo/codingplan 一致）。 */
export const FALLBACK_PROTOCOL_OPTIONS = [
  '/v1/messages',
  '/v1/responses',
  '/v1/chat/completions',
]

/** 订阅时长单位，与后端 model.SubscriptionDuration* 常量一致。 */
export const DURATION_UNITS = ['month', 'day', 'year', 'hour', 'custom']

/** 滚动窗口时长单位与秒数换算；秒数输入支持自定义窗口长度的精确回显。 */
export const WINDOW_UNITS = ['second', 'minute', 'hour', 'day', 'week']
export const WINDOW_UNIT_SECONDS: Record<string, number> = {
  second: 1,
  minute: 60,
  hour: 3600,
  day: 86400,
  week: 604800,
}
export const DEFAULT_SHORT_WINDOW_SECONDS = 5 * 60 * 60
export const DEFAULT_LONG_WINDOW_SECONDS = 7 * 24 * 60 * 60
export const MIN_WINDOW_SECONDS = 60
export const MAX_WINDOW_SECONDS = 366 * 24 * 60 * 60
export const MAX_RESET_LIMIT = 100
export const MAX_RPM_LIMIT = 100000
export const MAX_MODEL_PREFIXES = 200
export const MAX_MODEL_PREFIX_LENGTH = 128

/** 把秒数拆成最大的整除单位，保证「读入 → 保存」往返后秒数不变。 */
export function splitWindowSeconds(seconds: number): {
  value: number
  unit: string
} {
  const total = Math.floor(seconds > 0 ? seconds : 0)
  if (total === seconds) {
    for (const unit of ['week', 'day', 'hour', 'minute']) {
      const size = WINDOW_UNIT_SECONDS[unit]
      if (total >= size && total % size === 0) {
        return { value: total / size, unit }
      }
    }
  }
  return { value: seconds, unit: 'second' }
}

export function windowPartsToSeconds(value: number, unit: string): number {
  const size = WINDOW_UNIT_SECONDS[unit]
  if (!size) return 0
  return value * size
}

/** 配置页表单的编辑态。数值字段保持 number，允许在编辑中临时为 0 由校验拦截。 */
export type CodingPlanDraft = {
  title: string
  subtitle: string
  priceAmount: number
  totalAmount: number
  enabled: boolean
  sortOrder: number
  codingEnabled: boolean
  protocols: string[]
  prefixesText: string
  window5hQuota: number
  windowWeekQuota: number
  shortWindowValue: number
  shortWindowUnit: string
  longWindowValue: number
  longWindowUnit: string
  resetLimit: number
  concurrencyLimit: number
  tokenLimit: number
  rpmLimit: number
  allowBalancePay: boolean
  stripePriceId: string
  creemProductId: string
  waffoPancakeProductId: string
  maxPurchasePerUser: number
  durationUnit: string
  durationValue: number
  customSeconds: number
}

export function draftFromPlan(plan: CodingPlanView): CodingPlanDraft {
  const shortWindow = splitWindowSeconds(
    plan.coding_window_short_seconds || DEFAULT_SHORT_WINDOW_SECONDS
  )
  const longWindow = splitWindowSeconds(
    plan.coding_window_long_seconds || DEFAULT_LONG_WINDOW_SECONDS
  )
  return {
    title: plan.title,
    subtitle: plan.subtitle ?? '',
    priceAmount: plan.price_amount,
    // 额度字段按展示货币编辑（与上游订阅抽屉一致），存库前换算回 quota。
    totalAmount: quotaUnitsToDollars(plan.total_amount),
    enabled: plan.enabled,
    sortOrder: plan.sort_order ?? 0,
    codingEnabled: plan.coding_enabled,
    protocols: plan.coding_protocols,
    prefixesText: plan.coding_model_prefixes.join('\n'),
    window5hQuota: quotaUnitsToDollars(plan.coding_window_5h_quota),
    windowWeekQuota: quotaUnitsToDollars(plan.coding_window_week_quota),
    shortWindowValue: shortWindow.value,
    shortWindowUnit: shortWindow.unit,
    longWindowValue: longWindow.value,
    longWindowUnit: longWindow.unit,
    resetLimit: plan.coding_reset_limit ?? 0,
    concurrencyLimit: plan.coding_concurrency_limit,
    tokenLimit: plan.coding_token_limit,
    rpmLimit: plan.coding_rpm_limit ?? 0,
    allowBalancePay: plan.allow_balance_pay ?? true,
    stripePriceId: plan.stripe_price_id ?? '',
    creemProductId: plan.creem_product_id ?? '',
    waffoPancakeProductId: plan.waffo_pancake_product_id ?? '',
    maxPurchasePerUser: plan.max_purchase_per_user ?? 0,
    durationUnit: plan.duration_unit || 'month',
    durationValue: plan.duration_value || 1,
    customSeconds: plan.custom_seconds ?? 0,
  }
}

/** 解析模型白名单文本：一行一个前缀，去空白、转小写、去重、保序。 */
export function parseModelPrefixes(text: string): string[] {
  const seen = new Set<string>()
  const prefixes: string[] = []
  for (const line of text.split(/[\s,\uFF0C;\uFF1B]+/)) {
    const normalized = line.trim().toLowerCase()
    if (!normalized || seen.has(normalized)) continue
    seen.add(normalized)
    prefixes.push(normalized)
  }
  return prefixes
}

/**
 * 判断模型名是否已被白名单覆盖（精确名或 `prefix*` 通配）。
 * 与后端 codingplan.MatchModel 同口径：去空白、转小写、通配必须带非空前缀。
 */
export function modelCoveredByPrefixes(
  prefixes: string[],
  modelName: string
): boolean {
  const model = modelName.trim().toLowerCase()
  if (!model) return false
  return prefixes.some((prefix) => {
    const normalized = prefix.trim().toLowerCase()
    if (!normalized || normalized === '*') return false
    if (normalized.endsWith('*')) {
      return model.startsWith(normalized.slice(0, -1))
    }
    return model === normalized
  })
}

/** 从草稿换算短窗/长窗秒数（与后端 /api/apiduo/codingplan 的取值域一致）。 */
export function draftShortWindowSeconds(draft: CodingPlanDraft): number {
  return windowPartsToSeconds(draft.shortWindowValue, draft.shortWindowUnit)
}

export function draftLongWindowSeconds(draft: CodingPlanDraft): number {
  return windowPartsToSeconds(draft.longWindowValue, draft.longWindowUnit)
}

/** 脏检查的归一化序列：空白、重复前缀与等价的窗口单位写法都不算改动。 */
export function serializeDraft(draft: CodingPlanDraft): string {
  const {
    shortWindowValue: _shortValue,
    shortWindowUnit: _shortUnit,
    longWindowValue: _longValue,
    longWindowUnit: _longUnit,
    ...rest
  } = draft
  return JSON.stringify({
    ...rest,
    title: draft.title.trim(),
    subtitle: draft.subtitle.trim(),
    stripePriceId: draft.stripePriceId.trim(),
    creemProductId: draft.creemProductId.trim(),
    waffoPancakeProductId: draft.waffoPancakeProductId.trim(),
    prefixesText: parseModelPrefixes(draft.prefixesText),
    shortWindowSeconds: draftShortWindowSeconds(draft),
    longWindowSeconds: draftLongWindowSeconds(draft),
  })
}

export function buildUpdatePayload(
  draft: CodingPlanDraft
): CodingPlanUpdatePayload {
  return {
    title: draft.title.trim(),
    subtitle: draft.subtitle.trim(),
    price_amount: draft.priceAmount,
    total_amount: parseQuotaFromDollars(draft.totalAmount),
    enabled: draft.enabled,
    sort_order: draft.sortOrder,
    coding_enabled: draft.codingEnabled,
    coding_protocols: draft.protocols,
    coding_model_prefixes: parseModelPrefixes(draft.prefixesText),
    coding_window_5h_quota: parseQuotaFromDollars(draft.window5hQuota),
    coding_window_week_quota: parseQuotaFromDollars(draft.windowWeekQuota),
    coding_window_short_seconds: draftShortWindowSeconds(draft),
    coding_window_long_seconds: draftLongWindowSeconds(draft),
    coding_reset_limit: draft.resetLimit,
    coding_concurrency_limit: draft.concurrencyLimit,
    coding_token_limit: draft.tokenLimit,
    coding_rpm_limit: draft.rpmLimit,
    allow_balance_pay: draft.allowBalancePay,
    stripe_price_id: draft.stripePriceId.trim(),
    creem_product_id: draft.creemProductId.trim(),
    waffo_pancake_product_id: draft.waffoPancakeProductId.trim(),
    max_purchase_per_user: draft.maxPurchasePerUser,
    duration_unit: draft.durationUnit,
    duration_value: draft.durationValue,
    custom_seconds: draft.customSeconds,
  }
}

/**
 * 返回错误文案 key 列表（英文源串）。
 *
 * 与后端 pkg/apiduo/codingplan.Validate 与 controller 的校验口径一致：
 * 前端先拦截给出行内提示，服务端仍是最终边界。关闭 Coding Plan 时只校验
 * 标题/价格/额度这些基础字段，Coding 字段允许为空。
 */
export function validateCodingPlanDraft(
  draft: CodingPlanDraft,
  options?: { hasCommonModels?: boolean; commonPrefixes?: string[] }
): string[] {
  const errors: string[] = []
  if (!draft.title.trim()) {
    errors.push('Subscription plan title cannot be empty')
  }
  if ([...draft.title.trim()].length > 128) {
    errors.push('Subscription plan title must be 128 characters or fewer')
  }
  if (draft.priceAmount < 0) {
    errors.push('Price cannot be negative')
  }
  if (draft.priceAmount > 9999) {
    errors.push('Price cannot exceed 9999')
  }
  if (draft.totalAmount < 0) {
    errors.push('Total quota cannot be negative')
  }
  if (draft.maxPurchasePerUser < 0) {
    errors.push('Purchase limit cannot be negative')
  } else if (!Number.isInteger(draft.maxPurchasePerUser)) {
    errors.push('Purchase limit must be a whole number')
  }
  if ([...draft.subtitle.trim()].length > 256) {
    errors.push('Subscription plan subtitle must be 256 characters or fewer')
  }
  if (draft.enabled && !draft.codingEnabled) {
    errors.push('Only Coding Plan plans can be enabled')
  }
  if (!Number.isInteger(draft.resetLimit) || draft.resetLimit < 0) {
    errors.push('reset limit cannot be negative')
  } else if (draft.resetLimit > MAX_RESET_LIMIT) {
    errors.push('reset limit cannot exceed 100')
  }
  if (!DURATION_UNITS.includes(draft.durationUnit)) {
    errors.push('Invalid subscription duration unit')
  } else if (draft.durationUnit === 'custom') {
    if (!Number.isInteger(draft.customSeconds) || draft.customSeconds <= 0) {
      errors.push('Custom subscription duration must be greater than 0 seconds')
    }
  } else if (
    !Number.isInteger(draft.durationValue) ||
    draft.durationValue <= 0
  ) {
    errors.push('Subscription duration must be greater than 0')
  }
  if (!draft.codingEnabled) {
    return errors
  }

  if (draft.priceAmount <= 0) {
    errors.push('Coding Plan price must be greater than 0')
  }
  if (!WINDOW_UNITS.includes(draft.shortWindowUnit)) {
    errors.push('Invalid window duration unit')
  }
  if (!WINDOW_UNITS.includes(draft.longWindowUnit)) {
    errors.push('Invalid window duration unit')
  }
  if (
    !Number.isInteger(draft.shortWindowValue) ||
    draft.shortWindowValue <= 0 ||
    !Number.isInteger(draft.longWindowValue) ||
    draft.longWindowValue <= 0
  ) {
    errors.push('Window duration must be greater than 0')
  } else {
    const shortSeconds = draftShortWindowSeconds(draft)
    const longSeconds = draftLongWindowSeconds(draft)
    if (!Number.isInteger(shortSeconds) || shortSeconds < MIN_WINDOW_SECONDS) {
      errors.push('short window duration must be at least 60 seconds')
    }
    if (!Number.isInteger(longSeconds) || longSeconds > MAX_WINDOW_SECONDS) {
      errors.push('long window duration cannot exceed 366 days')
    }
    if (
      shortSeconds >= MIN_WINDOW_SECONDS &&
      longSeconds <= MAX_WINDOW_SECONDS &&
      shortSeconds >= longSeconds
    ) {
      errors.push(
        'short window duration must be shorter than long window duration'
      )
    }
  }
  if (draft.protocols.length === 0) {
    errors.push('At least one coding protocol is required')
  }
  const prefixes = parseModelPrefixes(draft.prefixesText)
  if (prefixes.length === 0 && !options?.hasCommonModels) {
    errors.push('At least one model prefix is required')
  }
  if (prefixes.length > MAX_MODEL_PREFIXES) {
    errors.push('At most 200 model prefixes are allowed')
  }
  const mergedPrefixes = parseModelPrefixes(
    [...(options?.commonPrefixes ?? []), ...prefixes].join('\n')
  )
  if (mergedPrefixes.length > MAX_MODEL_PREFIXES) {
    errors.push('Common and extra model prefixes cannot exceed 200 in total')
  }
  if (prefixes.includes('*')) {
    errors.push('Model prefix "*" would allow every model')
  }
  if (prefixes.some((prefix) => [...prefix].length > MAX_MODEL_PREFIX_LENGTH)) {
    errors.push('Model prefix must be 128 characters or fewer')
  }
  // 校验换算后的内部 quota：展示值再小，四舍五入为 0 也不能保存。
  const totalQuota = parseQuotaFromDollars(draft.totalAmount)
  const window5hQuota = parseQuotaFromDollars(draft.window5hQuota)
  const windowWeekQuota = parseQuotaFromDollars(draft.windowWeekQuota)
  if (totalQuota <= 0) {
    errors.push('Coding Plan requires a monthly quota greater than 0')
  }
  if (window5hQuota <= 0) {
    errors.push('short window quota must be greater than 0')
  }
  if (windowWeekQuota <= 0) {
    errors.push('Weekly window quota must be greater than 0')
  }
  if (
    window5hQuota > 0 &&
    windowWeekQuota > 0 &&
    window5hQuota > windowWeekQuota
  ) {
    errors.push('short window quota cannot exceed long window quota')
  }
  if (draft.concurrencyLimit <= 0) {
    errors.push('Concurrency limit must be at least 1')
  }
  if (draft.tokenLimit <= 0) {
    errors.push('Token limit must be at least 1')
  }
  if (
    !Number.isInteger(draft.rpmLimit) ||
    draft.rpmLimit < 0 ||
    draft.rpmLimit > MAX_RPM_LIMIT
  ) {
    errors.push('Requests per minute limit must be between 0 and 100000')
  }
  return errors
}
