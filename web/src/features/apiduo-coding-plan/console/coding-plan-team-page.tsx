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
import {
  useMutation,
  useQuery,
  useQueryClient,
  type UseQueryResult,
} from '@tanstack/react-query'
import { Users, KeyRound, Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  CODING_PLAN_SEATS_QUERY_KEY,
  CODING_PLAN_TOKENS_QUERY_KEY,
  getCodingPlanSeats,
  getCodingPlanTokens,
  suspendCodingPlanSeat,
  resumeCodingPlanSeat,
  archiveCodingPlanSeat,
} from '../api'
import type { CodingPlanTab } from '../lib/console-tab'
import { useCodingPlanMoney } from '../lib/currency'
import { formatUsageTime } from '../lib/format'
import { codingPlanErrorDescription, groupBudgetLabel } from '../lib/groups'
import { invalidateCodingPlanGroupQueries } from '../lib/invalidate-readers'
import { useCodingSurface } from '../lib/surface'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanSeat,
  CodingPlanToken,
} from '../types'
import {
  BudgetProgress,
  PlanStatusBadge,
  SubscriptionPicker,
} from './coding-plan-groups'
import { CodingPlanSeatDialog } from './coding-plan-seat-dialog'

export function CodingPlanTeamPage(props: {
  subscriptions: CodingPlanCurrentSubscription[]
  onOpenTab?: (tab: CodingPlanTab) => void
}) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState(0)
  const teams = props.subscriptions.filter(
    (sub) => (sub.coding_team_seats ?? 0) > 0
  )
  const subscription =
    teams.find((sub) => sub.user_subscription_id === selected) ?? teams[0]
  const tokens = useQuery({
    queryKey: CODING_PLAN_TOKENS_QUERY_KEY,
    queryFn: getCodingPlanTokens,
    enabled: !!subscription,
    meta: { errorPage: false, errorToast: false },
  })
  if (!subscription) {
    return (
      <section className='cs-panel'>
        <EmptyState
          icon={Users}
          title={t('Key groups')}
          description={t(
            'Team plans let you group keys by member, project or service, track usage and set budget reminders.'
          )}
          action={
            <Button onClick={() => props.onOpenTab?.('plans')}>
              {t('View plans & renewal')}
            </Button>
          }
        />
      </section>
    )
  }
  const id = subscription.user_subscription_id
  return (
    <section className='cs-panel min-w-0'>
      <div className='cs-panel-head'>
        <h2 className='cs-panel-title'>
          <Users className='size-4' aria-hidden />
          {t('Key groups')}
        </h2>
        {teams.length > 1 && (
          <SubscriptionPicker
            subscriptions={teams}
            value={id}
            onChange={setSelected}
          />
        )}
        <Button
          size='sm'
          variant='outline'
          className='cs-btn-ghost'
          onClick={() => props.onOpenTab?.('tokens')}
        >
          <KeyRound aria-hidden />
          {t('Manage tokens')}
        </Button>
      </div>
      <div className='cs-panel-body flex flex-col gap-4'>
        <TeamGroups key={id} subscriptionId={id} tokens={tokens} />
      </div>
    </section>
  )
}

const statusActions = {
  archive: archiveCodingPlanSeat,
  suspend: suspendCodingPlanSeat,
  resume: resumeCodingPlanSeat,
}

