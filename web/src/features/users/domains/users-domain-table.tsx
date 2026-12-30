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
import { getRouteApi } from '@tanstack/react-router'
import type { ColumnDef, OnChangeFn, SortingState } from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ActivityTimeCell } from '@/components/activity-time-cell'
import {
  BadgeCell,
  DISABLED_ROW_DESKTOP,
  DISABLED_ROW_MOBILE,
  DataTablePage,
  useDataTable,
} from '@/components/data-table'
import { GroupBadge } from '@/components/group-badge'
import { LongText } from '@/components/long-text'
import { StatusBadge } from '@/components/status-badge'
import { TableId } from '@/components/table-id'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { getGroups } from '@/features/users/api'
import { DataTableBulkActions } from '@/features/users/components/data-table-bulk-actions'
import { UserQuotaCell } from '@/features/users/components/user-quota-cell'
import { useUsers } from '@/features/users/components/users-provider'
import {
  USER_ROLES,
  USER_STATUSES,
  USER_STATUS,
  getUserRoleOptions,
  getUserStatusOptions,
  isUserDeleted,
} from '@/features/users/constants'
import type { UserSortBy } from '@/features/users/types'
import { useMediaQuery } from '@/hooks'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { formatQuota } from '@/lib/format'
import { createServerError } from '@/lib/server-error-message'

import { UserCodingRowActions } from '../coding/user-coding-row-actions'
import { getUserDomainDirectory, getUsersWithDomains } from './api'
import { UserDomainCell } from './domain-cell'
import type { UserDomainDescriptor, UserDomainRow } from './types'
import { UserDomainDetailDrawer } from './user-domain-detail-drawer'

const route = getRouteApi('/_authenticated/users/')

const USER_SORTABLE_COLUMNS = new Set<UserSortBy>([
  'id',
  'username',
  'quota',
  'group',
  'created_at',
  'last_login_at',
])

function isDisabledUserRow(user: UserDomainRow) {
  return isUserDeleted(user as never) || user.status === USER_STATUS.DISABLED
}

export function UsersDomainTable() {
  const { t } = useTranslation()
  const directoryQuery = useQuery({
    queryKey: ['user-domain-directory'],
    queryFn: getUserDomainDirectory,
    staleTime: 60 * 1000,
  })

  const enabledDomains = useMemo<UserDomainDescriptor[]>(() => {
    if (
      directoryQuery.isError ||
      (directoryQuery.data && directoryQuery.data.length === 0)
    ) {
      // 目录接口异常时降级到内置基础域，保证用户列表本身永远可用，不整页白屏或卡死。
      return [
        {
          id: 'wallet',
          kind: 'wallet',
          name: 'Wallet (pay-as-you-go)',
          icon: 'wallet',
          order: 10,
          column_default: true,
          has_custom_panel: false,
          enabled: true,
        },
        {
          id: 'token_plan',
          kind: 'plan',
          name: 'Token Plan',
          icon: 'zap',
          order: 20,
          column_default: true,
          has_custom_panel: true,
          enabled: true,
          filters: [{ value: 'active', label: 'Active Token Plan' }],
        },
      ]
    }
    return (directoryQuery.data ?? [])
      .filter((d) => d.enabled)
      .sort((a, b) => a.order - b.order)
  }, [directoryQuery.data, directoryQuery.isError])

  if (directoryQuery.isPending) {
    return (
      <div className='text-muted-foreground py-16 text-center text-sm'>
        {t('Loading...')}
      </div>
    )
  }

  return <UsersDomainTableInner enabledDomains={enabledDomains} />
}

