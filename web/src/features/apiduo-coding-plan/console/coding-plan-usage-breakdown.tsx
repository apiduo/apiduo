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
import { Activity, ChartColumn, Coins, CalendarDays } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { formatNumber, formatPercent } from '@/lib/format'

import { useCodingPlanMoney } from '../lib/currency'
import {
  formatCodingShortWindowExemption,
  formatCodingWindowDuration,
  formatCompactCount,
} from '../lib/format'
import { groupBudgetLabel, groupName } from '../lib/groups'
import { resolveSitePoolKind, sitePoolKindLabel } from '../lib/credit-pools'
import type {
  CodingPlanScopedUsagePayload,
  CodingPlanUsageSummary,
} from '../types'
import { BudgetProgress, PlanStatusBadge } from './coding-plan-groups'

type Usage = CodingPlanScopedUsagePayload

export function UsageBudget({ data }: { data: Usage }) {
  const { t } = useTranslation()
  const { formatQuota, creditMode } = useCodingPlanMoney()
  const { budget, summary } = data
  const exemption = formatCodingShortWindowExemption(budget, t)
  const gateUnavailable = budget.gate_available === false
  const unavailable = t('Temporarily unavailable')
  const poolKindLabel = budget.pool_kind
    ? sitePoolKindLabel(resolveSitePoolKind(budget), t)
    : ''
  const stats = [
    {
      label: t('Requests'),
      value: formatNumber(summary.requests),
      icon: Activity,
    },
    {
      label: t('Tokens'),
      value: formatCompactCount(
        summary.prompt_tokens + summary.completion_tokens
      ),
      icon: ChartColumn,
      detail: (
        <div className='flex flex-wrap gap-x-3'>
          <span>
            {t('Input')} {formatCompactCount(summary.prompt_tokens)}
          </span>
          <span>
            {t('Output')} {formatCompactCount(summary.completion_tokens)}
          </span>
        </div>
      ),
    },
    {
      label: creditMode ? t('Net credits consumed in range') : t('Net quota consumed'),
      value: formatQuota(summary.consumed),
      icon: Coins,
    },
    {
      label: t('Daily average'),
      value: formatQuota(budget.daily_avg),
      icon: CalendarDays,
      detail:
        creditMode || budget.pool_kind
          ? t('Average daily net usage over the last {{days}} days', {
              days: budget.recent_window_days || budget.days_elapsed || 1,
            })
          : t('Net usage over {{days}} elapsed cycle days', {
              days: budget.days_elapsed,
            }),
    },
  ]
  return (
    <>
      <section className='cs-usage-card wrap-anywhere' data-testid='usage-budget-card' data-pool-kind={budget.pool_kind || ''}>
        <div className='flex flex-wrap items-baseline justify-between gap-2'>
          <h3 className='cs-usage-card-title'>
            {poolKindLabel ? `${poolKindLabel} · ` : ''}
            {creditMode || budget.pool_kind
              ? t('Pool validity balance') + ' · ' + t('{{days}} days left', { count: budget.days_remaining })
              : t('Cycle budget') + ' · ' + t('{{days}} days left in cycle', { days: budget.days_remaining })}
          </h3>
          <span className='cs-panel-desc'>
            {t('Remaining')} · {formatQuota(budget.remaining)}
          </span>
        </div>
        <div className='flex flex-wrap items-baseline justify-between gap-2'>
          <span>
            <strong className='cs-usage-stat-value'>
              {formatQuota(budget.amount_used)}
            </strong>{' '}
            / {formatQuota(budget.amount_total)}
          </span>
          <span className='text-sm font-semibold'>
            {formatPercent(budget.percent_used)}
          </span>
        </div>
        <BudgetProgress percent={budget.percent_used} />
        <div className='cs-panel-desc flex flex-wrap gap-x-4 gap-y-1'>
          <span>
            {t('Daily average')} · {formatQuota(budget.daily_avg)}
          </span>
          {budget.estimated_days_left > 0 && (
            <span>
              {t('About {{days}} days left at this pace', {
                days: budget.estimated_days_left,
              })}
            </span>
          )}
          {!(creditMode || budget.pool_kind) && budget.pace_diff > 0 && (
            <span className='text-destructive'>
              {t('Usage is {{points}} percentage points ahead of schedule', {
                points: budget.pace_diff,
              })}
            </span>
          )}
          {(creditMode || budget.pool_kind) && (
            <span>{t('Window limits: none. Validity and credit balance are the only limits.')}</span>
          )}
          {!(creditMode || budget.pool_kind) && budget.pace_diff < 0 && (
            <span>
              {t('Usage is {{points}} percentage points behind schedule', {
                points: -budget.pace_diff,
              })}
            </span>
          )}
          {!(creditMode || budget.pool_kind) && budget.pace_diff === 0 && <span>{t('Usage is on pace')}</span>}
        </div>
        <div className='flex flex-wrap gap-2 text-xs tabular-nums'>
          <span className='rounded-xl border px-3 py-1'>
            {exemption ?? (
              <>
                {formatCodingWindowDuration(
                  budget.coding_window_short_seconds,
                  t
                )}{' '}
                ·{' '}
                {gateUnavailable
                  ? unavailable
                  : `${formatQuota(budget.window_5h_used)} / ${formatQuota(budget.coding_window_5h_quota)}`}
              </>
            )}
          </span>
          <span className='rounded-xl border px-3 py-1'>
            {formatCodingWindowDuration(budget.coding_window_long_seconds, t)} ·{' '}
            {gateUnavailable
              ? unavailable
              : `${formatQuota(budget.window_week_used)} / ${formatQuota(budget.coding_window_week_quota)}`}
          </span>
          <span className='rounded-xl border px-3 py-1'>
            {t('Concurrency limit')} ·{' '}
            {gateUnavailable
              ? unavailable
              : `${formatNumber(budget.concurrency_active)} / ${formatNumber(budget.coding_concurrency_limit)}`}
          </span>
        </div>
        {gateUnavailable && (
          <p className='cs-panel-desc'>{t('Gate status unavailable')}</p>
        )}
      </section>
      <dl className='cs-usage-stats'>
        {stats.map(({ label, value, detail, icon: Icon }) => (
          <div key={label} className='cs-usage-stat'>
            <div className='min-w-0 grow'>
              <dt className='cs-usage-stat-label flex items-center gap-2'>
                <Icon className='size-4' aria-hidden />
                {label}
              </dt>
              <dd className='cs-usage-stat-value'>{value}</dd>
              {detail && <dd className='cs-usage-stat-sub'>{detail}</dd>}
            </div>
          </div>
        ))}
      </dl>
    </>
  )
}

