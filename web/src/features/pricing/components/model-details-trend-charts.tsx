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
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useTheme } from '@/context/theme-provider'
import {
  formatUptimePct,
  getSuccessRateColor,
} from '@/features/performance-metrics/lib/format'
import { cn } from '@/lib/utils'

import type { LatencyTimePoint } from '../lib/mock-stats'
import type { UptimePoint } from '../lib/uptime'

function formatHourLabel(iso: string): string {
  const date = new Date(iso)
  const hours = date.getHours()
  return `${String(hours).padStart(2, '0')}:00`
}

function formatDayLabel(date: string): string {
  const parsed = new Date(date)
  if (date.includes('T')) {
    return parsed.toLocaleString(undefined, {
      month: 'short',
      day: 'numeric',
      hour: '2-digit',
    })
  }
  return parsed.toLocaleDateString(undefined, {
    month: 'short',
    day: 'numeric',
  })
}

function getChartThemeTokens(resolvedTheme: string) {
  return {
    textColor:
      resolvedTheme === 'dark'
        ? 'rgba(255, 255, 255, 0.68)'
        : 'rgba(15, 23, 42, 0.58)',
    gridColor:
      resolvedTheme === 'dark'
        ? 'rgba(255, 255, 255, 0.12)'
        : 'rgba(15, 23, 42, 0.12)',
  }
}

const UPTIME_AXIS_MAX = 100
const UPTIME_FOCUSED_AXIS_MIN = 95
const UPTIME_MINOR_OUTAGE_AXIS_MIN = 90

function toUptimeChartValue(value: number): number {
  if (!Number.isFinite(value)) return 0
  return Math.min(UPTIME_AXIS_MAX, Math.max(0, value))
}

function getUptimeAxisMin(values: number[]): number {
  const finiteValues = values.filter((value) => Number.isFinite(value))
  if (finiteValues.length === 0) return UPTIME_FOCUSED_AXIS_MIN

  const minValue = Math.max(0, Math.min(...finiteValues))
  if (minValue >= UPTIME_FOCUSED_AXIS_MIN) return UPTIME_FOCUSED_AXIS_MIN
  if (minValue >= UPTIME_MINOR_OUTAGE_AXIS_MIN) {
    return UPTIME_MINOR_OUTAGE_AXIS_MIN
  }

  return Math.max(0, Math.floor((minValue - 5) / 10) * 10)
}

function stripUptimePointSuffix(value: string): string {
  return value.replace(/__(start|end)$/, '')
}

function niceLatencyAxisMax(maxValue: number): number {
  if (!Number.isFinite(maxValue) || maxValue <= 0) return 100
  const magnitude = 10 ** Math.floor(Math.log10(maxValue))
  const step = [1, 2, 4, 5, 10].find(
    (candidate) => candidate * magnitude >= maxValue
  )
  return (step ?? 10) * magnitude
}

function round(value: number): number {
  return Math.round(value * 100) / 100
}

function buildSmoothPath(
  points: { x: number; y: number }[],
  top: number,
  bottom: number
) {
  if (points.length === 0) return ''
  if (points.length === 1) {
    return `M ${round(points[0].x)} ${round(points[0].y)}`
  }
  const clampY = (value: number) => Math.min(bottom, Math.max(top, value))
  let path = `M ${round(points[0].x)} ${round(points[0].y)}`
  for (let i = 0; i < points.length - 1; i++) {
    const p0 = points[i - 1] ?? points[i]
    const p1 = points[i]
    const p2 = points[i + 1]
    const p3 = points[i + 2] ?? p2
    const c1x = p1.x + (p2.x - p0.x) / 6
    const c1y = clampY(p1.y + (p2.y - p0.y) / 6)
    const c2x = p2.x - (p3.x - p1.x) / 6
    const c2y = clampY(p2.y - (p3.y - p1.y) / 6)
    path += ` C ${round(c1x)} ${round(c1y)}, ${round(c2x)} ${round(c2y)}, ${round(p2.x)} ${round(p2.y)}`
  }
  return path
}

