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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  CODING_PLAN_ADMIN_QUERY_KEY,
  getInviteAdminSettings,
  getInviteAdminRewards,
  updateInviteAdminSettings,
  voidInviteReward,
  createCodingPlanDraft,
  deleteCodingPlan,
  getCodingPlanAdminConfig,
  getCodingPlanReadiness,
  updateCodingPlanAdmin,
  updateCodingPlanSettings,
} from '../../api'
import { inviteConfig, inviteReward } from '../../lib/__tests__/invite-fixtures'
import type {
  CodingPlanAdminPayload,
  CodingPlanSettingsPayload,
  CodingPlanView,
  CodingPlanInviteAdminSettings,
} from '../../types'
import { CodingPlanSettingsSection } from '../coding-plan-settings-section'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    createCodingPlanDraft: vi.fn(),
    deleteCodingPlan: vi.fn(),
    getCodingPlanAdminConfig: vi.fn(),
    getInviteAdminSettings: vi.fn(),
    getInviteAdminRewards: vi.fn(),
    updateInviteAdminSettings: vi.fn(),
    voidInviteReward: vi.fn(),
    getCodingPlanReadiness: vi.fn(),
    updateCodingPlanAdmin: vi.fn(),
    updateCodingPlanSettings: vi.fn(),
  }
})

function makePlan(overrides: Partial<CodingPlanView> = {}): CodingPlanView {
  return {
    id: 1,
    title: 'Pro',
    subtitle: '',
    price_amount: 99,
    currency: 'USD',
    total_amount: 60000000,
    enabled: true,
    sort_order: 0,
    coding_enabled: true,
    coding_protocols: ['/v1/messages', '/v1/responses'],
    coding_model_prefixes: ['claude-sonnet-*', 'codex*'],
    coding_window_5h_quota: 6000000,
    coding_window_week_quota: 22500000,
    coding_window_short_seconds: 18000,
    coding_window_long_seconds: 604800,
    coding_reset_limit: 0,
    coding_concurrency_limit: 4,
    coding_token_limit: 4,
    coding_rpm_limit: 0,
    coding_version: 'v1',
    allow_balance_pay: true,
    stripe_price_id: '',
    creem_product_id: '',
    waffo_pancake_product_id: '',
    max_purchase_per_user: 0,
    duration_unit: 'month',
    duration_value: 1,
    custom_seconds: 0,
    updated_at: 0,
    ...overrides,
  }
}

function makePayload(
  overrides: Partial<CodingPlanAdminPayload> = {}
): CodingPlanAdminPayload {
  return {
    enabled: false,
    ledger_audit_enabled: false,
    display_name: 'Token Plan',
    display_currency: { mode: 'inherit' },
    site_branding: { site_name: '', logo: '' },
    model_options: [],
    plans: [makePlan()],
    ...overrides,
  }
}

function renderSection(payload: CodingPlanAdminPayload = makePayload()) {
  vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(payload)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <CodingPlanSettingsSection />
    </QueryClientProvider>
  )
  return client
}

beforeEach(() => {
  vi.mocked(getInviteAdminSettings)
    .mockReset()
    .mockRejectedValue(new Error('unavailable'))
  vi.mocked(getInviteAdminRewards)
    .mockReset()
    .mockResolvedValue({ items: [], total: 0 })
  vi.mocked(updateInviteAdminSettings).mockReset()
  vi.mocked(voidInviteReward).mockReset()
  vi.mocked(getCodingPlanReadiness)
    .mockReset()
    .mockResolvedValue({
      ready: true,
      issues: [],
      checks: {
        payment_compliance_confirmed: true,
        coding_plan_enabled: true,
        redis_ready: true,
        group_ratio_coding: true,
        on_sale_plans: 1,
        coding_channels: 2,
      },
    })
  vi.mocked(createCodingPlanDraft).mockReset()
  vi.mocked(deleteCodingPlan).mockReset()
  vi.mocked(getCodingPlanAdminConfig).mockReset()
  vi.mocked(updateCodingPlanAdmin).mockReset()
  vi.mocked(updateCodingPlanSettings).mockReset()
})

