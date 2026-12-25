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
import { Copy, Table2 } from 'lucide-react'
import { useContext, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Switch } from '@/components/ui/switch'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { cn } from '@/lib/utils'

import { CAPABILITY_LABEL, MODALITY_LABEL, formatContext } from '../lib/catalog'
import { getStandardOffer } from '../lib/model-helpers'
import type { PricingModel, TokenUnit } from '../types'
import { ModelModalityFlow } from './model-catalog-meta'
import { ModelPriceCell, type ModelPriceCellOptions } from './model-price-cell'
import { OfferDisplayContext } from './offer-display'

export interface CompareDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  models: PricingModel[]
  tokenUnit: TokenUnit
  priceOptions: ModelPriceCellOptions
  className?: string
}

type Row = {
  key: string
  label: string
  render: (model: PricingModel) => React.ReactNode
  /**
   * Text used to decide whether this row differs across the selected models.
   * The "differences only" view compares these; a row without one is kept.
   */
  compare?: (model: PricingModel) => string
  /** Render the backend numeric field so the best cell can be highlighted. */
  value?: (model: PricingModel) => number | null
  /** Which extreme counts as best; the cell is tinted, not decorated. */
  best?: 'max' | 'min'
}

/**
 * Side-by-side comparison.
 *
 * The first column is the attribute name and stays pinned while the model
 * columns scroll, because beyond three models the labels are the only thing
 * that keeps the numbers readable.
 */
