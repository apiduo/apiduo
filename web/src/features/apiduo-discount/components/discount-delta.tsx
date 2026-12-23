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
import type { ModelPriceCellOptions } from '@/features/pricing/components/model-price-cell'
import { getGroupDiscountInfo } from '@/features/pricing/lib/model-helpers'
import { formatPriceAtRatio } from '@/features/pricing/lib/price'
import type {
  PriceType,
  PricingModel,
  TokenUnit,
} from '@/features/pricing/types'
import { cn } from '@/lib/utils'

export type DiscountDeltaProps = {
  model: PricingModel
  type: PriceType
  tokenUnit: TokenUnit
  options: ModelPriceCellOptions
}

/**
 * Format the magnitude of a discount/increase percentage for badge display.
 *
 * Tiny discounts show `<0.1` and near-free discounts `>99.9` instead of
 * rounding to endpoints that misstate the price. Increases have no upper
 * bound (paying 2x+ is legitimate), so only their tiny tail is bounded.
 */
function formatDiscountPercent(
  rawPercent: number,
  isIncrease: boolean
): string {
  if (!isIncrease) {
    if (rawPercent > 0 && rawPercent < 0.1) return '<0.1'
    if (rawPercent > 99.9 && rawPercent < 100) return '>99.9'
  }
  if (Number.isInteger(rawPercent)) return String(rawPercent)
  const rounded = Math.round(rawPercent)
  if (rounded === 0) {
    const tenths = (Math.round(rawPercent * 10) / 10).toFixed(1)
    return tenths === '0.0' ? '<0.1' : tenths
  }
  if (!isIncrease && rounded === 100) {
    const tenths = (Math.round(rawPercent * 10) / 10).toFixed(1)
    return tenths === '100.0' ? '>99.9' : tenths
  }
  return String(rounded)
}

export function DiscountBadge(
  props: Pick<DiscountDeltaProps, 'model' | 'options'> & { className?: string }
) {
  const { t } = useTranslation()
  const info = getGroupDiscountInfo(props.model, props.options.selectedGroup)
  if (!info) return null

  const percent = formatDiscountPercent(
    Math.abs(info.offPercent) * 100,
    info.isIncrease
  )
  return (
    <Badge
      variant={info.isIncrease ? 'destructive' : 'default'}
      className={cn(
        'rounded px-1.5 text-[11px]',
        !info.isIncrease && 'bg-primary/10 text-primary',
        props.className
      )}
    >
      {info.isIncrease
        ? `+${percent}%`
        : t('{{percent}}% off', {
            percent,
            // `<0.1` / `>99.9` comparators must render literally.
            interpolation: { escapeValue: false },
          })}
    </Badge>
  )
}

export function DiscountDelta({
  model,
  type,
  tokenUnit,
  options,
}: DiscountDeltaProps) {
  const { showRechargePrice, priceRate, usdExchangeRate, selectedGroup } =
    options
  const info = getGroupDiscountInfo(model, selectedGroup)
  if (!info) return null

  const original = formatPriceAtRatio(
    model,
    type,
    tokenUnit,
    info.baseRatio,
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
