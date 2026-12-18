import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

// APIDUO:discount:BEGIN
import { DiscountDelta } from '@/features/apiduo-discount/components/discount-delta'
import { useSystemConfigStore } from '@/stores/system-config-store'

// APIDUO:discount:END
import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import {
  getDynamicDisplayGroupRatio,
  getDynamicPricingSummary,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import { isTokenBasedModel } from '../lib/model-helpers'
import { withBasePricing } from '../lib/plugin-pricing'
// APIDUO:plaza-pricing:BEGIN
import { formatPrice } from '../lib/price'
// APIDUO:plaza-pricing:END
import type { PricingModel } from '../types'
import type { ModelPriceCellOptions } from './model-price-cell'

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
  const dynamicSummary = useMemo(
    () =>
      getDynamicPricingSummary(model, {
        now: billingTime === undefined ? undefined : new Date(billingTime),
        tokenUnit,
        showRechargePrice,
        priceRate,
        usdExchangeRate,
        groupRatioMultiplier: getDynamicDisplayGroupRatio(model, selectedGroup),
      }),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [
      model,
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      selectedGroup,
      billingTime,
      currency,
    ]
  )

  // APIDUO:plaza-pricing:BEGIN
  if (model.price_missing) {
    return (
      <span className='text-muted-foreground text-sm'>
        {t('Price not configured')}
      </span>
    )
  }
  // APIDUO:plaza-pricing:END
  if (dynamicSummary) {
    if (dynamicSummary.isSpecialExpression) {
      return (
        <span className='text-muted-foreground/50 text-xs'>
          {t('Special billing expression')}
        </span>
      )
    }

    const cacheEntries = dynamicSummary.entries.filter(
      (entry) =>
        entry.field === 'cacheReadPrice' || entry.field === 'imageCachePrice'
    )
    if (!cacheEntries.length) {
      return <span className='text-muted-foreground/30 text-xs'>—</span>
    }

    return (
      <div className='max-w-full min-w-0'>
        {cacheEntries.map((entry) => (
          <div
            key={entry.field}
            className='flex flex-wrap items-baseline gap-x-1'
          >
            {(cacheEntries.length > 1 || entry.field === 'imageCachePrice') && (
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
            {/* APIDUO:plaza-pricing:END */}
          </div>
        ))}
        <div className='text-muted-foreground/50 text-[10px]'>
          / {tokenUnitLabel}
        </div>
      </div>
    )
  }

  if (isUnconfiguredTaskUsageModel(model)) {
    return <span className='text-muted-foreground/30 text-xs'>—</span>
  }

  const isTokenBased = isTokenBasedModel(model)

  if (!isTokenBased || model.cache_ratio == null) {
    return <span className='text-muted-foreground/30 text-xs'>—</span>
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
      <div className='text-muted-foreground/50 text-[10px]'>
        / {tokenUnitLabel}
      </div>
    </div>
  )
}
