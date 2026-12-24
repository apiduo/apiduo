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

import { promoRemaining, promoTheme } from '../lib/plaza'
import type { ModelPromo } from '../types'

import './plaza-badges.css'

export function ModelPromoBadge(props: {
  promo: ModelPromo
  now?: number
  urgent: boolean
}) {
  const { t } = useTranslation()
  const promo = props.promo
  const left = promoRemaining(promo.ends_at, props.now)
  if (!left) return null

  let label = promo.label || promo.name || t('Limited-time offer')
  if (promo.source === 'new_model') label = t('New model offer')
  if (promo.kind === 'free' || promo.factor === 0) {
    label = t('Free for a limited time')
  }
  let remaining = t('{{count}} days left', { count: left.count })
  if (left.unit === 'hours') {
    remaining =
      left.count === 1
        ? t('1 hour left')
        : t('{{hours}} hours left', { hours: left.count })
  }
  return (
    <Badge
      variant='outline'
      data-promo-theme={promoTheme(promo)}
      data-urgent={props.urgent}
      className='plaza-promo h-auto max-w-full flex-wrap justify-start gap-x-1.5 gap-y-0 rounded-md py-1 leading-snug [overflow-wrap:anywhere] whitespace-normal'
    >
      <strong>{label}</strong>
      <span>{remaining}</span>
      {!!promo.groups?.length && (
        <span>{t('Only {{groups}}', { groups: promo.groups.join(', ') })}</span>
      )}
      {props.urgent && <span>{t('Retiring')}</span>}
    </Badge>
  )
}
