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
import { toast } from 'sonner'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { CodingPlanUncertainReservation } from '../../types'
import { CodingPlanSubscriptionOpsSection } from '../coding-plan-subscription-ops-section'

const base = '/api/apiduo/admin/coding/subscriptions/51'
const reservation: CodingPlanUncertainReservation = {
  id: 12,
  request_id: 'req:abc+1',
  user_id: 7,
  token_id: 4,
  seat_id: 2,
  model_name: 'example-model',
  reserved_quota: 1200,
  execution_state: 'uncertain',
  settlement_pending: false,
  reserved_at: 1700000000,
  updated_at: 1700000060,
  revision: 3,
}

function page(items: CodingPlanUncertainReservation[] = [], next_cursor = 0) {
  return { data: { success: true, data: { items, next_cursor } } }
}

function renderOps() {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockResolvedValue(page())
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValue(new Error('Unexpected POST'))
  const success = vi.spyOn(toast, 'success').mockReturnValue(1)
  const error = vi.spyOn(toast, 'error').mockReturnValue(2)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <CodingPlanSubscriptionOpsSection />
    </QueryClientProvider>
  )
  const subscription = screen.getByRole('textbox', { name: 'Subscription ID' })
  return { user, subscription, get, post, success, error }
}

async function openResolution() {
  const ops = renderOps()
  ops.get.mockResolvedValueOnce(page([reservation]))
  await ops.user.type(ops.subscription, '51{Enter}')
  await ops.user.click(
    await screen.findByRole('button', { name: 'Resolve reservation' })
  )
  const dialog = within(
    await screen.findByRole('dialog', { name: 'Resolve reservation' })
  )
  return {
    ...ops,
    actual: dialog.getByLabelText('Actual quota'),
    revision: dialog.getByLabelText('Expected revision'),
    reason: dialog.getByLabelText(/Reason/),
    evidence: dialog.getByLabelText(/Evidence/),
    submit: dialog.getByRole('button', { name: 'Confirm settlement' }),
  }
}

it('rejects invalid IDs and shows loading then an empty list for a valid subscription', async () => {
  const { get, user, subscription } = renderOps()
  expect(get).not.toHaveBeenCalled()
  await user.type(subscription, '0{Enter}')
  expect(await screen.findByText('Invalid subscription ID')).toBeVisible()
  expect(get).not.toHaveBeenCalled()
  let finish!: () => void
  get.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = () => resolve(page())
      })
  )
  await user.clear(subscription)
  await user.type(subscription, '51{Enter}')
  expect(await screen.findByText('Loading...')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Load reservations' })
  ).toBeDisabled()
  expect(get).toHaveBeenCalledWith(`${base}/uncertain-reservations`, {
    params: { cursor: 0, limit: 50 },
  })
  finish()
  expect(await screen.findByText('No uncertain reservations.')).toBeVisible()
})

it('keeps rows on a page error, retries the same cursor and clears the target when the ID changes', async () => {
  const { get, user, subscription } = renderOps()
  get
    .mockResolvedValueOnce(page([reservation], 12))
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce(
      page([
        {
          ...reservation,
          id: 15,
          request_id: 'pending',
          settlement_pending: true,
        },
      ])
    )
  await user.type(subscription, '51{Enter}')
  expect(await screen.findByText(reservation.request_id)).toBeVisible()
  expect(screen.getByText('1,200')).toBeVisible()
  expect(screen.getByText('example-model')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Load more' }))
  expect(await screen.findByText('Could not load reservations.')).toBeVisible()
  expect(screen.getByText(reservation.request_id)).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('pending')).toBeVisible()
  expect(get).toHaveBeenLastCalledWith(`${base}/uncertain-reservations`, {
    params: { cursor: 12, limit: 50 },
  })
  expect(
    screen.getByRole('button', { name: 'Settlement pending' })
  ).toBeDisabled()
  expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
  await user.clear(subscription)
  expect(screen.queryByText(reservation.request_id)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Rebuild Gate' })).toBeNull()
})

it('requires confirmation, sends the replay key and shows the operation ID returned by Gate', async () => {
  const { post, user, subscription } = renderOps()
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: { subscription_id: 51, rebuilt: true, operation_id: 'gate.51:v2' },
    },
  })
  await user.type(subscription, '51{Enter}')
  const button = await screen.findByRole('button', { name: 'Rebuild Gate' })
  await user.type(screen.getByLabelText(/Operation ID/), 'gate.51:v2')
  await user.type(screen.getByLabelText(/Reason/), ' repair ')
  await user.click(button)
  const dialog = within(await screen.findByRole('alertdialog', { name: /#51/ }))
  expect(post).not.toHaveBeenCalled()
  await user.click(dialog.getByRole('button', { name: 'Rebuild Gate' }))
  expect(await screen.findByRole('status')).toHaveTextContent('gate.51:v2')
  expect(post).toHaveBeenCalledWith(`${base}/gate/rebuild`, {
    operation_id: 'gate.51:v2',
    reason: 'repair',
  })
})

it('blocks invalid Gate fields and lets the server generate an ID for an empty form', async () => {
  const { user, subscription, post } = renderOps()
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        subscription_id: 51,
        rebuilt: true,
        operation_id: 'generated-42',
      },
    },
  })
  await user.type(subscription, '51{Enter}')
  const button = await screen.findByRole('button', { name: 'Rebuild Gate' })
  const key = screen.getByLabelText(/Operation ID/)
  const reason = screen.getByLabelText(/Reason/)
  await user.type(key, 'bad/id')
  fireEvent.change(reason, { target: { value: '界'.repeat(201) } })
  await user.click(button)
  expect(await screen.findAllByRole('alert')).toHaveLength(2)
  expect(screen.queryByRole('alertdialog')).toBeNull()
  await user.clear(key)
  await user.clear(reason)
  await user.click(button)
  const dialog = within(await screen.findByRole('alertdialog'))
  await user.click(dialog.getByRole('button', { name: 'Rebuild Gate' }))
  expect(await screen.findByRole('status')).toHaveTextContent('generated-42')
  expect(post).toHaveBeenCalledWith(`${base}/gate/rebuild`, {})
})

