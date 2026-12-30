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
import type { User, UserSortBy } from '@/features/users/types'
import { useMediaQuery } from '@/hooks'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { formatQuota } from '@/lib/format'
import { createServerError } from '@/lib/server-error-message'

import { getUsersWithCoding } from './api'
import type { UserCodingFilter, UserCodingSummary } from './types'
import { UserCodingCell, UserWalletCodingCell } from './user-coding-cell'
import { UserCodingDetailDrawer } from './user-coding-detail-drawer'
import { UserCodingRowActions } from './user-coding-row-actions'

const route = getRouteApi('/_authenticated/users/')

type CodingUserRow = User & { coding?: UserCodingSummary | null }

const USER_SORTABLE_COLUMNS = new Set<UserSortBy>([
  'id',
  'username',
  'quota',
  'group',
  'created_at',
  'last_login_at',
])

const CODING_FILTERS: UserCodingFilter[] = [
  'active',
  'exhausted',
  'window_high',
  'expired_only',
  'none',
  'never',
]

function codingFilterLabelKey(v: UserCodingFilter): string {
  switch (v) {
    case 'active':
      return 'Active Token Plan'
    case 'exhausted':
      return 'Plan quota exhausted'
    case 'window_high':
      return 'Window usage ≥ 80%'
    case 'expired_only':
      return 'Expired plans only (churn risk)'
    case 'none':
      return 'No active plan (all)'
    case 'never':
      return 'Never subscribed (pay-as-you-go only)'
    default:
      return 'Token Plan status'
  }
}

function isDisabledUserRow(user: CodingUserRow) {
  return isUserDeleted(user) || user.status === USER_STATUS.DISABLED
}

