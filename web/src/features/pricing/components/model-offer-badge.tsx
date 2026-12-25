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
import { Fragment } from 'react'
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

import './plaza-badges.css'

export type ModelOfferBadgeProps = {
  model: PricingModel
  /** 当前视图分组；缺省或 all 表示「全部」，折扣取最低价组，归属组写进辅助胶囊 */
  selectedGroup?: string
  /** 当前时刻（unix 秒）；缺省取 model.serverNow，再退回本机时钟 */
  now?: number
  /** 下架中：主胶囊去饱和 */
  urgent?: boolean
  /** 是否渲染辅助胶囊与风险提示；详情页分组卡自己给拆解时关闭 */
  showMeta?: boolean
  /** 卡片头部已有下架徽标时，辅助胶囊不再重复 Retiring */
  showRetiring?: boolean
}

/**
 * 综合折扣票券：一律以标准价（倍率 1，不含分组、活动、个人折扣）为基准。
 *
 * 视觉上最多两枚胶囊，没有散装灰字：
 * - 主胶囊（.plaza-promo）：`-68%`，所有语言统一用百分比，与划线标准价直接
 *   对得上；极小/极大优惠（<0.1% / >99.9%）改说 `{{percent}}% off`，不拼成
 *   `-<0.1%`。限免为「限时免费」，零倍率分组为「免费」，加价为 `+200%` + `3×`，
 *   0 折扣活动只报活动名。
 * - 辅助胶囊（.plaza-offer__meta）：中性底色，不跟活动变色。依次为报价归属组
 *   （仅「全部」视图）· 限组摘要 · 活动名（仅 campaign 活动；上新特惠与卡片红
 *   「上新」重复，只进 title）· 个人折扣 · 倒计时（容器窄于 220px 用短形式）。
 * - 高于分组价的风险提示不进胶囊，单独一行始终可见。
 *
 * 中文折数、完整活动名、限组名单与下架都保留在 title 的完整说明里。
 */
