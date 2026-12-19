import type { TFunction } from 'i18next'

import {
  getServerErrorSources,
  getServerMessage,
  safeServerErrorMessage,
} from '@/lib/server-error-message'

import type { CodingPlanForbiddenCode, CodingPlanSeat } from '../types'

type GroupErrorCode =
  | CodingPlanForbiddenCode
  | 'coding_seat_concurrency_exhausted'

const groupErrorMessages: Record<GroupErrorCode, string> = {
  coding_scope_not_allowed:
    'Coding Plan key is not allowed to access this resource',
  coding_seat_budget_exhausted: 'Coding Plan seat budget exhausted',
  coding_seat_concurrency_exhausted:
    'Coding Plan seat concurrency limit reached',
}

export function codingPlanErrorDescription(error: unknown, t: TFunction) {
  for (const source of getServerErrorSources(error)) {
    if (source[safeServerErrorMessage]) break
    if (source.message_key) return getServerMessage(source)
    // 中继的 403/429 可能只有 error.code，message 可能附带请求 ID。
    if (
      typeof source.code === 'string' &&
      Object.hasOwn(groupErrorMessages, source.code)
    ) {
      return t(groupErrorMessages[source.code as GroupErrorCode])
    }
  }
  return undefined
}

export function groupBudgetLabel(
  group: Pick<CodingPlanSeat, 'budget_mode' | 'budget_quota'>,
  t: TFunction
) {
  if (group.budget_quota <= 0) return null
  if (group.budget_mode === 'soft') return t('Reminder target')
  if (group.budget_mode === 'enforced') return t('Enforced budget')
  return null
}

export function groupName(
  group: {
    seat_id?: number
    seat_name?: string
    seat_kind?: string
    kind?: string
  },
  t: TFunction
) {
  if (
    group.seat_kind === 'legacy' ||
    group.kind === 'legacy' ||
    group.seat_name === 'Legacy shared keys'
  ) {
    return t('Legacy shared keys')
  }
  if (!group.seat_id) return '—'
  return group.seat_name || `#${group.seat_id}`
}

export function tokenStatusLabelKey(status: string): string {
  switch (status) {
    case 'active':
      return 'Active'
    case 'suspended':
      return 'Suspended'
    case 'archived':
      return 'Archived'
    case 'revoked':
      return 'Revoked'
    case 'expired':
      return 'Expired'
    default:
      return status
  }
}