describe('CodingPlanSettingsSection', () => {
  it('deletes the plan only after confirmation and selects the remaining plan', async () => {
    const user = userEvent.setup()
    const team = makePlan({ id: 2, title: 'Team' })
    renderSection(makePayload({ plans: [makePlan(), team] }))
    let resolveDelete!: (result: { id: number }) => void
    vi.mocked(deleteCodingPlan).mockReturnValue(
      new Promise((resolve) => {
        resolveDelete = resolve
      })
    )

    const deleteButton = await screen.findByRole('button', {
      name: 'Delete plan',
    })
    await user.click(deleteButton)
    const dialog = await screen.findByRole('alertdialog', { name: '#1 Pro' })
    expect(
      within(dialog).getByText('This action cannot be undone.')
    ).toBeInTheDocument()
    expect(
      within(dialog).getByText(
        'Only plans with no subscriptions or orders can be deleted. Expired subscriptions, failed or expired orders also count; take the plan off sale instead to keep history.'
      )
    ).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(deleteCodingPlan).not.toHaveBeenCalled()

    vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(
      makePayload({ plans: [team] })
    )
    const price = screen.getByLabelText(/Purchase price/)
    await user.type(price, '0')
    await user.click(deleteButton)
    const reopened = await screen.findByRole('alertdialog', { name: '#1 Pro' })
    expect(
      within(reopened).getByText(
        'Unsaved changes to this plan will be discarded.'
      )
    ).toBeInTheDocument()
    await user.click(within(reopened).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(deleteButton).toBeDisabled())
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
    await user.type(price, '1')
    expect(price).toHaveValue('990')
    resolveDelete({ id: 1 })

    expect(
      await screen.findByRole('heading', { name: '#2 Team' })
    ).toBeInTheDocument()
    expect(deleteCodingPlan).toHaveBeenCalledWith(1)
    expect(
      screen.queryByRole('button', { name: /#1 Pro/ })
    ).not.toBeInTheDocument()
  })

  it('keeps a referenced plan in the editor and list when deletion is rejected', async () => {
    const user = userEvent.setup()
    const message =
      'Subscription plan has subscriptions or orders and cannot be deleted'
    vi.mocked(deleteCodingPlan).mockRejectedValue(
      new Error(message, { cause: { message } })
    )
    renderSection()

    await user.click(await screen.findByRole('button', { name: 'Delete plan' }))
    const dialog = await screen.findByRole('alertdialog', { name: '#1 Pro' })
    await user.click(within(dialog).getByRole('button', { name: 'Delete' }))

    await waitFor(() => expect(deleteCodingPlan).toHaveBeenCalledWith(1))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Delete plan' })).toBeEnabled()
    )
    expect(screen.getByRole('heading', { name: '#1 Pro' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /#1 Pro/ })).toBeInTheDocument()
  })

  it('shows the selected plan fields from the server', async () => {
    renderSection()

    expect(await screen.findByDisplayValue('Pro')).toBeInTheDocument()
    expect(screen.getByLabelText(/Purchase price/)).toHaveValue('99')
    expect(screen.getByLabelText('Monthly quota')).toHaveValue('120')
    expect(screen.getByLabelText(/^Short window quota/)).toHaveValue('12')
    expect(screen.getByLabelText(/^Long window quota/)).toHaveValue('45')
    expect(
      screen.getByText(
        'Quota fields use the display currency and are converted to internal quota units on save.'
      )
    ).toBeInTheDocument()
    expect(screen.getByLabelText('Concurrency limit')).toHaveValue('4')
    expect(screen.getByLabelText('Token limit')).toHaveValue('4')
    expect(screen.getByLabelText('Model prefix allowlist')).toHaveValue(
      'claude-sonnet-*\ncodex*'
    )
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  it('toggles the global Coding Plan switch', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: true,
      display_name: 'Token Plan',
    })
    renderSection()

    const toggle = await screen.findByRole('switch', {
      name: 'Enable Coding Plan',
    })
    expect(await screen.findByText('Ready for sale')).toBeInTheDocument()
    expect(toggle).not.toBeChecked()
    await user.click(toggle)

    await waitFor(() =>
      expect(updateCodingPlanSettings).toHaveBeenCalledWith({ enabled: true })
    )
    await waitFor(() => expect(getCodingPlanReadiness).toHaveBeenCalledTimes(2))
  })

  it('saves the ledger audit background job while keeping the other settings intact', async () => {
    const user = userEvent.setup()
    const client = renderSection()
    const jobs = within(
      await screen.findByRole('group', { name: 'Background jobs' })
    )
    expect(
      jobs.queryByRole('switch', { name: 'Seat budget alerts' })
    ).not.toBeInTheDocument()
    const audit = jobs.getByRole('switch', {
      name: 'Periodic ledger reconciliation',
    })
    expect(audit).not.toBeChecked()
    expect(audit).toHaveAccessibleDescription(
      /root administrators.*Off by default/
    )
    const displayName = screen.getByLabelText('Display name')
    await user.type(displayName, ' Plus')

    const saved = makePayload({ ledger_audit_enabled: true })
    let resolveSave!: (data: CodingPlanSettingsPayload) => void
    vi.mocked(updateCodingPlanSettings).mockReturnValueOnce(
      new Promise((resolve) => {
        resolveSave = resolve
      })
    )
    vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(saved)

    await user.click(audit)
    await waitFor(() => expect(audit).toHaveAttribute('data-disabled'))
    expect(updateCodingPlanSettings).toHaveBeenLastCalledWith({
      ledger_audit_enabled: true,
    })
    resolveSave(saved)
    await waitFor(() => expect(audit).not.toHaveAttribute('data-disabled'))
    expect(audit).toBeChecked()
    await waitFor(() =>
      expect(getCodingPlanAdminConfig).toHaveBeenCalledTimes(2)
    )
    expect(client.getQueryData(CODING_PLAN_ADMIN_QUERY_KEY)).toEqual(saved)
    expect(displayName).toHaveValue('Token Plan Plus')
  })

  it('rolls back a pending background job switch when saving fails', async () => {
    const user = userEvent.setup()
    let rejectSave!: (error: Error) => void
    vi.mocked(updateCodingPlanSettings).mockReturnValueOnce(
      new Promise((_, reject) => {
        rejectSave = reject
      })
    )
    renderSection(makePayload({ ledger_audit_enabled: true }))
    const jobs = within(
      await screen.findByRole('group', { name: 'Background jobs' })
    )
    const audit = jobs.getByRole('switch', {
      name: 'Periodic ledger reconciliation',
    })
    expect(audit).toBeChecked()
    await user.click(audit)
    await waitFor(() => expect(audit).not.toBeChecked())
    expect(updateCodingPlanSettings).toHaveBeenCalledWith({
      ledger_audit_enabled: false,
    })
    expect(audit).toHaveAttribute('data-disabled')
    rejectSave(new Error('offline'))
    await waitFor(() => expect(audit).toBeChecked())
    expect(audit).not.toHaveAttribute('data-disabled')
  })

  it('saves normalized fields of the edited plan', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanAdmin).mockResolvedValue(
      makePlan({
        coding_model_prefixes: ['claude-sonnet-*', 'codex*', 'glm-4*'],
      })
    )
    renderSection()

    const prefixes = await screen.findByLabelText('Model prefix allowlist')
    await user.clear(prefixes)
    await user.type(prefixes, 'Claude-Sonnet-*\ncodex*\n\n glm-4* ')
    const window = screen.getByLabelText(/^Short window quota/)
    await user.clear(window)
    await user.type(window, '10')

    const save = screen.getByRole('button', { name: 'Save Changes' })
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)

    await waitFor(() =>
      expect(updateCodingPlanAdmin).toHaveBeenCalledWith(1, {
        coding_version: 'v1',
        title: 'Pro',
        subtitle: '',
        price_amount: 99,
        total_amount: 60000000,
        enabled: true,
        sort_order: 0,
        coding_enabled: true,
        coding_model_prefixes: ['claude-sonnet-*', 'codex*', 'glm-4*'],
        coding_window_5h_quota: 5000000,
        coding_window_week_quota: 22500000,
        coding_window_short_seconds: 18000,
        coding_window_long_seconds: 604800,
        coding_reset_limit: 0,
        coding_concurrency_limit: 4,
        coding_token_limit: 4,
        coding_team_seats: 0,
        coding_seat_token_limit: 0,
        coding_seat_concurrency_limit: 0,
        coding_rpm_limit: 0,
        allow_balance_pay: true,
        stripe_price_id: '',
        creem_product_id: '',
        waffo_pancake_product_id: '',
        max_purchase_per_user: 0,
        first_purchase_only: false,
        duration_unit: 'month',
        duration_value: 1,
        custom_seconds: 0,
      })
    )
  })

  it('saves the first-time purchase only switch', async () => {
    const user = userEvent.setup()
    renderSection()

    const toggle = await screen.findByRole('switch', {
      name: 'First-time purchase only',
    })
    expect(toggle).not.toBeChecked()
    await user.click(toggle)
    expect(toggle).toBeChecked()

    const save = screen.getByRole('button', { name: 'Save Changes' })
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)
    await waitFor(() =>
      expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
        1,
        expect.objectContaining({ first_purchase_only: true })
      )
    )
  })

  it('blocks saving with inline errors when validation fails', async () => {
    const user = userEvent.setup()
    renderSection(makePayload({ model_options: ['claude-sonnet-4-5'] }))

    const prefixes = await screen.findByLabelText('Model prefix allowlist')
    await user.clear(prefixes)

    const editor = screen.getByRole('group', {
      name: 'Extra model list',
    }).parentElement
    if (!editor) throw new Error('Missing extra model editor')
    expect(within(editor).getByRole('alert')).toHaveTextContent(
      'At least one model prefix is required'
    )
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    expect(updateCodingPlanAdmin).not.toHaveBeenCalled()
  })

  it('explains the empty state when no plans exist', async () => {
    renderSection(makePayload({ plans: [] }))
    expect(
      await screen.findByText(
        'No subscription plans yet. Create one here to start configuring a Coding Plan.'
      )
    ).toBeInTheDocument()
  })

  it('creates a draft plan and selects it', async () => {
    const user = userEvent.setup()
    const created = makePlan({
      id: 9,
      title: 'Team',
      enabled: false,
      coding_enabled: false,
      coding_protocols: [],
      coding_model_prefixes: [],
      coding_window_5h_quota: 0,
      coding_window_week_quota: 0,
      coding_concurrency_limit: 0,
      coding_token_limit: 0,
      coding_rpm_limit: 0,
    })
    vi.mocked(createCodingPlanDraft).mockResolvedValue(created)
    renderSection()
    vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(
      makePayload({ plans: [created, makePlan()] })
    )

    await user.click(await screen.findByRole('button', { name: 'New plan' }))
    const titleInput = await screen.findByLabelText('Plan title')
    expect(screen.getByRole('button', { name: 'Create draft' })).toBeDisabled()
    await user.type(titleInput, 'Team')
    await user.click(screen.getByRole('button', { name: 'Create draft' }))

    await waitFor(() =>
      expect(createCodingPlanDraft).toHaveBeenCalledWith({ title: 'Team' })
    )
    expect(await screen.findByDisplayValue('Team')).toBeInTheDocument()
  })

  it('saves sale and payment fields', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanAdmin).mockResolvedValue(makePlan())
    renderSection()

    const subtitle = await screen.findByLabelText('Subtitle')
    await user.type(subtitle, ' For heavy usage ')
    const maxPurchase = screen.getByLabelText('Max purchases per user')
    await user.clear(maxPurchase)
    await user.type(maxPurchase, '2')
    await user.click(
      screen.getByRole('switch', { name: 'Allow balance payment' })
    )
    await user.type(screen.getByLabelText('Stripe price ID'), ' price_123 ')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() =>
      expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
        1,
        expect.objectContaining({
          subtitle: 'For heavy usage',
          max_purchase_per_user: 2,
          allow_balance_pay: false,
          stripe_price_id: 'price_123',
          enabled: true,
        })
      )
    )
  })

  it('blocks putting a non-coding draft on sale', async () => {
    const user = userEvent.setup()
    renderSection(
      makePayload({
        plans: [
          makePlan({
            coding_enabled: false,
            enabled: false,
            coding_protocols: [],
            coding_model_prefixes: [],
            coding_window_5h_quota: 0,
            coding_window_week_quota: 0,
            coding_concurrency_limit: 0,
            coding_token_limit: 0,
            coding_rpm_limit: 0,
          }),
        ],
      })
    )

    const saleSwitch = await screen.findByRole('switch', { name: 'On sale' })
    await user.click(saleSwitch)
    expect(
      screen.getByText(/Only Coding Plan plans can be enabled/)
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  it('edits subscription duration unit and value', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanAdmin).mockResolvedValue(
      makePlan({ duration_unit: 'day', duration_value: 7 })
    )
    renderSection()

    const unitSelect = await screen.findByLabelText('Subscription duration')
    await user.selectOptions(unitSelect, 'day')
    const value = screen.getByLabelText('Duration')
    await user.clear(value)
    await user.type(value, '7')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() =>
      expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
        1,
        expect.objectContaining({
          duration_unit: 'day',
          duration_value: 7,
          custom_seconds: 0,
        })
      )
    )
  })

  it('supports custom duration in seconds', async () => {
    const user = userEvent.setup()
    renderSection(
      makePayload({ plans: [makePlan({ duration_unit: 'month' })] })
    )

    const unitSelect = await screen.findByLabelText('Subscription duration')
    await user.selectOptions(unitSelect, 'custom')
    const seconds = await screen.findByLabelText('Custom (seconds)')
    await user.type(seconds, '3600')
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
    )
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
        1,
        expect.objectContaining({
          duration_unit: 'custom',
          custom_seconds: 3600,
        })
      )
    )
  })

  it('saves the custom display name separately from the switch', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Agent Plan',
    })
    renderSection()

    const input = await screen.findByLabelText('Display name')
    expect(input).toHaveValue('Token Plan')
    await user.clear(input)
    await user.type(input, 'Agent Plan')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() =>
      expect(updateCodingPlanSettings).toHaveBeenCalledWith({
        display_name: 'Agent Plan',
      })
    )
  })

  it('saves the standalone page display currency separately from other settings', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Token Plan',
      display_currency: { mode: 'CNY', rate: 7.3 },
    })
    renderSection()

    const select = await screen.findByLabelText(
      'Standalone page display currency'
    )
    expect(select).toHaveValue('inherit')
    const save = screen.getByRole('button', { name: 'Save currency' })
    expect(save).toBeDisabled()

    await user.selectOptions(select, 'CNY')
    const rate = screen.getByLabelText('Exchange rate (1 USD = ?)')
    await user.type(rate, '7.3')
    expect(
      screen.getByText('Leave 0 to use the site USD exchange rate.')
    ).toBeInTheDocument()
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)

    await waitFor(() =>
      expect(updateCodingPlanSettings).toHaveBeenCalledWith({
        display_currency: { mode: 'CNY', rate: 7.3 },
      })
    )
  })

  it('validates and saves a custom standalone currency', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Token Plan',
      display_currency: { mode: 'CUSTOM', symbol: 'HK$', rate: 8 },
    })
    renderSection()

    const select = await screen.findByLabelText(
      'Standalone page display currency'
    )
    await user.selectOptions(select, 'CUSTOM')
    const save = screen.getByRole('button', { name: 'Save currency' })
    expect(
      await screen.findByText('Custom currency symbol cannot be empty')
    ).toBeInTheDocument()
    expect(save).toBeDisabled()

    await user.type(screen.getByLabelText('Currency symbol'), 'HK$')
    await user.type(screen.getByLabelText('Exchange rate (1 USD = ?)'), '8')
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)

    await waitFor(() =>
      expect(updateCodingPlanSettings).toHaveBeenCalledWith({
        display_currency: { mode: 'CUSTOM', symbol: 'HK$', rate: 8 },
      })
    )
  })

  it('shows the saved override currency when the admin reopens the page', async () => {
    renderSection(
      makePayload({
        display_currency: { mode: 'CNY', rate: 7.3 },
      })
    )
    expect(
      await screen.findByLabelText('Standalone page display currency')
    ).toHaveValue('CNY')
    expect(screen.getByLabelText('Exchange rate (1 USD = ?)')).toHaveValue(7.3)
  })

  it('shows the saved standalone site branding values', async () => {
    renderSection(
      makePayload({
        site_branding: {
          site_name: 'Code Site',
          logo: 'https://cdn.example.com/logo.png',
        },
      })
    )

    expect(await screen.findByLabelText('Site name')).toHaveValue('Code Site')
    expect(screen.getByLabelText('Logo URL')).toHaveValue(
      'https://cdn.example.com/logo.png'
    )
    expect(screen.getByRole('button', { name: 'Save branding' })).toBeDisabled()
  })

  it('validates the standalone logo URL and blocks saving', async () => {
    const user = userEvent.setup()
    renderSection()

    const logo = await screen.findByLabelText('Logo URL')
    await user.type(logo, 'javascript:alert(1)')
    expect(
      await screen.findByText('Logo URL must be an http(s) URL or start with /')
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save branding' })).toBeDisabled()

    await user.clear(logo)
    await user.type(logo, '//evil.example.com/logo.png')
    expect(
      screen.getByText('Logo URL must be an http(s) URL or start with /')
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save branding' })).toBeDisabled()
  })

  it('saves the standalone site branding separately and can clear it', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Token Plan',
      site_branding: { site_name: 'Code Site', logo: '/logo.png' },
    })
    renderSection()

    const name = await screen.findByLabelText('Site name')
    const logo = screen.getByLabelText('Logo URL')
    await user.type(name, ' Code Site ')
    await user.type(logo, ' /logo.png ')
    const save = screen.getByRole('button', { name: 'Save branding' })
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)

    await waitFor(() =>
      expect(updateCodingPlanSettings).toHaveBeenCalledWith({
        site_branding: { site_name: 'Code Site', logo: '/logo.png' },
      })
    )
  })

  it('clears the standalone branding override by saving empty values', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Token Plan',
      site_branding: { site_name: '', logo: '' },
    })
    renderSection(
      makePayload({
        site_branding: { site_name: 'Code Site', logo: '/logo.png' },
      })
    )

    const name = await screen.findByLabelText('Site name')
    await user.clear(name)
    await user.clear(screen.getByLabelText('Logo URL'))
    const save = screen.getByRole('button', { name: 'Save branding' })
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)

    await waitFor(() =>
      expect(updateCodingPlanSettings).toHaveBeenCalledWith({
        site_branding: { site_name: '', logo: '' },
      })
    )
  })

  it('shows the saved WorkBuddy deep link templates', async () => {
    renderSection(
      makePayload({
        workbuddy_link: {
          url_template: 'workbuddy://task?prompt={prompt}',
          prompt_template: '网关：{base_url}',
        },
      })
    )

    expect(await screen.findByLabelText('Deep link URL template')).toHaveValue(
      'workbuddy://task?prompt={prompt}'
    )
    expect(screen.getByLabelText('Deep link prompt template')).toHaveValue(
      '网关：{base_url}'
    )
    expect(
      screen.getByRole('button', { name: 'Save deep link' })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Restore defaults' })
    ).toBeEnabled()
  })

  it('validates the WorkBuddy URL template and blocks saving', async () => {
    renderSection()

    const url = await screen.findByLabelText('Deep link URL template')
    fireEvent.change(url, {
      target: { value: 'https://evil.example.com/?prompt={prompt}' },
    })
    expect(
      await screen.findByText(
        'Deep link URL template must start with workbuddy://'
      )
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Save deep link' })
    ).toBeDisabled()

    fireEvent.change(url, {
      target: { value: 'workbuddy://task?action=start' },
    })
    expect(
      screen.getByText('Deep link URL template must contain {prompt}')
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Save deep link' })
    ).toBeDisabled()

    fireEvent.change(url, {
      target: { value: 'workbuddy://task?prompt={prompt}&x=a b' },
    })
    expect(
      screen.getByText('Deep link URL template must not contain whitespace')
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Save deep link' })
    ).toBeDisabled()
  })

  it('validates WorkBuddy code points and public template contents, and can discard an unsaved override', async () => {
    renderSection()
    const url = await screen.findByLabelText('Deep link URL template')
    const prompt = screen.getByLabelText('Deep link prompt template')
    const save = screen.getByRole('button', { name: 'Save deep link' })
    const restore = screen.getByRole('button', { name: 'Restore defaults' })
    fireEvent.change(prompt, { target: { value: ' \u0085\ufeff' } })
    expect(save).toBeDisabled()
    expect(restore).toBeDisabled()
    expect(
      window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
    ).toBe(true)

    const base = 'workbuddy://task?prompt={prompt}&x='
    const full = base + '🔥'.repeat(2048 - base.length)
    fireEvent.change(url, { target: { value: `${full}a` } })
    expect(url).toHaveAttribute('aria-invalid', 'true')
    expect(url).toHaveAccessibleDescription(/2048/)
    expect(save).toBeDisabled()
    fireEvent.change(url, { target: { value: full } })
    fireEvent.change(prompt, { target: { value: 'a'.repeat(8000) } })
    expect(save).toBeEnabled()
    fireEvent.change(prompt, { target: { value: '🔥'.repeat(1500) } })
    expect(url).toHaveAttribute('aria-invalid', 'true')
    expect(url).toHaveAccessibleDescription(/16384/)
    expect(save).toBeDisabled()
    fireEvent.change(prompt, { target: { value: '🔥'.repeat(8001) } })
    expect(prompt).toHaveAttribute('aria-invalid', 'true')
    expect(prompt).toHaveAccessibleDescription(/8000/)
    expect(save).toBeDisabled()
    fireEvent.change(prompt, {
      target: { value: `sk-coding-${'x'.repeat(40)}` },
    })
    expect(prompt).toHaveAccessibleDescription(/\{key\}/)
    expect(save).toBeDisabled()
    expect(
      window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
    ).toBe(false)
    expect(restore).toBeEnabled()
    fireEvent.click(restore)
    expect(url).toHaveValue('')
    expect(prompt).toHaveValue('')
    expect(restore).toBeDisabled()
    expect(updateCodingPlanSettings).not.toHaveBeenCalled()
    expect(
      window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
    ).toBe(true)
  })

  it('protects WorkBuddy drafts during save and keeps them after failure', async () => {
    let rejectSave!: (reason: Error) => void
    vi.mocked(updateCodingPlanSettings).mockReturnValue(
      new Promise((_, reject) => {
        rejectSave = reject
      })
    )
    renderSection()
    const url = await screen.findByLabelText('Deep link URL template')
    const prompt = screen.getByLabelText('Deep link prompt template')
    fireEvent.change(prompt, { target: { value: 'new {key}' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save deep link' }))
    await waitFor(() => expect(updateCodingPlanSettings).toHaveBeenCalled())
    expect(url).toBeDisabled()
    expect(prompt).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Restore defaults' })
    ).toBeDisabled()
    rejectSave(new Error('failed'))
    await waitFor(() => expect(prompt).toBeEnabled())
    expect(prompt).toHaveValue('new {key}')
    expect(screen.getByRole('button', { name: 'Save deep link' })).toBeEnabled()
  })

  it('publishes a saved WorkBuddy template immediately even with an inactive fresh status query', async ({
    onTestFinished,
  }) => {
    const user = userEvent.setup()
    const previous = useSystemConfigStore.getState().config
    onTestFinished(() => {
      useSystemConfigStore.setState({ config: previous })
    })
    const old = { url_template: '', prompt_template: 'old' }
    useSystemConfigStore.getState().setConfig({ codingPlanWorkBuddyLink: old })
    const client = renderSection(makePayload({ workbuddy_link: old }))
    client.setQueryData(STATUS_QUERY_KEY, { coding_plan_workbuddy_link: old })
    const saved = makePayload({
      workbuddy_link: {
        url_template: 'workbuddy://task?prompt={prompt}',
        prompt_template: '网关：{base_url}',
      },
    })
    vi.mocked(updateCodingPlanSettings).mockResolvedValue(saved)

    const url = await screen.findByLabelText('Deep link URL template')
    const prompt = screen.getByLabelText('Deep link prompt template')
    fireEvent.change(url, {
      target: { value: ' workbuddy://task?prompt={prompt} ' },
    })
    fireEvent.change(prompt, { target: { value: ' 网关：{base_url} ' } })
    const save = screen.getByRole('button', { name: 'Save deep link' })
    await waitFor(() => expect(save).toBeEnabled())
    vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(saved)
    await user.click(save)
    await waitFor(() =>
      expect(updateCodingPlanSettings).toHaveBeenCalledWith({
        workbuddy_link: {
          url_template: 'workbuddy://task?prompt={prompt}',
          prompt_template: '网关：{base_url}',
        },
      })
    )
    await waitFor(() => expect(prompt).toHaveValue('网关：{base_url}'))
    expect(
      useSystemConfigStore.getState().config.codingPlanWorkBuddyLink
    ).toEqual(saved.workbuddy_link)
    expect(client.getQueryState(STATUS_QUERY_KEY)?.isInvalidated).toBe(true)
  })

  it('restores the built-in WorkBuddy templates by saving empty overrides', async ({
    onTestFinished,
  }) => {
    const user = userEvent.setup()
    const previous = useSystemConfigStore.getState().config
    onTestFinished(() => {
      useSystemConfigStore.setState({ config: previous })
    })
    useSystemConfigStore.getState().setConfig({
      codingPlanWorkBuddyLink: { url_template: '', prompt_template: 'old' },
    })
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Token Plan',
      workbuddy_link: { url_template: '', prompt_template: '' },
    })
    renderSection(
      makePayload({
        workbuddy_link: {
          url_template: 'workbuddy://task?prompt={prompt}',
          prompt_template: '网关：{base_url}',
        },
      })
    )

    const restore = await screen.findByRole('button', {
      name: 'Restore defaults',
    })
    await waitFor(() => expect(restore).toBeEnabled())
    vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(makePayload())
    await user.click(restore)
    await waitFor(() =>
      expect(updateCodingPlanSettings).toHaveBeenCalledWith({
        workbuddy_link: { url_template: '', prompt_template: '' },
      })
    )
    await waitFor(() =>
      expect(screen.getByLabelText('Deep link prompt template')).toHaveValue('')
    )
    expect(
      useSystemConfigStore.getState().config.codingPlanWorkBuddyLink
    ).toEqual({
      url_template: '',
      prompt_template: '',
    })
  })

  it('saves custom window durations and included resets', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanAdmin).mockResolvedValue(
      makePlan({
        coding_window_short_seconds: 7200,
        coding_window_long_seconds: 259200,
        coding_reset_limit: 3,
      })
    )
    renderSection()

    const shortValue = await screen.findByLabelText('Short window duration')
    await user.clear(shortValue)
    await user.type(shortValue, '2')
    await user.selectOptions(
      screen.getByLabelText('Short window duration unit'),
      'hour'
    )
    const longValue = screen.getByLabelText('Long window duration')
    await user.clear(longValue)
    await user.type(longValue, '3')
    await user.selectOptions(
      screen.getByLabelText('Long window duration unit'),
      'day'
    )
    const resetLimit = screen.getByLabelText('Included resets')
    await user.clear(resetLimit)
    await user.type(resetLimit, '3')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() =>
      expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
        1,
        expect.objectContaining({
          coding_window_short_seconds: 7200,
          coding_window_long_seconds: 259200,
          coding_reset_limit: 3,
        })
      )
    )
  })

  it('shows and saves the per-minute rate limit', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanAdmin).mockResolvedValue(
      makePlan({ coding_rpm_limit: 120 })
    )
    renderSection(makePayload({ plans: [makePlan({ coding_rpm_limit: 30 })] }))

    const rpm = await screen.findByLabelText('Rate limit (per minute)')
    expect(rpm).toHaveValue('30')
    await user.clear(rpm)
    await user.type(rpm, '120')
    const save = screen.getByRole('button', { name: 'Save Changes' })
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)

    await waitFor(() =>
      expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
        1,
        expect.objectContaining({ coding_rpm_limit: 120 })
      )
    )
  })

  it('blocks an out-of-range per-minute rate limit', async () => {
    const user = userEvent.setup()
    renderSection()

    const rpm = await screen.findByLabelText('Rate limit (per minute)')
    await user.clear(rpm)
    await user.type(rpm, '100001')
    expect(
      screen.getByText(/Requests per minute limit must be between 0 and 100000/)
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  it('locks common models and expands a wildcard on removal', async () => {
    const user = userEvent.setup()
    renderSection(
      makePayload({
        common_model_prefixes: ['shared'],
        model_options: [
          'shared',
          'claude-sonnet-4-5',
          'claude-sonnet-4-6',
          'other',
        ],
        plans: [makePlan({ coding_model_prefixes: ['claude-sonnet-*'] })],
      })
    )
    const field = await screen.findByLabelText('Model prefix allowlist')
    const grid = extraGrid()
    expect(grid.getByRole('button', { name: 'Copy shared' })).toHaveAttribute(
      'title',
      'Included via common models'
    )
    expect(
      grid.queryByRole('button', { name: 'Remove model shared' })
    ).toBeNull()
    await user.click(
      grid.getByRole('button', { name: 'Remove model claude-sonnet-4-5' })
    )
    expect(field).toHaveValue('claude-sonnet-4-6')
    await user.click(grid.getByRole('button', { name: 'other' }))
    expect(field).toHaveValue('claude-sonnet-4-6\nother')
  })
  it('adds and removes model allowlist entries from the site catalog', async () => {
    const user = userEvent.setup()
    renderSection(
      makePayload({
        model_options: ['claude-sonnet-4-5', 'gpt-5-codex', 'deepseek-v3'],
      })
    )

    const prefixes = await screen.findByLabelText('Model prefix allowlist')
    // claude-sonnet-4-5 已被 claude-sonnet-* 通配覆盖，不再出现在可添加列表。
    expect(
      screen.queryByRole('button', { name: 'claude-sonnet-4-5' })
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'gpt-5-codex' })
    ).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'deepseek-v3' }))
    expect(prefixes).toHaveValue('claude-sonnet-*\ncodex*\ndeepseek-v3')
    expect(
      screen.queryByRole('button', { name: 'deepseek-v3' })
    ).not.toBeInTheDocument()

    await user.click(screen.getAllByText('Advanced: edit prefixes')[1])
    await user.click(screen.getByRole('button', { name: 'Remove codex*' }))
    expect(prefixes).toHaveValue('claude-sonnet-*\ndeepseek-v3')

    const search = screen.getByRole('searchbox', {
      name: 'Search extra models',
    })
    await user.type(search, 'gpt')
    expect(
      screen.getByRole('button', { name: 'gpt-5-codex' })
    ).toBeInTheDocument()
    expect(
      extraGrid().queryByRole('button', { name: 'Copy deepseek-v3' })
    ).not.toBeInTheDocument()

    await user.clear(search)
    await user.type(search, 'missing')
    expect(
      extraGrid().getByText('No models match your search.')
    ).toBeInTheDocument()
  })

  it('keeps copying independent from adding, removing and clearing prefixes', async () => {
    const user = userEvent.setup()
    const write = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined)
    renderSection(
      makePayload({ model_options: ['claude-sonnet-4-5', 'gpt-5-codex'] })
    )
    const field = await screen.findByLabelText('Model prefix allowlist')
    const advanced = screen.getAllByText('Advanced: edit prefixes')[1]
    expect(advanced.closest('details')).not.toHaveAttribute('open')
    await user.click(advanced)
    const editor = advanced.parentElement?.parentElement
    if (!editor) throw new Error('Missing extra model editor')
    const button = (name: string) =>
      within(editor).getByRole('button', {
        name,
      })
    await user.click(
      extraGrid().getByRole('button', { name: 'Copy claude-sonnet-4-5' })
    )
    await user.click(button('Copy claude-sonnet-*'))
    expect(field).toHaveValue('claude-sonnet-*\ncodex*')
    await user.click(button('gpt-5-codex'))
    await user.click(
      extraGrid().getByRole('button', { name: 'Copy gpt-5-codex' })
    )
    expect(field).toHaveValue('claude-sonnet-*\ncodex*\ngpt-5-codex')
    await user.click(button('Copy all models'))
    await user.click(button('Copy all prefixes'))
    await user.click(button('Remove codex*'))
    expect(field).toHaveValue('claude-sonnet-*\ngpt-5-codex')
    await user.click(button('Clear all prefixes'))
    expect(field).toHaveValue('')
    expect(button('Copy all models')).toBeDisabled()
    expect(button('Copy all prefixes')).toBeDisabled()
    expect(button('Clear all prefixes')).toBeDisabled()
    expect(write.mock.calls).toEqual([
      ['claude-sonnet-4-5'],
      ['claude-sonnet-*'],
      ['gpt-5-codex'],
      ['claude-sonnet-4-5\ngpt-5-codex'],
      ['claude-sonnet-*\ncodex*\ngpt-5-codex'],
    ])
    write.mockRestore()
  })

  it('previews the models matched from the allowlist against the site catalog', async () => {
    const user = userEvent.setup()
    renderSection(
      makePayload({
        model_options: ['claude-sonnet-4-5', 'gpt-5-codex'],
      })
    )

    expect(
      await screen.findByText('This plan includes 1 models (common 0, extra 1)')
    ).toBeInTheDocument()
    expect(extraGrid().getByText('claude-sonnet-4-5')).toBeInTheDocument()
    expect(
      extraGrid().getByRole('button', { name: 'gpt-5-codex' })
    ).toBeInTheDocument()
    await user.click(extraGrid().getByRole('button', { name: 'gpt-5-codex' }))
    expect(
      screen.queryByRole('button', { name: 'gpt-5-codex' })
    ).not.toBeInTheDocument()
    expect(
      extraGrid().getByRole('button', { name: 'Remove model gpt-5-codex' })
    ).toBeInTheDocument()
    expect(
      screen.getByText('This plan includes 2 models (common 0, extra 2)')
    ).toBeInTheDocument()
  })

  it('shows zero matches when no catalog model matches the allowlist', async () => {
    renderSection(
      makePayload({
        plans: [makePlan({ coding_model_prefixes: ['nothing-*'] })],
        model_options: ['claude-sonnet-4-5'],
      })
    )

    expect(
      await screen.findByText('This plan includes 0 models (common 0, extra 0)')
    ).toBeInTheDocument()
  })

  it('configures common models separately from plan extra prefixes', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Token Plan',
      common_model_prefixes: ['glm-5*', 'gpt-5-codex'],
    })
    renderSection(
      makePayload({
        model_options: ['claude-sonnet-4-5', 'glm-5-4', 'gpt-5-codex'],
        plans: [makePlan({ coding_model_prefixes: ['claude-sonnet-*'] })],
      })
    )

    const common = await screen.findByLabelText('Common models')
    expect(
      screen.getByText('This plan includes 1 models (common 0, extra 1)')
    ).toBeInTheDocument()

    await user.click(screen.getAllByText('Advanced: edit prefixes')[0])
    await user.type(common, 'glm-5*')
    expect(
      screen.getByText('Included in every plan: 1 models')
    ).toBeInTheDocument()

    await user.type(
      screen.getByRole('searchbox', { name: 'Search common models' }),
      'gpt'
    )
    await user.click(
      within(
        screen.getByRole('group', { name: 'Common model list' })
      ).getByRole('button', { name: 'Add gpt-5-codex to common models' })
    )
    expect(common).toHaveValue('glm-5*\ngpt-5-codex')
    await user.click(screen.getByRole('button', { name: 'Save common models' }))
    expect(updateCodingPlanSettings).toHaveBeenCalledWith({
      common_model_prefixes: ['glm-5*', 'gpt-5-codex'],
    })
  })

  it('saves a custom model display order and previews it', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Token Plan',
      model_order: ['gpt-5-codex', 'glm-5-4'],
    })
    renderSection(
      makePayload({
        model_options: ['claude-sonnet-4-5', 'glm-5-4', 'gpt-5-codex'],
      })
    )

    const order = await screen.findByLabelText('Model display order')
    expect(order).toHaveValue('')
    expect(
      screen.getByText(
        'Effective order: claude-sonnet-4-5 → glm-5-4 → gpt-5-codex'
      )
    ).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Fill current order' }))
    expect(order).toHaveValue('claude-sonnet-4-5\nglm-5-4\ngpt-5-codex')

    await user.clear(order)
    await user.type(order, 'gpt-5-codex{enter}glm-5-4')
    expect(
      screen.getByText(
        'Effective order: gpt-5-codex → glm-5-4 → claude-sonnet-4-5'
      )
    ).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save display order' }))
    expect(updateCodingPlanSettings).toHaveBeenCalledWith({
      model_order: ['gpt-5-codex', 'glm-5-4'],
    })
  })

  it('rejects invalid model order entries and resets a saved custom order', async () => {
    const user = userEvent.setup()
    vi.mocked(updateCodingPlanSettings).mockResolvedValue({
      enabled: false,
      display_name: 'Token Plan',
      model_order: [],
    })
    renderSection(
      makePayload({
        model_options: ['glm-5-4', 'qwen4-max'],
        model_order: ['qwen4-max'],
      })
    )

    const order = await screen.findByLabelText('Model display order')
    expect(order).toHaveValue('qwen4-max')
    expect(
      screen.getByText('Effective order: qwen4-max → glm-5-4')
    ).toBeInTheDocument()
    fireEvent.change(order, { target: { value: 'qwen4-max\nbad*name' } })
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Model name cannot contain "*" or spaces'
    )
    expect(
      screen.getByRole('button', { name: 'Save display order' })
    ).toBeDisabled()

    await user.click(
      screen.getByRole('button', { name: 'Reset to default order' })
    )
    expect(updateCodingPlanSettings).toHaveBeenCalledWith({ model_order: [] })
  })

  it('lets a plan keep an empty extra allowlist when common models exist', async () => {
    const user = userEvent.setup()
    renderSection(
      makePayload({
        common_model_prefixes: ['claude-sonnet-*'],
        common_models: ['claude-sonnet-4-5'],
        model_options: ['claude-sonnet-4-5', 'claude-haiku-5-5', 'gpt-5-codex'],
        plans: [makePlan({ coding_model_prefixes: ['claude-haiku-*'] })],
      })
    )

    const prefixes = await screen.findByLabelText('Model prefix allowlist')
    expect(
      screen.getByText('This plan includes 2 models (common 1, extra 1)')
    ).toBeInTheDocument()
    // 已被通用模型覆盖的模型不再出现在「可添加」列表，但仍有额外模型可加。
    expect(
      screen.queryByRole('button', { name: 'claude-sonnet-4-5' })
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'gpt-5-codex' })
    ).toBeInTheDocument()

    await user.clear(prefixes)
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
    expect(
      screen.getByText('This plan includes 1 models (common 1, extra 0)')
    ).toBeInTheDocument()
  })

  it('blocks clearing common models when a plan relies on them', async () => {
    const user = userEvent.setup()
    renderSection(
      makePayload({
        common_model_prefixes: ['claude-sonnet-*'],
        plans: [makePlan({ coding_model_prefixes: [] })],
      })
    )
    const common = await screen.findByLabelText('Common models')
    await user.click(screen.getAllByText('Advanced: edit prefixes')[0])
    await user.clear(common)
    expect(
      screen.getByText(
        'At least one common model is required while a plan has no extra models'
      )
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Save common models' })
    ).toBeDisabled()
  })

  it('hides the model grid when the catalog is empty', async () => {
    renderSection()
    expect(
      await screen.findByLabelText('Model prefix allowlist')
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('group', { name: 'Extra model list' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('searchbox', { name: 'Search extra models' })
    ).not.toBeInTheDocument()
  })
})

