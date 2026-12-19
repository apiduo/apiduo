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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'

import { resolveSidebarView } from '@/components/layout/lib/sidebar-view-registry'
import { SidebarProvider } from '@/components/ui/sidebar'

import { CodingPlanSidebarNav } from '../coding-plan-sidebar'

function renderNav() {
  return render(
    <SidebarProvider>
      <CodingPlanSidebarNav />
    </SidebarProvider>
  )
}

beforeEach(() => {
  window.history.replaceState({}, '', '/coding-plan/console')
})

describe('coding plan sidebar view', () => {
  it('drills into a nested sidebar on the console route with a back link to the dashboard', () => {
    const view = resolveSidebarView('/coding-plan/console')
    expect(view?.id).toBe('coding-plan')
    expect(view?.parent).toEqual({
      to: '/dashboard/overview',
      label: 'Back to Dashboard',
    })
    expect(resolveSidebarView('/coding-plan/console/')?.id).toBe('coding-plan')
    expect(resolveSidebarView('/dashboard/overview')).toBeNull()
    // Other nested views are unaffected.
    expect(resolveSidebarView('/system-settings/site')?.id).toBe(
      'system-settings'
    )
  })

  it('highlights the active tab and switches sections via ?tab=', async () => {
    const user = userEvent.setup()
    renderNav()
    expect(screen.getByRole('link', { name: 'Usage' })).toHaveAttribute(
      'href',
      '/coding-plan/console?tab=usage'
    )
    expect(screen.getByRole('link', { name: 'Team' })).toHaveAttribute(
      'href',
      '/coding-plan/console?tab=team'
    )

    const overview = screen.getByRole('link', { name: 'Plan overview' })
    const tokens = screen.getByRole('link', { name: 'API tokens' })
    const guide = screen.getByRole('link', { name: 'Integration guide' })
    const plans = screen.getByRole('link', { name: 'Plans & renewal' })

    expect(overview).toHaveAttribute('href', '/coding-plan/console')
    expect(tokens).toHaveAttribute('href', '/coding-plan/console?tab=tokens')
    expect(overview).toHaveAttribute('aria-current', 'page')
    expect(tokens).not.toHaveAttribute('aria-current')

    await user.click(tokens)
    expect(window.location.search).toBe('?tab=tokens')
    expect(tokens).toHaveAttribute('aria-current', 'page')
    expect(overview).not.toHaveAttribute('aria-current')

    await user.click(plans)
    expect(window.location.search).toBe('?tab=plans')
    expect(plans).toHaveAttribute('aria-current', 'page')

    await user.click(guide)
    expect(window.location.search).toBe('?tab=guide')
    expect(guide).toHaveAttribute('aria-current', 'page')

    await user.click(overview)
    expect(window.location.search).toBe('')
    expect(overview).toHaveAttribute('aria-current', 'page')
  })
})
