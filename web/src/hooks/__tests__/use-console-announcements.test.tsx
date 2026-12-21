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
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook as renderReactHook,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { AnnouncementsPanel } from '@/features/dashboard/components/overview/announcements-panel'
import { useConsoleAnnouncements } from '@/hooks/use-console-announcements'
import { useNotifications, getAnnouncementKey } from '@/hooks/use-notifications'
import { getConsoleAnnouncements, getNotice } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

vi.mock('@/lib/api', () => ({
  getConsoleAnnouncements: vi.fn(),
  getNotice: vi.fn(async () => ({ success: true, data: ' Legacy ' })),
}))

const site = vi.hoisted(() => ({
  status: { announcements_enabled: true } as {
    announcements_enabled: boolean
  } | null,
  loading: false,
}))
vi.mock('@/hooks/use-status', () => ({ useStatus: () => site }))

const mockGetConsoleAnnouncements = vi.mocked(getConsoleAnnouncements)
const mockGetNotice = vi.mocked(getNotice)

function Output() {
  const { announcements, changelogs, loading } = useConsoleAnnouncements()
  return (
    <output data-testid='out'>
      {JSON.stringify({
        announcements: announcements.length,
        changelogs: changelogs.length,
        loading,
      })}
    </output>
  )
}

function renderHook() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return {
    client,
    ...render(
      <QueryClientProvider client={client}>
        <Output />
      </QueryClientProvider>
    ),
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  site.status = { announcements_enabled: true }
  site.loading = false
})

afterEach(() => {
  cleanup()
  useNotificationStore.setState(useNotificationStore.getInitialState(), true)
  localStorage.removeItem('notification-storage')
  useAuthStore.setState(useAuthStore.getInitialState(), true)
})

describe('useConsoleAnnouncements', () => {
  test('does not request the login-only feed for anonymous visitors', async () => {
    const { client } = renderHook()

    await waitFor(() => {
      expect(client.isFetching()).toBe(0)
    })
    expect(mockGetConsoleAnnouncements).not.toHaveBeenCalled()
  })

  test('fetches the feed once a user is signed in', async () => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'root',
      role: 100,
      quota: 0,
      used_quota: 0,
      request_count: 0,
    })
    mockGetConsoleAnnouncements.mockResolvedValue({
      success: true,
      data: [
        { id: 1, title: 'Notice', category: 'notice' },
        { id: 2, title: 'Changelog', category: 'changelog' },
      ],
    })

    renderHook()

    await waitFor(() => {
      expect(mockGetConsoleAnnouncements).toHaveBeenCalledTimes(1)
    })
  })
})

function signIn() {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'reader',
    role: 1,
    quota: 0,
    used_quota: 0,
    request_count: 0,
  })
}

function notifications(items: Record<string, unknown>[]) {
  signIn()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['console-announcements'], { success: true, data: items })
  client.setQueryData(['notice'], { success: true, data: ' Legacy ' })
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  )
  return { ...renderReactHook(useNotifications, { wrapper }), wrapper }
}

test('status pending shows loading only for signed-in readers and never requests the feed', () => {
  site.status = null
  site.loading = true
  const { getByTestId } = renderHook()
  expect(getByTestId('out')).toHaveTextContent('"loading":false')
  act(signIn)
  expect(getByTestId('out')).toHaveTextContent('"loading":true')
  expect(mockGetConsoleAnnouncements).not.toHaveBeenCalled()
})

test('opening the bell and switching tabs keeps Notice unread until explicit mark all', () => {
  const { result } = notifications([])
  act(() => result.current.setPopoverOpen(true))
  act(() => result.current.setActiveTab('announcements'))
  expect(result.current.unreadNoticeCount).toBe(1)
  act(() => result.current.markAllAsRead())
  expect(result.current.unreadCount).toBe(0)
})

test('each outlet uses its own placements and defaults, with critical confirmation independent of the bell', () => {
  const { result } = notifications([
    { id: 1, type: 'error', placements: ['popover'] },
    { id: 2, type: 'ongoing', placements: ['dashboard'] },
    { id: 3, type: 'warning', placements: ['banner'] },
    { id: 4, type: 'error', placements: ['banner'] },
    { id: 5, type: 'error' },
    { id: 6, type: 'error', placements: ['screen'] },
    { id: 7, category: 'changelog', placements: [], type: 'error' },
    { id: 8, type: 'default', placements: [] },
  ])
  expect(result.current.announcements.map((item) => item.id)).toEqual([1, 5])
  expect(result.current.unreadAnnouncementsCount).toBe(2)
  expect(result.current.featuredAnnouncement?.id).toBe(2)
  expect(result.current.criticalAnnouncement?.id).toBe(4)
  expect(result.current.unreadChangelogCount).toBe(1)
  expect(
    result.current.unreadCriticalAnnouncements.map((item) => item.id)
  ).toEqual([1, 4, 5, 6])
  act(() => result.current.markAllAsRead())
  expect(
    result.current.unreadCriticalAnnouncements.map((item) => item.id)
  ).toEqual([4, 6])
  expect(result.current.unreadChangelogCount).toBe(1)
})

