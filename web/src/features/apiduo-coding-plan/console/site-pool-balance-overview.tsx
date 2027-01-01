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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertTriangle,
  Clock,
  Coins,
  Layers,
  Wallet,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { formatTimestampToDate } from '@/lib/format'

import {
  getSitePoolBalances,
  getUserSiteRemindPref,
  updateUserSiteRemindPref,
} from '../api'
import { Switch } from '@/components/ui/switch'
import { Bell, BellOff } from 'lucide-react'
import { toast } from 'sonner'
import { useCodingPlanMoney } from '../lib/currency'
import {
  sitePoolKindLabel,
  sitePoolKindShortTag,
  sitePlanValidityLabel,
  resolveSitePoolKind,
} from '../lib/credit-pools'
import type { SitePoolBalanceItem } from '../types'
import type { CodingPlanTab } from '../lib/console-tab'

function data_siteKey(
  data: { site_key?: string } | undefined,
  fallback?: string
): string {
  return data?.site_key || fallback || ''
}

function formatCredits(value: number, quotaPerCredit: number): string {
  const q = quotaPerCredit > 0 ? quotaPerCredit : 50000
  const c = value / q
  if (c >= 100) return Math.round(c).toLocaleString()
  return c.toFixed(2).replace(/\.?0+$/, '')
}

export function SitePoolBalanceOverview(props: {
  siteKey?: string
  onOpenTab?: (tab: CodingPlanTab) => void
}) {
  const { t } = useTranslation()
  const { creditMode } = useCodingPlanMoney()
  const balancesQuery = useQuery({
    queryKey: ['site-pool-balances', props.siteKey ?? ''],
    queryFn: () => getSitePoolBalances(props.siteKey),
    staleTime: 30_000,
    refetchInterval: 60_000,
    meta: { errorPage: false, errorToast: false },
  })

  const qc = useQueryClient()
  const resolvedSiteKey = data_siteKey(balancesQuery.data, props.siteKey)
  const prefQuery = useQuery({
    queryKey: ['site-remind-pref', resolvedSiteKey],
    queryFn: () => getUserSiteRemindPref(resolvedSiteKey || undefined),
    enabled: creditMode,
    staleTime: 60_000,
    meta: { errorPage: false, errorToast: false },
  })
  const remindEnabled = prefQuery.data?.remind_enabled ?? true
  const handleToggleRemind = async (next: boolean) => {
    try {
      await updateUserSiteRemindPref(resolvedSiteKey, next)
      await qc.invalidateQueries({ queryKey: ['site-remind-pref'] })
      toast.success(next ? t('Pool reminders enabled') : t('Pool reminders disabled'))
    } catch {
      toast.error(t('Failed to update reminder preference'))
    }
  }

  if (!creditMode) return null
  const data = balancesQuery.data
  if (!data || data.pools.length === 0) return null

  const expiringPools = data.pools.filter(
    (p) => p.expiring_soon && p.expiring_soon_quota > 0
  )

  return (
    <section
      className='cs-panel flex flex-col gap-4'
      data-testid='site-pool-balance-overview'
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div>
          <h3 className='text-sm font-semibold'>{t('Credit pool balances')}</h3>
          <p className='text-muted-foreground text-xs'>
            {t('Balances of each pool are independent; deduction order is monthly pool → annual pool → top-up pool.')}
          </p>
        </div>
        <div className='flex flex-wrap items-center gap-x-4 gap-y-2'>
          <label
            className='text-muted-foreground flex cursor-pointer items-center gap-1.5 text-xs'
            data-testid='site-remind-toggle-label'
          >
            {remindEnabled ? (
              <Bell className='size-3.5 text-primary' aria-hidden />
            ) : (
              <BellOff className='size-3.5' aria-hidden />
            )}
            <span>{t('Expiry & balance reminders')}</span>
            <Switch
              checked={remindEnabled}
              onCheckedChange={(v) => void handleToggleRemind(v)}
              aria-label={t('Expiry & balance reminders')}
            />
          </label>
        </div>
        <div className='flex flex-wrap items-baseline gap-x-5 gap-y-1'>
          <span className='text-xs text-muted-foreground'>
            {t('Total available credits')}
          </span>
          <strong className='text-xl font-bold tabular-nums' data-testid='pool-total-remaining'>
            {formatCredits(data.total_remaining, data.quota_per_credit)}
          </strong>
          <span className='text-muted-foreground text-xs'>{t('Credits')}</span>
        </div>
      </div>

      {expiringPools.length > 0 ? (
        <div
          role='alert'
          data-testid='pool-expiry-alert'
          className='flex flex-wrap items-start justify-between gap-3 rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900 dark:border-amber-700 dark:bg-amber-950/30 dark:text-amber-200'
        >
          <div className='flex items-start gap-2.5'>
            <AlertTriangle className='mt-0.5 size-4 shrink-0' aria-hidden />
            <div>
              <p className='font-semibold'>
                {t('{{count}} credits expire soon', {
                  count: formatCredits(
                    data.expiring_soon_quota,
                    data.quota_per_credit
                  ),
                })}
              </p>
              <p className='mt-0.5 text-xs opacity-90'>
                {expiringPools
                  .map(
                    (p) =>
                      `${sitePoolKindShortTag(resolveSitePoolKind(p), t)} · ${t('Expires on {{date}}', { date: formatTimestampToDate(p.end_time).slice(0, 10) })}`
                  )
                  .join('；')}
              </p>
            </div>
          </div>
          {props.onOpenTab ? (
            <Button
              size='sm'
              variant='outline'
              onClick={() => props.onOpenTab?.('plans')}
            >
              {t('Renew or top up now')}
            </Button>
          ) : null}
        </div>
      ) : null}

      <div className='grid gap-3 md:grid-cols-3'>
        {data.pools.map((pool) => (
          <PoolBalanceCard
            key={pool.subscription_id}
            pool={pool}
            quotaPerCredit={data.quota_per_credit}
          />
        ))}
      </div>
    </section>
  )
}

