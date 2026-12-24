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
import { readFileSync } from 'node:fs'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  RouterProvider,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import {
  getPerfMetrics,
  getPerfMetricsSummary,
} from '@/features/performance-metrics/api'

import { getPricing, getModelCatalog, getModelUsage } from '../api'
import { ModelDetails } from '../components/model-details'
import { Pricing } from '../index'
import {
  pricingSearchSchema,
  modelDetailsSearchSchema,
} from '../lib/search-params'

vi.mock('../api', () => ({
  getPricing: vi.fn(),
  getModelCatalog: vi.fn(),
  getModelUsage: vi.fn(),
}))
vi.mock('@/features/performance-metrics/api', () => ({
  getPerfMetrics: vi.fn(),
  getPerfMetricsSummary: vi.fn(),
}))
vi.mock('@/hooks/use-status', () => ({ useStatus: () => ({ status: null }) }))
vi.mock(
  '@/components/layout',
  () => import('@/components/layout/components/public-layout')
)
vi.mock('@/hooks/use-notifications', () => ({ useNotifications: () => ({}) }))
vi.mock('@/hooks/use-system-config', () => ({
  useSystemConfig: () => ({
    systemName: 'Demo',
    logo: '/logo',
    logoLoaded: true,
  }),
}))
vi.mock('@/hooks/use-top-nav-links', () => ({
  useTopNavLinks: () => [{ title: 'Home', href: '/' }],
}))
vi.mock('@/features/system-update/system-update-action', () => ({
  SystemUpdateAction: () => null,
}))
vi.mock('@/components/language-switcher', () => ({
  LanguageSwitcher: () => null,
}))
vi.mock('@/components/theme-switch', () => ({ ThemeSwitch: () => null }))
vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

const css = readFileSync(
  'src/features/pricing/components/plaza-wide.css',
  'utf8'
).replaceAll(/\s+/g, ' ')
const original = window.location.href
const main = {
  model_name: 'demo-main',
  status: 1,
  supported_endpoint_types: ['openai'],
  model_ratio: 1,
  completion_ratio: 2,
  cache_ratio: 0.5,
  quota_type: 0,
  enable_groups: ['vip'],
  release_date: '2025-01-01',
}
const other = {
  ...main,
  model_name: 'other',
  enable_groups: ['default'],
  release_date: '2024-12-31',
}
const prices = {
  success: true,
  data: [main, other],
  vendors: [],
  group_ratio: { vip: 1, default: 1 },
  usable_group: { vip: 'VIP', default: 'Default' },
  supported_endpoint: {},
  auto_groups: [],
}
const catalog = { success: true, data: [main, other], today: '2025-02-15' }
function show(url = '/pricing/') {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  window.history.replaceState(null, '', url)
  vi.mocked(getPricing).mockResolvedValue(prices)
  vi.mocked(getModelCatalog).mockResolvedValue(catalog)
  vi.mocked(getModelUsage).mockRejectedValue(new Error('usage offline'))
  vi.mocked(getPerfMetrics).mockRejectedValue(new Error('metrics offline'))
  vi.mocked(getPerfMetricsSummary).mockRejectedValue(
    new Error('metrics offline')
  )
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const root = createRootRoute()
  const list = createRoute({
    getParentRoute: () => root,
    path: '/pricing/',
    validateSearch: pricingSearchSchema,
    component: Pricing,
  })
  const details = createRoute({
    getParentRoute: () => root,
    path: '/pricing/$modelId/',
    validateSearch: modelDetailsSearchSchema,
    component: ModelDetails,
  })
  const router = createRouter({ routeTree: root.addChildren([list, details]) })
  const view = render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return {
    client,
    close: () => {
      view.unmount()
      router.history.destroy()
      client.clear()
    },
  }
}
afterEach(() => {
  window.history.replaceState(null, '', original)
  vi.resetAllMocks()
})

