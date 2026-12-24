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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { ColumnDef } from '@tanstack/react-table'
import { Activity, RefreshCw, ScanSearch, Tags } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  DataTablePagination,
  DataTableView,
  useDataTable,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import { useLifecycleScan } from '../hooks/use-lifecycle-scan'
import {
  lifecycleCounts,
  matchesLifecycle,
  type LifecycleFilter,
  type LifecycleModel,
} from '../lib/lifecycle'
import {
  getLifecycleModels,
  lifecycleKeys,
  refreshLifecycle,
  updateLifecycle,
  type LifecycleAction,
} from '../lifecycle-api'
import { ModelPromotions } from './model-promotions'

export function ModelLifecycleAdmin() {
  const { t } = useTranslation()
  return (
    <Tabs
      defaultValue='models'
      className='h-full min-w-0 gap-4 overflow-y-auto pb-4'
    >
      <TabsList
        variant='line'
        className='max-w-full shrink-0 flex-wrap group-data-horizontal/tabs:h-auto'
      >
        <TabsTrigger value='models'>
          <Activity />
          {t('Model status')}
        </TabsTrigger>
        <TabsTrigger value='promotions'>
          <Tags />
          {t('Promotions')}
        </TabsTrigger>
      </TabsList>
      <TabsContent value='models'>
        <LifecycleTable />
      </TabsContent>
      <TabsContent value='promotions'>
        <ModelPromotions />
      </TabsContent>
    </Tabs>
  )
}

