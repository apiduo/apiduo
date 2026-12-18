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
