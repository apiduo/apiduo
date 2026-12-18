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
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { getCodingPlanLandingCatalog } from '../../api'
import type {
  CodingPlanLandingPayload,
  CodingPlanLandingPlan,
} from '../../types'
import { CodingPlanLanding } from '../coding-plan-landing'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    getCodingPlanLandingCatalog: vi.fn(),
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
  useSystemConfigStore.getState().setConfig({
    surface: 'full',
    codingPublicOrigin: '',
    codingPlanCurrency: { mode: 'inherit' },
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
})

describe('CodingPlanLanding', () => {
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
    expect(screen.getByText('×3.7')).toBeInTheDocument()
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

    expect(await screen.findByText('×2.0')).toBeInTheDocument()
    expect(screen.getByText('×5.0')).toBeInTheDocument()
    expect(screen.getByText('Save 51%')).toBeInTheDocument()
    expect(screen.getByText('Save 80%')).toBeInTheDocument()
    expect(screen.getByText('Best value')).toBeInTheDocument()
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

    // full 门面未登录：CTA 进登录页并回跳 /coding-plan/console。
    const links = screen.getAllByRole('link', { name: 'Subscribe Now' })
    expect(links[0]).toHaveAttribute(
      'href',
      '/sign-in?redirect=%2Fcoding-plan%2Fconsole'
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
    expect(links[0]).toHaveAttribute('href', '/sign-in?redirect=%2Fconsole')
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
    // 模型墙汇总所有套餐模型；被折叠的模型在展开前只出现在模型墙（1 处）。
    expect(screen.getAllByText('qwen3.7-plus')).toHaveLength(2)
    expect(screen.getAllByText('qwen3.8-flash-agent')).toHaveLength(1)
    expect(screen.queryAllByText('qwen3*')).toHaveLength(0)

    await user.click(screen.getByRole('button', { name: '+1 more' }))
    expect(screen.getAllByText('qwen3.8-flash-agent')).toHaveLength(2)
    await user.click(screen.getByRole('button', { name: 'Collapse' }))
    expect(screen.getAllByText('qwen3.8-flash-agent')).toHaveLength(1)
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