export function CompareDialog(props: CompareDialogProps) {
  const { t } = useTranslation()
  const hideOfferDisplay = useContext(OfferDisplayContext)
  const { copyToClipboard } = useCopyToClipboard()
  const tableRef = useRef<HTMLTableElement>(null)
  const [differencesOnly, setDifferencesOnly] = useState(false)

  // 复制「看到的这张表」，而不是再写一份价格格式化逻辑：口径只有一个来源，
  // 不会出现「页面显示 $75、复制出来 $0.075」这种偏差。
  const copyTable = () => {
    const table = tableRef.current
    if (!table) return
    const lines: string[] = []
    for (const row of table.rows) {
      const cells = [...row.cells].map((cell) =>
        // innerText 在 jsdom 里没有实现，测试环境退回 textContent；
        // 浏览器里 innerText 更贴近「看到的文本」，优先用它。
        (cell.innerText || cell.textContent || '')
          .replaceAll(/\s+/g, ' ')
          .trim()
          .replaceAll('|', '\\|')
      )
      lines.push(`| ${cells.join(' | ')} |`)
      if (row.rowIndex === 0) {
        lines.push(`| ${cells.map(() => '---').join(' | ')} |`)
      }
    }
    void copyToClipboard(lines.join('\n'))
  }

  const rows: Row[] = [
    {
      key: 'vendor',
      label: t('Vendor'),
      render: (model) => model.vendor_name || '—',
      compare: (model) => model.vendor_name ?? '',
    },
    {
      key: 'price',
      label: t('Price'),
      render: (model) => (
        <ModelPriceCell model={model} options={props.priceOptions} />
      ),
      // 价格可能按 token / 按次 / 按表达式，无法用一个数值比高低；
      // 只比较「是否同价」，不为它评最优。
      compare: (model) => {
        if (model.price_missing) return 'missing'
        const offer = getStandardOffer(model, props.priceOptions.selectedGroup)
        // 隐藏优惠展示时用户只看得到实付价：只比较实付倍率与报价分组，
        // 不把活动名 / 来源 / 个人折扣 / 基准倍率算成「差异」。
        const offerKey = hideOfferDisplay
          ? { ratio: offer.ratio, group: offer.group ?? '' }
          : offer
        // 活动折后价会写进 effective_*：隐藏优惠展示时只比基准价，实付价由
        // 基准价 × 实付倍率（offerKey.ratio）决定，避免同价不同来源被判成差异。
        const priceKey =
          hideOfferDisplay && model.price
            ? {
                base_input: model.price.base_input,
                base_output: model.price.base_output,
              }
            : (model.price ?? null)
        return JSON.stringify(
          [
            // 展示事实：实付倍率、报价分组、胜出来源、标准价快照与各计费字段。
            offerKey,
            priceKey,
            model.quota_type,
            model.model_ratio,
            model.completion_ratio,
            model.model_price,
            model.billing_mode,
            model.billing_expr,
            model.billing_usage_schema,
            model.billing_plugin_variants,
            model.ordinary_pricing ?? false,
          ],
          (_key, value: unknown) =>
            value && typeof value === 'object' && !Array.isArray(value)
              ? Object.fromEntries(
                  Object.entries(value).sort(([a], [b]) => a.localeCompare(b))
                )
              : value
        )
      },
    },
    {
      key: 'context',
      label: t('Context'),
      render: (model) =>
        model.context_length ? formatContext(model.context_length) : '—',
      compare: (model) => String(model.context_length ?? ''),
      value: (model) => model.context_length || null,
      best: 'max',
    },
    {
      key: 'max-output',
      label: t('Max output'),
      render: (model) =>
        model.max_output_tokens ? formatContext(model.max_output_tokens) : '—',
      compare: (model) => String(model.max_output_tokens ?? ''),
      value: (model) => model.max_output_tokens || null,
      best: 'max',
    },
    {
      key: 'modality',
      label: `${t('Input')} → ${t('Output')}`,
      compare: (model) =>
        `${[...(model.input_modalities ?? [])].sort().join(',')}|${[...(model.output_modalities ?? [])].sort().join(',')}`,
      render: (model) => (
        <div className='flex flex-col gap-1'>
          <ModelModalityFlow model={model} />
          <span className='text-muted-foreground text-[11px]'>
            {(model.input_modalities ?? [])
              .map((modality) => t(MODALITY_LABEL[modality]))
              .join(' + ') || '—'}
            {' → '}
            {(model.output_modalities ?? [])
              .map((modality) => t(MODALITY_LABEL[modality]))
              .join(' + ') || '—'}
          </span>
        </div>
      ),
    },
    {
      key: 'capabilities',
      label: t('Capabilities'),
      compare: (model) => [...(model.capabilities ?? [])].sort().join(','),
      render: (model) =>
        (model.capabilities ?? []).length > 0 ? (
          <div className='flex flex-wrap gap-1'>
            {(model.capabilities ?? []).map((capability) => (
              <span
                key={capability}
                className='bg-primary/10 text-primary rounded px-1.5 py-0.5 text-[11px]'
              >
                {t(CAPABILITY_LABEL[capability])}
              </span>
            ))}
          </div>
        ) : (
          <span className='text-muted-foreground/60'>—</span>
        ),
    },
    {
      key: 'endpoints',
      label: t('Endpoints'),
      render: (model) =>
        (model.supported_endpoint_types ?? []).join(', ') || '—',
      compare: (model) =>
        [...(model.supported_endpoint_types ?? [])].sort().join(','),
    },
    {
      key: 'groups',
      label: t('Groups'),
      render: (model) => (model.enable_groups ?? []).join(', ') || '—',
      compare: (model) => [...(model.enable_groups ?? [])].sort().join(','),
    },
    {
      key: 'release',
      label: t('Released'),
      render: (model) => model.release_date || '—',
      compare: (model) => model.release_date ?? '',
      value: (model) => {
        if (!model.release_date) return null
        const parsed = Date.parse(model.release_date)
        return Number.isNaN(parsed) ? null : parsed
      },
      best: 'max',
    },
  ]

  // "Best" is computed over the columns on screen, not the catalog: a green
  // cell answers "which of these two should I pick", which is the question the
  // dialog exists for. Rows whose values are all equal are dropped in the
  // differences view so the eye lands on the decision.
  const bestByRow = new Map<string, number>()
  for (const row of rows) {
    if (!row.best || !row.value) continue
    const values = props.models
      .map((model) => row.value?.(model))
      .filter((value): value is number => typeof value === 'number')
    if (values.length < 2) continue
    bestByRow.set(
      row.key,
      row.best === 'max' ? Math.max(...values) : Math.min(...values)
    )
  }
  const visibleRows = differencesOnly
    ? rows.filter((row) => {
        if (!row.compare) return true
        return (
          new Set(props.models.map((model) => row.compare?.(model))).size > 1
        )
      })
    : rows

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='max-h-[86vh] overflow-hidden p-0 sm:max-w-[min(96vw,1100px)]'>
        <DialogHeader className='border-b px-4 pt-4 pb-3'>
          <div className='flex items-start justify-between gap-3 pr-8'>
            <div className='flex min-w-0 flex-col gap-2'>
              <DialogTitle>{t('Compare models')}</DialogTitle>
              <DialogDescription>
                {t('{{count}} models side by side', {
                  count: props.models.length,
                })}
              </DialogDescription>
            </div>
            <div className='flex shrink-0 items-center gap-1'>
              <Button
                type='button'
                variant='ghost'
                size='sm'
                className='h-7 gap-1 px-2 text-xs'
                onClick={() => void copyToClipboard(window.location.href)}
                aria-label={t('Copy link')}
                title={t('Copy link to this view')}
              >
                <Copy aria-hidden className='size-3.5' />
                <span className='hidden sm:inline'>{t('Copy link')}</span>
              </Button>
              <Button
                type='button'
                variant='ghost'
                size='sm'
                className='h-7 gap-1 px-2 text-xs'
                onClick={copyTable}
                aria-label={t('Copy table')}
                title={t('Copy table')}
              >
                <Table2 aria-hidden className='size-3.5' />
                <span className='hidden sm:inline'>{t('Copy table')}</span>
              </Button>
            </div>
          </div>
        </DialogHeader>

        <div className='max-h-[calc(86vh-84px)] overflow-auto'>
          <div className='bg-popover flex items-center justify-end border-b px-3 py-1.5'>
            <label className='text-muted-foreground flex items-center gap-1.5 text-[11.5px]'>
              <Switch
                checked={differencesOnly}
                onCheckedChange={setDifferencesOnly}
              />
              {t('Differences only')}
            </label>
          </div>
          <table
            ref={tableRef}
            className='w-full min-w-[720px] border-collapse text-[12.5px]'
          >
            <thead>
              <tr>
                <th className='bg-popover text-muted-foreground sticky left-0 z-10 border-b px-3 py-2 text-left text-[11px] font-medium'>
                  {t('Attribute')}
                </th>
                {props.models.map((model) => (
                  <th
                    key={model.model_name}
                    className='border-b px-3 py-2 text-left align-bottom'
                  >
                    <span className='block font-mono text-[12.5px] font-semibold break-all'>
                      {model.model_name}
                    </span>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {visibleRows.map((row) => {
                const best = bestByRow.get(row.key)
                return (
                  <tr key={row.key} className='border-b last:border-b-0'>
                    <th className='bg-popover text-muted-foreground sticky left-0 z-10 px-3 py-2 text-left text-[11.5px] font-normal whitespace-nowrap'>
                      {row.label}
                    </th>
                    {props.models.map((model) => {
                      const value = row.value?.(model)
                      const isBest =
                        best != null && value != null && value === best
                      return (
                        <td
                          key={model.model_name}
                          className={cn(
                            'px-3 py-2 align-top break-words',
                            isBest &&
                              'text-emerald-600 font-medium dark:text-emerald-400'
                          )}
                        >
                          {row.render(model)}
                        </td>
                      )
                    })}
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      </DialogContent>
    </Dialog>
  )
}
