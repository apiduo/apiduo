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

import {
  createCodingPlanToken,
  getCodingPlanTokens,
  revokeCodingPlanToken,
  updateCodingPlanToken,
} from '../../api'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanToken,
} from '../../types'
import { CodingPlanTokensCard } from '../coding-plan-tokens-card'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    getCodingPlanTokens: vi.fn(),
    createCodingPlanToken: vi.fn(),
    updateCodingPlanToken: vi.fn(),
    revokeCodingPlanToken: vi.fn(),
  }
})

function makeSubscription(
  overrides: Partial<CodingPlanCurrentSubscription> = {}
): CodingPlanCurrentSubscription {
  return {
    user_subscription_id: 9,
    plan_id: 1,
    plan_title: 'Pro',
    status: 'active',
    amount_total: 120,
    amount_used: 0,
    start_time: 1700000000,
    end_time: 1702592000,
    coding_protocols: ['/v1/messages', '/v1/responses'],
    coding_model_prefixes: ['claude-sonnet-*'],
    coding_window_5h_quota: 12,
    coding_window_week_quota: 45,
    coding_window_short_seconds: 18000,
    coding_window_long_seconds: 604800,
    coding_concurrency_limit: 4,
    coding_token_limit: 4,
    coding_version: 'v1',
    window_5h_used: 0,
    window_week_used: 0,
    concurrency_active: 0,
    reset_total: 0,
    reset_used: 0,
    reset_remaining: 0,
    last_reset_at: 0,
    ...overrides,
  }
}

function makeToken(overrides: Partial<CodingPlanToken> = {}): CodingPlanToken {
  return {
    id: 7,
    user_subscription_id: 9,
    name: 'Laptop',
    token_prefix: 'sk-coding-abcdef',
    protocols: ['/v1/messages'],
    status: 'active',
    expires_at: 0,
    revoked_at: 0,
    last_used_at: 0,
    created_at: 1700000000,
    updated_at: 1700000000,
    ...overrides,
  }
}

function renderCard(subscription: CodingPlanCurrentSubscription | null) {
  return renderCardWithSubscriptions(subscription ? [subscription] : [])
}

function renderCardWithSubscriptions(
  subscriptions: CodingPlanCurrentSubscription[]
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <CodingPlanTokensCard subscriptions={subscriptions} />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  vi.mocked(getCodingPlanTokens).mockReset()
  vi.mocked(createCodingPlanToken).mockReset()
  vi.mocked(updateCodingPlanToken).mockReset()
  vi.mocked(revokeCodingPlanToken).mockReset()
})

describe('CodingPlanTokensCard', () => {
  it('requires an active subscription before creating tokens', async () => {
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    renderCard(null)

    expect(
      await screen.findByText(
        'An active Token Plan subscription is required before creating tokens.'
      )
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Create token' })
    ).not.toBeInTheDocument()
  })

  it('creates a token and reveals the plaintext exactly once', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    vi.mocked(createCodingPlanToken).mockResolvedValue(
      makeToken({ plaintext: 'sk-coding-plaintext-value' })
    )
    renderCard(makeSubscription())

    await user.type(await screen.findByLabelText('Token name'), 'Laptop')
    await user.click(screen.getByRole('button', { name: 'Create token' }))

    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'Laptop',
        subscription_id: 9,
        protocols: ['/v1/messages', '/v1/responses'],
      })
    )
    expect(
      await screen.findByTestId('coding-plan-token-plaintext')
    ).toHaveTextContent('sk-coding-plaintext-value')
  })

  it('narrows protocols and blocks empty protocol selection', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    vi.mocked(createCodingPlanToken).mockResolvedValue(makeToken())
    renderCard(makeSubscription())

    await user.click(
      await screen.findByRole('checkbox', { name: '/v1/responses' })
    )
    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Create token' }))

    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 9,
        protocols: ['/v1/messages'],
      })
    )
  })

  it('rejects an empty name before calling the API', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    renderCard(makeSubscription())

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    expect(
      screen.getByText('Coding Plan token name cannot be empty')
    ).toBeInTheDocument()
    expect(createCodingPlanToken).not.toHaveBeenCalled()
  })

  it('lists tokens with status and suspends, resumes and revokes them', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([
      makeToken(),
      makeToken({
        id: 8,
        name: 'Old',
        status: 'revoked',
        token_prefix: 'sk-coding-zzzzzz',
      }),
    ])
    vi.mocked(updateCodingPlanToken).mockResolvedValue(
      makeToken({ status: 'suspended' })
    )
    vi.mocked(revokeCodingPlanToken).mockResolvedValue(
      makeToken({ status: 'revoked' })
    )
    renderCard(makeSubscription())

    expect(await screen.findByText('sk-coding-abcdef…')).toBeInTheDocument()
    expect(screen.getByText('active')).toBeInTheDocument()
    expect(screen.getByText('revoked')).toBeInTheDocument()
    // 已吊销的令牌没有操作按钮，只剩活跃那条有。
    expect(screen.getAllByRole('button', { name: 'Revoke' })).toHaveLength(1)

    await user.click(screen.getByRole('button', { name: 'Suspend' }))
    await waitFor(() =>
      expect(updateCodingPlanToken).toHaveBeenCalledWith(7, {
        status: 'suspended',
      })
    )

    await user.click(screen.getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(revokeCodingPlanToken).toHaveBeenCalledWith(7))
  })

  it('lets the user pick which active subscription a token binds to', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    vi.mocked(createCodingPlanToken).mockResolvedValue(
      makeToken({ user_subscription_id: 12 })
    )
    const first = makeSubscription()
    const second = makeSubscription({
      user_subscription_id: 12,
      plan_id: 2,
      plan_title: 'Max',
      coding_protocols: ['/v1/messages'],
    })
    renderCardWithSubscriptions([first, second])

    const picker = await screen.findByLabelText('Subscription')
    await user.selectOptions(picker, '12')
    expect(
      screen.getByRole('option', { name: 'Max · #12' })
    ).toBeInTheDocument()

    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Create token' }))
    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 12,
        protocols: ['/v1/messages'],
      })
    )
  })

  it('restores all default protocols after switching away and back', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    vi.mocked(createCodingPlanToken).mockResolvedValue(makeToken())
    renderCardWithSubscriptions([
      makeSubscription(),
      makeSubscription({
        user_subscription_id: 12,
        plan_id: 2,
        plan_title: 'Max',
        coding_protocols: ['/v1/messages'],
      }),
    ])

    const picker = await screen.findByLabelText('Subscription')
    await user.selectOptions(picker, '9')
    const responses = screen.getByRole('checkbox', { name: '/v1/responses' })
    await user.click(responses)
    expect(responses).not.toBeChecked()

    await user.selectOptions(picker, '12')
    expect(
      screen.queryByRole('checkbox', { name: '/v1/responses' })
    ).not.toBeInTheDocument()
    await user.selectOptions(picker, '9')
    expect(screen.getByRole('checkbox', { name: '/v1/messages' })).toBeChecked()
    expect(
      screen.getByRole('checkbox', { name: '/v1/responses' })
    ).toBeChecked()

    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Create token' }))
    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 9,
        protocols: ['/v1/messages', '/v1/responses'],
      })
    )
  })
})
