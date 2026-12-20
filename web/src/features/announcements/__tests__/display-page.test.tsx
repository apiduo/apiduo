import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, expect, test, vi } from 'vitest'

import { AnnouncementDisplayPage } from '../display-page'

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

test('missing screen key shows disabled state without a request', () => {
  const fetch = vi.fn()
  vi.stubGlobal('fetch', fetch)
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AnnouncementDisplayPage screenKey='' />
    </QueryClientProvider>
  )
  expect(screen.getByText('Display not enabled')).toBeVisible()
  expect(fetch).not.toHaveBeenCalled()
})