it('keeps a conflicting draft until the operator reloads', async () => {
  const user = userEvent.setup()
  vi.mocked(updateCodingPlanAdmin).mockRejectedValue(
    new Error('conflict', {
      cause: { code: 'coding_plan_version_conflict' },
    })
  )
  renderSection()
  const title = await screen.findByLabelText('Title')
  await user.type(title, ' local')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))
  expect(
    await screen.findByText(/modified by another request/)
  ).toBeInTheDocument()
  expect(title).toHaveValue('Pro local')
  vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(
    makePayload({
      plans: [makePlan({ title: 'Remote', coding_version: 'v2' })],
    })
  )
  const readinessRequests = vi.mocked(getCodingPlanReadiness).mock.calls.length
  await user.click(screen.getByRole('button', { name: 'Reload plan' }))
  await waitFor(() => expect(title).toHaveValue('Remote'))
  await waitFor(() =>
    expect(getCodingPlanReadiness).toHaveBeenCalledTimes(readinessRequests + 1)
  )
})

it('marks unsaved plans and restores the draft after switching', async () => {
  const user = userEvent.setup()
  renderSection(
    makePayload({
      plans: [
        makePlan(),
        makePlan({
          id: 2,
          title: 'Team',
          enabled: false,
          coding_enabled: false,
        }),
      ],
    })
  )
  const title = await screen.findByLabelText('Title')
  await user.type(title, ' local')
  await user.click(
    screen.getByRole('button', { name: /#2 Team.*Off sale.*Coding disabled/ })
  )
  expect(title).toHaveValue('Team')
  expect(screen.getByRole('heading', { name: '#2 Team' })).toBeInTheDocument()
  await user.click(
    screen.getByRole('button', {
      name: /#1 Pro.*On sale.*Coding enabled.*Unsaved draft/,
    })
  )
  expect(title).toHaveValue('Pro local')
})

it('shows readiness issues, unknown codes and counts', async () => {
  vi.mocked(getCodingPlanReadiness).mockResolvedValue({
    ready: false,
    issues: ['payment_compliance_unconfirmed', 'new_check'],
    checks: {
      payment_compliance_confirmed: false,
      coding_plan_enabled: true,
      redis_ready: true,
      group_ratio_coding: true,
      on_sale_plans: 1,
      coding_channels: 2,
    },
  })
  renderSection()
  expect(await screen.findByText('Not ready')).toBeInTheDocument()
  expect(
    screen.getByText('Payment compliance is unconfirmed.')
  ).toBeInTheDocument()
  expect(screen.getByText('new_check')).toBeInTheDocument()
  expect(screen.getByText('On-sale plans 1')).toBeInTheDocument()
  expect(screen.getByText('Coding channels 2')).toBeInTheDocument()
  expect(screen.getByText(/PATs cannot confirm/)).toBeInTheDocument()
})

it('previews the submitted quota and shows the equal-window rule', async () => {
  const user = userEvent.setup()
  renderSection()
  const short = await screen.findByLabelText(/^Short window quota/)
  expect(screen.getByText(/total_amount = 60,000,000/)).toBeInTheDocument()
  expect(
    screen.queryByText(/No separate short window limit/)
  ).not.toBeInTheDocument()
  await user.clear(short)
  await user.type(short, '45')
  expect(
    screen.getByText(/coding_window_5h_quota = 22,500,000/)
  ).toBeInTheDocument()
  expect(
    screen.getByText(/coding_window_week_quota = 22,500,000/)
  ).toBeInTheDocument()
  expect(screen.getByText(/No separate short window limit/)).toBeInTheDocument()
})

it('takes the draft off sale when Coding is disabled and saves only after confirmation', async () => {
  const user = userEvent.setup()
  const saved = makePlan({
    enabled: false,
    coding_enabled: false,
    coding_team_seats: 0,
    coding_seat_token_limit: 0,
    coding_seat_concurrency_limit: 0,
    coding_version: 'v2',
  })
  vi.mocked(updateCodingPlanAdmin).mockResolvedValue(saved)
  const client = renderSection(
    makePayload({
      plans: [
        makePlan({
          coding_team_seats: 4,
          coding_seat_token_limit: 3,
          coding_seat_concurrency_limit: 2,
        }),
      ],
    })
  )
  await user.click(
    await screen.findByRole('switch', {
      name: 'Enable Coding Plan for this plan',
    })
  )
  expect(screen.getByRole('switch', { name: 'On sale' })).not.toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))
  expect(
    await screen.findByRole('alertdialog', { name: '#1 Pro' })
  ).toBeInTheDocument()
  expect(
    screen.getByText(
      'Saving will clear the team group count and per-group key limit.'
    )
  ).toBeVisible()
  expect(
    screen.getByText(
      'Saving will clear the default per-group concurrency limit.'
    )
  ).toBeVisible()
  expect(updateCodingPlanAdmin).not.toHaveBeenCalled()
  vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(
    makePayload({ plans: [saved] })
  )
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
      1,
      expect.objectContaining({
        coding_version: 'v1',
        enabled: false,
        coding_enabled: false,
        coding_team_seats: 0,
        coding_seat_token_limit: 0,
        coding_seat_concurrency_limit: 0,
      })
    )
  )
  await waitFor(() =>
    expect(
      client.getQueryData<CodingPlanAdminPayload>(CODING_PLAN_ADMIN_QUERY_KEY)
        ?.plans
    ).toEqual([saved])
  )
  expect(
    screen.getByRole('switch', { name: 'Enable Coding Plan for this plan' })
  ).not.toBeChecked()
  expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
})

