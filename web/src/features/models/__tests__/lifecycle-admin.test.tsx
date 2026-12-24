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
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ModelLifecycleAdmin } from '../components/model-lifecycle-admin'

const base = '/api/apiduo/admin/model-lifecycle'
const sale = {
  model_name: 'model-A',
  lifecycle: { state: 'sale', days_left: null },
  recommend_retire: true,
  last_used_at: 0,
  protected: false,
}
const summary = {
  sale: 1,
  urgent: 1,
  auto: 0,
  warn: 0,
  recommend_retire: 1,
  retired: 0,
  pending: 0,
  new: 0,
  protected: 0,
}
const models = {
  summary,
  models: [
    sale,
    {
      ...sale,
      model_name: 'model-B',
      recommend_retire: false,
      lifecycle: { state: 'urgent', days_left: 2 },
    },
  ],
}
const campaign = {
  id: 7,
  name: 'Winter',
  theme: 'snow',
  factor: 0.85,
  kind: 'discount',
  scope_models: 'a,b',
  groups: 'vip,pro',
  start_at: 1798112101,
  end_at: 1798115999,
  enabled: false,
  priority: 4,
  copy: 'Winter sale',
  per_user_day_quota: 10,
  total_budget: 100,
}
function renderAdmin() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ModelLifecycleAdmin />
    </QueryClientProvider>
  )
  return userEvent.setup()
}
afterEach(() => vi.restoreAllMocks())

it('combines recommendation filtering with name search and confirms retirement before posting', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: models },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = renderAdmin()
  const filter = await screen.findByRole('button', {
    name: 'Recommended for retirement 1',
  })
  await user.click(filter)
  expect(filter).toHaveAttribute('aria-pressed', 'true')
  expect(screen.queryByText('model-B')).not.toBeInTheDocument()
  await user.type(screen.getByRole('searchbox'), 'MODEL-B')
  expect(await screen.findByText('No Models Found')).toBeVisible()
  await user.clear(screen.getByRole('searchbox'))
  await user.click(screen.getByRole('button', { name: 'Confirm retirement' }))
  expect(post).not.toHaveBeenCalled()
  const dialog = await screen.findByRole('alertdialog')
  await user.click(within(dialog).getByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(`${base}/actions`, {
      action: 'retire',
      model_name: 'model-A',
    })
  )
})

it('keeps promotions usable when models fail and toggles with a complete payload', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Snapshot unavailable' },
    })
    .mockResolvedValue({
      data: { success: true, data: { promotions: [campaign] } },
    })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = renderAdmin()
  expect(await screen.findByText('Snapshot unavailable')).toBeVisible()
  await user.click(screen.getByRole('tab', { name: 'Promotions' }))
  await user.click(
    await screen.findByRole('switch', { name: 'Enable promotion Winter' })
  )
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(`${base}/promotions/7`, {
      name: 'Winter',
      theme: 'snow',
      factor: 0.85,
      kind: 'discount',
      scope_models: ['a', 'b'],
      groups: ['vip', 'pro'],
      start_at: 1798112101,
      end_at: 1798115999,
      enabled: true,
      priority: 4,
      copy: 'Winter sale',
      per_user_day_quota: 10,
      total_budget: 100,
    })
  )
})

it('keeps the edited campaign open with server errors and preserves seconds on retry', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: models } })
    .mockResolvedValue({
      data: { success: true, data: { promotions: [campaign] } },
    })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Invalid campaign' },
    })
    .mockResolvedValue({ data: { success: true } })
  const error = vi.spyOn(toast, 'error')
  const user = renderAdmin()
  await user.click(screen.getByRole('tab', { name: 'Promotions' }))
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(dialog.getByLabelText('Models'), '{Enter}c')
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(error.mock.calls[0]?.[0]).toBe('Invalid campaign'))
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(put).toHaveBeenLastCalledWith(
    `${base}/promotions/7`,
    expect.objectContaining({
      scope_models: ['a', 'b', 'c'],
      start_at: 1798112101,
      end_at: 1798115999,
    })
  )
})

it('creates a discount from the empty state only after a valid local time range is entered', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: models } })
    .mockResolvedValue({ data: { success: true, data: { promotions: [] } } })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = renderAdmin()
  await user.click(screen.getByRole('tab', { name: 'Promotions' }))
  expect(await screen.findByText('No promotions')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Create promotion' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(dialog.getByLabelText('Name'), 'Spring')
  const start = dialog.getByLabelText('Start Time')
  const end = dialog.getByLabelText('End Time')
  fireEvent.change(start, { target: { value: '2027-02-01T12:05' } })
  fireEvent.change(end, { target: { value: '2027-02-01T12:04' } })
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  expect(
    await dialog.findByText('End time must be after start time')
  ).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  fireEvent.change(end, { target: { value: '2027-02-01T12:06' } })
  await user.click(dialog.getByRole('switch'))
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(`${base}/promotions`, {
      name: 'Spring',
      theme: '',
      factor: 0.8,
      kind: 'discount',
      scope_models: [],
      groups: [],
      start_at: new Date(2027, 1, 1, 12, 5).getTime() / 1000,
      end_at: new Date(2027, 1, 1, 12, 6).getTime() / 1000,
      enabled: true,
      priority: 0,
      copy: '',
      per_user_day_quota: 0,
      total_budget: 0,
    })
  )
})

it('requires confirmation before deleting the selected promotion and refreshes the list', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: models } })
    .mockResolvedValueOnce({
      data: { success: true, data: { promotions: [campaign] } },
    })
    .mockResolvedValue({ data: { success: true, data: { promotions: [] } } })
  const remove = vi
    .spyOn(api, 'delete')
    .mockResolvedValue({ data: { success: true } })
  const user = renderAdmin()
  await user.click(screen.getByRole('tab', { name: 'Promotions' }))
  await user.click(await screen.findByRole('button', { name: 'Delete' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(dialog.getByText('Winter')).toBeVisible()
  expect(remove).not.toHaveBeenCalled()
  await user.click(dialog.getByRole('button', { name: 'Delete' }))
  expect(await screen.findByText('No promotions')).toBeVisible()
  expect(remove).toHaveBeenCalledWith(`${base}/promotions/7`)
})