export function UsersCodingTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useUsers()
  const queryClient = useQueryClient()
  const isMobile = useMediaQuery('(max-width: 640px)')
  const [sorting, setSorting] = useState<SortingState>([])
  const [drawerUser, setDrawerUser] = useState<CodingUserRow | null>(null)
  const [codingStatusFilter, setCodingStatusFilter] =
    useState<UserCodingFilter>('')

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

  const { data, isLoading, isFetching } = useQuery({
    queryKey: [
      'users-with-coding',
      pagination.pageIndex + 1,
      pagination.pageSize,
      globalFilter,
      statusFilter,
      roleFilter,
      groupFilter,
      codingStatusFilter,
      sortParams,
      refreshTrigger,
    ],
    queryFn: () =>
      getUsersWithCoding({
        p: pagination.pageIndex + 1,
        page_size: pagination.pageSize,
        keyword: globalFilter || undefined,
        status: statusFilter || undefined,
        role: roleFilter || undefined,
        group: groupFilter || undefined,
        coding_status: codingStatusFilter || undefined,
        ...sortParams,
      }),
    placeholderData: (prev) => prev,
  })

  const users = useMemo<CodingUserRow[]>(
    () => (data?.items ?? []) as CodingUserRow[],
    [data]
  )

  const columns = useMemo<ColumnDef<CodingUserRow>[]>(
    () => [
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
            className='translate-y-[2px]'
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(value) => row.toggleSelected(!!value)}
            aria-label={t('Select row')}
            className='translate-y-[2px]'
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
          const username = row.getValue('username') as string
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
          const statusConfig = isUserDeleted(user)
            ? USER_STATUSES[USER_STATUS.DELETED]
            : USER_STATUSES[user.status as keyof typeof USER_STATUSES]
          if (!statusConfig) return null
          return (
            <Tooltip>
              <TooltipTrigger render={<div className='-ml-1.5 cursor-help' />}>
                <StatusBadge
                  label={t(statusConfig.labelKey)}
                  variant={
                    isUserDeleted(user) ? 'neutral' : statusConfig.variant
                  }
                  copyable={false}
                  className='font-normal'
                />
              </TooltipTrigger>
              <TooltipContent>
                <p className='text-xs'>
                  {t('Requests:')} {user.request_count.toLocaleString()}
                </p>
              </TooltipContent>
            </Tooltip>
          )
        },
        filterFn: (row, id, value) => value.includes(String(row.getValue(id))),
        enableSorting: false,
        size: 100,
        meta: { mobileBadge: true },
      },
      {
        id: 'coding_plan',
        header: t('Token Plan'),
        cell: ({ row }) => (
          <UserCodingCell
            user={row.original}
            onOpen={(u) => setDrawerUser(u as CodingUserRow)}
          />
        ),
        enableSorting: false,
        size: 260,
        meta: { mobileOrder: 30 },
      },
      {
        id: 'wallet_balance',
        header: t('Wallet (pay-as-you-go)'),
        cell: ({ row }) => (
          <UserWalletCodingCell
            user={row.original}
            onOpen={(u) => setDrawerUser(u as CodingUserRow)}
          />
        ),
        enableSorting: true,
        size: 160,
        meta: { mobileOrder: 40 },
      },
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
              group={row.getValue('group') as string}
              className='font-normal'
            />
          </BadgeCell>
        ),
        filterFn: (row, id, value) =>
          String(row.getValue(id) ?? '')
            .toLowerCase()
            .includes(String(value).toLowerCase()),
        size: 120,
        meta: { mobileOrder: 50 },
      },
      {
        accessorKey: 'role',
        header: t('Role'),
        cell: ({ row }) => {
          const roleValue = row.getValue('role') as number
          const roleConfig = USER_ROLES[roleValue as keyof typeof USER_ROLES]
          return roleConfig ? (
            <span className='text-sm'>{t(roleConfig.labelKey)}</span>
          ) : null
        },
        filterFn: (row, id, value) => value.includes(String(row.getValue(id))),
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
        id: 'invite_info',
        header: t('Invite Info'),
        cell: ({ row }) => {
          const u = row.original
          const affCount = u.aff_count || 0
          const affHistoryQuota = u.aff_history_quota || 0
          const inviterId = u.inviter_id || 0
          if (affCount === 0 && affHistoryQuota === 0 && inviterId === 0) {
            return <span className='text-muted-foreground text-sm'>—</span>
          }
          return (
            <div className='text-muted-foreground space-y-1 text-xs'>
              {(affCount > 0 || affHistoryQuota !== 0) && (
                <div>
                  {t('Invited {{count}} users', { count: affCount })} ·{' '}
                  {formatQuota(affHistoryQuota)}
                </div>
              )}
              {inviterId > 0 && (
                <div>{t('Inviter ID: {{id}}', { id: inviterId })}</div>
              )}
            </div>
          )
        },
        enableSorting: false,
        size: 210,
        meta: { mobileHidden: true },
      },
      {
        id: 'actions',
        header: () => t('Actions'),
        cell: ({ row }) => (
          <UserCodingRowActions
            row={row}
            onOpenCoding={(u) => setDrawerUser(u as CodingUserRow)}
          />
        ),
        enableHiding: false,
        meta: { pinned: 'right' as const },
      },
    ],
    [t]
  )

  const { table } = useDataTable({
    data: users,
    columns,
    enableRowSelection: true,
    columnFilters,
    globalFilter,
    pagination,
    sorting,
    initialColumnVisibility: {
      quota: false,
      role: false,
      invite_info: false,
      growth_quota_30d: false,
    },
    columnVisibilityStorageKey: 'users-coding-table-visibility-v1',
    globalFilterFn: (row, _columnId, filterValue) => {
      const searchValue = String(filterValue).toLowerCase()
      const fields = [
        row.original.username,
        row.original.display_name,
        row.original.email,
      ]
      return fields.some((field) =>
        String(field || '')
          .toLowerCase()
          .includes(searchValue)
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

  return (
    <>
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={isLoading}
        isFetching={isFetching}
        emptyTitle={t('No Users Found')}
        emptyDescription={t(
          'No users available. Try adjusting your search or filters.'
        )}
        skeletonKeyPrefix='users-coding-skeleton'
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
          hasAdditionalFilters: codingStatusFilter !== '',
          onReset: () => {
            setCodingStatusFilter('')
            if (pagination.pageIndex > 0) {
              onPaginationChange({ ...pagination, pageIndex: 0 })
            }
          },
          additionalSearch: (
            <Select
              value={codingStatusFilter || 'all'}
              onValueChange={(value) => {
                setCodingStatusFilter(
                  value === 'all' ? '' : (value as UserCodingFilter)
                )
                if (pagination.pageIndex > 0) {
                  onPaginationChange({ ...pagination, pageIndex: 0 })
                }
              }}
            >
              <SelectTrigger
                size='sm'
                className='min-w-[180px]'
                aria-label={t('Token Plan status')}
              >
                <SelectValue placeholder={t('Token Plan status')}>
                  {codingStatusFilter
                    ? t(codingFilterLabelKey(codingStatusFilter))
                    : t('Token Plan: All users')}
                </SelectValue>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>
                  {t('Token Plan: All users')}
                </SelectItem>
                {CODING_FILTERS.map((f) => (
                  <SelectItem key={f} value={f}>
                    {t(codingFilterLabelKey(f))}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          ),
        }}
        getRowClassName={(row, { isMobile: mobile }) => {
          if (!isDisabledUserRow(row.original)) return undefined
          return mobile ? DISABLED_ROW_MOBILE : DISABLED_ROW_DESKTOP
        }}
        bulkActions={<DataTableBulkActions table={table} />}
      />

      <UserCodingDetailDrawer
        open={drawerUser !== null}
        onOpenChange={(open) => {
          if (!open) setDrawerUser(null)
        }}
        user={
          drawerUser
            ? {
                id: drawerUser.id,
                username: drawerUser.username,
                display_name: drawerUser.display_name,
              }
            : null
        }
        onDataChanged={() => {
          void queryClient.invalidateQueries({
            queryKey: ['users-with-coding'],
          })
        }}
      />
    </>
  )
}
