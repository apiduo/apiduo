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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterAll, beforeAll, expect, test, vi } from 'vitest'

import { NotificationPopover } from '../notification-popover'

// jsdom lacks the Web Animations API the announcement list's scroll area waits on.
const getAnimationsDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'getAnimations'
)

beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
})

afterAll(() => {
  if (getAnimationsDescriptor) {
    Object.defineProperty(
      HTMLElement.prototype,
      'getAnimations',
      getAnimationsDescriptor
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
  }
})

interface PopoverAnnouncement {
  id?: number | string
  title?: string
  content?: string
  type?: string
  publishDate?: string | Date
  phases?: { at: string; title: string; desc?: string }[]
}

async function mount(
  onOpenChange = vi.fn(),
  onRetry?: () => void,
  props: {
    announcements?: PopoverAnnouncement[]
    onMarkAnnouncementRead?: (item: PopoverAnnouncement) => void
  } = {}
) {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  const rootRoute = createRootRoute({
    component: () => (
      <NotificationPopover
        open
        onOpenChange={onOpenChange}
        unreadCount={0}
        activeTab='announcements'
        onTabChange={() => {}}
        notice=''
        announcements={props.announcements ?? []}
        loading={false}
        onRetry={onRetry}
        onMarkAnnouncementRead={props.onMarkAnnouncementRead}
        onMarkAllRead={() => {}}
      />
    ),
  })
  const announcementsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/announcements',
    component: () => null,
  })
  const router = createRouter({
    history: createMemoryHistory({ initialEntries: ['/dashboard/overview'] }),
    routeTree: rootRoute.addChildren([announcementsRoute]),
  })
  await router.load()
  render(<RouterProvider router={router} />)
  return { router, onOpenChange }
}

test('the bell exposes the announcement archive even when the list is empty', async () => {
  const { router, onOpenChange } = await mount()
  // Button + Link 在本项目里按 Base UI 约定渲染成 role=button 的 <a>。
  const link = await screen.findByRole('button', {
    name: /View all announcements/,
  })
  expect(link).toHaveAttribute('href', '/announcements')

  fireEvent.click(link)
  await waitFor(() =>
    expect(router.state.location.pathname).toBe('/announcements')
  )
  expect(onOpenChange).toHaveBeenCalledWith(false)
})

test('a failed tab offers retry without claiming the list is empty or hiding the archive', async () => {
  const retry = vi.fn()
  await mount(vi.fn(), retry)
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(retry).toHaveBeenCalledOnce()
  expect(screen.queryByText('No system announcements')).toBeNull()
  expect(
    screen.getByRole('button', { name: /View all announcements/ })
  ).toBeVisible()
})

test('clicking a bell announcement marks it read, closes the bell and opens full details', async () => {
  const onOpenChange = vi.fn()
  const onRead = vi.fn()
  const item: PopoverAnnouncement = {
    id: 3,
    title: 'Maintenance',
    content:
      'Full maintenance body that is far longer than the two-line bell preview.',
    type: 'warning',
    publishDate: '2026-12-20T10:00:00Z',
  }
  await mount(onOpenChange, undefined, {
    announcements: [item],
    onMarkAnnouncementRead: onRead,
  })
  const row = await screen.findByRole('button', { name: /Maintenance/ })
  fireEvent.click(row)
  expect(onRead).toHaveBeenCalledWith(item)
  expect(onOpenChange).toHaveBeenCalledWith(false)
  const dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByText('Maintenance')).toBeVisible()
  expect(
    within(dialog).getByText(/Full maintenance body that is far longer/)
  ).toBeVisible()
})
