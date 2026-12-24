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

import { Badge } from '@/components/ui/badge'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { promoRemaining, promoTheme } from '../lib/plaza'
import type { ModelPromo } from '../types'

import './plaza-badges.css'

export function ModelPromoBadge(props: {
  promo: ModelPromo
  now?: number
  urgent: boolean
}) {
  const { t, i18n } = useTranslation()
  const promo = props.promo
  const left = promoRemaining(promo.ends_at, props.now)
  if (!left) return null

  let label = promo.label || promo.name || t('Limited-time offer')
  let savings = ''
  if (promo.source === 'new_model') label = t('New model offer')
  if (promo.kind === 'free' || promo.factor === 0) {
    label = t('Free for a limited time')
    savings = t('FREE')
  } else if (
    promo.kind === 'discount' &&
    promo.factor > 0 &&
    promo.factor < 1
  ) {
    const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
    // Keep two-decimal rounding from promising a free model or zero savings.
    if (promo.factor > 0.9999 || promo.factor < 0.0001) {
      const percent =
        promo.factor > 0.9999
          ? `<${formatNumber(0.01, locale)}`
          : `>${formatNumber(99.99, locale)}`
      savings = t('Save {{percent}}%', {
        percent,
        interpolation: { escapeValue: false },
      })
    } else {
      savings = t('-{{percent}}%', {
        percent: formatNumber(100 - promo.factor * 100, locale),
      })
    }
  }
  let remaining = t('{{count}} days left', { count: left.count })
  if (left.unit === 'hours') {
    remaining =
      left.count === 1
        ? t('1 hour left')
        : t('{{hours}} hours left', { hours: left.count })
  }
  const shortRemaining =
    left.unit === 'hours'
      ? t('{{hours}}h', { hours: left.count })
      : t('{{days}}d', { days: left.count })
  const groups = promo.groups?.length
    ? t('Only {{groups}}', { groups: promo.groups.join(', ') })
    : ''
  const retiring = props.urgent ? t('Retiring') : ''
  return (
    <span className='plaza-offer flex max-w-full min-w-0 flex-wrap items-center gap-x-2 gap-y-1'>
      <Badge
        variant='outline'
        data-promo-theme={promoTheme(promo)}
        data-urgent={props.urgent}
        title={[savings, label, remaining, groups, retiring]
          .filter(Boolean)
          .join(' · ')}
        className='plaza-promo h-[22px] max-w-full min-w-0 justify-start gap-1 rounded-md px-1.5 py-0 leading-none'
      >
        {savings && <span className='plaza-promo__stub'>{savings}</span>}
        <strong className='min-w-4 truncate'>
          <svg
            data-icon='inline-start'
            className='mr-0.5 inline-block size-3.5 align-[-0.2em]'
            viewBox='0 0 16 16'
            fill='currentColor'
            stroke='currentColor'
            strokeWidth='1.4'
            strokeLinejoin='round'
            aria-hidden='true'
            focusable='false'
          >
            <path d='M1.5 2h6L14.5 9 9 14.5 1.5 7Z' fillOpacity='0.12' />
            <circle cx='5' cy='5.5' r='1.15' stroke='none' />
          </svg>
          {label}
        </strong>
        <span className='shrink-0 text-[11.5px] @max-[216px]/offer:sr-only'>
          {remaining}
        </span>
        <span
          className='hidden shrink-0 text-[11.5px] @max-[216px]/offer:inline'
          aria-hidden='true'
        >
          {shortRemaining}
        </span>
      </Badge>
      {(groups || retiring) && (
        <span className='text-muted-foreground inline-flex max-w-full min-w-0 items-center gap-1.5 text-xs'>
          {groups && (
            <span className='truncate' title={groups}>
              {groups}
            </span>
          )}
          {retiring && <span className='shrink-0'>{retiring}</span>}
        </span>
      )}
    </span>
  )
}
