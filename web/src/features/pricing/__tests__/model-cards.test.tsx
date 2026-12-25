import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
// APIDUO:plaza:BEGIN
import { useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
// APIDUO:plaza:END
import { createJSONStorage } from 'zustand/middleware'

// APIDUO:plaza-pricing:BEGIN
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
// APIDUO:plaza-pricing:END
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { CachedPriceCell } from '../components/cached-price-cell'
import { ModelCard } from '../components/model-card'
import { ModelCardGrid } from '../components/model-card-grid'
// APIDUO:plaza-pricing:BEGIN
import { ModelPriceCell } from '../components/model-price-cell'
// APIDUO:plaza-pricing:END
import type { PricingModel } from '../types'

function pricingModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 3,
    enable_groups: ['default', 'premium'],
    group_ratio: { default: 1, premium: 3 },
    ...overrides,
  }
}

let queryClient: QueryClient
const originalStorage = useSystemConfigStore.persist.getOptions().storage
beforeEach(() => {
  const storage = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
    removeItem: (key: string) => storage.delete(key),
    clear: () => storage.clear(),
    key: (index: number) => [...storage.keys()][index] ?? null,
    get length() {
      return storage.size
    },
  })
  useSystemConfigStore.persist.setOptions({
    storage: createJSONStorage(() => localStorage),
  })
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'USD' },
  })
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
})
afterEach(() => {
  queryClient.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  vi.useRealTimers()
  vi.unstubAllGlobals()
  useSystemConfigStore.persist.setOptions({ storage: originalStorage })
})

// APIDUO:model-lifecycle:BEGIN
describe('model lifecycle', () => {
  it.each([
    ['new', null, 'New'],
    ['warn', 14, 'Retiring soon · 14 days left'],
    ['urgent', 3, 'Retiring soon · only 3 days left'],
    ['urgent', 1, 'Retires tomorrow'],
    ['urgent', 0, 'Retires today'],
    ['auto', 6, 'Automatic retirement · 6 days left'],
    ['sale', null, null],
    ['pending', null, null],
    ['retired', null, null],
  ] as const)(
    'uses server state %s with %s days over conflicting legacy dates',
    (state, days, label) => {
      const model = pricingModel({
        lifecycle: { state, days_left: days },
        release_date: '2026-01-01',
        catalogToday: '2026-01-02',
        sunset_date: '2026-01-03',
      })
      render(<ModelCard model={model} onClick={vi.fn()} />)
      const heading = screen.getByRole('heading')
      const card = heading.closest('[data-slot="card"]')
      expect(card).toHaveAttribute('data-lifecycle', state)
      expect(heading.querySelectorAll('[data-lifecycle]')).toHaveLength(
        label ? 1 : 0
      )
      if (label) {
        expect(within(heading).getByText(label)).toHaveAttribute(
          'title',
          state === 'new' ? 'Released 2026-01-01' : 'Available until 2026-01-03'
        )
      }
    }
  )
  it('prefers a legacy sunset to a fresh release when lifecycle is missing', () => {
    const model = pricingModel({
      release_date: '2026-01-01',
      catalogToday: '2026-01-02',
      sunset_date: '2026-01-03',
    })
    render(<ModelCard model={model} onClick={vi.fn()} />)
    expect(screen.getByText('Retires tomorrow')).toBeVisible()
    expect(screen.queryByText('New')).toBeNull()
  })
})
// APIDUO:model-lifecycle:END

