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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'

import { useSystemConfigStore } from '@/stores/system-config-store'

import { CodingShellSidebar } from '../coding-shell-sidebar'

function renderSidebar(pathname: string) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  useSystemConfigStore.setState((state) => ({
    config: {
      ...state.config,
      systemName: 'Apiduo',
      logo: '',
      codingPlanDisplayName: 'Token Plan',
    },
  }))
  return render(
    <QueryClientProvider client={client}>
      <CodingShellSidebar pathname={pathname} />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  window.history.replaceState({}, '', '/console')
})

describe('coding standalone shell sidebar', () => {
  it('lists the six Token Plan sections and the account link', () => {
    renderSidebar('/console')
    expect(screen.getByRole('link', { name: 'Usage' })).toHaveAttribute(
      'href',
      '/console?tab=usage'
    )
    expect(screen.getByRole('link', { name: 'Team' })).toHaveAttribute(
      'href',
      '/console?tab=team'
    )
    expect(screen.getByRole('link', { name: 'Plan overview' })).toHaveAttribute(
      'href',
      '/console'
    )
    expect(screen.getByRole('link', { name: 'API tokens' })).toHaveAttribute(
      'href',
      '/console?tab=tokens'
    )
    expect(
      screen.getByRole('link', { name: 'Integration guide' })
    ).toHaveAttribute('href', '/console?tab=guide')
    expect(
      screen.getByRole('link', { name: 'Plans & renewal' })
    ).toHaveAttribute('href', '/console?tab=plans')
    expect(
      screen.getByRole('link', { name: 'Security & Access' })
    ).toHaveAttribute('href', '/security')
    expect(screen.getByRole('link', { name: 'Plan overview' })).toHaveAttribute(
      'aria-current',
      'page'
    )
  })

  it('switches sections in place while on the console', async () => {
    const user = userEvent.setup()
    renderSidebar('/console')

    await user.click(screen.getByRole('link', { name: 'API tokens' }))
    expect(window.location.search).toBe('?tab=tokens')
    expect(screen.getByRole('link', { name: 'API tokens' })).toHaveAttribute(
      'aria-current',
      'page'
    )
    expect(
      screen.getByRole('link', { name: 'Plan overview' })
    ).not.toHaveAttribute('aria-current')

    await user.click(screen.getByRole('link', { name: 'Plans & renewal' }))
    expect(window.location.search).toBe('?tab=plans')
    expect(
      screen.getByRole('link', { name: 'Plans & renewal' })
    ).toHaveAttribute('aria-current', 'page')
  })

  it('marks Security & Access active outside the console', () => {
    renderSidebar('/security')
    expect(
      screen.getByRole('link', { name: 'Security & Access' })
    ).toHaveAttribute('aria-current', 'page')
    expect(
      screen.getByRole('link', { name: 'Plan overview' })
    ).not.toHaveAttribute('aria-current')
  })
})
