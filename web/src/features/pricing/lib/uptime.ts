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