function LifecycleTable() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const query = useQuery({
    queryKey: lifecycleKeys.models,
    queryFn: getLifecycleModels,
  })
  const scan = useLifecycleScan()
  const [filter, setFilter] = useState<LifecycleFilter>('all')
  const [search, setSearch] = useState('')
  const [confirm, setConfirm] = useState<LifecycleAction | null>(null)
  const action = useMutation({
    mutationFn: updateLifecycle,
    onError: (error) => handleServerError(error),
    onSuccess: async () => {
      setConfirm(null)
      toast.success(t('Operation successful'))
      await refreshLifecycle(client)
    },
  })
  const busy = action.isPending || scan.pending || query.isFetching
  const counts = useMemo(
    () => query.data && lifecycleCounts(query.data),
    [query.data]
  )
  const rows = useMemo(() => {
    const term = search.trim().toLowerCase()
    return (query.data?.models ?? []).filter(
      (row) =>
        matchesLifecycle(row, filter) &&
        row.model_name.toLowerCase().includes(term)
    )
  }, [filter, search, query.data])
  const filters = [
    ['all', t('All')],
    ['attention', t('Needs attention')],
    ['new', t('New')],
    ['warnings', t('Retirement notices')],
    ['warn', t('Manual notice')],
    ['urgent', t('Urgent')],
    ['auto', t('Automatic notice')],
    ['recommend_retire', t('Recommended for retirement')],
    ['retired', t('Off sale')],
    ['pending', t('Pending release')],
    ['protected', t('Protected')],
    ['sale', t('On the market')],
  ] as const
  const columns: ColumnDef<LifecycleModel>[] = [
    {
      accessorKey: 'model_name',
      header: t('Model name'),
      cell: ({ row }) => (
        <span className='block max-w-72 font-mono break-all whitespace-normal'>
          {row.original.model_name}
        </span>
      ),
    },
    {
      id: 'status',
      header: t('Status'),
      cell: ({ row }) => <LifecycleStatus model={row.original} />,
    },
    {
      id: 'last_used',
      header: t('Last successful call'),
      cell: ({ row }) =>
        row.original.last_used_at
          ? formatTimestampToDate(row.original.last_used_at)
          : t('Never used'),
    },
    {
      id: 'dates',
      header: t('Listing date / retirement date'),
      cell: ({ row }) => {
        const model = row.original
        const deadline = model.lifecycle.effective_sunset_at
        const sunset =
          model.sunset_date ||
          (deadline ? formatTimestampToDate(deadline) : '—')
        return (
          <div>
            {model.listed_at ? formatTimestampToDate(model.listed_at) : '—'}
            <div className='text-muted-foreground'>{sunset}</div>
          </div>
        )
      },
    },
    {
      id: 'protection',
      header: t('Protection'),
      cell: ({ row }) => {
        const model = row.original
        if (!model.auto_retire_pinned && !model.protected) return '—'
        return (
          <div className='flex gap-1'>
            {model.auto_retire_pinned && (
              <Badge variant='secondary'>{t('Pinned')}</Badge>
            )}
            {model.protected && (
              <Badge variant='outline'>{t('Protected')}</Badge>
            )}
          </div>
        )
      },
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: ({ row }) => {
        const model = row.original
        const name = model.model_name
        const state = model.lifecycle.state
        const pinned = model.auto_retire_pinned
        return (
          <div className='flex gap-1'>
            {state !== 'retired' && state !== 'pending' && (
              <Button
                size='sm'
                variant={model.recommend_retire ? 'destructive' : 'outline'}
                disabled={busy}
                onClick={() =>
                  setConfirm({ action: 'retire', model_name: name })
                }
              >
                {t('Confirm retirement')}
              </Button>
            )}
            <Button
              size='sm'
              variant={model.recommend_retire ? 'outline' : 'ghost'}
              disabled={busy}
              onClick={() =>
                action.mutate({
                  action: pinned ? 'unpin' : 'pin',
                  model_name: name,
                })
              }
            >
              {pinned ? t('Unpin') : t('Pin to protect')}
            </Button>
            {(state === 'retired' || state === 'auto' || model.sunset_date) && (
              <Button
                size='sm'
                variant='outline'
                disabled={busy}
                onClick={() =>
                  setConfirm({ action: 'restore', model_name: name })
                }
              >
                {t('Restore listing')}
              </Button>
            )}
          </div>
        )
      },
    },
  ]
  const { table } = useDataTable({
    data: rows,
    columns,
    getRowId: (row) => row.model_name,
    initialPagination: { pageIndex: 0, pageSize: 20 },
    enableRowSelection: false,
  })
  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        description={query.error.message}
        onRetry={() => void query.refetch()}
      />
    )
  }
  const retiring = confirm?.action === 'retire'
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <Input
          type='search'
          className='sm:max-w-xs'
          aria-label={t('Filter by model name...')}
          placeholder={t('Filter by model name...')}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <div className='flex flex-wrap gap-2'>
          <Button
            size='sm'
            disabled={busy}
            variant='outline'
            onClick={() => void query.refetch()}
          >
            <RefreshCw />
            {t('Refresh')}
          </Button>
          <Button size='sm' disabled={busy} onClick={scan.run}>
            <ScanSearch />
            {scan.pending ? t('Scanning...') : t('Scan now')}
          </Button>
        </div>
      </div>
      <div
        role='group'
        aria-label={t('Status')}
        className='flex flex-wrap gap-1.5'
      >
        {filters.map(([value, label]) => (
          <Button
            key={value}
            size='sm'
            className='rounded-full'
            aria-label={`${label} ${formatNumber(counts?.[value], locale)}`}
            aria-pressed={filter === value}
            variant={filter === value ? 'default' : 'outline'}
            onClick={() => setFilter(value)}
          >
            {label}
            <span className='tabular-nums opacity-75'>
              {formatNumber(counts?.[value], locale)}
            </span>
          </Button>
        ))}
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Needs attention includes all retirement notices and recommendations.'
        )}
      </p>
      <DataTableView
        table={table}
        emptyTitle={t('No Models Found')}
        getRowClassName={(row) =>
          row.original.recommend_retire
            ? 'bg-amber-500/10 hover:bg-amber-500/15'
            : undefined
        }
      />
      {table.getPageCount() > 1 && (
        <DataTablePagination table={table} compact />
      )}
      {confirm && (
        <ConfirmDialog
          open
          destructive={retiring}
          isLoading={action.isPending}
          title={retiring ? t('Confirm retirement') : t('Restore listing')}
          desc={
            retiring
              ? t('Retire {{name}} at the end of today (server time)?', {
                  name: confirm.model_name,
                })
              : t(
                  'Clear the retirement date for {{name}} and reset last use to now?',
                  { name: confirm.model_name }
                )
          }
          onOpenChange={(open) => {
            if (!open && !action.isPending) setConfirm(null)
          }}
          handleConfirm={() => action.mutate(confirm)}
        />
      )}
    </div>
  )
}

function LifecycleStatus(props: { model: LifecycleModel }) {
  const { t } = useTranslation()
  const { state, days_left: days } = props.model.lifecycle
  const status = {
    new: [
      'indigo',
      t('NEW · New model'),
      'bg-indigo-500/10 text-indigo-800 dark:text-indigo-200',
    ],
    pending: ['neutral', t('Pending release')],
    sale: ['success', t('On the market')],
    retired: ['neutral', t('Off sale')],
    warn: [
      'amber',
      t('Retiring soon · {{days}} days left', { days }),
      'bg-amber-500/10 text-amber-900 dark:text-amber-200',
    ],
    urgent: [
      'danger',
      t('Retiring soon · only {{days}} days left', { days }),
      'bg-rose-500/10 text-rose-800 dark:text-rose-200',
    ],
    auto: [
      'blue',
      t('Automatic retirement · {{days}} days left', { days }),
      'bg-slate-500/10 text-slate-800 dark:text-slate-200',
    ],
  } as const
  const [variant, label, tone] = status[state]
  return (
    <div className='flex flex-col items-start gap-1'>
      {props.model.recommend_retire && (
        <Badge variant='warning'>{t('Recommended for retirement')}</Badge>
      )}
      <StatusBadge
        className={tone}
        variant={variant}
        label={label}
        copyable={false}
      />
    </div>
  )
}
