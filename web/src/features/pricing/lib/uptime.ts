import type { SuccessRatePoint } from '@/features/performance-metrics/types'

export type UptimePoint = {
  date: string
  uptime_pct: number
  incidents: number
  outage_minutes?: number
}

export function toUptimeSeries(series: SuccessRatePoint[]): UptimePoint[] {
  // The API omits empty buckets and supports minute, five-minute and hourly observations.
  const points = series.filter(
    (point) => Number.isFinite(point.ts) && Number.isFinite(point.success_rate)
  )
  const interval = points.reduce(
    (step, point, i) =>
      i === 0 ? step : Math.min(step, point.ts - points[i - 1].ts),
    3600
  )
  return points.map((point, i) => {
    const previous = points[i - 1]
    const continuing =
      previous?.success_rate < 100 && point.ts - previous.ts === interval
    return {
      date: new Date(point.ts * 1000).toISOString(),
      uptime_pct:
        Math.round(Math.min(100, Math.max(0, point.success_rate)) * 100) / 100,
      incidents: point.success_rate < 100 && !continuing ? 1 : 0,
    }
  })
}
