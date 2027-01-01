import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, renderHook } from '@testing-library/react'
import { createElement, type ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { useTopNavLinks } from '../use-top-nav-links'

vi.mock('@/features/nav-apps/hooks', () => ({
  useNavApps: () => [],
}))

function renderLinks(status: Record<string, unknown>) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  qc.setQueryData(STATUS_QUERY_KEY, status)
  return renderHook(() => useTopNavLinks(), {
    wrapper: ({ children }: { children: ReactNode }) =>
      createElement(QueryClientProvider, { client: qc }, children),
  })
}

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('useTopNavLinks docs fallback', () => {
  it('docs_link 为空时回退到默认官方文档站（external=true），不指向空壳 /docs', () => {
    const { result } = renderLinks({
      docs_link: '',
      HeaderNavModules: { docs: true },
    })
    const doc = result.current.find((l) => l.title === 'Docs')
    expect(doc).toBeDefined()
    expect(doc!.href).toBe('https://docs.newapi.pro')
    expect(doc!.external).toBe(true)
  })

  it('显式配置 docs_link 时保持后台配置优先', () => {
    const { result } = renderLinks({
      docs_link: 'https://docs.example.com',
      HeaderNavModules: { docs: true },
    })
    expect(result.current.find((l) => l.title === 'Docs')?.href).toBe(
      'https://docs.example.com'
    )
  })
})
