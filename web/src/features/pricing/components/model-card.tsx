// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import { ChevronRight, Code2 } from 'lucide-react'
import { memo, useMemo, type PointerEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import {
  DiscountBadge,
  DiscountDelta,
} from '@/features/apiduo-discount/components/discount-delta'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import {
  getCardExamplePrice,
  getDynamicPriceUnitLabelKey,
  getDynamicPricingSummary,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import { parseTags } from '../lib/filters'
import { isFreePricingModel } from '../lib/free'
import { getDisplayPricing, isTokenBasedModel } from '../lib/model-helpers'
import { modelLifecycle, promoTheme } from '../lib/plaza'
import { withBasePricing } from '../lib/plugin-pricing'
import { formatPrice, formatRequestPrice } from '../lib/price'
import { taskPriceLabel, taskUsageUnitLabel } from '../lib/task-price-display'
import type { PricingModel, PriceType, TokenUnit } from '../types'
import { ModelBillingModeBadge } from './model-billing-mode-badge'
import {
  ModelCapabilityChips,
  ModelContextLabel,
  ModelModalityFlow,
} from './model-catalog-meta'
import { ModelFreeBadge } from './model-free-badge'
import { ModelLifecycleBadges } from './model-lifecycle-badge'
import { ModelPerfBadge, type ModelPerfBadgeData } from './model-perf-badge'
import { ModelPromoBadge } from './model-promo-badge'

// One live media query for the grid, without per-card subscriptions.
const spotlightMedia = globalThis.matchMedia?.(
  '(hover: hover) and (prefers-reduced-motion: no-preference) and (not (prefers-reduced-transparency: reduce))'
)

function moveSpotlight(event: PointerEvent<HTMLDivElement>) {
  if (event.pointerType === 'touch' || !spotlightMedia?.matches) return
  const card = event.currentTarget
  const { left, top } = card.getBoundingClientRect()
  card.style.setProperty(
    '--plaza-spot',
    `${event.clientX - left}px ${event.clientY - top}px`
  )
}

function endCardPress(event: PointerEvent<HTMLDivElement>) {
  if (event.isPrimary) event.currentTarget.removeAttribute('data-pressed')
}

export interface ModelCardProps {
  model: PricingModel
  onClick: (modelName: string) => void
  /** 直接打开该模型的接入文档（详情页 API tab）。 */
  onOpenApi?: (modelName: string) => void
  /** 当前列表筛选与排序的规范查询串（含前导 ?），由 useFilters 响应式提供。 */
  listQuery?: string
  /** Whether this model is picked for comparison. */
  compareSelected?: boolean
  onToggleCompare?: (modelName: string) => void
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  perf?: ModelPerfBadgeData
}

export const ModelCard = memo(function ModelCard(props: ModelCardProps) {
  const { t, i18n } = useTranslation()
  const tokenUnit = props.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const priceRate = props.priceRate ?? 1
  const usdExchangeRate = props.usdExchangeRate ?? 1
  const showRechargePrice = props.showRechargePrice ?? false
  // Prices summarise the model-level price when ordinary requests pay it.
  const model = useMemo(() => withBasePricing(props.model), [props.model])
  const { state } = modelLifecycle(model)
  const { baseRatio, effectiveRatio, promo, ambiguous } = getDisplayPricing(
    model,
    props.selectedGroup
  )
  const isTokenBased = isTokenBasedModel(model)
  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'
  const tags = parseTags(props.model.tags)
  const groups = props.model.enable_groups || []
  const endpoints = props.model.supported_endpoint_types || []
  const modelIconKey = props.model.icon || props.model.vendor_icon
  const modelIcon = modelIconKey ? getLobeIcon(modelIconKey, 25) : null
  const initial = props.model.model_name?.charAt(0).toUpperCase() || '?'
  const isUnconfiguredTaskUsage = isUnconfiguredTaskUsageModel(model)
  const isFreeModel = isFreePricingModel(model)
  const billingTime = useBillingTime(model.billing_expr)
  const currency = useSystemConfigStore((state) => state.config.currency)
  const dynamicPriceOptions = useMemo(
    () => ({
      now: billingTime === undefined ? undefined : new Date(billingTime),
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      groupRatioMultiplier: effectiveRatio,
    }),
    [
      effectiveRatio,
      billingTime,
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
    ]
  )
  const dynamicSummary = useMemo(
    () => getDynamicPricingSummary(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  const originalSummary = useMemo(() => {
    if (!dynamicSummary || !promo || ambiguous || effectiveRatio >= baseRatio) {
      return null
    }
    return getDynamicPricingSummary(model, {
      ...dynamicPriceOptions,
      groupRatioMultiplier: baseRatio,
    })
  }, [
    dynamicSummary,
    promo,
    ambiguous,
    effectiveRatio,
    baseRatio,
    model,
    dynamicPriceOptions,
  ])
  const cardExamplePrice = useMemo(
    () => getCardExamplePrice(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  let priceSummary: ReactNode
  if (model.price_missing) {
    priceSummary = (
      <span className='text-muted-foreground col-span-full text-sm'>
        {t('Price not configured')}
      </span>
    )
  } else if (dynamicSummary) {
    const cacheReadEntries = dynamicSummary.secondaryEntries.filter(
      (entry) => entry.field === 'cacheReadPrice' && entry.unit === 'token'
    )
    if (dynamicSummary.isSpecialExpression) {
      priceSummary = (
        <div className='col-span-full min-w-0'>
          <span className='text-warning'>
            {t('Special billing expression')}
          </span>
          <code className='text-muted-foreground mt-1 line-clamp-2 block font-mono text-xs break-all'>
            {dynamicSummary.rawExpression}
          </code>
        </div>
      )
    } else if (
      dynamicSummary.primaryEntries.length > 0 ||
      cacheReadEntries.length > 0
    ) {
      priceSummary = (
        <>
          {[
            dynamicSummary.primaryEntries.slice(
              0,
              dynamicSummary.providerCount ? 2 : undefined
            ),
            cacheReadEntries,
          ]
            .flat()
            .map((entry) => {
              const original = originalSummary?.entries.find(
                (item) => item.key === entry.key
              )
              const originalPrice =
                original?.formattedRange ?? original?.formatted
              const unitLabelKey = getDynamicPriceUnitLabelKey(entry)
              const unitLabel = taskUsageUnitLabel(
                entry,
                i18n.language,
                unitLabelKey ? t(unitLabelKey) : tokenUnitLabel
              )
              let label: ReactNode = null
              if (entry.labelKind !== 'schema') {
                label = t(entry.shortLabel)
              } else {
                label = taskPriceLabel(
                  entry.description,
                  entry.shortLabel,
                  i18n.language
                )
              }
              return (
                <div
                  key={entry.key}
                  className={cn(
                    'plaza-card__cell flex min-w-0 flex-col gap-0.5',
                    dynamicSummary.isTaskUsage &&
                      'plaza-card__cell--task col-span-full'
                  )}
                >
                  {label && (
                    <span className='text-muted-foreground text-xs break-words whitespace-normal'>
                      {label}
                    </span>
                  )}
                  <span className='plaza-card__price flex flex-wrap items-baseline gap-x-0.5 font-mono text-sm font-semibold tabular-nums min-[1700px]:text-[max(var(--text-sm),0.9375rem)]'>
                    <span>{entry.formattedRange ?? entry.formatted}</span>
                    <span className='text-muted-foreground text-xs font-normal whitespace-nowrap'>
                      {' '}
                      / {unitLabel}
                    </span>
                  </span>
                  {originalPrice &&
                    originalPrice !==
                      (entry.formattedRange ?? entry.formatted) && (
                      <s className='text-muted-foreground text-xs'>
                        {originalPrice}
                      </s>
                    )}
                </div>
              )
            })}
          {dynamicSummary.isTimePricing && (
            <span className='text-muted-foreground col-span-full text-xs'>
              {t('Current period price')}
            </span>
          )}
          {dynamicSummary.isMixedBilling && (
            <span className='text-muted-foreground col-span-full text-xs'>
              {t('Token or per-call pricing')}
            </span>
          )}
          {dynamicSummary.isAsyncMultiplier && (
            <span className='text-muted-foreground col-span-full text-xs'>
              {t('× resolution factor')}
            </span>
          )}
          {dynamicSummary.hasTokenUsageFallback && (
            <span className='text-muted-foreground col-span-full text-xs'>
              {t('per-token, else per request')}
            </span>
          )}
          {cardExamplePrice && (
            <span className='text-muted-foreground col-span-full text-xs break-words'>
              {cardExamplePrice.label} ≈ {cardExamplePrice.formatted}
            </span>
          )}
          {dynamicSummary.isTaskUsage &&
            dynamicSummary.tierCount > 1 &&
            dynamicSummary.tier?.label &&
            // An expression's own tier names ("call", "token") are internal
            // labels; the condition line above already says when each applies.
            !dynamicSummary.hasTokenUsageFallback &&
            !dynamicSummary.primaryEntries.some(
              (entry) => entry.formattedRange
            ) && (
              <span className='text-muted-foreground col-span-full text-xs break-words'>
                ({dynamicSummary.tier.label})
              </span>
            )}
        </>
      )
    } else {
      priceSummary = (
        <span className='text-muted-foreground col-span-full'>
          {dynamicSummary.hasUnconfiguredProviders
            ? t('Usage-based billing · price not configured')
            : t('Dynamic Pricing')}
        </span>
      )
    }
  } else if (isUnconfiguredTaskUsage) {
    priceSummary = (
      <span className='text-muted-foreground col-span-full'>
        {t('Usage-based billing · price not configured')}
      </span>
    )
  } else if (isTokenBased) {
    const prices: { type: PriceType; label: string }[] = [
      { type: 'input', label: t('Input') },
      { type: 'output', label: t('Output') },
      ...(model.cache_ratio != null
        ? [{ type: 'cache' as const, label: t('Cached') }]
        : []),
    ]
    priceSummary = prices.map((price) => (
      <div
        key={price.type}
        className='plaza-card__cell flex min-w-0 flex-col gap-0.5'
      >
        <span className='text-muted-foreground text-xs'>{price.label}</span>
        <span className='plaza-card__price flex flex-wrap items-baseline gap-x-0.5 font-mono text-sm font-semibold tabular-nums min-[1700px]:text-[max(var(--text-sm),0.9375rem)]'>
          {formatPrice(
            model,
            price.type,
            tokenUnit,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
          <span className='text-muted-foreground text-xs font-normal whitespace-nowrap'>
            / {tokenUnitLabel}
          </span>
        </span>
        <DiscountDelta
          model={props.model}
          type={price.type}
          tokenUnit={tokenUnit}
          options={{
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            selectedGroup: props.selectedGroup,
          }}
        />
      </div>
    ))
  } else {
    priceSummary = (
      <div className='plaza-card__cell col-span-full flex min-w-0 flex-col gap-0.5'>
        <span className='plaza-card__price flex flex-wrap items-baseline gap-x-0.5 font-mono text-sm font-semibold tabular-nums min-[1700px]:text-[max(var(--text-sm),0.9375rem)]'>
          {formatRequestPrice(
            model,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
          <span className='text-muted-foreground text-xs font-normal whitespace-nowrap'>
            / {t('request')}
          </span>
        </span>
        <DiscountDelta
          model={props.model}
          type='input'
          tokenUnit={tokenUnit}
          options={{
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            selectedGroup: props.selectedGroup,
          }}
        />
      </div>
    )
  }

  let offerBadge: ReactNode = null
  if (promo) {
    offerBadge = (
      <span className='flex min-w-0 items-center overflow-hidden'>
        <ModelPromoBadge
          promo={promo}
          now={model.serverNow}
          urgent={state === 'urgent'}
        />
      </span>
    )
  } else if (isFreeModel) {
    offerBadge = <ModelFreeBadge />
  } else if (
    !dynamicSummary &&
    !isUnconfiguredTaskUsage &&
    !model.price_missing
  ) {
    offerBadge = (
      <DiscountBadge
        model={props.model}
        options={{ selectedGroup: props.selectedGroup }}
      />
    )
  }

  const kind = props.model.kind ?? 'model'
  const modelName = props.model.model_name || ''
  const listQuery = props.listQuery ?? ''
  const modelHref = `/pricing/${encodeURIComponent(modelName)}${listQuery}`
  // Content cards sit above the stretched link (z-10) so native title tooltips
  // still fire; clicks anywhere non-interactive bubble here and drill down.
  const isNestedControl = (target: EventTarget | null) =>
    target instanceof Element &&
    target.closest(
      'button, input, [role="checkbox"], a:not([data-model-card-link])'
    ) !== null
  const isOverlayLink = (target: EventTarget | null) =>
    target instanceof Element &&
    target.closest('a[data-model-card-link]') !== null

  return (
    <Card
      data-card-hover='false'
      data-lifecycle={state}
      data-promo={promo ? 'active' : 'none'}
      data-promo-theme={promo ? promoTheme(promo) : 'none'}
      className='plaza-card relative h-full min-w-0 cursor-pointer gap-0 rounded-xl border py-0 ring-0'
      onPointerMove={moveSpotlight}
      onPointerDown={(event) => {
        // Touch browsers can defer :active until the synthesized click.
        if (
          event.isPrimary &&
          event.button === 0 &&
          !isNestedControl(event.target)
        ) {
          event.currentTarget.setAttribute('data-pressed', '')
        }
      }}
      onPointerUp={endCardPress}
      onPointerCancel={endCardPress}
      onPointerLeave={endCardPress}
      onClick={(event) => {
        if (event.button !== 0 || isNestedControl(event.target)) return
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
          // The overlay link has a real href; let the browser open it natively.
          if (isOverlayLink(event.target)) return
          event.preventDefault()
          window.open(modelHref, '_blank', 'noopener,noreferrer')
          return
        }
        event.preventDefault()
        props.onClick(modelName)
      }}
      onAuxClick={(event) => {
        if (event.button !== 1 || isNestedControl(event.target)) return
        // Middle click on the real link is handled natively by the browser.
        if (isOverlayLink(event.target)) return
        event.preventDefault()
        window.open(modelHref, '_blank', 'noopener,noreferrer')
      }}
    >
      {(state === 'new' ||
        state === 'auto' ||
        state === 'warn' ||
        (state === 'sale' && promo)) && (
        <span aria-hidden='true' className='plaza-card__edge' />
      )}
      <a
        href={modelHref}
        aria-label={modelName}
        data-model-card-link='true'
        className='focus-visible:ring-ring absolute inset-0 z-0 rounded-xl focus-visible:ring-2 focus-visible:outline-none focus-visible:ring-inset'
      />
      <div className='relative z-10 flex flex-col gap-2.5 p-4 pb-3 min-[1700px]:gap-3 min-[1700px]:p-5 min-[1700px]:pb-4'>
        <div className='flex items-start gap-2.5 min-[1700px]:gap-3'>
          <div
            aria-hidden
            className='bg-muted/50 flex size-10 shrink-0 items-center justify-center overflow-hidden rounded-xl border min-[1700px]:size-11'
          >
            {modelIcon || (
              <span className='text-muted-foreground text-xs font-bold'>
                {initial}
              </span>
            )}
          </div>
          <div className='min-w-0 flex-1'>
            <h3
              className='flex min-w-0 flex-nowrap items-center gap-1.5 text-base leading-snug font-semibold tracking-tight min-[1700px]:text-[max(var(--text-base),1.0625rem)]'
              title={props.model.model_name}
            >
              <span className='min-w-0 truncate'>{props.model.model_name}</span>
              {kind === 'tool' && (
                <span
                  className='border-border text-muted-foreground shrink-0 rounded border px-1 py-px text-[10px] font-semibold uppercase'
                  title={t('Sold as a fixed API, not a chat model')}
                >
                  {t('API')}
                </span>
              )}
              <ModelLifecycleBadges model={model} />
            </h3>
            <div className='text-muted-foreground mt-1 space-y-0.5 text-[12px]'>
              <div className='flex min-h-[18px] min-w-0 flex-nowrap items-center gap-x-1.5 overflow-hidden'>
                {props.model.vendor_name && (
                  <span
                    className='min-w-0 truncate'
                    title={props.model.vendor_name}
                  >
                    {props.model.vendor_name}
                  </span>
                )}
                {kind === 'model' && props.model.license && (
                  <span
                    className={cn(
                      'shrink-0 rounded border px-1 py-px text-[10px] leading-none',
                      props.model.license === 'open'
                        ? 'border-emerald-500/40 text-emerald-600 dark:text-emerald-400'
                        : 'border-border/70 text-muted-foreground'
                    )}
                    title={
                      props.model.license === 'open'
                        ? t('Open weights: downloadable and self-hostable')
                        : t('Closed weights: API only')
                    }
                  >
                    {props.model.license === 'open'
                      ? t('Open weights')
                      : t('Closed weights')}
                  </span>
                )}
                {kind === 'model' && (
                  <ModelModalityFlow model={props.model} className='shrink-0' />
                )}
              </div>
              <div className='flex min-h-[18px] min-w-0 flex-nowrap items-center gap-x-1.5 overflow-hidden'>
                <ModelContextLabel
                  model={props.model}
                  className='shrink-0 text-[12px]'
                />
                {props.model.usage_share != null &&
                  props.model.usage_share > 0 && (
                    <span
                      className='text-muted-foreground/80 shrink-0 tabular-nums'
                      title={t('Share of tokens served in the last 7 days')}
                    >
                      {t('{{percent}}% of traffic', {
                        percent:
                          props.model.usage_share >= 0.1
                            ? Math.round(props.model.usage_share * 100)
                            : (props.model.usage_share * 100).toFixed(1),
                      })}
                    </span>
                  )}
                {(props.model.aliases?.length ?? 0) > 0 && (
                  <span
                    className='text-muted-foreground/70 shrink-0 text-[11.5px]'
                    title={props.model.aliases?.join(', ')}
                  >
                    +
                    {t('{{count}} aliases', {
                      count: props.model.aliases?.length ?? 0,
                    })}
                  </span>
                )}
              </div>
            </div>
          </div>
          <div className='relative z-10 flex shrink-0 items-center gap-2'>
            {props.onToggleCompare && kind === 'model' && (
              <Checkbox
                checked={props.compareSelected === true}
                onCheckedChange={() =>
                  props.onToggleCompare?.(props.model.model_name || '')
                }
                aria-label={t('Compare {{model}}', {
                  model: props.model.model_name,
                })}
                title={t('Add {{model}} to compare', {
                  model: props.model.model_name,
                })}
                className='size-[18px] cursor-pointer after:-inset-x-1.5'
              />
            )}
            <CopyButton
              value={props.model.model_name}
              tooltip={t('Copy model name')}
              className='text-muted-foreground size-7'
              iconClassName='size-3.5'
            />
          </div>
        </div>

        {/* Every row reserves its own space so the cards in a grid row keep
            their description, chips, tags, pricing and footer aligned even
            when a model omits one of those fields. */}
        <p className='text-muted-foreground line-clamp-2 min-h-[2lh] text-sm leading-relaxed [overflow-wrap:anywhere] min-[1700px]:text-[max(var(--text-sm),0.9375rem)]'>
          {props.model.description}
        </p>

        <div className='flex h-[22px] min-w-0 items-center overflow-hidden'>
          <ModelCapabilityChips
            model={props.model}
            maxCapabilities={3}
            className='flex-nowrap [&>span]:whitespace-nowrap'
          />
        </div>

        {tags.length > 0 ? (
          <div
            role='group'
            aria-label={t('Tags')}
            className='text-muted-foreground flex min-h-[18px] min-w-0 items-baseline gap-1.5 text-[11.5px]'
          >
            <span className='shrink-0'>{t('Tags')}</span>
            <span className='truncate' title={tags.join(', ')}>
              {tags.slice(0, 2).join(', ')}
            </span>
            {tags.length > 2 && (
              <span className='shrink-0' title={tags.slice(2).join(', ')}>
                +{tags.length - 2}
              </span>
            )}
          </div>
        ) : (
          <div aria-hidden='true' className='min-h-[18px]' />
        )}
      </div>

      <div
        role='group'
        aria-label={t('Pricing')}
        className='plaza-card__panel border-border/75 relative z-10 mx-3 flex min-w-0 flex-col gap-2 rounded-xl border px-3.5 py-3 min-[1700px]:px-4 min-[1700px]:py-3.5'
      >
        {/* The offer slot is always present at the same height, so the price
            grid starts on the same line in every card of a row. */}
        <div className='plaza-card__head flex h-[22px] min-w-0 items-center overflow-hidden'>
          {offerBadge}
        </div>
        {dynamicSummary?.providerCount && (
          <span className='text-muted-foreground text-xs break-words'>
            {t('{{count}} providers', {
              count: dynamicSummary.providerCount,
            })}
            {dynamicSummary.hasUnconfiguredProviders &&
              ` · ${t('Not configured for some providers')}`}
          </span>
        )}
        <div className='plaza-card__grid grid grid-cols-[repeat(3,minmax(0,1fr))] gap-x-1.5 gap-y-2 [overflow-wrap:anywhere]'>
          {priceSummary}
        </div>
        <span className='plaza-card__mode text-muted-foreground flex items-center text-[11px] leading-none'>
          <ModelBillingModeBadge model={props.model} appearance='caption' />
        </span>
      </div>

      {groups.length > 0 || endpoints.length > 0 ? (
        <dl
          className={cn(
            'relative z-10 grid min-w-0 grid-cols-2 gap-x-3 gap-y-1 px-4 pt-2.5 pb-3 text-xs min-[1700px]:px-5 min-[1700px]:pt-3 min-[1700px]:text-[max(var(--text-xs),0.8125rem)]',
            (groups.length === 0 || endpoints.length === 0) && 'grid-cols-1'
          )}
        >
          {groups.length > 0 && (
            <div className='flex min-w-0 items-baseline gap-1.5'>
              <dt className='text-muted-foreground shrink-0'>{t('Groups')}</dt>
              <dd className='flex min-w-0 items-baseline gap-1'>
                <span className='truncate' title={groups.join(', ')}>
                  {groups[0]}
                </span>
                {groups.length > 1 && (
                  <span
                    className='text-muted-foreground shrink-0'
                    title={groups.slice(1).join(', ')}
                  >
                    +{groups.length - 1}
                  </span>
                )}
              </dd>
            </div>
          )}
          {endpoints.length > 0 && (
            <div className='flex min-w-0 items-baseline gap-1.5'>
              <dt className='text-muted-foreground shrink-0'>
                {t('Endpoints')}
              </dt>
              <dd className='flex min-w-0 items-baseline gap-1'>
                <span className='truncate' title={endpoints.join(', ')}>
                  {endpoints.slice(0, 2).join(', ')}
                </span>
                {endpoints.length > 2 && (
                  <span
                    className='text-muted-foreground shrink-0'
                    title={endpoints.slice(2).join(', ')}
                  >
                    +{endpoints.length - 2}
                  </span>
                )}
              </dd>
            </div>
          )}
        </dl>
      ) : (
        <div aria-hidden='true' className='min-h-[38px]' />
      )}

      <div className='relative z-10 mt-auto border-t px-3 py-2.5 min-[1700px]:px-4 min-[1700px]:py-3'>
        <ModelPerfBadge
          perf={props.perf}
          className='flex-wrap gap-2 [&>dl]:flex-wrap [&>dl]:gap-x-3 [&>dl]:gap-y-1.5'
        >
          <div className='relative z-10 ml-auto flex min-w-0 flex-wrap items-center justify-end gap-1'>
            <Button
              variant='ghost'
              size='sm'
              className='h-8 px-1.5 text-xs min-[1700px]:h-9 min-[1700px]:px-2 min-[1700px]:text-[max(var(--text-xs),0.8125rem)]'
              onClick={() => props.onClick(props.model.model_name || '')}
            >
              {t('Details')}
              <ChevronRight aria-hidden className='size-3.5' />
            </Button>
            {props.onOpenApi && (
              <Button
                variant='secondary'
                size='sm'
                className='h-8 gap-1.5 rounded-lg bg-indigo-50 px-2 text-xs font-medium text-indigo-700 hover:bg-indigo-100 min-[1700px]:h-9 min-[1700px]:px-2.5 min-[1700px]:text-[max(var(--text-xs),0.8125rem)] dark:bg-indigo-400/15 dark:text-indigo-200 dark:hover:bg-indigo-400/25'
                onClick={() => props.onOpenApi?.(props.model.model_name || '')}
              >
                <Code2 aria-hidden className='size-3.5' />
                {t('Integrate')}
              </Button>
            )}
          </div>
        </ModelPerfBadge>
      </div>
    </Card>
  )
})
// APIDUO:plaza:END
