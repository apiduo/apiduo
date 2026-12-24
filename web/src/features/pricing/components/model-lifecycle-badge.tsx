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
      className={cn('plaza-badge plaza-badge--new', props.className)}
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
        <path
          d='M8.5 1 11 7.5l6 2.75L11 13l-2.5 6.5L6 13l-6-2.75L6 7.5Z'
          fill='#79faff'
        />
        <path
          d='m8.5 1 0 9.25L0 10.25 6 7.5ZM8.5 10.25H17L11 13l-2.5 6.5Z'
          fill='white'
        />
        <path d='M0 10.25h8.5v9.25L6 13Z' fill='#cebaff' />
        <path
          d='M8.5 5 10 9l3.5 1.25L10 11.5l-1.5 4-1.5-4-3.5-1.25L7 9Z'
          fill='white'
        />
        <path d='M16 0l1 3 3 1-3 1-1 3-1-3-3-1 3-1Z' fill='#fff5a5' />
      </svg>
      {t('NEW · New model')}
    </span>
  )
}
