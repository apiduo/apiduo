import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  createCodingPlanToken,
  getCodingPlanCatalog,
  getCodingPlanStatus,
  getCodingPlanTokens,
  getCodingPlanUsage,
} from '../../api'
import { planCheckoutHref } from '../../lib/surface'
import { CodingPlanConsole } from '../coding-plan-console'

const mockRef = vi.hoisted(() => ({ current: null as unknown }))
vi.mock('../../lib/site-context', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../lib/site-context')>()
  return { ...actual, useCurrentSiteContext: () => mockRef.current }
})

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    getCodingPlanCatalog: vi.fn(),
    getCodingPlanStatus: vi.fn(),
    getCodingPlanTokens: vi.fn(),
    getCodingPlanUsage: vi.fn(),
    createCodingPlanToken: vi.fn(),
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
  getSelf: vi.fn().mockResolvedValue({ success: true, data: { quota: 0 } }),
}))

function renderConsole() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <CodingPlanConsole />
    </QueryClientProvider>
  )
}

const PLAN_1 = {
  id: 1,
  title: 'Lite Plan',
  subtitle: 'Entry tier',
  price_amount: 29,
  currency: 'USD',
  total_amount: 30,
  sort_order: 1,
  coding_protocols: ['/v1/chat/completions'],
  coding_model_prefixes: ['gpt-*'],
  coding_window_5h_quota: 10,
  coding_window_week_quota: 20,
  coding_window_short_seconds: 18000,
  coding_window_long_seconds: 604800,
  coding_reset_limit: 0,
  coding_concurrency_limit: 2,
  coding_token_limit: 3,
  coding_rpm_limit: 0,
  allow_balance_pay: true,
  supports_stripe: false,
  supports_creem: false,
  supports_waffo_pancake: false,
  max_purchase_per_user: 0,
  purchased_count: 0,
  duration_unit: 'month',
  duration_value: 1,
  custom_seconds: 0,
}

beforeEach(() => {
  window.history.replaceState({}, '', '/console')
  useSystemConfigStore.getState().setConfig({ surface: 'full' })
  vi.mocked(getCodingPlanCatalog).mockResolvedValue({
    enabled: true,
    display_name: 'Token Plan',
    plans: [PLAN_1 as never],
  } as never)
  vi.mocked(getCodingPlanStatus).mockResolvedValue({
    enabled: true,
    display_name: 'Token Plan',
    current: null,
  } as never)
  vi.mocked(getCodingPlanTokens).mockResolvedValue([])
  vi.mocked(getCodingPlanUsage).mockResolvedValue({
    days: 7,
    tz_offset_minutes: 0,
    start_time: 0,
    end_time: 0,
    summary: {
      requests: 0,
      prompt_tokens: 0,
      completion_tokens: 0,
      consumed: 0,
    },
    series: [],
    models: [],
    recent: [],
  } as never)
})

afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/console')
})

describe('planCheckoutHref', () => {
  it('已登录时直接拼接控制台 ?plan=<id>', () => {
    expect(planCheckoutHref('/coding-plan/console', 7)).toBe(
      '/coding-plan/console?plan=7'
    )
    expect(planCheckoutHref('/console', 3)).toBe('/console?plan=3')
  })

  it('未登录时把 plan 参数透传进 redirect 回跳地址', () => {
    const url = planCheckoutHref(
      `/sign-in?redirect=${encodeURIComponent('/coding-plan/console')}`,
      4
    )
    expect(url).toContain('/sign-in?redirect=')
    expect(decodeURIComponent(url)).toContain('/coding-plan/console?plan=4')
  })
})

describe('控制台 ?plan=<id> 直达购买弹窗', () => {
  it('带 ?plan=1 打开时自动弹出对应套餐购买弹窗并清理 URL 参数，不重复弹窗', async () => {
    window.history.replaceState({}, '', '/console?plan=1')
    renderConsole()
    await waitFor(() => {
      expect(document.querySelector('[role="dialog"]')).not.toBeNull()
    })
    expect(screen.getAllByText('Entry tier').length).toBeGreaterThanOrEqual(2)
    expect(new URLSearchParams(window.location.search).get('plan')).toBeNull()
  })

  it('不带 ?plan= 参数时不会自动弹窗', async () => {
    window.history.replaceState({}, '', '/console')
    renderConsole()
    await waitFor(() => {
      expect(vi.mocked(getCodingPlanCatalog)).toHaveBeenCalled()
    })
    expect(document.querySelector('[role="dialog"]')).toBeNull()
  })
})

describe('控制台 ?import=workbuddy 安全行为', () => {
  it('带 ?import=workbuddy 不会静默创建 Key（必须先由用户点击导入按钮确认）', async () => {
    useSystemConfigStore.getState().setConfig({
      surface: 'coding',
    })
    mockRef.current = {
      site_key: 'workbuddy',
      template_key: 'credits-v1',
      surface: 'coding',
      public_origin: 'https://workbuddy.apiduo.cn',
      brand: { site_name: 'WorkBuddy', primary_color: '#00B578' },
      models: [],
      unit: { kind: 'credits', unit_label: '积分', quota_per_unit: 50000 },
    }
    vi.mocked(getCodingPlanStatus).mockResolvedValue({
      enabled: true,
      display_name: 'WorkBuddy',
      current: {
        user_subscription_id: 501,
        status: 'active',
        pool_kind: 'subscription',
      },
      subscriptions: [
        {
          user_subscription_id: 501,
          status: 'active',
          pool_kind: 'subscription',
        },
      ],
    } as never)
    window.history.replaceState({}, '', '/console?import=workbuddy')
    renderConsole()
    await waitFor(() => {
      expect(screen.getByTestId('credits-wb-import-card')).toBeInTheDocument()
    })
    // 即使页面加载与 effect 跑完，也绝不自动创建 Key
    await new Promise((r) => setTimeout(r, 400))
    expect(vi.mocked(createCodingPlanToken)).not.toHaveBeenCalled()
    expect(new URLSearchParams(window.location.search).get('import')).toBeNull()
  })
})
