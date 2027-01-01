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
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { getCodingPlanLandingCatalog, touchInvite } from '../../api'
import type {
  CodingPlanLandingPayload,
  CodingPlanLandingPlan,
} from '../../types'
import { CodingPlanLanding } from '../coding-plan-landing'
import { SurfaceHome } from '../surface-home'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    getCodingPlanLandingCatalog: vi.fn(),
    touchInvite: vi.fn(),
  }
})

function makePlan(
  overrides: Partial<CodingPlanLandingPlan> = {}
): CodingPlanLandingPlan {
  return {
    id: 1,
    title: 'Pro',
    subtitle: 'For daily coding',
    price_amount: 99,
    currency: 'USD',
    total_amount: 120,
    sort_order: 2,
    coding_protocols: ['/v1/messages', '/v1/responses'],
    coding_model_prefixes: ['claude-sonnet-*', 'codex*'],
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
    ...overrides,
  }
}

function makePayload(
  overrides: Partial<CodingPlanLandingPayload> = {}
): CodingPlanLandingPayload {
  return {
    enabled: true,
    display_name: 'Token Plan',
    plans: [makePlan()],
    ...overrides,
  }
}

function renderLanding(payload: CodingPlanLandingPayload = makePayload()) {
  vi.mocked(getCodingPlanLandingCatalog).mockResolvedValue(payload)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <CodingPlanLanding />
    </QueryClientProvider>
  )
}

