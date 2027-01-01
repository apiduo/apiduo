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
import { beforeEach, expect, it, vi } from 'vitest'

import { getSitePoolBalances } from '../../api'
import { SitePoolBalanceOverview } from '../site-pool-balance-overview'

vi.mock('../../api', async (original) => ({
  ...(await original<typeof import('../../api')>()),
  getSitePoolBalances: vi.fn(),
}))

vi.mock('../../lib/currency', () => ({
  useCodingPlanMoney: () => ({
    creditMode: true,
    formatQuota: (v: number) => String(Math.round(v / 50000)),
    formatPrice: (v: number) => `¥${v}`,
    unitLabel: '积分',
  }),
}))

beforeEach(() => {
  vi.mocked(getSitePoolBalances).mockReset()
})

function renderOverview() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <SitePoolBalanceOverview siteKey='workbuddy' />
    </QueryClientProvider>
  )
}

it('renders independent pools, total credits and expiry alert for top-up pool', async () => {
  vi.mocked(getSitePoolBalances).mockResolvedValue({
    site_key: 'workbuddy',
    quota_per_credit: 50000,
    total_amount: 67000 * 50000,
    total_used: 3000 * 50000,
    total_remaining: 64000 * 50000,
    subscription_remaining: 20000 * 50000,
    yearly_remaining: 0,
    topup_remaining: 44000 * 50000,
    expiring_soon_quota: 30000 * 50000,
    expiring_soon_days: 3,
    next_expiry_at: 1700260000,
    recent_daily_avg: 1000 * 50000,
    pools: [
      {
        subscription_id: 101, plan_id: 69, plan_title: '月付', pool_kind: 'subscription',
        quota_per_credit: 50000, amount_total: 20000 * 50000, amount_used: 0, remaining: 20000 * 50000,
        percent_used: 0, start_time: 1700000000, end_time: 1702600000, days_remaining: 30,
        expiring_soon: false, expiring_soon_quota: 0, recent_consumed: 0, recent_window_days: 14,
        daily_avg: 0, estimated_days_left: 0, priority_rank: 1,
      },
      {
        subscription_id: 202, plan_id: 73, plan_title: '标准加量包', pool_kind: 'topup',
        quota_per_credit: 50000, amount_total: 47000 * 50000, amount_used: 3000 * 50000, remaining: 44000 * 50000,
        percent_used: 6.4, start_time: 1698000000, end_time: 1700260000, days_remaining: 3,
        expiring_soon: true, expiring_soon_quota: 30000 * 50000, recent_consumed: 7000 * 50000, recent_window_days: 14,
        daily_avg: 500 * 50000, estimated_days_left: 88, priority_rank: 3,
      },
    ],
  })

  renderOverview()

  expect(await screen.findByTestId('pool-total-remaining')).toHaveTextContent('64,000')
  const subCard = screen.getByTestId('pool-balance-card-subscription')
  const topCard = screen.getByTestId('pool-balance-card-topup')
  expect(subCard).toBeTruthy()
  expect(topCard).toBeTruthy()
  expect(screen.getByTestId('pool-expiry-alert')).toHaveTextContent('30,000')
  // Pool order in DOM follows monthly before topup
  const cards = screen.getAllByTestId(/pool-balance-card-/)
  expect(cards.map((el) => el.getAttribute('data-testid'))).toEqual([
    'pool-balance-card-subscription',
    'pool-balance-card-topup',
  ])
})

it('renders nothing outside credit mode', () => {
  vi.doMock('../../lib/currency', () => ({
    useCodingPlanMoney: () => ({ creditMode: false }),
  }))
  vi.mocked(getSitePoolBalances).mockResolvedValue({
    site_key: '', quota_per_credit: 50000, total_amount: 0, total_used: 0, total_remaining: 0,
    subscription_remaining: 0, yearly_remaining: 0, topup_remaining: 0,
    expiring_soon_quota: 0, expiring_soon_days: 0, next_expiry_at: 0, recent_daily_avg: 0, pools: [],
  })
  const { container } = renderOverview()
  expect(container.querySelector('[data-testid="site-pool-balance-overview"]')).toBeNull()
})
