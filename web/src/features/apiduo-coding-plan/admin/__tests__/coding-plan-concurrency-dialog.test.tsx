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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { UserSubscriptionsDialog } from '@/features/subscriptions/components/dialogs/user-subscriptions-dialog'
import {
  userSubscriptionSchema,
  type UserSubscription,
} from '@/features/subscriptions/types'
import { api } from '@/lib/api'

const subscription = userSubscriptionSchema.parse({
  id: 51,
  user_id: 7,
  plan_id: 3,
  status: 'active',
  start_time: 1700000000,
  end_time: 4102444800,
  amount_total: 100,
  amount_used: 10,
  coding_enabled: true,
  coding_concurrency_limit: 4,
})

function renderSubscriptions(rows: UserSubscription[] = [subscription]) {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/subscription/admin/plans'
          ? [{ plan: { id: 3, title: 'Pro' } }]
          : rows.map((sub) => ({ subscription: sub })),
    },
  }))
  const patch = vi
    .spyOn(api, 'patch')
    .mockRejectedValue(new Error('Unexpected patch'))
  render(
    <QueryClientProvider client={new QueryClient()}>
      <UserSubscriptionsDialog
        open
        onOpenChange={vi.fn()}
        user={{ id: 7, username: 'Ada' }}
      />
    </QueryClientProvider>
  )
  return { user, get, patch }
}

afterEach(() => vi.restoreAllMocks())

async function openEditor(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'Actions' }))
  await user.click(
    await screen.findByRole('menuitem', { name: 'Adjust concurrency limit' })
  )
  const dialog = within(
    await screen.findByRole('dialog', { name: 'Adjust concurrency limit' })
  )
  return {
    dialog,
    limit: dialog.getByRole('textbox', { name: /New concurrency limit/ }),
    reason: dialog.getByRole('textbox', { name: /Reason/ }),
    save: dialog.getByRole('button', { name: 'Save changes' }),
  }
}

it('omits the concurrency label and action for an ordinary subscription', async () => {
  const { user } = renderSubscriptions([
    { ...subscription, coding_enabled: false },
  ])
  const actions = await screen.findByRole('button', { name: 'Actions' })
  expect(screen.queryByText(/Concurrency limit/)).not.toBeInTheDocument()
  await user.click(actions)
  expect(
    await screen.findByRole('menuitem', { name: 'Reset quota' })
  ).toBeInTheDocument()
  expect(
    screen.queryByRole('menuitem', { name: 'Adjust concurrency limit' })
  ).not.toBeInTheDocument()
})

it.each([
  { status: 'cancelled' },
  { end_time: 1 },
  { coding_concurrency_limit: undefined },
])(
  'disables editing for an unavailable Coding subscription %o',
  async (overrides) => {
    const { user } = renderSubscriptions([{ ...subscription, ...overrides }])
    await user.click(await screen.findByRole('button', { name: 'Actions' }))
    expect(
      await screen.findByRole('menuitem', { name: 'Adjust concurrency limit' })
    ).toHaveAttribute('aria-disabled', 'true')
  }
)

it('rejects fractional or out-of-range limits and blank or oversized reasons', async () => {
  const { user, patch } = renderSubscriptions()
  const { limit, reason, save, dialog } = await openEditor(user)
  for (const value of ['1.5', '0', '1001', '-1', '1e2', '']) {
    fireEvent.change(limit, { target: { value } })
    await user.click(save)
    expect(
      await dialog.findByText('Enter an integer from 1 to 1000.')
    ).toBeInTheDocument()
    expect(limit).toHaveAttribute('aria-invalid', 'true')
  }
  await user.type(limit, '1')
  for (const value of ['  ', '界'.repeat(201)]) {
    fireEvent.change(reason, { target: { value } })
    await user.click(save)
    expect(
      await dialog.findByText('Enter a reason between 1 and 200 characters.')
    ).toBeInTheDocument()
    expect(reason).toHaveAttribute('aria-invalid', 'true')
  }
  expect(patch).not.toHaveBeenCalled()
})

it('submits the observed limit once, then reloads the subscription and closes', async () => {
  const rows = [subscription]
  const { user, patch, get } = renderSubscriptions(rows)
  let finish!: () => void
  patch.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = () =>
          resolve({
            data: {
              success: true,
              data: { changed: true, coding_concurrency_limit: 1000 },
            },
          })
      })
  )
  expect(await screen.findByText('Concurrency limit · 4')).toBeInTheDocument()
  const { limit, reason, save, dialog } = await openEditor(user)
  expect(dialog.getByText(/Ada #7/)).toBeInTheDocument()
  expect(dialog.getByText(/Subscription #51 · Pro/)).toBeInTheDocument()
  expect(dialog.getByText('Concurrency limit · 4')).toBeInTheDocument()
  await user.clear(limit)
  await user.type(limit, '1000')
  const text = '🛠'.repeat(200)
  fireEvent.change(reason, { target: { value: `  ${text} ` } })
  await user.click(limit)
  await user.keyboard('{Enter}')
  await waitFor(() => expect(save).toBeDisabled())
  expect(reason).toBeDisabled()
  await user.click(save)
  expect(patch).toHaveBeenCalledTimes(1)
  expect(patch).toHaveBeenCalledWith(
    '/api/apiduo/admin/coding/subscriptions/51/concurrency',
    {
      coding_concurrency_limit: 1000,
      expected_concurrency_limit: 4,
      reason: text,
    }
  )
  rows[0] = { ...subscription, coding_concurrency_limit: 1000 }
  finish()
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Adjust concurrency limit' })
    ).not.toBeInTheDocument()
  )
  expect(
    await screen.findByText('Concurrency limit · 1,000')
  ).toBeInTheDocument()
  expect(get).toHaveBeenLastCalledWith(
    '/api/subscription/admin/users/7/subscriptions'
  )
})

it('keeps the draft on conflict and requires confirmation before using the new value', async () => {
  const { user, patch } = renderSubscriptions()
  patch
    .mockResolvedValueOnce({
      data: {
        success: false,
        code: 'coding_concurrency_conflict',
        current_concurrency_limit: 8,
      },
    })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { changed: true, coding_concurrency_limit: 1 },
      },
    })
  const { limit, reason, save, dialog } = await openEditor(user)
  await user.clear(limit)
  await user.type(limit, '1')
  await user.type(reason, 'Support request')
  await user.click(save)
  expect(await dialog.findByRole('alert')).toHaveTextContent(
    'The concurrency limit has changed.'
  )
  expect(dialog.getByText('Concurrency limit · 8')).toBeInTheDocument()
  expect(limit).toHaveValue('1')
  expect(reason).toHaveValue('Support request')
  expect(save).toBeDisabled()
  await user.click(
    dialog.getByRole('button', { name: 'Confirm current limit (8)' })
  )
  expect(patch).toHaveBeenCalledTimes(1)
  await user.click(save)
  await waitFor(() =>
    expect(patch).toHaveBeenLastCalledWith(
      '/api/apiduo/admin/coding/subscriptions/51/concurrency',
      {
        coding_concurrency_limit: 1,
        expected_concurrency_limit: 8,
        reason: 'Support request',
      }
    )
  )
})
