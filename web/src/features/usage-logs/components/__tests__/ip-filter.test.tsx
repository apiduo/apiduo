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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import type { Table } from '@tanstack/react-table'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { parseAppSearch } from '@/lib/route-search-parser'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { usageLogsSearchSchema } from '../../lib/search-schema'
import { CommonLogsFilterBar } from '../common-logs-filter-bar'
import { UsageLogsProvider } from '../usage-logs-provider'
import { UsageLogsTable } from '../usage-logs-table'

function FilterFixture() {
  // The filter bar only hands the table to the view-options menu, which asks
  // for its columns; this suite exercises URL filters, not column visibility.
  const table = { getAllColumns: () => [] } as unknown as Table<unknown>
  return (
    <UsageLogsProvider>
      <CommonLogsFilterBar table={table} />
    </UsageLogsProvider>
  )
}

function TableFixture() {
  return (
    <UsageLogsProvider>
      <UsageLogsTable logCategory='common' />
    </UsageLogsProvider>
  )
}

function renderFilter(role: number, query: string, component = FilterFixture) {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  useAuthStore.setState((state) => ({
    auth: {
      ...state.auth,
      user: { id: 7, username: 'alice', role },
      accessToken: 'test-token',
      accessExpiresAt: Math.floor(Date.now() / 1000) + 3600,
    },
  }))
  const stats: URL[] = []
  const lists: URL[] = []
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const request = new URL(url, window.location.origin)
    if (
      request.pathname === '/api/log' ||
      request.pathname === '/api/log/self'
    ) {
      lists.push(request)
      return { data: { success: true, data: { items: [], total: 0 } } }
    }
    if (request.pathname.endsWith('/stat')) {
      stats.push(request)
      return { data: { success: true, data: { quota: 0, rpm: 0, tpm: 0 } } }
    }
    return { data: { success: true, data: role === ROLE.ADMIN ? [] : {} } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {})
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component,
    validateSearch: usageLogsSearchSchema,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    parseSearch: parseAppSearch,
    history: createMemoryHistory({
      initialEntries: [`/usage-logs/common?${query}`],
    }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return { router, stats, lists }
}

afterEach(() => {
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

it.each([
  { role: ROLE.ADMIN, action: 'Enter', path: '/api/log/stat' },
  { role: ROLE.USER, action: 'Search', path: '/api/log/self/stat' },
])(
  'applies IP with $action, resets the page and filters $path',
  async ({ role, action, path }) => {
    const { router, stats } = renderFilter(role, 'page=4&ip=10.0.0.1')
    const user = userEvent.setup()
    const input = await screen.findByRole('textbox', { name: 'IP Address' })
    expect(input).toBeVisible()
    expect(input).toHaveValue('10.0.0.1')
    const ip = '10.0.*,2001:DB8::1'
    await user.clear(input)
    await user.type(input, ip)
    if (action === 'Enter') await user.keyboard('{Enter}')
    else await user.click(screen.getByRole('button', { name: 'Search' }))

    await waitFor(() => {
      expect(router.state.location.search).toMatchObject({ page: 1, ip })
      expect(stats.at(-1)?.pathname).toBe(path)
      expect(stats.at(-1)?.searchParams.get('ip')).toBe(ip)
    })
    await user.click(screen.getByRole('button', { name: 'Reset' }))
    await waitFor(() => {
      expect(input).toHaveValue('')
      expect(router.state.location.search).not.toHaveProperty('ip')
      expect(stats.at(-1)?.searchParams.has('ip')).toBe(false)
    })
  }
)

it('replaces a draft when only the URL IP changes', async () => {
  const { router } = renderFilter(ROLE.USER, 'ip=10.0.0.1')
  const input = await screen.findByRole('textbox', { name: 'IP Address' })
  await userEvent.clear(input)
  await act(async () =>
    router.history.push('/usage-logs/common?ip=2001:db8::2')
  )
  await waitFor(() => expect(input).toHaveValue('2001:db8::2'))
})

it.each(['', '203.0.113.7'])(
  'restores only submitted IPs on Back and Forward with unsaved draft %j',
  async (unsaved) => {
    const { router } = renderFilter(ROLE.USER, 'ip=10.0.0.1')
    const input = await screen.findByRole('textbox', { name: 'IP Address' })
    const user = userEvent.setup()
    await user.clear(input)
    await user.type(input, '192.10{Enter}')
    await waitFor(() => {
      expect(router.state.location.search).toMatchObject({ ip: '192.10' })
      expect(input).toHaveValue('192.10')
    })
    if (unsaved) {
      await user.clear(input)
      await user.type(input, unsaved)
      expect(input).toHaveValue(unsaved)
      expect(router.state.location.search).toMatchObject({ ip: '192.10' })
    }
    await act(async () => router.history.back())
    await waitFor(() => {
      expect(router.state.location.search).toMatchObject({ ip: '10.0.0.1' })
      expect(input).toHaveValue('10.0.0.1')
    })
    await act(async () => router.history.forward())
    await waitFor(() => {
      expect(router.state.location.search).toMatchObject({ ip: '192.10' })
      expect(input).toHaveValue('192.10')
    })
  }
)

it('keeps the unsaved IP when only the page changes', async () => {
  const { router } = renderFilter(ROLE.USER, 'ip=10.0.0.1&page=1')
  const input = await screen.findByRole('textbox', { name: 'IP Address' })
  await userEvent.clear(input)
  await userEvent.type(input, '10.0.0.2')
  await act(async () =>
    router.history.push('/usage-logs/common?ip=10.0.0.1&page=2')
  )
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      page: 2,
      ip: '10.0.0.1',
    })
  )
  expect(input).toHaveValue('10.0.0.2')
})

