import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'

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
    await user.click(within(groups).getByRole('button', { name: 'vip' }))
    expect(onChange).toHaveBeenCalledWith('vip')

    rerender(<PlazaGroupBar {...props} activeGroup='vip' />)
    expect(within(groups).getByRole('button', { name: 'vip' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    expect(screen.getByText('×2.00')).toBeVisible()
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
  await user.click(screen.getByRole('combobox'))
  await user.click(await screen.findByRole('option', { name: '10' }))
  expect(onPageChange).toHaveBeenCalledWith(1)
  expect(screen.getByText('model-0')).toBeVisible()
  expect(screen.getByText('model-9')).toBeVisible()
  expect(screen.queryByText('model-10')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: /Go to page 3/ })).toBeVisible()
})