afterEach(() => {
  // 双保险：全局 sequence.hooks='list' 已保证 setup 的 cleanup 先执行，这里
  // 显式再卸一次。回写 surface='full' 时若 SurfaceHome 仍挂载，会重渲染成
  // Home 并在后台加载整张首页依赖图，拖慢后续用例（顺序由
  // src/__tests__/test-setup-order.test.tsx 自动值守）。
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.mocked(touchInvite).mockReset()
  useSystemConfigStore.getState().setConfig({
    surface: 'full',
    codingPublicOrigin: '',
    codingPlanCurrency: { mode: 'inherit' },
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
})

describe('CodingPlanLanding', () => {
  it('loads the standalone landing page at the coding site root', async () => {
    useSystemConfigStore.getState().setConfig({ surface: 'coding' })
    vi.mocked(getCodingPlanLandingCatalog).mockResolvedValue(makePayload())
    render(
      <QueryClientProvider client={new QueryClient()}>
        <SurfaceHome />
      </QueryClientProvider>
    )
    expect(await screen.findByText('Pro')).toBeVisible()
    expect(
      screen.getAllByRole('link', { name: 'Subscribe Now' })[0]
    ).toHaveAttribute(
      'href',
      `/sign-in?redirect=${encodeURIComponent('/console?plan=1')}`
    )
  })

  it('captures a normalized code once and keeps unrelated attribution and the fragment', async () => {
    window.history.replaceState(
      { key: 'landing' },
      '',
      '/?invite=%20abc123%20&aff=other#pricing'
    )
    vi.mocked(touchInvite).mockResolvedValue({
      valid: true,
      inviter_name: 'Lin**',
      asset: 'coupon',
    })
    renderLanding()
    expect(await screen.findByText('Lin** invited you.')).toBeVisible()
    expect(
      screen.getByText(/You both get a repeat purchase coupon/)
    ).toBeVisible()
    expect(touchInvite).toHaveBeenCalledExactlyOnceWith('ABC123')
    expect(location.search + location.hash).toBe('?aff=other#pricing')
    expect(history.state).toEqual({ key: 'landing' })
  })

  it('removes a failed invite without changing the purchase entry', async () => {
    window.history.replaceState({}, '', '/coding-plan?invite=bad')
    vi.mocked(touchInvite).mockRejectedValue(new Error('offline'))
    renderLanding()
    expect(await screen.findByText('For daily coding')).toBeVisible()
    expect(location.search).toBe('')
    expect(screen.queryByText(/You both get/)).not.toBeInTheDocument()
  })

  it('merges a first-month promo SKU into its base plan card', async () => {
    const shared = {
      total_amount: 110000000,
      coding_window_5h_quota: 11000000,
      coding_window_week_quota: 110000000,
      coding_reset_limit: 1,
    }
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            id: 10,
            title: 'Standard 10x',
            subtitle: '效率升级',
            price_amount: 100,
            ...shared,
          }),
          makePlan({
            id: 11,
            title: 'Standard 10x 首月特价',
            subtitle: '新客专享 · 首月 ¥59 享 ¥220 额度',
            price_amount: 59,
            ...shared,
          }),
        ],
      })
    )

    expect(await screen.findByText('Standard 10x')).toBeInTheDocument()
    expect(screen.queryByText('Standard 10x 首月特价')).not.toBeInTheDocument()
    expect(screen.getByText('First-month offer')).toBeInTheDocument()
    expect(
      screen.getByText('新客专享 · 首月 ¥59 享 ¥220 额度')
    ).toBeInTheDocument()
    expect(screen.getByText('$59')).toBeInTheDocument()
    expect(screen.getByText('$100')).toBeInTheDocument()
    expect(screen.getByText('×11.0')).toBeInTheDocument()
  })

  it('shows the derived quota value multiplier and tags the best-value tier', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            id: 1,
            title: 'Lite',
            price_amount: 9.9,
            total_amount: 10000000,
          }),
          makePlan({
            id: 2,
            title: 'Team',
            price_amount: 1000,
            total_amount: 2500000000,
          }),
        ],
      })
    )

    expect(await screen.findByText('×1.0')).toBeInTheDocument()
    expect(screen.getByText('×250')).toBeInTheDocument()
    expect(screen.getByText('Shared by the team')).toBeVisible()
    expect(screen.queryByText('Usage by group')).toBeNull()
    expect(screen.getByText('Save 51%')).toBeInTheDocument()
    expect(screen.getByText('Save 80%')).toBeInTheDocument()
    expect(screen.getByText('Best value')).toBeInTheDocument()
  })

  it('renders a Team plan as a full-width shared-pack banner after the personal cards', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            id: 1,
            title: 'Lite',
            price_amount: 9.9,
            total_amount: 10000000,
          }),
          makePlan({
            id: 2,
            title: 'Pro',
            price_amount: 160,
            total_amount: 200000000,
          }),
          makePlan({
            id: 3,
            title: 'Studio',
            coding_team_seats: 10,
            coding_seat_token_limit: 3,
            subtitle: '共享额度池 · 多成员并行',
            price_amount: 1000,
            total_amount: 2500000000,
          }),
        ],
      })
    )

    const heading = await screen.findByRole('heading', {
      name: 'Studio Shared Pack',
    })
    const banner = heading.closest('.cpl-team') as HTMLElement | null
    expect(banner).not.toBeNull()
    expect(banner).toHaveTextContent('10 groups')
    expect(banner).toHaveTextContent('共享额度池 · 多成员并行')
    for (const feature of [
      'Shared quota pool',
      'Key groups',
      'Usage by group',
      'One-click revoke',
      'Group keys by member, project or service—three keys per group.',
      'Archive a group to revoke all of its keys at once.',
    ]) {
      expect(
        within(banner as HTMLElement).getByText(feature)
      ).toBeInTheDocument()
    }
    expect(banner?.querySelector('.cpl-team-cta a')).toHaveAttribute(
      'href',
      `/sign-in?redirect=${encodeURIComponent('/coding-plan/console?plan=3')}`
    )

    const grid = banner?.parentElement as HTMLElement
    expect(grid).toHaveClass('cpl-plans')
    expect(grid.querySelectorAll('.cpl-plan')).toHaveLength(2)
    expect(grid.lastElementChild).toHaveClass('cpl-team')
  })

  it('highlights first-purchase-only plans with an offer tag and banner', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            id: 1,
            title: 'Lite',
            subtitle: '新客首开 · ¥9.9 享 ¥50 额度，每账号限购 1 次',
            first_purchase_only: true,
          }),
          makePlan({ id: 2, title: 'Pro', price_amount: 199 }),
        ],
      })
    )

    expect(await screen.findByText('Lite')).toBeInTheDocument()
    expect(screen.getAllByText('First-purchase offer')).toHaveLength(1)
    const subtitle = screen.getByText(
      '新客首开 · ¥9.9 享 ¥50 额度，每账号限购 1 次'
    )
    expect(subtitle.parentElement).toHaveClass('cpl-plan-sub--first')
    expect(subtitle.closest('.cpl-plan')).toHaveClass('cpl-plan--first')
    expect(
      subtitle.closest('.cpl-plan')?.querySelectorAll('.cpl-feats-spacer')
    ).toHaveLength(2)
  })

  it('reserves comparison rows on the entry plan to keep cards aligned', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            id: 1,
            title: 'Lite',
            price_amount: 9.9,
            total_amount: 12,
            sort_order: 40,
          }),
          makePlan({
            id: 2,
            title: 'Pro',
            price_amount: 99,
            total_amount: 120,
            sort_order: 20,
          }),
        ],
      })
    )

    expect(await screen.findByText('Lite')).toBeInTheDocument()
    const cards = document.querySelectorAll('.cpl-plan')
    expect(cards).toHaveLength(2)
    // 入门档没有「额度倍数 / 包含全部模型」两行，用占位行保持与其他卡片等高。
    expect(cards[0].querySelectorAll('.cpl-feats-spacer')).toHaveLength(2)
    expect(cards[1].querySelectorAll('.cpl-feats-spacer')).toHaveLength(0)
  })

  it('does not render the first-purchase tag for regular plans', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({ id: 1, title: 'Lite', price_amount: 9.9 }),
          makePlan({ id: 2, title: 'Pro', price_amount: 49 }),
        ],
      })
    )

    expect(await screen.findByText('Lite')).toBeInTheDocument()
    expect(screen.queryByText('First-purchase offer')).not.toBeInTheDocument()
    expect(
      document.querySelector('.cpl-plan-sub--first')
    ).not.toBeInTheDocument()
  })

  it('skips the quota value panel when a plan has no real discount', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({ id: 1, title: 'Lite', price_amount: 5, total_amount: 5 }),
        ],
      })
    )

    expect(await screen.findByText('Lite')).toBeInTheDocument()
    expect(screen.queryByText(/^Save /)).not.toBeInTheDocument()
    expect(screen.queryByText('Best value')).not.toBeInTheDocument()
    expect(screen.queryByText(/^×/)).not.toBeInTheDocument()
  })

  it('renders anonymous public plans with pricing, limits and CTA', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan(),
          makePlan({ id: 2, title: 'Max', price_amount: 199 }),
        ],
      })
    )
    expect(await screen.findByText('Pro')).toBeInTheDocument()
    expect(screen.getAllByText('For daily coding').length).toBeGreaterThan(0)
    expect(screen.getAllByText(/claude-sonnet-\*/).length).toBeGreaterThan(0)
    expect(screen.queryAllByText('/v1/messages')).toHaveLength(0)
    expect(screen.queryByText('Token limit')).not.toBeInTheDocument()
    expect(screen.getAllByText(/Monthly quota/).length).toBeGreaterThan(0)
    expect(screen.getByText('Most popular')).toBeInTheDocument()

    // full 门面未登录：套餐卡 CTA 进登录页并回跳 /coding-plan/console?plan=<id> 直达购买弹窗。
    const links = screen.getAllByRole('link', { name: 'Subscribe Now' })
    expect(links[0]).toHaveAttribute(
      'href',
      `/sign-in?redirect=${encodeURIComponent('/coding-plan/console?plan=1')}`
    )
  })

  it('uses the coding surface console path and public origin', async () => {
    useSystemConfigStore.getState().setConfig({
      surface: 'coding',
      codingPublicOrigin: 'https://coding.example.com/',
    })
    renderLanding(
      makePayload({
        plans: [
          makePlan({ id: 1, title: 'Lite', price_amount: 39 }),
          makePlan({ id: 2, title: 'Pro', price_amount: 99 }),
        ],
      })
    )
    expect(await screen.findByText('Lite')).toBeInTheDocument()
    expect(
      screen.getByText('https://coding.example.com/v1')
    ).toBeInTheDocument()
    const links = screen.getAllByRole('link', { name: 'Subscribe Now' })
    expect(links[0]).toHaveAttribute(
      'href',
      `/sign-in?redirect=${encodeURIComponent('/console?plan=1')}`
    )
  })

  it('renders prices and quotas in the standalone display currency override', async () => {
    useSystemConfigStore.getState().setConfig({
      codingPlanCurrency: { mode: 'CNY', rate: 7.3 },
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaPerUnit: 500000,
        usdExchangeRate: 7.2,
      },
    })
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            price_amount: 29,
            total_amount: 50000000,
            coding_window_5h_quota: 5000000,
            coding_window_week_quota: 20000000,
          }),
        ],
      })
    )

    expect(await screen.findByText('¥211.7')).toBeInTheDocument()
    expect(screen.getByText('¥730')).toBeInTheDocument()
    expect(screen.getByText('¥73')).toBeInTheDocument()
    expect(screen.getByText('¥292')).toBeInTheDocument()
  })

  it('shows resolved model names per plan and expands long lists', async () => {
    const user = userEvent.setup()
    const models = [
      'glm-5-4',
      'qwen3.5-omni-plus',
      'qwen3.5-plus',
      'qwen3.6-plus',
      'qwen3.7-max',
      'qwen3.7-plus',
      'qwen3.8-flash-agent',
    ]
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            coding_model_prefixes: ['qwen3*', 'glm-5*'],
            coding_models: models,
          }),
        ],
      })
    )
    expect((await screen.findAllByText('glm-5-4')).length).toBeGreaterThan(0)
    expect(screen.getAllByText('qwen3.7-plus').length).toBeGreaterThan(1)
    // 模型卡片默认折叠到 6 张，第 7 个模型（组合内显示在前）不出现。
    expect(screen.queryAllByText('qwen3.8-flash-agent')).toHaveLength(0)
    expect(screen.queryAllByText('qwen3*')).toHaveLength(0)

    await user.click(screen.getByRole('button', { name: 'Show all models' }))
    expect(screen.getAllByText('qwen3.8-flash-agent')).toHaveLength(1)
    await user.click(screen.getByRole('button', { name: 'Collapse' }))
    expect(screen.queryAllByText('qwen3.8-flash-agent')).toHaveLength(0)

    await user.click(screen.getByRole('button', { name: '+1 more' }))
    expect(screen.getAllByText('qwen3.8-flash-agent')).toHaveLength(1)
    await user.click(screen.getByRole('button', { name: 'Collapse' }))
    expect(screen.queryAllByText('qwen3.8-flash-agent')).toHaveLength(0)
  })

  it('shows common model cards with details and marks higher-tier extra models', async () => {
    renderLanding(
      makePayload({
        common_models: ['qwen3.8-max', 'glm-5-4'],
        model_details: {
          'qwen3.8-max': {
            description: '旗舰推理模型，开源权重。',
            capabilities: ['reasoning'],
          },
        },
        plans: [
          makePlan({
            coding_model_prefixes: ['gpt-5-codex'],
            coding_models: ['qwen3.8-max', 'glm-5-4', 'gpt-5-codex'],
            coding_extra_models: ['gpt-5-codex'],
          }),
        ],
      })
    )

    expect(
      await screen.findByText('旗舰推理模型，开源权重。')
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        'Buy Token Plan and enjoy mainstream and multimodal models'
      )
    ).toBeInTheDocument()
    expect(
      screen.getByRole('tab', { name: 'Language models' })
    ).toHaveAttribute('aria-selected', 'true')
    // 全部模型都没有多模态元数据，只显示非空的语言模型页签。
    expect(
      screen.queryByRole('tab', { name: 'Vision models' })
    ).not.toBeInTheDocument()
    expect(screen.getByText('旗舰推理模型，开源权重。')).toBeInTheDocument()
    expect(
      screen.getAllByText(
        'Included in every plan. Usage counts against your plan quota.'
      ).length
    ).toBeGreaterThan(0)
    const extraCards = screen.getAllByText('gpt-5-codex')
    expect(extraCards.length).toBeGreaterThan(0)
    expect(screen.getByText('Higher-tier extra')).toBeInTheDocument()
    // 3 个模型都在预览上限内，不显示展开按钮。
    expect(
      screen.queryByRole('button', { name: 'Show all models' })
    ).not.toBeInTheDocument()
  })

  it('puts Lite, Pro, Max and Ultra first and standalone first-month promo cards after them', async () => {
    const { container } = renderLanding(
      makePayload({
        plans: [
          makePlan({ id: 4, title: 'Lite', sort_order: 40 }),
          makePlan({ id: 11, title: 'Starter 首月特价', sort_order: 25 }),
          makePlan({ id: 7, title: 'Pro', sort_order: 20 }),
          makePlan({ id: 8, title: 'Max', sort_order: 10 }),
          makePlan({ id: 15, title: 'Ultra', sort_order: 0 }),
        ],
      })
    )

    await screen.findByText('Ultra')
    const cards = [...container.querySelectorAll('.cpl-plan')]
    expect(
      cards.map((card) => card.querySelector('.cpl-plan-name')?.textContent)
    ).toEqual(['Lite', 'Pro', 'Max', 'Ultra', 'Starter 首月特价'])
    const promoCard = cards[4] as HTMLElement
    expect(within(promoCard).getByText('First-month offer')).toBeInTheDocument()
    expect(
      within(cards[0] as HTMLElement).queryByText('First-month offer')
    ).not.toBeInTheDocument()
  })

  it('shows up to four common model names as decorative hero satellites', async () => {
    const { container } = renderLanding(
      makePayload({
        common_models: [
          'alpha-max',
          'beta-m4',
          'gamma-pro',
          'delta-flash',
          'epsilon-mini',
        ],
        plans: [makePlan({ id: 1, title: 'Pro' })],
      })
    )

    await screen.findByText('Pro')
    const wrap = container.querySelector('.cpl-hero-sats')
    expect(wrap).toHaveAttribute('aria-hidden', 'true')
    const sats = [...container.querySelectorAll('.cpl-sat')]
    expect(sats.map((item) => item.textContent?.trim())).toEqual([
      'alpha-max',
      'beta-m4',
      'gamma-pro',
      'delta-flash',
    ])
  })

  it('shows a not-on-sale state when the catalog is disabled', async () => {
    renderLanding(makePayload({ enabled: false, plans: [] }))
    expect(
      await screen.findByText('Plans are not on sale right now.')
    ).toBeInTheDocument()
    expect(screen.queryByText('Pro')).not.toBeInTheDocument()
  })

  it('shows the per-minute request limit when the plan configures one', async () => {
    renderLanding(makePayload({ plans: [makePlan({ coding_rpm_limit: 60 })] }))
    const row = await screen.findByText(/^Requests per minute/)
    expect(row).toHaveTextContent('Requests per minute: 60')
  })

  it('hides the per-minute request limit when it is unlimited', async () => {
    renderLanding(makePayload({ plans: [makePlan({ coding_rpm_limit: 0 })] }))
    expect(await screen.findByText('Pro')).toBeInTheDocument()
    expect(screen.queryByText(/^Requests per minute/)).not.toBeInTheDocument()
  })

  it.each([
    [10, 45],
    [0, 0],
    [46, 45],
    [45, 0],
    [Number.MAX_SAFE_INTEGER + 1, Number.MAX_SAFE_INTEGER + 1],
  ])('keeps the short quota visible for %s / %s', async (short, long) => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            coding_window_5h_quota: short,
            coding_window_week_quota: long,
          }),
        ],
      })
    )
    expect(await screen.findByText(/^Short window quota/)).toBeInTheDocument()
    expect(screen.queryByText('No 5-hour limit')).not.toBeInTheDocument()
  })

  it('does not label custom windows as five hours', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            coding_window_short_seconds: 3600,
            coding_window_5h_quota: 45,
            coding_window_week_quota: 45,
          }),
        ],
      })
    )
    expect(
      await screen.findByText('No separate short window limit')
    ).toBeInTheDocument()
    expect(screen.queryByText('No 5-hour limit')).not.toBeInTheDocument()
  })

  it('shows no 5-hour limit when the short window covers the long window', async () => {
    renderLanding(
      makePayload({
        plans: [
          makePlan({
            coding_window_5h_quota: 45,
            coding_window_week_quota: 45,
          }),
        ],
      })
    )
    expect(await screen.findByText('No 5-hour limit')).toBeInTheDocument()
    expect(screen.queryByText(/^Short window quota/)).not.toBeInTheDocument()
    expect(screen.getByText(/^Long window quota/)).toBeInTheDocument()
  })
})