it.each([
  ['10.0', '10.0'],
  ['%22192.10%22', '192.10'],
  ['null', ''],
])('restores ip=%s in the input and stats request', async (raw, expected) => {
  const { router, stats } = renderFilter(ROLE.USER, `ip=${raw}&page=3`)
  expect(await screen.findByLabelText('IP Address')).toHaveValue(expected)
  expect(router.state.location.search).toMatchObject({ page: 3 })
  await waitFor(() =>
    expect(stats.at(-1)?.searchParams.get('ip')).toBe(expected || null)
  )
})

it.each([
  { role: ROLE.ADMIN, path: '/api/log' },
  { role: ROLE.USER, path: '/api/log/self' },
])(
  'sends the unchanged IP prefix to $path from the table',
  async ({ role, path }) => {
    const { lists } = renderFilter(role, 'ip=192.10', TableFixture)
    await waitFor(() => {
      expect(lists.at(-1)?.pathname).toBe(path)
      expect(lists.at(-1)?.searchParams.get('ip')).toBe('192.10')
    })
  }
)

it('counts the IP filter and restores it in the mobile drawer', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query === '(max-width: 640px)',
  }))
  renderFilter(ROLE.USER, 'ip=10.0.')
  const button = await screen.findByRole('button', { name: 'Filter' })
  expect(button).toHaveTextContent('1')
  await userEvent.click(button)
  const drawer = await screen.findByRole('dialog', { name: 'Filter' })
  expect(within(drawer).getByLabelText('IP Address')).toHaveValue('10.0.')
})

it('sends the current IP pattern to the self CSV export', async () => {
  const fetchSpy = vi
    .spyOn(globalThis, 'fetch')
    .mockResolvedValue(new Response('{"success":true,"data":{"count":0}}'))
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL = () => 'blob:logs'
      static revokeObjectURL = vi.fn()
    }
  )
  const download = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(() => {})
  renderFilter(ROLE.USER, 'ip=10.0.%25,2001:db8::1')
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'Export' }))
  await user.click(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Export' })
  )
  await waitFor(() => expect(download).toHaveBeenCalled())
  const url = new URL(String(fetchSpy.mock.calls[0][0]), window.location.origin)
  expect(url.pathname).toBe('/api/log/self/export')
  expect(url.searchParams.get('ip')).toBe('10.0.%,2001:db8::1')
})