it('requires confirmation before disabling Coding Plan globally', async () => {
  const user = userEvent.setup()
  vi.mocked(updateCodingPlanSettings).mockResolvedValue({
    enabled: false,
    display_name: 'Token Plan',
  })
  renderSection(makePayload({ enabled: true }))
  const toggle = await screen.findByRole('switch', {
    name: 'Enable Coding Plan',
  })
  await user.click(toggle)
  expect(
    await screen.findByRole('alertdialog', {
      name: 'Disable Coding Plan globally',
    })
  ).toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(updateCodingPlanSettings).not.toHaveBeenCalled()
  await user.click(toggle)
  await user.click(await screen.findByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(updateCodingPlanSettings).toHaveBeenCalledWith({ enabled: false })
  )
})

it('rebases edits made during a save onto the returned version', async () => {
  const user = userEvent.setup()
  let resolveSave!: (plan: CodingPlanView) => void
  vi.mocked(updateCodingPlanAdmin).mockReturnValueOnce(
    new Promise((resolve) => {
      resolveSave = resolve
    })
  )
  renderSection()
  const title = await screen.findByLabelText('Title')
  const save = screen.getByRole('button', { name: 'Save Changes' })
  await user.type(title, ' submitted')
  await user.click(save)
  await waitFor(() => expect(updateCodingPlanAdmin).toHaveBeenCalledTimes(1))
  await user.type(title, ' later')
  const saved = makePlan({
    title: 'Pro submitted',
    coding_version: 'v2',
    updated_at: 1,
  })
  vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(
    makePayload({ plans: [saved] })
  )
  resolveSave(saved)
  const nextSave = await screen.findByRole('button', { name: 'Save Changes' })
  expect(title).toHaveValue('Pro submitted later')
  vi.mocked(updateCodingPlanAdmin).mockResolvedValueOnce(saved)
  await user.click(nextSave)
  await waitFor(() =>
    expect(updateCodingPlanAdmin).toHaveBeenLastCalledWith(
      1,
      expect.objectContaining({
        title: 'Pro submitted later',
        coding_version: 'v2',
      })
    )
  )
})

