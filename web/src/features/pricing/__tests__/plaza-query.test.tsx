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
  RouterProvider,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import {
  act,
  renderHook,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { toast } from 'sonner'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { readPricingFilterQuery, useFilters } from '../hooks/use-filters'
import { pricingQueryOptions, usePricingData } from '../hooks/use-pricing-data'
// APIDUO:model-lifecycle:BEGIN
import { getSortPrice } from '../lib/filters'
// APIDUO:model-lifecycle:END

it('removes cleared filters and reset pages from shared URLs while retaining other parameters', async () => {
  function FilterControls() {
    const filters = useFilters([])
    return (
      <>
        <button
          type='button'
          onClick={() =>
            filters.setSortBy(filters.sortBy === 'default' ? 'name' : 'default')
          }
        >
          {filters.sortBy}
        </button>
        <button type='button' onClick={filters.clearSearch}>
          Clear search
        </button>
        <button type='button' onClick={() => filters.setViewMode('card')}>
          Card view
        </button>
      </>
    )
  }

  const originalUrl = window.location.href
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  window.history.replaceState(
    null,
    '',
    '/pricing/?search=sample&view=table&page=3&source=test'
  )
  const root = createRootRoute()
  const pricing = createRoute({
    getParentRoute: () => root,
    path: '/pricing/',
    component: FilterControls,
  })
  const router = createRouter({ routeTree: root.addChildren([pricing]) })
  const user = userEvent.setup()
  const view = render(<RouterProvider router={router} />)
  try {
    await user.click(
      await screen.findByRole('button', { name: 'Clear search' })
    )
    await waitFor(() => {
      expect(window.location.search).toBe('?view=table&source=test')
    })
    await user.click(screen.getByRole('button', { name: 'Card view' }))
    expect(window.location.search).toBe('?source=test')
    await user.click(screen.getByRole('button', { name: 'default' }))
    expect(new URLSearchParams(window.location.search).get('sort')).toBe('name')
    await user.click(screen.getByRole('button', { name: 'name' }))
    expect(window.location.search).toBe('?source=test')
  } finally {
    view.unmount()
    router.history.destroy()
    window.history.replaceState(null, '', originalUrl)
  }
})

it('rehydrates scene, facets, page and unit from a shared URL', async () => {
  function FilterProbe() {
    const filters = useFilters([])
    return (
      <>
        <span data-testid='scene'>{filters.activeScene}</span>
        <span data-testid='out'>
          {filters.modalitySelection.output.join('|')}
        </span>
        <span data-testid='caps'>
          {filters.modalitySelection.capabilities.join('|')}
        </span>
        <span data-testid='page'>{filters.page}</span>
        <span data-testid='unit'>{filters.tokenUnit}</span>
        <span data-testid='recharge'>{String(filters.showRechargePrice)}</span>
      </>
    )
  }

  const originalUrl = window.location.href
  window.history.replaceState(
    null,
    '',
    '/pricing/?scene=image&out=text,image&caps=vision&page=2&tokenUnit=M&rechargePrice=true'
  )
  const root = createRootRoute()
  const pricing = createRoute({
    getParentRoute: () => root,
    path: '/pricing/',
    component: FilterProbe,
  })
  const router = createRouter({ routeTree: root.addChildren([pricing]) })
  const view = render(<RouterProvider router={router} />)
  try {
    expect(await screen.findByTestId('scene')).toHaveTextContent('image')
    expect(screen.getByTestId('out')).toHaveTextContent('text|image')
    expect(screen.getByTestId('caps')).toHaveTextContent('vision')
    expect(screen.getByTestId('page')).toHaveTextContent('2')
    expect(screen.getByTestId('unit')).toHaveTextContent('M')
    expect(screen.getByTestId('recharge')).toHaveTextContent('true')
    // 读进来的状态不能反过来丢掉或改写参数：分享出去的链接必须还原同一屏。
    // 逗号会被 URLSearchParams 规范化成 %2C，语义相同，因此按值比较。
    const written = new URLSearchParams(window.location.search)
    expect(written.get('scene')).toBe('image')
    expect(written.get('out')).toBe('text,image')
    expect(written.get('caps')).toBe('vision')
    expect(written.get('page')).toBe('2')
    expect(written.get('tokenUnit')).toBe('M')
    expect(written.get('rechargePrice')).toBe('true')
  } finally {
    view.unmount()
    router.history.destroy()
    window.history.replaceState(null, '', originalUrl)
  }
})

it('ignores non-positive pages and unknown token units from the address bar', () => {
  const params = new URLSearchParams(
    'page=0&tokenUnit=Q&rechargePrice=yes&out=&scene='
  )
  const state = readPricingFilterQuery(params)
  expect(state.page).toBeUndefined()
  expect(state.tokenUnit).toBeUndefined()
  expect(state.rechargePrice).toBeUndefined()
  expect(state.out).toBeUndefined()
  expect(state.scene).toBeUndefined()
})

it('drops unknown sort values from the address bar while keeping valid ones', () => {
  expect(
    readPricingFilterQuery(new URLSearchParams('sort=unknown')).sort
  ).toBeUndefined()
  expect(
    readPricingFilterQuery(new URLSearchParams('sort=true')).sort
  ).toBeUndefined()
  expect(
    readPricingFilterQuery(new URLSearchParams('sort=default')).sort
  ).toBeUndefined()
  expect(
    readPricingFilterQuery(new URLSearchParams('sort=name&pageSize=10')).sort
  ).toBe('name')
})

it('reads JSON-shaped values from the address bar as the text the user typed', () => {
  // 路由默认 parseSearch 会 JSON.parse 每个值，回写时又给「像 JSON 的字符串」
  // 加引号；两种写法都必须落到同一段文本，否则 ?search=1 会显示 "1" 且搜不到。
  expect(readPricingFilterQuery(new URLSearchParams('search=1')).search).toBe(
    '1'
  )
  expect(readPricingFilterQuery(new URLSearchParams('search=4.0')).search).toBe(
    '4.0'
  )
  expect(
    readPricingFilterQuery(new URLSearchParams('search=%221%22')).search
  ).toBe('1')
  expect(
    readPricingFilterQuery(new URLSearchParams('search=true')).search
  ).toBe('true')
  expect(
    readPricingFilterQuery(new URLSearchParams('search=null')).search
  ).toBeUndefined()
  expect(readPricingFilterQuery(new URLSearchParams('page=2')).page).toBe(2)
  expect(readPricingFilterQuery(new URLSearchParams('page=%222%22')).page).toBe(
    2
  )
})

it('refetches personal pricing when the session is restored after anonymous prefetch', async () => {
  const client = new QueryClient()
  const previousAdapter = api.defaults.adapter
  const authHeaders: unknown[] = []
  api.defaults.adapter = async (config) => {
    const auth = config.headers.get('Authorization')
    if (config.url === '/api/pricing') authHeaders.push(auth)
    return {
      config,
      status: 200,
      statusText: 'OK',
      headers: {},
      data: {
        success: true,
        data: [],
        vendors: [],
        usable_group: { default: 'Default' },
        supported_endpoint: {
          openai: { path: '/v1/chat/completions', method: 'POST' },
        },
        group_ratio: { default: auth ? 0.4 : 1 },
      },
    }
  }
  try {
    await client.prefetchQuery(pricingQueryOptions())
    const hook = renderHook(() => usePricingData(), {
      wrapper: ({ children }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    })
    expect(hook.result.current.groupRatio).toEqual({ default: 1 })
    act(() =>
      useAuthStore.getState().auth.setBundle({
        access_token: 'sk-change-me',
        token_type: 'Bearer',
        access_expires_at: 9999999999,
        user: { id: 1, username: 'example', role: 1 },
        session: {
          sid: 'test-session',
          current: true,
          login_method: 'test',
          ip: '',
          user_agent: '',
          created_at: 0,
          last_active_at: 0,
          expires_at: 9999999999,
        },
      })
    )
    await waitFor(() =>
      expect(hook.result.current.groupRatio).toEqual({ default: 0.4 })
    )
    expect(authHeaders).toEqual([undefined, 'Bearer sk-change-me'])
    expect(hook.result.current.usableGroup.default).toBe('Default')
    expect(hook.result.current.endpointMap.openai.path).toBe(
      '/v1/chat/completions'
    )
    act(() => useAuthStore.getState().auth.reset())
    expect(hook.result.current.groupRatio).toEqual({ default: 1 })
    hook.unmount()
  } finally {
    useAuthStore.getState().auth.reset()
    client.clear()
    api.defaults.adapter = previousAdapter
  }
})

it('warns on a fifth comparison without discarding an existing selection', async () => {
  function Controls() {
    const filters = useFilters(['a', 'b', 'c', 'd', 'e'].map(row))
    return (
      <button type='button' onClick={() => filters.toggleCompare('e')}>
        {filters.compareSelected.join(',')}
      </button>
    )
  }
  const original = window.location.href
  const error = vi.spyOn(toast, 'error')
  window.history.replaceState(null, '', '/pricing/?compare=a,b,c,d')
  const root = createRootRoute()
  const route = createRoute({
    getParentRoute: () => root,
    path: '/pricing/',
    component: Controls,
  })
  const router = createRouter({ routeTree: root.addChildren([route]) })
  const view = render(<RouterProvider router={router} />)
  try {
    const button = await screen.findByRole('button', { name: 'a,b,c,d' })
    await userEvent.setup().click(button)
    expect(error).toHaveBeenCalledWith('You can compare up to 4 models.')
    expect(button).toHaveTextContent('a,b,c,d')
  } finally {
    view.unmount()
    router.history.destroy()
    window.history.replaceState(null, '', original)
    error.mockRestore()
  }
})
it('ignores structured search input and fractional pages', () => {
  const state = readPricingFilterQuery(
    new URLSearchParams('search=%5B1%5D&page=1.5')
  )
  expect(state.search).toBeUndefined()
  expect(state.page).toBeUndefined()
})

function row(model_name: string) {
  return {
    model_name,
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 2,
    enable_groups: ['vip'],
  }
}

// APIDUO:model-lifecycle:BEGIN
it('uses the pricing clock even after prefetch and restores the base at expiry', () => {
  vi.useFakeTimers()
  const client = new QueryClient()
  const promo = {
    source: 'campaign',
    kind: 'discount',
    factor: 0.5,
    ends_at: 103,
  }
  const price = {
    base_input: 8,
    base_output: 16,
    effective_input: 4,
    effective_output: 8,
  }
  const lifecycle = { state: 'new', days_left: null }
  client.setQueryData(['status'], {})
  client.setQueryData(['pricing', 'anonymous'], {
    now: 100,
    vendors: [],
    group_ratio: { vip: 2 },
    data: [
      { ...row('current'), lifecycle, price, promo },
      { ...row('removed'), lifecycle },
    ],
  })
  client.setQueryData(['model-catalog', 'anonymous'], {
    now: 999,
    data: ['current', 'removed'].map((name) => ({
      ...row(name),
      lifecycle: { state: 'sale' },
      promo: { ...promo, ends_at: 2000 },
      price: { ...price, effective_input: 1 },
    })),
  })
  vi.advanceTimersByTime(2000)
  const hook = renderHook(() => usePricingData(true, { includeUsage: false }), {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  })
  try {
    const [current, removed] = hook.result.current.models
    expect(current).toMatchObject({ serverNow: 102, price, promo, lifecycle })
    expect(removed.promo).toBeUndefined()
    expect(getSortPrice(current, 'input')).toBe(8)
    act(() => vi.advanceTimersByTime(1000))
    expect(getSortPrice(hook.result.current.models[0], 'input')).toBe(16)
  } finally {
    hook.unmount()
    client.clear()
    vi.useRealTimers()
  }
})

// APIDUO:model-lifecycle:END

it('normalizes compare after catalog settlement and preserves page, hash and page size across view changes', async () => {
  const rows = ['B', 'A', 'C', 'D', 'E'].map(row)
  function Controls() {
    const [ready, setReady] = useState(false)
    const filters = useFilters(ready ? rows : [], undefined, undefined, ready)
    return (
      <>
        <button type='button' onClick={() => setReady(true)}>
          Resolve catalog
        </button>
        <button type='button' onClick={() => filters.toggleCompare('C')}>
          Toggle C
        </button>
        <button type='button' onClick={filters.clearFilters}>
          Reset filters
        </button>
        <button type='button' onClick={filters.clearCompare}>
          Reset comparison
        </button>
        <button type='button' onClick={() => filters.setViewMode('card')}>
          Cards
        </button>
        <button type='button' onClick={() => filters.setPageSize(20)}>
          Default size
        </button>
        <span data-testid='selection'>{filters.compareSelected.join(',')}</span>
        <span data-testid='size'>{filters.pageSize}</span>
      </>
    )
  }
  const original = window.location.href
  const user = userEvent.setup()
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  const compare = 'A,A,不存在,B,folded'
  window.history.replaceState(
    null,
    '',
    `/pricing/?view=table&page=3&group=vip&pageSize=10&compare=${encodeURIComponent(
      compare
    )}#anchor`
  )
  const root = createRootRoute()
  const route = createRoute({
    getParentRoute: () => root,
    path: '/pricing/',
    component: Controls,
  })
  const router = createRouter({ routeTree: root.addChildren([route]) })
  const view = render(<RouterProvider router={router} />)
  const query = () => new URLSearchParams(window.location.search)
  try {
    const resolve = await screen.findByText('Resolve catalog')
    expect(query().get('compare')).toBe(compare)
    await user.click(resolve)
    expect(screen.getByTestId('selection')).toHaveTextContent(/^A,B$/)
    expect(query().get('compare')).toBe('A,B')
    await user.click(screen.getByText('Toggle C'))
    expect(query().get('page')).toBe('3')
    expect(query().get('compare')).toBe('A,B,C')
    expect(screen.getByTestId('size')).toHaveTextContent('10')
    await user.click(screen.getByText('Reset filters'))
    expect(query().has('page')).toBe(false)
    expect(query().get('compare')).toBe('A,B,C')
    await user.click(screen.getByText('Cards'))
    expect(query().get('pageSize')).toBe('10')
    await user.click(screen.getByText('Default size'))
    expect(query().has('pageSize')).toBe(false)
    await user.click(screen.getByText('Reset comparison'))
    expect(query().has('compare')).toBe(false)
    expect(window.location.hash).toBe('#anchor')
  } finally {
    view.unmount()
    router.history.destroy()
    window.history.replaceState(null, '', original)
  }
})
