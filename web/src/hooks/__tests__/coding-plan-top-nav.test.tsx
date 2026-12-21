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
import { cleanup, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { STATUS_QUERY_KEY, mapStatusDataToConfig } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { useTopNavLinks } from '../use-top-nav-links'

vi.mock('@/features/nav-apps/hooks', () => ({
  useNavApps: () => [],
}))

function wrapperFor(queryClient: QueryClient) {
  return function Wrapper(props: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>
        {props.children}
      </QueryClientProvider>
    )
  }
}

function renderLinks(options: {
  enabled: boolean
  surface?: 'full' | 'coding'
  authenticated?: boolean
}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClient.setQueryData(STATUS_QUERY_KEY, {
    system_name: 'Apiduo',
    HeaderNavModules: {},
  })
  useSystemConfigStore.setState((state) => ({
    config: {
      ...state.config,
      codingPlanDisplayName: 'Agent Plan',
      codingPlanEnabled: options.enabled,
      surface: options.surface ?? 'full',
    },
  }))
  if (options.authenticated) {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'alice',
      role: 1,
    })
  }
  return renderHook(() => useTopNavLinks(), {
    wrapper: wrapperFor(queryClient),
  })
}

beforeEach(() => {
  window.localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  useAuthStore.getState().auth.reset()
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  useAuthStore.getState().auth.reset()
})

describe('coding plan top navigation entry', () => {
  it('maps the backend switch and display name into system config', () => {
    const config = mapStatusDataToConfig({
      coding_plan_enabled: true,
      coding_plan_display_name: 'Agent Plan',
      coding_plan_display_currency: { mode: 'CNY', rate: 7.3 },
    })
    expect(config.codingPlanEnabled).toBe(true)
    expect(config.codingPlanDisplayName).toBe('Agent Plan')
    expect(config.codingPlanCurrency).toEqual({ mode: 'CNY', rate: 7.3 })
    const empty = mapStatusDataToConfig({})
    expect(empty.codingPlanEnabled).toBe(false)
    expect(empty.codingPlanCurrency).toEqual({ mode: 'inherit' })
  })

  it('shows the configured plan name next to Console for anonymous visitors on the landing page', () => {
    const { result } = renderLinks({ enabled: true })
    const titles = result.current.map((link) => link.title)
    expect(titles.slice(0, 3)).toEqual(['Home', 'Console', 'Agent Plan'])
    expect(
      result.current.find((link) => link.title === 'Agent Plan')?.href
    ).toBe('/coding-plan')
  })

  it('points signed-in users directly at the Token Plan workspace', () => {
    const { result } = renderLinks({ enabled: true, authenticated: true })
    expect(
      result.current.find((link) => link.title === 'Agent Plan')?.href
    ).toBe('/coding-plan/console')
  })

  it('hides the entry while the coding plan switch is off', () => {
    const { result } = renderLinks({ enabled: false })
    expect(result.current.some((link) => link.title === 'Agent Plan')).toBe(
      false
    )
  })
})