function useChartSize(fallbackHeight: number) {
  const ref = useRef<HTMLDivElement>(null)
  const [size, setSize] = useState({ width: 640, height: fallbackHeight })

  useEffect(() => {
    const element = ref.current
    if (!element) return
    const measure = () => {
      const rect = element.getBoundingClientRect()
      const width = Math.round(rect.width)
      const height = Math.round(rect.height)
      setSize((previous) => {
        const next = {
          width: width > 0 ? width : previous.width,
          height: height > 0 ? height : previous.height,
        }
        return next.width === previous.width && next.height === previous.height
          ? previous
          : next
      })
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => observer.disconnect()
  }, [fallbackHeight])

  return [ref, size] as const
}

type TrendPoint = {
  id: string
  label: string
  value: number
  incidents?: number
  pointColor?: string
}

type TrendTooltipLine = {
  label: string
  value: string
}

function labelTextAnchor(
  index: number,
  count: number
): 'start' | 'middle' | 'end' {
  if (index === 0) return 'start'
  if (index === count - 1) return 'end'
  return 'middle'
}

function TrendChart(props: {
  points: TrendPoint[]
  ariaLabel: string
  yMin: number
  yMax: number
  yTicks: number[]
  formatYTick: (value: number) => string
  strokeColor: string
  emptyLabel: string
  emptyClassName?: string
  heightClassName: string
  className?: string
  maxLabels?: number
  tooltip: (point: TrendPoint) => {
    title: string
    lines: TrendTooltipLine[]
  }
}) {
  const { resolvedTheme } = useTheme()
  const { textColor, gridColor } = getChartThemeTokens(resolvedTheme)
  const [containerRef, size] = useChartSize(
    props.heightClassName.includes('h-72') ? 288 : 256
  )
  const [hoverIndex, setHoverIndex] = useState<number | null>(null)

  const margin = { top: 12, right: 16, bottom: 28, left: 56 }
  const plotWidth = Math.max(40, size.width - margin.left - margin.right)
  const plotHeight = Math.max(40, size.height - margin.top - margin.bottom)
  const range = props.yMax - props.yMin || 1
  const count = props.points.length

  const coords = useMemo(
    () =>
      props.points.map((point, index) => {
        const x =
          count === 1
            ? margin.left + plotWidth / 2
            : margin.left + (plotWidth * index) / (count - 1)
        const clamped = Math.min(props.yMax, Math.max(props.yMin, point.value))
        const y = margin.top + plotHeight * (1 - (clamped - props.yMin) / range)
        return { x, y }
      }),
    [
      count,
      margin.left,
      margin.top,
      plotHeight,
      plotWidth,
      props.points,
      props.yMax,
      props.yMin,
      range,
    ]
  )
  const path = buildSmoothPath(coords, margin.top, margin.top + plotHeight)
  const maxLabels = Math.min(count, Math.max(2, props.maxLabels ?? 6))
  const labelIndices = new Set<number>(
    maxLabels >= count
      ? props.points.map((_, index) => index)
      : Array.from({ length: maxLabels }, (_, index) =>
          Math.round((index * (count - 1)) / (maxLabels - 1))
        )
  )
  const activeIndex =
    hoverIndex != null && hoverIndex >= 0 && hoverIndex < count
      ? hoverIndex
      : null
  const activePoint = activeIndex == null ? null : props.points[activeIndex]
  const activeCoord = activeIndex == null ? null : coords[activeIndex]

  if (count === 0) {
    return (
      <div
        className={cn(
          'text-muted-foreground flex h-48 items-center justify-center rounded-lg border text-xs',
          props.emptyClassName,
          props.className
        )}
      >
        {props.emptyLabel}
      </div>
    )
  }

  const tooltipContent = activePoint ? props.tooltip(activePoint) : null
  const strokeWidth = 2
  const pointRadius = 3.5

  return (
    <div
      ref={containerRef}
      className={cn('relative w-full', props.heightClassName, props.className)}
    >
      <svg
        width={size.width}
        height={size.height}
        viewBox={`0 0 ${size.width} ${size.height}`}
        role='img'
        aria-label={props.ariaLabel}
        className='block overflow-visible'
        onPointerLeave={() => setHoverIndex(null)}
        onPointerMove={(event) => {
          const rect = event.currentTarget.getBoundingClientRect()
          if (rect.width <= 0 || count === 0) return
          const pointerX = event.clientX - rect.left
          const relative = (pointerX - margin.left) / (plotWidth || 1)
          const index =
            count === 1
              ? 0
              : Math.round(Math.min(1, Math.max(0, relative)) * (count - 1))
          setHoverIndex(index)
        }}
      >
        {props.yTicks.map((tick) => {
          const y =
            margin.top +
            plotHeight *
              (1 -
                (Math.min(props.yMax, Math.max(props.yMin, tick)) -
                  props.yMin) /
                  range)
          return (
            <g key={tick}>
              <line
                x1={margin.left}
                x2={size.width - margin.right}
                y1={y}
                y2={y}
                stroke={gridColor}
                strokeDasharray='3 3'
              />
              <text
                x={margin.left - 8}
                y={y}
                textAnchor='end'
                dominantBaseline='middle'
                fontSize={10}
                fill={textColor}
              >
                {props.formatYTick(tick)}
              </text>
            </g>
          )
        })}
        {props.points.map((point, index) => {
          if (!labelIndices.has(index)) return null
          const x = coords[index].x
          return (
            <text
              key={point.id}
              x={x}
              y={size.height - 8}
              textAnchor={labelTextAnchor(index, count)}
              fontSize={10}
              fill={textColor}
            >
              {point.label}
            </text>
          )
        })}
        {activeCoord && (
          <line
            x1={activeCoord.x}
            x2={activeCoord.x}
            y1={margin.top}
            y2={margin.top + plotHeight}
            stroke={gridColor}
            strokeDasharray='3 3'
          />
        )}
        <path
          d={path}
          fill='none'
          stroke={props.strokeColor}
          strokeWidth={strokeWidth}
          strokeLinecap='round'
          strokeLinejoin='round'
        />
        {props.points.map((point, index) => (
          <circle
            key={point.id}
            cx={coords[index].x}
            cy={coords[index].y}
            r={index === activeIndex ? pointRadius + 1 : pointRadius}
            fill={point.pointColor ?? props.strokeColor}
            stroke='#ffffff'
            strokeWidth={1.5}
          />
        ))}
      </svg>
      {activeCoord && tooltipContent && (
        <div
          role='tooltip'
          className='bg-popover text-popover-foreground pointer-events-none absolute z-10 rounded-md border px-2.5 py-1.5 font-mono text-xs shadow-md'
          style={{
            left: Math.min(
              Math.max(activeCoord.x, 70),
              Math.max(70, size.width - 70)
            ),
            top: Math.max(4, activeCoord.y - 10),
            transform: 'translate(-50%, -100%)',
          }}
        >
          <div className='font-medium'>{tooltipContent.title}</div>
          {tooltipContent.lines.map((line) => (
            <div
              key={line.label}
              className='flex items-center justify-between gap-3'
            >
              <span className='text-muted-foreground'>{line.label}</span>
              <span>{line.value}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

// ---------------------------------------------------------------------------
// Latency trend chart (24h, point-line chart)
// ---------------------------------------------------------------------------

export function LatencyTrendChart(props: {
  series: LatencyTimePoint[]
  className?: string
}) {
  const { t } = useTranslation()
  const points = useMemo<TrendPoint[]>(
    () =>
      props.series
        .filter((point) => point.ttft_ms > 0)
        .map((point) => ({
          id: point.timestamp,
          label: formatHourLabel(point.timestamp),
          value: point.ttft_ms,
        })),
    [props.series]
  )
  const yMax = niceLatencyAxisMax(
    points.reduce((max, point) => Math.max(max, point.value), 0)
  )
  const yTicks = useMemo(
    () => Array.from({ length: 5 }, (_, index) => (yMax * index) / 4),
    [yMax]
  )
  const last = points.at(-1)

  return (
    <TrendChart
      points={points}
      ariaLabel={`${t('Latency trend (last 24h)')} ${t('Average TTFT')} ${last ? `${Math.round(last.value)} ms` : ''}`.trim()}
      yMin={0}
      yMax={yMax}
      yTicks={yTicks}
      formatYTick={(value) => `${Math.round(value)} ms`}
      strokeColor='#6366f1'
      emptyLabel={t('No latency data available')}
      heightClassName='h-64 sm:h-72'
      className={props.className}
      tooltip={(point) => ({
        title: point.label,
        lines: [
          {
            label: t('Average TTFT'),
            value: `${Math.round(point.value)} ms`,
          },
        ],
      })}
    />
  )
}

// ---------------------------------------------------------------------------
// Uptime trend chart (24h, point-line chart)
// ---------------------------------------------------------------------------

export function UptimeTrendChart(props: {
  series: UptimePoint[]
  className?: string
}) {
  const { t } = useTranslation()
  const points = useMemo<TrendPoint[]>(
    () =>
      props.series.map((point) => ({
        id: point.date,
        label: formatDayLabel(point.date),
        value: toUptimeChartValue(point.uptime_pct),
        incidents: point.incidents,
        pointColor: getSuccessRateColor(point.uptime_pct),
      })),
    [props.series]
  )
  const yMin = getUptimeAxisMin(points.map((point) => point.value))
  const yTicks = useMemo(
    () =>
      Array.from(
        { length: 5 },
        (_, index) => yMin + ((UPTIME_AXIS_MAX - yMin) * index) / 4
      ),
    [yMin]
  )
  const last = props.series.at(-1)

  return (
    <TrendChart
      points={points}
      ariaLabel={`${t('Uptime')} ${formatUptimePct(last?.uptime_pct ?? Number.NaN)}`}
      yMin={yMin}
      yMax={UPTIME_AXIS_MAX}
      yTicks={yTicks}
      formatYTick={(value) => `${Math.round(value)}%`}
      strokeColor='#10b981'
      emptyLabel={t('No uptime data available')}
      heightClassName='h-56 sm:h-64'
      className={props.className}
      maxLabels={4}
      tooltip={(point) => ({
        title: stripUptimePointSuffix(point.label),
        lines: [
          { label: t('Uptime'), value: `${point.value.toFixed(2)}%` },
          { label: t('Incidents'), value: `${point.incidents ?? 0}` },
        ],
      })}
    />
  )
}
