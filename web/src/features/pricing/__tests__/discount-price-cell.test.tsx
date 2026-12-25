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
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { describe, expect, it, vi } from 'vitest'

import { CachedPriceCell } from '../components/cached-price-cell'
import { ModelCard } from '../components/model-card'
import { ModelPriceCell } from '../components/model-price-cell'
import { ModelPromoBadge } from '../components/model-promo-badge'
import type { PricingModel } from '../types'

const baseModel = {
  id: 1,
  model_name: 'gpt-4o',
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 4,
  enable_groups: ['vip', 'default'],
  group_ratio: { vip: 0.9, default: 1 },
} as PricingModel

const discountedModel = {
  ...baseModel,
  user_discount_ratios: { vip: { 'gpt-4o': 0.7 } },
} as PricingModel

describe('campaign prices', () => {
  const offer: PricingModel = {
    ...discountedModel,
    serverNow: 100,
    lifecycle: { state: 'urgent', days_left: 2 },
    promo: {
      source: 'campaign',
      label: 'Holiday deal',
      theme: '双旦',
      groups: ['vip'],
      kind: 'discount',
      factor: 0.5,
      ends_at: 3701,
    },
    price: {
      base_input: 10,
      base_output: 40,
      effective_input: 5,
      effective_output: 20,
    },
  }

  it('uses the snapshot once and shows the same original group prices on card and table', () => {
    const { container, rerender } = render(
      <ModelCard model={offer} onClick={vi.fn()} tokenUnit='M' />
    )
    const card = screen.getByRole('heading').closest('[data-slot="card"]')
    expect(card).toHaveAttribute('data-promo-theme', '双旦')
    expect(card).toHaveAttribute('data-lifecycle', 'urgent')
    expect(card).toHaveAttribute('data-promo', 'active')
    expect(screen.getByText('-50%')).toBeVisible()
    expect(screen.getByText('2 hours left')).toBeVisible()
    expect(screen.getByText('Only vip')).toBeVisible()
    expect(screen.getByText('Retiring')).toBeVisible()
    expect(screen.getByText('Holiday deal')).toBeVisible()
    const ticket = screen.getByText('Holiday deal').querySelector('svg')
    expect(ticket).toBeVisible()
    expect(ticket).toHaveAttribute('aria-hidden', 'true')
    expect(ticket).toHaveAttribute('focusable', 'false')
    expect(ticket?.closest('[data-urgent]')).toHaveAttribute(
      'data-urgent',
      'true'
    )
    expect(ticket?.closest('[data-urgent]')).toHaveAttribute(
      'title',
      '-50% · Holiday deal · 2 hours left · Only vip · Retiring'
    )
    expect(screen.queryByText(/% off/)).toBeNull()
    expect(screen.getByText('Input').parentElement).toHaveTextContent('4.5')
    expect(screen.getByText('Output').parentElement).toHaveTextContent('18')
    expect(
      [...container.querySelectorAll('s')].map((el) => el.textContent)
    ).toEqual(['9', '36'])
    rerender(
      <ModelPriceCell
        model={offer}
        options={{ selectedGroup: 'vip', tokenUnit: 'M' }}
      />
    )
    expect(screen.getByText('Holiday deal')).toBeVisible()
    expect(screen.getByText('-50%')).toBeVisible()
    expect(screen.queryByText(/% off/)).toBeNull()
    expect(
      [...container.querySelectorAll('s')].map((el) => el.textContent)
    ).toEqual(['9', '36'])
  })

  it('replaces the campaign with the personal badge at expiry or when personal wins', () => {
    const { rerender } = render(
      <ModelCard
        model={{ ...offer, serverNow: 3701 }}
        onClick={vi.fn()}
        tokenUnit='M'
      />
    )
    expect(screen.getByText('22% off')).toBeVisible()
    expect(screen.getByText('Input').parentElement).toHaveTextContent('7')
    expect(screen.queryByText('Holiday deal')).toBeNull()
    rerender(
      <ModelCard
        model={{ ...offer, user_discount_ratios: { vip: { '*': 0.36 } } }}
        onClick={vi.fn()}
        tokenUnit='M'
      />
    )
    expect(screen.getByText('60% off')).toBeVisible()
    expect(screen.queryByText('Holiday deal')).toBeNull()
    expect(screen.getByText('Input').parentElement).toHaveTextContent('3.6')
  })
  it('applies a launch offer to fixed and expression prices, with their own original units', () => {
    const model: PricingModel = {
      ...baseModel,
      serverNow: 99,
      promo: {
        source: 'new_model',
        kind: 'discount',
        factor: 0.5,
        ends_at: 100,
      },
      quota_type: 1,
      model_price: 10,
    }
    const { container, rerender } = render(
      <ModelCard model={model} onClick={vi.fn()} />
    )
    expect(screen.getByText('New model offer')).toBeVisible()
    expect(screen.getByText('-50%')).toBeVisible()
    expect(screen.getByText('1 hour left')).toBeVisible()
    expect(screen.getByText(/4\.5/)).toBeVisible()
    expect(container.querySelector('s')).toHaveTextContent('9')
    rerender(
      <ModelCard
        model={{
          ...model,
          quota_type: 0,
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 10 + c * 20)',
        }}
        tokenUnit='M'
        onClick={vi.fn()}
      />
    )
    expect(screen.getByText(/4\.5/)).toBeVisible()
    expect(screen.getByText('-50%')).toBeVisible()
    expect(container.querySelectorAll('s')).toHaveLength(2)
    expect(container.querySelectorAll('s')[1]).toHaveTextContent('18')
  })

  it.each([
    [0.8, '-20%'],
    [0.85, '-15%'],
    [0.995, '-0.5%'],
    [0.99999, 'Save <0.01%'],
    [0.00001, 'Save >99.99%'],
  ] as const)(
    'shows savings for a launch factor of %s without rounding to zero or free',
    (factor, savings) => {
      render(
        <ModelCard
          model={{
            ...baseModel,
            serverNow: 99,
            promo: {
              source: 'new_model',
              kind: 'discount',
              factor,
              ends_at: 100,
            },
          }}
          onClick={vi.fn()}
        />
      )
      expect(screen.getByText(savings)).toBeVisible()
      expect(screen.queryByText(/^-0%$|^-100%$/)).toBeNull()
    }
  )

  it('keeps a free launch offer at zero and retains the new lifecycle', () => {
    const model: PricingModel = {
      ...offer,
      lifecycle: { state: 'new', days_left: null },
      promo: {
        source: 'new_model',
        theme: '上新',
        kind: 'free',
        factor: 0,
        ends_at: 86501,
      },
    }
    render(<ModelCard model={model} onClick={vi.fn()} tokenUnit='M' />)
    expect(screen.getByText('Free for a limited time')).toBeVisible()
    expect(screen.getByText('FREE')).toBeVisible()
    expect(screen.queryByText(/^-.*%$/)).toBeNull()
    expect(screen.getByText('2 days left')).toBeVisible()
    const newFlag = screen.getByText('New')
    expect(newFlag).toBeVisible()
    expect(newFlag).toHaveAttribute('data-lifecycle', 'new')
    expect(
      screen
        .getByText('Free for a limited time')
        .querySelector('svg[aria-hidden="true"][focusable="false"]')
    ).toBeVisible()
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /0\s*\/ 1M/
    )
    expect(screen.queryByText(/% off/)).toBeNull()
  })

  it('keeps the new flag inline on the single-line title row', () => {
    const model: PricingModel = {
      ...baseModel,
      lifecycle: { state: 'new', days_left: null },
    }
    render(
      <>
        <ModelCard model={model} onClick={vi.fn()} />
        <ModelCard
          model={{ ...model, id: 2, model_name: 'other-model' }}
          onClick={vi.fn()}
        />
      </>
    )
    const badges = screen.getAllByText('New')
    expect(badges).toHaveLength(2)
    for (const badge of badges) {
      expect(badge).toHaveAttribute('data-lifecycle', 'new')
      expect(badge).toHaveClass('plaza-badge--new')
      const heading = badge.closest('h3')
      expect(heading).toHaveClass('flex-nowrap')
      expect(heading?.querySelector('span')).toHaveClass('truncate')
    }
  })

  it.each([
    ['per-request', { ...baseModel, quota_type: 1, model_price: 0 }],
    [
      'token',
      {
        ...baseModel,
        quota_type: 0,
        model_ratio: 0,
        price: {
          base_input: 0,
          base_output: 0,
          effective_input: 0,
          effective_output: 0,
        },
      },
    ],
  ] as const)('marks a zero-priced %s model as FREE', (_kind, model) => {
    render(
      <ModelCard
        model={model as PricingModel}
        onClick={vi.fn()}
        tokenUnit='M'
      />
    )
    const badge = screen.getByText('FREE')
    expect(badge).toBeVisible()
    expect(badge).toHaveAttribute('data-free', 'true')
    expect(screen.queryByText(/% off/)).toBeNull()
  })

  it('never marks an unconfigured, promotional or dynamic price as FREE', () => {
    const { rerender } = render(
      <ModelCard
        model={{ ...baseModel, price_missing: true } as PricingModel}
        onClick={vi.fn()}
      />
    )
    expect(screen.queryByText('FREE')).toBeNull()
    rerender(
      <ModelCard
        model={{ ...offer, quota_type: 1, model_price: 0 } as PricingModel}
        onClick={vi.fn()}
      />
    )
    expect(screen.queryByText('FREE')).toBeNull()
    rerender(
      <ModelCard
        model={
          {
            ...baseModel,
            quota_type: 1,
            model_price: 0,
            billing_mode: 'tiered_expr',
            billing_expr: 'tier("base", fixed(0))',
          } as PricingModel
        }
        onClick={vi.fn()}
      />
    )
    expect(screen.queryByText('FREE')).toBeNull()
  })

  it('shows the FREE marker in the table price cell too', () => {
    render(
      <ModelPriceCell
        model={{ ...baseModel, quota_type: 1, model_price: 0 } as PricingModel}
        options={{ tokenUnit: 'M' }}
      />
    )
    expect(screen.getByText('FREE')).toBeVisible()
  })

  it('keeps the label and countdown without a zero discount at full price', () => {
    render(
      <ModelPromoBadge
        promo={{
          source: 'new_model',
          kind: 'discount',
          factor: 1,
          ends_at: 100,
        }}
        now={99}
        urgent={false}
      />
    )
    expect(screen.getByText('New model offer')).toBeVisible()
    expect(screen.getByText('1 hour left')).toBeVisible()
    expect(screen.queryByText(/%/)).toBeNull()
  })

  it('updates fractional savings when the interface language changes', async () => {
    const previous = i18next.language
    render(
      <ModelPromoBadge
        promo={{
          source: 'new_model',
          kind: 'discount',
          factor: 0.995,
          ends_at: 100,
        }}
        now={99}
        urgent={false}
      />
    )
    try {
      for (const [language, savings] of [
        ['zhCN', '-0.5%'],
        ['zhTW', '-0.5%'],
        ['fr', '-0,5%'],
        ['ru', '-0,5%'],
        ['ja', '-0.5%'],
        ['vi', '-0,5%'],
        ['en', '-0.5%'],
        ['invalid_locale!', /^-0[.,]5%$/],
      ] as const) {
        await act(() => i18next.changeLanguage(language))
        expect(screen.getByText(savings)).toBeVisible()
      }
    } finally {
      await act(() => i18next.changeLanguage(previous))
    }
  })
})

