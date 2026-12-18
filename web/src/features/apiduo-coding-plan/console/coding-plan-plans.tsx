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
import type { TFunction } from 'i18next'
import { Check, Network } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { useCodingPlanMoney } from '../lib/currency'
import {
  formatCodingPlanDuration,
  formatCodingWindowDuration,
  formatCodingShortWindowExemption,
} from '../lib/format'
import {
  resolveCodingPlanPurchaseContext,
  type CodingPlanRelation,
} from '../lib/plan-relation'
import { groupCodingPlanOffers, promoBaseTitle } from '../lib/promo'
import { isTeamPackPlan } from '../lib/team-pack'
import {
  formatCodingPlanMultiplier,
  resolveCodingPlanValue,
} from '../lib/value'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanPublicView,
} from '../types'
import { CodingPlanModelTags } from './coding-plan-tags'

function planCtaLabel(
  plan: CodingPlanPublicView,
  offerPlan: CodingPlanPublicView,
  relation: CodingPlanRelation,
  t: TFunction
): string {
  const limitReached =
    offerPlan.max_purchase_per_user > 0 &&
    offerPlan.purchased_count >= offerPlan.max_purchase_per_user
  if (limitReached) return t('Purchase limit reached')
  if (relation === 'renew') return t('Renew')
  if (relation === 'upgrade') {
    return t('Upgrade to {{title}}', { title: plan.title })
  }
  return t('Subscribe Now')
}

