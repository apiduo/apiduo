import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'

import { PlazaGroupBar } from '../components/plaza-group-bar'
import { PlazaHero, type PlazaHeroProps } from '../components/plaza-hero'
import { PlazaTicker } from '../components/plaza-ticker'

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
            kind: 'release',
          },
          {
            key: 'price',
            date: '2026-12-04',
            text: 'other-model · ↓20%',
            kind: 'price',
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
