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
import { describe, expect, it, vi } from 'vitest'

import { CachedPriceCell } from '../components/cached-price-cell'
import { ModelCard } from '../components/model-card'
import { ModelPriceCell } from '../components/model-price-cell'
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
