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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, expect, test, vi } from 'vitest'

import { Route as DisplayRoute } from '@/routes/display'

import { AnnouncementDisplayPage } from '../display-page'
import { screenPollIntervalMs } from '../lib/screen-poll-interval'

function renderDisplay(screenKey: string, client = new QueryClient()) {
  return render(
    <QueryClientProvider client={client}>
      <AnnouncementDisplayPage screenKey={screenKey} />
    </QueryClientProvider>
  )
}

function jsonResponse(body: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body,
  } as Response
}

afterEach(async () => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  i18next.removeResourceBundle('zhTW', 'translation')
  await i18next.changeLanguage('en')
})

test('the display uses phase desc, localized level, and the last successful sync time instead of the ticking clock', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  })
  const synced = new Date('2025-05-20T12:34:56')
  client.setQueryData(
    ['screen-announcements', 'sk-change-me'],
    {
      items: [
        {
          id: 1,
          type: 'error',
          content: 'Maintenance',
          phases: [
            {
              at: '2025-05-20T12:00:00Z',
              title: 'Step',
              desc: 'Phase details',
            },
          ],
        },
        { id: 2, content: 'Other' },
      ],
    },
    { updatedAt: synced.getTime() }
  )
  render(
    <QueryClientProvider client={client}>
      <AnnouncementDisplayPage screenKey='sk-change-me' />
    </QueryClientProvider>
  )
  expect(screen.getByText('Critical')).toBeVisible()
  expect(screen.getByText('Phase details')).toBeVisible()
  expect(screen.getByText('Announcement display')).toBeVisible()
  expect(
    screen.getByText('2 announcements · Rotates every 10 seconds')
  ).toBeVisible()
  expect(screen.getByText('Last synced at 12:34:56')).toBeVisible()
  i18next.addResource('zhTW', 'translation', 'Critical', '緊急')
  for (const lang of ['zhCN', 'fr', 'ja', 'vi', 'ru', 'bad_locale', 'zhTW']) {
    await act(async () => {
      await i18next.changeLanguage(lang)
    })
    expect(screen.getByText(/Last synced at 12:34:56/)).toBeVisible()
  }
  expect(screen.getByText('緊急')).toBeVisible()
})

test('missing screen key asks for the complete link without a request', () => {
  const fetch = vi.fn()
  vi.stubGlobal('fetch', fetch)
  renderDisplay('')
  expect(screen.getByText('Missing screen key')).toBeVisible()
  expect(fetch).not.toHaveBeenCalled()
})

test('a rejected screen key shows unavailable rather than claiming all displays are off', async () => {
  const fetch = vi.fn().mockResolvedValue(jsonResponse({ success: false }, 404))
  vi.stubGlobal('fetch', fetch)
  renderDisplay('bad-key')
  expect(await screen.findByText('Display unavailable')).toBeVisible()
  expect(fetch).toHaveBeenCalledTimes(1)
  expect(fetch.mock.calls[0][0]).toBe('/api/display/announcements?k=bad-key')
})

test('a server error on first load shows the retrying state without global toasts', async () => {
  const fetch = vi.fn().mockResolvedValue(jsonResponse({}, 502))
  vi.stubGlobal('fetch', fetch)
  const client = new QueryClient()
  renderDisplay('sk-change-me', client)
  expect(
    await screen.findByText('Display failed to load. Retrying automatically.')
  ).toBeVisible()
  const query = client
    .getQueryCache()
    .find({ queryKey: ['screen-announcements', 'sk-change-me'] })
  expect(query?.meta).toEqual({ errorToast: false, errorPage: false })
})

test('a failed poll keeps the last successful announcements on screen', async () => {
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(
      jsonResponse({
        success: true,
        data: {
          site_name: 'Test',
          items: [{ id: 1, content: 'Scheduled maintenance', type: 'warning' }],
        },
      })
    )
    .mockResolvedValue(jsonResponse({ success: false }, 502))
  vi.stubGlobal('fetch', fetch)
  const client = new QueryClient()
  renderDisplay('sk-change-me', client)
  expect(await screen.findByText('Scheduled maintenance')).toBeVisible()
  expect(screen.getByText('1 announcement')).toBeVisible()
  await act(async () => {
    await client.refetchQueries({
      queryKey: ['screen-announcements', 'sk-change-me'],
    })
  })
  expect(await screen.findByText('Reconnecting…')).toBeVisible()
  expect(screen.getByText('Scheduled maintenance')).toBeVisible()
  expect(fetch).toHaveBeenCalledTimes(2)
})

