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
import { KeyRound, Layers, Users as UsersIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { QuotaDetailsPopover } from '@/components/quota-details-popover'
import { StatusBadge } from '@/components/status-badge'
import { Progress } from '@/components/ui/progress'
import { useCodingPlanMoney } from '@/features/apiduo-coding-plan/lib/currency'
import type { User } from '@/features/users/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  hasIndependentShortWindow,
  splitWalletUsage,
  summaryHeadlineMetric,
} from './format'
import type { UserCodingSummary } from './types'

interface Props {
  user: User & { coding?: UserCodingSummary | null }
  onOpen: (user: User) => void
}

export function UserWalletCodingCell(props: Props & { openLabel?: string }) {
  const coding = props.user.coding
  const allCodingUsed = coding?.all_time_used_quota ?? 0
  const { walletUsed } = splitWalletUsage(props.user.used_quota, allCodingUsed)

  return (
    <UserWalletOnly
      remaining={props.user.quota}
      walletUsed={walletUsed}
      codingAllUsed={allCodingUsed}
      hasCoding={Boolean(coding?.has_any_sub)}
      onOpen={() => props.onOpen(props.user)}
      openLabel={props.openLabel}
    />
  )
}

function balanceToneClass(remaining: number): string {
  if (remaining < 0) return 'text-destructive font-medium'
  if (remaining === 0) return 'text-muted-foreground font-medium'
  return 'font-medium'
}