it('keeps the wide header, hero, sidebar and card grid aligned from loading to ready', async () => {
  let finish = () => {}
  vi.mocked(getPricing).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = () => resolve(prices)
      })
  )
  const { close } = show()
  try {
    const root = await screen.findByRole('main')
    expect(root).toHaveAttribute('data-plaza-root')
    expect(root).toHaveClass(
      'min-[1700px]:max-w-[1800px]',
      'min-[2200px]:max-w-[2120px]',
      'min-[2560px]:max-w-[2480px]'
    )
    const shared = [
      'min-[1700px]:grid-cols-[minmax(0,1fr)_minmax(24rem,36rem)]!',
      'min-[1700px]:px-10!',
      'min-[1700px]:h-12',
      'min-[1700px]:h-9',
      'min-[2200px]:grid-cols-[240px_minmax(0,1fr)]!',
      'min-[2200px]:gap-6!',
      'min-[1700px]:gap-5!',
    ]
    expect(root.querySelector('[aria-busy=true]')).toBeInTheDocument()
    for (const token of shared) {
      expect(root.querySelector(`[class~="${token}"]`)).toBeInTheDocument()
    }
    finish()
    const card = await screen.findByTitle('demo-main')
    expect(screen.getByRole('main')).toBe(root)
    for (const token of shared) {
      expect(root.querySelector(`[class~="${token}"]`)).toBeInTheDocument()
    }
    expect(card.className).toContain('max(var(--text-base),1.0625rem)')
    expect(screen.getByRole('heading', { level: 1 }).className).toContain(
      'max(var(--text-4xl)'
    )
    const price = screen.getAllByRole('group', { name: 'Pricing' })[0]
    expect(price.querySelector('.grid')).toHaveClass(
      'grid-cols-[repeat(auto-fit,minmax(min(100%,5.5rem),1fr))]',
      'min-[1700px]:grid-cols-[repeat(auto-fit,minmax(min(100%,5rem),1fr))]',
      '[overflow-wrap:anywhere]'
    )
    expect(price.querySelector('.font-mono')?.className).toContain(
      'max(var(--text-sm),0.9375rem)'
    )
    expect(screen.getByRole('searchbox').className).toContain(
      'max(var(--text-base),1rem)'
    )
  } finally {
    close()
  }
})

it('matches the fixed unscrolled header at all three breakpoints and disables both transitions for reduced motion', async () => {
  const { close } = show()
  try {
    const header = await screen.findByRole('banner')
    expect(header.matches('header.fixed')).toBe(true)
    expect(
      header.querySelector(':scope > div.max-w-7xl > nav')
    ).toBeInTheDocument()
    const scope = 'body:has([data-plaza-root]) header.fixed > div'
    for (const [width, max] of [
      [1700, 1800],
      [2200, 2120],
      [2560, 2480],
    ]) {
      expect(css).toContain(
        `@media (min-width: ${width}px) { ${scope}.max-w-7xl { max-width: ${
          max
        }px;`
      )
    }
    expect(css).toContain(
      `@media (prefers-reduced-motion: reduce) { ${scope}, ${
        scope
      } > nav { transition: none !important;`
    )
  } finally {
    close()
  }
})

it('links the menu trigger to an inert overlay and exposes the links only while expanded', async () => {
  const user = userEvent.setup()
  const { close } = show()
  try {
    const trigger = await screen.findByRole('button', {
      name: 'Toggle navigation menu',
    })
    const menu = document.querySelector<HTMLElement>(
      `[id="${trigger.getAttribute('aria-controls')}"]`
    )
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(menu).toHaveAttribute('inert')
    trigger.focus()
    await user.keyboard('{Enter}')
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(menu).not.toHaveAttribute('inert')
    await user.tab()
    expect(menu?.contains(document.activeElement)).toBe(true)
    await user.click(trigger)
    expect(menu).toHaveAttribute('inert')
    expect(trigger).toHaveFocus()
  } finally {
    close()
  }
})

it('uses the catalog date for both NEW badges and ticker membership', async () => {
  const { close } = show()
  try {
    const ticker = await screen.findByRole('region', { name: 'Recent updates' })
    expect(within(ticker).getByText('demo-main')).toBeVisible()
    expect(within(ticker).queryByText('other')).not.toBeInTheDocument()
    expect(
      within(screen.getByTitle('demo-main')).getByText('NEW · New model')
    ).toBeVisible()
    expect(
      within(screen.getByTitle('other')).queryByText('NEW · New model')
    ).not.toBeInTheDocument()
  } finally {
    close()
  }
})