test('an empty display keeps its last sync time while reconnecting after a failed poll', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  })
  client.setQueryData(
    ['screen-announcements', 'sk-change-me'],
    { site_name: 'Lobby', items: [] },
    { updatedAt: new Date('2025-05-20T12:34:56').getTime() }
  )
  vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('Offline')))
  renderDisplay('sk-change-me', client)

  expect(screen.getByText('Lobby')).toBeVisible()
  expect(screen.getByText('No announcements')).toBeVisible()
  expect(screen.getByRole('contentinfo')).toHaveTextContent(
    'Last synced at 12:34:56'
  )
  expect(screen.queryByText('Reconnecting…')).not.toBeInTheDocument()

  await act(async () => {
    await client.refetchQueries({
      queryKey: ['screen-announcements', 'sk-change-me'],
    })
  })
  expect(await screen.findByText('Reconnecting…')).toBeVisible()
  expect(screen.getByText('No announcements')).toBeVisible()
  expect(screen.getByText('Last synced at 12:34:56')).toBeVisible()
})

test.each([
  [20, 20_000],
  [5, 15_000],
  [600, 300_000],
  [undefined, 60_000],
  [null, 60_000],
  ['20', 60_000],
  [Number.NaN, 60_000],
  [Infinity, 60_000],
  [0, 60_000],
  [-1, 60_000],
])('poll_seconds %s schedules the next poll in %i ms', (seconds, expected) => {
  expect(screenPollIntervalMs(seconds)).toBe(expected)
})

test('the display polls after the suggested 20 seconds and retries a failure after 10 seconds', async () => {
  vi.useFakeTimers()
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(
      jsonResponse({ data: { items: [], poll_seconds: 20 } })
    )
    .mockResolvedValueOnce(jsonResponse({}, 502))
    .mockResolvedValue(
      jsonResponse({ data: { items: [{ title: 'Back online' }] } })
    )
  vi.stubGlobal('fetch', fetch)
  renderDisplay('sk-change-me')

  await act(() => vi.advanceTimersByTimeAsync(19_999))
  expect(fetch).toHaveBeenCalledTimes(1)
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(fetch).toHaveBeenCalledTimes(2)
  await act(() => vi.advanceTimersByTimeAsync(9_999))
  expect(fetch).toHaveBeenCalledTimes(2)
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(fetch).toHaveBeenCalledTimes(3)
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(screen.getByText('Back online')).toBeVisible()
})

test('the display renews its screen wake lock when visible again and releases it on unmount', async () => {
  const visibility = vi
    .spyOn(document, 'visibilityState', 'get')
    .mockReturnValue('visible')
  const release = vi.fn().mockResolvedValue(undefined)
  const request = vi
    .fn()
    .mockResolvedValueOnce({ release: vi.fn().mockResolvedValue(undefined) })
    .mockResolvedValue({ release })
  vi.stubGlobal('navigator', { wakeLock: { request } })
  vi.stubGlobal('isSecureContext', true)
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue(jsonResponse({ data: { items: [] } }))
  )
  const { unmount } = renderDisplay('sk-change-me')
  expect(await screen.findByText('No announcements')).toBeVisible()
  expect(request).toHaveBeenCalledWith('screen')

  visibility.mockReturnValue('hidden')
  document.dispatchEvent(new Event('visibilitychange'))
  expect(request).toHaveBeenCalledTimes(1)
  visibility.mockReturnValue('visible')
  await act(async () => {
    document.dispatchEvent(new Event('visibilitychange'))
  })
  expect(request).toHaveBeenCalledTimes(2)
  unmount()
  expect(release).toHaveBeenCalledTimes(1)
  document.dispatchEvent(new Event('visibilitychange'))
  expect(request).toHaveBeenCalledTimes(2)
})

test('a wake lock granted after unmount is released immediately', async () => {
  const release = vi.fn().mockResolvedValue(undefined)
  const granted = Promise.resolve({ release })
  const request = vi.fn().mockReturnValue(granted)
  vi.stubGlobal('navigator', { wakeLock: { request } })
  vi.stubGlobal('isSecureContext', true)
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue(jsonResponse({ data: { items: [] } }))
  )
  const { unmount } = renderDisplay('sk-change-me')
  unmount()
  await granted
  expect(release).toHaveBeenCalledTimes(1)
})

test.each(['unsupported', 'insecure', 'denied'])(
  'announcements still render when screen wake lock is %s',
  async (reason) => {
    const request = vi.fn().mockRejectedValue(new Error('Denied'))
    vi.stubGlobal(
      'navigator',
      reason === 'unsupported' ? {} : { wakeLock: { request } }
    )
    vi.stubGlobal('isSecureContext', reason !== 'insecure')
    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockResolvedValue(
          jsonResponse({ data: { items: [{ title: 'Maintenance' }] } })
        )
    )
    renderDisplay('sk-change-me')
    expect(await screen.findByText('Maintenance')).toBeVisible()
    expect(request).toHaveBeenCalledTimes(reason === 'denied' ? 1 : 0)
  }
)

test('the display route restores scalar search values instead of failing validation', () => {
  const schema = DisplayRoute.options.validateSearch as unknown as {
    parse: (search: Record<string, unknown>) => { k?: string }
  }
  expect(schema.parse({ k: 12345 })).toEqual({ k: '12345' })
  expect(schema.parse({ k: null })).toEqual({ k: undefined })
  expect(schema.parse({ k: ['a'] })).toEqual({ k: undefined })
  expect(schema.parse({})).toEqual({ k: undefined })
})
