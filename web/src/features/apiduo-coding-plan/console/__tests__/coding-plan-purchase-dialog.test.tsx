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
  getSubscriptionPayOrderStatus,
  paySubscriptionBalance,
  paySubscriptionEpay,
  paySubscriptionStripe,
} from '@/features/subscriptions/api'
import { useTopupInfo } from '@/features/wallet/hooks/use-topup-info'
import type { TopupInfo } from '@/features/wallet/types'
import { getSelf } from '@/lib/api'

import type { CodingPlanPublicView } from '../../types'
import { CodingPlanPurchaseDialog } from '../coding-plan-purchase-dialog'

vi.mock('@/features/wallet/hooks/use-topup-info', () => ({
  useTopupInfo: vi.fn(),
}))
vi.mock('@/lib/api', () => ({
  getSelf: vi.fn(),
}))
vi.mock('@/features/subscriptions/api', () => ({
  paySubscriptionBalance: vi.fn(),
  paySubscriptionStripe: vi.fn(),
  paySubscriptionCreem: vi.fn(),
  paySubscriptionWaffoPancake: vi.fn(),
  paySubscriptionEpay: vi.fn(),
  getSubscriptionPayOrderStatus: vi.fn(),
}))

function makePlan(
  overrides: Partial<CodingPlanPublicView> = {}
): CodingPlanPublicView {
  return {
    id: 1,
    title: 'Pro',
    subtitle: 'For full-time coding',
    price_amount: 99,
    currency: 'USD',
    total_amount: 120,
    sort_order: 20,
    coding_protocols: ['/v1/messages'],
    coding_model_prefixes: ['codex*'],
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
    ...overrides,
  }
}

function makeTopupInfo(): TopupInfo {
  return {
    enable_online_topup: false,
    enable_stripe_topup: true,
    enable_creem_topup: false,
    enable_waffo_pancake_topup: false,
    pay_methods: [],
    min_topup: 1,
    stripe_min_topup: 1,
    amount_options: [],
    discount: {},
  }
}

function renderDialog(
  plan: CodingPlanPublicView,
  props: {
    onPurchased?: () => void | Promise<void>
    onOpenChange?: (open: boolean) => void
  } = {}
) {
  const onOpenChange = props.onOpenChange ?? vi.fn()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const view = render(
    <QueryClientProvider client={client}>
      <CodingPlanPurchaseDialog
        open
        onOpenChange={onOpenChange}
        plan={plan}
        onPurchased={props.onPurchased}
      />
    </QueryClientProvider>
  )
  return { ...view, onOpenChange }
}

beforeEach(() => {
  vi.mocked(useTopupInfo).mockReturnValue({
    topupInfo: makeTopupInfo(),
    presetAmounts: [],
    loading: false,
    refetch: vi.fn(),
  })
  vi.mocked(getSelf).mockReset()
  vi.mocked(paySubscriptionBalance).mockReset()
  vi.mocked(paySubscriptionStripe).mockReset()
  vi.mocked(paySubscriptionEpay).mockReset()
  vi.mocked(getSubscriptionPayOrderStatus).mockReset()
})

