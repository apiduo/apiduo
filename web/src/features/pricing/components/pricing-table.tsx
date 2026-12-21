/* APIDUO:legacy-unmarked:BEGIN */
import type { Row, PaginationState, Updater } from '@tanstack/react-table'
import { useState, useCallback, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

// APIDUO:plaza-pagination:BEGIN
import {
  DataTableRow,
  DataTableView,
  useDataTable,
} from '@/components/data-table'
// APIDUO:plaza-pagination:END

import { DEFAULT_PRICING_PAGE_SIZE, DEFAULT_TOKEN_UNIT } from '../constants'
import type { PricingModel, TokenUnit } from '../types'
import { usePricingColumns } from './pricing-columns'
// APIDUO:plaza-pagination:BEGIN
import { PricingPagination } from './pricing-pagination'
// APIDUO:plaza-pagination:END

export interface PricingTableProps {
  models: PricingModel[]
  isLoading?: boolean
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  onModelClick?: (modelName: string) => void
  /**
   * 1-based page. Pass it together with onPageChange to keep the table's page
   * in the URL like the card view; omit both and the table pages itself.
   */
  page?: number
  // APIDUO:plaza-pagination:BEGIN
  pageSize?: number
  onPageSizeChange?: (size: number) => void
  // APIDUO:plaza-pagination:END
  onPageChange?: (page: number) => void
}

export function PricingTable(props: PricingTableProps) {
  const { t } = useTranslation()
  const {
    models,
    isLoading = false,
    priceRate = 1,
    usdExchangeRate = 1,
    tokenUnit = DEFAULT_TOKEN_UNIT,
    showRechargePrice = false,
    selectedGroup,
    onModelClick,
  } = props

  // APIDUO:plaza-pagination:BEGIN
  const { page: controlledPage, onPageChange } = props
  const [innerPage, setInnerPage] = useState(1)
  const [innerSize, setInnerSize] = useState(DEFAULT_PRICING_PAGE_SIZE)
  const pageSize = props.pageSize ?? innerSize
  const setPageSize = props.onPageSizeChange ?? setInnerSize
  const pageCount = Math.ceil(models.length / pageSize)
  const page = Math.min(controlledPage ?? innerPage, Math.max(pageCount, 1))
  const pagination = useMemo<PaginationState>(
    () => ({
      pageIndex: Math.max(page - 1, 0),
      pageSize,
    }),
    [page, pageSize]
  )
  const setPagination = useCallback(
    (updater: Updater<PaginationState>) => {
      const next = typeof updater === 'function' ? updater(pagination) : updater
      const resized = next.pageSize !== pagination.pageSize
      if (resized) setPageSize(next.pageSize)
      const nextPage = resized ? 1 : next.pageIndex + 1
      if (onPageChange) onPageChange(nextPage)
      else setInnerPage(nextPage)
    },
    [pagination, onPageChange, setPageSize]
  )
  // APIDUO:plaza-pagination:END

  /* APIDUO:pricing-columns-memo:BEGIN */
  // Stable options object: usePricingColumns memoizes the column array on it,
  // so an inline literal would rebuild every column on each render.
  const columnsOptions = useMemo(
    () => ({
      tokenUnit,
      priceRate,
      usdExchangeRate,
      showRechargePrice,
      selectedGroup,
      onModelClick,
    }),
    [
      tokenUnit,
      priceRate,
      usdExchangeRate,
      showRechargePrice,
      selectedGroup,
      onModelClick,
    ]
  )
  const columns = usePricingColumns(columnsOptions)
  /* APIDUO:pricing-columns-memo:END */

  const { table } = useDataTable({
    data: models,
    columns,
    // APIDUO:plaza-pagination:BEGIN
    pageCount,
    autoResetPageIndex: false,
    // APIDUO:plaza-pagination:END
    pagination,
    onPaginationChange: setPagination,
    manualPagination: false,
    withFilteredRowModel: false,
    withSortedRowModel: false,
    withFacetedRowModel: false,
  })

  const handleRowClick = useCallback(
    (model: PricingModel) => {
      onModelClick?.(model.model_name)
    },
    [onModelClick]
  )

  // APIDUO:plaza:BEGIN
  // Twelve columns need more room than a 1280px viewport gives them; below
  // this width the table scrolls instead of squeezing every label into an
  // ellipsis.
  return (
    <div className='space-y-4'>
      <DataTableView
        table={table}
        isLoading={isLoading}
        emptyTitle={t('No Models Found')}
        emptyDescription={t('No models match your current filters.')}
        skeletonKeyPrefix='pricing-skeleton'
        applyHeaderSize
        containerClassName='bg-card rounded-xl shadow-xs'
        tableClassName='w-full min-w-[1120px]'
        tableContainerClassName='overflow-x-auto'
        getColumnClassName={(_columnId, kind) =>
          kind === 'header' ? 'text-muted-foreground font-medium' : undefined
        }
        renderRow={(row: Row<PricingModel>) => (
          <DataTableRow
            key={row.id}
            row={row}
            cellRenderColumns={table.options.columns}
            className='hover:bg-muted/30 cursor-pointer transition-colors'
            onClick={() => handleRowClick(row.original)}
          />
        )}
      />

      {!isLoading && models.length > 0 && (
        <PricingPagination
          page={page}
          pageSize={pageSize}
          total={models.length}
          onPageChange={(next) => table.setPageIndex(next - 1)}
          onPageSizeChange={(size) => table.setPageSize(size)}
        />
      )}
    </div>
  )
  // APIDUO:plaza:END
}
/* APIDUO:legacy-unmarked:END */
