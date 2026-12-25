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
import { Fragment, useContext } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { toIntlLocale } from '@/i18n/languages'

import {
  formatFold,
  formatPercentMagnitude,
  usesFoldNotation,
} from '../lib/discount-format'
import { isFreePricingModel } from '../lib/free'
import {
  getStandardOffer,
  hasQuotablePrice,
  isSpecificGroup,
} from '../lib/model-helpers'
import { promoLabel, promoRemaining, promoTheme } from '../lib/plaza'
import type { PricingModel } from '../types'
import { ModelFreeBadge } from './model-free-badge'
import { OfferDisplayContext } from './offer-display'

import './plaza-badges.css'

export type ModelOfferBadgeProps = {
  model: PricingModel
  /** 当前视图分组；缺省或 all 表示「全部」，折扣取最低价组并带「低至」 */
  selectedGroup?: string
  /** 当前时刻（unix 秒）；缺省取 model.serverNow，再退回本机时钟 */
  now?: number
  /** 下架中：票券去饱和，并在说明里带出 Retiring */
  urgent?: boolean
  /** 是否渲染票券后的说明行（分组 · 活动 · 倒计时）；详情页分组卡自己给拆解时关闭 */
  showMeta?: boolean
  /** 紧凑版：不写「低至」（表格价格列等窄容器用，最低价分组由说明行给出） */
  compact?: boolean
}

/**
 * 综合折扣票券：一律以标准价（倍率 1，不含分组、活动、个人折扣）为基准。
 *
 * - 折扣：全部视图 `低至 3.2 折 · -68%`，选中分组 `4 折 · -60%`；
 *   非中文只显示百分比（`Save up to 68%` / `60% off` 由语言包决定）。
 * - 限免：FREE + 限时免费。
 * - 加价（r > 1）：`3×` + `+200%`，不写「30 折」。
 * - 无优惠：只有未到期的 0 折扣活动（factor = 1）时显示活动名。
 * - 静态 0 价且无活动：只渲染 FREE 贴纸，不编造折扣。
 * - 站点级开关（OfferDisplayContext）打开时所有优惠票券都不渲染，只保留
 *   静态 0 价的 FREE 贴纸。
 *
 * 票券后的说明行依次给出：报价所属分组 · 活动名 / 个人折扣 · 剩余时间 ·
 * 限组 · 下架 · 高于分组价。主胶囊用 role='note' + aria-label 读完整句，
 * 说明行视觉保留、对读屏隐藏（避免同一句话被读两遍）。
 */
