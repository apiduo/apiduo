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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { formatQuota } from '@/lib/format'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  getCodingPlanCatalog,
  getCodingPlanStatus,
  getCodingPlanTokens,
  resetCodingPlanSubscription,
} from '../../api'
import type {
  CodingPlanCatalogPayload,
  CodingPlanStatusPayload,
} from '../../types'
import { CodingPlanConsole } from '../coding-plan-console'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    getCodingPlanCatalog: vi.fn(),
    getCodingPlanStatus: vi.fn(),
    getCodingPlanTokens: vi.fn(),
    resetCodingPlanSubscription: vi.fn(),
  }
})

vi.mock('@/features/wallet/hooks/use-topup-info', () => ({
  useTopupInfo: () => ({
    topupInfo: null,
    presetAmounts: [],
    loading: false,
    refetch: vi.fn(),
  }),
}))

vi.mock('@/lib/api', () => ({
  getSelf: vi.fn().mockResolvedValue({
    success: true,
    data: { quota: 0 },
  }),
}))

function makeCatalog(
  overrides: Partial<CodingPlanCatalogPayload> = {}
): CodingPlanCatalogPayload {
  return {
    enabled: true,
    display_name: 'Token Plan',
    plans: [
      {
        id: 1,
        title: 'Pro',
        subtitle: 'For full-time coding',
        price_amount: 99,
        currency: 'USD',
        total_amount: 120,
        sort_order: 20,
        coding_protocols: ['/v1/messages', '/v1/responses'],
        coding_model_prefixes: ['claude-sonnet-*', 'codex*'],
        coding_window_5h_quota: 12,
        coding_window_week_quota: 45,
        coding_window_short_seconds: 18000,
        coding_window_long_seconds: 604800,
        coding_reset_limit: 0,
        coding_concurrency_limit: 4,
        coding_token_limit: 4,
        coding_rpm_limit: 0,
        allow_balance_pay: true,
        supports_stripe: true,
        supports_creem: false,
        supports_waffo_pancake: false,
        max_purchase_per_user: 0,
        purchased_count: 0,
        duration_unit: 'month',
        duration_value: 1,
        custom_seconds: 0,
      },
    ],
    ...overrides,
  }
}

const EMPTY_STATUS: CodingPlanStatusPayload = {
  enabled: true,
  display_name: 'Token Plan',
  current: null,
}

function renderConsole(
  catalog: CodingPlanCatalogPayload = makeCatalog(),
  status: CodingPlanStatusPayload = EMPTY_STATUS
) {
  vi.mocked(getCodingPlanCatalog).mockResolvedValue(catalog)
  vi.mocked(getCodingPlanStatus).mockResolvedValue(status)
  vi.mocked(getCodingPlanTokens).mockResolvedValue([])
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <CodingPlanConsole />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  window.history.replaceState({}, '', '/')
  vi.mocked(getCodingPlanCatalog).mockReset()
  vi.mocked(getCodingPlanStatus).mockReset()
  vi.mocked(getCodingPlanTokens).mockReset()
  vi.mocked(resetCodingPlanSubscription).mockReset()
})