it('keeps the server error visible and never announces a failed Gate operation as a success', async () => {
  const { user, subscription, post, error } = renderOps()
  post.mockResolvedValueOnce({
    data: { success: false, message: 'Gate unavailable' },
  })
  await user.type(subscription, '51{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Rebuild Gate' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  await user.click(dialog.getByRole('button', { name: 'Rebuild Gate' }))
  await waitFor(() => expect(error).toHaveBeenCalledWith('Gate unavailable'))
  expect(screen.queryByRole('status')).toBeNull()
})

it('rejects blank or oversized evidence and reason and out-of-range or fractional quota', async () => {
  const { user, actual, reason, evidence, submit, post } =
    await openResolution()
  await user.type(reason, '  ')
  await user.click(submit)
  expect(
    await screen.findByText('Enter a reason between 1 and 200 characters.')
  ).toBeVisible()
  expect(
    screen.getByText('Enter evidence between 1 and 500 characters.')
  ).toBeVisible()
  fireEvent.change(reason, { target: { value: 'a'.repeat(201) } })
  fireEvent.change(evidence, { target: { value: '界'.repeat(501) } })
  for (const value of ['', '-1', '1.5', '2147483648']) {
    fireEvent.change(actual, { target: { value } })
    await user.click(submit)
    expect(actual).toHaveAttribute('aria-invalid', 'true')
  }
  expect(reason).toHaveAttribute('aria-invalid', 'true')
  expect(evidence).toHaveAttribute('aria-invalid', 'true')
  expect(post).not.toHaveBeenCalled()
})

it('submits a zero charge with the observed revision, closes and reloads after success', async () => {
  const {
    user,
    actual,
    revision,
    reason,
    evidence,
    submit,
    post,
    get,
    success,
  } = await openResolution()
  expect(actual).toHaveValue('1200')
  expect(revision).toHaveValue('3')
  expect(revision).toHaveAttribute('readonly')
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        ...reservation,
        subscription_id: 51,
        settled_quota: 0,
        delta: -1200,
        revision: 4,
      },
    },
  })
  await user.clear(actual)
  await user.type(actual, '0')
  await user.type(reason, ' cancelled ')
  await user.type(evidence, ' ticket 42 ')
  await user.click(submit)
  expect(await screen.findByText('No uncertain reservations.')).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    `${base}/uncertain-reservations/req%3Aabc%2B1/resolve`,
    {
      actual_quota: 0,
      expected_revision: 3,
      reason: 'cancelled',
      evidence: 'ticket 42',
    }
  )
  expect(success).toHaveBeenCalledWith('Reservation resolved')
  expect(get).toHaveBeenCalledTimes(2)
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('reports a 409 conflict and reloads the new revision without resubmitting', async () => {
  const { user, reason, evidence, submit, post, get, error, success } =
    await openResolution()
  post.mockRejectedValueOnce({
    response: { status: 409, data: { code: 'coding_uncertain_conflict' } },
  })
  get.mockResolvedValueOnce(page([{ ...reservation, revision: 4 }]))
  await user.type(reason, 'correct usage')
  await user.type(evidence, 'vendor statement')
  await user.click(submit)
  await waitFor(() =>
    expect(error).toHaveBeenCalledWith(
      expect.stringContaining('Reservation conflict')
    )
  )
  expect(await screen.findByText('4')).toBeVisible()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(success).not.toHaveBeenCalled()
  expect(post).toHaveBeenCalledTimes(1)
  expect(get).toHaveBeenCalledTimes(2)
})