export function ModelOfferBadge(props: ModelOfferBadgeProps) {
  const { t, i18n } = useTranslation()
  const hideOfferDisplay = useContext(OfferDisplayContext)
  const model = props.model
  if (model.price_missing) return null
  const isDynamic =
    (model.billing_mode === 'tiered_expr' && Boolean(model.billing_expr)) ||
    Boolean(model.billing_plugin_variants?.length)
  const quotable = hasQuotablePrice(model)
  const staticFree = !isDynamic && !quotable && isFreePricingModel(model)
  // 隐藏优惠展示：折扣 / 加价 / 限免 / 活动名票券都不出；静态 0 价的 FREE 贴纸保留。
  if (hideOfferDisplay) return staticFree ? <ModelFreeBadge /> : null

  const offer = getStandardOffer(model, props.selectedGroup)
  const promo = offer.promo
  // 缺省时刻交给 promoRemaining 取当前时间（渲染期不直接读时钟，保持纯渲染）。
  const now = props.now ?? model.serverNow
  const left = promo ? promoRemaining(promo.ends_at, now) : null
  const language = i18n.resolvedLanguage || i18n.language
  const showFold = usesFoldNotation(language)
  const locale = toIntlLocale(language)
  const leading =
    !props.compact &&
    !isSpecificGroup(props.selectedGroup) &&
    (model.enable_groups?.length ?? 0) > 1

  let main = ''
  let stub = ''
  let kind: 'discount' | 'increase' | 'free' | 'promo' = 'promo'
  // 0 价模型只认活动带来的优惠；分组倍率 / 个人折扣在 0 标准价上没有意义。
  const discountApplies =
    offer.hasDiscount && (quotable || isDynamic || offer.source === 'promo')
  if (offer.isFree) {
    kind = 'free'
    main = t('Free for a limited time')
    stub = t('FREE')
  } else if (discountApplies) {
    kind = 'discount'
    const percent = formatPercentMagnitude(
      offer.offPercent * 100,
      false,
      locale
    )
    const safe = { percent, interpolation: { escapeValue: false } }
    if (showFold) {
      const fold = formatFold(offer.ratio)
      main = leading
        ? t('From {{fold}} fold', { fold })
        : t('{{fold}} fold', { fold })
      stub = t('-{{percent}}%', safe)
    } else if (leading) {
      main = t('Save up to {{percent}}%', safe)
    } else {
      main = t('{{percent}}% off', safe)
    }
  } else if (offer.isIncrease && quotable) {
    kind = 'increase'
    main = `${Number(offer.ratio.toFixed(2))}×`
    stub = `+${formatPercentMagnitude((offer.ratio - 1) * 100, true, locale)}%`
  } else if (promo && left) {
    // factor = 1 的活动：不产生折扣，只报活动名与倒计时。
    main = promoLabel(promo, t)
  }
  if (!main) {
    return staticFree ? <ModelFreeBadge /> : null
  }

  let promoName = ''
  if (kind !== 'promo' && promo) promoName = promoLabel(promo, t)
  const personal = offer.source === 'personal' ? t('Your discount') : ''
  let aboveGroup = ''
  if (offer.aboveGroupPrice) {
    aboveGroup = showFold
      ? `${t('Above group price')} · ${t('{{fold}} fold', { fold: formatFold(offer.baseRatio) })}`
      : `${t('Above group price')} · ${Number(offer.baseRatio.toFixed(2))}×`
  }
  let remaining = ''
  let shortRemaining = ''
  if (promo && left) {
    if (left.unit === 'hours') {
      remaining =
        left.count === 1
          ? t('1 hour left')
          : t('{{hours}} hours left', { hours: left.count })
      shortRemaining = t('{{hours}}h', { hours: left.count })
    } else {
      remaining = t('{{count}} days left', { count: left.count })
      shortRemaining = t('{{days}}d', { days: left.count })
    }
  }
  const groups = promo?.groups?.length
    ? t('Only {{groups}}', { groups: promo.groups.join(', ') })
    : ''
  const retiring = props.urgent ? t('Retiring') : ''

  const meta: { key: string; text: string; className?: string }[] = []
  if (offer.group) {
    meta.push({
      key: 'group',
      text: offer.group,
      className: 'plaza-offer__group font-mono',
    })
  }
  if (promoName) {
    meta.push({
      key: 'promo',
      text: promoName,
      className: 'plaza-offer__promo',
    })
  }
  if (personal) meta.push({ key: 'personal', text: personal })
  if (aboveGroup) {
    meta.push({ key: 'above', text: aboveGroup, className: 'text-destructive' })
  }
  if (remaining) {
    meta.push({
      key: 'remaining',
      text: remaining,
      className: 'plaza-offer__remaining',
    })
  }
  if (groups) meta.push({ key: 'groups', text: groups })
  if (retiring) meta.push({ key: 'retiring', text: retiring })

  const title = [stub, main, ...meta.map((part) => part.text)]
    .filter(Boolean)
    .join(' · ')

  return (
    <span className='plaza-offer flex max-w-full min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1'>
      {/* The pill is a `span` (Badge) whose generic role cannot carry a name;
          `role='note'` lets aria-label supply the full readable sentence while
          the inner numbers are hidden from assistive tech to avoid reading
          `-68%` twice. `title` stays for mouse hover. */}
      <Badge
        variant='outline'
        role='note'
        aria-label={title}
        data-promo-theme={promo ? promoTheme(promo) : 'default'}
        data-offer={kind}
        data-urgent={props.urgent}
        title={title}
        className='plaza-promo h-[22px] max-w-full min-w-0 justify-start gap-1 rounded-md px-1.5 py-0 leading-none'
      >
        {stub && (
          <span aria-hidden='true' className='plaza-promo__stub'>
            {stub}
          </span>
        )}
        <strong aria-hidden='true' className='min-w-4 truncate'>
          {promo && (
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
          )}
          {main}
        </strong>
      </Badge>
      {props.showMeta !== false && meta.length > 0 && (
        <span aria-hidden='true' className='plaza-offer__meta' title={title}>
          {meta.map((part, index) => (
            <Fragment key={part.key}>
              {/* 分隔符跟在前一项自身的包裹元素里，CSS 隐藏整项时不留孤立的「·」 */}
              <span className={part.className}>
                {index > 0 && (
                  <span aria-hidden='true' className='plaza-offer__sep'>
                    ·
                  </span>
                )}
                {part.key === 'remaining' ? (
                  <>
                    {/* 4 列卡的票券行约 300px 宽：低于 320px 改用短倒计时，
                        否则「剩余 4 天」会被截成「剩余 4 …」，丢了紧迫感。 */}
                    <span className='@max-[320px]/offer:sr-only'>
                      {part.text}
                    </span>
                    <span
                      className='hidden @max-[320px]/offer:inline'
                      aria-hidden='true'
                    >
                      {shortRemaining}
                    </span>
                  </>
                ) : (
                  part.text
                )}
              </span>
            </Fragment>
          ))}
        </span>
      )}
    </span>
  )
}
