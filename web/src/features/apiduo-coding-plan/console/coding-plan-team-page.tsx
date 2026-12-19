import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Users, KeyRound, Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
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
        <TeamGroups key={id} subscriptionId={id} />
      </div>
    </section>
  )
}

const statusActions = {
  archive: archiveCodingPlanSeat,
  suspend: suspendCodingPlanSeat,
  resume: resumeCodingPlanSeat,
}

function TeamGroups({ subscriptionId }: { subscriptionId: number }) {
  const { t } = useTranslation()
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
  const tokens = useQuery({
    queryKey: [...CODING_PLAN_TOKENS_QUERY_KEY, subscriptionId],
    queryFn: async () =>
      (await getCodingPlanTokens()).filter(
        (item) => item.user_subscription_id === subscriptionId
      ),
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
    onSuccess: (_, { action }) => {
      setArchive(null)
      invalidateCodingPlanGroupQueries(client)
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
  if (!data) {
    return (
      <ErrorState
        title={t('Failed to load key groups')}
        onRetry={() => void groups.refetch()}
      />
    )
  }
  const full = data.used_seat_slots >= data.coding_team_seats
  const bySeat = new Map<number, CodingPlanToken[]>()
  for (const token of tokens.data ?? []) {
    if (!token.seat_id) continue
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
        <p className='cs-panel-desc'>
          {t(
            'All groups share the monthly quota, both rolling windows and concurrency. Group budget targets are reminders only and never block calls.'
          )}
        </p>
      </div>
      {groups.isError && (
        <ErrorState
          className='min-h-0'
          title={t('Failed to load key groups')}
          onRetry={() => void groups.refetch()}
        />
      )}
      {tokens.isPending && <Skeleton className='h-8' />}
      {tokens.isError && (
        <ErrorState
          className='min-h-0'
          title={t('Failed to load tokens')}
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
                  <h3 className='text-sm font-semibold'>
                    {seat.kind === 'legacy'
                      ? t('Legacy shared keys')
                      : seat.name}
                  </h3>
                  <span className='cs-tag'>
                    {
                      {
                        personal: t('Personal'),
                        project: t('Project'),
                        service: t('Service'),
                        legacy: t('Legacy'),
                      }[seat.kind]
                    }
                  </span>
                  <PlanStatusBadge status={seat.status} />
                </div>
                {seat.note && <p className='cs-panel-desc mt-1'>{seat.note}</p>}
              </div>
              {seat.kind !== 'legacy' && seat.status !== 'archived' && (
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
            <SeatUsage seat={seat} tokens={bySeat.get(seat.id) ?? []} />
          </article>
        )
      })}
      {editor && (
        <CodingPlanSeatDialog
          subscriptionId={subscriptionId}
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
  tokens,
}: {
  seat: CodingPlanSeat
  tokens: CodingPlanToken[]
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const soft = seat.budget_mode === 'soft' && seat.budget_quota > 0
  return (
    <>
      <div className='flex flex-wrap items-center justify-between gap-3 text-xs'>
        <div className='min-w-0 grow space-y-1.5 sm:max-w-md'>
          <span className='text-muted-foreground'>
            {soft ? t('Reminder target') : t('Shared quota')} ·{' '}
          </span>
          {money.formatQuota(seat.used_quota)}
          {soft && ` / ${money.formatQuota(seat.budget_quota)}`}
          {soft && (
            <BudgetProgress
              group
              percent={(100 * seat.used_quota) / seat.budget_quota}
            />
          )}
        </div>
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