it('counts only group-eligible rows for all prices and keeps active controls legible', async () => {
  const { close } = show('/pricing/?group=vip')
  try {
    const aside = await screen.findByRole('complementary')
    const trigger = within(aside).getByRole('button', { name: 'Price range' })
    const panel = document.querySelector<HTMLElement>(
      `[id="${trigger.getAttribute('aria-controls')}"]`
    )
    if (!panel) throw new Error('Missing price options')
    expect(
      within(panel).getByRole('button', { name: /^All\s*1$/ })
    ).toBeVisible()
    expect(
      within(aside).getByRole('button', { name: /^All Models\s*2$/ })
    ).toBeVisible()
    expect(within(aside).getByRole('button', { name: 'Reset' })).toHaveClass(
      'text-muted-foreground'
    )
    expect(
      panel.querySelector('.tabular-nums.text-muted-foreground')
    ).toBeInTheDocument()
  } finally {
    close()
  }
})

it.each(['/pricing/', '/pricing/demo-main'])(
  'shows a retry on cold failure and cached prices on refresh failure at %s',
  async (url) => {
    const user = userEvent.setup()
    vi.mocked(getPricing).mockRejectedValueOnce(new Error('offline'))
    const { client, close } = show(url)
    try {
      await screen.findByText('Could not load model prices.')
      expect(
        screen.queryByText(/Model not found|No models found/)
      ).not.toBeInTheDocument()
      expect(
        client.getQueryCache().find({ queryKey: ['pricing'], exact: false })
          ?.meta?.errorPage
      ).toBe(false)
      await user.click(screen.getByRole('button', { name: 'Retry' }))
      await screen.findByRole('heading', { name: /demo-main/ })
      vi.mocked(getPricing).mockResolvedValueOnce({ ...prices, success: false })
      await act(() => client.invalidateQueries({ queryKey: ['pricing'] }))
      expect(
        await screen.findByText('Refresh failed. Showing saved prices.')
      ).toBeVisible()
      expect(screen.getByRole('heading', { name: /demo-main/ })).toBeVisible()
    } finally {
      close()
    }
  }
)

it('waits for alias folding before resolving a prefix and skips popularity on details', async () => {
  let finish = () => {}
  const alias = { ...main, model_name: 'demo-alias', alias_of: 'demo-main' }
  vi.mocked(getPricing).mockResolvedValueOnce({
    ...prices,
    data: [main, alias],
  })
  vi.mocked(getModelCatalog).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = () => resolve({ ...catalog, data: [main, alias] })
      })
  )
  const { client, close } = show('/pricing/demo')
  try {
    await waitFor(() =>
      expect(
        client.getQueryCache().find({ queryKey: ['pricing'], exact: false })
          ?.state.status
      ).toBe('success')
    )
    expect(screen.queryByText('Model not found')).not.toBeInTheDocument()
    expect(document.querySelector('[data-slot=skeleton]')).toBeInTheDocument()
    finish()
    expect(
      await screen.findByRole('heading', { name: 'demo-main' })
    ).toBeVisible()
    await waitFor(() =>
      expect(window.location.pathname).toBe('/pricing/demo-main')
    )
    expect(getModelUsage).not.toHaveBeenCalled()
  } finally {
    close()
  }
})

it('preserves list context in similar links but clears operation and tab when catalog fails', async () => {
  vi.mocked(getModelCatalog).mockRejectedValueOnce(new Error('catalog offline'))
  const { close } = show(
    '/pricing/demo-main?tokenUnit=K&rechargePrice=true&group=vip&view=table&pageSize=10&operation=chat&tab=overview'
  )
  try {
    const link = await screen.findByRole('link', { name: /other/ })
    const target = new URL(
      link.getAttribute('href') ?? '',
      window.location.href
    )
    expect(target.pathname).toBe('/pricing/other')
    expect(Object.fromEntries(target.searchParams)).toEqual({
      tokenUnit: 'K',
      rechargePrice: 'true',
      group: 'vip',
      view: 'table',
      pageSize: '10',
    })
  } finally {
    close()
  }
})

