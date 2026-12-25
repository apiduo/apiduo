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
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { Download, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Skeleton } from '@/components/ui/skeleton'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'

import {
  CODING_PLAN_SCOPED_USAGE_QUERY_KEY,
  CODING_PLAN_SCOPED_LOGS_QUERY_KEY,
  exportCodingPlanSubscriptionUsage,
  getCodingPlanSubscriptionUsage,
  getCodingPlanSubscriptionUsageLogs,
} from '../api'
import { useCodingPlanMoney } from '../lib/currency'
import {
  formatCompactCount,
  formatLatency,
  formatUsageTime,
} from '../lib/format'
import {
  codingPlanErrorDescription,
  groupBudgetLabel,
  groupName,
  tokenStatusLabelKey,
} from '../lib/groups'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanScopedUsagePayload,
  CodingPlanScopedUsageRow,
  CodingPlanUsageSummary,
} from '../types'
import { SubscriptionPicker } from './coding-plan-groups'
import { UsageBudget, UsageBreakdown } from './coding-plan-usage-breakdown'
import { CodingPlanUsageChart } from './coding-plan-usage-chart'

type Range = CodingPlanScopedUsagePayload['range']
type Filters = CodingPlanScopedUsagePayload['filters']
const noFilters: Filters = { seat_id: 0, token_id: 0, model: '' }
const meta = { errorPage: false, errorToast: false }

function hasUsage(row: CodingPlanUsageSummary) {
  return (
    row.requests !== 0 ||
    row.consumed !== 0 ||
    row.prompt_tokens !== 0 ||
    row.completion_tokens !== 0
  )
}

export function CodingPlanUsagePage(props: {
  subscriptions: CodingPlanCurrentSubscription[]
}) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState(0)
  const [range, setRange] = useState<Range>('cycle')
  const sub =
    props.subscriptions.find(
      (item) => item.user_subscription_id === selected
    ) ?? props.subscriptions[0]
  if (!sub) {
    return (
      <EmptyState
        title={t('No active {{name}} subscription', { name: 'Token Plan' })}
      />
    )
  }
  return (
    <SubscriptionUsage
      key={sub.user_subscription_id}
      subscriptionId={sub.user_subscription_id}
      subscriptions={props.subscriptions}
      onSelect={setSelected}
      range={range}
      onRange={setRange}
    />
  )
}

