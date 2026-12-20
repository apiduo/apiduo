import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, expect, test, vi } from 'vitest'

import { Route as DisplayRoute } from '@/routes/display'

import { AnnouncementDisplayPage } from '../display-page'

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
  await act(async () => {
    await client.refetchQueries({
      queryKey: ['screen-announcements', 'sk-change-me'],
    })
  })
  expect(await screen.findByText('Reconnecting…')).toBeVisible()
  expect(screen.getByText('Scheduled maintenance')).toBeVisible()
  expect(fetch).toHaveBeenCalledTimes(2)
})

test('the display route restores scalar search values instead of failing validation', () => {
  const schema = DisplayRoute.options.validateSearch as unknown as {
    parse: (search: Record<string, unknown>) => { k?: string }
  }
  expect(schema.parse({ k: 12345 })).toEqual({ k: '12345' })
  expect(schema.parse({ k: null })).toEqual({ k: undefined })
  expect(schema.parse({ k: ['a'] })).toEqual({ k: undefined })
  expect(schema.parse({})).toEqual({ k: undefined })
})
