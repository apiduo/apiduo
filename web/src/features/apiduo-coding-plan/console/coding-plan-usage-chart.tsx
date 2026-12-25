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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleTrigger,
  CollapsibleContent,
} from '@/components/ui/collapsible'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { useCodingPlanMoney } from '../lib/currency'
import { formatCompactCount } from '../lib/format'
import type { CodingPlanScopedUsagePayload } from '../types'

type Metric = 'consumed' | 'tokens' | 'requests'

/** Running quota total per day, starting from the baseline carried into the cycle. */
function cumulativeTotals(
  series: ReadonlyArray<{ consumed: number }>,
  baseline: number
): number[] {
  let running = baseline
  return series.map((day) => {
    running += day.consumed
    return running
  })
}

export function CodingPlanUsageChart({
  data,
}: {
  data: CodingPlanScopedUsagePayload
}) {
  const { t } = useTranslation()
  const { formatQuota } = useCodingPlanMoney()
  const [metric, setMetric] = useState<Metric>('consumed')
  const labels = {
    consumed: t('Quota'),
    requests: t('Requests'),
    tokens: t('Tokens'),
  }
  const cycle = data.range === 'cycle'
  const budget = data.budget.amount_total
  const values = data.series.map((day) =>
    metric === 'tokens'
      ? day.prompt_tokens + day.completion_tokens
      : day[metric]
  )
  const formatValue = metric === 'consumed' ? formatQuota : formatCompactCount
  const baseline = data.series_baseline_consumed ?? 0
  // 后端按固定时区切日，end_time 为所选范围的开区间终点。
  const offset = data.tz_offset_minutes * 60
  const elapsedDays =
    Math.ceil((data.end_time + offset) / 86400) -
    Math.floor((data.start_time + offset) / 86400)
  const clipped = cycle && (baseline !== 0 || data.days < elapsedDays)
  const totals = cycle ? cumulativeTotals(data.series, baseline) : []
  const columns: StaticDataTableColumn<(typeof data.series)[number]>[] = [
    { id: 'date', header: t('Date'), cell: (day) => day.date },
    {
      id: 'requests',
      header: labels.requests,
      cell: (day) => formatNumber(day.requests),
    },
    {
      id: 'tokens',
      header: labels.tokens,
      cell: (day) => formatNumber(day.prompt_tokens + day.completion_tokens),
    },
    {
      id: 'consumed',
      header: t('Net quota consumed'),
      cell: (day) => formatQuota(day.consumed),
    },
  ]
  if (cycle) {
    columns.push({
      id: 'cumulative',
      header: t('Cumulative quota'),
      cell: (_, index) => formatQuota(totals[index]),
    })
  }
  // 非额度指标使用左轴，右轴仍以额度显示累计值和预算。
  const maxQuota = Math.max(1, budget, ...totals)
  const scale =
    cycle && metric !== 'consumed' ? Math.max(1, ...values) / maxQuota : 1
  const max = Math.max(0, ...values, cycle ? maxQuota * scale : 0)
  const min = Math.min(0, ...values, ...totals.map((value) => value * scale))
  const top = 18
  const bottom = 178
  const left = 92
  const right = cycle && metric !== 'consumed' ? 648 : 724
  const slot = (right - left) / Math.max(1, values.length)
  const x = (index: number) => left + slot * (index + 0.5)
  const y = (value: number) =>
    top + ((max - value) * (bottom - top)) / (max - min || 1)
  const zero = y(0)
  const barWidth = Math.min(32, slot * 0.58)
  const ticks = [0]
  if (max > 0 && zero - top > 12) ticks.push(max)
  if (min < 0 && bottom - zero > 12) ticks.push(min)
  const stride = Math.max(1, Math.ceil(values.length / 10))

  return (
    <section className='cs-usage-trend'>
      <div className='cs-usage-trend-head'>
        <h3 className='cs-usage-card-title'>{t('Daily trend')}</h3>
        <div
          className='cs-metric-switch flex-wrap'
          role='group'
          aria-label={t('Chart metric')}
        >
          {(['consumed', 'requests', 'tokens'] as const).map((id) => (
            <Button
              key={id}
              variant='ghost'
              size='sm'
              className={cn('cs-metric-chip', metric === id && 'is-active')}
              aria-pressed={metric === id}
              onClick={() => setMetric(id)}
            >
              {labels[id]}
            </Button>
          ))}
        </div>
      </div>
      {cycle && (
        <div className='text-muted-foreground flex flex-wrap gap-x-5 gap-y-1 text-xs'>
          {clipped && data.series.length > 0 && (
            <span className='w-full'>
              {t(
                '{{start}} – {{end}} · Cumulative quota includes earlier net usage of {{quota}}.',
                {
                  start: data.series[0].date,
                  end: data.series.at(-1)?.date,
                  quota: formatQuota(baseline),
                }
              )}
            </span>
          )}
          <span>
            <span className='bg-primary mr-1 inline-block size-2.5 rounded-xs' />
            {labels[metric]}
          </span>
          <span>
            <span className='mr-1 inline-block w-5 border-t-2 border-violet-500 align-middle' />
            {t('Cumulative quota')}
          </span>
          <span>
            <span className='mr-1 inline-block w-5 border-t-2 border-dashed border-amber-500 align-middle' />
            {t('Cycle budget')} · {formatQuota(budget)}
          </span>
        </div>
      )}
      <div className='overflow-x-auto'>
        <svg
          viewBox='0 0 740 210'
          className='cs-scoped-chart w-full min-w-[540px]'
          role='img'
          aria-label={t('Daily usage chart')}
        >
          {ticks.map((value) => (
            <g key={value}>
              <line
                x1={left}
                x2={right}
                y1={y(value)}
                y2={y(value)}
                stroke={
                  value === 0 ? 'var(--muted-foreground)' : 'var(--border)'
                }
              />
              <text x={left - 8} y={y(value) + 4} textAnchor='end'>
                {value === 0 ? '0' : formatValue(value)}
              </text>
              {cycle && metric !== 'consumed' && (
                <text x={right + 8} y={y(value) + 4}>
                  {formatQuota(value / scale)}
                </text>
              )}
            </g>
          ))}
          {data.series.map((day, index) => {
            const value = values[index]
            const color = value < 0 ? 'var(--destructive)' : 'var(--primary)'
            const height =
              value === 0 ? 0 : Math.max(2, Math.abs(y(value) - zero))
            const title = `${day.date} · ${labels[metric]} ${formatValue(value)}${cycle ? ` · ${t('Cumulative quota')} ${formatQuota(totals[index])}` : ''}`
            return (
              <g key={day.date} className='cs-chart-col'>
                <title>{title}</title>
                <path
                  d={`M${left + index * slot} ${top}h${slot}V${bottom}h${-slot}Z`}
                  fill='transparent'
                />
                <rect
                  x={x(index) - barWidth / 2}
                  y={value < 0 ? zero : zero - height}
                  width={barWidth}
                  height={height}
                  rx={2}
                  className='cs-chart-bar'
                  fill={color}
                />
                {index % stride === 0 && (
                  <text x={x(index)} y={201} textAnchor='middle'>
                    {day.date.slice(5)}
                  </text>
                )}
              </g>
            )
          })}
          {cycle && (
            <g pointerEvents='none'>
              <line
                x1={left}
                x2={right}
                y1={y(budget * scale)}
                y2={y(budget * scale)}
                strokeWidth='2'
                strokeDasharray='6 4'
                className='stroke-amber-500'
              />
              <polyline
                points={totals
                  .map((value, i) => `${x(i)},${y(value * scale)}`)
                  .join(' ')}
                fill='none'
                strokeWidth='2'
                className='stroke-violet-500'
              />
              {totals.map((value, i) => (
                <circle
                  key={data.series[i].date}
                  cx={x(i)}
                  cy={y(value * scale)}
                  r={2.5}
                  className='fill-violet-500'
                />
              ))}
            </g>
          )}
        </svg>
      </div>
      <Collapsible>
        <CollapsibleTrigger render={<Button variant='outline' size='sm' />}>
          {t('View data table')}
        </CollapsibleTrigger>
        <CollapsibleContent>
          <StaticDataTable
            className='cs-table-wrap cs-usage-table mt-2 overflow-x-auto'
            tableProps={{
              withContainer: false,
              'aria-label': t('Daily trend'),
            }}
            columns={columns}
            data={data.series}
            getRowKey={(day) => day.date}
          />
        </CollapsibleContent>
      </Collapsible>
    </section>
  )
}
