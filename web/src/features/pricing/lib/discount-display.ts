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
// APIDUO:discount:BEGIN
import type { PricingModel, TokenUnit, PriceType } from '../types'
import { getStandardOffer, hasQuotablePrice } from './model-helpers'
import { formatPriceAtRatio } from './price'

/** 标准价的倍率：不含分组、活动、个人折扣与充值折算 */
export const STANDARD_PRICE_RATIO = 1

export type DiscountedPrice = {
  /** 划线原价 = 标准价（倍率 1），与折后价同格式、同单位 */
  original: string
  /** 相对标准价的降幅（1 − r），0.68 表示 -68% */
  offPercent: number
}

/**
 * 为价格单元格准备「划线标准价 + 综合折扣」。
 *
 * 折后价仍由调用方用 formatPrice / formatRequestPrice 生成（走 getDisplayGroupRatio，
 * 已含分组、活动与个人折扣）。这里只给对照用的标准价：倍率固定为 1，
 * 两边共用同一套格式参数，保证展示出的两个数字只差倍率。
 *
 * 只有相对标准价确有优惠（0 < r < 1）才返回；无折扣、加价、缺价、0 价模型返回 null。
 */
export function buildDiscountedPrices(
  model: PricingModel,
  types: PriceType[],
  tokenUnit: TokenUnit,
  showRechargePrice?: boolean,
  priceRate?: number,
  usdExchangeRate?: number,
  selectedGroup?: string
): DiscountedPrice[] | null {
  if (!hasQuotablePrice(model)) return null
  const offer = getStandardOffer(model, selectedGroup)
  if (!offer.hasDiscount) return null

  return types.map((type) => ({
    original: formatPriceAtRatio(
      model,
      type,
      tokenUnit,
      STANDARD_PRICE_RATIO,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      false
    ),
    offPercent: offer.offPercent,
  }))
}
// APIDUO:discount:END