describe('CodingPlanPurchaseDialog', () => {
  it('pays with balance, notifies the console and closes', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 60000000 },
    })
    vi.mocked(paySubscriptionBalance).mockResolvedValue({
      success: true,
      message: 'success',
    })
    const onPurchased = vi.fn()
    const user = userEvent.setup()
    const { onOpenChange } = renderDialog(makePlan(), { onPurchased })

    expect(await screen.findByText('Purchase Token Plan')).toBeInTheDocument()
    const payButton = screen.getByRole('button', { name: 'Pay with Balance' })
    await waitFor(() => expect(payButton).toBeEnabled())

    await user.click(payButton)

    await waitFor(() =>
      expect(paySubscriptionBalance).toHaveBeenCalledWith({ plan_id: 1 })
    )
    expect(onPurchased).toHaveBeenCalledTimes(1)
    expect(onOpenChange).toHaveBeenCalledWith(false)
    expect(screen.queryByText('Insufficient balance')).not.toBeInTheDocument()
  })

  it('shows Stripe when the plan and gateway both support it', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 0 },
    })
    vi.mocked(paySubscriptionStripe).mockResolvedValue({
      success: true,
      message: 'success',
      data: { pay_link: 'https://pay.example.com/session' },
    })
    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
    const user = userEvent.setup()
    renderDialog(makePlan())

    const stripe = await screen.findByRole('button', { name: 'Stripe' })
    await user.click(stripe)

    await waitFor(() =>
      expect(paySubscriptionStripe).toHaveBeenCalledWith({ plan_id: 1 })
    )
    expect(openSpy).toHaveBeenCalledWith(
      'https://pay.example.com/session',
      '_blank'
    )
    openSpy.mockRestore()
  })

  it('disables balance when the wallet balance is insufficient', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 100 },
    })
    renderDialog(makePlan())

    expect(await screen.findByText('Insufficient balance')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Pay with Balance' })
    ).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Stripe' })).toBeEnabled()
  })

  it('disables checkout when the purchase limit is reached', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 60000000 },
    })
    renderDialog(makePlan({ max_purchase_per_user: 1, purchased_count: 1 }))

    expect(
      await screen.findByText('Purchase limit reached (1/1)')
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Pay with Balance' })
    ).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Stripe' })).toBeDisabled()
  })

  it('opens the QR dialog when the official Alipay gateway answers with qr_code', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 60000000 },
    })
    vi.mocked(useTopupInfo).mockReturnValue({
      topupInfo: {
        ...makeTopupInfo(),
        enable_online_topup: true,
        enable_alipay_topup: true,
        pay_methods: [{ name: '支付宝', type: 'alipay' }],
      },
      presetAmounts: [],
      loading: false,
      refetch: vi.fn(),
    })
    vi.mocked(paySubscriptionEpay).mockResolvedValue({
      success: true,
      message: 'success',
      url: undefined,
      data: {
        pay_type: 'qr',
        provider: 'alipay',
        trade_no: 'SUBQR1',
        amount: '99.00',
        qr_code: 'https://qr.alipay.com/bax00000000000000000000000',
      },
    })
    vi.mocked(getSubscriptionPayOrderStatus).mockResolvedValue({
      success: true,
      data: { trade_no: 'SUBQR1', status: 'pending' },
    })
    const user = userEvent.setup()
    renderDialog(makePlan({ supports_stripe: false, allow_balance_pay: false }))

    const payButton = await screen.findByRole('button', { name: 'Pay' })
    await user.click(payButton)

    await waitFor(() =>
      expect(paySubscriptionEpay).toHaveBeenCalledWith({
        plan_id: 1,
        payment_method: 'alipay',
      })
    )
    expect(await screen.findByText('Scan to Pay')).toBeInTheDocument()
    await waitFor(() =>
      expect(getSubscriptionPayOrderStatus).toHaveBeenCalledWith('SUBQR1')
    )
  })

  it('hides providers that the plan does not support', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 60000000 },
    })
    renderDialog(
      makePlan({ supports_stripe: false, supports_waffo_pancake: false })
    )

    expect(
      await screen.findByRole('button', { name: 'Pay with Balance' })
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Stripe' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Waffo Pancake' })
    ).not.toBeInTheDocument()
  })

  it('shows concurrency, rate and token limits in the plan summary', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 60000000 },
    })
    renderDialog(
      makePlan({
        coding_concurrency_limit: 4,
        coding_rpm_limit: 60,
        coding_token_limit: 8,
      })
    )

    expect(await screen.findByText('Concurrency limit')).toBeInTheDocument()
    expect(screen.getByText('Requests per minute')).toBeInTheDocument()
    expect(screen.getByText('60')).toBeInTheDocument()
    expect(screen.getByText('Token limit')).toBeInTheDocument()
    expect(screen.getByText('8')).toBeInTheDocument()
  })
})
