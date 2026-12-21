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
import { expect, it } from 'vitest'

import { toUptimeSeries } from '../lib/uptime'

it('counts only the first bucket of each degraded interval without inventing downtime', () => {
  const series = toUptimeSeries(
    [100, 90, 0, 100, 99.999, 99, 100].map((success_rate, i) => ({
      ts: 3600 * i,
      success_rate,
    }))
  )
  expect(series.map((point) => point.incidents)).toEqual([0, 1, 0, 0, 1, 0, 0])
  expect(series[2].outage_minutes).toBeUndefined()
  expect(toUptimeSeries([])).toEqual([])
})
it('does not merge degraded samples across hours with no observations', () => {
  expect(
    toUptimeSeries([
      { ts: 0, success_rate: 90 },
      { ts: 7200, success_rate: 80 },
    ]).map((point) => point.incidents)
  ).toEqual([1, 1])
})

it('skips invalid measurements and keeps separate minute buckets across missing data', () => {
  const series = toUptimeSeries([
    { ts: 0, success_rate: 100 },
    { ts: 60, success_rate: 90 },
    { ts: 120, success_rate: Number.NaN },
    { ts: 180, success_rate: 90 },
  ])
  expect(series.map((point) => point.incidents)).toEqual([0, 1, 1])
})
