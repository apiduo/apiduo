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

export function groupName(group: { seat_id?: number; seat_name?: string }) {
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
