import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import '@/i18n/config'

import { CompareDialog } from '../components/compare-dialog'
import type { PricingModel } from '../types'

function model(
  name: string,
  overrides: Partial<PricingModel> = {}
): PricingModel {
  return {
    id: 1,
    model_name: name,
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 2,
    enable_groups: ['default'],
    group_ratio: { default: 1 },
    context_length: 128000,
    ...overrides,
  }
}

const PRICE_OPTIONS = {
  tokenUnit: 'M' as const,
  priceRate: 1,
  usdExchangeRate: 1,
  showRechargePrice: false,
  selectedGroup: 'default',
}

describe('compare dialog export', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  it('copies the rendered table as markdown so the numbers cannot drift', async () => {
    const user = userEvent.setup()
    const writeText = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined)

    render(
      <CompareDialog
        open
        onOpenChange={vi.fn()}
        models={[model('model-a'), model('model-b', { context_length: 64000 })]}
        tokenUnit='M'
        priceOptions={PRICE_OPTIONS}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Copy table' }))

    const copied = writeText.mock.calls[0]?.[0] ?? ''
    // 表头 + 分隔行 + 至少 8 行属性
    const lines = copied.split('\n')
    expect(lines[0]).toContain('| Attribute | model-a | model-b |')
    expect(lines[1]).toBe('| --- | --- | --- |')
    expect(lines.length).toBeGreaterThanOrEqual(10)
    expect(copied).toContain('128K')
    expect(copied).toContain('64K')
  })

  it('copies the current address so the comparison can be reopened', async () => {
    const user = userEvent.setup()
    const writeText = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined)

    render(
      <CompareDialog
        open
        onOpenChange={vi.fn()}
        models={[model('model-a'), model('model-b')]}
        tokenUnit='M'
        priceOptions={PRICE_OPTIONS}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Copy link' }))
    expect(writeText).toHaveBeenCalledWith(window.location.href)
  })
})

it('keeps prices with different personal discounts or provider prices in differences only', async () => {
  const user = userEvent.setup()
  const a = model('a')
  const view = (b: PricingModel) => (
    <CompareDialog
      open
      onOpenChange={vi.fn()}
      models={[a, b]}
      tokenUnit='M'
      priceOptions={PRICE_OPTIONS}
    />
  )
  const { rerender } = render(
    view(model('b', { user_discount_ratios: { default: { b: 0.4 } } }))
  )
  await user.click(screen.getByRole('switch'))
  expect(screen.getByText('Price')).toBeVisible()
  rerender(
    view(
      model('b', {
        billing_plugin_variants: [
          {
            plugin_key: 'image',
            plugin_name: 'Image',
            billing_expr: 'tier("base", u("images") * 2)',
            billing_usage_schema: { images: { type: 'number', unit: 'count' } },
          },
        ],
      })
    )
  )
  expect(screen.getByText('Price')).toBeVisible()
  rerender(
    view(model('b', { user_discount_ratios: { default: { unrelated: 0.4 } } }))
  )
  expect(screen.queryByText('Price')).not.toBeInTheDocument()
})
