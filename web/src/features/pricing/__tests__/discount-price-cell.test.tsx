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
import { ModelOfferBadge } from '../components/model-offer-badge'
import { ModelPriceCell } from '../components/model-price-cell'
import { OfferDisplayContext } from '../components/offer-display'
import { formatPriceAtRatio } from '../lib/price'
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
    // 全部视图：vip 0.9 × 活动 0.5 = 0.45 → 低至 55% off
    expect(screen.getByText('Save up to 55%')).toBeVisible()
    expect(screen.getByText('Holiday deal')).toBeVisible()
    expect(screen.getByText('2 hours left')).toBeVisible()
    expect(screen.getByText('Only vip')).toBeVisible()
    expect(screen.getByText('Retiring')).toBeVisible()
    const ticket = card?.querySelector('.plaza-promo') as HTMLElement | null
    expect(ticket).toHaveAttribute('data-promo-theme', '双旦')
    expect(ticket).toHaveAttribute('data-urgent', 'true')
    expect(ticket).toHaveAttribute(
      'title',
      'Save up to 55% · vip · Holiday deal · 2 hours left · Only vip · Retiring'
    )
    // 主胶囊用 note 角色承载完整可读句（span 的隐式角色不能被命名），
    // 内部视觉数字与右侧说明行对读屏隐藏，避免同一句话读两遍。
    expect(ticket).toHaveAttribute('role', 'note')
    expect(ticket).toHaveAttribute(
      'aria-label',
      'Save up to 55% · vip · Holiday deal · 2 hours left · Only vip · Retiring'
    )
    expect(
      screen.getByRole('note', {
        name: 'Save up to 55% · vip · Holiday deal · 2 hours left · Only vip · Retiring',
      })
    ).toBe(ticket)
    expect(ticket?.querySelector('strong')).toHaveAttribute(
      'aria-hidden',
      'true'
    )
    expect(card?.querySelector('.plaza-offer__meta')).toHaveAttribute(
      'aria-hidden',
      'true'
    )
    const icon = ticket?.querySelector('svg')
    expect(icon).toBeVisible()
    expect(icon).toHaveAttribute('aria-hidden', 'true')
    expect(icon).toHaveAttribute('focusable', 'false')
    expect(screen.queryByText(/% off/)).toBeNull()
    expect(screen.getByText('Input').parentElement).toHaveTextContent('4.5')
    expect(screen.getByText('Output').parentElement).toHaveTextContent('18')
    // 划线对照 = 标准价（倍率 1），不是活动前的组价
    expect(
      [...container.querySelectorAll('s')].map((el) => el.textContent)
    ).toEqual(['10', '40'])
    rerender(
      <ModelPriceCell
        model={offer}
        options={{ selectedGroup: 'vip', tokenUnit: 'M' }}
      />
    )
    expect(screen.getByText('Holiday deal')).toBeVisible()
    expect(screen.getByText('55% off')).toBeVisible()
    expect(
      [...container.querySelectorAll('s')].map((el) => el.textContent)
    ).toEqual(['10', '40'])
  })

  it('replaces the campaign with the personal badge at expiry or when personal wins', () => {
    const { rerender } = render(
      <ModelCard
        model={{ ...offer, serverNow: 3701 }}
        onClick={vi.fn()}
        tokenUnit='M'
      />
    )
    expect(screen.getByText('Save up to 30%')).toBeVisible()
    expect(screen.getByText('Your discount')).toBeVisible()
    expect(screen.getByText('Input').parentElement).toHaveTextContent('7')
    expect(screen.queryByText('Holiday deal')).toBeNull()
    rerender(
      <ModelCard
        model={{ ...offer, user_discount_ratios: { vip: { '*': 0.36 } } }}
        onClick={vi.fn()}
        tokenUnit='M'
      />
    )
    expect(screen.getByText('Save up to 64%')).toBeVisible()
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
    expect(screen.getByText('Save up to 55%')).toBeVisible()
    expect(screen.getByText('1 hour left')).toBeVisible()
    expect(screen.getByText(/4\.5/)).toBeVisible()
    expect(container.querySelector('s')).toHaveTextContent('10')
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
    expect(screen.getByText('Save up to 55%')).toBeVisible()
    expect(container.querySelectorAll('s')).toHaveLength(2)
    expect(
      [...container.querySelectorAll('s')].map((el) => el.textContent)
    ).toEqual(['$10', '$20'])
  })

  it.each([
    [0.8, '20% off'],
    [0.85, '15% off'],
    [0.995, '0.5% off'],
    [0.99999, '<0.1% off'],
    [0.00001, '>99.9% off'],
  ] as const)(
    'shows savings for a launch factor of %s without rounding to zero or free',
    (factor, savings) => {
      render(
        <ModelOfferBadge
          model={{
            ...baseModel,
            enable_groups: ['default'],
            group_ratio: { default: 1 },
            serverNow: 99,
            promo: {
              source: 'new_model',
              kind: 'discount',
              factor,
              ends_at: 100,
            },
          }}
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

  it('frames the condition line as a capsule with named group, promo and countdown parts', () => {
    const model: PricingModel = {
      ...baseModel,
      model_name: 'kimi-k3.2-flash',
      enable_groups: ['cn', 'default', 'kimi', 'lite', 'zhipu'],
      group_ratio: { cn: 0.5, default: 1, kimi: 0.65, lite: 0.4, zhipu: 0.6 },
      serverNow: 100,
      promo: {
        source: 'new_model',
        kind: 'discount',
        factor: 0.8,
        ends_at: 100 + 4 * 86400,
      },
    }
    const { container } = render(<ModelOfferBadge model={model} />)
    expect(screen.getByText('Save up to 68%')).toBeVisible()
    const capsule = container.querySelector('.plaza-offer__meta') as HTMLElement
    expect(capsule).toBeVisible()
    expect(capsule).toHaveAttribute(
      'title',
      'Save up to 68% · lite · New model offer · 4 days left'
    )
    expect(capsule.querySelector('.plaza-offer__group')).toHaveTextContent(
      'lite'
    )
    expect(capsule.querySelector('.plaza-offer__promo')).toHaveTextContent(
      'New model offer'
    )
    expect(capsule.querySelector('.plaza-offer__remaining')).toHaveTextContent(
      '4 days left'
    )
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
      <ModelOfferBadge
        model={{
          ...baseModel,
          enable_groups: ['default'],
          group_ratio: { default: 1 },
          serverNow: 99,
          promo: {
            source: 'new_model',
            kind: 'discount',
            factor: 1,
            ends_at: 100,
          },
        }}
      />
    )
    expect(screen.getByText('New model offer')).toBeVisible()
    expect(screen.getByText('1 hour left')).toBeVisible()
    expect(screen.queryByText(/%/)).toBeNull()
  })

  it('formats the combined discount percent by interface language', async () => {
    const previous = i18next.language
    const model: PricingModel = {
      ...baseModel,
      enable_groups: ['default'],
      group_ratio: { default: 1 },
      serverNow: 99,
      promo: {
        source: 'new_model',
        kind: 'discount',
        factor: 0.995,
        ends_at: 100,
      },
    }
    const { container } = render(<ModelOfferBadge model={model} />)
    try {
      for (const [language, expected] of [
        ['zhCN', '9.95 fold'],
        ['zhTW', '9.95 fold'],
        ['fr', '0,5% off'],
        ['ru', '0,5% off'],
        ['ja', '0.5% off'],
        ['vi', '0,5% off'],
        ['en', '0.5% off'],
        ['invalid_locale!', '0.5% off'],
      ] as const) {
        await act(() => i18next.changeLanguage(language))
        expect(screen.getByText(expected)).toBeVisible()
      }
      // 中文语境附带百分比存根；测试环境无翻译资源，键按原文插值。
      await act(() => i18next.changeLanguage('zhCN'))
      expect(screen.getByText('-0.5%')).toBeVisible()
      // 存根与折数同样对读屏隐藏，完整句由主胶囊的 aria-label 承担。
      const pill = container.querySelector('.plaza-promo') as HTMLElement
      const stub = pill.querySelector('.plaza-promo__stub')
      expect(stub).toHaveTextContent('-0.5%')
      expect(stub).toHaveAttribute('aria-hidden', 'true')
      expect(pill.getAttribute('aria-label')).toContain('9.95 fold')
    } finally {
      await act(() => i18next.changeLanguage(previous))
    }
  })
})