describe('model cards', () => {
  it('shows separate generic and image cache prices including a free image cache', () => {
    render(
      <CachedPriceCell
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr:
            'tier("standard", p * 5 + cr * 1.25 + img * 8 + img_cr * 0 + c * 30)',
        })}
        options={{ tokenUnit: 'M' }}
      />
    )
    expect(screen.getByText('Cache Read').parentElement).toHaveTextContent(
      '$1.25'
    )
    expect(screen.getByText('Image Cache').parentElement).toHaveTextContent(
      '$0'
    )
  })
  it('shows fixed prices per request in both token display units', () => {
    const model = pricingModel({
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("request", fixed(0.01))',
    })
    const { rerender } = render(
      <ModelCard model={model} onClick={vi.fn()} tokenUnit='K' />
    )
    expect(screen.getByText('$0.01')).toBeVisible()
    expect(screen.getByText('/ request')).toBeVisible()
    rerender(<ModelCard model={model} onClick={vi.fn()} tokenUnit='M' />)
    expect(screen.getByText('$0.01')).toBeVisible()
    expect(screen.queryByText('/ 1M')).not.toBeInTheDocument()
  })
  it('updates the current time tier at a minute boundary and after returning to the page', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-07T08:59:59+08:00'))
    const model = pricingModel({
      billing_mode: 'tiered_expr',
      billing_expr:
        'hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12 ? tier("peak", p * 3 + c * 9) : tier("off_peak", p * 1.5 + c * 4.5)',
    })
    render(<ModelCard model={model} onClick={vi.fn()} tokenUnit='M' />)
    expect(screen.getByText('Current period price')).toBeVisible()
    expect(screen.getByText('$1.5')).toBeVisible()
    act(() => vi.advanceTimersByTime(1000))
    expect(screen.getByText('$3')).toBeVisible()
    act(() => {
      vi.setSystemTime(new Date('2026-09-07T12:00:00+08:00'))
      fireEvent(document, new Event('visibilitychange'))
    })
    expect(screen.getByText('$1.5')).toBeVisible()
  })

  it('copies the complete long model name without opening details', async () => {
    const user = userEvent.setup()
    const onClick = vi.fn()
    const name = 'provider/model-with-a-long-name-and-a-version-suffix-20260906'
    render(
      <ModelCard model={pricingModel({ model_name: name })} onClick={onClick} />
    )
    expect(screen.getByRole('heading', { name })).toHaveAttribute('title', name)
    await user.click(screen.getByRole('button', { name: 'Copy model name' }))
    expect(await navigator.clipboard.readText()).toBe(name)
    expect(onClick).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Details' }))
    expect(onClick).toHaveBeenCalledOnce()
    expect(onClick).toHaveBeenCalledWith(name)
  })

  // APIDUO:plaza:BEGIN
  it('opens details from the card body or Enter, once per activation', async () => {
    const user = userEvent.setup()
    const onClick = vi.fn()
    render(<ModelCard model={pricingModel()} onClick={onClick} />)
    const card = screen.getByRole('link', { name: 'example-model' })
    expect(card).toHaveAttribute('href', '/pricing/example-model')
    await user.click(card)
    expect(onClick).toHaveBeenCalledOnce()
    card.focus()
    await user.keyboard('{Enter}')
    expect(onClick).toHaveBeenCalledTimes(2)
    expect(onClick).toHaveBeenLastCalledWith('example-model')
    screen.getByRole('button', { name: 'Details' }).focus()
    await user.keyboard('{Enter}')
    expect(onClick).toHaveBeenCalledTimes(3)
  })

  it('opens the API tab from the card without going through details', async () => {
    const user = userEvent.setup()
    const onOpenApi = vi.fn()
    const onClick = vi.fn()
    render(
      <ModelCard
        model={pricingModel({ model_name: 'example-model' })}
        onClick={onClick}
        onOpenApi={onOpenApi}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Integrate' }))
    expect(onOpenApi).toHaveBeenCalledWith('example-model')
    expect(onOpenApi).toHaveBeenCalledOnce()
    await user.keyboard('{Enter}')
    expect(onOpenApi).toHaveBeenCalledTimes(2)
    expect(onClick).not.toHaveBeenCalled()
  })

  it('exposes the compare selection and toggles it with the keyboard', async () => {
    const user = userEvent.setup()
    const onToggleCompare = vi.fn()
    const props = {
      model: pricingModel(),
      onClick: vi.fn(),
      onToggleCompare,
    }
    const { rerender } = render(<ModelCard {...props} />)
    const checkbox = screen.getByRole('checkbox', {
      name: 'Compare example-model',
    })
    expect(checkbox).not.toBeChecked()
    checkbox.focus()
    await user.keyboard(' ')
    expect(onToggleCompare).toHaveBeenCalledWith('example-model')
    rerender(<ModelCard {...props} compareSelected />)
    expect(checkbox).toBeChecked()
    await user.click(checkbox)
    expect(onToggleCompare).toHaveBeenCalledTimes(2)
    expect(props.onClick).not.toHaveBeenCalled()
  })

  it('drills down from tooltip-bearing content and uses an inset focus ring', async () => {
    const user = userEvent.setup()
    const onClick = vi.fn()
    render(
      <ModelCard
        model={pricingModel({
          vendor_name: 'Vendor',
          aliases: ['alias-one'],
          tags: 'a,b',
          enable_groups: ['default', 'vip'],
          supported_endpoint_types: ['openai'],
        })}
        onClick={onClick}
      />
    )
    const link = screen.getByRole('link', { name: 'example-model' })
    expect(link.className).toContain('focus-visible:ring-inset')
    const heading = screen.getByRole('heading', { name: /example-model/ })
    expect(heading.closest('.z-10')).not.toBeNull()
    await user.click(heading)
    expect(onClick).toHaveBeenCalledOnce()
    const groups = screen.getByText('Groups').closest('dl')
    expect(groups?.className).toContain('z-10')
    await user.click(screen.getByText('Groups'))
    expect(onClick).toHaveBeenCalledTimes(2)
  })

  it('opens tooltip content in a new tab on modifier click without navigating in place', () => {
    const open = vi.spyOn(window, 'open').mockImplementation(() => null)
    const onClick = vi.fn()
    render(
      <ModelCard
        model={pricingModel()}
        onClick={onClick}
        listQuery='?group=vip'
      />
    )
    fireEvent.click(screen.getByRole('heading', { name: /example-model/ }), {
      ctrlKey: true,
      button: 0,
    })
    expect(open).toHaveBeenCalledWith(
      '/pricing/example-model?group=vip',
      '_blank',
      'noopener,noreferrer'
    )
    expect(onClick).not.toHaveBeenCalled()
  })

  // APIDUO:plaza:END

  it('shows missing values without placeholder bars when metrics are unavailable', () => {
    render(<ModelCard model={pricingModel()} onClick={vi.fn()} />)
    const metrics = screen.getByLabelText(
      'Performance metrics for the last 24 hours'
    )
    expect(within(metrics).getAllByText('—')).toHaveLength(2)
    expect(within(metrics).getByText('—s')).toBeVisible()
    expect(within(metrics).getByText('—t/s')).toBeVisible()
    expect(within(metrics).queryByText(/100/)).not.toBeInTheDocument()
    const statusStrip = within(metrics).getByRole('img', {
      name: 'No performance data available',
    })
    expect(statusStrip).toHaveTextContent('—')
    expect(statusStrip.querySelectorAll('[aria-hidden]')).toHaveLength(0)
    // APIDUO:plaza-tests:BEGIN
    // 没有描述时不渲染占位句：卡片直接进入价格区，不为空白付一行高度。
    expect(
      screen.queryByText('No description available.')
    ).not.toBeInTheDocument()
    // APIDUO:plaza-tests:END
    expect(screen.getByRole('button', { name: 'Details' })).toBeEnabled()
  })

  it('uses fixed spacing between available status samples', () => {
    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 50,
          recent_success_series: [
            { ts: 3600, success_rate: 100 },
            { ts: 18000, success_rate: 0 },
          ],
        }}
      />
    )
    const statusStrip = screen.getByRole('img', {
      name: 'Success rate',
    })
    expect(statusStrip).toHaveClass('gap-px')
    expect(statusStrip).not.toHaveClass('justify-between')
  })

  it('shows server history for idle models while preserving the current window metrics', async () => {
    const request = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          models: [
            {
              model_name: 'active-model',
              avg_latency_ms: 1200,
              avg_tps: 42,
              success_rate: 99.8,
              recent_success_series: [{ ts: 7200, success_rate: 0 }],
            },
          ],
          recent_success_series: {
            'active-model': [{ ts: 3600, success_rate: 100 }],
            'idle-model': [
              { ts: 3600, success_rate: 0 },
              { ts: 7200, success_rate: 100 },
            ],
          },
        },
      },
    })
    render(
      <QueryClientProvider client={queryClient}>
        <ModelCardGrid
          models={[
            pricingModel({ model_name: 'active-model' }),
            pricingModel({ id: 2, model_name: 'idle-model' }),
          ]}
          onModelClick={vi.fn()}
        />
      </QueryClientProvider>
    )
    await screen.findByText('99.80%')
    expect(request).toHaveBeenCalledWith('/api/perf-metrics/summary', {
      params: { hours: 24, recent_model: ['active-model', 'idle-model'] },
      paramsSerializer: { indexes: null },
    })
    // APIDUO:plaza-uptime:BEGIN
    const [active, idle] = screen.getAllByLabelText(
      'Performance for up to 24 hours with requests in the last 7 days'
    )
    // APIDUO:plaza-uptime:END
    expect(within(active).getByText('1.20s')).toBeVisible()
    expect(
      within(active).getByRole('img', { name: 'Success rate' }).children[0]
    ).toHaveClass('bg-emerald-500')
    const samples = within(idle).getByRole('img', {
      name: 'Success rate',
    }).children
    expect(samples).toHaveLength(2)
    expect(samples[0]).toHaveClass('bg-red-500')
    expect(samples[1]).toHaveClass('bg-emerald-500')
    expect(within(idle).getByText('—')).toBeVisible()
    expect(within(idle).getByText('—s')).toBeVisible()
    expect(within(idle).getByText('—t/s')).toBeVisible()
  })

  it('keeps group, endpoint and tag overflow counts with their own metadata', () => {
    const groups = ['default-with-a-long-group-name', 'premium', 'internal']
    const endpoints = ['openai-response', 'openai', 'claude', 'gemini', 'jina']
    const tags = [
      'video-generation',
      'high-resolution',
      'fast',
      'batch',
      'hd',
      'pro',
    ]
    render(
      <ModelCard
        model={pricingModel({
          enable_groups: groups,
          supported_endpoint_types: endpoints,
          tags: tags.join(','),
        })}
        onClick={vi.fn()}
      />
    )

    const groupField = screen.getByText('Groups').parentElement
    const endpointField = screen.getByText('Endpoints').parentElement
    if (!groupField || !endpointField) {
      throw new Error('Expected labeled group and endpoint fields')
    }
    const tagField = screen.getByRole('group', { name: 'Tags' })
    expect(within(groupField).getByText(groups[0])).toBeVisible()
    expect(within(groupField).getByText('+2')).toHaveAttribute(
      'title',
      groups.slice(1).join(', ')
    )
    expect(
      within(endpointField).getByText('openai-response, openai')
    ).toHaveAttribute('title', endpoints.join(', '))
    expect(within(endpointField).getByText('+3')).toBeVisible()
    expect(
      within(tagField).getByText('video-generation, high-resolution')
    ).toHaveAttribute('title', tags.join(', '))
    expect(within(tagField).getByText('+4')).toBeVisible()
    expect(
      within(screen.getByRole('group', { name: 'Pricing' })).getByText(
        'Token-based'
      )
    ).toBeVisible()
  })

  it('omits metadata fields when the model has no groups, endpoints or tags', () => {
    render(
      <ModelCard
        model={pricingModel({ enable_groups: [] })}
        onClick={vi.fn()}
      />
    )
    expect(screen.queryByText('Groups')).not.toBeInTheDocument()
    expect(screen.queryByText('Endpoints')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('group', { name: 'Tags' })
    ).not.toBeInTheDocument()
  })

  it.each([
    { success_rate: 0, expected: '0.00%' },
    { success_rate: 99.8, expected: '99.80%' },
    { success_rate: Number.NaN, expected: '—' },
  ])(
    'shows $expected for the reported request success rate $success_rate',
    ({ success_rate, expected }) => {
      render(
        <ModelCard
          model={pricingModel()}
          onClick={vi.fn()}
          perf={{ avg_latency_ms: 1200, avg_tps: 42, success_rate }}
        />
      )
      const metrics = screen.getByLabelText(
        'Performance metrics for the last 24 hours'
      )
      expect(within(metrics).getAllByText(expected)[0]).toBeVisible()
      expect(within(metrics).getByText('Status')).toBeVisible()
      expect(within(metrics).getByText('1.20s')).toBeVisible()
      expect(within(metrics).getByText('42.0t/s')).toBeVisible()
    }
  )

  it('keeps group and recharge pricing correct when changing the token unit, including a free cache price', () => {
    const props = {
      model: pricingModel({ cache_ratio: 0 }),
      onClick: vi.fn(),
      selectedGroup: 'premium',
      showRechargePrice: true,
      priceRate: 3,
      usdExchangeRate: 6,
    }
    const { rerender } = render(<ModelCard {...props} tokenUnit='M' />)
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /\$3\s*\/\s*1M/
    )
    expect(screen.getByText('Output').parentElement).toHaveTextContent(
      /\$9\s*\/\s*1M/
    )
    expect(screen.getByText('Cached').parentElement).toHaveTextContent(
      /\$0\s*\/\s*1M/
    )
    rerender(<ModelCard {...props} tokenUnit='K' />)
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /\$0.003\s*\/\s*1K/
    )
    expect(screen.getByText('Output').parentElement).toHaveTextContent(
      /\$0.009\s*\/\s*1K/
    )
    expect(screen.getByText('Cached').parentElement).toHaveTextContent(
      /\$0\s*\/\s*1K/
    )
  })

  it('shows a per-request price with the selected group and recharge multiplier without a token unit', () => {
    render(
      <ModelCard
        model={pricingModel({ quota_type: 1, model_price: 0.4 })}
        onClick={vi.fn()}
        selectedGroup='premium'
        showRechargePrice
        priceRate={3}
        usdExchangeRate={6}
        tokenUnit='K'
      />
    )
    expect(screen.getByText(/\$0.6/)).toHaveTextContent(/\$0.6\s*\/\s*request/)
    expect(screen.queryByText(/1K|1M/)).not.toBeInTheDocument()
    expect(screen.getAllByText('Per Request')).toHaveLength(1)
    expect(screen.queryByText('Per-request')).not.toBeInTheDocument()
  })

  it('preserves expression prices and makes the selected token unit explicit', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 3 + c * 15)',
        })}
        onClick={vi.fn()}
        tokenUnit='K'
        selectedGroup='premium'
        showRechargePrice
        priceRate={3}
        usdExchangeRate={6}
      />
    )
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /\$0.0045\s*\/\s*1K/
    )
    expect(screen.getByText('Output').parentElement).toHaveTextContent(
      /\$0.0225\s*\/\s*1K/
    )
  })

  it('shows the cache read price of an expression model after its input and output prices', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 0.15 + c * 0.6 + cr * 0.003)',
        })}
        onClick={vi.fn()}
        tokenUnit='M'
        selectedGroup='default'
      />
    )
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /\$0.15\s*\/\s*1M/
    )
    expect(screen.getByText('Output').parentElement).toHaveTextContent(
      /\$0.6\s*\/\s*1M/
    )
    expect(screen.getByText('Cache Read').parentElement).toHaveTextContent(
      /\$0.003\s*\/\s*1M/
    )
  })

  it('shows the cache read price once when a plugin provider already lists it as a main price', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_plugin_variants: [
            {
              plugin_key: 'alpha',
              plugin_name: 'Alpha',
              billing_mode: 'tiered_expr',
              billing_expr: 'tier("base", p * 1 + c * 2 + cr * 0.5)',
              billing_usage_schema: {},
            },
          ],
        })}
        onClick={vi.fn()}
        tokenUnit='M'
        selectedGroup='default'
      />
    )
    expect(screen.getAllByText('Cache Read')).toHaveLength(1)
  })

  it('shows the cache read price of an expression model that prices nothing else', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", cr * 0.5)',
        })}
        onClick={vi.fn()}
        tokenUnit='M'
        selectedGroup='default'
      />
    )
    expect(screen.getByText('Cache Read').parentElement).toHaveTextContent(
      /\$0.5\s*\/\s*1M/
    )
  })

  it('keeps task price ranges in their actual usage unit instead of the selected token unit', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr:
            'u("mode") == "pro" ? tier("pro", u("seconds") * 0.8) : tier("std", u("seconds") * 0.4)',
          billing_usage_schema: {
            seconds: { type: 'number', unit: 'second' },
            mode: { enum: ['std', 'pro'] },
          },
        })}
        onClick={vi.fn()}
        tokenUnit='K'
      />
    )
    expect(screen.getByText(/0.4.*0.8/)).toHaveTextContent(/0.4 – \$0.8/)
    expect(screen.getByText(/^\/\s*s$/)).toBeVisible()
    expect(screen.queryByText(/1K|1M/)).not.toBeInTheDocument()
  })

  it('hides a task usage price left at zero while another usage price is set', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", u("count") * 0 + u("seconds") * 0.7)',
          billing_usage_schema: {
            count: {
              type: 'number',
              unit: 'count',
              description: { en: 'Per-task price' },
            },
            seconds: {
              type: 'number',
              unit: 'second',
              description: { en: 'Video generation unit price' },
            },
          },
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.getByText('Video generation unit price')).toBeVisible()
    expect(screen.queryByText('Per-task price')).not.toBeInTheDocument()
  })

  it('does not show the tier name of a single-tier task price', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", u("seconds") * 0.4)',
          billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.getByText(/^\$0\.4$/)).toBeVisible()
    expect(screen.queryByText('(base)')).not.toBeInTheDocument()
  })

  it('shows the unconfigured usage message without inventing a token price', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
        })}
        onClick={vi.fn()}
      />
    )
    expect(
      screen.getByText('Usage-based billing · price not configured')
    ).toBeVisible()
    expect(screen.queryByText('Input')).not.toBeInTheDocument()
  })

  it('shows a spaced task token range with its unit when an example price is present', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr:
            'u("mode") == "pro" ? tier("pro", u("tokens") * 70 / 1000000) : tier("std", u("tokens") * 42 / 1000000)',
          billing_usage_schema: {
            tokens: { type: 'number', unit: 'token' },
            mode: { enum: ['std', 'pro'] },
          },
          billing_usage_examples: [
            { label: '480p · 5s', facts: { tokens: 48000, mode: 'std' } },
          ],
        })}
        onClick={vi.fn()}
        tokenUnit='K'
      />
    )
    expect(screen.getByText('$42 – $70').parentElement).toHaveTextContent(
      '$42 – $70 / 1M token'
    )
    expect(screen.getByText(/480p · 5s ≈/)).toBeVisible()
  })

  it('keeps an unrecognized expression visible with the special billing message', () => {
    // APIDUO:async-usage:BEGIN
    const expression = 'tier("base", max(u("seconds") * 0.3, 1))'
    // APIDUO:async-usage:END
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: expression,
          billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.getByText('Special billing expression')).toBeVisible()
    expect(screen.getByText(expression)).toBeVisible()
  })

  it('keeps browsing and missing metric values available after the metrics request fails', async () => {
    const request = vi
      .spyOn(api, 'get')
      .mockRejectedValue(new Error('metrics unavailable'))
    const onModelClick = vi.fn()
    render(
      <QueryClientProvider client={queryClient}>
        <ModelCardGrid models={[pricingModel()]} onModelClick={onModelClick} />
      </QueryClientProvider>
    )
    await waitFor(() =>
      expect(
        queryClient.getQueryState([
          'perf-metrics-summary',
          24,
          ['example-model'],
        ])?.status
      ).toBe('error')
    )
    expect(request).toHaveBeenCalledWith('/api/perf-metrics/summary', {
      params: { hours: 24, recent_model: ['example-model'] },
      paramsSerializer: { indexes: null },
    })
    expect(
      within(
        screen.getByLabelText('Performance metrics for the last 24 hours')
      ).getAllByText(/^—/)
    ).toHaveLength(4)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Details' }))
    expect(onModelClick).toHaveBeenCalledWith('example-model')
  })

  it('paginates the model cards and disables navigation at both boundaries', async () => {
    const request = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { models: [] } },
    })
    const models = Array.from({ length: 21 }, (_, index) =>
      pricingModel({ id: index + 1, model_name: `model-${index + 1}` })
    )
    const user = userEvent.setup()
    // APIDUO:plaza:BEGIN
    // 页码是受控的（真实页面里由 URL 驱动），测试要给它一个状态宿主。
    function Harness() {
      const [page, setPage] = useState(1)
      return (
        <ModelCardGrid
          models={models}
          onModelClick={vi.fn()}
          page={page}
          onPageChange={setPage}
        />
      )
    }
    render(
      <QueryClientProvider client={queryClient}>
        <Harness />
      </QueryClientProvider>
    )
    // APIDUO:plaza:END
    expect(screen.getByRole('button', { name: 'Previous page' })).toBeDisabled()
    expect(screen.getAllByRole('heading', { level: 3 })).toHaveLength(20)
    // APIDUO:plaza-tests:BEGIN
    await waitFor(() =>
      expect(request).toHaveBeenCalledWith('/api/perf-metrics/summary', {
        params: {
          hours: 24,
          recent_model: models.slice(0, 20).map((model) => model.model_name),
        },
        paramsSerializer: { indexes: null },
      })
    )
    // APIDUO:plaza-tests:END
    await user.click(screen.getByRole('button', { name: 'Next page' }))
    expect(screen.getAllByRole('heading', { level: 3 })).toHaveLength(1)
    expect(screen.getByRole('heading', { name: 'model-21' })).toBeVisible()
    // APIDUO:plaza-tests:BEGIN
    await waitFor(() =>
      expect(request).toHaveBeenLastCalledWith('/api/perf-metrics/summary', {
        params: { hours: 24, recent_model: ['model-21'] },
        paramsSerializer: { indexes: null },
      })
    )
    // APIDUO:plaza-tests:END
    expect(screen.getByRole('button', { name: 'Next page' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Previous page' }))
    expect(screen.getByRole('heading', { name: 'model-1' })).toBeVisible()
  })

  // APIDUO:plaza:BEGIN
  it('allows a single card column to shrink below the preferred track width', () => {
    queryClient.setQueryData(['perf-metrics-summary', 24, ['example-model']], {
      success: true,
      data: { models: [] },
    })
    render(
      <QueryClientProvider client={queryClient}>
        <ModelCardGrid models={[pricingModel()]} onModelClick={vi.fn()} />
      </QueryClientProvider>
    )
    const grid = screen
      .getByRole('heading', { name: 'example-model' })
      .closest('.grid')
    expect(grid).toHaveClass(
      'grid-cols-[repeat(auto-fill,minmax(min(100%,19rem),1fr))]'
    )
  })
  // APIDUO:plaza:END

  it('shows only sparse valid samples in chronological order without placeholder bars', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-07T12:00:00.000Z'))
    const currentHourStart = Math.floor(Date.now() / 1000 / 3600) * 3600

    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 100,
          window_start: currentHourStart - 23 * 3600,
          recent_success_series: [
            { ts: currentHourStart, success_rate: 100 },
            { ts: currentHourStart - 5 * 3600, success_rate: 80 },
            { ts: currentHourStart - 3 * 3600, success_rate: 0 },
          ],
        }}
      />
    )

    const spans = [
      ...screen.getByRole('img', {
        name: 'Success rate',
      }).children,
    ]
    expect(spans).toHaveLength(3)
    expect(spans[0]).toHaveClass('bg-amber-500')
    expect(spans[1]).toHaveClass('bg-red-500')
    expect(spans[2]).toHaveClass('bg-emerald-500')
    vi.useRealTimers()
  })

  it('skips invalid samples without inserting gaps or dropping a zero success rate', () => {
    const windowStart = Date.parse('2026-09-07T00:00:00.000Z') / 1000
    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 50,
          window_start: windowStart,
          recent_success_series: [
            { ts: windowStart, success_rate: 100 },
            { ts: windowStart + 3600, success_rate: Number.NaN },
            { ts: windowStart + 2 * 3600, success_rate: -1 },
            { ts: windowStart + 3 * 3600, success_rate: 101 },
            {
              ts: windowStart + 4 * 3600,
              success_rate: Number.POSITIVE_INFINITY,
            },
            { ts: windowStart + 5 * 3600, success_rate: 0 },
            { ts: Number.NaN, success_rate: 100 },
          ],
        }}
      />
    )

    const spans = [
      ...screen.getByRole('img', {
        name: 'Success rate',
      }).children,
    ]
    expect(spans).toHaveLength(2)
    expect(spans[0]).toHaveClass('bg-emerald-500')
    expect(spans[1]).toHaveClass('bg-red-500')
  })

  it('shows the latest 24 valid samples without requiring hourly window metadata or mutating the series', () => {
    const recentSeries = [
      { ts: 0, success_rate: 0 },
      ...Array.from({ length: 24 }, (_, index) => ({
        ts: (index + 1) * 7200,
        success_rate: 100,
      })),
      { ts: 25 * 7200, success_rate: Number.NaN },
    ].reverse()
    const originalSeries = [...recentSeries]
    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 100,
          recent_success_series: recentSeries,
        }}
      />
    )

    const spans = [
      ...screen.getByRole('img', {
        name: 'Success rate',
      }).children,
    ]
    expect(spans).toHaveLength(24)
    spans.forEach((sample) => {
      expect(sample).toHaveClass('bg-emerald-500')
    })
    expect(recentSeries).toEqual(originalSeries)
  })

  it.each([undefined, [], [{ ts: 3600, success_rate: Number.NaN }]])(
    'shows an empty state without bars when the series has no valid samples: %j',
    (series) => {
      render(
        <ModelCard
          model={pricingModel()}
          onClick={vi.fn()}
          perf={{
            avg_latency_ms: 1200,
            avg_tps: 42,
            success_rate: 100,
            recent_success_series: series,
          }}
        />
      )

      const statusStrip = screen.getByRole('img', {
        name: 'No performance data available',
      })
      expect(statusStrip).toHaveTextContent('—')
      expect(statusStrip.querySelectorAll('[aria-hidden]')).toHaveLength(0)
    }
  )

  it('shows a single server sample without padding when the browser clock is a day ahead', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-07T12:37:00.000Z'))
    const currentHourStart = Math.floor(Date.now() / 1000 / 3600) * 3600

    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 80,
          window_start: currentHourStart - 47 * 3600,
          recent_success_series: [
            { ts: currentHourStart - 29 * 3600, success_rate: 80 },
          ],
        }}
      />
    )

    const spans = [
      ...screen.getByRole('img', {
        name: 'Success rate',
      }).children,
    ]
    expect(spans).toHaveLength(1)
    expect(spans[0]).toHaveClass('bg-amber-500')
    vi.useRealTimers()
  })
})