it('keeps a reverted title when a refetch sees the pending save first', async () => {
  const user = userEvent.setup()
  let resolveSave!: (plan: CodingPlanView) => void
  vi.mocked(updateCodingPlanAdmin).mockReturnValueOnce(
    new Promise((resolve) => {
      resolveSave = resolve
    })
  )
  const client = renderSection()
  const title = await screen.findByLabelText('Title')
  await user.type(title, ' submitted')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))
  await screen.findByRole('button', { name: 'Saving...' })
  await user.clear(title)
  await user.type(title, 'Pro')

  const saved = makePlan({ title: 'Pro submitted', coding_version: 'v2' })
  vi.mocked(getCodingPlanAdminConfig).mockResolvedValue(
    makePayload({ plans: [saved] })
  )
  await client.refetchQueries({ queryKey: CODING_PLAN_ADMIN_QUERY_KEY })
  await screen.findByRole('heading', { name: '#1 Pro submitted' })
  expect(title).toHaveValue('Pro')
  await user.type(screen.getByLabelText('Model prefix allowlist'), '\nextra*')

  resolveSave(saved)
  const nextSave = await screen.findByRole('button', { name: 'Save Changes' })
  expect(title).toHaveValue('Pro')
  vi.mocked(updateCodingPlanAdmin).mockResolvedValueOnce(saved)
  await user.click(nextSave)
  await waitFor(() =>
    expect(updateCodingPlanAdmin).toHaveBeenLastCalledWith(
      1,
      expect.objectContaining({ title: 'Pro', coding_version: 'v2' })
    )
  )
})

