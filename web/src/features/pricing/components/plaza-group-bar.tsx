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
import { Layers3 } from 'lucide-react'
import { useContext } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { FILTER_ALL } from '../constants'
import { formatFold, usesFoldNotation } from '../lib/discount-format'
import {
  getConfiguredGroupRatio,
  getDisplayGroupRatio,
} from '../lib/model-helpers'
import type { PricingModel } from '../types'
import { OfferDisplayContext } from './offer-display'

export interface PlazaGroupBarProps {
  groups: string[]
  models?: PricingModel[]
  activeGroup: string
  groupRatios?: Record<string, number>
  onChange: (group: string) => void
}

function formatMultiplier(ratio: number | undefined): string {
  if (ratio == null || Number.isNaN(ratio)) return '—'
  return `×${ratio.toFixed(2)}`
}

export function PlazaGroupBar(props: PlazaGroupBarProps) {
  const { t, i18n } = useTranslation()
  const hideOfferDisplay = useContext(OfferDisplayContext)
  const group = props.activeGroup
  // 中文语境把倍率同时写成「折」，折扣直接由组倍率算出，不依赖手写文案；
  // 站点隐藏优惠展示时只留中性倍率，不再把倍率写成折数。
  const showFold =
    usesFoldNotation(i18n.resolvedLanguage || i18n.language) &&
    !hideOfferDisplay
  const fold = (ratio: number | string) => t('{{fold}} fold', { fold: ratio })
  const isDiscounted = (ratio: number) => ratio > 0 && ratio < 1 - 1e-9
  let hint: React.ReactNode = t('Lowest available price per model')
  if (group !== FILTER_ALL) {
    const base = getConfiguredGroupRatio(props.groupRatios ?? {}, group)
    let low = Infinity
    let high = -Infinity
    for (const model of props.models ?? []) {
      if (!model.enable_groups?.includes(group)) continue
      const ratio = getDisplayGroupRatio(model, group)
      low = Math.min(low, ratio)
      high = Math.max(high, ratio)
    }
    hint = (
      <>
        {t('Base multiplier')} <strong>{formatMultiplier(base)}</strong>
        {showFold && isDiscounted(base) && `（${fold(formatFold(base))}）`}
        {low <= high && (low !== base || high !== base) && (
          <>
            {' · '}
            {t('Effective multiplier')}{' '}
            <strong>
              {formatMultiplier(low)}
              {high !== low && `–${formatMultiplier(high)}`}
            </strong>
            {showFold &&
              isDiscounted(low) &&
              (high < 1 - 1e-9
                ? `（${fold(
                    high !== low
                      ? `${formatFold(low)}–${formatFold(high)}`
                      : formatFold(low)
                  )}）`
                : '')}
          </>
        )}
      </>
    )
  }

  return (
    <div className='bg-card grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-1 rounded-xl border px-3 py-2 min-[1700px]:px-4 min-[1700px]:py-2.5 sm:flex sm:gap-3'>
      <div className='flex shrink-0 items-center gap-1.5 text-xs font-medium min-[1700px]:text-[max(var(--text-xs),0.8125rem)]'>
        <Layers3
          aria-hidden='true'
          className='size-3.5 text-indigo-600 dark:text-indigo-300'
        />
        {t('Billing group')}
      </div>
      <div
        className='hover-scrollbar order-last col-span-2 flex min-w-0 flex-1 items-center gap-1 overflow-x-auto py-0.5 sm:order-none sm:border-l sm:pl-3'
        role='group'
        aria-label={t('Billing group')}
      >
        {[FILTER_ALL, ...props.groups].map((group) => {
          const label = group === FILTER_ALL ? t('All Groups') : group
          return (
            <Button
              key={group}
              type='button'
              aria-pressed={props.activeGroup === group}
              onClick={() => props.onChange(group)}
              variant='ghost'
              size='sm'
              title={label}
              className='text-muted-foreground h-7 max-w-[90%] px-2 text-xs aria-pressed:bg-indigo-50 aria-pressed:text-indigo-700 min-[1700px]:h-8 min-[1700px]:px-2.5 min-[1700px]:text-[max(var(--text-xs),0.8125rem)] dark:aria-pressed:bg-indigo-400/15 dark:aria-pressed:text-indigo-200'
            >
              <span className='truncate'>{label}</span>
            </Button>
          )
        })}
      </div>
      <span className='text-muted-foreground [&_strong]:text-foreground max-w-[55vw] min-w-0 text-right text-xs [overflow-wrap:anywhere] tabular-nums min-[1700px]:text-[max(var(--text-xs),0.8125rem)] sm:max-w-[45%] [&_strong]:font-mono [&_strong]:font-medium'>
        {hint}
      </span>
    </div>
  )
}
