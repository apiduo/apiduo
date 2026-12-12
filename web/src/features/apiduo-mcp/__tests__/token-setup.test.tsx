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
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import type { PropsWithChildren } from 'react'
import { toast } from 'sonner'
import { expect, it, vi } from 'vitest'

import { ApiduoMcp } from '..'

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('@/lib/api', () => ({ api: { get, post } }))
vi.mock('sonner', () => ({ toast: { error: vi.fn(), success: vi.fn() } }))
vi.mock('@/components/layout', () => {
  const Layout = ({ children }: PropsWithChildren) => children
  return { SectionPageLayout: Object.assign(Layout, { Content: Layout }) }
})
vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: PropsWithChildren) => children,
}))

const token = (id: number, name: string) => ({
  id,
  name,
  key: 'masked',
  status: 1,
  expired_time: -1,
  unlimited_quota: true,
})
const list = (...items: ReturnType<typeof token>[]) => ({
  data: { success: true, data: { items } },
})
function openPage() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ApiduoMcp />
    </QueryClientProvider>
  )
}

it('shows the server rejection without reporting success or selecting a token', async () => {
  get
    .mockResolvedValueOnce(list())
    .mockResolvedValue(list(token(9, 'Concurrent token')))
  post.mockResolvedValue({
    data: { success: false, message: 'Token limit reached' },
  })
  openPage()
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'New MCP token' })).toBeEnabled()
  )
  fireEvent.click(screen.getByRole('button', { name: 'New MCP token' }))
  await waitFor(() =>
    expect(toast.error).toHaveBeenCalledWith('Token limit reached')
  )
  expect(toast.success).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: 'New MCP token' })).toBeEnabled()
  expect(post.mock.calls.map(([url]) => url)).toEqual(['/api/token/'])
})

it('selects the returned ID when a concurrent creation has a larger ID', async () => {
  get
    .mockResolvedValueOnce(list())
    .mockResolvedValue(list(token(99, 'Other token'), token(12, 'My token')))
  post
    .mockResolvedValueOnce({ data: { success: true, data: { id: 12 } } })
    .mockResolvedValue({
      data: { success: true, data: { key: 'sk-change-me' } },
    })
  openPage()
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'New MCP token' })).toBeEnabled()
  )
  fireEvent.click(screen.getByRole('button', { name: 'New MCP token' }))
  await screen.findByRole('button', { name: /My token/ })
  expect(post).toHaveBeenCalledWith('/api/token/12/key')
  expect(post).not.toHaveBeenCalledWith('/api/token/99/key')
})

it('matches the submitted name when an older gateway omits the ID', async () => {
  get.mockResolvedValueOnce(list())
  post.mockImplementation(async (path: string, body?: { name: string }) => {
    if (path === '/api/token/' && body) {
      get.mockResolvedValue(
        list(token(99, 'Concurrent token'), token(12, body.name))
      )
      return { data: { success: true } }
    }
    return { data: { success: true, data: { key: 'sk-change-me' } } }
  })
  openPage()
  const create = screen.getByRole('button', { name: 'New MCP token' })
  await waitFor(() => expect(create).toBeEnabled())
  fireEvent.click(create)
  await waitFor(() => expect(post).toHaveBeenCalledWith('/api/token/12/key'))
  expect(post).not.toHaveBeenCalledWith('/api/token/99/key')
})

it.each([
  { success: true, data: { key: '' } },
  { success: false, message: 'Key unavailable' },
])(
  'disables credential copies until a retry returns the key, while URL copy works',
  async (response) => {
    get.mockResolvedValue(list(token(7, 'Selected token')))
    let resolveKey!: (value: { data: typeof response }) => void
    const pending = new Promise((resolve) => {
      resolveKey = resolve
    })
    post.mockReturnValueOnce(pending).mockResolvedValue({
      data: { success: true, data: { key: 'sk-change-me' } },
    })
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    openPage()
    await screen.findByRole('button', { name: /Selected token/ })
    const copyRow = (label: string) => {
      const row = screen.getByText(label, { exact: true }).parentElement
      if (!row) throw new Error('Missing MCP field row')
      return within(row).getByRole('button', { name: 'Copy' })
    }
    const copyAll = screen.getByRole('button', { name: 'Copy all' })
    const copyJson = within(
      screen.getByText('Use a config file (JSON)')
    ).getByRole('button', { name: 'Copy' })
    for (const button of [copyRow('请求头'), copyAll, copyJson]) {
      expect(button).toBeDisabled()
    }
    fireEvent.click(copyRow('服务器 URL'))
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(expect.stringContaining('/mcp'))
    )
    await act(async () => resolveKey({ data: response }))
    expect(copyAll).toBeDisabled()
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(copyAll).toBeEnabled())
    fireEvent.click(copyJson)
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        expect.stringContaining('Bearer sk-change-me')
      )
    )
  }
)
