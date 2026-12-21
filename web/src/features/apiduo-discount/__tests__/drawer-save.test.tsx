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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { UsersMutateDrawer } from '@/features/users/components/users-mutate-drawer'
import { UsersProvider } from '@/features/users/components/users-provider'
import { api } from '@/lib/api'

const target = {
  id: 2,
  username: 'member',
  display_name: 'Member',
  role: 1,
  status: 1,
  quota: 0,
  used_quota: 0,
  request_count: 0,
  group: 'default',
}
const discountsUrl = '/api/user/2/discounts'

function openDrawer(readDiscounts: () => Promise<unknown>) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === discountsUrl) return { data: await readDiscounts() }
    if (url === '/api/user/2') return { data: { success: true, data: target } }
    if (url === '/api/authz/catalog') {
      return { data: { success: true, data: { resources: [], roles: [] } } }
    }
    return {
      data: { success: true, data: url === '/api/group/' ? ['default'] : [] },
    }
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const close = vi.fn()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <UsersProvider>
        <UsersMutateDrawer open currentRow={target} onOpenChange={close} />
      </UsersProvider>
    </QueryClientProvider>
  )
  return { put, close }
}

it.each([
  ['business error', async () => ({ success: false })],
  [
    'network error',
    async () => {
      throw new Error('offline')
    },
  ],
] as const)(
  'saves only the profile after a discount read fails with a %s',
  async (_, read) => {
    const user = userEvent.setup()
    const { put, close } = openDrawer(read)
    await user.click(await screen.findByRole('button', { name: '添加一行' }))
    expect(screen.getByRole('button', { name: 'Retry' })).toBeEnabled()
    const rate = screen.getByLabelText('第 1 行折扣，单位折')
    await user.clear(rate)
    await user.type(rate, '7')
    const name = await screen.findByDisplayValue('Member')
    await user.clear(name)
    await user.type(name, 'Edited member')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    await waitFor(() => expect(close).toHaveBeenCalledWith(false))
    expect(put.mock.calls.map(([url]) => url)).toEqual(['/api/user/'])
    expect(put.mock.calls[0][1]).toMatchObject({
      id: target.id,
      display_name: 'Edited member',
    })
  }
)

it('retries the failed read and saves the existing rules along with the draft', async () => {
  const user = userEvent.setup()
  const saved = { groups: 'vip', models: '*', rate: 0.7, until: 0 }
  const read = vi
    .fn()
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValue({
      success: true,
      data: { rules: [saved], usable_groups: ['default', 'vip'] },
    })
  const { put } = openDrawer(read)
  const retry = await screen.findByRole('button', { name: 'Retry' })
  await user.click(screen.getByRole('button', { name: '添加一行' }))
  await user.click(retry)
  expect(await screen.findByLabelText('第 1 行折扣，单位折')).toHaveValue('7')
  expect(screen.getByLabelText('第 2 行折扣，单位折')).toHaveValue('8')
  expect(put).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(discountsUrl, {
      rules: [saved, { groups: 'default', models: '*', rate: 0.8, until: 0 }],
    })
  )
})

it('keeps edits pending when saving a rule against a known empty baseline fails', async () => {
  const user = userEvent.setup()
  const { put, close } = openDrawer(async () => ({
    success: true,
    data: { rules: null, usable_groups: ['default'] },
  }))
  put
    .mockResolvedValueOnce({ data: { success: true } })
    .mockResolvedValueOnce({
      data: { success: false, message: 'Update failed' },
    })
  await user.click(await screen.findByRole('button', { name: '添加一行' }))
  const save = screen.getByRole('button', { name: 'Save changes' })
  await user.click(save)
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(close).not.toHaveBeenCalled()
  await user.click(save)
  await waitFor(() => expect(close).toHaveBeenCalledWith(false))
  const writes = put.mock.calls.filter(([url]) => url === discountsUrl)
  expect(writes).toHaveLength(2)
  expect(writes[1]).toEqual(writes[0])
})
