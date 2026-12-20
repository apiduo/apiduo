import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { NotificationPopover } from '../notification-popover'

async function mount(onOpenChange = vi.fn(), onRetry?: () => void) {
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
        announcements={[]}
        loading={false}
        onRetry={onRetry}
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
