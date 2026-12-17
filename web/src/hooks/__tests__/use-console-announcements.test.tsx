import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { useConsoleAnnouncements } from '@/hooks/use-console-announcements'
import { getConsoleAnnouncements } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

vi.mock('@/lib/api', () => ({
  getConsoleAnnouncements: vi.fn(),
}))

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({
    status: { announcements_enabled: true },
    loading: false,
    error: null,
  }),
}))

const mockGetConsoleAnnouncements = vi.mocked(getConsoleAnnouncements)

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
})

afterEach(() => {
  cleanup()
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
