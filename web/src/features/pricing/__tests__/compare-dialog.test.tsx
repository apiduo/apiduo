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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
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

    const copy = screen.getByRole('button', { name: 'Copy table' })
    expect(copy).toHaveAttribute('aria-label', 'Copy table')
    expect(copy).toHaveAttribute('title', 'Copy table')
    await user.click(copy)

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

    const copy = screen.getByRole('button', { name: 'Copy link' })
    expect(copy).toHaveAttribute('aria-label', 'Copy link')
    await user.click(copy)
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

it('ignores set ordering in differences only without changing display order', async () => {
  const user = userEvent.setup()
  const a = model('a', {
    input_modalities: ['text', 'image'],
    output_modalities: ['audio', 'text'],
    supported_endpoint_types: ['z', 'a'],
    enable_groups: ['vip', 'default'],
  })
  const b = model('b', {
    input_modalities: ['image', 'text'],
    output_modalities: ['text', 'audio'],
    supported_endpoint_types: ['a', 'z'],
    enable_groups: ['default', 'vip'],
  })
  render(
    <CompareDialog
      open
      onOpenChange={vi.fn()}
      models={[a, b]}
      tokenUnit='M'
      priceOptions={PRICE_OPTIONS}
    />
  )
  expect(screen.getByText('z, a')).toBeVisible()
  await user.click(screen.getByRole('switch'))
  for (const label of ['Endpoints', 'Groups', 'Input → Output']) {
    expect(screen.queryByText(label)).not.toBeInTheDocument()
  }
  await user.click(screen.getByRole('switch'))
  expect(screen.getByText('vip, default')).toBeVisible()
})

it('falls back to a document copy and reports success when clipboard is unavailable', async () => {
  const user = userEvent.setup()
  const clipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
  const execCommand = Object.getOwnPropertyDescriptor(document, 'execCommand')
  const copy = vi.fn(() => true)
  const success = vi.spyOn(toast, 'success')
  try {
    Object.defineProperty(navigator, 'clipboard', {
      value: undefined,
      configurable: true,
    })
    Object.defineProperty(document, 'execCommand', {
      value: copy,
      configurable: true,
    })
    render(
      <CompareDialog
        open
        onOpenChange={vi.fn()}
        models={[model('a'), model('b')]}
        tokenUnit='M'
        priceOptions={PRICE_OPTIONS}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Copy table' }))
    expect(copy).toHaveBeenCalledWith('copy')
    expect(success).toHaveBeenCalledWith('Copied to clipboard')
  } finally {
    if (clipboard) Object.defineProperty(navigator, 'clipboard', clipboard)
    else Reflect.deleteProperty(navigator, 'clipboard')
    if (execCommand) Object.defineProperty(document, 'execCommand', execCommand)
    else Reflect.deleteProperty(document, 'execCommand')
  }
})
