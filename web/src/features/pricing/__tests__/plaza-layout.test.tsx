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
import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'

import { OfferDisplayContext } from '../components/offer-display'
import { PlazaGroupBar } from '../components/plaza-group-bar'
import { PlazaHero, type PlazaHeroProps } from '../components/plaza-hero'
import { PlazaTicker } from '../components/plaza-ticker'
import { PricingTable } from '../components/pricing-table'

const stats = { models: 2, vendors: 1, endpoints: 1, capabilities: 0 }
const scenes = [
  { id: 'all', label: 'All', count: 2 },
  { id: 'images', label: 'Image generation', count: 1 },
  { id: 'video', label: 'Video', count: 0 },
]
const heroProps: PlazaHeroProps = {
  stats,
  scenes,
  search: '',
  activeScene: 'all',
  onSearchChange: () => undefined,
  onSearchClear: () => undefined,
  onSceneChange: () => undefined,
}

describe('plaza browsing layout', () => {
  it('focuses search with slash and keeps focus when clearing a search', async () => {
    function SearchHarness() {
      const [search, setSearch] = useState('')
      return (
        <PlazaHero
          {...heroProps}
          search={search}
          onSearchChange={setSearch}
          onSearchClear={() => setSearch('')}
        />
      )
    }
    const user = userEvent.setup()
    render(<SearchHarness />)

    await user.keyboard('/')
    const search = screen.getByRole('searchbox', { name: 'Search models' })
    expect(search).toHaveFocus()
    await user.keyboard('visual/model')
    expect(search).toHaveValue('visual/model')
    await user.click(screen.getByRole('button', { name: 'Clear search' }))
    expect(search).toHaveValue('')
    expect(search).toHaveFocus()
  })

  it('leads with catalog facts and an example-led search', () => {
    render(
      <PlazaHero
        {...heroProps}
        stats={{ models: 74, vendors: 7, endpoints: 7, capabilities: 6 }}
      />
    )

    expect(
      screen.getByRole('heading', { level: 1, name: 'Model Square' })
    ).toBeVisible()
    expect(
      screen.getByText('Model catalog · pricing · contracts')
    ).toBeVisible()
    const facts = screen.getByText('Models').closest('dl')
    if (!facts) throw new Error('Missing model facts')
    expect(within(facts).getAllByRole('term')).toHaveLength(4)
    expect(within(facts).getByText('Capabilities')).toBeVisible()
    expect(
      screen.getByRole('searchbox', { name: 'Search models' })
    ).toHaveAttribute(
      'placeholder',
      'Search model, vendor, capability or endpoint — try "video" or "function calling"'
    )
  })

  it('hides the capabilities fact when the catalog reports none', () => {
    render(<PlazaHero {...heroProps} />)
    expect(screen.queryByText('Capabilities')).not.toBeInTheDocument()
  })

  it('paints configured banner images per theme and falls back without one', () => {
    const { container, rerender } = render(
      <PlazaHero
        {...heroProps}
        banner={{
          light: 'https://cdn.example.com/light.webp',
          dark: 'https://cdn.example.com/dark.webp',
        }}
      />
    )

    let layers = container.querySelectorAll('[data-plaza-banner]')
    expect(layers).toHaveLength(2)
    expect(layers[0]).toHaveClass('dark:hidden')
    expect(layers[1]).toHaveClass('hidden', 'dark:block')
    expect(layers[0].querySelector('img')).toHaveAttribute(
      'src',
      'https://cdn.example.com/light.webp'
    )
    expect(layers[1].querySelector('img')).toHaveAttribute(
      'src',
      'https://cdn.example.com/dark.webp'
    )

    rerender(
      <PlazaHero
        {...heroProps}
        banner={{ light: 'https://cdn.example.com/light.webp' }}
      />
    )
    layers = container.querySelectorAll('[data-plaza-banner]')
    expect(layers).toHaveLength(1)
    expect(layers[0]).not.toHaveClass('dark:hidden')

    rerender(<PlazaHero {...heroProps} />)
    layers = container.querySelectorAll('[data-plaza-banner]')
    expect(layers).toHaveLength(2)
    expect(layers[0].querySelector('img')).toHaveAttribute(
      'src',
      '/plaza/banner-light.webp'
    )
    expect(layers[1].querySelector('img')).toHaveAttribute(
      'src',
      '/plaza/banner-dark.webp'
    )
    expect(container.querySelector('.plaza-hero-motion')).not.toBeNull()
  })

  it('keeps an empty selected scene reachable and disables empty alternatives', async () => {
    const onSceneChange = vi.fn()
    render(
      <PlazaHero
        {...heroProps}
        scenes={scenes.map((scene) => ({ ...scene, count: 0 }))}
        activeScene='images'
        onSceneChange={onSceneChange}
      />
    )

    const choices = screen.getByRole('group', { name: 'Scenes' })
    const active = within(choices).getByRole('button', {
      name: 'Image generation 0',
    })
    expect(active).toHaveAttribute('aria-pressed', 'true')
    expect(active).toBeEnabled()
    expect(within(choices).getByRole('button', { name: 'All 0' })).toBeEnabled()
    expect(
      within(choices).getByRole('button', { name: 'Video 0' })
    ).toBeDisabled()
  })

  it('shows each update once in a keyboard-focusable scrolling region', async () => {
    const user = userEvent.setup()
    render(
      <PlazaTicker
        items={[
          {
            key: 'release',
            date: '2026-12-05',
            text: 'new-model',
          },
          {
            key: 'another-release',
            date: '2026-12-04',
            text: 'other-model',
          },
        ]}
      />
    )

    const updates = screen.getByRole('region', { name: 'Recent updates' })
    await user.tab()
    expect(updates).toHaveFocus()
    expect(updates).toHaveClass('overflow-x-auto')
    expect(within(updates).getAllByRole('listitem')).toHaveLength(2)
  })

  it('keeps billing groups in their own scroll area and updates the multiplier after selection', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    const props = {
      groups: ['default', 'vip'],
      groupRatios: { default: 1, vip: 2 },
      onChange,
    }
    const { rerender } = render(<PlazaGroupBar {...props} activeGroup='all' />)

    const groups = screen.getByRole('group', { name: 'Billing group' })
    expect(groups).toHaveClass('overflow-x-auto')
    expect(screen.queryByText('×1.00')).not.toBeInTheDocument()
    expect(screen.getByText('Lowest available price per model')).toBeVisible()
    await user.click(within(groups).getByRole('button', { name: 'vip' }))
    expect(onChange).toHaveBeenCalledWith('vip')

    rerender(<PlazaGroupBar {...props} activeGroup='vip' />)
    expect(within(groups).getByRole('button', { name: 'vip' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    expect(screen.getByText('×2.00')).toBeVisible()
  })

  it('drops the fold suffix from the selected-group hint when offers are hidden', async () => {
    const previous = i18next.language
    await act(() => i18next.changeLanguage('zhCN'))
    try {
      const props = {
        groups: ['vip'],
        activeGroup: 'vip',
        groupRatios: { vip: 0.2 },
        onChange: vi.fn(),
      }
      const visible = render(<PlazaGroupBar {...props} />)
      expect(visible.container.textContent).toContain('2 fold')
      expect(visible.container.textContent).toContain('×0.20')
      visible.unmount()

      const hidden = render(
        <OfferDisplayContext.Provider value>
          <PlazaGroupBar {...props} />
        </OfferDisplayContext.Provider>
      )
      expect(hidden.container.textContent).not.toContain('fold')
      expect(hidden.container.textContent).toContain('×0.20')
    } finally {
      await act(() => i18next.changeLanguage(previous))
    }
  })
})

it('resets a controlled table to page one and changes its row count when selecting a page size', async () => {
  const models = Array.from({ length: 25 }, (_, id) => ({
    id,
    model_name: `model-${id}`,
    enable_groups: ['default'],
    model_ratio: 1,
    completion_ratio: 1,
    quota_type: 0,
  }))
  const onPageChange = vi.fn()
  function Table() {
    const [page, setPage] = useState(2)
    return (
      <PricingTable
        models={models}
        page={page}
        onPageChange={(next) => {
          setPage(next)
          onPageChange(next)
        }}
      />
    )
  }
  const user = userEvent.setup()
  render(<Table />)
  expect(screen.getByText('model-20')).toBeVisible()
  expect(
    screen.getAllByRole('option').map((option) => option.textContent)
  ).toEqual(['10', '20', '50', '100'])
  await user.selectOptions(screen.getByRole('combobox'), '10')
  expect(onPageChange).toHaveBeenCalledWith(1)
  expect(screen.getByText('model-0')).toBeVisible()
  expect(screen.getByText('model-9')).toBeVisible()
  expect(screen.queryByText('model-10')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: /Go to page 3/ })).toBeVisible()
})