it('opens the top ranked card on its detail page with the list filters and no forced tab', async () => {
  vi.mocked(getModelCatalog).mockResolvedValueOnce({
    ...catalog,
    data: [
      { ...main, listed_at: 200 },
      { ...other, listed_at: 100, sort_order: 1 },
    ],
  })
  const user = userEvent.setup()
  const { close } = show('/pricing/?tokenUnit=K&pageSize=10')
  try {
    const card = await screen.findByRole('link', { name: 'other' })
    await waitFor(() =>
      expect(
        screen.getAllByRole('link', { name: /^(other|demo-main)$/ })[0]
      ).toBe(card)
    )
    await user.click(card)
    await waitFor(() => expect(window.location.pathname).toBe('/pricing/other'))
    expect(
      Object.fromEntries(new URLSearchParams(window.location.search))
    ).toEqual({ tokenUnit: 'K', pageSize: '10' })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  } finally {
    close()
  }
})

it('keeps failed summary, overview and performance queries local while loading details on demand', async () => {
  const user = userEvent.setup()
  const { client, close } = show()
  try {
    const query = (prefix: string) =>
      client
        .getQueryCache()
        .findAll({ queryKey: [prefix] })
        .find((q) => q.state.status === 'error')
    await waitFor(() =>
      expect(query('perf-metrics-summary')?.meta?.errorPage).toBe(false)
    )
    expect(getModelUsage).toHaveBeenCalled()
    expect(getPerfMetrics).not.toHaveBeenCalled()
    expect(
      screen.getAllByRole('img', { name: 'No performance data available' })
    ).toHaveLength(2)
    await user.click(screen.getAllByRole('button', { name: 'Details' })[0])
    await waitFor(() =>
      expect(window.location.pathname).toBe('/pricing/demo-main')
    )
    const details = await screen.findByRole('main')
    await waitFor(() =>
      expect(query('perf-metrics')?.meta?.errorPage).toBe(false)
    )
    expect(
      await within(details).findByText('No performance data available')
    ).toBeVisible()
    expect(within(details).queryByText('0.00%')).not.toBeInTheDocument()
    await user.click(within(details).getByRole('tab', { name: 'Performance' }))
    expect(
      await within(details).findByText(
        'Performance data is not yet available for this model.'
      )
    ).toBeVisible()
    expect(query('perf-metrics')?.meta?.errorPage).toBe(false)
  } finally {
    close()
  }
})

it.each(['row', 'name'])(
  'opens table details from the %s and retains explicit name sorting',
  async (target) => {
    const user = userEvent.setup()
    const { close } = show('/pricing/?view=table&sort=name&group=vip')
    try {
      const name = await screen.findByRole('button', { name: 'demo-main' })
      const row = screen.getByRole('row', { name: /demo-main/ })
      await user.click(target === 'row' ? row : name)
      await waitFor(() =>
        expect(window.location.pathname).toBe('/pricing/demo-main')
      )
      expect(
        Object.fromEntries(new URLSearchParams(window.location.search))
      ).toEqual({ view: 'table', sort: 'name', group: 'vip' })
    } finally {
      close()
    }
  }
)

it('copies the controlled row count and page and omits the default size after resizing', async () => {
  const user = userEvent.setup()
  const copy = vi
    .spyOn(navigator.clipboard, 'writeText')
    .mockResolvedValue(undefined)
  const rows = Array.from({ length: 21 }, (_, id) => ({
    ...main,
    model_name: `model-${100 + id}`,
  }))
  vi.mocked(getPricing).mockResolvedValueOnce({ ...prices, data: rows })
  vi.mocked(getModelCatalog).mockResolvedValueOnce({ ...catalog, data: rows })
  const { close } = show('/pricing/?view=table&page=3&pageSize=10#keep')
  try {
    expect(
      await screen.findByRole('button', { name: 'model-120' })
    ).toBeVisible()
    expect(screen.queryByText('model-119')).not.toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: 'Copy link to this view' })
    )
    const url = new URL(copy.mock.calls[0][0])
    expect(url.hash).toBe('#keep')
    expect(Object.fromEntries(url.searchParams)).toEqual({
      view: 'table',
      page: '3',
      pageSize: '10',
    })
    await user.selectOptions(
      screen.getByRole('combobox', { name: 'Rows per page' }),
      '20'
    )
    expect(window.location.search).toBe('?view=table')
    expect(screen.getByRole('button', { name: 'model-100' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'model-119' })).toBeVisible()
  } finally {
    close()
  }
})

