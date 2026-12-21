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
import { Link } from '@tanstack/react-router'
import { ArrowRight } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { readPricingFilterQuery } from '../hooks/use-filters'
import { CAPABILITY_LABEL, formatContext } from '../lib/catalog'
import type { PricingModel } from '../types'

/** Four is a row on a laptop and a single column on a phone. */
const MAX_SIMILAR = 4

/**
 * Score: same vendor first, then shared capabilities, then a comparable
 * context window. The weights are deliberately blunt — the block answers
 * "what else could I use for this job", and a vendor's own family is the
 * answer most of the time.
 */
function similarity(candidate: PricingModel, current: PricingModel): number {
  if (candidate.model_name === current.model_name) return -1
  let score = 0
  if (candidate.vendor_name && candidate.vendor_name === current.vendor_name) {
    score += 4
  }
  if ((candidate.kind ?? 'model') === (current.kind ?? 'model')) score += 1

  const capabilities = new Set(current.capabilities ?? [])
  for (const capability of candidate.capabilities ?? []) {
    if (capabilities.has(capability)) score += 2
  }

  const outputs = new Set(current.output_modalities ?? [])
  if ((candidate.output_modalities ?? []).some((item) => outputs.has(item))) {
    score += 1
  }

  if (current.context_length && candidate.context_length) {
    const ratio = candidate.context_length / current.context_length
    if (ratio >= 0.5 && ratio <= 2) score += 1
  }
  return score
}

/**
 * "Similar models" on the detail page.
 *
 * The catalog is already loaded by the page, so this is a client-side score,
 * not another request. A model with no relatives simply renders nothing: an
 * empty section would look like a loading failure.
 */
export function SimilarModelsSection(props: {
  models?: PricingModel[]
  current: PricingModel
}) {
  const { t } = useTranslation()
  const { models, current } = props
  const similar = useMemo(() => {
    if (!models?.length) return []
    return models
      .map((model) => ({ model, score: similarity(model, current) }))
      .filter((entry) => entry.score > 0)
      .sort(
        (left, right) =>
          right.score - left.score ||
          left.model.model_name.localeCompare(right.model.model_name)
      )
      .slice(0, MAX_SIMILAR)
      .map((entry) => entry.model)
  }, [models, current])

  if (similar.length === 0) return null

  const search =
    typeof window === 'undefined'
      ? {}
      : readPricingFilterQuery(new URLSearchParams(window.location.search))

  return (
    <section className='bg-card/60 space-y-3 rounded-xl border p-4 shadow-sm'>
      <h3 className='text-sm font-semibold'>{t('Similar models')}</h3>
      <div className='grid gap-2 sm:grid-cols-2'>
        {similar.map((model) => (
          <Link
            key={model.model_name}
            to='/pricing/$modelId'
            params={{ modelId: model.model_name }}
            search={search}
            className='hover:border-primary/40 hover:bg-muted/40 group flex items-center gap-3 rounded-lg border p-2.5 transition-colors'
          >
            <div className='min-w-0 flex-1'>
              <div className='truncate font-mono text-xs font-semibold'>
                {model.model_name}
              </div>
              <div className='text-muted-foreground mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px]'>
                {model.vendor_name && <span>{model.vendor_name}</span>}
                {model.context_length ? (
                  <span>· {formatContext(model.context_length)}</span>
                ) : null}
                {(model.capabilities ?? []).slice(0, 2).map((capability) => (
                  <span
                    key={capability}
                    className='bg-muted rounded px-1 py-0.5'
                  >
                    {t(CAPABILITY_LABEL[capability] ?? capability)}
                  </span>
                ))}
              </div>
            </div>
            <ArrowRight
              aria-hidden
              className='text-muted-foreground/50 group-hover:text-foreground size-3.5 shrink-0'
            />
          </Link>
        ))}
      </div>
    </section>
  )
}
