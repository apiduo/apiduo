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
import {
  Activity,
  CalendarClock,
  CalendarDays,
  CalendarRange,
  Layers,
  RotateCcw,
  Timer,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { formatTimestampToDate } from '@/lib/format'

import { useCodingPlanMoney } from '../lib/currency'
import { formatCodingWindowDuration } from '../lib/format'
import type { CodingPlanCurrentSubscription } from '../types'
import { CodingPlanTagList } from './coding-plan-tags'

function percentOf(used: number, total: number): number {
  if (total <= 0) return used > 0 ? 100 : 0
  return Math.min(100, Math.max(0, Math.round((used / total) * 100)))
}

/** 进度条填充色由卡片的 --cs-accent 决定；用量 ≥90% 时强制转到警示红。 */
function fillClass(percent: number): string {
  return percent >= 90 ? 'cs-bar-fill is-danger' : 'cs-bar-fill'
}

function QuotaCard(props: {
  testId: string
  tone: 'violet' | 'cyan' | 'emerald' | 'amber'
  icon: LucideIcon
  label: string
  detail?: string
  used: number
  total: number
  footnote: string
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const Icon = props.icon
  const percent = percentOf(props.used, props.total)
  const remaining = Math.max(props.total - props.used, 0)

  return (
    <div
      data-testid={props.testId}
      className={`cs-metric cs-metric--${props.tone}`}
    >
      <div className='cs-metric-head'>
        <span className='cs-metric-icon'>
          <Icon className='size-4' aria-hidden />
        </span>
        <span className='cs-metric-label'>{props.label}</span>
        {props.detail ? (
          <span className='cs-metric-detail'>{props.detail}</span>
        ) : null}
        <span className='cs-metric-pct'>{percent}%</span>
      </div>

      <div className='cs-metric-value'>
        <strong>{money.formatQuota(props.used)}</strong>
        <span>/ {money.formatQuota(props.total)}</span>
      </div>

      <div
        className='cs-bar'
        role='progressbar'
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
      >
        <div className={fillClass(percent)} style={{ width: `${percent}%` }} />
      </div>

      <div className='cs-metric-foot'>
        <span>
          {t('Remaining')}: <b>{money.formatQuota(remaining)}</b>
        </span>
        <span>{props.footnote}</span>
      </div>
    </div>
  )
}

function ConcurrencyCard(props: { current: CodingPlanCurrentSubscription }) {
  const { t } = useTranslation()
  const { current } = props
  const limit = Math.max(current.coding_concurrency_limit, 0)
  const active = Math.max(current.concurrency_active, 0)
  const percent = percentOf(active, limit)
  const showSlots = limit > 0 && limit <= 12

  return (
    <div
      data-testid={`quota-concurrency-${current.user_subscription_id}`}
      className='cs-metric cs-metric--amber'
    >
      <div className='cs-metric-head'>
        <span className='cs-metric-icon'>
          <Activity className='size-4' aria-hidden />
        </span>
        <span className='cs-metric-label'>{t('Concurrency limit')}</span>
        <span className='cs-metric-pct'>{percent}%</span>
      </div>

      <div className='cs-metric-value'>
        <strong>{`${active} / ${limit}`}</strong>
      </div>

      {showSlots ? (
        <div className='cs-bar' aria-hidden>
          {Array.from({ length: limit }, (_, index) => (
            <span
              key={index}
              className={index < active ? 'cs-slot is-on' : 'cs-slot'}
            />
          ))}
        </div>
      ) : (
        <div
          className='cs-bar'
          role='progressbar'
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={percent}
        >
          <div
            className={fillClass(percent)}
            style={{ width: `${percent}%` }}
          />
        </div>
      )}

      <div className='cs-metric-foot'>
        <span>
          {t('Token limit')}: <b>{current.coding_token_limit}</b>
        </span>
        <span>{t('In-flight requests')}</span>
      </div>
    </div>
  )
}

function ResetStrip(props: {
  current: CodingPlanCurrentSubscription
  onReset: () => void
}) {
  const { t } = useTranslation()
  const { current } = props
  return (
    <div className='cs-reset'>
      <div className='flex min-w-0 items-center gap-3'>
        <span className='cs-reset-icon'>
          <RotateCcw className='size-4' aria-hidden />
        </span>
        <div className='min-w-0'>
          <div className='cs-reset-title'>
            {t('Reset credits')}
            <b>
              {current.reset_remaining} / {current.reset_total}
            </b>
          </div>
          <div className='cs-reset-note'>
            {t(
              'Resets both rolling windows to zero. Monthly quota is not restored.'
            )}
          </div>
        </div>
      </div>
      <Button
        type='button'
        size='sm'
        variant='outline'
        className='cs-btn-ghost'
        disabled={current.reset_remaining <= 0}
        onClick={props.onReset}
      >
        {t('Reset window usage')}
      </Button>
    </div>
  )
}

function RateLimitStrip(props: { current: CodingPlanCurrentSubscription }) {
  const { t } = useTranslation()
  const { current } = props
  return (
    <div className='cs-reset'>
      <div className='flex min-w-0 items-center gap-3'>
        <span className='cs-reset-icon'>
          <Zap className='size-4' aria-hidden />
        </span>
        <div className='min-w-0'>
          <div className='cs-reset-title'>
            {t('Requests per minute')}
            <b>
              {current.rpm_used} / {current.coding_rpm_limit}
            </b>
          </div>
          <div className='cs-reset-note'>
            {t(
              'Sliding 60-second window. Requests above the limit return 429.'
            )}
          </div>
        </div>
      </div>
    </div>
  )
}

function SubscriptionOverview(props: {
  current: CodingPlanCurrentSubscription
  displayName: string
  onReset: () => void
}) {
  const { t } = useTranslation()
  const { current, displayName } = props
  const shortWindow = formatCodingWindowDuration(
    current.coding_window_short_seconds,
    t
  )
  const longWindow = formatCodingWindowDuration(
    current.coding_window_long_seconds,
    t
  )
  const endDate = formatTimestampToDate(current.end_time).slice(0, 10)

  return (
    <section className='flex flex-col gap-3'>
      <div className='cs-hero'>
        <div className='cs-hero-in'>
          <div className='cs-hero-row'>
            <div className='flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2'>
              <h3 className='cs-hero-title'>
                {current.plan_title || displayName}
              </h3>
              <span className='cs-pill cs-pill--live'>
                <span className='cs-pill-dot' aria-hidden />
                {t('Active')}
              </span>
            </div>
            <span className='cs-hero-meta'>
              <CalendarClock className='size-3.5' aria-hidden />
              {t('Valid')}: {formatTimestampToDate(current.start_time)} ~{' '}
              {formatTimestampToDate(current.end_time)}
            </span>
          </div>
          <p className='cs-hero-note'>
            {t(
              'Limits below were captured when the subscription was purchased.'
            )}
          </p>
        </div>
      </div>

      <div className='cs-metrics'>
        <QuotaCard
          testId={`quota-monthly-${current.user_subscription_id}`}
          tone='violet'
          icon={CalendarRange}
          label={t('Monthly quota')}
          used={current.amount_used}
          total={current.amount_total}
          footnote={`${t('Valid')} ${endDate}`}
        />
        <QuotaCard
          testId={`quota-short-${current.user_subscription_id}`}
          tone='cyan'
          icon={Timer}
          label={t('Short window quota')}
          detail={shortWindow}
          used={current.window_5h_used}
          total={current.coding_window_5h_quota}
          footnote={t('Rolling window · last {{window}}', {
            window: shortWindow,
          })}
        />
        <QuotaCard
          testId={`quota-long-${current.user_subscription_id}`}
          tone='emerald'
          icon={CalendarDays}
          label={t('Long window quota')}
          detail={longWindow}
          used={current.window_week_used}
          total={current.coding_window_week_quota}
          footnote={t('Rolling window · last {{window}}', {
            window: longWindow,
          })}
        />
        <ConcurrencyCard current={current} />
      </div>

      {current.coding_rpm_limit > 0 ? (
        <RateLimitStrip current={current} />
      ) : null}

      {current.reset_total > 0 ? (
        <ResetStrip current={current} onReset={props.onReset} />
      ) : null}

      <div className='cs-tags-panel'>
        <div className='cs-plan-section'>
          <div className='cs-tags-label'>{t('Protocols')}</div>
          <CodingPlanTagList items={current.coding_protocols} />
        </div>
        <div className='cs-plan-section'>
          <div className='cs-tags-label'>{t('Models')}</div>
          <CodingPlanTagList items={current.coding_model_prefixes} />
        </div>
      </div>
    </section>
  )
}

/** 概览：每份生效订阅一张套餐状态条 + 四张额度卡 + 重置条 + 权益标签。 */
export function CodingPlanOverview(props: {
  displayName: string
  subscriptions: CodingPlanCurrentSubscription[]
  onReset: (subscription: CodingPlanCurrentSubscription) => void
}) {
  const { t } = useTranslation()
  if (props.subscriptions.length === 0) return null

  return (
    <div className='flex flex-col gap-5'>
      {props.subscriptions.length > 1 ? (
        <div className='flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1'>
          <h3 className='text-sm font-semibold'>
            {t('Active subscriptions')} ({props.subscriptions.length})
          </h3>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Each subscription has its own quotas, windows and concurrency.'
            )}
          </p>
        </div>
      ) : null}
      {props.subscriptions.map((subscription) => (
        <SubscriptionOverview
          key={subscription.user_subscription_id}
          current={subscription}
          displayName={props.displayName}
          onReset={() => props.onReset(subscription)}
        />
      ))}
    </div>
  )
}

/** 未订阅时的空态卡（下方由控制台接套餐列表）。 */
export function CodingPlanEmptyState(props: { displayName: string }) {
  const { t } = useTranslation()
  return (
    <div className='cs-empty'>
      <span className='cs-empty-icon'>
        <Layers className='size-5' aria-hidden />
      </span>
      <h3 className='cs-empty-title'>
        {t('No active {{name}} subscription', {
          name: props.displayName,
        })}
      </h3>
      <p className='cs-empty-desc'>
        {t(
          '{{name}} quotas, windows and concurrency appear here after purchase.',
          { name: props.displayName }
        )}
      </p>
    </div>
  )
}