function PoolBalanceCard(props: {
  pool: SitePoolBalanceItem
  quotaPerCredit: number
}) {
  const { t } = useTranslation()
  const { pool, quotaPerCredit } = props
  const kind = resolveSitePoolKind(pool)
  const endDate = formatTimestampToDate(pool.end_time).slice(0, 10)

  return (
    <div
      className={`rounded-xl border p-4 ${pool.expiring_soon ? 'border-amber-300 dark:border-amber-800' : ''}`}
      data-testid={`pool-balance-card-${pool.pool_kind}`}
      data-subscription-id={pool.subscription_id}
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='flex items-center gap-1.5 text-xs font-semibold'>
          <Layers className='size-3.5 text-primary' aria-hidden />
          {sitePoolKindLabel(kind, t)}
        </span>
        <span
          className={`rounded-full px-2 py-0.5 text-[11px] ${
            pool.expiring_soon
              ? 'bg-amber-100 text-amber-900 dark:bg-amber-900/50 dark:text-amber-100'
              : 'bg-muted text-muted-foreground'
          }`}
        >
          <Clock className='mr-1 inline size-3' aria-hidden />
          {t('{{count}} days left', { count: pool.days_remaining })}
        </span>
      </div>

      <div className='mt-3 flex items-baseline gap-1.5'>
        <strong className='text-2xl font-bold tabular-nums'>
          {formatCredits(pool.remaining, quotaPerCredit)}
        </strong>
        <span className='text-muted-foreground text-xs'>
          {t('Remaining')} · {t('Total {{total}}', { total: formatCredits(pool.amount_total, quotaPerCredit) })}
        </span>
      </div>

      <Progress
        className='mt-2'
        value={Math.min(100, Math.max(0, pool.percent_used))}
      />

      <dl className='mt-3 space-y-1.5 text-xs'>
        <div className='flex items-center justify-between gap-2'>
          <dt className='text-muted-foreground flex items-center gap-1'>
            <Wallet className='size-3' aria-hidden />
            {t('Expiry date')}
          </dt>
          <dd className='font-medium'>{endDate}</dd>
        </div>
        <div className='flex items-center justify-between gap-2'>
          <dt className='text-muted-foreground flex items-center gap-1'>
            <Coins className='size-3' aria-hidden />
            {t('Daily avg (last {{days}}d)', {
              days: pool.recent_window_days || 14,
            })}
          </dt>
          <dd className='font-medium'>
            {formatCredits(pool.daily_avg, quotaPerCredit)}
          </dd>
        </div>
        {pool.estimated_days_left > 0 ? (
          <div className='flex items-center justify-between gap-2'>
            <dt className='text-muted-foreground'>
              {t('Estimated runway')}
            </dt>
            <dd className='font-medium'>
              {t('About {{days}} days at this pace', {
                days: Math.min(pool.estimated_days_left, pool.days_remaining),
              })}
            </dd>
          </div>
        ) : null}
      </dl>

      <p className='text-muted-foreground mt-2 text-[11px]'>
        {sitePlanValidityLabel(
          {
            pool_kind: pool.pool_kind,
            duration_unit:
              pool.pool_kind === 'subscription'
                ? 'month'
                : pool.pool_kind === 'yearly'
                  ? 'year'
                  : 'day',
          } as never,
          t
        )}
      </p>
    </div>
  )
}
