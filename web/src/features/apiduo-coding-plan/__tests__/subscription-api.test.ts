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
import i18next from 'i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { INTERFACE_LANGUAGE_OPTIONS } from '@/i18n/languages'
import { loadLocaleResources } from '@/i18n/load-locale'
import { api } from '@/lib/api'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  getCodingPlanAdminConfig,
  updateCodingPlanSettings,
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
  api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn() },
}))
const path = '/api/apiduo/coding-plan/subscriptions/301'

beforeEach(() => vi.resetAllMocks())
afterEach(() => {
  vi.restoreAllMocks()
})

it('reads the ledger audit switch and sends only the requested settings change', async () => {
  const jobs = { ledger_audit_enabled: true }
  vi.mocked(api.get).mockResolvedValue({ data: { success: true, data: jobs } })
  await expect(getCodingPlanAdminConfig()).resolves.toMatchObject(jobs)
  const saved = { ledger_audit_enabled: false }
  vi.mocked(api.put).mockResolvedValue({ data: { success: true, data: saved } })
  await expect(
    updateCodingPlanSettings({ ledger_audit_enabled: false })
  ).resolves.toMatchObject(saved)
  expect(api.put).toHaveBeenCalledWith('/api/apiduo/admin/coding/settings', {
    ledger_audit_enabled: false,
  })
})

it('preserves UTC for summary, paginated logs and export while skipping invalid filters', async () => {
  vi.spyOn(Date.prototype, 'getTimezoneOffset').mockReturnValue(0)
  const get = vi
    .mocked(api.get)
    .mockResolvedValue({ data: { success: true, data: {} } })
  const query = {
    tz_offset_minutes: -new Date().getTimezoneOffset(),
    seat_id: -2,
    token_id: 0,
    model: '',
  }
  await getCodingPlanSubscriptionUsage(301, query)
  await getCodingPlanSubscriptionUsageLogs(301, {
    ...query,
    limit: 20,
    cursor: '2:1',
  })
  await exportCodingPlanSubscriptionUsage(301, { ...query, kind: 'details' })
  await getCodingPlanSubscriptionUsage(301, {
    tz_offset_minutes: Number.NaN,
    seat_id: 1.5,
    token_id: Number.POSITIVE_INFINITY,
  })
  expect(get.mock.calls.map(([url]) => url)).toEqual([
    `${path}/usage?tz_offset_minutes=0`,
    `${path}/usage/logs?tz_offset_minutes=0&limit=20&cursor=2%3A1`,
    `${path}/usage/export?tz_offset_minutes=0&kind=details`,
    `${path}/usage`,
  ])
})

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

it('translates scope, budget, concurrency and seat errors through the active message_key', async () => {
  const { i18nReady } = await import('@/i18n/config')
  await i18nReady
  const previous = i18next.language
  try {
    for (const { code: language } of INTERFACE_LANGUAGE_OPTIONS) {
      const resource = await loadLocaleResources(language)
      await i18next.changeLanguage(language)
      const dictionary: Record<string, string> = resource.translation
      for (const [code, message_key] of [
        [
          'coding_scope_not_allowed',
          'Coding Plan key is not allowed to access this resource',
        ],
        ['coding_seat_budget_exhausted', 'Coding Plan seat budget exhausted'],
        [
          'coding_seat_concurrency_exhausted',
          'Coding Plan seat concurrency limit reached',
        ],
        ['coding_team_version_conflict', 'Coding Plan seat version conflict'],
        [
          'coding_team_seat_name_taken',
          'Coding Plan seat name is already taken',
        ],
        [
          'coding_team_seat_token_limit_reached',
          'Coding Plan seat token limit reached',
        ],
        ['coding_team_seat_not_active', 'Coding Plan seat is not active'],
      ]) {
        const message = getServerErrorMessage({
          response: {
            data: { code, message_key, message: 'fallback' },
          },
        })
        expect(message).toBe(dictionary[message_key])
        if (language !== 'en') expect(message).not.toBe(message_key)
      }
      for (const message_key of [
        'Team plans cannot use automatic quota reset',
        'Coding Plan seat concurrency limit requires team seats',
        'Coding Plan seat concurrency limit cannot exceed the subscription concurrency limit',
        'Coding Plan seat concurrency limit must be between 0 and 1000',
        'Coding Plan seat concurrency limit requires a Coding Plan',
      ]) {
        const message = getServerErrorMessage({ message_key })
        expect(message).toBe(dictionary[message_key])
        if (language !== 'en') expect(message).not.toBe(message_key)
      }
    }
  } finally {
    await i18next.changeLanguage(previous)
  }
})