function UserWalletOnly(props: {
  remaining: number
  walletUsed: number
  codingAllUsed: number
  hasCoding: boolean
  onOpen?: () => void
  openLabel?: string
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  return (
    <div className='flex min-w-0 flex-col items-start gap-0.5'>
      <QuotaDetailsPopover
        title={t('Wallet balance and pay-as-you-go usage')}
        triggerLabel={`${t('Available Balance')} ${money.formatQuota(props.remaining)}; ${t('Wallet usage')} ${money.formatQuota(props.walletUsed)}`}
        details={[
          {
            label: t('Available Balance'),
            value: money.formatQuota(props.remaining),
          },
          {
            label: t('Wallet usage'),
            value: money.formatQuota(props.walletUsed),
          },
          ...(props.hasCoding
            ? [
                {
                  label: t('Total Token Plan quota consumed'),
                  value: money.formatQuota(props.codingAllUsed),
                },
              ]
            : []),
        ]}
        description={
          props.hasCoding
            ? t(
                'Token Plan usage is deducted from the subscription quota, not your wallet balance. Wallet usage here excludes Token Plan consumption.'
              )
            : undefined
        }
      >
        <span className='grid min-w-0 grid-cols-1 gap-y-0.5 text-sm tabular-nums'>
          <span className={balanceToneClass(props.remaining)}>
            {money.formatQuota(props.remaining)}
          </span>
          <span
            data-table-text='secondary'
            className='text-muted-foreground flex items-baseline gap-1 text-xs font-normal'
          >
            <span>{t('Wallet usage')}</span>
            <span>{money.formatQuota(props.walletUsed)}</span>
          </span>
        </span>
      </QuotaDetailsPopover>
      {props.onOpen && (
        <button
          type='button'
          onClick={(e) => {
            e.stopPropagation()
            props.onOpen?.()
          }}
          className='text-primary/90 hover:text-primary pl-0 text-[11px] hover:underline'
        >
          {props.openLabel || t('Wallet (pay-as-you-go)')}
        </button>
      )}
    </div>
  )
}

function PlanBadge(props: { s: UserCodingSummary }) {
  const { t } = useTranslation()
  if (props.s.active_count > 1) {
    return (
      <StatusBadge
        label={t('{{count}} active plans', { count: props.s.active_count })}
        variant='info'
        copyable={false}
        className='shrink-0 text-[10px]'
      />
    )
  }
  if (props.s.team_seats > 0) {
    return (
      <StatusBadge
        label={t('Team')}
        variant='info'
        copyable={false}
        className='shrink-0 text-[10px]'
      />
    )
  }
  return null
}

export function UserCodingCell(props: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const money = useCodingPlanMoney()
  const s = props.user.coding

  const open = () => props.onOpen(props.user)

  if (!s || s.active_count === 0) {
    return (
      <button
        type='button'
        onClick={open}
        className='hover:bg-muted/60 focus-visible:ring-ring flex w-full flex-col items-start gap-1 rounded-md p-1.5 text-left transition-colors focus-visible:ring-2 focus-visible:outline-none'
        aria-label={
          s?.has_any_sub
            ? t('View Token Plan details for {{username}} (expired plan)', {
                username: props.user.username,
              })
            : t('View Token Plan details for {{username}} (no active plan)', {
                username: props.user.username,
              })
        }
      >
        {s?.has_any_sub ? (
          <>
            <StatusBadge
              label={t('Plan expired')}
              variant='warning'
              copyable={false}
            />
            <span className='text-muted-foreground text-xs'>
              {t('Used {{amount}} in total', {
                amount: money.formatQuota(s.all_time_used_quota),
              })}
            </span>
          </>
        ) : (
          <span className='text-muted-foreground text-xs'>
            {t('Pay-as-you-go only')}
          </span>
        )}
      </button>
    )
  }

  const totalExhausted = s.amount_total > 0 && s.amount_used >= s.amount_total

  const shortLabel = t('Short window')
  const longLabel = t('Long window')
  const totalLabel = t('Plan total')
  const headline = summaryHeadlineMetric(s, shortLabel, longLabel, totalLabel)
  const shortIsIndependent = hasIndependentShortWindow(
    s.short_window_quota,
    s.long_window_quota
  )
  const shortExemptActive =
    s.short_window_quota > 0 && s.long_window_quota > 0 && !shortIsIndependent

  return (
    <button
      type='button'
      onClick={open}
      className='hover:bg-muted/60 focus-visible:ring-ring flex w-full min-w-[210px] flex-col gap-1.5 rounded-md p-1.5 text-left transition-colors focus-visible:ring-2 focus-visible:outline-none'
      aria-label={t('View Token Plan details for {{username}}: {{plans}}', {
        username: props.user.username,
        plans: s.plan_titles,
      })}
    >
      <div className='flex w-full items-center justify-between gap-2'>
        <span className='truncate text-xs font-semibold' title={s.plan_titles}>
          {s.plan_titles}
        </span>
        {totalExhausted ? (
          <StatusBadge
            label={t('Plan quota exhausted')}
            variant='danger'
            copyable={false}
            className='shrink-0 text-[10px]'
          />
        ) : (
          <PlanBadge s={s} />
        )}
      </div>

      {headline && (
        <div className='w-full space-y-0.5'>
          <div className='flex items-center justify-between text-[11px] tabular-nums'>
            <span className='text-muted-foreground'>
              {s.active_count > 1 && headline.planTitle
                ? `${headline.planTitle} · ${headline.label}`
                : headline.label}
            </span>
            <span
              className={
                headline.percent >= 90
                  ? 'text-destructive font-medium'
                  : 'font-medium'
              }
            >
              {formatNumber(headline.percent, locale)}%
            </span>
          </div>
          <Progress
            value={headline.percent}
            aria-label={`${headline.label} ${money.formatQuota(headline.used)} / ${money.formatQuota(headline.total)}`}
            className='gap-0 [&_[data-slot=progress-track]]:h-1'
          />
          <div className='text-muted-foreground truncate text-[11px] tabular-nums'>
            {money.formatQuota(headline.used)} /{' '}
            {money.formatQuota(headline.total)}
          </div>
        </div>
      )}

      <div className='text-muted-foreground flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px] tabular-nums'>
        <span
          className='inline-flex items-center gap-0.5'
          title={t('Concurrency in use / limit')}
        >
          <Layers className='size-3' aria-hidden />
          {s.window_available ? s.concurrency_active : '?'}/
          {s.concurrency_limit}
        </span>
        <span
          className='inline-flex items-center gap-0.5'
          title={t('Active dedicated tokens / limit')}
        >
          <KeyRound className='size-3' aria-hidden />
          {s.token_active}/{s.token_limit || '∞'}
        </span>
        {s.team_seats > 0 && (
          <span
            className='inline-flex items-center gap-0.5'
            title={t('Seats in use / total seats')}
          >
            <UsersIcon className='size-3' aria-hidden />
            {s.seats_used}/{s.team_seats}
          </span>
        )}
        {shortExemptActive && (
          <span
            className='text-[10px]'
            title={t('Short window limit waived; bounded by long window.')}
          >
            {t('Short window exempt')}
          </span>
        )}
      </div>
    </button>
  )
}