function UsersDomainTableInner(props: {
  enabledDomains: UserDomainDescriptor[]
}) {
  const { t } = useTranslation()
  const { refreshTrigger } = useUsers()
  const isMobile = useMediaQuery('(max-width: 640px)')

  const [sorting, setSorting] = useState<SortingState>([])
  const [domainFilters, setDomainFilters] = useState<Record<string, string>>({})
  const [drawerState, setDrawerState] = useState<{
    user: UserDomainRow
    domainId: string | null
  } | null>(null)

  const {
    globalFilter,
    onGlobalFilterChange,
    columnFilters,
    onColumnFiltersChange,
    pagination,
    onPaginationChange,
    ensurePageInRange,
  } = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPage: 1, defaultPageSize: isMobile ? 10 : 20 },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [
      { columnId: 'status', searchKey: 'status', type: 'array' },
      { columnId: 'role', searchKey: 'role', type: 'array' },
      { columnId: 'group', searchKey: 'group', type: 'array' },
    ],
  })

  const filterValue = (id: string): string => {
    const found = columnFilters.find((f) => f.id === id)?.value
    if (Array.isArray(found)) return (found[0] as string) ?? ''
    return typeof found === 'string' ? found : ''
  }
  const statusFilter = filterValue('status')
  const roleFilter = filterValue('role')
  const groupFilter = filterValue('group')
  const enabledDomains = props.enabledDomains

  const { data: groupsData } = useQuery({
    queryKey: ['groups'],
    queryFn: async () => {
      const res = await getGroups()
      if (!res.success) throw createServerError(res)
      return res
    },
    staleTime: 5 * 60 * 1000,
  })

  const sortParams = useMemo(() => {
    const activeSort = sorting[0]
    if (
      !activeSort ||
      !USER_SORTABLE_COLUMNS.has(activeSort.id as UserSortBy)
    ) {
      return {}
    }
    return {
      sort_by: activeSort.id as UserSortBy,
      sort_order: (activeSort.desc ? 'desc' : 'asc') as 'desc' | 'asc',
    }
  }, [sorting])

  const handleSortingChange: OnChangeFn<SortingState> = (updater) => {
    setSorting(updater)
    if (pagination.pageIndex > 0) {
      onPaginationChange({ ...pagination, pageIndex: 0 })
    }
  }

  const activeFilterCount = Object.values(domainFilters).filter(
    (v) => v && v !== 'all'
  ).length

  const { data, isLoading, isFetching, isError, error } = useQuery({
    queryKey: [
      'users-with-domains',
      pagination.pageIndex + 1,
      pagination.pageSize,
      globalFilter,
      statusFilter,
      roleFilter,
      groupFilter,
      domainFilters,
      sortParams,
      refreshTrigger,
    ],
    queryFn: () =>
      getUsersWithDomains({
        p: pagination.pageIndex + 1,
        page_size: pagination.pageSize,
        keyword: globalFilter || undefined,
        status: statusFilter || undefined,
        role: roleFilter || undefined,
        group: groupFilter || undefined,
        domainFilters,
        ...sortParams,
      }),
    placeholderData: (prev) => prev,
  })

  const users = useMemo<UserDomainRow[]>(() => data?.items ?? [], [data])
  let listEmptyDescription = t(
    'No users available. Try adjusting your search or filters.'
  )
  if (isError) {
    listEmptyDescription =
      error instanceof Error
        ? t(error.message, { defaultValue: error.message })
        : t('Failed to load users')
  }

  const columns = useMemo<ColumnDef<UserDomainRow>[]>(() => {
    const baseCols: ColumnDef<UserDomainRow>[] = [
      {
        id: 'select',
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllPageRowsSelected()}
            indeterminate={table.getIsSomePageRowsSelected()}
            onCheckedChange={(value) =>
              table.toggleAllPageRowsSelected(!!value)
            }
            aria-label={t('Select all')}
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(value) => row.toggleSelected(!!value)}
            aria-label={t('Select row')}
          />
        ),
        enableSorting: false,
        enableHiding: false,
        size: 40,
      },
      {
        accessorKey: 'id',
        header: t('ID'),
        cell: ({ row }) => (
          <TableId
            value={row.getValue('id') as number}
            className='w-[60px] [font-family:inherit] text-sm'
          />
        ),
        size: 80,
        meta: { mobileOrder: 10 },
      },
      {
        accessorKey: 'username',
        header: t('Username'),
        cell: ({ row }) => {
          const username = row.original.username
          const displayName = row.original.display_name
          const remark = row.original.remark
          const email = row.original.email
          return (
            <div className='flex min-w-[170px] flex-col gap-1'>
              <div className='flex items-center gap-2'>
                <LongText className='max-w-[150px] text-sm font-medium'>
                  {username}
                </LongText>
                {remark && (
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <StatusBadge
                          variant='success'
                          copyable={false}
                          className='font-normal'
                        />
                      }
                    >
                      <LongText className='max-w-[80px]'>{remark}</LongText>
                    </TooltipTrigger>
                    <TooltipContent>
                      <p className='text-xs'>{remark}</p>
                    </TooltipContent>
                  </Tooltip>
                )}
              </div>
              {displayName && displayName !== username && (
                <LongText className='text-muted-foreground max-w-[180px] text-xs'>
                  {displayName}
                </LongText>
              )}
              {email && email !== username && (
                <LongText className='text-muted-foreground max-w-[180px] text-[11px]'>
                  {email}
                </LongText>
              )}
            </div>
          )
        },
        enableHiding: false,
        size: 220,
        meta: { mobileTitle: true },
      },
      {
        accessorKey: 'status',
        header: t('Status'),
        cell: ({ row }) => {
          const user = row.original
          const statusConfig = isUserDeleted(user as never)
            ? USER_STATUSES[USER_STATUS.DELETED]
            : USER_STATUSES[user.status as keyof typeof USER_STATUSES]
          if (!statusConfig) return null
          return (
            <StatusBadge
              label={t(statusConfig.labelKey)}
              variant={
                isUserDeleted(user as never) ? 'neutral' : statusConfig.variant
              }
              copyable={false}
              className='font-normal'
            />
          )
        },
        enableSorting: false,
        size: 100,
        meta: { mobileBadge: true },
      },
    ]

    // 动态业务域列：每个启用业务域一列
    for (const d of enabledDomains) {
      const label = d.kind === 'wallet' ? t('Wallet (pay-as-you-go)') : d.name
      baseCols.push({
        id: `domain_${d.id}`,
        accessorFn: (row) => row.domain_summaries?.[d.id]?.status ?? '',
        header: label,
        cell: ({ row }) => (
          <UserDomainCell
            domain={d}
            user={row.original}
            onOpen={(u, domId) => setDrawerState({ user: u, domainId: domId })}
          />
        ),
        enableSorting: false,
        size: d.id === 'wallet' ? 155 : 215,
        meta: { label, mobileOrder: d.kind === 'wallet' ? 40 : 30 },
      })
    }

    baseCols.push(
      {
        id: 'quota',
        accessorKey: 'quota',
        header: t('Available Balance'),
        cell: ({ row }) => (
          <UserQuotaCell
            remaining={row.original.quota}
            used={row.original.used_quota}
          />
        ),
        enableSorting: true,
        size: 150,
        meta: { mobileHidden: true },
      },
      {
        accessorKey: 'group',
        header: t('User Group'),
        cell: ({ row }) => (
          <BadgeCell>
            <GroupBadge
              group={row.original.group || ''}
              className='font-normal'
            />
          </BadgeCell>
        ),
        size: 120,
        meta: { mobileOrder: 50 },
      },
      {
        accessorKey: 'role',
        header: t('Role'),
        cell: ({ row }) => {
          const roleConfig =
            USER_ROLES[row.original.role as keyof typeof USER_ROLES]
          return roleConfig ? (
            <span className='text-sm'>{t(roleConfig.labelKey)}</span>
          ) : null
        },
        enableSorting: false,
        size: 100,
        meta: { mobileHidden: true },
      },
      {
        id: 'created_at',
        accessorKey: 'created_at',
        header: t('Time'),
        cell: ({ row }) => (
          <ActivityTimeCell
            createdAt={row.original.created_at ?? 0}
            lastAt={row.original.last_login_at ?? 0}
            lastLabel={t('Last Login')}
            format='absolute'
          />
        ),
        size: 230,
        meta: { mobileHidden: true },
      },
      {
        id: 'growth_quota_30d',
        accessorKey: 'growth_quota_30d',
        header: t('30-day usage'),
        cell: ({ row }) => (
          <span className='text-sm tabular-nums'>
            {formatQuota(row.original.growth_quota_30d ?? 0)}
          </span>
        ),
        enableSorting: false,
        size: 130,
        meta: { mobileHidden: true },
      },
      {
        id: 'actions',
        header: () => t('Actions'),
        cell: ({ row }) => (
          <UserCodingRowActions
            row={row as never}
            onOpenCoding={(u) =>
              setDrawerState({ user: u as never, domainId: null })
            }
          />
        ),
        enableHiding: false,
        meta: { pinned: 'right' as const },
      }
    )
    return baseCols
  }, [t, enabledDomains])

  // 默认显示的列：按 descriptor.column_default + 最多前 2 个外部账本域（localStorage 已保存的用户选择优先），其余可在列菜单开启
  const initialVisibility = useMemo(() => {
    const vis: Record<string, boolean> = {
      quota: false,
      role: false,
      growth_quota_30d: false,
    }
    let extraLedgerShown = 0
    for (const d of enabledDomains) {
      if (d.kind === 'ledger') {
        vis[`domain_${d.id}`] = extraLedgerShown < 2
        extraLedgerShown++
      } else if (!d.column_default) {
        vis[`domain_${d.id}`] = false
      }
    }
    return vis
  }, [enabledDomains])

  const { table } = useDataTable({
    data: users,
    columns,
    enableRowSelection: true,
    columnFilters,
    globalFilter,
    pagination,
    sorting,
    initialColumnVisibility: initialVisibility,
    columnVisibilityStorageKey: 'users-domain-table-visibility-v1',
    globalFilterFn: (row, _columnId, value) => {
      const search = String(value).toLowerCase()
      return [
        row.original.username,
        row.original.display_name,
        row.original.email,
      ].some((f) =>
        String(f || '')
          .toLowerCase()
          .includes(search)
      )
    },
    onPaginationChange,
    onGlobalFilterChange,
    onColumnFiltersChange,
    onSortingChange: handleSortingChange,
    manualPagination: true,
    manualFiltering: true,
    manualSorting: true,
    totalCount: data?.total || 0,
    ensurePageInRange,
  })

  const applyFilter = (domainId: string, value: string) => {
    setDomainFilters((prev) => {
      const next = { ...prev }
      if (!value || value === 'all') delete next[domainId]
      else next[domainId] = value
      return next
    })
    if (pagination.pageIndex > 0) {
      onPaginationChange({ ...pagination, pageIndex: 0 })
    }
  }

  return (
    <>
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={isLoading}
        isFetching={isFetching}
        emptyTitle={isError ? t('Failed to load users') : t('No Users Found')}
        emptyDescription={listEmptyDescription}
        skeletonKeyPrefix='users-domain-skeleton'
        applyHeaderSize
        toolbarProps={{
          searchPlaceholder: t(
            'Filter by username, name, email, remark or ID...'
          ),
          searchDebounceMs: 500,
          filters: [
            {
              columnId: 'status',
              title: t('Status'),
              options: getUserStatusOptions(t),
              singleSelect: true,
            },
            {
              columnId: 'role',
              title: t('Role'),
              options: getUserRoleOptions(t),
              singleSelect: true,
            },
            {
              columnId: 'group',
              title: t('User Group'),
              options: (groupsData?.data ?? []).map((group) => ({
                label: group,
                value: group,
              })),
              singleSelect: true,
              translateOptionLabels: false,
            },
          ],
          hasAdditionalFilters: activeFilterCount > 0,
          onReset: () => {
            setDomainFilters({})
            if (pagination.pageIndex > 0) {
              onPaginationChange({ ...pagination, pageIndex: 0 })
            }
          },
          additionalSearch: (
            <div className='flex flex-wrap items-center gap-2'>
              {enabledDomains
                .filter((d) => d.kind !== 'ledger')
                .map((d) => (
                  <DomainFilterSelect
                    key={d.id}
                    domain={d}
                    current={domainFilters[d.id] || 'all'}
                    onChange={(val) => applyFilter(d.id, val)}
                  />
                ))}
            </div>
          ),
          expandable: (
            <div className='flex flex-wrap items-center gap-2'>
              {enabledDomains
                .filter((d) => d.kind === 'ledger')
                .map((d) => (
                  <DomainFilterSelect
                    key={d.id}
                    domain={d}
                    current={domainFilters[d.id] || 'all'}
                    onChange={(val) => applyFilter(d.id, val)}
                  />
                ))}
            </div>
          ),
          hasExpandedActiveFilters: enabledDomains.some(
            (d) => d.kind === 'ledger' && Boolean(domainFilters[d.id])
          ),
        }}
        getRowClassName={(row, { isMobile: mobile }) => {
          if (!isDisabledUserRow(row.original)) return undefined
          return mobile ? DISABLED_ROW_MOBILE : DISABLED_ROW_DESKTOP
        }}
        bulkActions={<DataTableBulkActions table={table as never} />}
      />

      <UserDomainDetailDrawer
        open={drawerState !== null}
        onOpenChange={(o) => {
          if (!o) setDrawerState(null)
        }}
        user={drawerState?.user ?? null}
        domains={enabledDomains}
        initialDomainId={drawerState?.domainId ?? null}
      />
    </>
  )
}

