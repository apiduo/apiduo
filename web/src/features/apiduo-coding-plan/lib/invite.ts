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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { getInviteSelf } from '../api'
import type { CodingPlanInviteRewardStatus } from '../types'
import { CODING_PLAN_INVITE_QUERY_KEY } from './invalidate-readers'

export const inviteQueryOptions = {
  meta: { errorPage: false, errorToast: false },
  retry: false,
  staleTime: 0,
  gcTime: 0,
}

export function useInviteSelf(enabled = true) {
  const query = useQuery({
    ...inviteQueryOptions,
    queryKey: CODING_PLAN_INVITE_QUERY_KEY,
    queryFn: getInviteSelf,
    enabled,
  })
  return query.isError ? undefined : query.data
}

// 返利账本固定以人民币分记账，历史奖励不随站点展示汇率变化。
export function formatInviteFen(fen: number) {
  return `${fen < 0 ? '-' : ''}¥${(Math.abs(fen) / 100).toFixed(2)}`
}

export function useInviteRewardLabels() {
  const { t } = useTranslation()
  const status: Record<CodingPlanInviteRewardStatus, string> = {
    pending: t('On hold'),
    vested: t('Ready to claim'),
    available: t('Ready to use'),
    reserved: t('Payment in progress'),
    applied: t('Credited'),
    void: t('Voided'),
    expired: t('Reward expired'),
  }
  return {
    status,
    asset: {
      coding_quota: t('Quota credits'),
      coupon: t('Repeat purchase coupon'),
    },
  }
}
