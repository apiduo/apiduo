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
import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  ChartColumn,
  Coins,
  KeyRound,
  RefreshCw,
  Terminal,
  TriangleAlert,
} from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'

import { CODING_PLAN_USAGE_QUERY_KEY, getCodingPlanUsage } from '../api'
import type { CodingPlanTab } from '../lib/console-tab'
import { useCodingPlanMoney } from '../lib/currency'
import {
  formatCompactCount,
  formatLatency,
  formatUsageTime,
} from '../lib/format'
import type { CodingPlanUsageDay, CodingPlanUsagePayload } from '../types'

type UsageMetric = 'requests' | 'tokens' | 'consumed'

const RANGE_OPTIONS = [7, 14] as const

const METRIC_OPTIONS: { id: UsageMetric; labelKey: string }[] = [
  { id: 'requests', labelKey: 'Requests' },
  { id: 'tokens', labelKey: 'Tokens' },
  { id: 'consumed', labelKey: 'Quota' },
]

function dayValue(day: CodingPlanUsageDay, metric: UsageMetric): number {
  if (metric === 'tokens') {
    return day.prompt_tokens + day.completion_tokens
  }
  if (metric === 'consumed') return day.consumed
  return day.requests
}

function UsageChart(props: {
  series: CodingPlanUsageDay[]
  metric: UsageMetric
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const { series, metric } = props

  const values = series.map((day) => dayValue(day, metric))
  const rawMax = Math.max(0, ...values)
  const max = rawMax > 0 ? rawMax : 1
  const width = 640
  const height = 196
  const left = 48
  const right = 12
  const top = 14
  const bottom = 26
  const plotWidth = width - left - right
  const plotHeight = height - top - bottom
  const slot = series.length > 0 ? plotWidth / series.length : plotWidth
  const barWidth = Math.min(
    30,
    Math.max(5, slot * (series.length > 10 ? 0.56 : 0.5))
  )
  const metricLabel = t(
    METRIC_OPTIONS.find((item) => item.id === metric)?.labelKey ?? 'Requests'
  )
  const formatValue = (value: number) =>
    metric === 'consumed' ? money.formatQuota(value) : formatCompactCount(value)
  const formatTick = (value: number) => {
    if (value === 0) return '0'
    if (value < 10 && !Number.isInteger(value)) return value.toFixed(1)
    return formatValue(value)
  }

  return (
    <div className='cs-chart'>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        className='cs-chart-svg'
        role='img'
        aria-label={t('Daily usage chart')}
      >
        {[0, 0.5, 1].map((ratio) => {
          const y = top + plotHeight * (1 - ratio)
          return (
            <g key={ratio}>
              <line
                x1={left}
                x2={width - right}
                y1={y}
                y2={y}
                className='cs-chart-grid'
              />
              <text
                x={left - 8}
                y={y + 3.5}
                textAnchor='end'
                className='cs-chart-axis'
              >
                {formatTick(max * ratio)}
              </text>
            </g>
          )
        })}
        {series.map((day, index) => {
          const value = values[index] ?? 0
          const barHeight =
            value > 0 ? Math.max(2, (value / max) * plotHeight) : 0
          const x = left + slot * index + (slot - barWidth) / 2
          const y = top + plotHeight - barHeight
          const showLabel =
            series.length <= 8 || index % 2 === 0 || index === series.length - 1
          return (
            <g key={day.date} className='cs-chart-col'>
              <title>{`${day.date} · ${formatValue(value)} ${metricLabel}`}</title>
              <rect
                x={x}
                y={y}
                width={barWidth}
                height={barHeight}
                rx={Math.min(4, barWidth / 2)}
                className={`cs-chart-bar cs-chart-bar--${metric}`}
              />
              {showLabel ? (
                <text
                  x={x + barWidth / 2}
                  y={height - 8}
                  textAnchor='middle'
                  className='cs-chart-axis'
                >
                  {day.date.slice(5)}
                </text>
              ) : null}
            </g>
          )
        })}
      </svg>
    </div>
  )
}

function UsageEmpty(props: { onOpenTab?: (tab: CodingPlanTab) => void }) {
  const { t } = useTranslation()
  return (
    <div className='cs-usage-empty' data-testid='coding-plan-usage-empty'>
      <span className='cs-usage-empty-icon'>
        <ChartColumn className='size-5' aria-hidden />
      </span>
      <div className='cs-usage-empty-copy'>
        <div className='cs-usage-empty-title'>
          {t('No requests in this period')}
        </div>
        <p className='cs-usage-empty-desc'>
          {t('Requests from your Token Plan tokens will show up here.')}
        </p>
      </div>
      {props.onOpenTab ? (
        <div className='cs-usage-empty-actions'>
          <Button
            type='button'
            size='sm'
            variant='outline'
            className='cs-btn-ghost'
            onClick={() => props.onOpenTab?.('tokens')}
          >
            <KeyRound className='size-3.5' aria-hidden />
            {t('Create token')}
          </Button>
          <Button
            type='button'
            size='sm'
            variant='outline'
            className='cs-btn-ghost'
            onClick={() => props.onOpenTab?.('guide')}
          >
            <Terminal className='size-3.5' aria-hidden />
            {t('View integration guide')}
          </Button>
        </div>
      ) : null}
    </div>
  )
}

function UsageContent(props: { data: CodingPlanUsagePayload }) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const { data } = props
  const [metric, setMetric] = useState<UsageMetric>('requests')
  const { summary, models, recent, series } = data
  const totalTokens = summary.prompt_tokens + summary.completion_tokens
  const maxConsumed = Math.max(0, ...models.map((item) => item.consumed))
  const maxRequests = Math.max(0, ...models.map((item) => item.requests))

  return (
    <div className='cs-usage-body'>
      <div className='cs-usage-stats'>
        <div className='cs-usage-stat'>
          <span className='cs-usage-stat-icon'>
            <Activity className='size-4' aria-hidden />
          </span>
          <div className='min-w-0'>
            <div className='cs-usage-stat-label'>{t('Requests')}</div>
            <div className='cs-usage-stat-value'>
              {formatCompactCount(summary.requests)}
            </div>
            <div className='cs-usage-stat-sub'>
              {t('{{count}} per day', {
                count: formatCompactCount(
                  Math.round(summary.requests / Math.max(data.days, 1))
                ),
              })}
            </div>
          </div>
        </div>
        <div className='cs-usage-stat'>
          <span className='cs-usage-stat-icon'>
            <ChartColumn className='size-4' aria-hidden />
          </span>
          <div className='min-w-0'>
            <div className='cs-usage-stat-label'>{t('Tokens')}</div>
            <div className='cs-usage-stat-value'>
              {formatCompactCount(totalTokens)}
            </div>
            <div className='cs-usage-stat-sub'>
              {t('Input {{input}} · Output {{output}}', {
                input: formatCompactCount(summary.prompt_tokens),
                output: formatCompactCount(summary.completion_tokens),
              })}
            </div>
          </div>
        </div>
        <div className='cs-usage-stat'>
          <span className='cs-usage-stat-icon'>
            <Coins className='size-4' aria-hidden />
          </span>
          <div className='min-w-0'>
            <div className='cs-usage-stat-label'>{t('Quota consumed')}</div>
            <div className='cs-usage-stat-value'>
              {money.formatQuota(summary.consumed)}
            </div>
            <div className='cs-usage-stat-sub'>
              {t('Last {{days}} days', { days: data.days })}
            </div>
          </div>
        </div>
      </div>

      <div className='cs-usage-trend'>
        <div className='cs-usage-trend-head'>
          <div className='cs-usage-card-title'>{t('Daily trend')}</div>
          <div
            className='cs-metric-switch'
            role='group'
            aria-label={t('Chart metric')}
          >
            {METRIC_OPTIONS.map((option) => {
              const active = metric === option.id
              return (
                <button
                  key={option.id}
                  type='button'
                  aria-pressed={active}
                  className={`cs-metric-chip${active ? ' is-active' : ''}`}
                  onClick={() => setMetric(option.id)}
                >
                  {t(option.labelKey)}
                </button>
              )
            })}
          </div>
        </div>
        <UsageChart series={series} metric={metric} />
      </div>

      <div className='cs-usage-grid'>
        <div className='cs-usage-card'>
          <div className='cs-usage-card-title'>{t('Models')}</div>
          <ul className='cs-model-list'>
            {models.map((item) => {
              let ratio = 0
              if (maxConsumed > 0) {
                ratio = (item.consumed / maxConsumed) * 100
              } else if (maxRequests > 0) {
                ratio = (item.requests / maxRequests) * 100
              }
              return (
                <li key={item.model} className='cs-model-row'>
                  <div className='cs-model-top'>
                    <code className='cs-model-name'>{item.model}</code>
                    <span className='cs-model-meta'>
                      {t('{{count}} requests', { count: item.requests })} ·{' '}
                      {money.formatQuota(item.consumed)}
                    </span>
                  </div>
                  <div className='cs-model-track'>
                    <div
                      className='cs-model-fill'
                      style={{ width: `${Math.max(ratio, 0)}%` }}
                    />
                  </div>
                  <div className='cs-model-sub'>
                    {t('Tokens')}{' '}
                    {formatCompactCount(
                      item.prompt_tokens + item.completion_tokens
                    )}
                  </div>
                </li>
              )
            })}
          </ul>
        </div>

        <div className='cs-usage-card'>
          <div className='cs-usage-card-title'>{t('Recent requests')}</div>
          <div className='cs-table-wrap cs-usage-table'>
            <table>
              <thead>
                <tr>
                  <th>{t('Time')}</th>
                  <th>{t('Model')}</th>
                  <th>{t('Tokens')}</th>
                  <th>{t('Consumed')}</th>
                  <th>{t('Latency')}</th>
                </tr>
              </thead>
              <tbody>
                {recent.map((row) => (
                  <tr
                    key={`${row.created_at}-${row.model}-${row.token_name}-${row.prompt_tokens}-${row.completion_tokens}`}
                  >
                    <td className='whitespace-nowrap'>
                      {formatUsageTime(row.created_at)}
                    </td>
                    <td>
                      <div className='cs-usage-model'>
                        <span className='cs-usage-model-name'>{row.model}</span>
                        {row.token_name ? (
                          <span className='cs-usage-token'>
                            {row.token_name}
                          </span>
                        ) : null}
                      </div>
                    </td>
                    <td className='whitespace-nowrap'>
                      <span className='cs-usage-tok'>
                        ↑ {formatCompactCount(row.prompt_tokens)}
                      </span>{' '}
                      <span className='cs-usage-tok'>
                        ↓ {formatCompactCount(row.completion_tokens)}
                      </span>
                    </td>
                    <td className='whitespace-nowrap'>
                      {money.formatQuota(row.consumed)}
                    </td>
                    <td className='whitespace-nowrap'>
                      {formatLatency(row.use_time_ms)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>
  )
}

function UsageSkeleton() {
  return (
    <div className='cs-usage-body' data-testid='coding-plan-usage-loading'>
      <div className='cs-usage-stats'>
        <Skeleton className='h-[84px] rounded-xl' />
        <Skeleton className='h-[84px] rounded-xl' />
        <Skeleton className='h-[84px] rounded-xl' />
      </div>
      <Skeleton className='h-[196px] rounded-xl' />
      <div className='cs-usage-grid'>
        <Skeleton className='h-[220px] rounded-xl' />
        <Skeleton className='h-[220px] rounded-xl' />
      </div>
    </div>
  )
}

/**
 * 套餐概览的用量分析面板：请求 / Token / 额度消耗的趋势图、模型分布与最近调用。
 *
 * 数据按账号维度聚合（当前用户 coding 组的全部 Token Plan 调用），独立于具体订阅；
 * 后端不可用时面板内部 fail-soft 展示重试，不影响上方额度卡。
 */
export function CodingPlanUsagePanel(props: {
  onOpenTab?: (tab: CodingPlanTab) => void
}) {
  const { t } = useTranslation()
  const [days, setDays] = useState<number>(RANGE_OPTIONS[0])
  // 东为正的时区偏移（北京 = 480），让后端按用户本地日期切日。
  const tzOffsetMinutes = useMemo(() => -new Date().getTimezoneOffset(), [])
  const usageQuery = useQuery({
    queryKey: [...CODING_PLAN_USAGE_QUERY_KEY, days, tzOffsetMinutes],
    queryFn: () => getCodingPlanUsage(days, tzOffsetMinutes),
    placeholderData: (previous) => previous,
    // 面板自带内联失败态与重试，接口 500 不应跳到全局错误页。
    meta: { errorPage: false, errorToast: false },
  })
  const data = usageQuery.data

  let body: ReactNode
  if (usageQuery.isLoading && !data) {
    body = <UsageSkeleton />
  } else if (usageQuery.isError && !data) {
    body = (
      <div className='cs-usage-error' role='status'>
        <TriangleAlert className='size-4' aria-hidden />
        <span className='flex-1'>{t('Unable to load usage')}</span>
        <Button
          type='button'
          size='sm'
          variant='outline'
          className='cs-btn-ghost'
          onClick={() => void usageQuery.refetch()}
        >
          <RefreshCw className='size-3.5' aria-hidden />
          {t('Retry')}
        </Button>
      </div>
    )
  } else if (data && data.summary.requests > 0) {
    body = <UsageContent data={data} />
  } else {
    body = <UsageEmpty onOpenTab={props.onOpenTab} />
  }

  return (
    <section
      className='cs-panel cs-usage-panel'
      data-testid='coding-plan-usage'
    >
      <div className='cs-panel-head cs-usage-head'>
        <div className='space-y-1'>
          <div className='cs-panel-title'>
            <span className='cs-panel-title-icon'>
              <ChartColumn className='size-4' aria-hidden />
            </span>
            {t('Usage insights')}
          </div>
          <div className='cs-panel-desc'>
            {t(
              'Requests, tokens and quota consumed across your Token Plan tokens.'
            )}
          </div>
        </div>
        <div
          className='cs-range-switch'
          role='group'
          aria-label={t('Time range')}
        >
          {RANGE_OPTIONS.map((option) => {
            const active = days === option
            return (
              <button
                key={option}
                type='button'
                aria-pressed={active}
                className={`cs-range-btn${active ? ' is-active' : ''}`}
                onClick={() => setDays(option)}
              >
                {t('Last {{days}} days', { days: option })}
              </button>
            )
          })}
        </div>
      </div>
      <div className='cs-panel-body'>{body}</div>
    </section>
  )
}
