import { useTranslation } from 'react-i18next'

import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Progress } from '@/components/ui/progress'
import { cn } from '@/lib/utils'

import { tokenStatusLabelKey } from '../lib/groups'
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
          {sub.plan_title} · #{sub.user_subscription_id}
          {(sub.coding_team_seats ?? 0) > 0 && ` · ${t('Team')}`}
        </NativeSelectOption>
      ))}
    </NativeSelect>
  )
}

export function BudgetProgress(props: { percent: number; group?: boolean }) {
  const { t } = useTranslation()
  const danger = props.percent >= (props.group ? 100 : 90)
  return (
    <Progress
      aria-label={props.group ? t('Reminder target') : t('Cycle budget')}
      value={Math.min(100, Math.max(0, props.percent))}
      className={cn(
        '[&_[data-slot=progress-track]]:h-1.5',
        danger && '[&_[data-slot=progress-indicator]]:bg-destructive',
        props.group &&
          !danger &&
          props.percent >= 80 &&
          '[&_[data-slot=progress-indicator]]:bg-amber-500'
      )}
    />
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
