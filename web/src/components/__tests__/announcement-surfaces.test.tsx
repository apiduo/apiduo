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
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

import { AnnouncementBanner } from '../announcement-banner'
import { AnnouncementModal } from '../announcement-modal'

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({
    status: { announcements_enabled: true },
    loading: false,
  }),
}))

afterEach(() => {
  vi.useRealTimers()
  sessionStorage.clear()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  useNotificationStore.setState(useNotificationStore.getInitialState(), true)
  localStorage.removeItem('notification-storage')
})

async function mount(items: object[], path = '/') {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  useAuthStore.getState().auth.setUser({ id: 1, username: 'reader', role: 1 })
  const client = new QueryClient()
  client.setQueryData(['console-announcements'], { success: true, data: items })
  client.setQueryData(['notice'], { success: true, data: '' })
  const router = createRouter({
    history: createMemoryHistory({ initialEntries: [path] }),
    routeTree: createRootRoute({
      component: () => (
        <>
          <AnnouncementBanner />
          <AnnouncementModal />
        </>
      ),
    }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

test('a banner-only critical links to the archive and yields to updates when acknowledged', async () => {
  await mount([
    { id: 1, content: 'Urgent', type: 'error', placements: ['banner'] },
    { id: 2, content: 'Update', category: 'changelog' },
  ])
  expect(screen.getByRole('button', { name: 'View details' })).toHaveAttribute(
    'href',
    '/announcements'
  )
  fireEvent.click(screen.getByRole('button', { name: 'I have read' }))
  expect(screen.queryByText('Urgent')).toBeNull()
  expect(screen.getByText(/new feature updates/)).toBeVisible()
})

test('a banner-only critical keeps its banner on the dashboard where no featured card exists', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  await mount(
    [{ id: 1, type: 'error', title: 'Banner only', placements: ['banner'] }],
    '/dashboard'
  )
  expect(screen.getByRole('button', { name: 'View details' })).toHaveAttribute(
    'href',
    '/announcements'
  )
})

test('a critical placed on both banner and dashboard yields to the featured card', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  await mount(
    [
      {
        id: 1,
        type: 'error',
        title: 'On both',
        placements: ['dashboard', 'banner'],
      },
    ],
    '/dashboard'
  )
  expect(screen.queryByRole('button', { name: 'View details' })).toBeNull()
})

test.each([
  ['/dashboard/overview', true],
  ['/dashboard/models', false],
])(
  'a critical stays visible when its own card is absent on %s',
  async (path, newer) => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await mount(
      [
        ...(newer ? [{ id: 2, type: 'ongoing', title: 'Newer' }] : []),
        {
          id: 1,
          type: 'error',
          title: 'Urgent',
          placements: ['dashboard', 'banner'],
        },
      ],
      path
    )
    expect(screen.getByText('Urgent')).toBeVisible()
  }
)

test('a skipped critical never blocks later confirmations, even outside banner and bell placements', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  sessionStorage.setItem('announcement-modal-shown:id:1', '1')
  await mount([
    { id: 1, type: 'error', title: 'Seen' },
    { id: 2, type: 'error', title: 'Second', placements: ['screen'] },
    { id: 3, type: 'error', title: 'Third', placements: ['dashboard'] },
  ])
  await act(() => vi.advanceTimersByTimeAsync(900))
  expect(screen.getByRole('dialog', { name: 'Second' })).toBeVisible()
  fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
  await act(() => vi.advanceTimersByTimeAsync(900))
  expect(screen.getByRole('dialog', { name: 'Third' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'I have read' }))
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual(['id:3'])
})