it('shares ordered visible comparisons across tray, checkboxes and dialog after alias folding', async () => {
  const alias = { ...main, model_name: 'alias', alias_of: main.model_name }
  vi.mocked(getPricing).mockResolvedValueOnce({
    ...prices,
    data: [main, alias, other],
  })
  vi.mocked(getModelCatalog).mockResolvedValueOnce({
    ...catalog,
    data: [main, alias, other],
  })
  const { close } = show(
    '/pricing/?compare=other,alias,other,missing,demo-main'
  )
  try {
    const tray = await screen.findByRole('region', {
      name: 'Compare selection',
    })
    expect(new URLSearchParams(window.location.search).get('compare')).toBe(
      'other,demo-main'
    )
    expect(within(tray).getByText('2 selected')).toBeVisible()
    for (const name of ['other', 'demo-main']) {
      expect(
        screen.getByRole('checkbox', { name: `Compare ${name}` })
      ).toBeChecked()
    }
    const user = userEvent.setup()
    const compare = within(tray).getByRole('button', { name: 'Compare' })
    await user.click(compare)
    const dialog = await screen.findByRole('dialog')
    expect(
      within(within(dialog).getAllByRole('row')[0])
        .getAllByRole('columnheader')
        .map((cell) => cell.textContent)
    ).toEqual(['Attribute', 'other', 'demo-main'])
    await user.click(
      within(dialog).getByRole('switch', { name: 'Differences only' })
    )
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await user.click(compare)
    expect(
      await screen.findByRole('switch', { name: 'Differences only' })
    ).toBeChecked()
  } finally {
    close()
  }
})

// APIDUO:plaza-tests:BEGIN
it('uses fresh pricing order and lifecycle when a cached catalog refresh fails', async () => {
  const initial = [
    { ...main, sort_order: 5, listed_at: 100 },
    { ...other, sort_order: 0, listed_at: 200 },
  ]
  vi.mocked(getPricing).mockResolvedValueOnce({
    ...prices,
    data: initial,
  } as typeof prices)
  vi.mocked(getModelCatalog).mockResolvedValueOnce({
    ...catalog,
    now: 100,
    data: [
      {
        ...initial[0],
        lifecycle: { state: 'warn', days_left: 18 },
        promo: {
          source: 'campaign',
          kind: 'discount',
          factor: 0.5,
          label: 'Catalog deal',
          ends_at: 20000,
        },
        price: {
          base_input: 12,
          base_output: 24,
          effective_input: 6,
          effective_output: 12,
        },
      },
      initial[1],
    ],
  })
  const { client, close } = show('/pricing/')
  try {
    const cardOrder = () =>
      screen
        .getAllByRole('link', { name: /^(other|demo-main)$/ })
        .map((element) => element.getAttribute('aria-label'))
    await waitFor(() => expect(cardOrder()).toEqual(['demo-main', 'other']))

    expect(await screen.findByText('Catalog deal')).toBeVisible()
    expect(screen.getByText('Retiring soon · 18 days left')).toBeVisible()

    const cleared = [
      {
        ...main,
        sort_order: 0,
        listed_at: 100,
        lifecycle: { state: 'auto', days_left: 5 },
      },
      { ...other, sort_order: 0, listed_at: 200 },
    ]
    vi.mocked(getPricing).mockResolvedValue({
      ...prices,
      data: cleared,
    } as typeof prices)
    vi.mocked(getModelCatalog).mockRejectedValueOnce(
      new Error('catalog offline')
    )
    await act(async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ['pricing'] }),
        client.invalidateQueries({ queryKey: ['model-catalog'] }),
      ])
    })
    await waitFor(() => expect(cardOrder()).toEqual(['other', 'demo-main']))
    expect(screen.queryByText('Catalog deal')).toBeNull()
    expect(screen.getByText('Automatic retirement · 5 days left')).toBeVisible()
  } finally {
    close()
  }
})

