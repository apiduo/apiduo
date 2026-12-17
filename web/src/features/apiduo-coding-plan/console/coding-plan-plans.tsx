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
} from '../lib/format'
import type { CodingPlanPublicView } from '../types'
import { CodingPlanTagList } from './coding-plan-tags'

function CodingPlanCard(props: {
  plan: CodingPlanPublicView
  featured: boolean
  onPurchase: () => void
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const { plan, featured } = props
  const limitReached =
    plan.max_purchase_per_user > 0 &&
    plan.purchased_count >= plan.max_purchase_per_user
  const shortWindow = formatCodingWindowDuration(
    plan.coding_window_short_seconds,
    t
  )
  const longWindow = formatCodingWindowDuration(
    plan.coding_window_long_seconds,
    t
  )

  const rows: { label: string; value: string }[] = [
    {
      label: t('Monthly quota'),
      value: money.formatQuota(plan.total_amount),
    },
    {
      label: `${t('Short window quota')} (${shortWindow})`,
      value: money.formatQuota(plan.coding_window_5h_quota),
    },
    {
      label: `${t('Long window quota')} (${longWindow})`,
      value: money.formatQuota(plan.coding_window_week_quota),
    },
    {
      label: t('Concurrency limit'),
      value: String(plan.coding_concurrency_limit),
    },
    { label: t('Token limit'), value: String(plan.coding_token_limit) },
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
    <div className={`cs-plan${featured ? ' cs-plan--hot' : ''}`}>
      <div className='cs-plan-body'>
        <div>
          <div className='cs-plan-name'>{plan.title}</div>
          {plan.subtitle ? (
            <div className='cs-plan-sub'>{plan.subtitle}</div>
          ) : null}
          <div className='cs-plan-price'>
            <strong>{money.formatPrice(plan.price_amount)}</strong>
            <span>/ {formatCodingPlanDuration(plan, t)}</span>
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
          <div className='cs-tags-label'>{t('Protocols')}</div>
          <CodingPlanTagList items={plan.coding_protocols} />
        </div>
        <div className='cs-plan-section'>
          <div className='cs-tags-label'>{t('Models')}</div>
          <CodingPlanTagList items={plan.coding_model_prefixes} />
        </div>

        <div className='cs-plan-cta'>
          <Button
            type='button'
            className={featured ? 'cs-btn-glow' : undefined}
            disabled={limitReached}
            onClick={props.onPurchase}
          >
            {limitReached ? t('Purchase limit reached') : t('Subscribe Now')}
          </Button>
          {limitReached && (
            <p className='text-muted-foreground mt-1.5 text-center text-[11px]'>
              {plan.purchased_count}/{plan.max_purchase_per_user}
            </p>
          )}
        </div>
      </div>
    </div>
  )
}

export function CodingPlanPlansGrid(props: {
  plans: CodingPlanPublicView[]
  onPurchase: (plan: CodingPlanPublicView) => void
}) {
  const featuredId = props.plans.length > 1 ? props.plans[1]?.id : null
  return (
    <div className='cs-plan-grid'>
      {props.plans.map((plan) => (
        <CodingPlanCard
          key={plan.id}
          plan={plan}
          featured={plan.id === featuredId}
          onPurchase={() => props.onPurchase(plan)}
        />
      ))}
    </div>
  )
}

/** 套餐列表区：标题 + 说明 + 卡片网格；无在售档位时给空态提示。 */
export function CodingPlanPlansSection(props: {
  displayName: string
  plans: CodingPlanPublicView[]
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
          onPurchase={props.onPurchase}
        />
      )}
    </section>
  )
}