function CodingPlanCard(props: {
  plan: CodingPlanPublicView
  /** 合并到该档位展示的首月特价 SKU；展示其价格，点击购买时用它下单。 */
  promo?: CodingPlanPublicView
  /** 独立成卡的首月特价 SKU：无合并基础档时仍展示「首月特价」角标。 */
  promoTag?: boolean
  featured: boolean
  relation: CodingPlanRelation
  onPurchase: () => void
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const { plan, promo, featured, relation } = props
  const offerPlan = promo ?? plan
  const limitReached =
    offerPlan.max_purchase_per_user > 0 &&
    offerPlan.purchased_count >= offerPlan.max_purchase_per_user
  const isCurrent = relation === 'renew'
  const ctaLabel = planCtaLabel(plan, offerPlan, relation, t)
  const shortWindow = formatCodingWindowDuration(
    plan.coding_window_short_seconds,
    t
  )
  const longWindow = formatCodingWindowDuration(
    plan.coding_window_long_seconds,
    t
  )
  const shortWindowExemption = formatCodingShortWindowExemption(plan, t)
  const value = resolveCodingPlanValue(offerPlan, money.quotaPerUnit)
  const showValue = value !== null && value.multiplier >= 1
  const subtitle = promo?.subtitle || plan.subtitle

  const rows: { label: string; value: string }[] = [
    {
      label: t('Monthly quota'),
      value: money.formatQuota(plan.total_amount),
    },
    shortWindowExemption === null
      ? {
          label: `${t('Short window quota')} (${shortWindow})`,
          value: money.formatQuota(plan.coding_window_5h_quota),
        }
      : {
          label: t('Short window quota'),
          value: shortWindowExemption,
        },
    {
      label: `${t('Long window quota')} (${longWindow})`,
      value: money.formatQuota(plan.coding_window_week_quota),
    },
    {
      label: t('Concurrency limit'),
      value: String(plan.coding_concurrency_limit),
    },
  ]
  if (plan.coding_rpm_limit > 0) {
    rows.push({
      label: t('Requests per minute'),
      value: String(plan.coding_rpm_limit),
    })
  }
  if (plan.coding_reset_limit > 0) {
    rows.push({
      label: t('Included resets'),
      value: String(plan.coding_reset_limit),
    })
  }

  return (
    <div
      className={`cs-plan${featured ? ' cs-plan--hot' : ''}${isCurrent ? ' cs-plan--current' : ''}`}
    >
      <div className='cs-plan-body'>
        <div>
          <div className='cs-plan-head'>
            <div className='cs-plan-name'>{plan.title}</div>
            {promo || props.promoTag ? (
              <span className='cs-pill cs-plan-promo'>
                {t('First-month offer')}
              </span>
            ) : null}
            {showValue && value ? (
              <span className='cs-pill cs-plan-mult' title={t('Quota value')}>
                ×{formatCodingPlanMultiplier(value.multiplier)}
              </span>
            ) : null}
            {isCurrent ? (
              <span className='cs-pill cs-pill--live cs-plan-badge'>
                <span className='cs-pill-dot' aria-hidden />
                {t('Current plan')}
              </span>
            ) : null}
          </div>
          {subtitle ? <div className='cs-plan-sub'>{subtitle}</div> : null}
          <div className='cs-plan-price'>
            <strong>{money.formatPrice(offerPlan.price_amount)}</strong>
            {promo ? (
              <s className='cs-plan-orig'>
                {money.formatPrice(plan.price_amount)}
              </s>
            ) : null}
            <span>/ {formatCodingPlanDuration(plan, t)}</span>
            {showValue && value && value.savingsPercent > 0 ? (
              <span className='cs-plan-save'>
                {t('Save {{percent}}%', { percent: value.savingsPercent })}
              </span>
            ) : null}
          </div>
        </div>

        <dl className='cs-plan-rows'>
          {rows.map((row) => (
            <div key={row.label} className='cs-plan-row'>
              <dt>{row.label}</dt>
              <dd>{row.value}</dd>
            </div>
          ))}
        </dl>

        <div className='cs-plan-section'>
          <div className='cs-tags-label'>{t('Models')}</div>
          <CodingPlanModelTags plan={plan} />
        </div>

        <div className='cs-plan-cta'>
          <Button
            type='button'
            className={featured ? 'cs-btn-glow' : undefined}
            disabled={limitReached}
            onClick={props.onPurchase}
          >
            {ctaLabel}
          </Button>
          {limitReached && (
            <p className='text-muted-foreground mt-1.5 text-center text-[11px]'>
              {offerPlan.purchased_count}/{offerPlan.max_purchase_per_user}
            </p>
          )}
        </div>
      </div>
    </div>
  )
}

function TeamPackCard(props: {
  plan: CodingPlanPublicView
  promo?: CodingPlanPublicView
  relation: CodingPlanRelation
  onPurchase: () => void
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const { plan, promo, relation } = props
  const offerPlan = promo ?? plan
  const isCurrent = relation === 'renew'
  const limitReached =
    offerPlan.max_purchase_per_user > 0 &&
    offerPlan.purchased_count >= offerPlan.max_purchase_per_user
  const ctaLabel = planCtaLabel(plan, offerPlan, relation, t)
  const shortWindow = formatCodingWindowDuration(
    plan.coding_window_short_seconds,
    t
  )
  const longWindow = formatCodingWindowDuration(
    plan.coding_window_long_seconds,
    t
  )
  const shortWindowExemption = formatCodingShortWindowExemption(plan, t)
  const value = resolveCodingPlanValue(offerPlan, money.quotaPerUnit)
  const showValue = value !== null && value.multiplier >= 1
  const subtitle = promo?.subtitle || plan.subtitle
  const rows: { label: string; value: string }[] = [
    {
      label: t('Monthly quota'),
      value: money.formatQuota(plan.total_amount),
    },
    shortWindowExemption === null
      ? {
          label: `${t('Short window quota')} (${shortWindow})`,
          value: money.formatQuota(plan.coding_window_5h_quota),
        }
      : {
          label: t('Short window quota'),
          value: shortWindowExemption,
        },
    {
      label: `${t('Long window quota')} (${longWindow})`,
      value: money.formatQuota(plan.coding_window_week_quota),
    },
    {
      label: t('Concurrency limit'),
      value: String(plan.coding_concurrency_limit),
    },
  ]
  if (plan.coding_rpm_limit > 0) {
    rows.push({
      label: t('Requests per minute'),
      value: String(plan.coding_rpm_limit),
    })
  }
  if (plan.coding_reset_limit > 0) {
    rows.push({
      label: t('Included resets'),
      value: String(plan.coding_reset_limit),
    })
  }
  const features = [
    {
      title: t('Shared by the team'),
      desc: t('Team members share one quota pool and draw from it as needed.'),
    },
    {
      title: t('Flexible usage'),
      desc: t('No fixed seats to assign, so quota is never left idle.'),
    },
    {
      title: t('Centralized management'),
      desc: t(
        'One owner buys once and manages quota, tokens and usage in one place.'
      ),
    },
    {
      title: t('Quick onboarding'),
      desc: t(
        'Create team tokens right after purchase and connect your tools.'
      ),
    },
  ]

  return (
    <div className='cs-team'>
      <div className='cs-team-main'>
        <div className='cs-team-info'>
          <div className='cs-team-head'>
            <h3 className='cs-team-name'>
              {plan.title} {t('Shared Pack')}
            </h3>
            {promo ? (
              <span className='cs-pill cs-plan-promo'>
                {t('First-month offer')}
              </span>
            ) : null}
            {showValue && value ? (
              <span className='cs-pill cs-plan-mult' title={t('Quota value')}>
                ×{formatCodingPlanMultiplier(value.multiplier)}
              </span>
            ) : null}
            {showValue && value && value.savingsPercent > 0 ? (
              <span className='cs-plan-save'>
                {t('Save {{percent}}%', { percent: value.savingsPercent })}
              </span>
            ) : null}
            {isCurrent ? (
              <span className='cs-pill cs-pill--live cs-plan-badge'>
                <span className='cs-pill-dot' aria-hidden />
                {t('Current plan')}
              </span>
            ) : null}
          </div>
          {subtitle ? <div className='cs-team-sub'>{subtitle}</div> : null}
          <div className='cs-team-price'>
            <strong>{money.formatPrice(offerPlan.price_amount)}</strong>
            {promo ? (
              <s className='cs-plan-orig'>
                {money.formatPrice(plan.price_amount)}
              </s>
            ) : null}
            <span>/ {formatCodingPlanDuration(plan, t)}</span>
          </div>
          <dl className='cs-team-rows'>
            {rows.map((row) => (
              <div key={row.label} className='cs-plan-row'>
                <dt>{row.label}</dt>
                <dd>{row.value}</dd>
              </div>
            ))}
          </dl>
          <div className='cs-plan-section'>
            <div className='cs-tags-label'>{t('Models')}</div>
            <CodingPlanModelTags plan={plan} />
          </div>
          <div className='cs-team-cta'>
            <Button
              type='button'
              className='cs-btn-glow'
              disabled={limitReached}
              onClick={props.onPurchase}
            >
              {ctaLabel}
            </Button>
            {limitReached ? (
              <p className='text-muted-foreground mt-1.5 text-center text-[11px]'>
                {offerPlan.purchased_count}/{offerPlan.max_purchase_per_user}
              </p>
            ) : null}
          </div>
        </div>
        <div className='cs-team-art' aria-hidden='true'>
          <svg
            className='cs-team-lines'
            viewBox='0 0 220 130'
            fill='none'
            preserveAspectRatio='none'
          >
            <path d='M44 65 H68 C84 65 84 19 100 19' />
            <path d='M44 65 H116' />
            <path d='M44 65 H68 C84 65 84 111 100 111' />
            <circle cx='68' cy='65' r='3' />
          </svg>
          <span className='cs-team-hub'>
            <Network size={20} />
          </span>
          <span className='cs-team-node'>Members</span>
          <span className='cs-team-node cs-team-node--primary'>MEMBERS</span>
          <span className='cs-team-node cs-team-node--end'>Management</span>
        </div>
      </div>
      <ul className='cs-team-feats'>
        {features.map((feature) => (
          <li key={feature.title}>
            <span className='cs-team-feat-title'>
              <Check aria-hidden='true' />
              {feature.title}
            </span>
            <p>{feature.desc}</p>
          </li>
        ))}
      </ul>
    </div>
  )
}

export function CodingPlanPlansGrid(props: {
  plans: CodingPlanPublicView[]
  subscriptions?: CodingPlanCurrentSubscription[]
  onPurchase: (plan: CodingPlanPublicView) => void
}) {
  const subscriptions = props.subscriptions ?? []
  const offerGroups = groupCodingPlanOffers(props.plans)
  // 主力套餐（不含独立首月特价 SKU、不含团队共享包）排前：第一排固定为 4 个主力档
  // （Lite / Pro / Max / Ultra 等）；独立首月特价 SKU 紧随其后；团队共享包作为整行横幅垫底。
  const primaryGroups = offerGroups.filter(
    (group) =>
      !isTeamPackPlan(group.base) && promoBaseTitle(group.base.title) === null
  )
  const promoGroups = offerGroups.filter(
    (group) =>
      !isTeamPackPlan(group.base) && promoBaseTitle(group.base.title) !== null
  )
  const teamGroups = offerGroups.filter((group) => isTeamPackPlan(group.base))
  const featuredId = primaryGroups.length > 1 ? primaryGroups[1]?.base.id : null
  const relationOf = (
    group: (typeof offerGroups)[number]
  ): CodingPlanRelation => {
    // 当前订阅买的是这一档（含合并进来的首月特价 SKU）时，卡片标记「当前套餐」并按续费处理；
    // 否则首月特价订阅会把基础档误判成 upgrade（100 > 59），且整页找不到当前套餐标记。
    const holdsTier = subscriptions.some(
      (subscription) =>
        subscription.plan_id === group.base.id ||
        (group.promoPlan !== undefined &&
          subscription.plan_id === group.promoPlan.id)
    )
    if (holdsTier) return 'renew'
    return resolveCodingPlanPurchaseContext(
      group.base,
      props.plans,
      subscriptions
    ).relation
  }
  return (
    <div className='cs-plan-grid'>
      {primaryGroups.map((group) => (
        <CodingPlanCard
          key={group.base.id}
          plan={group.base}
          promo={group.promo}
          featured={group.base.id === featuredId}
          relation={relationOf(group)}
          onPurchase={() => props.onPurchase(group.promo ?? group.base)}
        />
      ))}
      {promoGroups.map((group) => (
        <CodingPlanCard
          key={group.base.id}
          plan={group.base}
          promo={group.promo}
          promoTag
          featured={false}
          relation={relationOf(group)}
          onPurchase={() => props.onPurchase(group.promo ?? group.base)}
        />
      ))}
      {teamGroups.map((group) => (
        <TeamPackCard
          key={group.base.id}
          plan={group.base}
          promo={group.promo}
          relation={relationOf(group)}
          onPurchase={() => props.onPurchase(group.promo ?? group.base)}
        />
      ))}
    </div>
  )
}

/** 套餐列表区：标题 + 说明 + 卡片网格；无在售档位时给空态提示。 */
export function CodingPlanPlansSection(props: {
  displayName: string
  plans: CodingPlanPublicView[]
  subscriptions?: CodingPlanCurrentSubscription[]
  onPurchase: (plan: CodingPlanPublicView) => void
}) {
  const { t } = useTranslation()
  return (
    <section className='flex flex-col gap-3'>
      <div>
        <h3 className='text-sm font-semibold'>{t('Plans')}</h3>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Each plan is limited by monthly quota, rolling windows, concurrency slots and token count.'
          )}
        </p>
      </div>
      {props.plans.length === 0 ? (
        <p className='text-muted-foreground text-sm'>
          {t('No {{name}} plans are on sale yet.', {
            name: props.displayName,
          })}
        </p>
      ) : (
        <CodingPlanPlansGrid
          plans={props.plans}
          subscriptions={props.subscriptions}
          onPurchase={props.onPurchase}
        />
      )}
    </section>
  )
}
