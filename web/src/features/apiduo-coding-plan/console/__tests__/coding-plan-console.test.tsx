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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { formatQuota } from '@/lib/format'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  bindInvite,
  claimInviteQuota,
  getInviteSelf,
  touchInvite,
  getCodingPlanCatalog,
  getCodingPlanStatus,
  getCodingPlanTokens,
  getCodingPlanUsage,
  resetCodingPlanSubscription,
} from '../../api'
import { inviteSelf, inviteReward } from '../../lib/__tests__/invite-fixtures'
import type {
  CodingPlanCatalogPayload,
  CodingPlanCurrentSubscription,
  CodingPlanPublicView,
  CodingPlanStatusPayload,
  CodingPlanUsagePayload,
} from '../../types'
import { CodingPlanConsole } from '../coding-plan-console'
import { makeSubscription } from './group-fixtures'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    getCodingPlanCatalog: vi.fn(),
    getInviteSelf: vi.fn(),
    touchInvite: vi.fn(),
    bindInvite: vi.fn(),
    claimInviteQuota: vi.fn(),
    getCodingPlanStatus: vi.fn(),
    getCodingPlanTokens: vi.fn(),
    getCodingPlanUsage: vi.fn(),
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

const EMPTY_USAGE: CodingPlanUsagePayload = {
  days: 7,
  tz_offset_minutes: 480,
  start_time: 0,
  end_time: 0,
  summary: { requests: 0, prompt_tokens: 0, completion_tokens: 0, consumed: 0 },
  series: [],
  models: [],
  recent: [],
}

const SAMPLE_USAGE: CodingPlanUsagePayload = {
  days: 7,
  tz_offset_minutes: 480,
  start_time: 0,
  end_time: 0,
  summary: {
    requests: 42,
    prompt_tokens: 120000,
    completion_tokens: 30000,
    consumed: 15000,
  },
  series: [
    {
      date: '2026-12-15',
      requests: 12,
      prompt_tokens: 40000,
      completion_tokens: 10000,
      consumed: 5000,
    },
    {
      date: '2026-12-16',
      requests: 30,
      prompt_tokens: 80000,
      completion_tokens: 20000,
      consumed: 10000,
    },
  ],
  models: [
    {
      model: 'claude-sonnet-4-5',
      requests: 30,
      prompt_tokens: 90000,
      completion_tokens: 20000,
      consumed: 10000,
    },
    {
      model: 'gpt-5.4',
      requests: 12,
      prompt_tokens: 30000,
      completion_tokens: 10000,
      consumed: 5000,
    },
  ],
  recent: [
    {
      created_at: 1766000000,
      model: 'claude-sonnet-4-5',
      token_name: 'dev-token',
      prompt_tokens: 2000,
      completion_tokens: 500,
      consumed: 800,
      use_time_ms: 1400,
    },
  ],
}

function renderConsole(
  catalog: CodingPlanCatalogPayload = makeCatalog(),
  status: CodingPlanStatusPayload = EMPTY_STATUS,
  usage: CodingPlanUsagePayload = EMPTY_USAGE
) {
  vi.mocked(getCodingPlanCatalog).mockResolvedValue(catalog)
  vi.mocked(getCodingPlanStatus).mockResolvedValue(status)
  vi.mocked(getCodingPlanTokens).mockResolvedValue([])
  vi.mocked(getCodingPlanUsage).mockResolvedValue(usage)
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
  vi.mocked(getInviteSelf)
    .mockReset()
    .mockResolvedValue({ ...inviteSelf, enabled: false })
  vi.mocked(touchInvite).mockReset()
  vi.mocked(bindInvite).mockReset()
  vi.mocked(claimInviteQuota).mockReset()
  vi.mocked(getCodingPlanCatalog).mockReset()
  vi.mocked(getCodingPlanStatus).mockReset()
  vi.mocked(getCodingPlanTokens).mockReset()
  vi.mocked(getCodingPlanUsage).mockReset()
  vi.mocked(resetCodingPlanSubscription).mockReset()
})

