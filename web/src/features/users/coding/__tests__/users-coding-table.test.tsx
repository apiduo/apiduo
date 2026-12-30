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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { z } from 'zod'

import { TooltipProvider } from '@/components/ui/tooltip'
import zhOverlay from '@/i18n/apiduo/zh.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { UsersProvider } from '../../components/users-provider'
import { UsersCodingTable } from '../users-coding-table'

const clients: QueryClient[] = []
const i18n = createInstance()
await i18n.init({
  lng: 'zh',
  resources: {
    zh: { translation: { ...zh.translation, ...zhOverlay.translation } },
  },
  initAsync: false,
})

const usersPayload = [
  {
    id: 1909,
    username: '1874524491@qq.com',
    display_name: '1874524491@qq.com',
    role: 1,
    status: 1,
    quota: 0,
    used_quota: 201052754,
    request_count: 6128,
    group: 'default',
    coding: {
      active_count: 2,
      total_count: 2,
      plan_titles: 'Pro + Max',
      primary_sub_id: 4,
      primary_plan_id: 4,
      amount_total: 600000000,
      amount_used: 201998670,
      short_window_quota: 600000000,
      short_window_used: 19583616,
      short_window_seconds: 18000,
      short_window_pct: 3,
      long_window_quota: 600000000,
      long_window_used: 117991134,
      long_window_pct: 20,
      window_available: true,
      concurrency_limit: 24,
      concurrency_active: 1,
      token_active: 2,
      token_limit: 24,
      team_seats: 0,
      seats_used: 0,
      end_time: 1798000000,
      has_any_sub: true,
      all_time_used_quota: 201052754,
      peak_plan_title: 'Pro',
      peak_window_kind: 'short',
      peak_window_quota: 100000000,
      peak_window_used: 98000000,
      peak_window_pct: 98,
      peak_window_seconds: 18000,
    },
  },
  {
    id: 1999,
    username: 'wallet-only',
    display_name: 'wallet-only',
    role: 1,
    status: 1,
    quota: 10000000,
    used_quota: 2000000,
    request_count: 40,
    group: 'default',
    coding: null,
  },
]

async function renderPage() {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default'] } }
    }
    if (url === '/api/user/admin-coding') {
      return {
        data: {
          success: true,
          data: { items: usersPayload, total: 2, page: 1, page_size: 20 },
        },
      }
    }
    if (String(url).startsWith('/api/user/admin-coding/1909')) {
      return {
        data: {
          success: true,
          data: {
            enabled: true,
            display_name: 'Token Plan',
            active_count: 1,
            subscriptions: [
              {
                subscription: {
                  id: 4,
                  user_id: 1909,
                  plan_id: 4,
                  amount_total: 100000000,
                  amount_used: 99978117,
                  start_time: 1700000000,
                  end_time: 1800000000,
                  status: 'active',
                  source: 'order',
                  coding_enabled: true,
                  coding_window_5h_quota: 100000000,
                  coding_window_week_quota: 100000000,
                  coding_concurrency_limit: 8,
                  coding_token_limit: 8,
                  coding_team_seats: 0,
                  coding_seat_token_limit: 0,
                  coding_seat_concurrency_limit: 0,
                  coding_rpm_limit: 0,
                  coding_reset_total: 0,
                  coding_reset_used: 0,
                  coding_gate_recovery: false,
                  coding_last_reset_at: 0,
                },
                plan_title: 'Pro',
                plan_enabled: true,
                plan_price_amount: 49,
                effective_status: 'active',
                short_window_seconds: 18000,
                long_window_seconds: 604800,
                short_window_used: 19583616,
                long_window_used: 99978117,
                short_window_release_at: 1800000100,
                short_window_reset_at: 1800000200,
                long_window_release_at: 1800000300,
                long_window_reset_at: 1800000400,
                concurrency_active: 1,
                rpm_used: 0,
                gate_available: true,
                active_token_count: 0,
                used_seat_count: 0,
                usage_7d_quota: 99978117,
                usage_7d_requests: 6128,
              },
            ],
            tokens: [],
            wallet: {
              quota: 0,
              used_quota: 201052754,
              request_count: 6128,
              all_coding_used_quota: 201052754,
              regular_tokens_active: 0,
              regular_tokens_total: 0,
            },
            usage_7d_quota: 99978117,
            usage_7d_requests: 6128,
            usage_7d_available: true,
          },
        },
      }
    }
    return { data: { success: true, data: { plans: [] } } }
  })

  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const users = createRoute({
    getParentRoute: () => auth,
    path: 'users/',
    validateSearch: (search: Record<string, unknown>) =>
      z
        .object({
          page: z.number().optional().catch(1),
          pageSize: z.number().optional().catch(undefined),
          filter: z.string().optional().catch(''),
          status: z
            .array(z.enum(['-1', '1', '2']))
            .optional()
            .catch([]),
          role: z
            .array(z.enum(['1', '10', '100']))
            .optional()
            .catch([]),
          group: z.array(z.string()).optional().catch([]),
          coding_status: z.string().optional().catch(''),
        })
        .parse(search),
    component: () => (
      <TooltipProvider>
        <UsersProvider>
          <UsersCodingTable />
        </UsersProvider>
      </TooltipProvider>
    ),
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([users])]),
    history: createMemoryHistory({ initialEntries: ['/users/'] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText('wallet-only')
  return { get }
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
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
  clients.splice(0).forEach((c) => c.clear())
  useAuthStore.getState().auth.reset()
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
})

it('shows multiple active plans and strips Token Plan consumption from wallet usage', async () => {
  await renderPage()
  expect(await screen.findByText('Pro + Max')).toBeInTheDocument()
  expect(screen.getByText('2 份生效套餐')).toBeInTheDocument()
  expect(screen.getByText('仅钱包按量')).toBeInTheDocument()
  // user 1909 used_quota 全部来自套餐，按量已用应显示 ¥0（而不是 ¥402.11）
  expect(screen.getAllByText('按量已用')[0].parentElement).toHaveTextContent(
    '¥0'
  )
  expect(screen.getAllByText('按量已用')[1].parentElement).toHaveTextContent(
    '¥4'
  )
})

it('opens Token Plan detail drawer from a user row and renders real subscription rules', async () => {
  const user = userEvent.setup()
  await renderPage()
  await user.click(
    screen.getByRole('button', {
      name: /1874524491@qq\.com 的 Token Plan 详情/,
    })
  )
  const dialog = await screen.findByRole('dialog')
  await waitFor(() => {
    expect(
      within(dialog).getByText('Token Plan 与钱包概览')
    ).toBeInTheDocument()
  })
  expect(await within(dialog).findByText('套餐周期总额度')).toBeInTheDocument()
  expect(within(dialog).getByText(/短窗限制已豁免/)).toBeInTheDocument()
  expect(
    within(dialog).queryByRole('button', { name: /重置额度/ })
  ).not.toBeInTheDocument()
})
