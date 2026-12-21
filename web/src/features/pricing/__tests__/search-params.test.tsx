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
import {
  RouterProvider,
  createRootRoute,
  createRoute,
  createRouter,
  defaultParseSearch,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { useFilters } from '../hooks/use-filters'
import {
  modelDetailsSearchSchema,
  pricingSearchSchema,
} from '../lib/search-params'

describe('pricing search params', () => {
  it('keeps a numeric query as the text the user typed', () => {
    // 路由的默认解析器会 JSON.parse 每个值，`?search=1` 到手是数字 1。
    // 裸 z.string() 会在这里抛错，整页落进错误边界（线上 ?search=1 即崩）。
    const parsed = defaultParseSearch('?search=1')
    expect(parsed).toEqual({ search: 1 })
    expect(pricingSearchSchema.parse(parsed).search).toBe('1')
  })

  it('tolerates every JSON scalar the address bar can produce', () => {
    const parsed = defaultParseSearch('?search=null&sort=true&tag=1.5')
    const result = pricingSearchSchema.parse(parsed)
    expect(result.search).toBeUndefined()
    expect(result.sort).toBe('true')
    expect(result.tag).toBe('1.5')
  })

  it('drops values it cannot interpret instead of failing the route', () => {
    expect(
      pricingSearchSchema.parse({ search: { a: 1 } }).search
    ).toBeUndefined()
    expect(pricingSearchSchema.parse({ search: ['a'] }).search).toBeUndefined()
    expect(
      pricingSearchSchema.parse({ tokenUnit: 1 }).tokenUnit
    ).toBeUndefined()
    expect(
      pricingSearchSchema.parse({ rechargePrice: 'yes' }).rechargePrice
    ).toBeUndefined()
  })

  it('shares one schema with the details route', () => {
    const parsed = defaultParseSearch('?search=1&tab=api')
    expect(modelDetailsSearchSchema.parse(parsed)).toMatchObject({
      search: '1',
      tab: 'api',
    })
    expect(modelDetailsSearchSchema.parse({ tab: 1 }).tab).toBeUndefined()
  })
})

describe('pricing route with a numeric search', () => {
  function SearchProbe() {
    const filters = useFilters([])
    return <span data-testid='search'>{filters.searchInput}</span>
  }

  it('renders the page for ?search=1 instead of the error boundary', async () => {
    const originalUrl = window.location.href
    vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
    window.history.replaceState(null, '', '/pricing/?search=1')

    const root = createRootRoute()
    const pricing = createRoute({
      getParentRoute: () => root,
      path: '/pricing/',
      validateSearch: pricingSearchSchema,
      component: SearchProbe,
    })
    const router = createRouter({ routeTree: root.addChildren([pricing]) })
    const view = render(<RouterProvider router={router} />)
    try {
      expect(await screen.findByTestId('search')).toHaveTextContent('1')
    } finally {
      view.unmount()
      router.history.destroy()
      window.history.replaceState(null, '', originalUrl)
    }
  })
})

it.each([
  ['10', 10],
  ['20', 20],
  ['50', 50],
  ['100', 100],
  ['30', 20],
  ['40', 20],
  ['1.5', 20],
  ['bad', 20],
  ['', 20],
] as const)(
  'restores pageSize=%s in shared list and detail links',
  (raw, expected) => {
    const query = defaultParseSearch(`?view=table&page=3&pageSize=${raw}`)
    for (const schema of [pricingSearchSchema, modelDetailsSearchSchema]) {
      expect(schema.parse(query).pageSize ?? 20).toBe(expected)
    }
  }
)