const model = {
  model_name: 'token-model',
  enable_groups: ['vip'],
  group_ratio: { vip: 2 },
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 3,
  cache_ratio: 0.5,
}

it('shows the base and effective group multipliers including model-specific overrides', () => {
  const props = {
    groups: ['vip'],
    activeGroup: 'vip',
    groupRatios: model.group_ratio,
    onChange: vi.fn(),
  }
  const discounted = {
    ...model,
    user_discount_ratios: { vip: { '*': 0.5, 'token-model': 0.4 } },
  }
  const { rerender } = render(
    <PlazaGroupBar {...props} models={[discounted]} />
  )
  expect(screen.getByText('×2.00')).toBeVisible()
  expect(screen.getByText('×0.40')).toBeVisible()
  rerender(
    <PlazaGroupBar
      {...props}
      models={[discounted, { ...discounted, model_name: 'second' }]}
    />
  )
  expect(screen.getByText('×0.40–×0.50')).toBeVisible()
})

it('updates both price columns on unit and recharge changes with stable data', () => {
  const props = { models: [model], priceRate: 3, usdExchangeRate: 6 }
  const { rerender, container } = render(
    <PricingTable {...props} tokenUnit='M' />
  )
  const prices = () => container.querySelector('td[data-column-id="price"]')
  const cached = () =>
    container.querySelector('td[data-column-id="cached_price"]')
  expect(prices()).toHaveTextContent(/Input\s*4.*Output\s*12.*1M/)
  expect(cached()).toHaveTextContent(/\$2\s*\/\s*1M/)
  rerender(<PricingTable {...props} tokenUnit='K' />)
  expect(prices()).toHaveTextContent(/Input\s*0\.004.*Output\s*0\.012.*1K/)
  expect(cached()).toHaveTextContent(/\$0\.002\s*\/\s*1K/)
  rerender(<PricingTable {...props} tokenUnit='K' showRechargePrice />)
  expect(prices()).toHaveTextContent(/Input\s*0\.002.*Output\s*0\.006.*1K/)
  expect(cached()).toHaveTextContent(/\$0\.001\s*\/\s*1K/)
})