function SubscriptionUsage(props: {
  subscriptionId: number
  subscriptions: CodingPlanCurrentSubscription[]
  onSelect: (id: number) => void
  range: Range
  onRange: (range: Range) => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { subscriptionId, range } = props
  const [filters, setFilters] = useState(noFilters)
  const { seat_id, token_id, model } = filters
  // 时区偏移挂载时取一次即可（同一会话内不会变）。
  const [tzOffsetMinutes] = useState(() => -new Date().getTimezoneOffset())
  const query = { range, tz_offset_minutes: tzOffsetMinutes, ...filters }
  const scope = [
    subscriptionId,
    range,
    tzOffsetMinutes,
    seat_id,
    token_id,
    model,
  ]
  const usageKey = [...CODING_PLAN_SCOPED_USAGE_QUERY_KEY, ...scope]
  const logsKey = [...CODING_PLAN_SCOPED_LOGS_QUERY_KEY, ...scope]
  const usage = useQuery({
    queryKey: usageKey,
    staleTime: 0,
    placeholderData: (previous, previousQuery) =>
      previousQuery?.queryKey[1] === subscriptionId ? previous : undefined,
    queryFn: () => getCodingPlanSubscriptionUsage(subscriptionId, query),
    meta,
  })
  const logs = useInfiniteQuery({
    queryKey: logsKey,
    staleTime: 0,
    queryFn: ({ pageParam }) =>
      getCodingPlanSubscriptionUsageLogs(subscriptionId, {
        ...query,
        limit: 20,
        cursor: pageParam,
      }),
    initialPageParam: '',
    getNextPageParam: (page) => page.next_cursor || undefined,
    // 离开筛选条件就丢弃分页，切回时从第一页重新加载。
    gcTime: 0,
    meta,
  })
  const download = useMutation({
    mutationFn: () =>
      exportCodingPlanSubscriptionUsage(subscriptionId, {
        ...query,
        kind: 'details',
      }),
    onSuccess: ({ content, filename }) => {
      const url = URL.createObjectURL(
        new Blob([content], { type: 'text/csv;charset=utf-8;' })
      )
      const link = document.createElement('a')
      try {
        link.href = url
        link.download = filename
        document.body.append(link)
        link.click()
      } finally {
        link.remove()
        URL.revokeObjectURL(url)
      }
    },
    onError: (error) => handleServerError(error, t('Failed to export usage')),
  })
  const data = usage.isError ? undefined : usage.data
  const seats = data?.options?.seats ?? data?.seats ?? []
  const tokens = data?.options?.tokens ?? data?.tokens ?? []
  const models =
    data?.options?.models ?? data?.models.map((row) => row.model) ?? []
  const visibleTokens = seat_id
    ? tokens.filter((row) => row.seat_id === seat_id)
    : tokens
  const updateFilters = (next: Partial<Filters>) => {
    const updated = { ...filters, ...next }
    if (updated.seat_id && updated.token_id) {
      const match = tokens.find((row) => row.token_id === updated.token_id)
      if (match?.seat_id !== updated.seat_id) updated.token_id = 0
    }
    setFilters(updated)
  }
  const refresh = () => {
    void client.invalidateQueries({ queryKey: usageKey })
    void client.resetQueries({ queryKey: logsKey, exact: true })
  }
  const empty = data && !hasUsage(data.summary) && !data.series.some(hasUsage)
  const filtered = !!(seat_id || token_id || model)
  const busy = usage.isFetching || logs.isFetching

  return (
    <section className='cs-panel min-w-0'>
      <div className='cs-panel-head cs-usage-head'>
        <SubscriptionPicker
          value={subscriptionId}
          subscriptions={props.subscriptions}
          onChange={props.onSelect}
        />
        <div
          role='group'
          aria-label={t('Time range')}
          className='cs-range-switch max-w-full flex-wrap'
        >
          {(['cycle', '7d', '14d', '30d'] as const).map((option) => (
            <Button
              key={option}
              size='sm'
              variant='ghost'
              aria-pressed={range === option}
              className={cn('cs-range-btn', range === option && 'is-active')}
              onClick={() => props.onRange(option)}
            >
              {option === 'cycle'
                ? t('This cycle')
                : t('Last {{days}} days', {
                    days: Number.parseInt(option, 10),
                  })}
            </Button>
          ))}
        </div>
        <div className='flex flex-wrap gap-2'>
          <Button
            variant='outline'
            size='sm'
            className='cs-btn-ghost'
            onClick={refresh}
            disabled={busy}
          >
            <RefreshCw
              aria-hidden
              className={busy ? 'motion-safe:animate-spin' : undefined}
            />
            {t('Refresh')}
          </Button>
          <Button
            variant='outline'
            size='sm'
            className='cs-btn-ghost'
            onClick={() => download.mutate()}
            disabled={
              download.isPending || !data || usage.isPlaceholderData || busy
            }
          >
            <Download aria-hidden />
            {t('Export CSV')}
          </Button>
          {filtered && (
            <Button
              size='sm'
              variant='ghost'
              onClick={() => setFilters(noFilters)}
            >
              {t('Clear filters')}
            </Button>
          )}
        </div>
      </div>
      <div
        className={cn(
          'cs-panel-body cs-usage-body',
          usage.isPlaceholderData && 'opacity-60'
        )}
        aria-busy={busy}
      >
        {usage.isPending && (
          <>
            <Skeleton className='h-36 rounded-xl' />
            <Skeleton className='h-64 rounded-xl' />
          </>
        )}
        {usage.isError && (
          <ErrorState
            className='min-h-0'
            title={t('Unable to load usage')}
            description={codingPlanErrorDescription(usage.error, t)}
            onRetry={() => void usage.refetch()}
          />
        )}
        {data && (
          <>
            <UsageBudget data={data} />
            {empty ? (
              <EmptyState
                className='min-h-0'
                title={t('No metered usage in this range')}
              />
            ) : (
              <CodingPlanUsageChart data={data} />
            )}
            {(!empty ||
              (data.is_team &&
                data.seats.some((seat) => groupBudgetLabel(seat, t)))) && (
              <UsageBreakdown
                data={data}
                filters={filters}
                onFilter={updateFilters}
              />
            )}
            <section className='cs-usage-card'>
              <div className='flex flex-wrap items-center gap-2'>
                <h3 className='cs-usage-card-title mr-auto'>
                  {t('Recent requests')}
                </h3>
                {data.is_team && (
                  <NativeSelect
                    aria-label={t('Key group')}
                    className='w-full min-w-0 sm:w-44'
                    value={seat_id}
                    onChange={(e) =>
                      updateFilters({ seat_id: Number(e.target.value) })
                    }
                  >
                    <NativeSelectOption value={0}>
                      {t('All groups')}
                    </NativeSelectOption>
                    {seat_id > 0 &&
                      !seats.some((row) => row.seat_id === seat_id) && (
                        <NativeSelectOption value={seat_id}>
                          #{seat_id}
                        </NativeSelectOption>
                      )}
                    {seats.map((row) => (
                      <NativeSelectOption key={row.seat_id} value={row.seat_id}>
                        {groupName(row)}
                        {'status' in row &&
                          ` · ${t(tokenStatusLabelKey(row.status))}`}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                )}
                <NativeSelect
                  aria-label={t('Token')}
                  className='w-full min-w-0 sm:w-44'
                  value={token_id}
                  onChange={(e) =>
                    updateFilters({ token_id: Number(e.target.value) })
                  }
                >
                  <NativeSelectOption value={0}>
                    {t('All keys')}
                  </NativeSelectOption>
                  {token_id > 0 &&
                    !visibleTokens.some((row) => row.token_id === token_id) && (
                      <NativeSelectOption value={token_id}>
                        #{token_id}
                      </NativeSelectOption>
                    )}
                  {visibleTokens.map((row) => (
                    <NativeSelectOption key={row.token_id} value={row.token_id}>
                      {row.token_name
                        ? `${row.token_name} · #${row.token_id}`
                        : `#${row.token_id}`}
                      {row.seat_id > 0 && ` · ${groupName(row)}`}
                      {row.status && ` · ${t(tokenStatusLabelKey(row.status))}`}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
                <NativeSelect
                  aria-label={t('Model')}
                  className='w-full min-w-0 sm:w-48'
                  value={model}
                  onChange={(e) => updateFilters({ model: e.target.value })}
                >
                  <NativeSelectOption value=''>
                    {t('All models')}
                  </NativeSelectOption>
                  {model && !models.includes(model) && (
                    <NativeSelectOption value={model}>
                      {model}
                    </NativeSelectOption>
                  )}
                  {models.map((name) => (
                    <NativeSelectOption key={name} value={name}>
                      {name}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
              {logs.isPending && <Skeleton className='h-40' />}
              {logs.data && (!logs.isError || logs.isFetchNextPageError) && (
                <RequestTable
                  team={data.is_team}
                  rows={logs.data.pages.flatMap((page) => page.rows)}
                />
              )}
              {logs.isError && (
                <ErrorState
                  className='min-h-0'
                  title={t('Failed to load recent requests')}
                  description={codingPlanErrorDescription(logs.error, t)}
                  onRetry={() =>
                    logs.isFetchNextPageError
                      ? void logs.fetchNextPage()
                      : void logs.refetch()
                  }
                />
              )}
              {logs.hasNextPage && !logs.isError && (
                <Button
                  variant='outline'
                  className='cs-btn-ghost self-center'
                  disabled={logs.isFetching}
                  onClick={() => void logs.fetchNextPage()}
                >
                  {t('Load more')}
                </Button>
              )}
            </section>
          </>
        )}
      </div>
    </section>
  )
}

function RequestTable(props: {
  team: boolean
  rows: CodingPlanScopedUsageRow[]
}) {
  const { t } = useTranslation()
  const { formatQuota } = useCodingPlanMoney()
  const columns: StaticDataTableColumn<CodingPlanScopedUsageRow>[] = [
    {
      id: 'time',
      header: t('Time'),
      cell: (row) => formatUsageTime(row.created_at),
    },
    { id: 'token', header: t('Token'), cell: (row) => row.token_name || '—' },
    { id: 'model', header: t('Model'), cell: (row) => row.model },
    {
      id: 'tokens',
      header: t('Tokens'),
      cell: (row) =>
        `↑ ${formatCompactCount(row.prompt_tokens)} ↓ ${formatCompactCount(row.completion_tokens)}`,
    },
    {
      id: 'consumed',
      header: t('Net quota consumed'),
      cell: (row) => (
        <>
          {formatQuota(row.consumed)}
          {row.has_adjustment && (
            <Badge
              variant='outline'
              className='ms-1'
              title={t('Gross quota charged · {{quota}}', {
                quota: formatQuota(row.gross_consumed ?? row.consumed),
              })}
            >
              {t('Adjusted')}
            </Badge>
          )}
        </>
      ),
    },
    {
      id: 'latency',
      header: t('Latency'),
      cell: (row) => formatLatency(row.use_time_ms),
    },
  ]
  if (props.team) {
    columns.splice(1, 0, {
      id: 'seat',
      header: t('Key group'),
      cell: (row) => groupName(row),
    })
  }
  return (
    <StaticDataTable
      className='cs-table-wrap cs-usage-table overflow-x-auto'
      tableProps={{ withContainer: false }}
      columns={columns}
      data={props.rows}
      emptyContent={t('No requests match the current filters')}
    />
  )
}
