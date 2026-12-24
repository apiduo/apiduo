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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { modelLifecycle } from '../lib/plaza'
import type { PricingModel } from '../types'

import './plaza-badges.css'

const TONES = {
  warn: 'from-amber-500/15 to-orange-500/10 text-amber-900 ring-amber-500/30 dark:text-amber-200 dark:ring-amber-300/40',
  urgent:
    'from-rose-500/15 to-red-500/10 text-rose-800 ring-rose-500/35 dark:text-rose-200 dark:ring-rose-300/45',
  auto: 'from-slate-500/15 to-blue-500/10 text-slate-800 ring-slate-500/35 dark:text-slate-200 dark:ring-slate-300/45',
}

export function ModelLifecycleBadges(props: {
  model: PricingModel
  className?: string
}) {
  const { t } = useTranslation()
  const sparkId = `plaza-new-${useId()}`
  const {
    state,
    days_left: days,
    effective_sunset_at: deadline,
  } = modelLifecycle(props.model)
  if (state === 'warn' || state === 'urgent' || state === 'auto') {
    const date = deadline
      ? formatTimestampToDate(deadline)
      : props.model.sunset_date
    let label = t('Retiring soon')
    if (state === 'auto') {
      label =
        days == null
          ? t('Automatic retirement')
          : t('Automatic retirement · {{days}} days left', { days })
    } else if (days != null) {
      if (days <= 0) {
        label = t('Retires today')
      } else if (days === 1) {
        label = t('Retires tomorrow')
      } else if (state === 'urgent') {
        label = t('Retiring soon · only {{days}} days left', { days })
      } else {
        label = t('Retiring soon · {{days}} days left', { days })
      }
    }
    return (
      <span
        className={cn(
          'plaza-badge plaza-badge--sunset bg-gradient-to-r ring-1 ring-inset',
          TONES[state],
          state === 'urgent' && 'plaza-badge--sunset-urgent',
          props.className
        )}
        data-lifecycle={state}
        title={date ? t('Available until {{date}}', { date }) : undefined}
      >
        {state !== 'auto' && (
          <span className='plaza-badge__pulse' aria-hidden='true' />
        )}
        {label}
      </span>
    )
  }
  if (state !== 'new') return null
  return (
    <span
      className={cn(
        'plaza-badge plaza-badge--new h-[22px] whitespace-nowrap',
        props.className
      )}
      data-lifecycle='new'
      title={
        props.model.release_date
          ? t('Released {{date}}', { date: props.model.release_date })
          : undefined
      }
    >
      <svg
        className='plaza-badge__spark'
        viewBox='0 0 20 20'
        aria-hidden='true'
        focusable='false'
      >
        <defs>
          <radialGradient id={sparkId}>
            <stop stopColor='var(--new-core)' />
            <stop offset='1' stopColor='var(--new-tip)' />
          </radialGradient>
        </defs>
        <path
          d='M9.2 2Q10 -1 10.8 2C12 6.5 13.5 8 18 9.2Q21 10 18 10.8C13.5 12 12 13.5 10.8 18Q10 21 9.2 18C8 13.5 6.5 12 2 10.8Q-1 10 2 9.2C6.5 8 8 6.5 9.2 2Z'
          fill={`url(#${sparkId})`}
        />
      </svg>
      {t('NEW · New model')}
    </span>
  )
}