it('falls back to pricing ordering when catalog entries omit ordering fields', async () => {
  const priced = [
    { ...main, model_name: 'z-priced', sort_order: 7, listed_at: 10 },
    { ...other, model_name: 'a-priced', sort_order: 0, listed_at: 999 },
  ]
  const entries = [
    { ...main, model_name: 'z-priced' },
    { ...other, model_name: 'a-priced' },
  ]
  vi.mocked(getPricing).mockResolvedValueOnce({
    ...prices,
    data: priced,
  } as typeof prices)
  vi.mocked(getModelCatalog).mockResolvedValueOnce({
    ...catalog,
    data: entries,
  } as typeof catalog)
  const { close } = show('/pricing/')
  try {
    await waitFor(() =>
      expect(
        screen
          .getAllByRole('link', { name: /^(a-priced|z-priced)$/ })
          .map((element) => element.getAttribute('aria-label'))
      ).toEqual(['z-priced', 'a-priced'])
    )
  } finally {
    close()
  }
})

it('keeps memoized card hrefs in sync with filters changed after mount', async () => {
  const user = userEvent.setup()
  const { close } = show('/pricing/?group=vip')
  try {
    const card = await screen.findByRole('link', { name: 'demo-main' })
    expect(card).toHaveAttribute('href', '/pricing/demo-main?group=vip')
    await user.click(screen.getByRole('button', { name: 'Default order' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Name' }))
    await waitFor(() =>
      expect(screen.getByRole('link', { name: 'demo-main' })).toHaveAttribute(
        'href',
        '/pricing/demo-main?group=vip&sort=name'
      )
    )
    expect(window.location.search).toBe('?group=vip&sort=name')
  } finally {
    close()
  }
})
it('holds the first card grid until the catalog settles so aliases never flash', async () => {
  const alias = { ...main, model_name: 'demo-alias', alias_of: 'demo-main' }
  let finish = () => {}
  vi.mocked(getPricing).mockResolvedValueOnce({
    ...prices,
    data: [main, alias],
  } as typeof prices)
  vi.mocked(getModelCatalog).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = () =>
          resolve({
            ...catalog,
            data: [main, alias],
          } as typeof catalog)
      })
  )
  const { client, close } = show('/pricing/')
  try {
    await waitFor(() =>
      expect(
        client.getQueryCache().find({ queryKey: ['pricing'], exact: false })
          ?.state.status
      ).toBe('success')
    )
    expect(document.querySelector('[data-slot=skeleton]')).toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: /^(demo-alias|demo-main)$/ })
    ).not.toBeInTheDocument()
    finish()
    expect(await screen.findByRole('link', { name: 'demo-main' })).toBeVisible()
    expect(
      screen.queryByRole('link', { name: 'demo-alias' })
    ).not.toBeInTheDocument()
  } finally {
    close()
  }
})

it('folds aliases from the pricing snapshot when the catalog request fails', async () => {
  const alias = { ...main, model_name: 'demo-alias', alias_of: 'demo-main' }
  vi.mocked(getPricing).mockResolvedValueOnce({
    ...prices,
    data: [main, alias],
  } as typeof prices)
  vi.mocked(getModelCatalog).mockRejectedValueOnce(new Error('catalog offline'))
  const { close } = show('/pricing/')
  try {
    expect(await screen.findByRole('link', { name: 'demo-main' })).toBeVisible()
    expect(
      screen.queryByRole('link', { name: 'demo-alias' })
    ).not.toBeInTheDocument()
    expect(
      screen.getAllByRole('link', { name: /^(demo-main|demo-alias)$/ })
    ).toHaveLength(1)
  } finally {
    close()
  }
})
// APIDUO:plaza-tests:END