describe('CodingPlanConsole', () => {
  it('waits for touch before offering a permanent binding without holding up checkout', async () => {
    const user = userEvent.setup()
    window.history.replaceState({}, '', '/console?invite=friend')
    let completeTouch!: () => void
    vi.mocked(touchInvite).mockReturnValue(
      new Promise((resolve) => {
        completeTouch = () => resolve({ valid: true })
      })
    )
    const candidate = {
      code: 'FRIEND',
      inviter_name: 'Sam**',
      asset: inviteSelf.asset,
      expires_at: 2000000000,
    }
    vi.mocked(getInviteSelf)
      .mockResolvedValueOnce({ ...inviteSelf, candidate })
      .mockResolvedValue({
        ...inviteSelf,
        linked: true,
        inviter: { name: 'Sam**', bound_at: 1700000000 },
      })
    vi.mocked(bindInvite).mockResolvedValue({
      linked: true,
      inviter_name: 'Sam**',
    })
    renderConsole()
    expect(
      await screen.findByRole('button', { name: 'Subscribe Now' })
    ).toBeEnabled()
    expect(getInviteSelf).not.toHaveBeenCalled()
    expect(touchInvite).toHaveBeenCalledWith('FRIEND')
    expect(location.search).toBe('')
    completeTouch()
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Accept the invitation from Sam**?',
    })
    expect(dialog).toHaveTextContent('You cannot change your inviter later.')
    expect(bindInvite).not.toHaveBeenCalled()
    await user.click(
      within(dialog).getByRole('button', { name: 'Confirm invitation' })
    )
    expect(bindInvite).toHaveBeenCalledWith('FRIEND')
    expect(await screen.findByText('Referred by Sam**')).toBeVisible()
  })

  it('keeps skipped invitations available for manual review across overview visits', async () => {
    const user = userEvent.setup()
    vi.mocked(getInviteSelf).mockResolvedValue({
      ...inviteSelf,
      eligible_to_invite: false,
      candidate: {
        code: 'SKIPME',
        inviter_name: 'Mia**',
        asset: 'coupon',
        expires_at: 2000000000,
      },
    })
    try {
      renderConsole()
      await user.click(
        await screen.findByRole('button', { name: 'Skip for now' })
      )
      await user.click(
        screen.getByRole('button', { name: 'Integration guide' })
      )
      expect(screen.queryByText('Invite & earn')).not.toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: 'Plan overview' }))
      const review = await screen.findByRole('button', {
        name: 'Review invitation',
      })
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
      expect(
        screen.getByRole('button', { name: 'Copy invite link' })
      ).toBeDisabled()
      await user.click(review)
      expect(await screen.findByRole('alertdialog')).toHaveTextContent('Mia**')
      expect(bindInvite).not.toHaveBeenCalled()
    } finally {
      sessionStorage.clear()
    }
  })

  it('only claims unexpired grants and refreshes both the ledger and subscription', async () => {
    vi.mocked(getInviteSelf)
      .mockResolvedValueOnce({
        ...inviteSelf,
        rewards: [
          inviteReward,
          { ...inviteReward, id: 2, asset: 'coupon', status: 'available' },
          {
            ...inviteReward,
            id: 3,
            kind: 'clawback',
            face_fen: -800,
            reason: 'refund',
          },
          { ...inviteReward, id: 4, expires_at: 1 },
        ],
      })
      .mockResolvedValue({
        ...inviteSelf,
        rewards: [{ ...inviteReward, status: 'applied' }],
      })
    vi.mocked(claimInviteQuota).mockResolvedValue({
      applied_count: 1,
      applied_quota: 4000000,
      applied_face_fen: 800,
    })
    renderConsole()
    expect(await screen.findByText('-¥8.00')).toBeVisible()
    expect(screen.getByText('refund')).toBeVisible()
    expect(
      screen.getByText(`${window.location.origin}/coding-plan?invite=TOKEN123`)
    ).toBeVisible()
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Claim credits' }))
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: 'Claim credits' })
      ).not.toBeInTheDocument()
    )
    expect(claimInviteQuota).toHaveBeenCalledTimes(1)
    expect(getCodingPlanStatus).toHaveBeenCalledTimes(2)
  })

  it('keeps the plan shelf usable after a failed invite lookup', async () => {
    vi.mocked(getInviteSelf).mockRejectedValue(new Error('unavailable'))
    renderConsole()
    expect(
      await screen.findByRole('button', { name: 'Subscribe Now' })
    ).toBeEnabled()
    expect(screen.queryByText('Invite & earn')).not.toBeInTheDocument()
  })

  it('shows plans on sale with an enabled checkout button when no subscription is active', async () => {
    renderConsole()

    expect(await screen.findByText('For full-time coding')).toBeInTheDocument()
    expect(
      screen.getByText('No active Token Plan subscription')
    ).toBeInTheDocument()
    expect(screen.getByText('claude-sonnet-*')).toBeInTheDocument()
    expect(screen.queryAllByText('/v1/responses')).toHaveLength(0)
    expect(screen.queryByText('Token limit')).not.toBeInTheDocument()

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

    const nav = screen.getByRole('navigation', { name: 'Console' })
    expect(
      within(nav)
        .getAllByRole('button')
        .map((button) => button.textContent)
    ).toEqual([
      'Plan overview',
      'Usage',
      'Team',
      'API tokens',
      'Integration guide',
      'Plans & renewal',
    ])
    await user.click(within(nav).getByRole('button', { name: 'Usage' }))
    expect(window.location.search).toBe('?tab=usage')
    expect(
      screen.getByText('No active Token Plan subscription')
    ).toBeInTheDocument()
    await user.click(within(nav).getByRole('button', { name: 'Team' }))
    expect(window.location.search).toBe('?tab=team')
    expect(
      screen.getByRole('button', { name: 'View plans & renewal' })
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
      // 支付成功回跳自动切到概览展示新订阅：清理 pay 并去掉 tab 参数。
      expect(screen.getByText('For full-time coding')).toBeInTheDocument()
      expect(window.location.search).toBe('')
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
    // 单份订阅保持原样：不套区分分组，也不显示序号胶囊；但仍标明订阅编号以便与令牌绑定对应。
    expect(screen.getByTestId('subscription-9')).not.toHaveClass(
      'cs-sub--grouped'
    )
    expect(screen.queryByText('Subscription 1')).not.toBeInTheDocument()
    expect(screen.getByText('Subscription #9')).toBeInTheDocument()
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

  it('keeps monthly usage visible while gate metrics and release estimates are unavailable', async () => {
    const current = makeSubscription({
      gate_available: false,
      end_time: 4102444800,
      amount_total: 5000000,
      amount_used: 1000000,
      coding_rpm_limit: 60,
      window_5h_release_at: 4102444700,
      window_week_reset_at: 4102444800,
    })
    renderConsole(makeCatalog(), {
      enabled: true,
      display_name: 'Token Plan',
      current,
    })
    const monthly = await screen.findByTestId('quota-monthly-9')
    expect(monthly).toHaveTextContent(formatQuota(1000000))
    expect(monthly).toHaveTextContent(formatQuota(5000000))
    expect(within(monthly).getByRole('progressbar')).toHaveAttribute(
      'aria-valuenow',
      '20'
    )
    expect(screen.getByText('Gate status unavailable')).toBeVisible()
    for (const metric of ['short', 'long', 'concurrency', 'rpm']) {
      const card = screen.getByTestId(`quota-${metric}-9`)
      expect(card).toHaveTextContent('Temporarily unavailable')
      expect(card).not.toHaveTextContent(
        /0%|0 \/|Remaining|Rolling window|Releases/
      )
      expect(within(card).queryByRole('progressbar')).toBeNull()
    }
  })

  it('explains slot release only while active requests exceed the limit', async () => {
    const current: CodingPlanCurrentSubscription = {
      user_subscription_id: 9,
      plan_id: 1,
      plan_title: 'Pro',
      status: 'active',
      amount_total: 120,
      amount_used: 0,
      start_time: 1700000000,
      end_time: 4102444800,
      coding_protocols: ['/v1/messages'],
      coding_model_prefixes: ['claude-sonnet-*'],
      coding_window_5h_quota: 12,
      coding_window_week_quota: 45,
      coding_window_short_seconds: 18000,
      coding_window_long_seconds: 604800,
      coding_concurrency_limit: 1,
      coding_token_limit: 4,
      coding_rpm_limit: 0,
      coding_version: 'v1',
      window_5h_used: 0,
      window_week_used: 0,
      concurrency_active: 2,
      rpm_used: 0,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    renderConsole(makeCatalog(), {
      enabled: true,
      display_name: 'Token Plan',
      current,
      subscriptions: [
        current,
        { ...current, user_subscription_id: 12, concurrency_active: 1 },
      ],
    })
    const note = 'In-flight requests release their slots as they finish.'
    const card = await screen.findByTestId('quota-concurrency-9')
    expect(card).toHaveTextContent('2 / 1')
    expect(card).toHaveTextContent(note)
    expect(screen.getByTestId('quota-concurrency-12')).not.toHaveTextContent(
      note
    )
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
    expect(screen.getByTestId('subscription-9')).toHaveClass('cs-sub--grouped')
    expect(screen.getByTestId('subscription-12')).toHaveClass('cs-sub--grouped')
    expect(screen.getByText('Subscription 1')).toBeInTheDocument()
    expect(screen.getByText('Subscription 2')).toBeInTheDocument()
    expect(screen.getByText('Subscription #9')).toBeInTheDocument()
    expect(screen.getByText('Subscription #12')).toBeInTheDocument()
    expect(
      screen
        .getByTestId('subscription-9')
        .style.getPropertyValue('--cs-sub-accent')
    ).toBe('#0a84ff')
    expect(
      screen
        .getByTestId('subscription-12')
        .style.getPropertyValue('--cs-sub-accent')
    ).toBe('#bf5af2')
    expect(
      screen.getByText(/Bind each token to one subscription/)
    ).toBeInTheDocument()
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

  it('leads each quota card with the remaining amount and shows window recovery countdown', async () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const current = {
      user_subscription_id: 9,
      plan_id: 1,
      plan_title: 'Pro',
      status: 'active',
      amount_total: 120,
      amount_used: 30,
      start_time: nowSec - 86400,
      end_time: nowSec + 10 * 86400,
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
      window_5h_release_at: nowSec + 3600 * 2,
      window_5h_reset_at: nowSec + 3600 * 4,
      window_week_release_at: nowSec + 86400 * 3,
      window_week_reset_at: nowSec + 86400 * 5,
      concurrency_active: 1,
      rpm_used: 0,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    renderConsole(makeCatalog(), {
      enabled: true,
      display_name: 'Token Plan',
      current,
      subscriptions: [current],
    })

    expect(await screen.findByText('Pro')).toBeInTheDocument()
    expect(screen.getByTestId('quota-monthly-9')).toHaveTextContent(/Remaining/)
    // 剩余额度（120-30）作为主数字展示，已用仍可见。
    expect(screen.getByTestId('quota-monthly-9')).toHaveTextContent(
      formatQuota(90)
    )
    expect(screen.getByTestId('quota-monthly-9')).toHaveTextContent(
      formatQuota(30)
    )
    expect(screen.getByTestId('quota-monthly-9')).toHaveTextContent(
      '10 days left'
    )
    expect(screen.getByTestId('quota-short-9')).toHaveTextContent(
      'Starts recovering in 2h'
    )
    expect(screen.getByTestId('quota-long-9')).toHaveTextContent(
      'Starts recovering in 3d'
    )
  })

  it('renders the usage insights panel with summary, models and recent requests', async () => {
    const user = userEvent.setup()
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
      coding_rpm_limit: 0,
      coding_version: 'v1',
      window_5h_used: 0,
      window_week_used: 0,
      concurrency_active: 0,
      rpm_used: 0,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    renderConsole(
      makeCatalog(),
      {
        enabled: true,
        display_name: 'Token Plan',
        current,
        subscriptions: [current],
      },
      SAMPLE_USAGE
    )

    const panel = await screen.findByTestId('coding-plan-usage')
    expect(await screen.findByText('Usage insights')).toBeInTheDocument()
    expect(panel).toHaveTextContent('claude-sonnet-4-5')
    expect(panel).toHaveTextContent('gpt-5.4')
    expect(panel).toHaveTextContent('dev-token')
    expect(panel).toHaveTextContent('42')
    expect(panel).toHaveTextContent(/1\.4 s/)
    expect(screen.getByText('Recent requests')).toBeInTheDocument()
    expect(screen.getByText('Daily trend')).toBeInTheDocument()
    expect(
      screen.getByRole('img', { name: 'Daily usage chart' })
    ).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Tokens' }))
    expect(panel.querySelector('.cs-chart-bar--tokens')).not.toBeNull()
  })

  it('keeps the quota cards visible when the usage request fails and retries inline', async () => {
    const user = userEvent.setup()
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
      coding_rpm_limit: 0,
      coding_version: 'v1',
      window_5h_used: 0,
      window_week_used: 0,
      concurrency_active: 0,
      rpm_used: 0,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    vi.mocked(getCodingPlanUsage).mockRejectedValueOnce(new Error('boom'))
    renderConsole(makeCatalog(), {
      enabled: true,
      display_name: 'Token Plan',
      current,
      subscriptions: [current],
    })

    expect(await screen.findByText('Unable to load usage')).toBeInTheDocument()
    // 额度卡与状态条不受用量面板失败影响。
    expect(screen.getByTestId('quota-monthly-9')).toBeInTheDocument()

    vi.mocked(getCodingPlanUsage).mockResolvedValue(SAMPLE_USAGE)
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Daily trend')).toBeInTheDocument()
  })

  it('shows the product showcase and opens the guide from the overview empty state', async () => {
    const user = userEvent.setup()
    renderConsole()
    expect(
      await screen.findByText('No active Token Plan subscription')
    ).toBeInTheDocument()
    expect(screen.getByText('How it works')).toBeInTheDocument()
    expect(screen.getByText('Rolling quota windows')).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: 'View integration guide' })
    )
    expect(
      await screen.findByText('Token Plan integration guide')
    ).toBeInTheDocument()
    expect(window.location.search).toBe('?tab=guide')
  })

  it('marks the current plan and labels higher tiers as upgrades on the plans tab', async () => {
    const user = userEvent.setup()
    const lite = {
      ...makeCatalog().plans[0],
      id: 4,
      title: 'Lite',
      price_amount: 39,
    }
    const pro = {
      ...makeCatalog().plans[0],
      id: 7,
      title: 'Pro',
      subtitle: 'Max tier',
      price_amount: 312,
      sort_order: 10,
    }
    const current: CodingPlanCurrentSubscription = {
      user_subscription_id: 9,
      plan_id: lite.id,
      plan_title: 'Lite',
      status: 'active',
      amount_total: lite.total_amount,
      amount_used: 0,
      start_time: 1700000000,
      end_time: 1702592000,
      coding_protocols: lite.coding_protocols,
      coding_model_prefixes: lite.coding_model_prefixes,
      coding_window_5h_quota: lite.coding_window_5h_quota,
      coding_window_week_quota: lite.coding_window_week_quota,
      coding_window_short_seconds: lite.coding_window_short_seconds,
      coding_window_long_seconds: lite.coding_window_long_seconds,
      coding_concurrency_limit: lite.coding_concurrency_limit,
      coding_token_limit: lite.coding_token_limit,
      coding_rpm_limit: 0,
      coding_version: 'v1',
      window_5h_used: 0,
      window_week_used: 0,
      concurrency_active: 0,
      rpm_used: 0,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    renderConsole(
      makeCatalog({ plans: [lite, pro] }),
      {
        enabled: true,
        display_name: 'Token Plan',
        current,
        subscriptions: [current],
      },
      {
        ...EMPTY_USAGE,
        summary: {
          requests: 1,
          prompt_tokens: 1,
          completion_tokens: 1,
          consumed: 1,
        },
      }
    )

    await screen.findByText('Lite')
    await user.click(screen.getByRole('button', { name: 'Plans & renewal' }))

    // 当前档位：当前套餐徽标 + 续费按钮；更高档位：升级文案。
    expect(await screen.findByText('Current plan')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Renew' })).toBeInTheDocument()
    const upgradeButton = screen.getByRole('button', {
      name: 'Upgrade to Pro',
    })
    expect(upgradeButton).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Subscribe Now' })
    ).not.toBeInTheDocument()

    // 点升级弹出购买弹层，明示两条订阅并存、旧订阅保留至到期。
    await user.click(upgradeButton)
    expect(
      await screen.findByText(/New subscription starts immediately/)
    ).toHaveTextContent(/Lite/)
  })

  it('shows no 5-hour limit for tiers whose short window covers the long window', async () => {
    const user = userEvent.setup()
    const maxPlan = {
      ...makeCatalog().plans[0],
      id: 8,
      title: 'Max',
      subtitle: 'For teams',
      total_amount: 450000000,
      coding_window_5h_quota: 450000000,
      coding_window_week_quota: 450000000,
    }
    const current: CodingPlanCurrentSubscription = {
      user_subscription_id: 12,
      plan_id: maxPlan.id,
      plan_title: 'Max',
      status: 'active',
      amount_total: maxPlan.total_amount,
      amount_used: 1000,
      start_time: 1700000000,
      end_time: 1702592000,
      coding_protocols: maxPlan.coding_protocols,
      coding_model_prefixes: maxPlan.coding_model_prefixes,
      coding_window_5h_quota: maxPlan.coding_window_5h_quota,
      coding_window_week_quota: maxPlan.coding_window_week_quota,
      coding_window_short_seconds: maxPlan.coding_window_short_seconds,
      coding_window_long_seconds: maxPlan.coding_window_long_seconds,
      coding_concurrency_limit: maxPlan.coding_concurrency_limit,
      coding_token_limit: maxPlan.coding_token_limit,
      coding_rpm_limit: 0,
      coding_version: 'v1',
      window_5h_used: 0,
      window_week_used: 1000,
      concurrency_active: 0,
      rpm_used: 0,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    renderConsole(makeCatalog({ plans: [maxPlan] }), {
      enabled: true,
      display_name: 'Token Plan',
      current,
      subscriptions: [current],
    })

    // 概览：短窗口卡只给结论，不显示剩余/已用进度。
    const shortCard = await screen.findByTestId('quota-short-12')
    expect(shortCard).toHaveTextContent('No 5-hour limit')
    expect(shortCard).toHaveTextContent(
      'Limited by the long window and monthly quotas only'
    )
    expect(shortCard).not.toHaveTextContent('Remaining')

    // 套餐卡：短窗口行显示「无 5 小时限制」而不是额度数字。
    await user.click(screen.getByRole('button', { name: 'Plans & renewal' }))
    expect(
      (await screen.findAllByText('No 5-hour limit')).length
    ).toBeGreaterThanOrEqual(1)
    expect(screen.queryByText(/^Short window quota \(/)).not.toBeInTheDocument()
  })

  it('merges a first-month promo SKU into its base plan and buys the promo plan', async () => {
    const user = userEvent.setup()
    const shared = {
      ...makeCatalog().plans[0],
      total_amount: 110000000,
      coding_window_5h_quota: 11000000,
      coding_window_week_quota: 110000000,
      coding_reset_limit: 1,
    }
    const base = {
      ...shared,
      id: 10,
      title: 'Standard 10x',
      subtitle: '效率升级',
      price_amount: 100,
      sort_order: 30,
    }
    const promo = {
      ...shared,
      id: 11,
      title: 'Standard 10x 首月特价',
      subtitle: '新客专享 · 首月 ¥59 享 ¥220 额度',
      price_amount: 59,
      sort_order: 25,
    }
    renderConsole(makeCatalog({ plans: [base, promo] }))

    await screen.findByText('No active Token Plan subscription')
    await user.click(screen.getByRole('button', { name: 'Plans & renewal' }))
    expect(await screen.findByText('First-month offer')).toBeInTheDocument()
    expect(screen.queryByText('Standard 10x 首月特价')).not.toBeInTheDocument()
    expect(screen.getByText('$59')).toBeInTheDocument()
    expect(screen.getByText('$100')).toBeInTheDocument()

    // 点击订阅时用促销 SKU 下单：弹窗显示促销套餐名与 ¥59。
    await user.click(screen.getByRole('button', { name: 'Subscribe Now' }))
    expect(await screen.findByText('Purchase Token Plan')).toBeInTheDocument()
    expect(screen.getAllByText('Standard 10x 首月特价').length).toBeGreaterThan(
      0
    )
    expect(screen.getAllByText('$59').length).toBeGreaterThanOrEqual(2)
  })

  it('marks the merged tier as the current plan when the active subscription is its promo SKU', async () => {
    const user = userEvent.setup()
    const shared = {
      ...makeCatalog().plans[0],
      total_amount: 110000000,
      coding_window_5h_quota: 11000000,
      coding_window_week_quota: 110000000,
      coding_reset_limit: 1,
    }
    const base: CodingPlanPublicView = {
      ...shared,
      id: 10,
      title: 'Standard 10x',
      subtitle: '效率升级',
      price_amount: 100,
      sort_order: 30,
    }
    // 首月特价已购满：卡上回到原价，但当前订阅仍是这档的首月特价 SKU。
    const promo: CodingPlanPublicView = {
      ...shared,
      id: 11,
      title: 'Standard 10x 首月特价',
      subtitle: '新客专享 · 首月 ¥59 享 ¥220 额度',
      price_amount: 59,
      sort_order: 25,
      max_purchase_per_user: 1,
      purchased_count: 1,
    }
    const current: CodingPlanCurrentSubscription = {
      user_subscription_id: 14,
      plan_id: promo.id,
      plan_title: promo.title,
      status: 'active',
      amount_total: promo.total_amount,
      amount_used: 0,
      start_time: 1700000000,
      end_time: 1702592000,
      coding_protocols: promo.coding_protocols,
      coding_model_prefixes: promo.coding_model_prefixes,
      coding_window_5h_quota: promo.coding_window_5h_quota,
      coding_window_week_quota: promo.coding_window_week_quota,
      coding_window_short_seconds: promo.coding_window_short_seconds,
      coding_window_long_seconds: promo.coding_window_long_seconds,
      coding_concurrency_limit: promo.coding_concurrency_limit,
      coding_token_limit: promo.coding_token_limit,
      coding_rpm_limit: 0,
      coding_version: 'v1',
      window_5h_used: 0,
      window_week_used: 0,
      concurrency_active: 0,
      rpm_used: 0,
      reset_total: 0,
      reset_used: 0,
      reset_remaining: 0,
      last_reset_at: 0,
    }
    renderConsole(
      makeCatalog({ plans: [base, promo] }),
      {
        enabled: true,
        display_name: 'Token Plan',
        current,
        subscriptions: [current],
      },
      EMPTY_USAGE
    )

    await screen.findByText('Standard 10x 首月特价')
    await user.click(screen.getByRole('button', { name: 'Plans & renewal' }))

    expect(await screen.findByText('Current plan')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Renew' })).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Upgrade to Standard 10x' })
    ).not.toBeInTheDocument()
    expect(screen.getByText('$100')).toBeInTheDocument()
  })

  it('puts Lite/Pro/Max/Ultra in the first row, then first-month promo, with Team as a shared-pack banner', async () => {
    const user = userEvent.setup()
    const base = makeCatalog().plans[0]
    const make = (overrides: Partial<CodingPlanPublicView>) => ({
      ...base,
      ...overrides,
    })
    const lite = make({
      id: 4,
      title: 'Lite',
      price_amount: 9.9,
      total_amount: 10000000,
      sort_order: 40,
    })
    const promo = make({
      id: 11,
      title: 'Starter 首月特价',
      subtitle: '新客专享',
      price_amount: 59,
      total_amount: 110000000,
      coding_window_5h_quota: 11000000,
      coding_window_week_quota: 110000000,
      sort_order: 25,
    })
    const pro = make({
      id: 7,
      title: 'Pro',
      price_amount: 160,
      total_amount: 200000000,
      sort_order: 20,
    })
    const max = make({
      id: 8,
      title: 'Max',
      price_amount: 500,
      total_amount: 1000000000,
      sort_order: 10,
    })
    const ultra = make({
      id: 15,
      title: 'Ultra',
      price_amount: 2000,
      total_amount: 7500000000,
      sort_order: 0,
    })
    const team = make({
      id: 9,
      title: 'Team',
      coding_team_seats: 4,
      coding_seat_token_limit: 3,
      subtitle: '团队旗舰 · 超大共享额度池与多成员并行开发',
      price_amount: 1000,
      total_amount: 2500000000,
      coding_concurrency_limit: 32,
      sort_order: 5,
    })
    const { container } = renderConsole(
      makeCatalog({ plans: [lite, promo, pro, max, ultra, team] })
    )

    await screen.findByText('No active Token Plan subscription')
    await user.click(screen.getByRole('button', { name: 'Plans & renewal' }))

    const grid = await waitFor(() => {
      const node = container.querySelector('.cs-plan-grid')
      if (!node) throw new Error('grid not rendered')
      return node as HTMLElement
    })
    const cards = [...grid.children]
    expect(cards).toHaveLength(6)
    expect(
      cards
        .slice(0, 4)
        .map((card) => card.querySelector('.cs-plan-name')?.textContent)
    ).toEqual(['Lite', 'Pro', 'Max', 'Ultra'])
    expect(cards[4].querySelector('.cs-plan-name')?.textContent).toBe(
      'Starter 首月特价'
    )
    expect(
      within(cards[4] as HTMLElement).getByText('First-month offer')
    ).toBeInTheDocument()

    const banner = cards[5] as HTMLElement
    expect(banner).toHaveClass('cs-team')
    expect(
      within(banner).getByRole('heading', { name: 'Team Shared Pack' })
    ).toBeInTheDocument()
    for (const feature of [
      'Shared quota pool',
      'Key groups',
      'Usage by group',
      'One-click revoke',
      'Group keys by member, project or service—three keys per group.',
      'Archive a group to revoke all of its keys at once.',
    ]) {
      expect(within(banner).getByText(feature)).toBeInTheDocument()
    }
    await user.click(
      within(banner).getByRole('button', { name: 'Subscribe Now' })
    )
    expect(await screen.findByText('Purchase Token Plan')).toBeInTheDocument()
  })

  it('shows the derived quota multiplier and savings badge on plan cards', async () => {
    const user = userEvent.setup()
    const team = {
      ...makeCatalog().plans[0],
      id: 9,
      title: 'TeamPlus',
      price_amount: 1000,
      total_amount: 2500000000,
    }
    renderConsole(makeCatalog({ plans: [team] }))

    await screen.findByText('No active Token Plan subscription')
    await user.click(screen.getByRole('button', { name: 'Plans & renewal' }))
    expect(await screen.findByText('×500')).toBeInTheDocument()
    expect(screen.getByText('Save 80%')).toBeInTheDocument()
    expect(screen.getByText('Shared by the team')).toBeVisible()
    expect(screen.queryByText('One-click revoke')).toBeNull()
  })
})
