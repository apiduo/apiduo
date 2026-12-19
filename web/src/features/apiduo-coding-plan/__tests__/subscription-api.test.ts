import { beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  getCodingPlanSeats,
  createCodingPlanSeat,
  updateCodingPlanSeat,
  suspendCodingPlanSeat,
  resumeCodingPlanSeat,
  archiveCodingPlanSeat,
  getCodingPlanSubscriptionUsage,
  getCodingPlanSubscriptionUsageLogs,
  exportCodingPlanSubscriptionUsage,
} from '../api'

vi.mock('@/lib/api', () => ({
  api: { get: vi.fn(), post: vi.fn(), patch: vi.fn() },
}))
const path = '/api/apiduo/coding-plan/subscriptions/301'

beforeEach(() => vi.resetAllMocks())

it('sends subscription-scoped filters and encodes a model and cursor once', async () => {
  const get = vi.mocked(api.get)
  const data = { filename: 'usage.csv', content: '\ufeffusage' }
  get.mockResolvedValue({ data: { success: true, data } })
  await getCodingPlanSubscriptionUsage(301, {
    range: 'cycle',
    tz_offset_minutes: 480,
    seat_id: 0,
    token_id: 0,
    model: '',
  })
  expect(get).toHaveBeenCalledWith(
    `${path}/usage?range=cycle&tz_offset_minutes=480`
  )
  await getCodingPlanSubscriptionUsageLogs(301, {
    range: '7d',
    tz_offset_minutes: -180,
    seat_id: 2,
    token_id: 8,
    model: 'a+b/x',
    limit: 20,
    cursor: '123:4',
  })
  expect(get).toHaveBeenCalledWith(
    `${path}/usage/logs?range=7d&tz_offset_minutes=-180&seat_id=2&token_id=8&model=a%2Bb%2Fx&limit=20&cursor=123%3A4`
  )
  await expect(
    exportCodingPlanSubscriptionUsage(301, {
      range: '30d',
      kind: 'details',
      seat_id: 11,
    })
  ).resolves.toEqual(data)
  expect(get).toHaveBeenCalledWith(
    `${path}/usage/export?range=30d&kind=details&seat_id=11`
  )
})

it('rejects a failed group listing and preserves the server edit conflict', async () => {
  vi.mocked(api.get).mockResolvedValue({
    data: { success: false, message: 'Not available' },
  })
  await expect(getCodingPlanSeats(301)).rejects.toThrow('Not available')
  expect(api.get).toHaveBeenCalledWith(`${path}/seats`)
  vi.mocked(api.patch).mockResolvedValue({
    data: { success: false, message: 'Group changed' },
  })
  await expect(
    updateCodingPlanSeat(301, 7, { name: 'Data', expected_version: 2 })
  ).rejects.toThrow('Group changed')
  expect(api.patch).toHaveBeenCalledWith(`${path}/seats/7`, {
    name: 'Data',
    expected_version: 2,
  })
})

it('posts group creation and lifecycle changes to the selected subscription', async () => {
  vi.mocked(api.post).mockResolvedValue({
    data: { success: true, data: { id: 7 } },
  })
  const payload = {
    name: 'CI',
    kind: 'service',
    note: '',
    budget_mode: 'shared',
    budget_quota: 0,
  } as const
  await createCodingPlanSeat(301, payload)
  expect(api.post).toHaveBeenCalledWith(`${path}/seats`, payload)
  await suspendCodingPlanSeat(301, 7)
  await resumeCodingPlanSeat(301, 7)
  await archiveCodingPlanSeat(301, 7)
  for (const action of ['suspend', 'resume', 'archive']) {
    expect(api.post).toHaveBeenCalledWith(`${path}/seats/7/${action}`)
  }
})