describe('ModelPriceCell 折扣展示', () => {
  it('选中带折扣的分组时渲染划线原价与折扣标', () => {
    const { container } = render(
      <ModelPriceCell
        model={discountedModel}
        options={{ selectedGroup: 'vip', tokenUnit: 'M' }}
      />
    )

    const strikes = container.querySelectorAll('s')
    // 输入价与输出价各一条划线
    expect(strikes).toHaveLength(2)
    for (const strike of strikes) {
      expect(strike.textContent?.trim()).not.toBe('')
    }

    // 0.7 / 0.9 相对划线价降 22%
    expect(screen.getByText('22% off')).toBeVisible()
    expect(screen.queryByText(/^-\d+%$/)).not.toBeInTheDocument()
  })

  it('无折扣时不渲染任何划线或折扣标', () => {
    const { container } = render(
      <ModelPriceCell
        model={baseModel}
        options={{ selectedGroup: 'vip', tokenUnit: 'M' }}
      />
    )
    expect(container.querySelectorAll('s')).toHaveLength(0)
    expect(screen.queryByText(/%/)).not.toBeInTheDocument()
  })

  it('未选中具体分组时也按折扣后最低价渲染', () => {
    // 默认视图就是「全部」。折扣要在这个视图里生效，否则标价停在
    // 跨组组价上，而用户实付更低——标价与账单对不上。
    const { container } = render(
      <ModelPriceCell model={discountedModel} options={{ tokenUnit: 'M' }} />
    )
    expect(container.querySelectorAll('s')).toHaveLength(2)
    expect(screen.getByText('22% off')).toBeVisible()
  })

  it('卡片三列各有原价，缓存单元格不重复显示整体折扣', () => {
    const model = { ...discountedModel, cache_ratio: 0.5 }
    const { container, rerender } = render(
      <ModelCard model={model} onClick={vi.fn()} selectedGroup='vip' />
    )
    expect(container.querySelectorAll('s')).toHaveLength(3)
    expect(screen.getByText('22% off')).toBeVisible()
    expect(screen.queryByText(/^-\d+%$/)).not.toBeInTheDocument()
    rerender(
      <CachedPriceCell model={model} options={{ selectedGroup: 'vip' }} />
    )
    expect(container.querySelectorAll('s')).toHaveLength(1)
    expect(screen.queryByText(/%/)).not.toBeInTheDocument()
  })

  it('涨价时只显示一次正向百分比', () => {
    const model = {
      ...baseModel,
      group_ratio: { vip: 0.75 },
      user_discount_ratios: { vip: { 'gpt-4o': 0.9 } },
    }
    render(<ModelPriceCell model={model} options={{ selectedGroup: 'vip' }} />)
    expect(screen.getByText('+20%')).toBeVisible()
  })

  it('keeps sub-1% and near-100% discounts from rounding to 0% or 100%', () => {
    const tiny = {
      ...baseModel,
      group_ratio: { vip: 0.801 },
      user_discount_ratios: { vip: { 'gpt-4o': 0.8 } },
    }
    const { rerender } = render(
      <ModelPriceCell model={tiny} options={{ selectedGroup: 'vip' }} />
    )
    expect(screen.getByText('0.1% off')).toBeVisible()
    const almostFree = {
      ...baseModel,
      group_ratio: { vip: 3 },
      user_discount_ratios: { vip: { 'gpt-4o': 0.01 } },
    }
    rerender(
      <ModelPriceCell model={almostFree} options={{ selectedGroup: 'vip' }} />
    )
    expect(screen.getByText('99.7% off')).toBeVisible()
  })

  // APIDUO:discount:BEGIN
  it('bounds tiny discounts and compares near-free discounts with a comparator', () => {
    const { rerender } = render(
      <ModelPriceCell
        model={{
          ...baseModel,
          group_ratio: { vip: 0.8001 },
          user_discount_ratios: { vip: { 'gpt-4o': 0.8 } },
        }}
        options={{ selectedGroup: 'vip' }}
      />
    )
    expect(screen.getByText('<0.1% off')).toBeVisible()
    rerender(
      <ModelPriceCell
        model={{
          ...baseModel,
          group_ratio: { vip: 100 },
          user_discount_ratios: { vip: { 'gpt-4o': 0.01 } },
        }}
        options={{ selectedGroup: 'vip' }}
      />
    )
    expect(screen.getByText('>99.9% off')).toBeVisible()
  })

  it('formats increases above 100% normally instead of clamping them', () => {
    const { rerender } = render(
      <ModelPriceCell
        model={{
          ...baseModel,
          group_ratio: { vip: 0.39999 },
          user_discount_ratios: { vip: { 'gpt-4o': 0.8 } },
        }}
        options={{ selectedGroup: 'vip' }}
      />
    )
    expect(screen.getByText('+100%')).toBeVisible()
    rerender(
      <ModelPriceCell
        model={{
          ...baseModel,
          group_ratio: { vip: 0.8 },
          user_discount_ratios: { vip: { 'gpt-4o': 0.8001 } },
        }}
        options={{ selectedGroup: 'vip' }}
      />
    )
    expect(screen.getByText('+<0.1%')).toBeVisible()
  })
  // APIDUO:discount:END

  it.each([
    { model_ratio: 0 },
    { price_missing: true },
    {
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("base", p * 1 + c * 4)',
    },
  ] as Partial<PricingModel>[])(
    '免费、缺价或动态计价时不展示折扣 %o',
    (fields) => {
      const model = { ...discountedModel, ...fields }
      const { container } = render(
        <>
          <ModelCard model={model} onClick={vi.fn()} selectedGroup='vip' />
          <ModelPriceCell model={model} options={{ selectedGroup: 'vip' }} />
        </>
      )
      expect(container.querySelectorAll('s')).toHaveLength(0)
      expect(screen.queryAllByText(/%/)).toHaveLength(0)
    }
  )
})
