import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { getQuotaTypeLabels } from '../constants'
import {
  CAPABILITY_LABEL,
  CAPABILITY_ORDER,
  formatContext,
} from '../lib/catalog'
import { getModelQuotaType } from '../lib/filters'
import type { PricingModel } from '../types'
import { ModalityBadge } from './modality-icon'

/** 8 列是横向空间的上限，再多就要靠横滚了。 */
const MATRIX_COLUMN_LIMIT = 8

export interface CapabilityMatrixProps {
  models: PricingModel[]
  onModelClick: (modelName: string) => void
  /** Capabilities currently filtered on; those columns are highlighted. */
  activeCapabilities?: string[]
  onToggleCapability?: (capability: string) => void
  className?: string
}

/**
 * One row per model, one column per capability.
 *
 * Columns follow a fixed order (model capabilities first, then call protocol),
 * not the frequency in the current result set. Frequency ordering put the
 * near-universal capabilities first — streaming was declared by 45 of 49 models
 * — so the most informative columns were the ones pushed off the edge.
 * Capabilities nobody declares are skipped for the same reason as before.
 */
export function CapabilityMatrix(props: CapabilityMatrixProps) {
  const { t } = useTranslation()
  const quotaTypeLabels = getQuotaTypeLabels(t)

  // 工具行没有能力可勾：让它们进矩阵只会得到一整行点，还会把表拉长。
  const rows = useMemo(
    () => props.models.filter((model) => (model.kind ?? 'model') === 'model'),
    [props.models]
  )

  const columns = useMemo(() => {
    const present = new Set<string>()
    for (const model of rows) {
      for (const capability of model.capabilities ?? []) {
        present.add(capability)
      }
    }
    return CAPABILITY_ORDER.filter((capability) =>
      present.has(capability)
    ).slice(0, MATRIX_COLUMN_LIMIT)
  }, [rows])

  if (rows.length === 0) {
    // 工具场景下矩阵没有任何可比的列：给一句解释，别留一块空白。
    return (
      <p className='text-muted-foreground rounded-xl border border-dashed px-4 py-6 text-center text-[13px]'>
        {t(
          'Tools are fixed APIs, not models — switch back to cards for prices and endpoints.'
        )}
      </p>
    )
  }

  return (
    <div
      className={cn(
        'bg-card overflow-x-auto rounded-xl border',
        props.className
      )}
    >
      <table className='w-full min-w-[860px] border-collapse text-[12.5px] tabular-nums'>
        <thead>
          <tr className='bg-muted/40'>
            <th className='text-muted-foreground sticky left-0 bg-inherit px-3 py-2 text-left text-[11px] font-medium'>
              {t('Model')}
            </th>
            <th className='text-muted-foreground px-2 py-2 text-left text-[11px] font-medium'>
              {t('Input')}
            </th>
            <th className='text-muted-foreground px-2 py-2 text-left text-[11px] font-medium'>
              {t('Output')}
            </th>
            <th className='text-muted-foreground px-2 py-2 text-right text-[11px] font-medium'>
              {t('Context')}
            </th>
            {columns.map((capability) => {
              const active = props.activeCapabilities?.includes(capability)
              return (
                <th
                  key={capability}
                  className='px-1 py-1 text-center text-[11px] font-medium whitespace-nowrap'
                >
                  {props.onToggleCapability ? (
                    <button
                      type='button'
                      aria-pressed={active}
                      onClick={() => props.onToggleCapability?.(capability)}
                      className={cn(
                        'rounded px-1.5 py-0.5 transition-colors',
                        active
                          ? 'bg-foreground text-background'
                          : 'text-muted-foreground hover:text-foreground hover:bg-muted'
                      )}
                      title={t('Filter by {{capability}}', {
                        capability: t(CAPABILITY_LABEL[capability]),
                      })}
                    >
                      {t(CAPABILITY_LABEL[capability])}
                    </button>
                  ) : (
                    <span className='text-muted-foreground'>
                      {t(CAPABILITY_LABEL[capability])}
                    </span>
                  )}
                </th>
              )
            })}
            <th className='text-muted-foreground px-2 py-2 text-left text-[11px] font-medium'>
              {t('Pricing Type')}
            </th>
            <th className='text-muted-foreground px-2 py-2 text-right text-[11px] font-medium'>
              {t('Endpoints')}
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((model) => {
            const capabilities = new Set(model.capabilities ?? [])
            const quotaType = getModelQuotaType(model)
            const endpoints = model.supported_endpoint_types ?? []
            return (
              <tr
                key={model.model_name}
                className='hover:bg-muted/30 border-t transition-colors'
              >
                <td className='bg-card sticky left-0 px-3 py-2'>
                  <button
                    type='button'
                    onClick={() => props.onModelClick(model.model_name)}
                    className='text-left'
                  >
                    <span className='block font-mono font-medium hover:underline'>
                      {model.model_name}
                    </span>
                    {model.vendor_name && (
                      <span className='text-muted-foreground block text-[11px]'>
                        {model.vendor_name}
                      </span>
                    )}
                  </button>
                </td>
                <td className='px-2 py-2'>
                  {/* 输入/输出用同一套徽标（输入浅底、输出深底）。以前输入是图标、
                      输出是文字，同一行里两套语言；文字版在窄列里还会把行撑高。
                      徽标带 title，悬停能看到「文本 / 图片」。 */}
                  {(model.input_modalities ?? []).length > 0 ? (
                    <span className='inline-flex items-center gap-1'>
                      {(model.input_modalities ?? []).map((modality) => (
                        <ModalityBadge key={modality} modality={modality} />
                      ))}
                    </span>
                  ) : (
                    <span className='text-muted-foreground/40'>—</span>
                  )}
                </td>
                <td className='px-2 py-2'>
                  {(model.output_modalities ?? []).length > 0 ? (
                    <span className='inline-flex items-center gap-1'>
                      {(model.output_modalities ?? []).map((modality) => (
                        <ModalityBadge key={modality} modality={modality} out />
                      ))}
                    </span>
                  ) : (
                    <span className='text-muted-foreground/40'>—</span>
                  )}
                </td>
                <td className='text-muted-foreground px-2 py-2 text-right'>
                  {model.context_length
                    ? formatContext(model.context_length)
                    : '—'}
                </td>
                {columns.map((capability) => {
                  const included = capabilities.has(capability)
                  return (
                    <td
                      key={capability}
                      className={cn(
                        'px-2 py-2 text-center',
                        included
                          ? 'text-foreground'
                          : 'text-muted-foreground/30'
                      )}
                    >
                      {included ? '✓' : '·'}
                    </td>
                  )
                })}
                <td className='text-muted-foreground px-2 py-2 whitespace-nowrap'>
                  {quotaType ? quotaTypeLabels[quotaType] : '—'}
                </td>
                <td className='text-muted-foreground px-2 py-2 text-right'>
                  {endpoints.length || '—'}
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