function extraGrid() {
  return within(screen.getByRole('group', { name: 'Extra model list' }))
}

it('blocks an empty RPM and saves an explicit zero', async () => {
  const user = userEvent.setup()
  vi.mocked(updateCodingPlanAdmin).mockResolvedValue(
    makePlan({ coding_rpm_limit: 0 })
  )
  renderSection(makePayload({ plans: [makePlan({ coding_rpm_limit: 30 })] }))
  const rpm = await screen.findByLabelText('Rate limit (per minute)')
  const save = screen.getByRole('button', { name: 'Save Changes' })
  await user.clear(rpm)
  expect(rpm).toHaveValue('')
  expect(rpm).toHaveAttribute('aria-invalid', 'true')
  expect(screen.getByText('Enter a number')).toHaveAttribute('role', 'alert')
  expect(save).toBeDisabled()
  await user.click(save)
  expect(updateCodingPlanAdmin).not.toHaveBeenCalled()

  await user.type(rpm, '0')
  expect(screen.queryByText('Enter a number')).not.toBeInTheDocument()
  expect(save).toBeEnabled()
  await user.click(save)
  await waitFor(() =>
    expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
      1,
      expect.objectContaining({ coding_rpm_limit: 0 })
    )
  )
})

it('shows a whole-number error for fractional concurrency', async () => {
  const user = userEvent.setup()
  renderSection()
  const concurrency = await screen.findByLabelText('Concurrency limit')
  await user.clear(concurrency)
  await user.type(concurrency, '1.5')
  expect(concurrency).toHaveValue('1.5')
  expect(concurrency).toHaveAttribute('aria-invalid', 'true')
  expect(screen.getByText('Enter a whole number')).toHaveAttribute(
    'role',
    'alert'
  )
})

