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
import { useTranslation } from 'react-i18next'

import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { modelLifecycle } from '../lib/plaza'
import type { PricingModel } from '../types'

import './plaza-badges.css'

const BADGE_BASE = 'plaza-badge bg-gradient-to-r ring-1 ring-inset'

const TONES = {
  new: 'from-indigo-500/15 to-cyan-500/10 text-indigo-800 ring-indigo-500/25 dark:text-indigo-200 dark:ring-indigo-300/35',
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
          BADGE_BASE,
          TONES[state],
          'plaza-badge--sunset',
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
      className={cn(BADGE_BASE, TONES.new, 'plaza-badge--new', props.className)}
      data-lifecycle='new'
      title={
        props.model.release_date
          ? t('Released {{date}}', { date: props.model.release_date })
          : undefined
      }
    >
      <svg
        className='plaza-badge__spark'
        viewBox='0 0 16 16'
        aria-hidden='true'
        focusable='false'
      >
        <path
          d='M8 1.4 9.55 5.75 14 8l-4.45 2.25L8 14.6 6.45 10.25 2 8l4.45-2.25z'
          fill='currentColor'
        />
      </svg>
      {t('NEW · New model')}
    </span>
  )
}