describe('ModelPriceCell 折扣展示', () => {
  it('选中带折扣的分组时渲染划线标准价与折扣标', () => {
    const { container } = render(
      <ModelPriceCell
        model={discountedModel}
        options={{ selectedGroup: 'vip', tokenUnit: 'M' }}
      />
    )

    const strikes = container.querySelectorAll('s')
    // 输入价与输出价各一条划线，且都是倍率 1 的标准价
    expect(strikes).toHaveLength(2)
    expect([...strikes].map((el) => el.textContent)).toEqual([
      formatPriceAtRatio(discountedModel, 'input', 'M', 1, false, 1, 1),
      formatPriceAtRatio(discountedModel, 'output', 'M', 1, false, 1, 1),
    ])

    // 个人 0.7 → 相对标准价降 30%
    expect(screen.getByText('30% off')).toBeVisible()
    expect(screen.queryByText(/^-\d+%$/)).not.toBeInTheDocument()
  })

  it('无折扣时不渲染任何划线或折扣标', () => {
    const plain = { ...baseModel, group_ratio: { vip: 1, default: 1 } }
    const { container } = render(
      <ModelPriceCell
        model={plain}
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
    // 表格价格列窄，票券用紧凑版：不写「Save up to」，最低价分组由说明行给出。
    expect(screen.getByText('30% off')).toBeVisible()
    expect(screen.queryByText('Save up to 30%')).not.toBeInTheDocument()
  })

  it('卡片三列各有原价，缓存单元格不重复显示整体折扣', () => {
    const model = { ...discountedModel, cache_ratio: 0.5 }
    const { container, rerender } = render(
      <ModelCard model={model} onClick={vi.fn()} selectedGroup='vip' />
    )
    expect(container.querySelectorAll('s')).toHaveLength(3)
    expect(screen.getByText('30% off')).toBeVisible()
    expect(screen.queryByText(/^-\d+%$/)).not.toBeInTheDocument()
    rerender(
      <CachedPriceCell model={model} options={{ selectedGroup: 'vip' }} />
    )
    expect(container.querySelectorAll('s')).toHaveLength(1)
    expect(screen.queryByText(/%/)).not.toBeInTheDocument()
  })

  it('个人倍率高于组价时并列警示，而不是静默', () => {
    const model = {
      ...baseModel,
      group_ratio: { vip: 0.75 },
      user_discount_ratios: { vip: { 'gpt-4o': 0.9 } },
    }
    render(<ModelPriceCell model={model} options={{ selectedGroup: 'vip' }} />)
    expect(screen.getByText('10% off')).toBeVisible()
    expect(screen.getByText('Above group price · 0.75×')).toBeVisible()
  })

  it('加价分组：显示倍率与加价百分比，不写「30 折」', () => {
    const model = { ...baseModel, group_ratio: { vip: 3, default: 1 } }
    const { container } = render(
      <ModelPriceCell model={model} options={{ selectedGroup: 'vip' }} />
    )
    expect(screen.getByText('3×')).toBeVisible()
    expect(screen.getByText('+200%')).toBeVisible()
    expect(container.querySelectorAll('s')).toHaveLength(0)
  })

  it('隐藏优惠展示开关：折扣与加价票券、划线标准价一并隐藏', () => {
    const increased = { ...baseModel, group_ratio: { vip: 3, default: 1 } }
    const { container, rerender } = render(
      <OfferDisplayContext.Provider value>
        <ModelPriceCell model={increased} options={{ selectedGroup: 'vip' }} />
      </OfferDisplayContext.Provider>
    )
    expect(screen.queryByText('3×')).not.toBeInTheDocument()
    expect(screen.queryByText('+200%')).not.toBeInTheDocument()
    expect(container.querySelector('.plaza-promo')).toBeNull()

    rerender(
      <OfferDisplayContext.Provider value>
        <ModelPriceCell
          model={discountedModel}
          options={{ selectedGroup: 'vip' }}
        />
      </OfferDisplayContext.Provider>
    )
    expect(screen.queryByText('30% off')).not.toBeInTheDocument()
    expect(container.querySelector('.plaza-promo')).toBeNull()
    expect(container.querySelectorAll('s')).toHaveLength(0)

    const card = render(
      <OfferDisplayContext.Provider value>
        <ModelCard
          model={discountedModel}
          onClick={vi.fn()}
          selectedGroup='vip'
        />
      </OfferDisplayContext.Provider>
    )
    expect(card.container.querySelector('.plaza-promo')).toBeNull()
    expect(card.container.querySelectorAll('s')).toHaveLength(0)
    expect(card.container.querySelector('[data-slot="card"]')).toHaveAttribute(
      'data-promo',
      'none'
    )
  })

  it('隐藏优惠展示开关：真实活动票券与划线隐藏，静态 0 价 FREE 保留', () => {
    const promoModel: PricingModel = {
      ...baseModel,
      id: 3,
      model_name: 'promo-model',
      enable_groups: ['vip', 'default'],
      group_ratio: { vip: 0.5, default: 1 },
      serverNow: 100,
      promo: {
        source: 'campaign',
        label: 'Holiday deal',
        groups: ['vip'],
        kind: 'discount',
        factor: 0.8,
        ends_at: 3701,
      },
    }
    const card = render(
      <ModelCard model={promoModel} onClick={vi.fn()} selectedGroup='vip' />
    )
    expect(card.container.querySelector('.plaza-promo')).not.toBeNull()
    expect(card.container.querySelector('[data-slot="card"]')).toHaveAttribute(
      'data-promo',
      'active'
    )
    expect(card.container.querySelectorAll('s').length).toBeGreaterThan(0)
    card.unmount()

    const hidden = render(
      <OfferDisplayContext.Provider value>
        <ModelCard model={promoModel} onClick={vi.fn()} selectedGroup='vip' />
      </OfferDisplayContext.Provider>
    )
    expect(hidden.container.querySelector('.plaza-promo')).toBeNull()
    expect(
      hidden.container.querySelector('[data-slot="card"]')
    ).toHaveAttribute('data-promo', 'none')
    expect(hidden.container.querySelectorAll('s')).toHaveLength(0)
    hidden.unmount()

    const freeModel: PricingModel = {
      ...baseModel,
      id: 4,
      model_name: 'free-model',
      model_ratio: 0,
      completion_ratio: 1,
      enable_groups: ['default'],
      group_ratio: { default: 1 },
      price: {
        base_input: 0,
        base_output: 0,
        effective_input: 0,
        effective_output: 0,
      },
    }
    render(
      <OfferDisplayContext.Provider value>
        <ModelOfferBadge model={freeModel} />
      </OfferDisplayContext.Provider>
    )
    expect(screen.getByText('FREE')).toBeVisible()
  })

  it('隐藏优惠展示开关：动态计价卡片保留实付价，只去掉票券与标准价划线', () => {
    const dynamicModel: PricingModel = {
      ...baseModel,
      id: 5,
      model_name: 'dynamic-model',
      enable_groups: ['vip', 'default'],
      group_ratio: { vip: 0.2, default: 1 },
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("base", p * 8 + c * 40)',
    }
    const visible = render(
      <ModelCard model={dynamicModel} onClick={vi.fn()} selectedGroup='vip' />
    )
    const priceBefore =
      visible.container.querySelector('.plaza-card__price')?.textContent
    expect(priceBefore).toBeTruthy()
    expect(visible.container.querySelector('.plaza-promo')).not.toBeNull()
    expect(visible.container.querySelectorAll('s').length).toBeGreaterThan(0)
    visible.unmount()

    const hidden = render(
      <OfferDisplayContext.Provider value>
        <ModelCard model={dynamicModel} onClick={vi.fn()} selectedGroup='vip' />
      </OfferDisplayContext.Provider>
    )
    expect(hidden.container.querySelector('.plaza-promo')).toBeNull()
    expect(hidden.container.querySelectorAll('s')).toHaveLength(0)
    expect(
      hidden.container.querySelector('.plaza-card__price')?.textContent
    ).toBe(priceBefore)
  })

  it('bounds tiny discounts and compares near-free discounts with a comparator', () => {
    const { rerender } = render(
      <ModelPriceCell
        model={{
          ...baseModel,
          group_ratio: { vip: 1 },
          user_discount_ratios: { vip: { 'gpt-4o': 0.9995 } },
        }}
        options={{ selectedGroup: 'vip' }}
      />
    )
    expect(screen.getByText('<0.1% off')).toBeVisible()
    rerender(
      <ModelPriceCell
        model={{
          ...baseModel,
          group_ratio: { vip: 1 },
          user_discount_ratios: { vip: { 'gpt-4o': 0.0005 } },
        }}
        options={{ selectedGroup: 'vip' }}
      />
    )
    expect(screen.getByText('>99.9% off')).toBeVisible()
  })

  it('formats increases above 100% normally instead of clamping them', () => {
    const { rerender } = render(
      <ModelPriceCell
        model={{ ...baseModel, group_ratio: { vip: 2, default: 1 } }}
        options={{ selectedGroup: 'vip' }}
      />
    )
    expect(screen.getByText('2×')).toBeVisible()
    expect(screen.getByText('+100%')).toBeVisible()
    rerender(
      <ModelPriceCell
        model={{ ...baseModel, group_ratio: { vip: 1.00005, default: 1 } }}
        options={{ selectedGroup: 'vip' }}
      />
    )
    expect(screen.getByText('1×')).toBeVisible()
    expect(screen.getByText('+<0.1%')).toBeVisible()
  })

  it.each([
    { model_ratio: 0 },
    { price_missing: true },
  ] as Partial<PricingModel>[])('免费或未配置价格时不展示折扣 %o', (fields) => {
    const model = { ...discountedModel, ...fields }
    const { container } = render(
      <>
        <ModelCard model={model} onClick={vi.fn()} selectedGroup='vip' />
        <ModelPriceCell model={model} options={{ selectedGroup: 'vip' }} />
      </>
    )
    expect(container.querySelectorAll('s')).toHaveLength(0)
    expect(screen.queryAllByText(/%/)).toHaveLength(0)
  })

  it('动态表达式价格同样以标准价划线：按条目 key 对照', () => {
    const model: PricingModel = {
      ...discountedModel,
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("base", p * 1 + c * 4)',
    }
    const { container } = render(
      <>
        <ModelCard model={model} onClick={vi.fn()} selectedGroup='vip' />
        <ModelPriceCell model={model} options={{ selectedGroup: 'vip' }} />
      </>
    )
    // 卡片两条 + 表格两条：动态 input/output 各自对照倍率 1 的标准价
    expect(container.querySelectorAll('s')).toHaveLength(4)
    expect(
      [...container.querySelectorAll('s')].map((el) => el.textContent)
    ).toEqual(['$1', '$4', '1', '4'])
    expect(screen.getAllByText('30% off')).toHaveLength(2)
  })
})