it('shows the window ordering error by the window controls and blocks saving', async () => {
  const user = userEvent.setup()
  renderSection(
    makePayload({ plans: [makePlan({ coding_window_long_seconds: 86400 })] })
  )
  const short = await screen.findByLabelText('Short window duration')
  await user.clear(short)
  await user.type(short, '1')
  await user.selectOptions(
    screen.getByLabelText('Short window duration unit'),
    'week'
  )
  const message =
    'short window duration must be shorter than long window duration'
  const error = screen.getByText(message)
  expect(error).toHaveAttribute('role', 'alert')
  expect(short).toHaveAccessibleDescription(message)
  expect(
    screen.getByLabelText('Long window duration')
  ).toHaveAccessibleDescription(message)
  expect(screen.getByLabelText('Short window duration unit')).toHaveAttribute(
    'aria-invalid',
    'false'
  )
  expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
})

it.each(['', '0'])(
  'marks only the short window value invalid when set to "%s"',
  async (value) => {
    const user = userEvent.setup()
    renderSection()
    const short = await screen.findByLabelText('Short window duration')
    await user.clear(short)
    if (value) await user.type(short, value)
    const errorId = 'coding-plan-short-window-value-error'
    expect(short).toHaveAttribute('aria-invalid', 'true')
    expect(short).toHaveAttribute('aria-describedby', errorId)
    expect(document.querySelector(`#${errorId}`)).toContainElement(
      screen.getByRole('alert')
    )
    const unit = screen.getByLabelText('Short window duration unit')
    expect(unit).toHaveAttribute('aria-invalid', 'false')
    expect(unit).not.toHaveAttribute('aria-describedby')
  }
)

