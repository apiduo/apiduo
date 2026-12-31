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
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import {
  getSubscriptionPayOrderStatus,
  paySubscriptionBalance,
  paySubscriptionEpay,
  paySubscriptionStripe,
} from '@/features/subscriptions/api'
import { useTopupInfo } from '@/features/wallet/hooks/use-topup-info'
import { formatTimestampToDate } from '@/lib/format'
import type { TopupInfo } from '@/features/wallet/types'
import { api, getSelf } from '@/lib/api'

import { inviteSelf } from '../../lib/__tests__/invite-fixtures'
import type { CodingPlanRelation } from '../../lib/plan-relation'
import type { CodingPlanPublicView } from '../../types'
import { CodingPlanPurchaseDialog } from '../coding-plan-purchase-dialog'

vi.mock('@/features/wallet/hooks/use-topup-info', () => ({
  useTopupInfo: vi.fn(),
}))
vi.mock('@/lib/api', () => ({
  getSelf: vi.fn(),
  api: { get: vi.fn(), post: vi.fn() },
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
    relation?: CodingPlanRelation
    currentPlanTitle?: string
    currentEndTime?: number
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
        relation={props.relation}
        currentPlanTitle={props.currentPlanTitle}
        currentEndTime={props.currentEndTime}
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
  vi.mocked(api.get)
    .mockReset()
    .mockResolvedValue({
      data: { success: true, data: { ...inviteSelf, enabled: false } },
    })
  vi.mocked(api.post).mockReset()
  vi.mocked(getSelf).mockReset()
  vi.mocked(paySubscriptionBalance).mockReset()
  vi.mocked(paySubscriptionStripe).mockReset()
  vi.mocked(paySubscriptionEpay).mockReset()
  vi.mocked(getSubscriptionPayOrderStatus).mockReset()
})

function offerCoupons() {
  vi.mocked(getSelf).mockResolvedValue({
    success: true,
    data: { quota: 100000000 },
  })
  vi.mocked(useTopupInfo).mockReturnValue({
    topupInfo: {
      ...makeTopupInfo(),
      enable_online_topup: true,
      pay_methods: [
        { name: 'Alipay', type: 'alipay' },
        { name: 'WeChat Pay', type: 'wxpay' },
        { name: 'Other', type: 'other' },
      ],
    },
    presetAmounts: [],
    loading: false,
    refetch: vi.fn(),
  })
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/self')
        ? { ...inviteSelf, asset: 'coupon' }
        : {
            asset: 'coupon',
            coupons: [
              { id: 5, face_fen: 300, expires_at: 0, eligible_plan_ids: [1] },
              { id: 7, face_fen: 800, expires_at: 0, eligible_plan_ids: [1] },
            ],
          },
    },
  }))
  vi.mocked(api.post).mockResolvedValue({
    data: {
      success: true,
      data: {
        list_fen: 16000,
        discount_fen: 800,
        payable_fen: 15200,
        coupon_id: 7,
      },
    },
  })
}