function TeamGroups({
  subscriptionId,
  tokens,
}: {
  subscriptionId: number
  tokens: UseQueryResult<CodingPlanToken[]>
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const dialogClass =
    useCodingSurface() === 'coding' ? 'cs-surface cs-dialog' : undefined
  const [editor, setEditor] = useState<CodingPlanSeat | 'new' | null>(null)
  const [archive, setArchive] = useState<CodingPlanSeat | null>(null)
  const groups = useQuery({
    queryKey: [...CODING_PLAN_SEATS_QUERY_KEY, subscriptionId],
    queryFn: () => getCodingPlanSeats(subscriptionId),
    meta: { errorPage: false, errorToast: false },
  })
  const change = useMutation({
    mutationFn: ({
      action,
      id,
    }: {
      action: keyof typeof statusActions
      id: number
    }) => statusActions[action](subscriptionId, id),
    onSuccess: (saved, { action }) => {
      setArchive(null)
      invalidateCodingPlanGroupQueries(client, saved)
      toast.success(
        {
          archive: t('Group archived'),
          suspend: t('Group suspended'),
          resume: t('Group resumed'),
        }[action]
      )
    },
    onError: (error) => handleServerError(error, t('Failed to update group')),
  })
  const data = groups.data
  if (!data && groups.isPending) return <Skeleton className='h-48 rounded-xl' />
  const groupError = groups.isError && (
    <ErrorState
      className='min-h-0'
      title={t('Failed to load key groups')}
      description={codingPlanErrorDescription(groups.error, t)}
      onRetry={() => void groups.refetch()}
    />
  )
  if (!data) return groupError
  const full = data.used_seat_slots >= data.coding_team_seats
  const bySeat = new Map<number, CodingPlanToken[]>()
  for (const token of tokens.data ?? []) {
    if (token.user_subscription_id !== subscriptionId || !token.seat_id) {
      continue
    }
    const list = bySeat.get(token.seat_id) ?? []
    list.push(token)
    bySeat.set(token.seat_id, list)
  }
  return (
    <>
      <div className='cs-usage-card'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='font-semibold wrap-anywhere'>
            {data.plan_title} · #{subscriptionId}
          </h3>
          <Button
            size='sm'
            className='cs-btn-glow'
            disabled={full}
            onClick={() => setEditor('new')}
          >
            <Plus aria-hidden />
            {t('Create group')}
          </Button>
        </div>
        {full && <p className='cs-panel-desc'>{t('Group limit reached')}</p>}
        <dl className='cs-usage-stats'>
          {[
            [
              t('Groups used'),
              `${formatNumber(data.used_seat_slots)} / ${formatNumber(data.coding_team_seats)}`,
            ],
            [
              t('Keys per group'),
              data.coding_seat_token_limit
                ? formatNumber(data.coding_seat_token_limit)
                : t('No separate limit'),
            ],
            [
              t('Keys per subscription'),
              data.coding_token_limit
                ? formatNumber(data.coding_token_limit)
                : t('Unlimited'),
            ],
          ].map(([label, value]) => (
            <div key={label} className='min-w-0'>
              <dt className='cs-usage-stat-label'>{label}</dt>
              <dd className='cs-usage-stat-value'>{value}</dd>
            </div>
          ))}
        </dl>
        {data.coding_seat_concurrency_limit > 0 && (
          <p className='cs-panel-desc'>
            {t('Per-group concurrency limit: {{limit}}', {
              limit: formatNumber(data.coding_seat_concurrency_limit, locale),
            })}
          </p>
        )}
        <p className='cs-panel-desc'>
          {t(
            'All groups share the monthly quota, both rolling windows and concurrency. Reminder targets never block requests. Enforced budgets reject new requests that would exceed the budget. Requests in progress are billed at actual usage.'
          )}
        </p>
      </div>
      {groupError}
      {tokens.isPending && <Skeleton className='h-8' />}
      {tokens.isError && (
        <ErrorState
          className='min-h-0'
          title={t('Failed to load tokens')}
          description={codingPlanErrorDescription(tokens.error, t)}
          onRetry={() => void tokens.refetch()}
        />
      )}
      {data.seats.map((seat) => {
        const suspended = seat.status === 'suspended'
        return (
          <article key={seat.id} className='cs-usage-card wrap-anywhere'>
            <div className='flex flex-wrap items-start justify-between gap-2'>
              <div className='min-w-0'>
                <div className='flex flex-wrap items-center gap-2'>
                  <h3 className='text-sm font-semibold'>{seat.name}</h3>
                  <span className='cs-tag'>
                    {
                      {
                        personal: t('Personal'),
                        project: t('Project'),
                        service: t('Service'),
                      }[seat.kind]
                    }
                  </span>
                  <PlanStatusBadge status={seat.status} />
                </div>
                {seat.note && <p className='cs-panel-desc mt-1'>{seat.note}</p>}
              </div>
              {seat.status !== 'archived' && (
                <div className='flex flex-wrap gap-1'>
                  <Button
                    variant='ghost'
                    size='sm'
                    disabled={change.isPending}
                    onClick={() => setEditor(seat)}
                  >
                    {t('Edit')}
                  </Button>
                  <Button
                    variant='ghost'
                    size='sm'
                    disabled={change.isPending}
                    onClick={() =>
                      change.mutate({
                        id: seat.id,
                        action: suspended ? 'resume' : 'suspend',
                      })
                    }
                  >
                    {suspended ? t('Resume') : t('Suspend')}
                  </Button>
                  <Button
                    variant='destructive'
                    size='sm'
                    disabled={change.isPending}
                    onClick={() => setArchive(seat)}
                  >
                    {t('Archive')}
                  </Button>
                </div>
              )}
            </div>
            <SeatUsage
              seat={seat}
              concurrencyAvailable={
                !groups.isError &&
                data.concurrency_available !== false &&
                seat.concurrency_available !== false
              }
              usageAvailable={
                !groups.isError &&
                data.usage_available !== false &&
                seat.usage_available !== false
              }
              tokens={bySeat.get(seat.id) ?? []}
            />
          </article>
        )
      })}
      {editor && (
        <CodingPlanSeatDialog
          subscriptionId={subscriptionId}
          inheritedConcurrencyLimit={data.coding_seat_concurrency_limit}
          dialogClass={dialogClass}
          seat={editor === 'new' ? undefined : editor}
          onClose={() => setEditor(null)}
        />
      )}
      {archive && (
        <ConfirmDialog
          open
          destructive
          className={dialogClass}
          title={`${t('Archive group')} · ${archive.name}`}
          desc={t(
            'Archiving is permanent. All keys in this group are revoked immediately. Usage history is preserved.'
          )}
          confirmText={t('Archive')}
          isLoading={change.isPending}
          onOpenChange={(open) => {
            if (!open && !change.isPending) setArchive(null)
          }}
          handleConfirm={() =>
            change.mutate({ id: archive.id, action: 'archive' })
          }
        />
      )}
    </>
  )
}

function SeatUsage({
  seat,
  concurrencyAvailable,
  usageAvailable,
  tokens,
}: {
  concurrencyAvailable: boolean
  usageAvailable: boolean
  seat: CodingPlanSeat
  tokens: CodingPlanToken[]
}) {
  const { t, i18n } = useTranslation()
  const money = useCodingPlanMoney()
  const target = groupBudgetLabel(seat, t)
  let concurrency = t('Concurrency · No separate limit')
  if (seat.effective_concurrency_limit > 0) {
    const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
    concurrency = concurrencyAvailable
      ? t('Concurrency {{active}} / {{limit}}', {
          active: formatNumber(seat.active_concurrency, locale),
          limit: formatNumber(seat.effective_concurrency_limit, locale),
        })
      : t('Concurrency · Unavailable')
  }
  return (
    <>
      <div className='flex flex-wrap items-center justify-between gap-3 text-xs'>
        <div className='min-w-0 grow space-y-1.5 sm:max-w-md'>
          <span className='text-muted-foreground'>
            {target ?? t('Shared quota')} ·{' '}
          </span>
          {usageAvailable ? (
            money.formatQuota(seat.occupied_quota)
          ) : (
            <span>{t('Usage data is temporarily unavailable')}</span>
          )}
          {target && ` / ${money.formatQuota(seat.budget_quota)}`}
          {usageAvailable && seat.reserved_quota > 0 && (
            <span className='text-muted-foreground'>
              {' · '}
              {t('In flight {{quota}}', {
                quota: money.formatQuota(seat.reserved_quota),
              })}
            </span>
          )}
          {target && usageAvailable && (
            <BudgetProgress
              group
              label={target}
              percent={(100 * seat.occupied_quota) / seat.budget_quota}
            />
          )}
        </div>
        <span className='tabular-nums'>{concurrency}</span>
        <span>
          {t('API tokens')} · {formatNumber(seat.token_count)} ({t('Active')}{' '}
          {formatNumber(seat.active_token_count)})
        </span>
      </div>
      {tokens.length > 0 && (
        <ul className='divide-y border-t'>
          {tokens.map((token) => (
            <li
              className='flex flex-wrap items-center gap-x-3 gap-y-1 pt-2 pb-1 text-xs'
              key={token.id}
            >
              <span className='font-medium'>{token.name}</span>
              <code className='text-muted-foreground'>
                {token.token_prefix}…
              </code>
              <PlanStatusBadge status={token.status} />
              <span className='text-muted-foreground sm:ml-auto'>
                {t('Last used')} ·{' '}
                {token.last_used_at
                  ? formatUsageTime(token.last_used_at)
                  : t('Never used')}
              </span>
            </li>
          ))}
        </ul>
      )}
    </>
  )
}
