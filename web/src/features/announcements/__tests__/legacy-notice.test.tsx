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
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { api, getAnnouncementArchive } from '@/lib/api'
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
  getAnnouncementArchive: vi.fn(async () => ({ success: true, data: [] })),
}))

afterEach(() => useAuthStore.setState(useAuthStore.getInitialState(), true))

function archive(role: number) {
  useAuthStore.getState().auth.setUser({ id: 1, role, username: 'reader' })
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <AnnouncementsPage />
    </QueryClientProvider>
  )
}

test('a failed archive offers retry instead of an empty history', async () => {
  vi.mocked(getAnnouncementArchive).mockRejectedValueOnce(new Error('offline'))
  archive(1)
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(screen.queryByText('No announcements yet')).toBeNull()
  fireEvent.click(retry)
  expect(await screen.findByText('No announcements yet')).toBeVisible()
})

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

test('titled archived announcements expose the full multiline body and wrap mobile filters', async () => {
  const content = `First\nSecond\nThird\n${'long'.repeat(60)}`
  vi.mocked(getAnnouncementArchive).mockResolvedValueOnce({
    success: true,
    data: [
      { id: 1, title: 'Expired', publishDate: '2026-01-01T00:00:00Z', content },
    ],
  })
  archive(1)
  const article = await screen.findByRole('article')
  expect(article).toHaveClass('wrap-anywhere')
  expect(screen.getByText(/First Second Third/)).not.toHaveClass('line-clamp-3')
  expect(screen.getByRole('group', { name: 'Type' })).toHaveClass('flex-wrap')
})