it('opens details once per keyboard activation or row click', async () => {
  const user = userEvent.setup()
  const onModelClick = vi.fn()
  render(<PricingTable models={[model]} onModelClick={onModelClick} />)
  const button = screen.getByRole('button', { name: model.model_name })
  button.focus()
  await user.keyboard('{Enter} ')
  expect(onModelClick.mock.calls).toEqual([
    [model.model_name],
    [model.model_name],
  ])
  await user.click(screen.getByText('Input'))
  expect(onModelClick).toHaveBeenCalledTimes(3)
})

it('retains the controlled page when metadata replaces the model rows', async () => {
  const models = Array.from({ length: 21 }, (_, id) => ({
    ...model,
    model_name: `model-${id}`,
  }))
  const onPageChange = vi.fn()
  const props = { page: 3, pageSize: 10, onPageChange }
  const { rerender } = render(<PricingTable models={models} {...props} />)
  await screen.findByText('model-20')
  await act(async () =>
    rerender(
      <PricingTable
        models={models.map((row) => ({ ...row, vendor_name: 'Late vendor' }))}
        {...props}
      />
    )
  )
  expect(await screen.findByText('Late vendor')).toBeVisible()
  expect(screen.getByText('model-20')).toBeVisible()
  expect(onPageChange).not.toHaveBeenCalled()
})
