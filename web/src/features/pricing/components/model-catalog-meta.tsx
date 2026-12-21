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
import { ArrowRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { CAPABILITY_LABEL, MODALITY_LABEL, formatContext } from '../lib/catalog'
import type { PricingModel } from '../types'
import { ModalityBadge } from './modality-icon'

type ModelCatalogMetaProps = {
  model: PricingModel
  className?: string
  /** Capability chips shown before collapsing into +N. */
  maxCapabilities?: number
}

/**
 * Input → output as a pair of small glyphs, with the readable names in the
 * title attribute.
 *
 * Outputs are inverted: at 13px a filled square is the only thing that keeps
 * "what goes in" and "what comes out" apart when both are text.
 */
export function ModelModalityFlow(props: {
  model: PricingModel
  className?: string
}) {
  const { t } = useTranslation()
  const inputs = props.model.input_modalities ?? []
  const outputs = props.model.output_modalities ?? []
  if (inputs.length === 0 && outputs.length === 0) return null

  return (
    <span
      className={cn('inline-flex items-center gap-0.5', props.className)}
      title={`${t('Input')}: ${inputs
        .map((modality) => t(MODALITY_LABEL[modality]))
        .join(', ')} · ${t('Output')}: ${outputs
        .map((modality) => t(MODALITY_LABEL[modality]))
        .join(', ')}`}
    >
      {inputs.map((modality) => (
        <ModalityBadge key={`in-${modality}`} modality={modality} />
      ))}
      <ArrowRight
        className='text-muted-foreground/50 mx-0.5 size-3'
        aria-hidden
      />
      {outputs.map((modality) => (
        <ModalityBadge key={`out-${modality}`} modality={modality} out />
      ))}
    </span>
  )
}

/**
 * Capability chips. Renders nothing when none are declared, so the card keeps
 * its old density on a deployment whose metadata table is still empty.
 */
export function ModelCapabilityChips(props: ModelCatalogMetaProps) {
  const { t } = useTranslation()
  const capabilities = props.model.capabilities ?? []
  if (capabilities.length === 0) return null

  const limit = props.maxCapabilities ?? 4
  const shown = capabilities.slice(0, limit)
  const hidden = capabilities.length - shown.length

  return (
    <div
      className={cn('flex flex-wrap gap-1', props.className)}
      role='group'
      aria-label={t('Capabilities')}
    >
      {shown.map((capability) => (
        <span
          key={capability}
          // 中性胶囊：能力是规格，不是状态。20 张卡片各挂 4 个蓝标签会把
          // 颜色的注意力从「价格变动 / NEW」这些真正的状态上抢走。
          className='bg-muted/70 text-muted-foreground ring-border/60 rounded-md px-1.5 py-0.5 text-[11px] ring-1'
        >
          {t(CAPABILITY_LABEL[capability])}
        </span>
      ))}
      {hidden > 0 && (
        <span
          className='text-muted-foreground/70 border-border/70 rounded border border-dashed px-1.5 py-0.5 text-[11px]'
          title={capabilities
            .slice(limit)
            .map((capability) => t(CAPABILITY_LABEL[capability]))
            .join(', ')}
        >
          +{hidden}
        </span>
      )}
    </div>
  )
}

/** Context window in the compact form the catalog uses ("131K"). */
export function ModelContextLabel(props: {
  model: PricingModel
  className?: string
}) {
  const { t } = useTranslation()
  const context = props.model.context_length ?? 0
  if (context === 0) return null
  return (
    <span
      className={cn('tabular-nums', props.className)}
      title={`${context} tokens`}
    >
      {formatContext(context)} {t('Context')}
    </span>
  )
}

/**
 * The whole metadata block stacked. The plaza card composes the three pieces
 * itself so modality can sit in the title row and capabilities under the
 * description; this stays for callers that want one block.
 */
export function ModelCatalogMeta(props: ModelCatalogMetaProps) {
  const { t } = useTranslation()
  const inputs = props.model.input_modalities ?? []
  const outputs = props.model.output_modalities ?? []
  const capabilities = props.model.capabilities ?? []
  const context = props.model.context_length ?? 0
  const maxOutput = props.model.max_output_tokens ?? 0

  if (
    inputs.length === 0 &&
    outputs.length === 0 &&
    capabilities.length === 0 &&
    context === 0 &&
    maxOutput === 0
  ) {
    return null
  }

  return (
    <div className={cn('flex flex-col gap-2', props.className)}>
      {(inputs.length > 0 || outputs.length > 0 || context > 0) && (
        <div className='text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1 text-xs'>
          <ModelModalityFlow model={props.model} />
          <ModelContextLabel model={props.model} />
          {maxOutput > 0 && (
            <span title={`${maxOutput} tokens`}>
              {formatContext(maxOutput)} {t('Output')}
            </span>
          )}
        </div>
      )}
      <ModelCapabilityChips
        model={props.model}
        maxCapabilities={props.maxCapabilities}
      />
    </div>
  )
}
