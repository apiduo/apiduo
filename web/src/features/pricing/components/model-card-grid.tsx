/* APIDUO:legacy-unmarked:BEGIN */
import { useQuery } from '@tanstack/react-query'
import { ChevronLeft, ChevronRight } from 'lucide-react'
// APIDUO:plaza:BEGIN
import { memo, useEffect, useMemo, useState } from 'react'
// APIDUO:plaza:END
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { getPerfMetricsSummary } from '@/features/performance-metrics/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { DEFAULT_PRICING_PAGE_SIZE, DEFAULT_TOKEN_UNIT } from '../constants'
import type { PricingModel, TokenUnit } from '../types'
import { ModelCard } from './model-card'
import type { ModelPerfBadgeData } from './model-perf-badge'
// APIDUO:plaza:BEGIN
import { cardGrid } from './plaza-layout'
// APIDUO:plaza:END

export interface ModelCardGridProps {
  models: PricingModel[]
  onModelClick: (modelName: string) => void
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  // APIDUO:plaza:BEGIN
  compareSelected?: string[]
  onToggleCompare?: (modelName: string) => void
  /** 当前列表筛选与排序的规范查询串（含前导 ?），用于卡片 href。 */
  listQuery?: string
  /** 页码由 URL 驱动；不给就是第 1 页。 */
  page?: number
  onPageChange?: (page: number) => void
  onOpenApi?: (modelName: string) => void
  // APIDUO:plaza:END
}

export const ModelCardGrid = memo(function ModelCardGrid(
  props: ModelCardGridProps
) {
  const { t } = useTranslation()
  const pageSize = DEFAULT_PRICING_PAGE_SIZE
  const tokenUnit = props.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const totalPages = Math.max(1, Math.ceil(props.models.length / pageSize))
  // APIDUO:plaza:BEGIN
  // 页码是受控的：来自地址栏，翻页写回 URL，分享出去的链接才是同一页。
  const currentPage = Math.min(Math.max(1, props.page ?? 1), totalPages)
  // APIDUO:plaza:END

  const pagedModels = useMemo(() => {
    const start = (currentPage - 1) * pageSize
    return props.models.slice(start, start + pageSize)
  }, [currentPage, pageSize, props.models])
  // The catalog arrives in stages (prices first, usage second), so the first
  // page can be assembled twice with a slightly different membership. Keying
  // the query on that membership fired two identical 900ms summaries; wait for
  // the list to settle instead.
  const modelSignature = pagedModels
    .map((model) => model.model_name || '')
    .join(',')
  const [requestedSignature, setRequestedSignature] = useState('')
  useEffect(() => {
    const timer = window.setTimeout(
      () => setRequestedSignature(modelSignature),
      250
    )
    return () => window.clearTimeout(timer)
  }, [modelSignature])
  const requestedModels = useMemo(
    () => (requestedSignature ? requestedSignature.split(',') : []),
    [requestedSignature]
  )
  const perfQuery = useQuery({
    queryKey: ['perf-metrics-summary', 24, requestedModels],
    queryFn: async () =>
      requireServerSuccess(await getPerfMetricsSummary(24, requestedModels)),
    enabled: requestedModels.length > 0,
    staleTime: 60 * 1000,
    retry: false,
    // APIDUO:plaza:BEGIN
    meta: { errorPage: false, errorToast: false },
    // APIDUO:plaza:END
  })

  const perfMap = useMemo(() => {
    const map = new Map<string, ModelPerfBadgeData>()
    for (const model of perfQuery.data?.data?.models ?? []) {
      map.set(model.model_name, {
        ...model,
        window_start: perfQuery.data?.data.window_start,
        window_end: perfQuery.data?.data.window_end,
      })
    }
    for (const [name, series] of Object.entries(
      perfQuery.data?.data?.recent_success_series ?? {}
    )) {
      map.set(name, {
        avg_latency_ms: Number.NaN,
        avg_tps: Number.NaN,
        success_rate: Number.NaN,
        ...map.get(name),
        recent_success_series: series,
      })
    }
    return map
  }, [perfQuery.data])

  if (props.models.length === 0) {
    return null
  }

  // APIDUO:plaza:BEGIN
  const compareSelected = new Set(props.compareSelected ?? [])
  // Cap the minimum track width at the container width for narrow phones.
  return (
    <div className='flex flex-col gap-4 sm:gap-5'>
      <div className={cardGrid}>
        {pagedModels.map((model) => (
          <ModelCard
            key={model.id ?? model.model_name}
            model={model}
            tokenUnit={tokenUnit}
            priceRate={props.priceRate}
            usdExchangeRate={props.usdExchangeRate}
            showRechargePrice={props.showRechargePrice}
            selectedGroup={props.selectedGroup}
            perf={
              perfQuery.isError
                ? undefined
                : perfMap.get(model.model_name || '')
            }
            onClick={props.onModelClick}
            onOpenApi={props.onOpenApi}
            listQuery={props.listQuery}
            compareSelected={compareSelected.has(model.model_name || '')}
            onToggleCompare={props.onToggleCompare}
          />
        ))}
      </div>

      {totalPages > 1 && (
        <div className='text-muted-foreground bg-card flex flex-wrap items-center justify-between gap-2 rounded-xl border px-3 py-2.5 text-sm sm:px-4'>
          <p className='text-muted-foreground'>
            {t('Page {{current}} of {{total}}', {
              current: currentPage,
              total: totalPages,
            })}
          </p>
          <div className='flex items-center gap-2'>
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => props.onPageChange?.(Math.max(1, currentPage - 1))}
              disabled={currentPage <= 1}
              className='gap-1.5'
            >
              <ChevronLeft className='size-4' />
              {t('Previous page')}
            </Button>
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() =>
                props.onPageChange?.(Math.min(totalPages, currentPage + 1))
              }
              disabled={currentPage >= totalPages}
              className='gap-1.5'
            >
              {t('Next page')}
              <ChevronRight className='size-4' />
            </Button>
          </div>
        </div>
      )}
    </div>
  )
  // APIDUO:plaza:END
})
/* APIDUO:legacy-unmarked:END */
