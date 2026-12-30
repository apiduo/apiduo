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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { z } from 'zod'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { UsersProvider } from '../../components/users-provider'
import type { UserDomainDescriptor, UserDomainRow } from '../types'
import { UsersDomainTable } from '../users-domain-table'

const mockState = vi.hoisted(() => ({
  domains: [] as UserDomainDescriptor[],
  items: [] as UserDomainRow[],
  lastParams: undefined as unknown,
}))

vi.mock('../api', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../api')>()
  return {
    ...mod,
    getUserDomainDirectory: vi.fn(async () => {
      if ((mockState as { failDir?: boolean }).failDir) {
        throw new Error('directory unavailable')
      }
      return mockState.domains
    }),
    getUsersWithDomains: vi.fn(async (params) => {
      mockState.lastParams = params
      return {
        items: mockState.items,
        total: mockState.items.length,
        page: 1,
        page_size: 20,
      }
    }),
    getUserDomainDetail: vi.fn(async (domainId: string) => ({
      domain_id: domainId,
      available: true,
      stats: [{ label: '近期已支付金额', display_text: '¥328.00' }],
      sections: [
        {
          kind: 'pools',
          title: '配额池汇总（按单位 + 池层级守恒）',
          note: '不同量纲不互相折算',
          pools: [
            {
              unit_code: 'image_count',
              pool_tier: 'basic',
              title: '池 basic · 张',
              used: 82,
              held: 3,
              total: 100,
              percent: 85,
              pool_kind: 'quota_pool',
              status: 'active',
            },
          ],
        },
      ],
      notes: [],
    })),
    executeUserDomainAction: vi.fn(async () => '已发放 500 点'),
  }
})

vi.mock('@/features/users/api', () => ({
  getGroups: vi.fn(async () => ({ success: true, data: ['default'] })),
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

const walletDomain: UserDomainDescriptor = {
  id: 'wallet',
  kind: 'wallet',
  name: 'Wallet balance and pay-as-you-go usage',
  icon: 'wallet',
  order: 10,
  column_default: true,
  has_custom_panel: false,
  enabled: true,
  filters: [
    { value: 'low_balance', label: 'Wallet balance low (< $2)' },
    { value: 'has_balance', label: 'Wallet has balance' },
  ],
}

const tokenPlanDomain: UserDomainDescriptor = {
  id: 'token_plan',
  kind: 'plan',
  name: 'Token Plan',
  icon: 'zap',
  order: 20,
  column_default: true,
  has_custom_panel: true,
  enabled: true,
  filters: [{ value: 'active', label: 'Active Token Plan' }],
}

const studioDomains: UserDomainDescriptor[] = [
  {
    id: 'ledger:hub_future',
    kind: 'ledger',
    name: '未来工作台',
    icon: 'sparkles',
    order: 100,
    column_default: true,
    has_custom_panel: false,
    enabled: true,
    filters: [{ value: 'has_active', label: '有生效权益' }],
    actions: [
      {
        action_key: 'grant_compensation',
        label: '客服补偿配额',
        style: 'default',
        require_scope: 'billing:write',
        fields: [
          {
            name: 'amount',
            label: '发放数量',
            type: 'integer',
            required: true,
          },
        ],
      },
    ],
  },
  {
    id: 'ledger:img_main',
    kind: 'ledger',
    name: '图片站',
    icon: 'image',
    order: 110,
    column_default: true,
    has_custom_panel: false,
    enabled: true,
    filters: [{ value: 'has_active', label: '有生效权益' }],
  },
  {
    id: 'ledger:vid_main',
    kind: 'ledger',
    name: '视频站',
    icon: 'video',
    order: 120,
    column_default: true,
    has_custom_panel: false,
    enabled: true,
    filters: [{ value: 'has_active', label: '有生效权益' }],
  },
]

function TestRouterHost() {
  const rootRoute = createRootRoute()
  const usersRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/_authenticated/users/',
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
        })
        .parse(search),
    component: () => (
      <UsersProvider>
        <UsersDomainTable />
      </UsersProvider>
    ),
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([usersRoute]),
    history: createMemoryHistory({
      initialEntries: ['/_authenticated/users/'],
    }),
  })
  return <RouterProvider router={router} />
}

function renderTable() {
  return render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <TestRouterHost />
    </QueryClientProvider>
  )
}