function DomainFilterSelect(props: {
  domain: UserDomainDescriptor
  current: string
  onChange: (val: string) => void
}) {
  const { t } = useTranslation()
  const { domain: d, current, onChange } = props
  let labelPrefix = t(d.name)
  if (d.kind === 'wallet') labelPrefix = t('Wallet (pay-as-you-go)')
  else if (d.id === 'token_plan') labelPrefix = t('Token Plan')
  const allLabel =
    d.id === 'token_plan'
      ? t('Token Plan: All users')
      : `${labelPrefix}：${t('All')}`

  let selectedLabel = allLabel
  if (current !== 'all') {
    const opt = d.filters?.find((f) => f.value === current)
    selectedLabel = opt ? t(opt.label) : current
  }

  return (
    <Select value={current} onValueChange={(v) => onChange(v ?? 'all')}>
      <SelectTrigger
        size='sm'
        className='max-w-[215px] min-w-[160px]'
        aria-label={labelPrefix}
      >
        <SelectValue placeholder={allLabel}>{selectedLabel}</SelectValue>
      </SelectTrigger>
      <SelectContent>
        <SelectItem value='all'>{allLabel}</SelectItem>
        {(d.filters ?? []).map((opt) => (
          <SelectItem key={opt.value} value={opt.value}>
            {t(opt.label)}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}
