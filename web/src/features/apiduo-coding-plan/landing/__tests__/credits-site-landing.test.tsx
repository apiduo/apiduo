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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { getCodingPlanLandingCatalog } from '../../api'
import { CreditsSiteLanding } from '../credits-site-landing'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return { ...actual, getCodingPlanLandingCatalog: vi.fn() }
})

const mockState = vi.hoisted(() => ({ user: null as unknown }))
vi.mock('@/stores/auth-store', () => ({
  useAuthStore: (selector: (s: { auth: { user: unknown } }) => unknown) =>
    selector({ auth: { user: mockState.user } }),
}))

vi.mock('../../lib/site-context', () => ({
  useCurrentSiteContext: () => ({
    site_key: 'demo-credits',
    ecosystem: 'generic_openai',
    template_key: 'workbuddy-credits',
    surface: 'coding',
    public_origin: 'https://demo.example.test',
    brand: {
      site_name: '示例积分站',
      logo: 'https://demo.example.test/logo.svg',
      brand_short: '示例',
      icp_number: '',
      primary_color: '#00B578',
    },
    unit: { kind: 'credits', unit_label: '积分', quota_per_unit: 50000 },
    settlement: { methods: ['epay'], allow_balance_pay: false },
    hero: {},
    plan_ids: [1, 2, 3],
    models: [],
    onboarding: [
      {
        kind: 'deeplink',
        target: 'workbuddy',
        title: '一键导入 WorkBuddy',
        summary: '一键导入到本机',
      },
    ],
  }),
}))

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => vi.fn(),
  Link: ({ children }: { children: React.ReactNode }) => <a>{children}</a>,
}))

function plan(id: number, poolKind: string, price: number) {
  return {
    id,
    title: `${poolKind}-${id}`,
    subtitle: '',
    price_amount: price,
    currency: 'CNY',
    total_amount: 10000 * 50000,
    sort_order: id,
    coding_protocols: ['/v1/chat/completions'],
    coding_model_prefixes: [],
    coding_window_5h_quota: -1,
    coding_window_week_quota: -1,
    coding_concurrency_limit: 5,
    coding_token_limit: 100,
    duration_unit: poolKind === 'subscription' ? 'month' : 'day',
    duration_value: poolKind === 'subscription' ? 1 : 365,
    pool_kind: poolKind,
  } as never
}

describe('CreditsSiteLanding pool comparison', () => {
  beforeEach(() => {
    vi.mocked(getCodingPlanLandingCatalog).mockResolvedValue({
      enabled: true,
      display_name: '示例积分站',
      currency: 'CNY',
      plans: [
        plan(1, 'subscription', 29),
        plan(2, 'yearly', 290),
        plan(3, 'topup', 19.9),
      ],
    } as never)
  })

  it('一键导入按钮直达控制台带 ?import=workbuddy（未登录带 redirect 回跳）', async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={qc}>
        <CreditsSiteLanding />
      </QueryClientProvider>
    )
    const btn = await screen.findByRole('link', {
      name: /One-click import WorkBuddy/,
    })
    expect(btn).toHaveAttribute(
      'href',
      expect.stringContaining('import%3Dworkbuddy')
    )
    mockState.user = { id: 1, username: 'u1', role: 1 }
    cleanup()
    render(
      <QueryClientProvider client={qc}>
        <CreditsSiteLanding />
      </QueryClientProvider>
    )
    const btn2 = await screen.findByRole('link', {
      name: /One-click import WorkBuddy/,
    })
    expect(btn2).toHaveAttribute(
      'href',
      expect.stringContaining('?import=workbuddy')
    )
    expect(btn2.getAttribute('href')).not.toContain('sign-in')
  })

  afterEach(() => {
    mockState.user = null
    cleanup()
    vi.clearAllMocks()
  })

  it('renders three independent pool cards (monthly, annual, top-up) and renders brand logo image', async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={qc}>
        <CreditsSiteLanding />
      </QueryClientProvider>
    )

    const wrap = await screen.findByTestId('landing-pool-compare')
    expect(wrap).toBeInTheDocument()
    expect(
      screen.getByTestId('pool-compare-card-subscription')
    ).toBeInTheDocument()
    expect(screen.getByTestId('pool-compare-card-yearly')).toBeInTheDocument()
    expect(screen.getByTestId('pool-compare-card-topup')).toBeInTheDocument()

    // Logo image rendered from brand.logo instead of text-only short code
    const logos = screen.getAllByAltText('示例积分站')
    expect(logos.some((el) => el.tagName === 'IMG')).toBe(true)
  })

  it('renders only ONE console entry when logged in, and Sign in + Get started when logged out', async () => {
    const qc1 = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const { unmount } = render(
      <QueryClientProvider client={qc1}>
        <CreditsSiteLanding />
      </QueryClientProvider>
    )
    expect(screen.queryByTestId('nav-console-cta')).toBeNull()
    expect(screen.getByTestId('nav-pricing-cta')).not.toBeNull()
    unmount()

    mockState.user = { id: 1, username: 'tester' }
    const qc2 = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={qc2}>
        <CreditsSiteLanding />
      </QueryClientProvider>
    )
    const consoleBtn = screen.getByTestId('nav-console-cta')
    expect(consoleBtn.getAttribute('href')).toContain('/console')
    expect(screen.queryByTestId('nav-pricing-cta')).toBeNull()
    const actions = document.querySelector('.wb-cs-actions')
    expect(actions?.querySelectorAll('a').length).toBe(1)
  })
})
