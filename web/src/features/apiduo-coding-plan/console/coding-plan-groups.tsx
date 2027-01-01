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
import { useTranslation } from 'react-i18next'

import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Progress } from '@/components/ui/progress'
import { formatPercent } from '@/lib/format'
import { cn } from '@/lib/utils'

import { tokenStatusLabelKey } from '../lib/groups'
import { resolveSitePoolKind, sitePoolKindShortTag } from '../lib/credit-pools'
import type { CodingPlanCurrentSubscription } from '../types'

export function SubscriptionPicker(props: {
  subscriptions: CodingPlanCurrentSubscription[]
  value: number
  onChange: (id: number) => void
}) {
  const { t } = useTranslation()
  return (
    <NativeSelect
      className='w-full min-w-0 sm:w-64'
      aria-label={t('Subscription')}
      value={props.value}
      onChange={(e) => props.onChange(Number(e.target.value))}
    >
      {props.subscriptions.map((sub) => (
        <NativeSelectOption
          key={sub.user_subscription_id}
          value={sub.user_subscription_id}
        >
          {sub.pool_kind
            ? `[${sitePoolKindShortTag(resolveSitePoolKind(sub), t)}] ${sub.plan_title || t('Credit pool')} · #${sub.user_subscription_id}`
            : `${sub.plan_title} · #${sub.user_subscription_id}`}
          {(sub.coding_team_seats ?? 0) > 0 && ` · ${t('Team')}`}
        </NativeSelectOption>
      ))}
    </NativeSelect>
  )
}

export function BudgetProgress(props: {
  percent: number
  group?: boolean
  label?: string
}) {
  const { t } = useTranslation()
  const { percent, group } = props
  let status = t('On track')
  let color = ''
  if (percent >= (group ? 100 : 90)) {
    color = '[&_[data-slot=progress-indicator]]:bg-destructive'
    status = percent > 100 ? t('Over target') : t('Target reached')
  } else if (group && percent >= 95) {
    color = '[&_[data-slot=progress-indicator]]:bg-orange-600'
    status = t('Near target')
  } else if (group && percent >= 80) {
    color = '[&_[data-slot=progress-indicator]]:bg-amber-500'
    status = t('Approaching target')
  }
  const valueText = `${t('This cycle')} · ${formatPercent(percent)} · ${status}`
  return (
    <>
      <Progress
        aria-label={
          props.label ?? (group ? t('Reminder target') : t('Cycle budget'))
        }
        aria-valuetext={group ? valueText : formatPercent(percent)}
        value={Math.min(100, Math.max(0, percent))}
        className={cn('[&_[data-slot=progress-track]]:h-1.5', color)}
      />
      {group && (
        <span
          className={cn(
            'block text-xs tabular-nums',
            percent >= 95 && 'font-semibold',
            percent >= 100 && 'text-destructive'
          )}
        >
          {valueText}
        </span>
      )}
    </>
  )
}

function tokenStatusClass(status: string): string {
  switch (status) {
    case 'active':
      return 'cs-status cs-status--active'
    case 'suspended':
      return 'cs-status cs-status--suspended'
    case 'archived':
    case 'revoked':
    case 'expired':
      return 'cs-status cs-status--revoked'
    default:
      return 'cs-status'
  }
}

export function PlanStatusBadge(props: { status: string }) {
  const { t } = useTranslation()
  return (
    <span className={tokenStatusClass(props.status)}>
      {t(tokenStatusLabelKey(props.status))}
    </span>
  )
}