export function ModelOfferBadge(props: ModelOfferBadgeProps) {
  const { t, i18n } = useTranslation()
  const model = props.model
  if (model.price_missing) return null
  const isDynamic =
    (model.billing_mode === 'tiered_expr' && Boolean(model.billing_expr)) ||
    Boolean(model.billing_plugin_variants?.length)
  const quotable = hasQuotablePrice(model)
  const staticFree = !isDynamic && !quotable && isFreePricingModel(model)

  const offer = getStandardOffer(model, props.selectedGroup)
  const promo = offer.promo
  // 缺省时刻交给 promoRemaining 取当前时间（渲染期不直接读时钟，保持纯渲染）。
  const now = props.now ?? model.serverNow
  const left = promo ? promoRemaining(promo.ends_at, now) : null
  const language = i18n.resolvedLanguage || i18n.language
  const showFold = usesFoldNotation(language)
  const locale = toIntlLocale(language)
  const inAllGroups = !isSpecificGroup(props.selectedGroup)
  const leading = inAllGroups && (model.enable_groups?.length ?? 0) > 1

  // 0 价模型只认活动带来的优惠；分组倍率 / 个人折扣在 0 标准价上没有意义。
  const zeroBase = offer.isFree && (quotable || isDynamic)
  const freeOffer =
    zeroBase && promo != null && (promo.kind === 'free' || promo.factor === 0)
  const groupFree = zeroBase && !freeOffer
  const discountApplies =
    !zeroBase &&
    offer.hasDiscount &&
    (quotable || isDynamic || offer.source === 'promo')

  let main = ''
  let titleLead = ''
  let stub = ''
  let kind: 'discount' | 'increase' | 'free' | 'promo' = 'promo'
  let foldText = ''
  if (freeOffer) {
    kind = 'free'
    main = t('Free for a limited time')
    titleLead = main
  } else if (groupFree) {
    kind = 'free'
    main = t('FREE')
    titleLead = main
  } else if (discountApplies) {
    kind = 'discount'
    const percent = formatPercentMagnitude(
      offer.offPercent * 100,
      false,
      locale
    )
    const safe = { percent, interpolation: { escapeValue: false } }
    // 比较符不是数字，不能拼在减号后面（`-<0.1%` 读不通）。
    const bounded = percent.startsWith('<') || percent.startsWith('>')
    if (bounded) {
      main = t('{{percent}}% off', safe)
      titleLead = main
    } else {
      main = t('-{{percent}}%', safe)
      titleLead = leading
        ? t('Save up to {{percent}}%', safe)
        : t('{{percent}}% off', safe)
    }
    if (showFold) {
      foldText = t('{{fold}} fold', { fold: formatFold(offer.ratio) })
    }
  } else if (offer.isIncrease && quotable) {
    kind = 'increase'
    main = `${Number(offer.ratio.toFixed(2))}×`
    stub = `+${formatPercentMagnitude((offer.ratio - 1) * 100, true, locale)}%`
    titleLead = main
  } else if (promo && left) {
    // factor = 1 的活动：不产生折扣，只报活动名与倒计时。
    main = promoLabel(promo, t)
    titleLead = main
  }
  if (!main) {
    return staticFree ? <ModelFreeBadge /> : null
  }

  // 零倍率分组旁边挂着的无关活动不参与说明，避免「免费 · 剩 4 天」误导。
  const activePromo = groupFree ? undefined : promo
  const promoGroups =
    activePromo?.groups?.length && activePromo.groups.length > 0
      ? activePromo.groups
      : null
  const groupShown = Boolean(offer.group) && inAllGroups
  let groupText = ''
  if (groupShown) {
    // 活动只对这一个组生效时直接写「仅 vip」，不再重复组名与限定。
    groupText =
      promoGroups?.length === 1
        ? t('Only {{groups}}', { groups: promoGroups[0] })
        : (offer.group as string)
  }
  let limitText = ''
  if (promoGroups && (groupShown ? promoGroups.length > 1 : true)) {
    limitText = t('Selected groups only')
  }
  // 上新特惠与卡片标题的红色「上新」徽标重复；运营配置的 campaign 活动名保留。
  const promoName =
    activePromo && kind !== 'promo' && activePromo.source !== 'new_model'
      ? promoLabel(activePromo, t)
      : ''
  const fullPromoName =
    activePromo && kind !== 'promo' ? promoLabel(activePromo, t) : ''
  const personal = offer.source === 'personal' ? t('Your discount') : ''
  let aboveGroup = ''
  if (offer.aboveGroupPrice) {
    aboveGroup = showFold
      ? `${t('Above group price')} · ${t('{{fold}} fold', { fold: formatFold(offer.baseRatio) })}`
      : `${t('Above group price')} · ${Number(offer.baseRatio.toFixed(2))}×`
  }
  let remaining = ''
  let shortRemaining = ''
  if (activePromo && left) {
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
  const retiring = props.urgent ? t('Retiring') : ''
  let fullLimit = ''
  if (promoGroups && !(promoGroups.length === 1 && groupShown)) {
    fullLimit = t('Only {{groups}}', { groups: promoGroups.join(', ') })
  }

  type MetaPart = { key: string; text: string; className?: string }
  const meta: MetaPart[] = []
  if (groupText) {
    meta.push({
      key: 'group',
      text: groupText,
      className:
        groupText === offer.group
          ? 'plaza-offer__group font-mono'
          : 'plaza-offer__group',
    })
  }
  if (limitText) meta.push({ key: 'limit', text: limitText })
  if (promoName) {
    meta.push({
      key: 'promo',
      text: promoName,
      className: 'plaza-offer__promo',
    })
  }
  if (personal) meta.push({ key: 'personal', text: personal })
  if (remaining) meta.push({ key: 'remaining', text: remaining })
  if (retiring && props.showRetiring !== false) {
    meta.push({ key: 'retiring', text: retiring })
  }

  const title = [
    stub,
    titleLead,
    foldText,
    groupText,
    fullLimit || limitText,
    fullPromoName,
    personal,
    aboveGroup,
    remaining,
    retiring,
  ]
    .filter(Boolean)
    .join(' · ')

  const warning =
    props.showMeta !== false && offer.aboveGroupPrice ? aboveGroup : ''

  return (
    <span className='plaza-offer flex max-w-full min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1'>
      <Badge
        variant='outline'
        data-promo-theme={activePromo ? promoTheme(activePromo) : 'default'}
        data-offer={kind}
        data-urgent={props.urgent}
        title={title}
        className='plaza-promo h-[22px] max-w-full min-w-0 flex-none justify-start gap-0 px-2 py-0 leading-none'
      >
        {stub && <span className='plaza-promo__stub'>{stub}</span>}
        <strong className='min-w-4 truncate'>{main}</strong>
      </Badge>
      {props.showMeta !== false && meta.length > 0 && (
        <span className='plaza-offer__meta' title={title}>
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
                    {/* 容器窄于 220px（表格价格列）改用短倒计时，避免截成
                        「剩余 4 …」；常规卡片容器 ≥266px，始终给完整形式。 */}
                    <span className='@max-[220px]/offer:sr-only'>
                      {part.text}
                    </span>
                    <span
                      className='hidden @max-[220px]/offer:inline'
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
      {warning && (
        <span className='plaza-offer__warning text-destructive basis-full text-xs leading-tight'>
          {warning}
        </span>
      )}
    </span>
  )
}