describe('CodingPlanPurchaseDialog', () => {
  it('quotes the largest coupon and sends its ID to Alipay', async () => {
    offerCoupons()
    renderDialog(makePlan({ price_amount: 160 }))
    expect(await screen.findByText('¥152.00')).toBeVisible()
    expect(screen.getByRole('checkbox', { name: '-¥8.00' })).toBeChecked()
    expect(api.get).toHaveBeenCalledWith(
      '/api/apiduo/coding-plan/invite/coupons',
      expect.objectContaining({ params: { plan_id: 1 } })
    )
    expect(api.post).toHaveBeenCalledWith(
      '/api/apiduo/coding-plan/invite/quote',
      { plan_id: 1, coupon_id: 7 },
      expect.anything()
    )
    vi.mocked(api.post).mockResolvedValueOnce({
      data: {
        message: 'success',
        data: {
          pay_type: 'qr',
          provider: 'alipay',
          trade_no: 'DISCOUNT',
          amount: '152.00',
          qr_code: 'https://qr.alipay.com/test',
        },
      },
    })
    vi.mocked(getSubscriptionPayOrderStatus).mockResolvedValue({
      success: true,
      data: { trade_no: 'DISCOUNT', status: 'pending' },
    })
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Alipay' }))
    expect(api.post).toHaveBeenCalledWith('/api/subscription/epay/pay', {
      plan_id: 1,
      payment_method: 'alipay',
      coupon_id: 7,
    })
    expect(paySubscriptionEpay).not.toHaveBeenCalled()
    expect(await screen.findByText('Scan to Pay')).toBeVisible()
  })

  it('uses the latest coupon quote even when the default quote arrives last', async () => {
    offerCoupons()
    let finishDefault!: () => void
    vi.mocked(api.post)
      .mockReturnValueOnce(
        new Promise((resolve) => {
          finishDefault = () =>
            resolve({
              data: {
                success: true,
                data: {
                  list_fen: 16000,
                  discount_fen: 800,
                  payable_fen: 15200,
                  coupon_id: 7,
                },
              },
            })
        })
      )
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: {
            list_fen: 16000,
            discount_fen: 300,
            payable_fen: 15700,
            coupon_id: 5,
          },
        },
      })
    const user = userEvent.setup()
    renderDialog(makePlan({ price_amount: 160 }))
    expect(
      await screen.findByText('Checking the coupon discount…')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'WeChat Pay' })).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Pay with Balance' })
    ).toBeEnabled()
    await user.click(screen.getByRole('checkbox', { name: '-¥3.00' }))
    expect(await screen.findByText('¥157.00')).toBeVisible()
    await act(async () => finishDefault())
    expect(screen.queryByText('¥152.00')).not.toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: '-¥8.00' })).not.toBeChecked()
    vi.mocked(api.post).mockResolvedValueOnce({
      data: { success: false, message: 'declined' },
    })
    await user.click(screen.getByRole('button', { name: 'WeChat Pay' }))
    expect(api.post).toHaveBeenLastCalledWith('/api/subscription/epay/pay', {
      plan_id: 1,
      payment_method: 'wxpay',
      coupon_id: 5,
    })
    expect(paySubscriptionEpay).not.toHaveBeenCalled()
  })

  it('clears the discount for ineligible plans and resets opt-out when reopened', async () => {
    offerCoupons()
    const user = userEvent.setup()
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const tree = (id: number, open = true) => (
      <QueryClientProvider client={client}>
        <CodingPlanPurchaseDialog
          open={open}
          plan={makePlan({ id, price_amount: 160 })}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>
    )
    const { rerender } = render(tree(1))
    await screen.findByText('¥152.00')
    rerender(tree(2))
    expect(screen.queryByText('Total after coupon')).not.toBeInTheDocument()
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Alipay' })).toBeEnabled()
    rerender(tree(1))
    await screen.findByText('¥152.00')
    await user.click(screen.getByRole('checkbox', { name: '-¥8.00' }))
    rerender(tree(1, false))
    rerender(tree(1))
    expect(await screen.findByText('¥152.00')).toBeVisible()
  })

  it('respects an explicit opt-out instead of reselecting the largest coupon', async () => {
    offerCoupons()
    vi.mocked(paySubscriptionEpay).mockResolvedValue({
      success: false,
      message: 'declined',
    })
    const user = userEvent.setup()
    renderDialog(makePlan({ price_amount: 160 }))
    await screen.findByText('¥152.00')
    await user.click(screen.getByRole('checkbox', { name: '-¥8.00' }))
    expect(screen.queryByText('Total after coupon')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'WeChat Pay' }))
    expect(paySubscriptionEpay).toHaveBeenCalledWith({
      plan_id: 1,
      payment_method: 'wxpay',
    })
  })

  it('falls back to the original order when the quote rejects a coupon', async () => {
    offerCoupons()
    vi.mocked(api.post).mockResolvedValue({
      data: { success: false, message: 'Coupon has expired or is unavailable' },
    })
    vi.mocked(paySubscriptionEpay).mockResolvedValue({
      success: false,
      message: 'declined',
    })
    renderDialog(makePlan({ price_amount: 160 }))
    const coupon = await screen.findByRole('checkbox', { name: '-¥8.00' })
    await waitFor(() => expect(coupon).not.toBeChecked())
    expect(screen.getByText(/The full price is shown/)).toBeVisible()
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Alipay' }))
    expect(paySubscriptionEpay).toHaveBeenCalledWith({
      plan_id: 1,
      payment_method: 'alipay',
    })
    expect(api.post).toHaveBeenCalledTimes(1)
  })

  it('keeps the full balance price and other providers independent of the coupon', async () => {
    offerCoupons()
    vi.mocked(paySubscriptionBalance).mockResolvedValue({ success: true })
    vi.mocked(paySubscriptionEpay).mockResolvedValue({
      success: false,
      message: 'declined',
    })
    const user = userEvent.setup()
    renderDialog(makePlan({ price_amount: 160 }))
    await screen.findByText('¥152.00')
    await user.click(screen.getByRole('button', { name: 'Other' }))
    expect(paySubscriptionEpay).toHaveBeenCalledWith({
      plan_id: 1,
      payment_method: 'other',
    })
    await user.click(screen.getByRole('button', { name: 'Pay with Balance' }))
    expect(paySubscriptionBalance).toHaveBeenCalledWith({
      plan_id: 1,
      expected_price: 160,
    })
  })

  it('shows the inviter and configured hold period without offering coupons for quota credits', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: {
        success: true,
        data: {
          ...inviteSelf,
          linked: true,
          inviter: { name: 'Joe**' },
          config: { ...inviteSelf.config, hold_days: 9 },
        },
      },
    })
    vi.mocked(getSelf).mockResolvedValue({ success: true, data: { quota: 0 } })
    renderDialog(makePlan())
    expect(await screen.findByText('Referred by Joe**')).toBeVisible()
    expect(screen.getByText(/Invite credits arrive 9 days/)).toBeVisible()
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
  })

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
      expect(paySubscriptionBalance).toHaveBeenCalledWith({
        plan_id: 1,
        expected_price: 99,
      })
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

    // 支付方式直接是按钮：点击「支付宝」即下单（不再经过下拉选择 + Pay 两步）。
    const alipayButton = await screen.findByRole('button', { name: '支付宝' })
    await user.click(alipayButton)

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

  it('starts an epay payment directly from the clicked method button', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 60000000 },
    })
    vi.mocked(useTopupInfo).mockReturnValue({
      topupInfo: {
        ...makeTopupInfo(),
        enable_online_topup: true,
        pay_methods: [
          { name: '支付宝', type: 'alipay' },
          { name: '微信支付', type: 'wxpay' },
        ],
      },
      presetAmounts: [],
      loading: false,
      refetch: vi.fn(),
    })
    vi.mocked(paySubscriptionEpay).mockResolvedValue({
      success: true,
      message: 'success',
      url: 'https://pay.example.com/submit',
    })
    // jsdom 不实现表单提交导航：拦截 submit 以便断言。
    const submitSpy = vi
      .spyOn(HTMLFormElement.prototype, 'submit')
      .mockImplementation(() => undefined)
    try {
      const user = userEvent.setup()
      renderDialog(
        makePlan({ supports_stripe: false, allow_balance_pay: false })
      )

      const wxpay = await screen.findByRole('button', { name: '微信支付' })
      await user.click(wxpay)

      await waitFor(() =>
        expect(paySubscriptionEpay).toHaveBeenCalledWith({
          plan_id: 1,
          payment_method: 'wxpay',
        })
      )
      expect(
        screen.queryByRole('button', { name: 'Pay' })
      ).not.toBeInTheDocument()
      await waitFor(() => expect(submitSpy).toHaveBeenCalledTimes(1))
    } finally {
      submitSpy.mockRestore()
    }
  })

  it('explains that the current subscription stays active when upgrading', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 0 },
    })
    renderDialog(makePlan(), {
      relation: 'upgrade',
      currentPlanTitle: 'Lite',
      currentEndTime: 1702592000,
    })

    expect(
      await screen.findByText(/New subscription starts immediately/)
    ).toHaveTextContent(/Lite/)
    // Date is rendered in the viewer's local timezone (formatTimestampToDate); compute
    // the expected date string with the same formatter so CI (UTC) and local (UTC+8) agree.
    const expectedDate = formatTimestampToDate(1702592000).slice(0, 10)
    expect(
      screen.getByText(/New subscription starts immediately/)
    ).toHaveTextContent(expectedDate)
  })

  it('does not show the carry-over notice for a first purchase', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 0 },
    })
    renderDialog(makePlan(), { relation: 'new' })

    expect(
      await screen.findByRole('button', { name: 'Pay with Balance' })
    ).toBeInTheDocument()
    expect(
      screen.queryByText(/New subscription starts immediately/)
    ).not.toBeInTheDocument()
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

  it('shows concurrency and rate limits in the plan summary without token limit noise', async () => {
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
    expect(screen.queryByText('Token limit')).not.toBeInTheDocument()
  })

  it('shows no 5-hour limit when the plan has no short window cap', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 60000000 },
    })
    renderDialog(
      makePlan({
        coding_window_5h_quota: 45,
        coding_window_week_quota: 45,
      })
    )

    expect(await screen.findByText('No 5-hour limit')).toBeInTheDocument()
    expect(screen.queryByText(/^Short window quota \(/)).not.toBeInTheDocument()
  })

  it('does not list independent Waffo gateways as Epay methods', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 0 },
    })
    vi.mocked(useTopupInfo).mockReturnValue({
      topupInfo: {
        ...makeTopupInfo(),
        enable_online_topup: true,
        enable_waffo_pancake_topup: true,
        pay_methods: [
          { type: 'waffo_pancake', name: 'Waffo Pancake' },
          { type: 'alipay', name: 'Alipay' },
        ],
      },
      presetAmounts: [],
      loading: false,
      refetch: vi.fn(),
    })
    renderDialog(makePlan({ supports_waffo_pancake: true }))

    expect(await screen.findByRole('button', { name: 'Alipay' })).toBeVisible()
    // 后端会把 waffo_pancake 追加进 pay_methods；它只能有独立的 Pancake 按钮，不能重复。
    expect(
      screen.getAllByRole('button', { name: 'Waffo Pancake' })
    ).toHaveLength(1)
  })

  it('ignores a late payment response after switching to another plan', async () => {
    vi.mocked(getSelf).mockResolvedValue({
      success: true,
      data: { quota: 60000000 },
    })
    let resolvePay: (value: {
      success: boolean
      message: string
    }) => void = () => {}
    vi.mocked(paySubscriptionBalance).mockReturnValue(
      new Promise((resolve) => {
        resolvePay = resolve
      })
    )
    const onPurchased = vi.fn()
    const onOpenChange = vi.fn()
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const planA = makePlan({ id: 1, title: 'Lite' })
    const planB = makePlan({ id: 2, title: 'Pro' })
    const tree = (plan: CodingPlanPublicView) => (
      <QueryClientProvider client={client}>
        <CodingPlanPurchaseDialog
          open
          onOpenChange={onOpenChange}
          plan={plan}
          onPurchased={onPurchased}
        />
      </QueryClientProvider>
    )
    const { rerender } = render(tree(planA))
    const payButton = await screen.findByRole('button', {
      name: 'Pay with Balance',
    })
    await waitFor(() => expect(payButton).toBeEnabled())
    await userEvent.setup().click(payButton)
    await waitFor(() => expect(paySubscriptionBalance).toHaveBeenCalledTimes(1))

    // 弹窗保持挂载、切换成另一个套餐：A 的迟到响应不能把 B 的弹窗关掉或触发 A 的回调。
    rerender(tree(planB))
    await act(async () => {
      resolvePay({ success: true, message: 'success' })
      await Promise.resolve()
    })
    expect(onPurchased).not.toHaveBeenCalled()
    expect(onOpenChange).not.toHaveBeenCalledWith(false)
  })
})
