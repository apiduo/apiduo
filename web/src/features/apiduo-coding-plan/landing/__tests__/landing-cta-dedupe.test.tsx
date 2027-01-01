import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import type { ReactElement, ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { getCodingPlanLandingCatalog, touchInvite } from '../../api'
import { CodingPlanLanding } from '../coding-plan-landing'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    getCodingPlanLandingCatalog: vi.fn(),
    touchInvite: vi.fn(),
  }
})

vi.mock('../../lib/site-context', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../lib/site-context')>()
  return {
    ...actual,
    useCurrentSiteContext: () => currentSiteContextMock(),
  }
})

let currentSiteContextMock: () =>
  | import('../../lib/site-context').SiteContext
  | null = () => null

function makeSiteContext(templateKey: string) {
  return {
    site_key: 'workbuddy',
    ecosystem: 'workbuddy' as const,
    template_key: templateKey,
    surface: 'coding' as const,
    public_origin: 'https://workbuddy.apiduo.cn',
    brand: {
      site_name: 'WorkBuddy 积分站',
      logo: '',
      primary_color: '#00B578',
      icp_number: '',
      brand_short: 'WB',
    },
    unit: {
      kind: 'credits' as const,
      unit_label: '积分',
      quota_per_unit: 50000,
    },
    settlement: { methods: ['alipay'], allow_balance_pay: false },
    plan_ids: [1],
    models: [],
    onboarding: [],
  }
}

function renderWithProviders(node: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(<QueryClientProvider client={qc}>{node}</QueryClientProvider>)
}

beforeEach(() => {
  currentSiteContextMock = () => null
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  useSystemConfigStore.getState().setConfig({
    surface: 'coding',
    currency: DEFAULT_CURRENCY_CONFIG,
  })
  useAuthStore.getState().auth.reset('complete')
  vi.mocked(touchInvite).mockResolvedValue({} as never)
  vi.mocked(getCodingPlanLandingCatalog).mockResolvedValue({
    enabled: true,
    display_name: 'Token Plan',
    plans: [
      {
        id: 1,
        title: 'Pro',
        subtitle: 'For daily coding',
        price_amount: 99,
        currency: 'USD',
        total_amount: 120,
        sort_order: 1,
        coding_protocols: ['/v1/messages'],
        coding_model_prefixes: ['claude-*'],
        coding_window_5h_quota: 12,
        coding_window_week_quota: 45,
        coding_window_short_seconds: 18000,
        coding_window_long_seconds: 604800,
        coding_concurrency_limit: 4,
        coding_token_limit: 4,
        coding_rpm_limit: 0,
        coding_reset_limit: 2,
        duration_unit: 'month',
        duration_value: 1,
        custom_seconds: 0,
      },
    ],
  } as never)
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset('complete')
})

describe('CodingPlanLanding CTA 去重', () => {
  it('匿名桌面端：全页仅一个「登录」（带 redirect 回控制台）、Hero 主按钮订阅、次按钮跳快速接入', async () => {
    renderWithProviders(<CodingPlanLanding />)
    await screen.findAllByText('Pro')

    const loginLinks = screen.getAllByRole('link', { name: 'Sign in' })
    expect(loginLinks).toHaveLength(1)
    expect(loginLinks[0]).toHaveAttribute(
      'href',
      '/sign-in?redirect=%2Fconsole'
    )

    expect(
      screen.queryAllByRole('link', { name: /Open console/ })
    ).toHaveLength(0)
    expect(screen.queryAllByRole('link', { name: /View plans/ })).toHaveLength(
      0
    )

    const heroCta = document.querySelector('.cpl-hero-cta')
    expect(heroCta).not.toBeNull()
    const heroLinks = [...heroCta!.querySelectorAll('a')].map((a) => ({
      href: a.getAttribute('href'),
      text: a.textContent,
    }))
    expect(heroLinks).toHaveLength(2)
    expect(heroLinks[0].href).toBe('/sign-in?redirect=%2Fconsole')
    expect(heroLinks[1].href).toBe('#quick-start')

    const bottomCta = document.querySelector('.cpl-cta a')
    expect(bottomCta?.textContent).toContain('Get started')
  })

  it('已登录桌面端：Hero 次按钮指向 #quick-start 而不是重复的控制台，底部 CTA 文案与目标一致', async () => {
    useAuthStore.getState().auth.setUser({ id: 7, username: 'u7', role: 1 })
    renderWithProviders(<CodingPlanLanding />)
    await screen.findAllByText('Pro')

    const navConsole = document.querySelector('.cpl-nav-right a')
    expect(navConsole?.getAttribute('href')).toBe('/console')
    expect(
      screen.queryAllByRole('link', { name: /Open console/ })
    ).toHaveLength(1)

    const heroLinks = [...document.querySelectorAll('.cpl-hero-cta a')].map(
      (a) => a.getAttribute('href')
    )
    expect(heroLinks).toEqual(['#pricing', '#quick-start'])

    const bottomCta = document.querySelector('.cpl-cta a')
    expect(bottomCta).toHaveAttribute('href', '/console')
    expect(bottomCta?.textContent).toContain('Open console')
  })
})

describe('/coding-plan 模板分发（CodingSurfaceLanding）', () => {
  it('站点模板为 credits-v1 时 /coding-plan 渲染积分站皮肤，不渲染深色 CodingPlanLanding', async () => {
    currentSiteContextMock = () => makeSiteContext('credits-v1')
    const { CodingSurfaceLanding } = await import('../surface-home')
    renderWithProviders(<CodingSurfaceLanding />)
    expect(
      await screen.findByTestId('credits-site-landing')
    ).toBeInTheDocument()
  })

  it('/coding-plan 路由在 coding 门面下挂载按模板分发的组件，在 full 门面下挂载经典落地页', async () => {
    const { Route } = await import('@/routes/coding-plan/index')
    const RouteComponent = Route.options
      .component as unknown as () => ReactElement

    currentSiteContextMock = () => makeSiteContext('credits-v1')
    useSystemConfigStore.getState().setConfig({ surface: 'coding' })
    renderWithProviders(<RouteComponent />)
    expect(
      await screen.findByTestId('credits-site-landing')
    ).toBeInTheDocument()
    cleanup()

    useSystemConfigStore.getState().setConfig({ surface: 'full' })
    renderWithProviders(<RouteComponent />)
    expect(await screen.findAllByText('Pro')).not.toHaveLength(0)
  })

  it('站点模板为 coding-classic 时渲染原 CodingPlanLanding', async () => {
    currentSiteContextMock = () => makeSiteContext('coding-classic')
    const { CodingSurfaceLanding } = await import('../surface-home')
    renderWithProviders(<CodingSurfaceLanding />)
    expect(await screen.findAllByText('Pro')).not.toHaveLength(0)
    expect(screen.queryByTestId('credits-site-landing')).toBeNull()
  })
})
