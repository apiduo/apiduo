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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import zhOverlay from '@/i18n/apiduo/zh.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { UserCodingSubscriptionDetail } from '../types'
import { UserCodingSubscriptionCard } from '../user-coding-subscription-card'

const i18n = createInstance()
await i18n.init({
  lng: 'zh',
  resources: {
    zh: { translation: { ...zh.translation, ...zhOverlay.translation } },
  },
  initAsync: false,
})

function makeItem(
  overrides: Partial<UserCodingSubscriptionDetail['subscription']> = {}
): UserCodingSubscriptionDetail {
  return {
    subscription: {
      id: 3,
      user_id: 1902,
      plan_id: 7,
      amount_total: 10_000_000_000,
      amount_used: 2_499_870_484,
      start_time: 1798038033,
      end_time: 1800716433,
      status: 'active',
      source: 'balance',
      coding_enabled: true,
      coding_window_5h_quota: 2_500_000_000,
      coding_window_week_quota: 2_500_000_000,
      coding_concurrency_limit: 32,
      coding_token_limit: 32,
      coding_team_seats: 10,
      coding_seat_token_limit: 3,
      coding_seat_concurrency_limit: 0,
      coding_rpm_limit: 0,
      coding_reset_total: 0,
      coding_reset_used: 0,
      coding_gate_recovery: false,
      coding_last_reset_at: 0,
      ...overrides,
    },
    plan_title: 'Team',
    plan_enabled: true,
    plan_price_amount: 1999,
    effective_status: 'active',
    short_window_seconds: 18000,
    long_window_seconds: 604800,
    short_window_used: 810_563_356,
    long_window_used: 2_499_870_484,
    short_window_release_at: 0,
    short_window_reset_at: 0,
    long_window_release_at: 0,
    long_window_reset_at: 0,
    concurrency_active: 0,
    rpm_used: 0,
    gate_available: true,
    active_token_count: 2,
    used_seat_count: 1,
    usage_7d_quota: 1_000_000,
    usage_7d_requests: 100,
  }
}

async function renderCard(
  item: UserCodingSubscriptionDetail,
  onChanged = vi.fn()
) {
  render(
    <I18nextProvider i18n={i18n}>
      <UserCodingSubscriptionCard
        item={item}
        displayName='Token Plan'
        onChanged={onChanged}
      />
    </I18nextProvider>
  )
  return onChanged
}

beforeEach(() => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CNY',
      usdExchangeRate: 1,
    },
    codingPlanCurrency: { mode: 'CNY', rate: 1 },
  })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
})

it('代客重置：剩余卡数大于 0 时不展示自动补卡勾选，提交 grant_if_empty=false', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { granted: false } },
  })
  const onChanged = await renderCard(
    makeItem({ coding_reset_total: 2, coding_reset_used: 1 })
  )

  await user.click(screen.getByRole('button', { name: '重置窗口用量' }))
  const confirm = await screen.findByRole('alertdialog')
  expect(confirm).toHaveTextContent('窗口清窗次数: 1 / 2')
  expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()

  await user.click(await withinConfirmConfirmButton())
  await waitFor(() => {
    expect(post).toHaveBeenCalledWith(
      '/api/apiduo/admin/coding/subscriptions/3/reset',
      { grant_if_empty: false, reason: undefined }
    )
  })
  expect(onChanged).toHaveBeenCalled()
})

async function withinConfirmConfirmButton(): Promise<HTMLElement> {
  const dialog = screen.getByRole('alertdialog')
  const buttons = [...dialog.querySelectorAll('button')]
  const target = buttons.find((b) => b.textContent?.trim() === '重置窗口用量')
  if (!target) throw new Error('confirm button not found')
  return target
}

it('代客重置：无卡时默认勾选自动补卡并提交 grant_if_empty=true，取消勾选后禁用确认', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { granted: true } },
  })
  await renderCard(makeItem({ coding_reset_total: 0, coding_reset_used: 0 }))

  await user.click(screen.getByRole('button', { name: '重置窗口用量' }))
  await screen.findByRole('alertdialog')
  const checkbox = screen.getByRole('checkbox')
  expect(checkbox).toHaveAttribute('aria-checked', 'true')

  await user.click(checkbox)
  expect(checkbox).toHaveAttribute('aria-checked', 'false')
  const confirmBtn = await withinConfirmConfirmButton()
  expect(confirmBtn).toBeDisabled()

  // 重新勾选并填写原因后提交
  await user.click(checkbox)
  await user.type(screen.getByLabelText('原因（选填）'), '周限已满代客放开')
  await user.click(await withinConfirmConfirmButton())
  await waitFor(() => {
    expect(post).toHaveBeenCalledWith(
      '/api/apiduo/admin/coding/subscriptions/3/reset',
      { grant_if_empty: true, reason: '周限已满代客放开' }
    )
  })
})

it('代客重置：接口返回业务失败（success=false）时不关闭弹窗也不刷新', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: false,
      message: 'A window reset is already in progress',
      code: 'coding_gate_unavailable',
    },
  })
  const onChanged = await renderCard(makeItem({ coding_reset_total: 1 }))

  await user.click(screen.getByRole('button', { name: '重置窗口用量' }))
  await screen.findByRole('alertdialog')
  await user.click(await withinConfirmConfirmButton())

  await waitFor(() => {
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
  })
  expect(onChanged).not.toHaveBeenCalled()
})

it('renders site credit pool in credits unit with deduct action and hides window-only controls', async () => {
  const item = makeItem({
    site_key: 'workbuddy',
    quota_per_credit: 50_000,
    amount_total: 6_000 * 50_000,
    amount_used: 1_000 * 50_000,
  })
  item.pool_kind = 'topup'
  render(
    <I18nextProvider i18n={i18n}>
      <UserCodingSubscriptionCard
        item={item}
        displayName='Token Plan'
        onChanged={vi.fn()}
      />
    </I18nextProvider>
  )
  expect(screen.getByTestId('pool-deduct-btn-3')).toBeInTheDocument()
  expect(screen.getByText('积分加量包池')).toBeInTheDocument()
  expect(screen.getByText('作废整个池')).toBeInTheDocument()
  expect(screen.queryByText('重置窗口用量')).not.toBeInTheDocument()
  expect(screen.queryByText('赠送重置次数')).not.toBeInTheDocument()
})
