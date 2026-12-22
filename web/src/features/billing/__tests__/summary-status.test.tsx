import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { Billing } from '../index'

const auth = useAuthStore.getState().auth
afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.setState({ auth })
})

test.each([
  { partial: true, is_draft: false, label: 'Partially issued' },
  { partial: false, is_draft: true, label: 'Live' },
  { partial: false, is_draft: false, label: 'Issued' },
])(
  'all-user billing shows $label for the server status',
  async ({ partial, is_draft, label }) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'owner', role: ROLE.ADMIN })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          period: '2025-10',
          partial,
          is_draft,
          items: [
            {
              user_id: 1,
              username: 'owner',
              requests: 1,
              errors: 0,
              refunds: 0,
              amount: '1',
              currency: 'USD',
              quota: 10,
              is_issued: !is_draft,
            },
          ],
        },
      },
    })
    render(
      <QueryClientProvider client={client}>
        <Billing
          search={{ period: '2025-10', scope: 'all' }}
          onSearchChange={vi.fn()}
        />
      </QueryClientProvider>
    )
    await screen.findByPlaceholderText('Filter by username or user ID')
    expect(screen.getAllByText(label)).toHaveLength(label === 'Issued' ? 2 : 1)
    client.clear()
  }
)

test('retired statements show expiry instead of live amounts or a detail link', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'admin', role: ROLE.ADMIN })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        period: '2025-10',
        partial: false,
        is_draft: false,
        items: [
          {
            user_id: 2,
            username: 'retired-owner',
            status: 'retired',
            is_issued: true,
            amount: '12345',
            currency: 'USD',
            quota: 77,
            requests: 0,
            errors: 0,
            refunds: 0,
          },
        ],
      },
    },
  })
  render(
    <QueryClientProvider client={client}>
      <Billing
        search={{ period: '2025-10', scope: 'all' }}
        onSearchChange={vi.fn()}
      />
    </QueryClientProvider>
  )
  expect(
    (await screen.findAllByText('Archive expired')).length
  ).toBeGreaterThan(0)
  expect(screen.queryByRole('button', { name: 'retired-owner' })).toBeNull()
  expect(screen.queryByText(/12,?345/)).toBeNull()
  expect(screen.queryByText('Live')).toBeNull()
  client.clear()
})