test('panel click acknowledges the current version across all outlets and leaves older versions distinct', async () => {
  const item = {
    id: 4,
    type: 'error',
    content: 'Alert',
    updatedAt: '2026-11-01T10:00:00Z',
    placements: ['dashboard', 'banner', 'popover'],
  }
  const { result, wrapper } = notifications([
    item,
    { id: 2, content: 'Legacy item' },
    { id: 3, content: 'Bell only', placements: ['popover'] },
    { id: 5, content: 'Banner only', placements: ['banner'] },
  ])
  const router = createRouter({
    history: createMemoryHistory({ initialEntries: ['/dashboard/overview'] }),
    routeTree: createRootRoute({ component: AnnouncementsPanel }),
  })
  await router.load()
  render(<RouterProvider router={router} />, { wrapper })
  expect(screen.queryByText('Bell only')).toBeNull()
  expect(screen.queryByText('Banner only')).toBeNull()
  expect(screen.getByText('Legacy item')).toBeVisible()
  expect(screen.getByRole('button', { name: 'All' }).getAttribute('href')).toBe(
    '/announcements'
  )
  expect(result.current.unreadAnnouncementsCount).toBe(3)
  fireEvent.click(screen.getByRole('button', { name: /Alert/ }))
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
    'id:4:2026-11-01T10:00:00Z',
  ])
  expect(result.current.unreadAnnouncementsCount).toBe(2)
  expect(result.current.featuredAnnouncement).toBeNull()
  expect(result.current.criticalAnnouncement).toBeNull()
  expect(result.current.unreadCriticalAnnouncements).toEqual([])
  expect(getAnnouncementKey({ id: 4 })).toBe('id:4')
})

test('disabled feed hides cached content and leaves stored read keys alone', () => {
  site.status = { announcements_enabled: false }
  useNotificationStore.setState({ readAnnouncementKeys: ['id:1:old'] })
  const { result } = notifications([{ id: 1, updatedAt: 'new' }])
  expect(result.current.announcements).toEqual([])
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
    'id:1:old',
  ])
})

test('failed feed does not remove old read keys', async () => {
  signIn()
  const keys = Array.from({ length: 301 }, (_, i) => `id:${i}`)
  useNotificationStore.setState({ readAnnouncementKeys: keys })
  mockGetConsoleAnnouncements.mockResolvedValue({
    success: false,
    message: 'failure',
  })
  const { client } = renderHook()
  await waitFor(() =>
    expect(client.getQueryState(['console-announcements'])?.status).toBe(
      'error'
    )
  )
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual(keys)
})

test('successful load reconciles reads for the full feed before per-surface limits', () => {
  useNotificationStore.setState({
    readAnnouncementKeys: ['id:71:old', 'id:72:current'],
  })
  const { result } = notifications([
    ...Array.from({ length: 20 }, (_, id) => ({
      id,
      placements: ['dashboard'],
    })),
    { id: 71, updatedAt: 'new', type: 'error', placements: ['banner'] },
    { id: 72, updatedAt: 'current', placements: ['popover'] },
  ])
  expect(result.current.criticalAnnouncement?.id).toBe(71)
  expect(result.current.announcements).toHaveLength(1)
  expect(result.current.unreadAnnouncementsCount).toBe(0)
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
    'id:72:current',
  ])
})

test('panel keeps its archive action while loading, after failure and on empty retry', async () => {
  signIn()
  let rejectFeed!: (error: Error) => void
  mockGetConsoleAnnouncements
    .mockReturnValueOnce(
      new Promise((_, reject) => {
        rejectFeed = reject
      })
    )
    .mockResolvedValueOnce({ success: true, data: [] })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const router = createRouter({
    history: createMemoryHistory({ initialEntries: ['/dashboard/overview'] }),
    routeTree: createRootRoute({ component: AnnouncementsPanel }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  expect(screen.getByRole('button', { name: 'All' })).toHaveAttribute(
    'href',
    '/announcements'
  )
  rejectFeed(new Error('feed unavailable'))
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No announcements at this time')).toBeVisible()
  expect(screen.getByRole('button', { name: 'All' })).toHaveAttribute(
    'href',
    '/announcements'
  )
})

test('anonymous visitors do not request the login-only notice payload', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  )
  renderReactHook(useNotifications, { wrapper })
  await act(async () => {
    await Promise.resolve()
  })
  expect(mockGetNotice).not.toHaveBeenCalled()
})

test('signed-in readers still request the legacy notice payload', async () => {
  signIn()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  )
  renderReactHook(useNotifications, { wrapper })
  await waitFor(() => expect(mockGetNotice).toHaveBeenCalledTimes(1))
})