export function UsageBreakdown(props: {
  data: Usage
  filters: Usage['filters']
  onFilter: (next: Partial<Usage['filters']>) => void
}) {
  const { t } = useTranslation()
  const { formatQuota } = useCodingPlanMoney()
  const { models, seats, is_team } = props.data
  const tokens = props.filters.seat_id
    ? props.data.tokens.filter((row) => row.seat_id === props.filters.seat_id)
    : props.data.tokens
  const maxQuota = Math.max(0, ...models.map((row) => row.consumed))
  const maxRequests = models.every((row) => row.consumed === 0)
    ? Math.max(0, ...models.map((row) => row.requests))
    : 0
  const totals = (row: CodingPlanUsageSummary) => (
    <span className='shrink-0 text-right text-xs tabular-nums'>
      <span className='block font-medium'>{formatQuota(row.consumed)}</span>
      <span className='text-muted-foreground'>
        {t('{{count}} requests', { count: row.requests })}
      </span>
    </span>
  )
  return (
    <>
      <div
        className={is_team ? 'grid min-w-0 gap-3 lg:grid-cols-2' : 'min-w-0'}
      >
        <section className='cs-usage-card'>
          <h3 className='cs-usage-card-title'>{t('Models')}</h3>
          {!models.length && (
            <p className='cs-panel-desc'>{t('No model data')}</p>
          )}
          {models.map((row) => {
            const max = maxQuota || maxRequests
            const value = maxQuota ? row.consumed : row.requests
            return (
              <div key={row.model} className='space-y-1.5 py-1'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <div className='min-w-0 text-xs'>
                    <code className='wrap-anywhere'>{row.model}</code>
                    <div className='text-muted-foreground'>
                      {formatCompactCount(
                        row.prompt_tokens + row.completion_tokens
                      )}{' '}
                      {t('Tokens')}
                    </div>
                  </div>
                  {totals(row)}
                </div>
                {max > 0 && (
                  <Progress
                    aria-label={row.model}
                    value={Math.max(0, (100 * value) / max)}
                  />
                )}
              </div>
            )
          })}
        </section>
        {is_team && (
          <section className='cs-usage-card'>
            <h3 className='cs-usage-card-title'>{t('Usage by group')}</h3>
            {!seats.length && (
              <p className='cs-panel-desc'>{t('No group data')}</p>
            )}
            {seats.map((row) => {
              const selected = props.filters.seat_id === row.seat_id
              const target = groupBudgetLabel(row, t)
              return (
                <div key={row.seat_id} className='space-y-1'>
                  <Button
                    variant='ghost'
                    className='cs-breakdown-row'
                    aria-pressed={selected}
                    onClick={() =>
                      props.onFilter({ seat_id: selected ? 0 : row.seat_id })
                    }
                  >
                    <span className='min-w-0 wrap-anywhere'>
                      {groupName(row)}
                      <span className='text-muted-foreground block text-xs'>
                        {target
                          ? `${target} · ${formatQuota(row.budget_quota)}`
                          : t('Shared quota')}
                      </span>
                    </span>
                    {totals(row)}
                  </Button>
                  {target &&
                    (Number.isFinite(row.occupied_quota) ? (
                      <BudgetProgress
                        group
                        label={target}
                        percent={(100 * row.occupied_quota) / row.budget_quota}
                      />
                    ) : (
                      <span className='text-muted-foreground text-xs'>
                        {t('Usage data is temporarily unavailable')}
                      </span>
                    ))}
                </div>
              )
            })}
          </section>
        )}
      </div>
      <section className='cs-usage-card'>
        <h3 className='cs-usage-card-title'>{t('Usage by key')}</h3>
        {!tokens.length && <p className='cs-panel-desc'>{t('No key data')}</p>}
        {tokens.map((row) => {
          const selected = props.filters.token_id === row.token_id
          return (
            <Button
              key={row.token_id}
              variant='ghost'
              className='cs-breakdown-row'
              aria-pressed={selected}
              onClick={() =>
                props.onFilter({ token_id: selected ? 0 : row.token_id })
              }
            >
              <span className='flex min-w-0 flex-wrap items-center gap-2 wrap-anywhere'>
                {row.token_name || `#${row.token_id}`}
                <code className='text-muted-foreground text-xs'>
                  {row.token_prefix}
                </code>
                {is_team && (
                  <span className='text-muted-foreground text-xs'>
                    {groupName(row)}
                  </span>
                )}
                <PlanStatusBadge status={row.status} />
              </span>
              {totals(row)}
            </Button>
          )
        })}
      </section>
    </>
  )
}