describe('UsersDomainTable multi-domain extensibility', () => {
  beforeEach(() => {
    vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 1,
      },
    })
  })

  afterEach(() => {
    cleanup()
    window.localStorage.clear()
  })

  it('renders wallet + Token Plan defaults when Studio external ledger is not configured', async () => {
    mockState.domains = [walletDomain, tokenPlanDomain]
    mockState.items = [
      {
        id: 1,
        username: 'coding-user',
        group: 'default',
        role: 1,
        status: 1,
        quota: 1000000,
        used_quota: 500000,
        request_count: 12,
        coding: null,
      },
    ]
    renderTable()
    await screen.findByText('coding-user')
    expect(screen.getByText('Token Plan')).toBeTruthy()
    expect(screen.getByRole('combobox', { name: 'Token Plan' })).toBeTruthy()
    expect(screen.queryByRole('combobox', { name: '图片站' })).toBeNull()
  })

  it('renders multiple Studio site domains and native units without mixing, and opens site-specific detail', async () => {
    mockState.domains = [walletDomain, tokenPlanDomain, ...studioDomains]
    mockState.items = [
      {
        id: 2,
        username: 'creator-chan',
        group: 'default',
        role: 1,
        status: 1,
        quota: 2500000,
        used_quota: 800000,
        request_count: 33,
        domain_summaries: {
          wallet: {
            domain: 'wallet',
            kind: 'wallet',
            active: true,
            status: 'ok',
            headline: '钱包',
            percent: null,
          },
          'ledger:hub_future': {
            domain: 'ledger:hub_future',
            kind: 'ledger',
            active: true,
            status: 'ok',
            headline: '点配额',
            primary_text: '1,250 点',
            sub_text: '可用 / 共 2,000 点',
            percent: 37,
            metrics: [{ label: '近7天任务', value: 18 }],
          },
          'ledger:img_main': {
            domain: 'ledger:img_main',
            kind: 'ledger',
            active: true,
            status: 'ok',
            headline: '张配额',
            primary_text: '18 张',
            sub_text: '可用 / 共 100 张',
            percent: 82,
          },
          'ledger:vid_main': {
            domain: 'ledger:vid_main',
            kind: 'ledger',
            active: true,
            status: 'warning',
            headline: '秒配额',
            primary_text: '90 秒',
            percent: 88,
          },
        },
      },
    ]

    renderTable()

    await screen.findByText('1,250 点')
    expect(screen.getByText('18 张')).toBeTruthy()
    // 外部站点筛选器收纳在「展开筛选」面板中，展开后全部可用
    expect(screen.queryByRole('combobox', { name: '未来工作台' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: /Expand|展开/i }))
    expect(
      await screen.findByRole('combobox', { name: '未来工作台' })
    ).toBeTruthy()
    expect(screen.getByRole('combobox', { name: '图片站' })).toBeTruthy()
    expect(screen.getByRole('combobox', { name: '视频站' })).toBeTruthy()

    await userEvent.click(screen.getByRole('button', { name: /未来工作台/ }))
    await waitFor(() => {
      expect(screen.getByText('配额池汇总（按单位 + 池层级守恒）')).toBeTruthy()
    })
    expect(screen.getByText('客服补偿配额')).toBeTruthy()
    expect(screen.getByText('¥328.00')).toBeTruthy()
  })

  it('passes domain_filters for colon-containing site IDs to API', async () => {
    mockState.domains = [walletDomain, tokenPlanDomain, studioDomains[1]]
    mockState.items = []
    renderTable()
    await screen.findByText('Token Plan')
    await userEvent.click(screen.getByRole('button', { name: /Expand|展开/i }))
    const filterCombo = await screen.findByRole('combobox', { name: '图片站' })
    await userEvent.click(filterCombo)
    const option = await screen.findByRole('option', { name: '有生效权益' })
    await userEvent.click(option)
    await waitFor(() => {
      const params = mockState.lastParams as {
        domainFilters?: Record<string, string>
      }
      expect(params?.domainFilters?.['ledger:img_main']).toBe('has_active')
    })
  })

  it('falls back to built-in wallet and Token Plan columns when directory API fails', async () => {
    ;(mockState as { failDir?: boolean }).failDir = true
    mockState.items = [
      {
        id: 99,
        username: 'resilient-user',
        group: 'default',
        role: 1,
        status: 1,
        quota: 1000000,
        used_quota: 100,
        request_count: 1,
      },
    ]
    try {
      renderTable()
      await screen.findByText('resilient-user')
      expect(screen.getByRole('combobox', { name: 'Token Plan' })).toBeTruthy()
    } finally {
      ;(mockState as { failDir?: boolean }).failDir = false
    }
  })

  it('falls back to built-in wallet and Token Plan columns when directory API fails', async () => {
    ;(mockState as { failDir?: boolean }).failDir = true
    mockState.items = [
      {
        id: 99,
        username: 'resilient-user',
        group: 'default',
        role: 1,
        status: 1,
        quota: 1000000,
        used_quota: 100,
        request_count: 1,
      },
    ]
    try {
      renderTable()
      await screen.findByText('resilient-user')
      expect(screen.getByRole('combobox', { name: 'Token Plan' })).toBeTruthy()
    } finally {
      ;(mockState as { failDir?: boolean }).failDir = false
    }
  })
})
