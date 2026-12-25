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
    // 全部视图：vip 0.9 × 活动 0.5 = 0.45 → 主胶囊只写 -55%；
    // 辅助胶囊合并成「仅 vip · Holiday deal · 2 小时」——不重复组名与限定。
    expect(screen.getByText('-55%')).toBeVisible()
    expect(screen.getByText('Holiday deal')).toBeVisible()
    expect(screen.getByText('2 hours left')).toBeVisible()
    expect(screen.getByText('Only vip')).toBeVisible()
    // 卡片标题已有下架徽标，胶囊不再重复 Retiring；它只留在完整说明里。
    expect(screen.queryByText('Retiring')).toBeNull()
    const ticket = card?.querySelector('.plaza-promo') as HTMLElement | null
    expect(ticket).toHaveAttribute('data-promo-theme', '双旦')
    expect(ticket).toHaveAttribute('data-urgent', 'true')
    expect(ticket).toHaveAttribute(
      'title',
      'Save up to 55% · Only vip · Holiday deal · 2 hours left · Retiring'
    )
    expect(ticket?.querySelector('svg')).toBeNull()
    expect(card?.querySelector('.plaza-offer__meta')).toHaveTextContent(
      'Only vip·Holiday deal·2 hours left'
    )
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
    expect(screen.getByText('-55%')).toBeVisible()
    expect(screen.getByText('Selected groups only')).toBeVisible()
    // 选中具体分组时，胶囊不再重复归属分组；限组摘要与完整名单各司其职。
    expect(container.querySelector('.plaza-promo')).toHaveAttribute(
      'title',
      '55% off · Only vip · Holiday deal · 2 hours left · Retiring'
    )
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
    expect(screen.getByText('-30%')).toBeVisible()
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
    expect(screen.getByText('-64%')).toBeVisible()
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
    // 上新特惠与卡片标题的红色「上新」徽标重复：可见胶囊只留组与倒计时，
    // 活动名进 title 的完整说明。
    expect(screen.getByText('-55%')).toBeVisible()
    expect(screen.queryByText('New model offer')).toBeNull()
    expect(screen.getByText('1 hour left')).toBeVisible()
    expect(container.querySelector('.plaza-promo')).toHaveAttribute(
      'title',
      'Save up to 55% · vip · New model offer · 1 hour left'
    )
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
    expect(screen.getByText('-55%')).toBeVisible()
    expect(container.querySelectorAll('s')).toHaveLength(2)
    expect(
      [...container.querySelectorAll('s')].map((el) => el.textContent)
    ).toEqual(['$10', '$20'])
  })

  it.each([
    [0.8, '-20%'],
    [0.85, '-15%'],
    [0.995, '-0.5%'],
    // 比较符不是数字：极小/极大优惠改说「% off」，不拼成「-<0.1%」。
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
    // 限免只说一次「限时免费」，不再叠一枚「免费」存根。
    expect(screen.getByText('Free for a limited time')).toBeVisible()
    expect(screen.queryByText('FREE')).toBeNull()
    expect(screen.queryByText(/^-.*%$/)).toBeNull()
    expect(screen.getByText('2 days left')).toBeVisible()
    const newFlag = screen.getByText('New')
    expect(newFlag).toBeVisible()
    expect(newFlag).toHaveAttribute('data-lifecycle', 'new')
    const freePill = screen
      .getByText('Free for a limited time')
      .closest('.plaza-promo')
    expect(freePill).toHaveAttribute('data-offer', 'free')
    expect(freePill).toHaveAttribute(
      'title',
      'Free for a limited time · vip · New model offer · 2 days left'
    )
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /0\s*\/ 1M/
    )
    expect(screen.queryByText(/% off/)).toBeNull()
  })

  it('treats a zero-ratio group without a free offer as plain FREE, not limited-time free', () => {
    const model: PricingModel = {
      ...baseModel,
      group_ratio: { vip: 0, default: 1 },
      serverNow: 100,
      promo: {
        source: 'campaign',
        label: 'Holiday deal',
        kind: 'discount',
        factor: 0.8,
        ends_at: 3701,
      },
    }
    const { container } = render(
      <ModelPriceCell model={model} options={{ selectedGroup: 'vip' }} />
    )
    expect(screen.getByText('FREE')).toBeVisible()
    expect(screen.queryByText('Free for a limited time')).toBeNull()
    // 该组本来就免费，旁边活动与倒计时不能让它看起来像「限时」。
    expect(screen.queryByText('Holiday deal')).toBeNull()
    expect(screen.queryByText('2 hours left')).toBeNull()
    expect(container.querySelector('.plaza-promo')).toHaveAttribute(
      'title',
      'FREE'
    )
  })

  it('shows the lowest group and its full countdown in the condition capsule', () => {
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
    const { rerender } = render(<ModelOfferBadge model={model} />)
    // 全部视图：lite 0.4 × 0.8 = 0.32 → -68%，归属组写在辅助胶囊里。
    expect(screen.getByText('-68%')).toBeVisible()
    expect(screen.getByText('lite')).toBeVisible()
    expect(screen.getByText('4 days left')).toBeVisible()
    rerender(<ModelOfferBadge model={model} selectedGroup='cn' />)
    expect(screen.getByText('-60%')).toBeVisible()
    // 选中 cn 后筛选栏已标明归属，胶囊里不再重复组名，只剩倒计时。
    expect(screen.queryByText('cn')).toBeNull()
    expect(screen.getByText('4 days left')).toBeVisible()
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
    const pill = () => container.querySelector('.plaza-promo') as HTMLElement
    try {
      for (const [language, expected] of [
        ['zhCN', '-0.5%'],
        ['zhTW', '-0.5%'],
        ['fr', '-0,5%'],
        ['ru', '-0,5%'],
        ['ja', '-0.5%'],
        ['vi', '-0,5%'],
        ['en', '-0.5%'],
        ['invalid_locale!', '-0.5%'],
      ] as const) {
        await act(() => i18next.changeLanguage(language))
        expect(screen.getByText(expected)).toBeVisible()
      }
      // 主胶囊所有语言统一百分比；中文折数只留在完整说明里（测试环境无
      // 翻译资源，键按原文插值）。
      await act(() => i18next.changeLanguage('zhCN'))
      expect(pill().getAttribute('title')).toContain('9.95 fold')
      await act(() => i18next.changeLanguage('en'))
      expect(pill().getAttribute('title')).not.toContain('fold')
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

    // 个人 0.7 → 相对标准价降 30%：一个数字，只出现一次
    expect(screen.getByText('-30%')).toBeVisible()
    expect(screen.getAllByText('-30%')).toHaveLength(1)
    expect(screen.getByText('Your discount')).toBeVisible()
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
    // 表格也只用百分比主胶囊，最低价分组由辅助胶囊给出。
    expect(screen.getByText('-30%')).toBeVisible()
    expect(screen.getByText('vip')).toBeVisible()
    expect(screen.getByText('Your discount')).toBeVisible()
    expect(screen.queryByText('Save up to 30%')).not.toBeInTheDocument()
  })

  it('卡片三列各有原价，缓存单元格不重复显示整体折扣', () => {
    const model = { ...discountedModel, cache_ratio: 0.5 }
    const { container, rerender } = render(
      <ModelCard model={model} onClick={vi.fn()} selectedGroup='vip' />
    )
    expect(container.querySelectorAll('s')).toHaveLength(3)
    expect(screen.getByText('-30%')).toBeVisible()
    expect(screen.getAllByText('-30%')).toHaveLength(1)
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
    const { container } = render(
      <ModelPriceCell model={model} options={{ selectedGroup: 'vip' }} />
    )
    expect(screen.getByText('-10%')).toBeVisible()
    // 警示不放进会被截断的胶囊：单独一行、独立元素，始终可见。
    const warning = container.querySelector('.plaza-offer__warning')
    expect(warning).toBeVisible()
    expect(warning).toHaveTextContent('Above group price · 0.75×')
    expect(container.querySelector('.plaza-offer__meta')).not.toHaveTextContent(
      'Above group price'
    )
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
    expect(screen.getAllByText('-30%')).toHaveLength(2)
  })
})