describe('Token Plan invite settings', () => {
  const settings: CodingPlanInviteAdminSettings = {
    ...inviteConfig,
    enabled: false,
    shadow: true,
    reward_asset: 'coding_quota',
    daily_global_face_cap_fen: 80000,
    monthly_budget_bp: 1000,
    allow_inviter_ids: [],
  }
  it('validates referrer IDs and submits all options including edited plan rules', async () => {
    const user = userEvent.setup()
    vi.mocked(getInviteAdminSettings).mockResolvedValue(settings)
    vi.mocked(updateInviteAdminSettings).mockImplementation(
      async (config) => config
    )
    renderSection()
    const ids = await screen.findByLabelText(
      'Allowed referrer IDs (comma-separated)'
    )
    const save = screen.getByRole('button', { name: 'Save invite settings' })
    await user.type(ids, '1,0')
    expect(ids).toHaveAttribute('aria-invalid', 'true')
    expect(save).toBeDisabled()
    await user.clear(ids)
    await user.type(ids, '108, 206')
    await user.click(
      screen.getByRole('switch', { name: 'Enable invite rewards' })
    )
    expect(screen.getByText(/Set the display currency to CNY/)).toBeVisible()
    const epay = screen.getByRole('checkbox', { name: 'Epay payments' })
    expect(epay).toBeChecked()
    await user.selectOptions(screen.getByLabelText('Reward type'), 'coupon')
    expect(epay).not.toBeChecked()
    expect(epay).toHaveAttribute('data-disabled')
    expect(
      screen.getByText(
        'Coupons can only be earned with Alipay or WeChat Pay payments.'
      )
    ).toBeVisible()
    await user.type(screen.getByLabelText('Plan cap (fen) #1'), '600')
    await user.click(
      screen.getByRole('checkbox', { name: 'WeChat Pay payments' })
    )
    await user.click(save)
    await waitFor(() =>
      expect(updateInviteAdminSettings).toHaveBeenCalledWith({
        ...settings,
        enabled: true,
        reward_asset: 'coupon',
        cap_fen_by_plan: { 1: 600 },
        providers: ['alipay'],
        allow_inviter_ids: [108, 206],
      })
    )
  })

  it('lets an admin add the first plan ID and keeps the edit visible after rejection', async () => {
    const user = userEvent.setup()
    vi.mocked(getInviteAdminSettings).mockResolvedValue({
      ...settings,
      enabled: true,
    })
    vi.mocked(updateInviteAdminSettings).mockRejectedValue(
      new Error('Only root users can change invite settings')
    )
    renderSection(
      makePayload({ plans: [], display_currency: { mode: 'CNY', rate: 1 } })
    )
    await user.type(await screen.findByLabelText('Token Plan ID'), '7')
    await user.click(screen.getByRole('button', { name: 'Add plan ID' }))
    const value = screen.getByLabelText('Coupon value (fen) #7')
    await user.type(value, '300')
    await user.click(
      screen.getByRole('checkbox', { name: 'Accepts coupons #7' })
    )
    await user.click(
      screen.getByRole('button', { name: 'Save invite settings' })
    )
    expect(
      await screen.findByText('Only root users can change invite settings')
    ).toBeVisible()
    expect(value).toHaveValue(300)
    expect(updateInviteAdminSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        coupon_face_fen_by_plan: { 1: 800, 7: 300 },
        coupon_eligible_plan_ids: [1, 7],
      })
    )
  })

  it('only offers voiding for unused grants and refreshes the ledger on confirmation', async () => {
    const user = userEvent.setup()
    const reward = {
      ...inviteReward,
      inviter_user_id: 108,
      invitee_user_id: 206,
      beneficiary_user_id: 108,
      source_order_id: 1,
      source_trade_no: 'TEST',
    }
    vi.mocked(getInviteAdminRewards).mockResolvedValueOnce({
      items: [
        reward,
        { ...reward, id: 2, status: 'applied' },
        { ...reward, id: 3, kind: 'clawback', face_fen: -800 },
      ],
      total: 3,
    })
    vi.mocked(voidInviteReward).mockResolvedValue({ id: 1 })
    renderSection()
    await user.click(await screen.findByRole('button', { name: 'Void reward' }))
    const confirm = await screen.findByRole('alertdialog', {
      name: 'Void reward #1?',
    })
    expect(voidInviteReward).not.toHaveBeenCalled()
    await user.click(
      within(confirm).getByRole('button', { name: 'Void reward' })
    )
    expect(voidInviteReward).toHaveBeenCalledWith(1)
    expect(await screen.findByText('No invite rewards yet.')).toBeVisible()
  })
})

it('shows and saves team group and per-group limits', async () => {
  const user = userEvent.setup()
  const plan = makePlan({
    coding_team_seats: 10,
    coding_seat_token_limit: 3,
    coding_seat_concurrency_limit: 2,
    coding_concurrency_limit: 4,
    coding_token_limit: 30,
  })
  vi.mocked(updateCodingPlanAdmin).mockResolvedValue(
    makePlan({
      coding_team_seats: 20,
      coding_seat_token_limit: 4,
      coding_seat_concurrency_limit: 3,
      coding_concurrency_limit: 4,
      coding_token_limit: 30,
    })
  )
  renderSection(makePayload({ plans: [plan] }))

  const teamSeats = await screen.findByLabelText('Team group count')
  const seatTokens = screen.getByLabelText('Per-group key limit')
  const seatConcurrency = screen.getByLabelText(
    'Default per-group concurrency limit'
  )
  expect(teamSeats).toHaveValue('10')
  expect(seatTokens).toHaveValue('3')
  expect(seatConcurrency).toHaveValue('2')
  expect(
    screen.getByText(
      'Per-group key limit and default per-group concurrency limit apply to each group; 0 means no separate limit. The default per-group concurrency limit requires team groups and cannot exceed the subscription concurrency limit.'
    )
  ).toBeInTheDocument()

  await user.clear(teamSeats)
  await user.type(teamSeats, '20')
  await user.clear(seatTokens)
  await user.type(seatTokens, '4')
  await user.clear(seatConcurrency)
  await user.type(seatConcurrency, '3')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() =>
    expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
      1,
      expect.objectContaining({
        coding_team_seats: 20,
        coding_seat_token_limit: 4,
        coding_seat_concurrency_limit: 3,
        coding_token_limit: 30,
      })
    )
  )
})

it('blocks invalid team group count and per-group limits inline', async () => {
  const user = userEvent.setup()
  renderSection(
    makePayload({
      plans: [
        makePlan({
          coding_team_seats: 10,
          coding_seat_token_limit: 3,
          coding_seat_concurrency_limit: 2,
          coding_concurrency_limit: 4,
          coding_token_limit: 30,
        }),
      ],
    })
  )

  const teamSeats = await screen.findByLabelText('Team group count')
  const seatTokens = screen.getByLabelText('Per-group key limit')
  const seatConcurrency = screen.getByLabelText(
    'Default per-group concurrency limit'
  )
  const save = screen.getByRole('button', { name: 'Save Changes' })

  await user.clear(teamSeats)
  await user.type(teamSeats, '1')
  expect(teamSeats).toHaveAttribute('aria-invalid', 'true')
  expect(
    screen.getByText('Coding Plan team seats must be 0 or between 2 and 100')
  ).toHaveAttribute('role', 'alert')
  expect(save).toBeDisabled()
  await user.clear(teamSeats)
  await user.type(teamSeats, '10')
  expect(teamSeats).toHaveAttribute('aria-invalid', 'false')

  await user.clear(seatTokens)
  await user.type(seatTokens, '1001')
  expect(seatTokens).toHaveAttribute('aria-invalid', 'true')
  expect(
    screen.getByText('Coding Plan seat token limit must be between 0 and 1000')
  ).toHaveAttribute('role', 'alert')
  await user.clear(seatTokens)
  await user.type(seatTokens, '3')

  // 超过订阅并发上限（4）与未启用团队分组两种拒绝。
  await user.clear(seatConcurrency)
  await user.type(seatConcurrency, '5')
  expect(seatConcurrency).toHaveAttribute('aria-invalid', 'true')
  expect(
    screen.getByText(
      'Coding Plan seat concurrency limit cannot exceed the subscription concurrency limit'
    )
  ).toHaveAttribute('role', 'alert')
  expect(save).toBeDisabled()

  await user.clear(teamSeats)
  await user.type(teamSeats, '0')
  await user.clear(seatConcurrency)
  await user.type(seatConcurrency, '2')
  expect(seatConcurrency).toHaveAttribute('aria-invalid', 'true')
  expect(
    screen.getByText('Coding Plan seat concurrency limit requires team seats')
  ).toHaveAttribute('role', 'alert')
  expect(save).toBeDisabled()
  expect(updateCodingPlanAdmin).not.toHaveBeenCalled()
})

it('can turn a team plan back into an individual plan', async () => {
  const user = userEvent.setup()
  vi.mocked(updateCodingPlanAdmin).mockResolvedValue(
    makePlan({
      coding_team_seats: 0,
      coding_seat_token_limit: 0,
      coding_seat_concurrency_limit: 0,
    })
  )
  renderSection(
    makePayload({
      plans: [
        makePlan({
          coding_team_seats: 10,
          coding_seat_token_limit: 3,
          coding_seat_concurrency_limit: 2,
          coding_token_limit: 30,
        }),
      ],
    })
  )

  const teamSeats = await screen.findByLabelText('Team group count')
  const seatConcurrency = screen.getByLabelText(
    'Default per-group concurrency limit'
  )
  await user.clear(teamSeats)
  await user.type(teamSeats, '0')
  await user.clear(seatConcurrency)
  await user.type(seatConcurrency, '0')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() =>
    expect(updateCodingPlanAdmin).toHaveBeenCalledWith(
      1,
      expect.objectContaining({
        coding_team_seats: 0,
        coding_seat_concurrency_limit: 0,
        coding_seat_token_limit: 3,
      })
    )
  )
})
