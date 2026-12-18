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
import { groupCodingPlanOffers } from '../lib/promo'
import {
  formatCodingPlanMultiplier,
  resolveCodingPlanValue,
} from '../lib/value'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanPublicView,
} from '../types'
import { CodingPlanModelTags } from './coding-plan-tags'

function CodingPlanCard(props: {
  plan: CodingPlanPublicView
  /** 合并到该档位展示的首月特价 SKU；展示其价格，点击购买时用它下单。 */
  promo?: CodingPlanPublicView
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
  let ctaLabel = t('Subscribe Now')
  if (limitReached) {
    ctaLabel = t('Purchase limit reached')
  } else if (isCurrent) {
    ctaLabel = t('Renew')
  } else if (relation === 'upgrade') {
    ctaLabel = t('Upgrade to {{title}}', { title: plan.title })
  }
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

export function CodingPlanPlansGrid(props: {
  plans: CodingPlanPublicView[]
  subscriptions?: CodingPlanCurrentSubscription[]
  onPurchase: (plan: CodingPlanPublicView) => void
}) {
  const subscriptions = props.subscriptions ?? []
  const offerGroups = groupCodingPlanOffers(props.plans)
  const featuredId = offerGroups.length > 1 ? offerGroups[1]?.base.id : null
  return (
    <div className='cs-plan-grid'>
      {offerGroups.map((group) => {
        // 当前订阅买的是这一档（含合并进来的首月特价 SKU）时，卡片标记「当前套餐」并按续费处理；
        // 否则首月特价订阅会把基础档误判成 upgrade（100 > 59），且整页找不到当前套餐标记。
        const holdsTier = subscriptions.some(
          (subscription) =>
            subscription.plan_id === group.base.id ||
            (group.promoPlan !== undefined &&
              subscription.plan_id === group.promoPlan.id)
        )
        return (
          <CodingPlanCard
            key={group.base.id}
            plan={group.base}
            promo={group.promo}
            featured={group.base.id === featuredId}
            relation={
              holdsTier
                ? 'renew'
                : resolveCodingPlanPurchaseContext(
                    group.base,
                    props.plans,
                    subscriptions
                  ).relation
            }
            onPurchase={() => props.onPurchase(group.promo ?? group.base)}
          />
        )
      })}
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
