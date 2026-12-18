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

import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { useSystemConfigStore } from '@/stores/system-config-store'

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

vi.mock('@/lib/copy-to-clipboard', () => ({
  copyToClipboard: vi.fn(),
}))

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
  vi.mocked(copyToClipboard).mockReset()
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

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    await user.type(await screen.findByLabelText('Token name'), 'Laptop')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))

    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'Laptop',
        subscription_id: 9,
      })
    )
    expect(
      await screen.findByTestId('coding-plan-token-plaintext')
    ).toHaveTextContent('sk-coding-plaintext-value')
  })

  it('keeps token creation to a single name field without protocol choices', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    vi.mocked(createCodingPlanToken).mockResolvedValue(makeToken())
    renderCard(makeSubscription())

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    expect(
      screen.queryByRole('checkbox')
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Allowed protocols')).not.toBeInTheDocument()

    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 9,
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
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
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
    expect(
      screen.getByText('Active', { selector: 'span.cs-status' })
    ).toBeInTheDocument()
    expect(
      screen.getByText('Revoked', { selector: 'span.cs-status' })
    ).toBeInTheDocument()
    // 已吊销的令牌没有操作按钮，只剩活跃那条有。
    expect(screen.getAllByRole('button', { name: 'Suspend' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Edit' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Open menu' })).toHaveLength(1)

    await user.click(screen.getByRole('button', { name: 'Suspend' }))
    await waitFor(() =>
      expect(updateCodingPlanToken).toHaveBeenCalledWith(7, {
        status: 'suspended',
      })
    )

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(
      await screen.findByRole('menuitem', { name: 'Revoke token' })
    )
    const confirmButton = await screen.findByRole('button', {
      name: 'Revoke',
    })
    await user.click(confirmButton)
    await waitFor(() => expect(revokeCodingPlanToken).toHaveBeenCalledWith(7))
  })

  it('filters tokens by keyword and status, then clears filters', async () => {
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
    renderCard(makeSubscription())

    expect(await screen.findByText('sk-coding-abcdef…')).toBeInTheDocument()
    const search = screen.getByRole('textbox', { name: 'Search tokens' })
    await user.type(search, 'zzzz')
    expect(screen.queryByText('sk-coding-abcdef…')).not.toBeInTheDocument()
    expect(screen.getByText('sk-coding-zzzzzz…')).toBeInTheDocument()

    await user.clear(search)
    await user.selectOptions(screen.getByLabelText('Status'), 'active')
    expect(screen.getByText('sk-coding-abcdef…')).toBeInTheDocument()
    expect(screen.queryByText('sk-coding-zzzzzz…')).not.toBeInTheDocument()

    await user.selectOptions(screen.getByLabelText('Status'), 'suspended')
    expect(screen.getByText('No tokens match')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(await screen.findByText('sk-coding-zzzzzz…')).toBeInTheDocument()
  })

  it('copies the token prefix and shows the one-time visibility note', async () => {
    const user = userEvent.setup()
    vi.mocked(copyToClipboard).mockResolvedValue(true)
    vi.mocked(getCodingPlanTokens).mockResolvedValue([makeToken()])
    renderCard(makeSubscription())

    await user.click(
      await screen.findByRole('button', { name: 'Copy prefix' })
    )
    await waitFor(() =>
      expect(copyToClipboard).toHaveBeenCalledWith('sk-coding-abcdef')
    )
    await user.click(
      screen.getByRole('button', {
        name: 'Token prefix: sk-coding-abcdef',
      })
    )
    expect(
      await screen.findByText(
        'The full token is shown only once at creation and cannot be retrieved again.'
      )
    ).toBeInTheDocument()
  })

  it('edits a token name and sends the expiry alongside it', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([makeToken()])
    vi.mocked(updateCodingPlanToken).mockResolvedValue(
      makeToken({ name: 'Desktop' })
    )
    renderCard(makeSubscription())

    await user.click(await screen.findByRole('button', { name: 'Edit' }))
    expect(await screen.findByText('Edit token')).toBeInTheDocument()
    const nameInput = screen.getByLabelText('Token name')
    await user.clear(nameInput)
    await user.type(nameInput, 'Desktop')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(updateCodingPlanToken).toHaveBeenCalledWith(7, {
        name: 'Desktop',
        expires_at: 0,
      })
    )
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

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    const picker = await screen.findByLabelText('Subscription')
    await user.selectOptions(picker, '12')
    expect(
      screen.getByRole('option', { name: 'Max · #12' })
    ).toBeInTheDocument()

    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 12,
      })
    )
  })

  it('themes the create dialog per surface (portal inherits nothing)', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    const first = renderCard(makeSubscription())

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    const plainDialog = document.querySelector('[data-slot="dialog-content"]')
    expect(plainDialog).not.toBeNull()
    expect(plainDialog?.className).not.toContain('cs-surface')
    first.unmount()

    useSystemConfigStore.getState().setConfig({ surface: 'coding' })
    try {
      renderCard(makeSubscription())
      await user.click(
        await screen.findByRole('button', { name: 'Create token' })
      )
      const neonDialog = document.querySelector(
        '[data-slot="dialog-content"]'
      )
      expect(neonDialog?.className).toContain('cs-surface')
    } finally {
      useSystemConfigStore.getState().setConfig({ surface: 'full' })
    }
  })

})
