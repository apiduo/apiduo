import {
  RouterProvider,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { readPricingFilterQuery, useFilters } from '../hooks/use-filters'

it('removes cleared filters and reset pages from shared URLs while retaining other parameters', async () => {
  function FilterControls() {
    const filters = useFilters([])
    return (
      <>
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
        <span data-testid='out'>{filters.modalitySelection.output.join('|')}</span>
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

it('reads JSON-shaped values from the address bar as the text the user typed', () => {
  // 路由默认 parseSearch 会 JSON.parse 每个值，回写时又给「像 JSON 的字符串」
  // 加引号；两种写法都必须落到同一段文本，否则 ?search=1 会显示 "1" 且搜不到。
  expect(readPricingFilterQuery(new URLSearchParams('search=1')).search).toBe(
    '1'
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
  expect(
    readPricingFilterQuery(new URLSearchParams('page=%222%22')).page
  ).toBe(2)
})