// APIDUO:async-usage:BEGIN
describe('model cards with type 8001 price expressions', () => {
  it('shows a per-request rate instead of expression source', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("request", u("count") * 0.10)',
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.queryByText('Special billing expression')).toBeNull()
    expect(screen.getByText(/0[.,]1/)).toBeVisible()
  })

  it('names the resolution multiplier beside a per-second rate', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", u("seconds") * u("factor") * 0.01)',
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.queryByText('Special billing expression')).toBeNull()
    expect(screen.getByText(/0[.,]01/)).toBeVisible()
    expect(screen.getByText('× resolution factor')).toBeVisible()
    // The note row is charged against the price grid's fixed height, so the
    // full-width task cell drops its usual two-line reservation.
    expect(
      screen.getByText('× resolution factor').previousElementSibling
    ).toHaveClass('plaza-card__cell--task')
  })

  it('shows the token rate and its per-request fallback', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr:
            'u("tokens") > 0 ? tier("token", u("tokens") * 10.0 / 1000000) : tier("call", u("count") * 0.20)',
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.queryByText('Special billing expression')).toBeNull()
    expect(screen.getByText('per-token, else per request')).toBeVisible()
  })
})
// APIDUO:async-usage:END

// APIDUO:plaza-pricing:BEGIN
it('shows the missing price instead of the fallback ratio on cards and both table cells', () => {
  const model = pricingModel({
    price_missing: true,
    model_ratio: 37.5,
    cache_ratio: 1,
  })
  const { container } = render(
    <>
      <ModelCard model={model} onClick={vi.fn()} />
      <ModelPriceCell model={model} />
      <CachedPriceCell model={model} options={{}} />
    </>
  )
  expect(container).not.toHaveTextContent('75')
  expect(screen.getAllByText('Price not configured')).toHaveLength(3)
  // The card's price grid keeps a full cell height even without prices, so its
  // pricing panel matches priced siblings in the same row.
  expect(container.querySelector('.plaza-card__grid')).toHaveTextContent(
    'Price not configured'
  )
})
it.each(['zhCN', 'zhTW', 'en', 'fr', 'ru', 'ja', 'vi', 'invalid'])(
  'preserves localized cache amounts for %s',
  (language) => {
    const locale = toIntlLocale(language)
    const formatter = Intl.NumberFormat
    const currency = formatBillingCurrencyFromUSD(0.125, {
      locale,
      abbreviate: false,
      digitsLarge: 4,
      digitsSmall: 6,
    })
    const spy = vi
      .spyOn(Intl, 'NumberFormat')
      .mockImplementation(function (_locales, options) {
        return new formatter(locale, options)
      })
    try {
      render(
        <CachedPriceCell
          model={pricingModel({ cache_ratio: 0.0625 })}
          options={{ tokenUnit: 'M' }}
        />
      )
      expect(
        screen.getByText(currency, { normalizer: (value) => value })
      ).toBeVisible()
    } finally {
      spy.mockRestore()
    }
  }
)

it('does not attribute a free group price to a different group’s personal discount', () => {
  const model = pricingModel({
    group_ratio: { default: 0, premium: 1 },
    user_discount_ratios: { premium: { '*': 0.4 } },
  })
  const { container } = render(<ModelPriceCell model={model} />)
  expect(screen.getAllByText('0').length).toBeGreaterThan(0)
  expect(container.querySelector('s')).toBeNull()
})
// APIDUO:plaza-pricing:END