describe('CodingPlanConsole', () => {
  it('shows plans on sale with an enabled checkout button when no subscription is active', async () => {
    renderConsole()

    expect(await screen.findByText('For full-time coding')).toBeInTheDocument()
    expect(
      screen.getByText('No active Token Plan subscription')
    ).toBeInTheDocument()
    expect(screen.getByText('claude-sonnet-*')).toBeInTheDocument()
    expect(screen.getAllByText('/v1/responses').length).toBeGreaterThanOrEqual(
      1
    )

    const purchase = screen.getByRole('button', { name: 'Subscribe Now' })
    expect(purchase).toBeEnabled()
    expect(
      screen.queryByText('Purchase not available yet')
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText(
        'Checkout opens after Coding Plan quota admission is connected.'
      )
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText('Token Plan is not on sale right now.')
    ).not.toBeInTheDocument()
  })

  it('switches console sections and mirrors the active tab in the URL', async () => {
    const user = userEvent.setup()
    renderConsole()

    expect(
      await screen.findByText('No active Token Plan subscription')
    ).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'API tokens' }))
    expect(await screen.findByText('Dedicated tokens')).toBeInTheDocument()
    expect(window.location.search).toBe('?tab=tokens')

    await user.click(screen.getByRole('button', { name: 'Integration guide' }))
    expect(
      await screen.findByText('Token Plan integration guide')
    ).toBeInTheDocument()
    expect(window.location.search).toBe('?tab=guide')

    await user.click(screen.getByRole('button', { name: 'Plan overview' }))
    expect(window.location.search).toBe('')
  })

  it('disables checkout when the purchase limit is reached', async () => {
    renderConsole(
      makeCatalog({
        plans: [
          {
            ...makeCatalog().plans[0],
            max_purchase_per_user: 1,
            purchased_count: 1,
          },
        ],
      })
    )

    const purchase = await screen.findByRole('button', {
      name: 'Purchase limit reached',
    })
    expect(purchase).toBeDisabled()
    expect(screen.getByText('1/1')).toBeInTheDocument()
  })

  it('shows the payment return notice and cleans the pay query param', async () => {
    window.history.replaceState(
      {},
      '',
      '/coding-plan/console?pay=success&tab=plans'
    )
    try {
      renderConsole()
      expect(
        await screen.findByText(
          'Payment completed. Your Token Plan subscription will appear here shortly.'
        )
      ).toBeInTheDocument()
      // 初始 tab 来自 URL（?tab=plans），清理 pay 后保留。
      expect(screen.getByText('For full-time coding')).toBeInTheDocument()
      expect(window.location.search).toBe('?tab=plans')
    } finally {
      window.history.replaceState({}, '', '/')
    }
  })

  it('shows a failure notice for pay=fail', async () => {
    window.history.replaceState({}, '', '/coding-plan/console?pay=fail')
    try {
      renderConsole()
      expect(
        await screen.findByText('Payment was not completed. You can try again.')
      ).toBeInTheDocument()
    } finally {
      window.history.replaceState({}, '', '/')
    }
  })

  it('renders the active subscription snapshot and closes the shelf notice when disabled', async () => {
    const user = userEvent.setup()
    renderConsole(makeCatalog({ enabled: false, plans: [] }), {
      enabled: false,
      display_name: 'Token Plan',
      current: {
        user_subscription_id: 9,
        plan_id: 1,
        plan_title: 'Pro',
        status: 'active',
        amount_total: 120,
        amount_used: 30,
        start_time: 1700000000,
        end_time: 1702592000,
        coding_protocols: ['/v1/messages'],
        coding_model_prefixes: ['claude-sonnet-*'],
        coding_window_5h_quota: 6000000,
        coding_window_week_quota: 22500000,
        coding_window_short_seconds: 18000,
        coding_window_long_seconds: 604800,
        coding_concurrency_limit: 4,
        coding_token_limit: 4,
        coding_rpm_limit: 0,
        coding_version: 'v1',
        window_5h_used: 500000,
        window_week_used: 1000000,
        concurrency_active: 1,
        rpm_used: 0,
        reset_total: 0,
        reset_used: 0,
        reset_remaining: 0,
        last_reset_at: 0,
      },
    })

    expect(
      await screen.findByText('Token Plan is not on sale right now.')
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        'Limits below were captured when the subscription was purchased.'
      )
    ).toBeInTheDocument()
    expect(screen.getByText('Pro')).toBeInTheDocument()
    expect(screen.getByText('Active')).toBeInTheDocument()
    expect(screen.getByTestId('quota-short-9')).toHaveTextContent(
      formatQuota(500000)
    )
    expect(screen.getByTestId('quota-short-9')).toHaveTextContent(
      formatQuota(6000000)
    )
    expect(screen.getByTestId('quota-long-9')).toHaveTextContent(
      formatQuota(1000000)
    )
    expect(screen.getByTestId('quota-long-9')).toHaveTextContent(
      formatQuota(22500000)
    )
    expect(screen.getByTestId('quota-concurrency-9')).toHaveTextContent('1 / 4')

    await user.click(screen.getByRole('button', { name: 'Integration guide' }))
    expect(
      await screen.findByText('Token Plan integration guide')
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Copy Base URL' })
    ).toBeInTheDocument()
    const guideCode = [...document.querySelectorAll('code')].map(
      (element) => element.textContent
    )
    expect(guideCode).toContain(
      `ANTHROPIC_BASE_URL=${window.location.origin}/v1`
    )
    expect(guideCode).toContain(`OPENAI_BASE_URL=${window.location.origin}/v1`)
    expect(guideCode).toContain('/v1/messages')
    expect(guideCode).toContain('/v1/responses')
    expect(guideCode).toContain('/v1/chat/completions')

    await user.click(screen.getByRole('button', { name: 'Plans & renewal' }))
    expect(
      await screen.findByText('No Token Plan plans are on sale yet.')
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Purchase not available yet' })
    ).not.toBeInTheDocument()
  })

  it('formats active quotas in the configured standalone display currency', async () => {
    useSystemConfigStore.getState().setConfig({
      codingPlanCurrency: { mode: 'CNY', rate: 7.3 },
    })
    try {
      renderConsole(makeCatalog({ enabled: false, plans: [] }), {
        enabled: false,
        display_name: 'Token Plan',
        current: {
          user_subscription_id: 9,
          plan_id: 1,
          plan_title: 'Pro',
          status: 'active',
          amount_total: 50000000,
          amount_used: 5000000,
          start_time: 1700000000,
          end_time: 1702592000,
          coding_protocols: ['/v1/messages'],
          coding_model_prefixes: ['claude-sonnet-*'],
          coding_window_5h_quota: 5000000,
          coding_window_week_quota: 20000000,
          coding_window_short_seconds: 18000,
          coding_window_long_seconds: 604800,
          coding_concurrency_limit: 4,
          coding_token_limit: 4,
          coding_rpm_limit: 0,
          coding_version: 'v1',
          window_5h_used: 500000,
          window_week_used: 1000000,
          concurrency_active: 0,
          rpm_used: 0,
          reset_total: 0,
          reset_used: 0,
          reset_remaining: 0,
          last_reset_at: 0,
        },
      })

      expect(await screen.findByText('Pro')).toBeInTheDocument()
      expect(screen.getByTestId('quota-monthly-9')).toHaveTextContent('¥73')
      expect(screen.getByTestId('quota-monthly-9')).toHaveTextContent('¥730')
      expect(screen.getByTestId('quota-short-9')).toHaveTextContent('¥7.3')
      expect(screen.getByTestId('quota-short-9')).toHaveTextContent('¥73')
      expect(screen.getByTestId('quota-long-9')).toHaveTextContent('¥14.6')
      expect(screen.getByTestId('quota-long-9')).toHaveTextContent('¥292')
    } finally {
      useSystemConfigStore.getState().setConfig({
        codingPlanCurrency: { mode: 'inherit' },
      })
    }
  })

  it('shows a retry affordance when the API fails', async () => {
    vi.mocked(getCodingPlanCatalog).mockRejectedValue(new Error('boom'))
    vi.mocked(getCodingPlanStatus).mockResolvedValue(EMPTY_STATUS)
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={client}>
        <CodingPlanConsole />
      </QueryClientProvider>
    )

    expect(
      await screen.findByText('Failed to load coding plan')
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })

  it('renders every active subscription with its own usage and limits', async () => {
    const first = {
      user_subscription_id: 9,
      plan_id: 1,
      plan_title: 'Pro Monthly',
      status: 'active',
      amount_total: 60000000,
      amount_used: 3000000,
      start_time: 1700000000,
      end_time: 1702592000,
      coding_protocols: ['/v1/messages'],
      coding_model_prefixes: ['claude-sonnet-*'],
      coding_window_5h_quota: 6000000,
      coding_window_week_quota: 22500000,
      coding_window_short_seconds: 18000,
      coding_window_long_seconds: 604800,
      coding_concurrency_limit: 4,
      coding_token_limit: 4,
      coding_rpm_limit: 0,
      coding_version: 'v1',
      window_5h_used: 500000,
      window_week_used: 1000000,
      concurrency_active: 1,
      rpm_used: 0,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    const second = {
      ...first,
      user_subscription_id: 12,
      plan_id: 2,
      plan_title: 'Max',
      end_time: 1705184000,
      amount_total: 130000000,
      amount_used: 10000000,
      coding_window_5h_quota: 15000000,
      coding_window_week_quota: 50000000,
      window_5h_used: 2000000,
      window_week_used: 4000000,
      concurrency_active: 2,
      rpm_used: 0,
    }
    renderConsole(makeCatalog(), {
      enabled: true,
      display_name: 'Token Plan',
      current: first,
      subscriptions: [first, second],
    })

    expect(await screen.findByText('Max')).toBeInTheDocument()
    expect(screen.getByText('Pro Monthly')).toBeInTheDocument()
    expect(screen.getByText('Active subscriptions (2)')).toBeInTheDocument()
    expect(screen.getByTestId('quota-short-9')).toHaveTextContent(
      formatQuota(500000)
    )
    expect(screen.getByTestId('quota-short-12')).toHaveTextContent(
      formatQuota(2000000)
    )
    expect(screen.getByTestId('quota-concurrency-9')).toHaveTextContent('1 / 4')
    expect(screen.getByTestId('quota-concurrency-12')).toHaveTextContent(
      '2 / 4'
    )
  })

  it('keeps embedded (full) consoles on the host theme and gives the coding surface its own skin', async () => {
    const first = renderConsole()
    expect(
      await screen.findByText('No active Token Plan subscription')
    ).toBeInTheDocument()
    expect(first.container.querySelector('.cs-plain')).not.toBeNull()
    expect(first.container.querySelector('.cs-surface')).toBeNull()
    first.unmount()

    useSystemConfigStore.getState().setConfig({ surface: 'coding' })
    try {
      const second = renderConsole()
      expect(
        await screen.findByText('No active Token Plan subscription')
      ).toBeInTheDocument()
      expect(
        second.container.querySelector('.cs-surface.cs-console-root')
      ).not.toBeNull()
      expect(second.container.querySelector('.cs-plain')).toBeNull()
    } finally {
      useSystemConfigStore.getState().setConfig({ surface: 'full' })
    }
  })

  it('shows reset credits and spends one to clear window usage', async () => {
    const user = userEvent.setup()
    const subscription = {
      user_subscription_id: 9,
      plan_id: 1,
      plan_title: 'Pro',
      status: 'active',
      amount_total: 120,
      amount_used: 30,
      start_time: 1700000000,
      end_time: 1702592000,
      coding_protocols: ['/v1/messages'],
      coding_model_prefixes: ['claude-sonnet-*'],
      coding_window_5h_quota: 6000000,
      coding_window_week_quota: 22500000,
      coding_window_short_seconds: 3600,
      coding_window_long_seconds: 86400,
      coding_concurrency_limit: 4,
      coding_token_limit: 4,
      coding_rpm_limit: 0,
      coding_version: 'v1',
      window_5h_used: 500000,
      window_week_used: 1000000,
      concurrency_active: 1,
      rpm_used: 0,
      reset_total: 2,
      reset_used: 0,
      reset_remaining: 2,
      last_reset_at: 0,
    }
    vi.mocked(resetCodingPlanSubscription).mockResolvedValue({
      ...subscription,
      window_5h_used: 0,
      window_week_used: 0,
      reset_used: 1,
      reset_remaining: 1,
      last_reset_at: 1700000100,
    })
    renderConsole(makeCatalog(), {
      enabled: true,
      display_name: 'Agent Plan',
      current: subscription,
      subscriptions: [subscription],
    })

    expect(await screen.findByText('Agent Plan')).toBeInTheDocument()
    expect(screen.getByText('Reset credits')).toBeInTheDocument()
    expect(screen.getByText('2 / 2')).toBeInTheDocument()
    expect(screen.getAllByText(/Short window quota/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Long window quota/).length).toBeGreaterThan(0)

    const resetButtons = screen.getAllByRole('button', {
      name: 'Reset window usage',
    })
    await user.click(resetButtons[0])
    const confirmButtons = await screen.findAllByRole('button', {
      name: 'Reset window usage',
    })
    const confirmButton = confirmButtons.at(-1)
    if (!confirmButton) throw new Error('reset confirm button not found')
    await user.click(confirmButton)

    await waitFor(() =>
      expect(resetCodingPlanSubscription).toHaveBeenCalledWith(9)
    )
  })

  it('shows the per-minute rate limit with live usage and in plan cards', async () => {
    const user = userEvent.setup()
    const catalog = makeCatalog()
    catalog.plans = [{ ...catalog.plans[0], coding_rpm_limit: 60 }]
    const current = {
      user_subscription_id: 9,
      plan_id: 1,
      plan_title: 'Pro',
      status: 'active',
      amount_total: 120,
      amount_used: 30,
      start_time: 1700000000,
      end_time: 1702592000,
      coding_protocols: ['/v1/messages'],
      coding_model_prefixes: ['claude-sonnet-*'],
      coding_window_5h_quota: 6000000,
      coding_window_week_quota: 22500000,
      coding_window_short_seconds: 18000,
      coding_window_long_seconds: 604800,
      coding_concurrency_limit: 4,
      coding_token_limit: 4,
      coding_rpm_limit: 60,
      coding_version: 'v1',
      window_5h_used: 500000,
      window_week_used: 1000000,
      concurrency_active: 1,
      rpm_used: 3,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    renderConsole(catalog, {
      enabled: true,
      display_name: 'Token Plan',
      current,
      subscriptions: [current],
    })

    expect(await screen.findByText('Requests per minute')).toBeInTheDocument()
    expect(screen.getByText('3 / 60')).toBeInTheDocument()
    expect(
      screen.getByText(
        'Sliding 60-second window. Requests above the limit return 429.'
      )
    ).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Plans & renewal' }))
    const label = await screen.findByText('Requests per minute')
    expect(label.parentElement).toHaveTextContent('60')
  })
})
