import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { AnnouncementsPage } from '../index'

vi.mock('@/lib/api', () => ({
  api: {
    get: vi.fn(async () => ({
      data: {
        success: true,
        data: { notice: 'Legacy notice', imported: false },
      },
    })),
    post: vi.fn(),
  },
  getAnnouncementArchive: async () => ({ success: true, data: [] }),
}))

afterEach(() => useAuthStore.setState(useAuthStore.getInitialState(), true))

function archive(role: number) {
  useAuthStore.getState().auth.setUser({ id: 1, role, username: 'reader' })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AnnouncementsPage />
    </QueryClientProvider>
  )
}

test('a reader does not request root-only legacy notice data', async () => {
  archive(1)
  expect(await screen.findByText('No announcements yet')).toBeVisible()
  expect(api.get).not.toHaveBeenCalled()
})

test('a rejected import keeps the action available and a successful retry dismisses it', async () => {
  vi.mocked(api.post)
    .mockResolvedValueOnce({ data: { success: false, message: 'rejected' } })
    .mockResolvedValueOnce({ data: { success: true } })
  archive(100)
  fireEvent.click(await screen.findByText('Import as announcement'))
  await waitFor(() =>
    expect(screen.getByText('Import as announcement')).toBeEnabled()
  )
  fireEvent.click(screen.getByText('Import as announcement'))
  await waitFor(() => expect(screen.queryByText('Legacy notice')).toBeNull())
  expect(api.post).toHaveBeenCalledTimes(2)
})
