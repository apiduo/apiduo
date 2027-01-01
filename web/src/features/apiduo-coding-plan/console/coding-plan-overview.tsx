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
import dayjs from 'dayjs'
import type { TFunction } from 'i18next'
import {
  Activity,
  ArrowRight,
  CalendarClock,
  CalendarDays,
  CalendarRange,
  ChartColumn,
  Gauge,
  KeyRound,
  Layers,
  RotateCcw,
  Sparkles,
  Terminal,
  Timer,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import { useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { formatTimestampToDate } from '@/lib/format'

import type { CodingPlanTab } from '../lib/console-tab'
import { useCodingPlanMoney } from '../lib/currency'
import {
  resolveSitePoolKind,
  sitePoolFootnote,
  sitePoolKindLabel,
  sitePoolPriorityBadgeLabel,
  sortSitePoolsByDeductionOrder,
} from '../lib/credit-pools'
import {
  formatCodingWindowDuration,
  formatShortDuration,
  formatCodingShortWindowExemption,
} from '../lib/format'
import type { CodingPlanCurrentSubscription } from '../types'
import { CodingPlanModelTags } from './coding-plan-tags'
import { SitePoolBalanceOverview } from './site-pool-balance-overview'
import { CodingPlanUsagePanel } from './coding-plan-usage-panel'

function percentOf(used: number, total: number): number {
  if (total <= 0) return used > 0 ? 100 : 0
  return Math.min(100, Math.max(0, Math.round((used / total) * 100)))
}

/** 进度条填充色由卡片的 --cs-accent 决定；用量 ≥90% 时强制转到警示红。 */
function fillClass(percent: number): string {
  return percent >= 90 ? 'cs-bar-fill is-danger' : 'cs-bar-fill'
}

/** 多份生效订阅的区分色：Apple 深色系统色，只做识别标记，不承载业务语义。 */
const SUBSCRIPTION_ACCENTS = [
  '#0a84ff',
  '#bf5af2',
  '#ff9f0a',
  '#30d158',
  '#64d2ff',
  '#ff375f',
] as const

/**
 * 每 30 秒推进一次的「当前时间」（秒），驱动滚动窗口倒计时与剩余天数。
 * 只在有订阅时挂载，避免空态页空跑定时器。
 */
function useNowSec(intervalMs = 30_000): number {
  const [now, setNow] = useState(() => Math.floor(Date.now() / 1000))
  useEffect(() => {
    const timer = window.setInterval(
      () => setNow(Math.floor(Date.now() / 1000)),
      intervalMs
    )
    return () => window.clearInterval(timer)
  }, [intervalMs])
  return now
}

function formatClock(timestamp: number): string {
  return dayjs(timestamp * 1000).format('HH:mm')
}

function UnavailableGateMetric(props: {
  testId: string
  tone: string
  label: string
  icon: LucideIcon
}) {
  const { t } = useTranslation()
  const Icon = props.icon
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
      </div>
      <p className='cs-panel-desc'>{t('Temporarily unavailable')}</p>
    </div>
  )
}

function QuotaCard(props: {
  available?: boolean
  testId: string
  tone: 'violet' | 'cyan' | 'emerald' | 'amber'
  icon: LucideIcon
  label: string
  detail?: string
  used: number
  total: number
  footLeft?: ReactNode
  footRight?: ReactNode
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const Icon = props.icon
  if (props.available === false) return <UnavailableGateMetric {...props} />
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
        <strong>{money.formatQuota(remaining)}</strong>
        <span>{t('Remaining')}</span>
      </div>

      <div className='cs-metric-used'>
        <span>{t('Used')}</span>
        <b>{money.formatQuota(props.used)}</b>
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
        {props.footLeft ?? <span />}
        {props.footRight ?? null}
      </div>
    </div>
  )
}

/** 滚动窗口的释放倒计时：最早一笔用量滚出窗口后额度开始恢复。 */
function RollingWindowNote(props: {
  used: number
  releaseAt?: number
  resetAt?: number
  now: number
  t: TFunction
}): ReactNode {
  const { used, releaseAt, resetAt, now, t } = props
  if (used <= 0) {
    return <span>{t('No rolling usage yet')}</span>
  }
  if (!releaseAt || releaseAt <= 0) return <span />
  if (releaseAt > now) {
    return (
      <span
        title={
          resetAt && resetAt > 0
            ? t('Fully clears in {{time}}', {
                time: formatShortDuration(resetAt - now, t),
              })
            : undefined
        }
      >
        {t('Starts recovering in {{time}}', {
          time: formatShortDuration(releaseAt - now, t),
        })}
      </span>
    )
  }
  if (resetAt && resetAt > now) {
    return (
      <span title={`${formatClock(releaseAt)} ~ ${formatClock(resetAt)}`}>
        {t('Recovering now')}
      </span>
    )
  }
  return <span />
}

function ConcurrencyCard(props: { current: CodingPlanCurrentSubscription }) {
  const { t } = useTranslation()
  const { current } = props
  if (current.gate_available === false) {
    return (
      <UnavailableGateMetric
        testId={`quota-concurrency-${current.user_subscription_id}`}
        tone='amber'
        label={t('Concurrency limit')}
        icon={Activity}
      />
    )
  }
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
        <span>{t('In-flight requests')}</span>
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
      {active > limit && (
        <p className='text-muted-foreground mt-2 text-xs' role='status'>
          {t('In-flight requests release their slots as they finish.')}
        </p>
      )}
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
  const available = current.gate_available !== false
  const percent = percentOf(current.rpm_used, current.coding_rpm_limit)
  return (
    <div
      className='cs-reset cs-rpm'
      data-testid={`quota-rpm-${current.user_subscription_id}`}
    >
      <div className='flex min-w-0 flex-1 items-center gap-3'>
        <span className='cs-reset-icon'>
          <Zap className='size-4' aria-hidden />
        </span>
        <div className='min-w-0 flex-1'>
          <div className='cs-reset-title'>
            {t('Requests per minute')}
            <b>
              {available
                ? `${current.rpm_used} / ${current.coding_rpm_limit}`
                : t('Temporarily unavailable')}
            </b>
          </div>
          <div className='cs-reset-note'>
            {t(
              'Sliding 60-second window. Requests above the limit return 429.'
            )}
          </div>
        </div>
      </div>
      {available && (
        <div
          className='cs-bar cs-rpm-bar'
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
    </div>
  )
}

function SubscriptionHero(props: {
  current: CodingPlanCurrentSubscription
  displayName: string
  now: number
  ordinal: number
  total: number
}) {
  const { t } = useTranslation()
  const { current, now } = props
  const total = Math.max(current.end_time - current.start_time, 0)
  const elapsed = Math.min(Math.max(now - current.start_time, 0), total)
  const remaining = Math.max(current.end_time - now, 0)
  const daysLeft = Math.ceil(remaining / 86400)
  const timePercent = total > 0 ? Math.round((elapsed / total) * 100) : 100
  const endDate = formatTimestampToDate(current.end_time).slice(0, 10)

  return (
    <div className='cs-hero'>
      <div className='cs-hero-in'>
        <div className='cs-hero-row'>
          <div className='flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2'>
            {props.total > 1 ? (
              <span className='cs-sub-order'>
                {t('Subscription {{index}}', { index: props.ordinal })}
              </span>
            ) : null}
            <h3 className='cs-hero-title'>
              {current.plan_title || props.displayName}
            </h3>
            <span
              className='cs-pill'
              data-testid={`pool-kind-badge-${current.user_subscription_id}`}
            >
              {sitePoolKindLabel(resolveSitePoolKind(current), t)}
            </span>
            <span className='cs-pill cs-pill--live'>
              <span className='cs-pill-dot' aria-hidden />
              {t('Active')}
            </span>
          </div>
          <span className='cs-hero-meta'>
            <CalendarClock className='size-3.5' aria-hidden />
            <span>
              {t('Subscription #{{id}}', {
                id: current.user_subscription_id,
              })}
            </span>
            <span aria-hidden='true'>·</span>
            <span>
              {t('Valid')}: {formatTimestampToDate(current.start_time)} ~{' '}
              {formatTimestampToDate(current.end_time)}
            </span>
          </span>
        </div>
        <div className='cs-hero-bottom'>
          <p className='cs-hero-note'>
            {t(
              'Limits below were captured when the subscription was purchased.'
            )}
          </p>
          <div className='cs-hero-remain'>
            <span className='cs-hero-remain-days'>
              {t('{{count}} days left', { count: daysLeft })}
            </span>
            <span className='cs-hero-remain-track' aria-hidden>
              <span
                className='cs-hero-remain-fill'
                style={{ width: `${Math.min(100, Math.max(0, timePercent))}%` }}
              />
            </span>
            <span className='cs-hero-remain-date'>
              {t('Valid until {{date}}', { date: endDate })}
            </span>
          </div>
        </div>
      </div>
    </div>
  )
}

function SubscriptionOverview(props: {
  current: CodingPlanCurrentSubscription
  displayName: string
  now: number
  index: number
  total: number
  onReset: () => void
}) {
  const money = useCodingPlanMoney()
  const { t } = useTranslation()
  const { current, displayName, now } = props
  const shortWindow = formatCodingWindowDuration(
    current.coding_window_short_seconds,
    t
  )
  const longWindow = formatCodingWindowDuration(
    current.coding_window_long_seconds,
    t
  )
  const shortWindowExemption = formatCodingShortWindowExemption(current, t)
  const endDate = formatTimestampToDate(current.end_time).slice(0, 10)
  const grouped = props.total > 1
  const accentStyle = {
    '--cs-sub-accent':
      SUBSCRIPTION_ACCENTS[props.index % SUBSCRIPTION_ACCENTS.length],
  } as CSSProperties

  return (
    <section
      className={`cs-sub flex min-w-0 flex-col gap-3${grouped ? ' cs-sub--grouped' : ''}`}
      style={accentStyle}
      data-testid={`subscription-${current.user_subscription_id}`}
    >
      <SubscriptionHero
        current={current}
        displayName={displayName}
        now={now}
        ordinal={props.index + 1}
        total={props.total}
      />

      {current.gate_available === false && (
        <p className='cs-panel-desc' role='status'>
          {t('Gate status unavailable')}
        </p>
      )}
      <div className='cs-metrics'>
        <QuotaCard
          testId={`quota-monthly-${current.user_subscription_id}`}
          tone='violet'
          icon={CalendarRange}
          label={money.creditMode ? `${sitePoolKindLabel(resolveSitePoolKind(current), t)} · ${t('Remaining / Total')}` : t('Monthly quota')}
          used={current.amount_used}
          total={current.amount_total}
          footLeft={<span>{t('Valid until {{date}}', { date: endDate })}</span>}
          footRight={
            <span>
              <b>
                {t('{{count}} days left', {
                  count: Math.max(
                    0,
                    Math.ceil((current.end_time - now) / 86400)
                  ),
                })}
              </b>
            </span>
          }
        />
        {!money.creditMode && (shortWindowExemption === null || current.gate_available === false ? (
          <QuotaCard
            testId={`quota-short-${current.user_subscription_id}`}
            tone='cyan'
            icon={Timer}
            label={t('Short window quota')}
            available={current.gate_available}
            detail={shortWindow}
            used={current.window_5h_used}
            total={current.coding_window_5h_quota}
            footLeft={
              <RollingWindowNote
                used={current.window_5h_used}
                releaseAt={current.window_5h_release_at}
                resetAt={current.window_5h_reset_at}
                now={now}
                t={t}
              />
            }
            footRight={
              <span>
                {t('Rolling window · last {{window}}', { window: shortWindow })}
              </span>
            }
          />
        ) : (
          <div
            data-testid={`quota-short-${current.user_subscription_id}`}
            className='cs-metric cs-metric--cyan cs-metric--unlimited'
          >
            <div className='cs-metric-head'>
              <span className='cs-metric-icon'>
                <Timer className='size-4' aria-hidden />
              </span>
              <span className='cs-metric-label'>{t('Short window quota')}</span>
            </div>
            <div className='cs-metric-unlimited'>{shortWindowExemption}</div>
            <div className='cs-metric-foot'>
              <span>
                {t('Limited by the long window and monthly quotas only')}
              </span>
            </div>
          </div>
        ))}
        {!money.creditMode && (
        <QuotaCard
          testId={`quota-long-${current.user_subscription_id}`}
          tone='emerald'
          icon={CalendarDays}
          label={t('Long window quota')}
          available={current.gate_available}
          detail={longWindow}
          used={current.window_week_used}
          total={current.coding_window_week_quota}
          footLeft={
            <RollingWindowNote
              used={current.window_week_used}
              releaseAt={current.window_week_release_at}
              resetAt={current.window_week_reset_at}
              now={now}
              t={t}
            />
          }
          footRight={
            <span>
              {t('Rolling window · last {{window}}', { window: longWindow })}
            </span>
          }
        />
        )}
        {money.creditMode && (
          <div
            className='cs-metric cs-metric--emerald'
            data-testid={`credit-pool-info-${current.user_subscription_id}`}
            data-pool-kind={resolveSitePoolKind(current)}
          >
            <div className='cs-metric-head'>
              <span className='cs-metric-icon'>
                <Sparkles className='size-4' aria-hidden />
              </span>
              <span className='cs-metric-label'>
                {sitePoolKindLabel(resolveSitePoolKind(current), t)}
              </span>
            </div>
            <div className='cs-metric-unlimited'>
              {sitePoolPriorityBadgeLabel(resolveSitePoolKind(current), t)}
            </div>
            <div className='cs-metric-foot'>
              <span>{sitePoolFootnote(resolveSitePoolKind(current), t)}</span>
            </div>
          </div>
        )}
        <ConcurrencyCard current={current} />
      </div>

      {current.coding_rpm_limit > 0 ? (
        <RateLimitStrip current={current} />
      ) : null}

      {current.reset_total > 0 && !money.creditMode ? (
        <ResetStrip current={current} onReset={props.onReset} />
      ) : null}

      <div className='cs-tags-panel'>
        <div className='cs-plan-section'>
          <div className='cs-tags-label'>{t('Models')}</div>
          <CodingPlanModelTags plan={current} />
        </div>
      </div>
    </section>
  )
}

/** 概览：每份生效订阅一张套餐状态条 + 四张额度卡 + 重置条 + 用量看板 + 权益标签。 */
export function CodingPlanOverview(props: {
  displayName: string
  siteKey?: string
  subscriptions: CodingPlanCurrentSubscription[]
  onReset: (subscription: CodingPlanCurrentSubscription) => void
  onOpenTab?: (tab: CodingPlanTab) => void
}) {
  const { t } = useTranslation()
  const now = useNowSec()
  const { creditMode } = useCodingPlanMoney()
  if (props.subscriptions.length === 0 && !creditMode) return null
  const orderedSubs = creditMode
    ? sortSitePoolsByDeductionOrder(props.subscriptions)
    : props.subscriptions
  const total = orderedSubs.length

  return (
    <div className='flex flex-col gap-5'>
      <SitePoolBalanceOverview
        siteKey={props.siteKey || orderedSubs[0]?.site_key}
        onOpenTab={props.onOpenTab}
      />
      {total > 0 && total > 1 ? (
        <div className='flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1'>
          <h3 className='text-sm font-semibold'>
            {creditMode ? t('Active credit pools') : t('Active subscriptions')} ({total})
          </h3>
          <p className='text-muted-foreground text-xs' data-testid='multi-pool-note'>
            {creditMode
              ? t('One API key draws from all your pools on this site: monthly pool first, then annual pool, then top-up pool. Balances stay separate.')
              : `${t('Each subscription has its own quotas, windows and concurrency.')} ${t('Bind each token to one subscription; usage counts only against that subscription.')}`}
          </p>
        </div>
      ) : null}
      {orderedSubs.map((subscription, index) => (
        <SubscriptionOverview
          key={subscription.user_subscription_id}
          current={subscription}
          displayName={props.displayName}
          now={now}
          index={index}
          total={total}
          onReset={() => props.onReset(subscription)}
        />
      ))}
      {/* 用量分析是账号级汇总，放在所有订阅分组之后，避免看起来只属于最后一份订阅。 */}
      {props.onOpenTab && (
        <Button
          variant='outline'
          size='sm'
          className='cs-btn-ghost self-end'
          onClick={() => props.onOpenTab?.('usage')}
        >
          <ChartColumn aria-hidden />
          {t('View usage')}
        </Button>
      )}
      <CodingPlanUsagePanel onOpenTab={props.onOpenTab} />
    </div>
  )
}

/** 未订阅时的空态卡（下方由控制台接套餐列表或功能预览）。 */
export function CodingPlanEmptyState(props: { displayName: string }) {
  const { t } = useTranslation()
  return (
    <div className='cs-empty cs-empty--hero'>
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

/**
 * 空态 / 未开售时的产品预览：能力亮点 + 三步上手。
 * 订阅后概览页会被真实额度卡与用量看板替代，这里只在没有生效订阅时出现。
 */
export function CodingPlanShowcase(props: {
  displayName: string
  onOpenTab?: (tab: CodingPlanTab) => void
}) {
  const { t } = useTranslation()
  const features: { icon: LucideIcon; title: string; desc: string }[] = [
    {
      icon: Timer,
      title: t('Rolling quota windows'),
      desc: t(
        'Short and long windows cap bursts while keeping long sessions moving.'
      ),
    },
    {
      icon: Gauge,
      title: t('Concurrency & rate limits'),
      desc: t(
        'Live concurrency slots and per-minute request limits are shown in real time.'
      ),
    },
    {
      icon: KeyRound,
      title: t('Dedicated tokens'),
      desc: t(
        'Issue sk-coding- tokens scoped to your subscription and revoke them at any time.'
      ),
    },
    {
      icon: ChartColumn,
      title: t('Usage insights'),
      desc: t(
        'Daily trend, model breakdown and recent requests keep consumption visible.'
      ),
    },
  ]
  const steps: { title: string; desc: string }[] = [
    {
      title: t('Pick a plan'),
      desc: t(
        'Subscribe in Plans & renewal — limits are captured at purchase.'
      ),
    },
    {
      title: t('Create token'),
      desc: t('Issue a dedicated sk-coding- token bound to your subscription.'),
    },
    {
      title: t('Connect your client'),
      desc: t(
        'Point Claude Code, Codex CLI or any compatible tool at the Base URL.'
      ),
    },
  ]

  return (
    <div className='cs-showcase'>
      <section className='cs-panel'>
        <div className='cs-panel-head'>
          <div className='space-y-1'>
            <div className='cs-panel-title'>
              <span className='cs-panel-title-icon'>
                <Sparkles className='size-4' aria-hidden />
              </span>
              {t('Included with {{name}}', { name: props.displayName })}
            </div>
          </div>
        </div>
        <div className='cs-panel-body'>
          <div className='cs-feature-grid'>
            {features.map((feature) => {
              const Icon = feature.icon
              return (
                <div key={feature.title} className='cs-feature'>
                  <span className='cs-feature-icon'>
                    <Icon className='size-4' aria-hidden />
                  </span>
                  <div className='min-w-0'>
                    <div className='cs-feature-title'>{feature.title}</div>
                    <p className='cs-feature-desc'>{feature.desc}</p>
                  </div>
                </div>
              )
            })}
          </div>
        </div>
      </section>

      <section className='cs-panel'>
        <div className='cs-panel-head'>
          <div className='space-y-1'>
            <div className='cs-panel-title'>
              <span className='cs-panel-title-icon'>
                <Terminal className='size-4' aria-hidden />
              </span>
              {t('How it works')}
            </div>
          </div>
          {props.onOpenTab ? (
            <Button
              type='button'
              size='sm'
              variant='outline'
              className='cs-btn-ghost'
              onClick={() => props.onOpenTab?.('guide')}
            >
              {t('View integration guide')}
              <ArrowRight className='size-3.5' aria-hidden />
            </Button>
          ) : null}
        </div>
        <div className='cs-panel-body'>
          <ol className='cs-steps'>
            {steps.map((step, index) => (
              <li key={step.title} className='cs-step'>
                <span className='cs-step-index' aria-hidden>
                  {index + 1}
                </span>
                <div className='min-w-0'>
                  <div className='cs-step-title'>{step.title}</div>
                  <p className='cs-step-desc'>{step.desc}</p>
                </div>
              </li>
            ))}
          </ol>
        </div>
      </section>
    </div>
  )
}
