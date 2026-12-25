// APIDUO:discount:BEGIN
import { useContext, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { DiscountDelta } from '@/features/apiduo-discount/components/discount-delta'
import { useSystemConfigStore } from '@/stores/system-config-store'

// APIDUO:discount:END
import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
// APIDUO:discount:BEGIN
import { STANDARD_PRICE_RATIO } from '../lib/discount-display'
// APIDUO:discount:END
import {
  getDynamicDisplayGroupRatio,
  getDynamicPricingSummary,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
// APIDUO:discount:BEGIN
import { getStandardOffer, isTokenBasedModel } from '../lib/model-helpers'
// APIDUO:discount:END
import { withBasePricing } from '../lib/plugin-pricing'
// APIDUO:plaza-pricing:BEGIN
import { formatPrice } from '../lib/price'
// APIDUO:plaza-pricing:END
import type { PricingModel } from '../types'
import type { ModelPriceCellOptions } from './model-price-cell'
// APIDUO:discount:BEGIN
import { OfferDisplayContext } from './offer-display'
// APIDUO:discount:END

export function CachedPriceCell(props: {
  model: PricingModel
  options: ModelPriceCellOptions
}) {
  const { t } = useTranslation()
  const {
    tokenUnit = DEFAULT_TOKEN_UNIT,
    priceRate = 1,
    usdExchangeRate = 1,
    showRechargePrice = false,
    selectedGroup,
  } = props.options

  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'

  const model = useMemo(() => withBasePricing(props.model), [props.model])
  const currency = useSystemConfigStore((state) => state.config.currency)
  const billingTime = useBillingTime(model.billing_expr)
  // APIDUO:discount:BEGIN
  const hideOfferDisplay = useContext(OfferDisplayContext)
  const dynamicOptions = useMemo(
    () => ({
      now: billingTime === undefined ? undefined : new Date(billingTime),
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      groupRatioMultiplier: getDynamicDisplayGroupRatio(model, selectedGroup),
    }),
    [
      model,
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      selectedGroup,
      billingTime,
    ]
  )
  const dynamicSummary = useMemo(
    () => getDynamicPricingSummary(model, dynamicOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicOptions, currency]
  )
  // 动态缓存条目的标准价对照：同一条目、同一单位，倍率固定为 1。
  const offer = getStandardOffer(model, selectedGroup)
  const originalSummary = useMemo(() => {
    if (hideOfferDisplay || !dynamicSummary || !offer.hasDiscount) return null
    return getDynamicPricingSummary(model, {
      ...dynamicOptions,
      groupRatioMultiplier: STANDARD_PRICE_RATIO,
    })
  }, [
    hideOfferDisplay,
    dynamicSummary,
    offer.hasDiscount,
    model,
    dynamicOptions,
  ])
  // APIDUO:discount:END

  // APIDUO:plaza-pricing:BEGIN
  if (model.price_missing) {
    return (
      <span className='text-muted-foreground text-sm'>
        {t('Price not configured')}
      </span>
    )
  }
  // APIDUO:plaza-pricing:END
  // APIDUO:discount:BEGIN
  if (dynamicSummary) {
    if (dynamicSummary.isSpecialExpression) {
      return (
        <span className='text-muted-foreground text-xs'>
          {t('Special billing expression')}
        </span>
      )
    }

    const cacheEntries = dynamicSummary.entries.filter(
      (entry) =>
        entry.field === 'cacheReadPrice' || entry.field === 'imageCachePrice'
    )
    if (!cacheEntries.length) {
      return <span className='text-muted-foreground text-xs'>—</span>
    }

    return (
      <div className='max-w-full min-w-0'>
        {cacheEntries.map((entry) => {
          // APIDUO:discount:BEGIN
          const standard = originalSummary?.entries.find(
            (item) => item.key === entry.key
          )
          const currentText = entry.formattedRange ?? entry.formatted
          const standardText = standard?.formattedRange ?? standard?.formatted
          // APIDUO:discount:END
          return (
            <div
              key={entry.field}
              className='flex flex-wrap items-baseline gap-x-1'
            >
              {(cacheEntries.length > 1 ||
                entry.field === 'imageCachePrice') && (
                <span className='text-muted-foreground text-xs'>
                  {entry.field === 'imageCachePrice'
                    ? t('Image Cache')
                    : t('Cache Read')}
                </span>
              )}
              {/* APIDUO:plaza-pricing:BEGIN */}
              <span className='font-mono text-sm tabular-nums'>
                {entry.formatted}
              </span>
              {/* APIDUO:discount:BEGIN */}
              {standardText && standardText !== currentText && (
                <s className='text-muted-foreground text-xs'>{standardText}</s>
              )}
              {/* APIDUO:discount:END */}
              {/* APIDUO:plaza-pricing:END */}
            </div>
          )
        })}
        <div className='text-muted-foreground text-[10px]'>
          / {tokenUnitLabel}
        </div>
      </div>
    )
  }
  // APIDUO:discount:END

  if (isUnconfiguredTaskUsageModel(model)) {
    // APIDUO:discount:BEGIN
    return <span className='text-muted-foreground text-xs'>—</span>
    // APIDUO:discount:END
  }

  const isTokenBased = isTokenBasedModel(model)

  if (!isTokenBased || model.cache_ratio == null) {
    // APIDUO:discount:BEGIN
    return <span className='text-muted-foreground text-xs'>—</span>
    // APIDUO:discount:END
  }

  // APIDUO:plaza-pricing:BEGIN
  const cachedPrice = formatPrice(
    model,
    'cache',
    tokenUnit,
    showRechargePrice,
    priceRate,
    usdExchangeRate,
    selectedGroup
  )
  // APIDUO:plaza-pricing:END

  return (
    <div className='max-w-full min-w-0'>
      <span className='font-mono text-sm tabular-nums'>{cachedPrice}</span>
      {/* APIDUO:discount:BEGIN */}
      <DiscountDelta
        model={model}
        type='cache'
        tokenUnit={tokenUnit}
        options={{
          showRechargePrice,
          priceRate,
          usdExchangeRate,
          selectedGroup,
        }}
      />
      {/* APIDUO:discount:END */}
      {/* APIDUO:discount:BEGIN */}
      <div className='text-muted-foreground text-[10px]'>
        / {tokenUnitLabel}
      </div>
      {/* APIDUO:discount:END */}
    </div>
  )
}
