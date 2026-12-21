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
import { Flame, Sparkles } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useCodingPlanMoney } from '../lib/currency'
import { pickEntryOfferAnchor } from '../lib/plan-compare'
import type { CodingPlanLandingPlan } from '../types'

/**
 * 首屏入门价锚点：按当前在售的「单月」档位算出最低实际月价（首月特价优先）；
 * 最低价来自首月特价时并排展示「首月特价」角标与划线原价，避免把首月价说成普通月价。
 * 只有一档在售时不渲染（「起价」意味着有档位可选，且下方卡片刻即给出价格）。
 */
export function PlanPriceAnchor(props: {
  groups: readonly {
    base: CodingPlanLandingPlan
    promo?: CodingPlanLandingPlan
  }[]
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  if (props.groups.length < 2) return null
  const anchor = pickEntryOfferAnchor(props.groups)
  if (!anchor) return null
  return (
    <p className='cpl-anchor'>
      {anchor.isFirstMonthOffer ? (
        <span className='cpl-anchor-tag'>
          <Flame size={12} aria-hidden='true' />
          {t('First-month offer')}
        </span>
      ) : null}
      <span className='cpl-anchor-price'>
        <Sparkles size={14} aria-hidden='true' />
        {t('From {{price}}/month', {
          price: money.formatPrice(anchor.priceAmount),
        })}
      </span>
      {anchor.originalPriceAmount !== null ? (
        <s className='cpl-anchor-orig'>
          {money.formatPrice(anchor.originalPriceAmount)}
        </s>
      ) : null}
    </p>
  )
}
