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
import { useContext } from 'react'

import type { ModelPriceCellOptions } from '@/features/pricing/components/model-price-cell'
import { OfferDisplayContext } from '@/features/pricing/components/offer-display'
import { STANDARD_PRICE_RATIO } from '@/features/pricing/lib/discount-display'
import {
  getStandardOffer,
  hasQuotablePrice,
} from '@/features/pricing/lib/model-helpers'
import { formatPriceAtRatio } from '@/features/pricing/lib/price'
import type {
  PriceType,
  PricingModel,
  TokenUnit,
} from '@/features/pricing/types'

export type DiscountDeltaProps = {
  model: PricingModel
  type: PriceType
  tokenUnit: TokenUnit
  options: ModelPriceCellOptions
}

/**
 * 划线标准价：以标准价（倍率 1，不含分组、活动、个人折扣）为基准的对照价。
 *
 * 只在相对标准价确有优惠（0 < r < 1）且模型有可报价的标准价时渲染；
 * 无折扣、加价、缺价与 0 价模型都不划线。综合折扣票券见 ModelOfferBadge。
 * 站点打开「隐藏优惠展示」（OfferDisplayContext）时划线一并隐藏。
 */
export function DiscountDelta({
  model,
  type,
  tokenUnit,
  options,
}: DiscountDeltaProps) {
  const hideOfferDisplay = useContext(OfferDisplayContext)
  const { showRechargePrice, priceRate, usdExchangeRate, selectedGroup } =
    options
  if (hideOfferDisplay) return null
  if (!hasQuotablePrice(model)) return null
  if (!getStandardOffer(model, selectedGroup).hasDiscount) return null

  const original = formatPriceAtRatio(
    model,
    type,
    tokenUnit,
    STANDARD_PRICE_RATIO,
    showRechargePrice,
    priceRate,
    usdExchangeRate,
    false
  )

  return (
    <s className='text-muted-foreground block text-xs font-normal'>
      {original}
    </s>
  )
}
