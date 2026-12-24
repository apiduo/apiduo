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

/** 配置页表单的编辑态。数值字段保留原始输入。 */
export type CodingPlanDraft = {
  title: string
  subtitle: string
  priceAmount: string
  totalAmount: string
  enabled: boolean
  sortOrder: string
  codingEnabled: boolean
  prefixesText: string
  window5hQuota: string
  windowWeekQuota: string
  shortWindowValue: string
  shortWindowUnit: string
  longWindowValue: string
  longWindowUnit: string
  resetLimit: string
  concurrencyLimit: string
  tokenLimit: string
  teamSeats: string
  seatTokenLimit: string
  seatConcurrencyLimit: string
  rpmLimit: string
  allowBalancePay: boolean
  stripePriceId: string
  creemProductId: string
  waffoPancakeProductId: string
  maxPurchasePerUser: string
  firstPurchaseOnly: boolean
  durationUnit: string
  durationValue: string
  customSeconds: string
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
    priceAmount: String(plan.price_amount),
    // 额度字段按展示货币编辑（与上游订阅抽屉一致），存库前换算回 quota。
    totalAmount: String(quotaUnitsToDollars(plan.total_amount)),
    enabled: plan.enabled,
    sortOrder: String(plan.sort_order ?? 0),
    codingEnabled: plan.coding_enabled,
    prefixesText: plan.coding_model_prefixes.join('\n'),
    window5hQuota: String(quotaUnitsToDollars(plan.coding_window_5h_quota)),
    windowWeekQuota: String(quotaUnitsToDollars(plan.coding_window_week_quota)),
    shortWindowValue: String(shortWindow.value),
    shortWindowUnit: shortWindow.unit,
    longWindowValue: String(longWindow.value),
    longWindowUnit: longWindow.unit,
    resetLimit: String(plan.coding_reset_limit ?? 0),
    concurrencyLimit: String(plan.coding_concurrency_limit),
    tokenLimit: String(plan.coding_token_limit),
    teamSeats: String(plan.coding_team_seats ?? 0),
    seatTokenLimit: String(plan.coding_seat_token_limit ?? 0),
    seatConcurrencyLimit: String(plan.coding_seat_concurrency_limit ?? 0),
    rpmLimit: String(plan.coding_rpm_limit ?? 0),
    allowBalancePay: plan.allow_balance_pay ?? true,
    stripePriceId: plan.stripe_price_id ?? '',
    creemProductId: plan.creem_product_id ?? '',
    waffoPancakeProductId: plan.waffo_pancake_product_id ?? '',
    maxPurchasePerUser: String(plan.max_purchase_per_user ?? 0),
    firstPurchaseOnly: Boolean(plan.first_purchase_only),
    durationUnit: plan.duration_unit || 'month',
    durationValue: String(plan.duration_value || 1),
    customSeconds: String(plan.custom_seconds ?? 0),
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

export function parseDraftNumber(value: string): number | null {
  const trimmed = value?.trim()
  if (
    !trimmed ||
    !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/.test(trimmed)
  ) {
    return null
  }
  const parsed = Number(trimmed)
  return Number.isFinite(parsed) ? parsed : null
}

export function draftNumber(value: string): number {
  return parseDraftNumber(value) ?? 0
}

function numberSignature(value: string): string {
  const parsed = parseDraftNumber(value)
  return parsed === null ? `raw:${value.trim()}` : `n:${parsed}`
}

function windowSignature(value: string, unit: string): string {
  const parsed = parseDraftNumber(value)
  if (parsed === null || !WINDOW_UNITS.includes(unit)) {
    return JSON.stringify([numberSignature(value), unit])
  }
  return `n:${windowPartsToSeconds(parsed, unit)}`
}

/** 从草稿换算短窗/长窗秒数（与后端 /api/apiduo/codingplan 的取值域一致）。 */
export function draftShortWindowSeconds(draft: CodingPlanDraft): number {
  return windowPartsToSeconds(
    draftNumber(draft.shortWindowValue),
    draft.shortWindowUnit
  )
}

export function draftLongWindowSeconds(draft: CodingPlanDraft): number {
  return windowPartsToSeconds(
    draftNumber(draft.longWindowValue),
    draft.longWindowUnit
  )
}

/** 脏检查的归一化序列：空白、重复前缀与等价的窗口单位写法都不算改动。 */
export function serializeDraft(draft: CodingPlanDraft): string {
  const {
    shortWindowValue: _shortValue,
    shortWindowUnit: _shortUnit,
    longWindowValue: _longValue,
    longWindowUnit: _longUnit,
    durationValue,
    customSeconds,
    ...rest
  } = draft
  return JSON.stringify({
    ...rest,
    priceAmount: numberSignature(draft.priceAmount),
    totalAmount: numberSignature(draft.totalAmount),
    sortOrder: numberSignature(draft.sortOrder),
    window5hQuota: numberSignature(draft.window5hQuota),
    windowWeekQuota: numberSignature(draft.windowWeekQuota),
    resetLimit: numberSignature(draft.resetLimit),
    concurrencyLimit: numberSignature(draft.concurrencyLimit),
    tokenLimit: numberSignature(draft.tokenLimit),
    teamSeats: numberSignature(draft.teamSeats),
    seatTokenLimit: numberSignature(draft.seatTokenLimit),
    seatConcurrencyLimit: numberSignature(draft.seatConcurrencyLimit),
    rpmLimit: numberSignature(draft.rpmLimit),
    maxPurchasePerUser: numberSignature(draft.maxPurchasePerUser),
    durationValue: numberSignature(
      draft.durationUnit === 'custom' ? customSeconds : durationValue
    ),
    title: draft.title.trim(),
    subtitle: draft.subtitle.trim(),
    stripePriceId: draft.stripePriceId.trim(),
    creemProductId: draft.creemProductId.trim(),
    waffoPancakeProductId: draft.waffoPancakeProductId.trim(),
    prefixesText: parseModelPrefixes(draft.prefixesText),
    shortWindowSeconds: windowSignature(
      draft.shortWindowValue,
      draft.shortWindowUnit
    ),
    longWindowSeconds: windowSignature(
      draft.longWindowValue,
      draft.longWindowUnit
    ),
  })
}

export function buildUpdatePayload(
  draft: CodingPlanDraft
): CodingPlanUpdatePayload {
  return {
    title: draft.title.trim(),
    subtitle: draft.subtitle.trim(),
    price_amount: draftNumber(draft.priceAmount),
    total_amount: parseQuotaFromDollars(draftNumber(draft.totalAmount)),
    enabled: draft.enabled,
    sort_order: draftNumber(draft.sortOrder),
    coding_enabled: draft.codingEnabled,
    ...(draft.codingEnabled === false
      ? {
          coding_team_seats: 0,
          coding_seat_token_limit: 0,
          coding_seat_concurrency_limit: 0,
        }
      : {
          coding_team_seats: draftNumber(draft.teamSeats),
          coding_seat_token_limit: draftNumber(draft.seatTokenLimit),
          coding_seat_concurrency_limit: draftNumber(
            draft.seatConcurrencyLimit
          ),
        }),
    coding_model_prefixes: parseModelPrefixes(draft.prefixesText),
    coding_window_5h_quota: parseQuotaFromDollars(
      draftNumber(draft.window5hQuota)
    ),
    coding_window_week_quota: parseQuotaFromDollars(
      draftNumber(draft.windowWeekQuota)
    ),
    coding_window_short_seconds: draftShortWindowSeconds(draft),
    coding_window_long_seconds: draftLongWindowSeconds(draft),
    coding_reset_limit: draftNumber(draft.resetLimit),
    coding_concurrency_limit: draftNumber(draft.concurrencyLimit),
    coding_token_limit: draftNumber(draft.tokenLimit),
    coding_rpm_limit: draftNumber(draft.rpmLimit),
    allow_balance_pay: draft.allowBalancePay,
    stripe_price_id: draft.stripePriceId.trim(),
    creem_product_id: draft.creemProductId.trim(),
    waffo_pancake_product_id: draft.waffoPancakeProductId.trim(),
    max_purchase_per_user: draftNumber(draft.maxPurchasePerUser),
    first_purchase_only: draft.firstPurchaseOnly,
    duration_unit: draft.durationUnit,
    duration_value:
      draft.durationUnit === 'custom' ? 0 : draftNumber(draft.durationValue),
    custom_seconds:
      draft.durationUnit === 'custom' ? draftNumber(draft.customSeconds) : 0,
  }
}

export type CodingPlanDraftField =
  | 'title'
  | 'subtitle'
  | 'priceAmount'
  | 'totalAmount'
  | 'maxPurchasePerUser'
  | 'resetLimit'
  | 'codingEnabled'
  | 'duration'
  | 'shortWindowDuration'
  | 'longWindowDuration'
  | 'windowDuration'
  | 'window5hQuota'
  | 'windowWeekQuota'
  | 'windowQuota'
  | 'prefixes'
  | 'concurrencyLimit'
  | 'tokenLimit'
  | 'teamSeats'
  | 'seatTokenLimit'
  | 'seatConcurrencyLimit'
  | 'rpmLimit'
  | 'sortOrder'

export type CodingPlanDraftError = { field: CodingPlanDraftField; key: string }

export function validateCodingPlanDraftFields(
  draft: CodingPlanDraft,
  options?: { hasCommonModels?: boolean; commonPrefixes?: string[] }
): CodingPlanDraftError[] {
  const errors: CodingPlanDraftError[] = []
  const add = (field: CodingPlanDraftField, key: string) => {
    errors.push({ field, key })
  }
  const readNumber = (field: CodingPlanDraftField, value: string) => {
    const parsed = parseDraftNumber(value)
    if (parsed === null) add(field, 'Enter a number')
    return parsed
  }

  if (!draft.title.trim()) {
    add('title', 'Subscription plan title cannot be empty')
  }
  if ([...draft.title.trim()].length > 128) {
    add('title', 'Subscription plan title must be 128 characters or fewer')
  }
  if ([...draft.subtitle.trim()].length > 256) {
    add(
      'subtitle',
      'Subscription plan subtitle must be 256 characters or fewer'
    )
  }
  const price = readNumber('priceAmount', draft.priceAmount)
  if (price !== null) {
    if (price < 0) add('priceAmount', 'Price cannot be negative')
    if (price > 9999) add('priceAmount', 'Price cannot exceed 9999')
    if (draft.codingEnabled && price <= 0) {
      add('priceAmount', 'Coding Plan price must be greater than 0')
    }
  }
  const total = readNumber('totalAmount', draft.totalAmount)
  if (total !== null) {
    if (total < 0) add('totalAmount', 'Total quota cannot be negative')
    if (draft.codingEnabled && parseQuotaFromDollars(total) <= 0) {
      add('totalAmount', 'Coding Plan requires a monthly quota greater than 0')
    }
  }
  const purchase = readNumber('maxPurchasePerUser', draft.maxPurchasePerUser)
  if (purchase !== null) {
    if (purchase < 0) {
      add('maxPurchasePerUser', 'Purchase limit cannot be negative')
    } else if (!Number.isInteger(purchase)) {
      add('maxPurchasePerUser', 'Purchase limit must be a whole number')
    }
  }
  const sort = readNumber('sortOrder', draft.sortOrder)
  if (sort !== null) {
    if (!Number.isInteger(sort)) add('sortOrder', 'Enter a whole number')
    else if (sort < 0) {
      add('sortOrder', 'Sort order must be a non-negative whole number')
    }
  }
  if (draft.enabled && !draft.codingEnabled) {
    add('codingEnabled', 'Only Coding Plan plans can be enabled')
  }
  const resets = readNumber('resetLimit', draft.resetLimit)
  if (resets !== null) {
    if (resets < 0) add('resetLimit', 'reset limit cannot be negative')
    else if (resets > MAX_RESET_LIMIT) {
      add('resetLimit', 'reset limit cannot exceed 100')
    } else if (!Number.isInteger(resets)) {
      add('resetLimit', 'Enter a whole number')
    }
  }
  if (!DURATION_UNITS.includes(draft.durationUnit)) {
    add('duration', 'Invalid subscription duration unit')
  } else {
    const custom = draft.durationUnit === 'custom'
    const duration = readNumber(
      'duration',
      custom ? draft.customSeconds : draft.durationValue
    )
    if (duration !== null && (!Number.isInteger(duration) || duration <= 0)) {
      add(
        'duration',
        custom
          ? 'Custom subscription duration must be greater than 0 seconds'
          : 'Subscription duration must be greater than 0'
      )
    }
  }
  if (!draft.codingEnabled) return errors

  const readWindowSeconds = (
    field: 'shortWindowDuration' | 'longWindowDuration',
    value: string,
    unit: string
  ) => {
    const parsed = readNumber(field, value)
    const validUnit = WINDOW_UNITS.includes(unit)
    if (!validUnit) add(field, 'Invalid window duration unit')
    if (parsed === null) return null
    if (!Number.isInteger(parsed) || parsed <= 0) {
      add(field, 'Window duration must be greater than 0')
      return null
    }
    return validUnit ? windowPartsToSeconds(parsed, unit) : null
  }
  const short = readWindowSeconds(
    'shortWindowDuration',
    draft.shortWindowValue,
    draft.shortWindowUnit
  )
  const long = readWindowSeconds(
    'longWindowDuration',
    draft.longWindowValue,
    draft.longWindowUnit
  )
  const validShort =
    short !== null && Number.isInteger(short) && short >= MIN_WINDOW_SECONDS
  const validLong =
    long !== null && Number.isInteger(long) && long <= MAX_WINDOW_SECONDS
  if (short !== null && !validShort) {
    add(
      'shortWindowDuration',
      'short window duration must be at least 60 seconds'
    )
  }
  if (long !== null && !validLong) {
    add('longWindowDuration', 'long window duration cannot exceed 366 days')
  }
  if (validShort && validLong && short >= long) {
    add(
      'windowDuration',
      'short window duration must be shorter than long window duration'
    )
  }

  const prefixes = parseModelPrefixes(draft.prefixesText)
  if (prefixes.length === 0 && !options?.hasCommonModels) {
    add('prefixes', 'At least one model prefix is required')
  }
  if (prefixes.length > MAX_MODEL_PREFIXES) {
    add('prefixes', 'At most 200 model prefixes are allowed')
  }
  const mergedPrefixes = parseModelPrefixes(
    [...(options?.commonPrefixes ?? []), ...prefixes].join('\n')
  )
  if (mergedPrefixes.length > MAX_MODEL_PREFIXES) {
    add(
      'prefixes',
      'Common and extra model prefixes cannot exceed 200 in total'
    )
  }
  if (prefixes.includes('*')) {
    add('prefixes', 'Model prefix "*" would allow every model')
  }
  if (prefixes.some((prefix) => [...prefix].length > MAX_MODEL_PREFIX_LENGTH)) {
    add('prefixes', 'Model prefix must be 128 characters or fewer')
  }

  const shortAmount = readNumber('window5hQuota', draft.window5hQuota)
  const longAmount = readNumber('windowWeekQuota', draft.windowWeekQuota)
  const shortQuota =
    shortAmount === null ? null : parseQuotaFromDollars(shortAmount)
  const longQuota =
    longAmount === null ? null : parseQuotaFromDollars(longAmount)
  if (shortQuota !== null && shortQuota <= 0) {
    add('window5hQuota', 'short window quota must be greater than 0')
  }
  if (longQuota !== null && longQuota <= 0) {
    add('windowWeekQuota', 'Weekly window quota must be greater than 0')
  }
  if (
    shortQuota !== null &&
    longQuota !== null &&
    longQuota > 0 &&
    shortQuota > longQuota
  ) {
    add('windowQuota', 'short window quota cannot exceed long window quota')
  }

  const concurrency = readNumber('concurrencyLimit', draft.concurrencyLimit)
  if (concurrency !== null) {
    if (concurrency <= 0) {
      add('concurrencyLimit', 'Concurrency limit must be at least 1')
    } else if (!Number.isInteger(concurrency)) {
      add('concurrencyLimit', 'Enter a whole number')
    }
  }
  const tokens = readNumber('tokenLimit', draft.tokenLimit)
  if (tokens !== null) {
    if (tokens <= 0) add('tokenLimit', 'Token limit must be at least 1')
    else if (!Number.isInteger(tokens)) {
      add('tokenLimit', 'Enter a whole number')
    }
  }
  const teamSeats = readNumber('teamSeats', draft.teamSeats)
  if (teamSeats !== null) {
    if (!Number.isInteger(teamSeats)) {
      add('teamSeats', 'Enter a whole number')
    } else if (teamSeats !== 0 && (teamSeats < 2 || teamSeats > 100)) {
      add('teamSeats', 'Coding Plan team seats must be 0 or between 2 and 100')
    }
  }
  const seatTokens = readNumber('seatTokenLimit', draft.seatTokenLimit)
  if (seatTokens !== null) {
    if (!Number.isInteger(seatTokens)) {
      add('seatTokenLimit', 'Enter a whole number')
    } else if (seatTokens < 0 || seatTokens > 1000) {
      add(
        'seatTokenLimit',
        'Coding Plan seat token limit must be between 0 and 1000'
      )
    }
  }
  const seatConcurrency = readNumber(
    'seatConcurrencyLimit',
    draft.seatConcurrencyLimit
  )
  if (seatConcurrency !== null) {
    if (!Number.isInteger(seatConcurrency)) {
      add('seatConcurrencyLimit', 'Enter a whole number')
    } else if (seatConcurrency < 0 || seatConcurrency > 1000) {
      add(
        'seatConcurrencyLimit',
        'Coding Plan seat concurrency limit must be between 0 and 1000'
      )
    } else if (seatConcurrency > 0 && teamSeats === 0) {
      add(
        'seatConcurrencyLimit',
        'Coding Plan seat concurrency limit requires team seats'
      )
    } else if (
      seatConcurrency > 0 &&
      concurrency !== null &&
      concurrency > 0 &&
      seatConcurrency > concurrency
    ) {
      add(
        'seatConcurrencyLimit',
        'Coding Plan seat concurrency limit cannot exceed the subscription concurrency limit'
      )
    }
  }
  if (
    tokens !== null &&
    Number.isInteger(tokens) &&
    tokens > 0 &&
    teamSeats !== null &&
    Number.isInteger(teamSeats) &&
    seatTokens !== null &&
    Number.isInteger(seatTokens)
  ) {
    if (tokens < Math.max(teamSeats, seatTokens)) {
      add(
        'tokenLimit',
        'Coding Plan token limit cannot be lower than team seats or the seat token limit'
      )
    }
  }
  const rpm = readNumber('rpmLimit', draft.rpmLimit)
  if (rpm !== null) {
    if (rpm < 0 || rpm > MAX_RPM_LIMIT) {
      add('rpmLimit', 'Requests per minute limit must be between 0 and 100000')
    } else if (!Number.isInteger(rpm)) {
      add('rpmLimit', 'Enter a whole number')
    }
  }
  return errors
}

export function validateCodingPlanDraft(
  draft: CodingPlanDraft,
  options?: { hasCommonModels?: boolean; commonPrefixes?: string[] }
): string[] {
  return validateCodingPlanDraftFields(draft, options).map((error) => error.key)
}
