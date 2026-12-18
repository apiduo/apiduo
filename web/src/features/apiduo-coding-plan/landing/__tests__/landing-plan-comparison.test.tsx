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
import { render, screen, within } from '@testing-library/react'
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
    title: 'Lite',
    subtitle: '',
    price_amount: 10,
    currency: 'USD',
    total_amount: 100000,
    sort_order: 1,
    coding_protocols: ['/v1/messages'],
    coding_model_prefixes: [],
    coding_window_5h_quota: 10000,
    coding_window_week_quota: 100000,
    coding_window_short_seconds: 18000,
    coding_window_long_seconds: 604800,
    coding_concurrency_limit: 2,
    coding_token_limit: 2,
    coding_rpm_limit: 0,
    coding_reset_limit: 0,
    duration_unit: 'month',
    duration_value: 1,
    custom_seconds: 0,
    ...overrides,
  }
}

function renderLanding(plans: CodingPlanLandingPlan[]) {
  const payload: CodingPlanLandingPayload = {
    enabled: true,
    display_name: 'Token Plan',
    plans,
  }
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
  window.history.replaceState({}, '', '/')
  useSystemConfigStore.getState().setConfig({
    surface: 'full',
    codingPublicOrigin: '',
    codingPlanCurrency: { mode: 'inherit' },
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
})

function planCard(title: string): HTMLElement {
  const card = [...document.querySelectorAll<HTMLElement>('.cpl-plan')].find(
    (element) => within(element).queryByText(title) !== null
  )
  if (!card) throw new Error(`plan card not found: ${title}`)
  return card
}

describe('CodingPlanLanding plan comparison', () => {
  const plans = [
    makePlan({
      id: 1,
      title: 'Lite',
      total_amount: 200000,
      coding_models: ['qwen3.8-max', 'glm-5-4'],
    }),
    makePlan({
      id: 2,
      title: 'Pro',
      price_amount: 30,
      total_amount: 600000,
      coding_models: ['qwen3.8-max', 'glm-5-4', 'deepseek-v4-pro'],
    }),
    makePlan({
      id: 3,
      title: 'Max',
      price_amount: 60,
      total_amount: 1200000,
      coding_models: ['qwen3.8-max', 'deepseek-v4-pro'],
    }),
  ]

  it('shows the entry price anchor and the quota multiple against the entry plan', async () => {
    renderLanding(plans)

    expect(await screen.findByText('From $10/month')).toBeInTheDocument()
    expect(
      within(planCard('Pro')).getByText('3× the Lite monthly quota')
    ).toBeInTheDocument()
    expect(
      within(planCard('Max')).getByText('6× the Lite monthly quota')
    ).toBeInTheDocument()

    // 入门档自身不显示「是入门档的 1 倍」。
    expect(
      within(planCard('Lite')).queryByText(/monthly quota$/)
    ).not.toBeInTheDocument()
  })

  it('only claims model inheritance when the higher plan really covers the lower one', async () => {
    renderLanding(plans)

    await screen.findByText('From $10/month')
    expect(
      within(planCard('Pro')).getByText('Includes every model in Lite')
    ).toBeInTheDocument()

    // Max 缺少 Pro 的 glm-5-4，不能宣称继承 Pro 的全部模型。
    expect(
      within(planCard('Max')).queryByText('Includes every model in Pro')
    ).not.toBeInTheDocument()
    expect(
      within(planCard('Lite')).queryByText(/Includes every model in/)
    ).not.toBeInTheDocument()
  })

  it('links every plan card to the model comparison view', async () => {
    renderLanding(plans)

    const links = await screen.findAllByRole('link', {
      name: /See model comparison/,
    })
    expect(links).toHaveLength(3)
    for (const link of links) {
      expect(link).toHaveAttribute('href', '#models-compare')
    }
  })

  it('switches between model cards and the plan comparison table', async () => {
    const user = userEvent.setup()
    const { container } = renderLanding(plans)
    await screen.findByText('From $10/month')

    const cardsTab = screen.getByRole('tab', { name: 'Model cards' })
    const compareTab = screen.getByRole('tab', { name: 'Compare plans' })
    // 默认停留在模型卡片视图（主线 0.0.338 的分类页签 + 卡片）。
    expect(cardsTab).toHaveAttribute('aria-selected', 'true')
    expect(
      screen.getByRole('tab', { name: 'Language models' })
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('table', { name: 'Model list and plan comparison' })
    ).not.toBeInTheDocument()

    await user.click(compareTab)
    expect(compareTab).toHaveAttribute('aria-selected', 'true')
    expect(
      screen.queryByRole('tab', { name: 'Language models' })
    ).not.toBeInTheDocument()
    const table = screen.getByRole('table', {
      name: 'Model list and plan comparison',
    })
    expect(
      within(table).getByRole('columnheader', { name: 'Lite' })
    ).toBeInTheDocument()
    expect(
      within(table).getByRole('columnheader', { name: 'Pro' })
    ).toBeInTheDocument()
    expect(
      within(table).getByRole('columnheader', { name: 'Max' })
    ).toBeInTheDocument()
    expect(container.querySelector('#models-compare')).not.toBeNull()

    await user.click(cardsTab)
    expect(cardsTab).toHaveAttribute('aria-selected', 'true')
    expect(
      screen.getByRole('tab', { name: 'Language models' })
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('table', { name: 'Model list and plan comparison' })
    ).not.toBeInTheDocument()
  })

  it('opens on the plan comparison view when loaded with the #models-compare hash', async () => {
    window.history.replaceState({}, '', '/#models-compare')
    renderLanding(plans)

    expect(
      await screen.findByRole('table', {
        name: 'Model list and plan comparison',
      })
    ).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Compare plans' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
  })

  it('marks the entry price as a first-month offer when the cheapest monthly plan is a promo SKU', async () => {
    renderLanding([
      makePlan({
        id: 1,
        title: 'Starter 首月特价',
        price_amount: 5,
        total_amount: 500000,
      }),
      makePlan({ id: 2, title: 'Pro', price_amount: 30, total_amount: 600000 }),
    ])

    expect(await screen.findByText('From $5/month')).toBeInTheDocument()
    // 锚点区域与对应套餐卡都标明首月特价，不把首月价说成普通月价。
    const anchor = document.querySelector('.cpl-anchor') as HTMLElement
    expect(within(anchor).getByText('First-month offer')).toBeInTheDocument()
  })

  it('ranks tiers by list price instead of display order', async () => {
    // 运营把高价档排在前面：入门档与相邻低档仍按标价确定。
    renderLanding([
      makePlan({
        id: 2,
        title: 'Pro',
        price_amount: 30,
        total_amount: 600000,
        coding_models: ['qwen3.8-max', 'glm-5-4', 'deepseek-v4-pro'],
      }),
      makePlan({
        id: 1,
        title: 'Lite',
        price_amount: 10,
        total_amount: 200000,
        coding_models: ['qwen3.8-max', 'glm-5-4'],
      }),
      makePlan({
        id: 3,
        title: 'Max',
        price_amount: 60,
        total_amount: 1200000,
        coding_models: ['qwen3.8-max', 'deepseek-v4-pro'],
      }),
    ])

    expect(await screen.findByText('From $10/month')).toBeInTheDocument()
    expect(
      within(planCard('Pro')).getByText('3× the Lite monthly quota')
    ).toBeInTheDocument()
    expect(
      within(planCard('Max')).getByText('6× the Lite monthly quota')
    ).toBeInTheDocument()
    expect(
      within(planCard('Pro')).getByText('Includes every model in Lite')
    ).toBeInTheDocument()
    // 展示顺序仍保持接口返回顺序：Pro 是第一张卡。
    const cards = [...document.querySelectorAll<HTMLElement>('.cpl-plan')]
    expect(within(cards[0]).getByText('Pro')).toBeInTheDocument()
  })

  it('hides price and quota comparisons when on-sale plans mix billing periods', async () => {
    renderLanding([
      makePlan({
        id: 1,
        title: 'Yearly',
        price_amount: 5,
        total_amount: 2400000,
        duration_unit: 'year',
      }),
      makePlan({
        id: 2,
        title: 'Pro',
        price_amount: 30,
        total_amount: 600000,
      }),
    ])

    expect(await screen.findByText('$5')).toBeInTheDocument()
    // 年付档不能充当「$5/月起」的月价，也不能作为月额度倍数基准。
    expect(screen.queryByText('From $5/month')).not.toBeInTheDocument()
    expect(screen.queryByText(/monthly quota$/)).not.toBeInTheDocument()
  })
})
