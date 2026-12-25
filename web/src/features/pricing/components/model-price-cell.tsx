// APIDUO:discount:BEGIN
import { useContext, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { getCurrencyLabel } from '@/lib/currency'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import {
  buildDiscountedPrices,
  STANDARD_PRICE_RATIO,
} from '../lib/discount-display'
import {
  getDynamicDisplayGroupRatio,
  getDynamicPriceUnitLabelKey,
  getDynamicPricingSummary,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import {
  getStandardOffer,
  isGroupUnavailable,
  isTokenBasedModel,
} from '../lib/model-helpers'
import { modelLifecycle } from '../lib/plaza'
// APIDUO:discount:END
import { withBasePricing } from '../lib/plugin-pricing'
import { formatPrice, formatRequestPrice } from '../lib/price'
// APIDUO:async-usage:BEGIN
import { taskPriceLabel, taskUsageUnitLabel } from '../lib/task-price-display'
// APIDUO:async-usage:END
import type { PricingModel, TokenUnit } from '../types'
// APIDUO:model-lifecycle:BEGIN
import { ModelOfferBadge } from './model-offer-badge'
import { OfferDisplayContext } from './offer-display'
// APIDUO:model-lifecycle:END

export type ModelPriceCellOptions = {
  tokenUnit?: TokenUnit
  priceRate?: number
  usdExchangeRate?: number
  showRechargePrice?: boolean
  selectedGroup?: string
}

export function ModelPriceCell(props: {
  model: PricingModel
  options?: ModelPriceCellOptions
  showExpression?: boolean
}) {
  const { t, i18n } = useTranslation()
  const model = useMemo(() => withBasePricing(props.model), [props.model])
  const currency = useSystemConfigStore((state) => state.config.currency)
  const currencyLabel =
    currency.quotaDisplayType === 'TOKENS' ? 'USD' : getCurrencyLabel()
  const options = props.options ?? {}
  const tokenUnit = options.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'
  const billingTime = useBillingTime(model.billing_expr)
  // APIDUO:discount:BEGIN
  const hideOfferDisplay = useContext(OfferDisplayContext)
  const dynamicOptions = useMemo(
    () => ({
      priceRate: options.priceRate,
      usdExchangeRate: options.usdExchangeRate,
      showRechargePrice: options.showRechargePrice,
      now: billingTime === undefined ? undefined : new Date(billingTime),
      tokenUnit,
      showCurrencySymbol: false,
      groupRatioMultiplier: getDynamicDisplayGroupRatio(
        model,
        options.selectedGroup
      ),
    }),
    [
      model,
      tokenUnit,
      options.priceRate,
      options.usdExchangeRate,
      options.showRechargePrice,
      options.selectedGroup,
      billingTime,
    ]
  )
  const dynamic = useMemo(
    () => getDynamicPricingSummary(model, dynamicOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicOptions, currency]
  )
  const offer = getStandardOffer(model, options.selectedGroup)
  // 对照用的标准价摘要：同一条目、同一单位、同一档位，只是倍率固定为 1。
  const originalSummary = useMemo(() => {
    if (hideOfferDisplay || !dynamic || !offer.hasDiscount) return null
    return getDynamicPricingSummary(model, {
      ...dynamicOptions,
      groupRatioMultiplier: STANDARD_PRICE_RATIO,
    })
  }, [hideOfferDisplay, dynamic, offer.hasDiscount, model, dynamicOptions])
  if (model.price_missing) {
    return (
      <span className='text-muted-foreground text-sm'>
        {t('Price not configured')}
      </span>
    )
  }
  if (isGroupUnavailable(model, options.selectedGroup)) {
    return (
      <span className='text-muted-foreground text-sm'>
        {t('Not available in this group')}
      </span>
    )
  }
  let metrics: Array<{
    label: string
    value: string
    original?: string
  }>
  // APIDUO:discount:END
  const providerCaption = dynamic?.providerCount
    ? t('{{count}} providers', { count: dynamic.providerCount })
    : ''
  const unconfiguredCaption = dynamic?.hasUnconfiguredProviders
    ? t('Not configured for some providers')
    : ''
  let caption = t('{{currency}} / {{unit}} tokens', {
    currency: currencyLabel,
    unit: tokenUnitLabel,
  })

  if (dynamic) {
    if (dynamic.isSpecialExpression) {
      return (
        <span className='block max-w-full min-w-0'>
          <span className='text-muted-foreground block truncate text-sm'>
            {t('Special billing expression')}
          </span>
          {providerCaption && (
            <span className='text-muted-foreground block text-xs'>
              {[providerCaption, unconfiguredCaption]
                .filter(Boolean)
                .join(' · ')}
            </span>
          )}
          {props.showExpression !== false && (
            <code className='text-muted-foreground mt-1 line-clamp-2 block text-xs break-all whitespace-normal'>
              {dynamic.rawExpression}
            </code>
          )}
        </span>
      )
    }
    const hasRequestPrice = dynamic.primaryEntries.some(
      (entry) => entry.unit === 'request' || entry.unit === 'image'
    )
    metrics = dynamic.primaryEntries
      .slice(0, hasRequestPrice ? 3 : 2)
      .map((entry) => {
        const unit = getDynamicPriceUnitLabelKey(entry)
        const unitLabel = taskUsageUnitLabel(
          entry,
          i18n.language,
          unit ? t(unit) : ''
        )
        let suffix = unitLabel ? `/${unitLabel}` : ''
        if (hasRequestPrice && entry.unit === 'token') {
          suffix = `/${t('{{unit}} tokens', { unit: tokenUnitLabel })}`
        }
        // APIDUO:discount:BEGIN
        // 标准价对照按条目的 key 匹配（同一计价维度、同一档位），不按数组下标。
        const standard = originalSummary?.entries.find(
          (item) => item.key === entry.key
        )
        const currentText = entry.formattedRange ?? entry.formatted
        const standardText = standard?.formattedRange ?? standard?.formatted
        // APIDUO:discount:END
        return {
          // APIDUO:async-usage:BEGIN
          label:
            entry.labelKind === 'schema'
              ? taskPriceLabel(
                  entry.description,
                  entry.shortLabel,
                  i18n.language
                )
              : t(entry.shortLabel),
          // APIDUO:async-usage:END
          // APIDUO:discount:BEGIN
          value: `${currentText}${suffix}`,
          original:
            standardText && standardText !== currentText
              ? standardText
              : undefined,
          // APIDUO:discount:END
        }
      })
    if (metrics.length === 0) {
      return (
        <span className='text-muted-foreground text-sm'>
          {dynamic.hasUnconfiguredProviders
            ? t('Not configured')
            : t('Dynamic Pricing')}
          {providerCaption && (
            <span className='block text-xs'>
              {[providerCaption, unconfiguredCaption]
                .filter(Boolean)
                .join(' · ')}
            </span>
          )}
        </span>
      )
    }
    if (dynamic.isTaskUsage || hasRequestPrice) caption = currencyLabel
    if (dynamic.isTimePricing) caption += ` · ${t('Current period price')}`
    if (dynamic.isMixedBilling) {
      caption += ` · ${t('Token or per-call pricing')}`
    }
    // APIDUO:async-usage:BEGIN
    if (dynamic.isAsyncMultiplier) {
      caption += ` · ${t('× resolution factor')}`
    }
    if (dynamic.hasTokenUsageFallback) {
      caption += ` · ${t('per-token, else per request')}`
    }
    // APIDUO:async-usage:END
    if (providerCaption) caption += ` · ${providerCaption}`
    if (unconfiguredCaption) caption += ` · ${unconfiguredCaption}`
    if (dynamic.tierCount > 1) {
      caption += ` · ${t('{{count}} tiers', { count: dynamic.tierCount })}`
    }
  } else {
    if (isUnconfiguredTaskUsageModel(model)) {
      return (
        <span className='text-muted-foreground text-sm'>
          {t('Not configured')}
        </span>
      )
    }
    const tokenBased = isTokenBasedModel(model)
    if (!Number.isFinite(tokenBased ? model.model_ratio : model.model_price)) {
      return (
        <span className='text-muted-foreground text-sm'>
          {t('Unset price')}
        </span>
      )
    }
    if (tokenBased) {
      metrics = [
        {
          label: t('Input'),
          value: formatPrice(
            model,
            'input',
            tokenUnit,
            options.showRechargePrice,
            options.priceRate,
            options.usdExchangeRate,
            options.selectedGroup,
            false
          ),
        },
        {
          label: t('Output'),
          value: formatPrice(
            model,
            'output',
            tokenUnit,
            options.showRechargePrice,
            options.priceRate,
            options.usdExchangeRate,
            options.selectedGroup,
            false
          ),
        },
      ]
    } else {
      metrics = [
        {
          label: t('Per-request'),
          value: formatRequestPrice(
            model,
            options.showRechargePrice,
            options.priceRate,
            options.usdExchangeRate,
            options.selectedGroup,
            false
          ),
        },
      ]
      caption = `${currencyLabel} / ${t('request')}`
    }
  }
  // APIDUO:discount:BEGIN
  // 静态价格的划线对照 = 标准价（倍率 1）；动态条目已在上方按 key 配好标准价。
  const discountedPrices =
    dynamic || hideOfferDisplay
      ? null
      : buildDiscountedPrices(
          model,
          isTokenBasedModel(model) ? ['input', 'output'] : ['input'],
          tokenUnit,
          options.showRechargePrice,
          options.priceRate,
          options.usdExchangeRate,
          options.selectedGroup
        )
  if (discountedPrices) {
    metrics = metrics.map((metric, index) => {
      const price =
        discountedPrices[Math.min(index, discountedPrices.length - 1)]
      return {
        ...metric,
        original: price.original,
      }
    })
  }
  const offerBadge = (
    <span className='plaza-offer-host block w-full min-w-0'>
      <ModelOfferBadge
        model={model}
        selectedGroup={options.selectedGroup}
        now={model.serverNow}
        urgent={modelLifecycle(model).state === 'urgent'}
        compact
      />
    </span>
  )

  return (
    <span className='block w-full max-w-full min-w-0 space-y-1.5'>
      <span
        className={metrics.length > 1 ? 'grid grid-cols-2 gap-x-4' : 'grid'}
      >
        {metrics.map((metric) => (
          <span
            key={metric.label}
            className='flex min-w-0 flex-col items-start gap-y-0.5 sm:flex-row sm:flex-wrap sm:items-baseline sm:gap-x-1.5'
          >
            <span
              className='text-muted-foreground min-w-0 truncate text-xs font-normal'
              title={metric.label}
            >
              {metric.label}
            </span>
            <span
              className='min-w-0 font-mono text-sm break-words whitespace-normal tabular-nums'
              title={metric.value}
            >
              {metric.value}
              {metric.original && (
                <s className='text-muted-foreground ml-1.5 text-xs font-normal'>
                  {metric.original}
                </s>
              )}
            </span>
          </span>
        ))}
      </span>
      {offerBadge}
      <span
        className='text-muted-foreground block text-xs font-normal break-words whitespace-normal sm:truncate'
        title={caption}
      >
        {caption}
      </span>
    </span>
  )
  // APIDUO:discount:END
}
