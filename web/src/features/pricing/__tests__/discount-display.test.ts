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
import { describe, expect, it } from 'vitest'

import { buildDiscountedPrices } from '../lib/discount-display'
import {
  formatFold,
  formatPercentMagnitude,
  usesFoldNotation,
} from '../lib/discount-format'
import { getPriceBand, getSortPrice } from '../lib/filters'
import {
  getDisplayGroupRatio,
  getDisplayPricing,
  getStandardOffer,
  hasQuotablePrice,
  isGroupUnavailable,
} from '../lib/model-helpers'
import { promoRemaining } from '../lib/plaza'
import { formatPrice, formatPriceAtRatio } from '../lib/price'
import type { PricingModel } from '../types'

function makeModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'gpt-4o',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 4,
    enable_groups: ['vip', 'default'],
    group_ratio: { vip: 0.9, default: 1 },
    ...overrides,
  } as PricingModel
}

describe('plaza promotion pricing', () => {
  const promo = {
    source: 'campaign',
    kind: 'discount',
    factor: 0.8,
    ends_at: 200,
  } as const
  const offer = makeModel({
    promo: { ...promo, groups: ['vip'] },
    group_ratio: { vip: 0.75, default: 1 },
    serverNow: 100,
    price: {
      base_input: 4,
      base_output: 10,
      effective_input: 3.2,
      effective_output: 8,
    },
  })

  it.each([
    [0.7, 0.6, true],
    [0.6, 0.6, true],
    [0.4, 0.4, false],
  ] as const)(
    'compares the promo path to personal rate %s without stacking',
    (personal, ratio, wins) => {
      const model = {
        ...offer,
        user_discount_ratios: { vip: { '*': personal } },
      }
      for (const group of ['vip', 'all', undefined]) {
        expect(getDisplayGroupRatio(model, group)).toBeCloseTo(ratio)
        expect(Boolean(getDisplayPricing(model, group).promo)).toBe(wins)
        expect(getStandardOffer(model, group).baseRatio).toBe(0.75)
        expect(getSortPrice(model, 'input', group)).toBeCloseTo(4 * ratio)
        expect(getSortPrice(model, 'output', group)).toBeCloseTo(10 * ratio)
      }
    }
  )

  it('only discounts eligible groups and keeps the cheapest group and original together', () => {
    const model = { ...offer, user_discount_ratios: { default: { '*': 0.25 } } }
    expect(getDisplayGroupRatio(offer, 'default')).toBe(1)
    expect(getSortPrice(offer, 'input', 'default')).toBe(4)
    expect(getDisplayPricing(model, 'all').promo).toBeUndefined()
    expect(getStandardOffer(model, 'all')).toMatchObject({
      baseRatio: 1,
      ratio: 0.25,
      group: 'default',
      source: 'personal',
    })
    expect(getPriceBand(model)).toBe('low')
    expect(getPriceBand(model, 'vip')).toBe('medium')
  })

  it('restores the personal replacement rate at expiry, even when higher than the group rate', () => {
    for (const current of [offer.promo, undefined]) {
      const model = {
        ...offer,
        promo: current,
        serverNow: 200,
        user_discount_ratios: { vip: { '*': 0.9 } },
      }
      expect(getDisplayGroupRatio(model, 'vip')).toBe(0.9)
      expect(getSortPrice(model, 'input')).toBe(3.6)
      // 无活动时个人倍率直接生效：相对标准价仍是 9 折，但高于组价 0.75 要并列警示。
      const standard = getStandardOffer(model, 'vip')
      expect(standard.ratio).toBe(0.9)
      expect(standard.offPercent).toBeCloseTo(0.1, 9)
      expect(standard.aboveGroupPrice).toBe(true)
    }
  })

  it('keeps zero-factor promos free in sorting and price bands', () => {
    const model = { ...offer, promo: { ...promo, groups: null, factor: 0 } }
    expect(getSortPrice(model, 'output')).toBe(0)
    expect(getPriceBand(model)).toBe('free')
  })

  it.each([
    [1, 'hours', 1],
    [3601, 'hours', 2],
    [86400, 'hours', 24],
    [86401, 'days', 2],
    [172800, 'days', 2],
  ])(
    'rounds %s remaining seconds up to the visible unit',
    (seconds, unit, count) => {
      expect(promoRemaining(100 + Number(seconds), 100)).toMatchObject({
        unit,
        count,
      })
    }
  )
  it('removes the countdown at and after expiry', () => {
    expect(promoRemaining(100, 100)).toBeNull()
    expect(promoRemaining(99, 100)).toBeNull()
  })
})

describe('getStandardOffer 边界', () => {
  it('个人折扣命中 * 兜底行、精确模型行优先于兜底行', () => {
    const wildcard = makeModel({ user_discount_ratios: { vip: { '*': 0.8 } } })
    expect(getStandardOffer(wildcard, 'vip')).toMatchObject({
      ratio: 0.8,
      baseRatio: 0.9,
      source: 'personal',
    })
    const exact = makeModel({
      user_discount_ratios: { vip: { '*': 0.8, 'gpt-4o': 0.6 } },
    })
    expect(getStandardOffer(exact, 'vip').ratio).toBe(0.6)
  })

  it('个人倍率等于组价时仍是相对标准价的 9 折，不标高于组价', () => {
    const same = makeModel({ user_discount_ratios: { vip: { 'gpt-4o': 0.9 } } })
    const offer = getStandardOffer(same, 'vip')
    expect(offer.ratio).toBe(0.9)
    expect(offer.offPercent).toBeCloseTo(0.1, 9)
    expect(offer.aboveGroupPrice).toBe(false)
  })

  it('个人倍率高于组价：相对标准价仍给折扣，同时标记高于分组价', () => {
    const higher = makeModel({
      user_discount_ratios: { vip: { 'gpt-4o': 0.95 } },
    })
    const offer = getStandardOffer(higher, 'vip')
    expect(offer.ratio).toBe(0.95)
    expect(offer.offPercent).toBeCloseTo(0.05, 9)
    expect(offer.aboveGroupPrice).toBe(true)
    expect(offer.isIncrease).toBe(false)
  })

  it('非法倍率（0、负数、非有限值、1）不生效，回落到分组倍率', () => {
    for (const rate of [0, -0.5, Number.NaN, 1]) {
      const model = makeModel({
        user_discount_ratios: { vip: { 'gpt-4o': rate } },
      })
      const offer = getStandardOffer(model, 'vip')
      expect(offer.ratio).toBe(0.9)
      expect(offer.source).toBe('group')
      expect(offer.offPercent).toBeCloseTo(0.1, 9)
    }
  })

  it('并列最低价：折扣幅度与基准无关，顺序无关；归属按 enable_groups 顺序', () => {
    const make = (enable_groups: string[]) =>
      makeModel({
        enable_groups,
        group_ratio: { default: 1, vip: 0.4 },
        user_discount_ratios: {
          default: { 'gpt-4o': 0.6 },
          vip: { 'gpt-4o': 0.6 },
        },
      })
    for (const groups of [
      ['default', 'vip'],
      ['vip', 'default'],
    ]) {
      const all = getStandardOffer(make(groups), 'all')
      expect(all.ratio).toBe(0.6)
      expect(all.offPercent).toBeCloseTo(0.4, 9)
      expect(all.group).toBe(groups[0])
    }
    // 明确选中某个分组时按该组的基准倍率归因
    expect(getStandardOffer(make(['default', 'vip']), 'default')).toMatchObject(
      {
        baseRatio: 1,
        source: 'personal',
      }
    )
    expect(getStandardOffer(make(['vip', 'default']), 'vip')).toMatchObject({
      baseRatio: 0.4,
      source: 'personal',
    })
  })

  it('最低价组本身就是组倍率折扣时照样展示（标准价基准）', () => {
    const cheaperBase = makeModel({
      enable_groups: ['default', 'vip'],
      group_ratio: { default: 0.8, vip: 0.9 },
      user_discount_ratios: { vip: { 'gpt-4o': 0.85 } },
    })
    const offer = getStandardOffer(cheaperBase, 'all')
    expect(offer.group).toBe('default')
    expect(offer.source).toBe('group')
    expect(offer.ratio).toBe(0.8)
    expect(offer.offPercent).toBeCloseTo(0.2, 9)
  })

  it('分组不可用时由 isGroupUnavailable 拦截，不回退到其它组', () => {
    const model = makeModel({
      user_discount_ratios: { vip: { 'gpt-4o': 0.7 } },
    })
    expect(isGroupUnavailable(model, 'team-x')).toBe(true)
    expect(isGroupUnavailable(model, 'vip')).toBe(false)
    expect(isGroupUnavailable(model, 'all')).toBe(false)
    expect(isGroupUnavailable(model, undefined)).toBe(false)
  })

  it('免费或未配置的模型没有可报价标准价（不挂折扣）', () => {
    expect(hasQuotablePrice(makeModel())).toBe(true)
    expect(
      hasQuotablePrice(
        makeModel({
          model_ratio: 0,
          user_discount_ratios: { vip: { '*': 0.5 } },
        })
      )
    ).toBe(false)
    expect(hasQuotablePrice(makeModel({ price_missing: true }))).toBe(false)
    expect(hasQuotablePrice(makeModel({ quota_type: 1, model_price: 0 }))).toBe(
      false
    )
  })
})

describe('buildDiscountedPrices（标准价划线）', () => {
  it('划线原价等于倍率 1 的标准价（同格式、同单位），降幅相对标准价', () => {
    const model = makeModel({
      user_discount_ratios: { vip: { 'gpt-4o': 0.7 } },
    })
    const standard = formatPriceAtRatio(model, 'input', 'M', 1, false, 1, 1)
    const prices = buildDiscountedPrices(
      model,
      ['input'],
      'M',
      false,
      1,
      1,
      'vip'
    )
    expect(prices?.[0].original).toBe(standard)
    expect(prices?.[0].offPercent).toBeCloseTo(0.3, 6)
  })

  it('折后价严格低于划线标准价', () => {
    const model = makeModel({
      user_discount_ratios: { vip: { 'gpt-4o': 0.7 } },
    })
    const discounted = formatPrice(model, 'input', 'M', false, 1, 1, 'vip')
    const original = formatPriceAtRatio(model, 'input', 'M', 1, false, 1, 1)

    const toNumber = (text: string) =>
      Number.parseFloat(text.replaceAll(/[^\d.]/g, ''))

    expect(toNumber(discounted)).toBeLessThan(toNumber(original))
    expect(toNumber(discounted) / toNumber(original)).toBeCloseTo(0.7, 2)
  })

  it('多个价格类型各自产出标准价，顺序与传入一致', () => {
    const model = makeModel({
      user_discount_ratios: { vip: { 'gpt-4o': 0.7 } },
    })
    const prices = buildDiscountedPrices(
      model,
      ['input', 'output'],
      'M',
      false,
      1,
      1,
      'vip'
    )
    expect(prices).toHaveLength(2)
    expect(prices?.[1].original).toBe(
      formatPriceAtRatio(model, 'output', 'M', 1, false, 1, 1)
    )
  })

  it('无折扣、加价、免费模型都返回 null', () => {
    const plain = makeModel({ group_ratio: { vip: 1, default: 1 } })
    expect(
      buildDiscountedPrices(plain, ['input'], 'M', false, 1, 1, 'vip')
    ).toBeNull()
    const increased = makeModel({ group_ratio: { vip: 3, default: 1 } })
    expect(
      buildDiscountedPrices(increased, ['input'], 'M', false, 1, 1, 'vip')
    ).toBeNull()
    const free = makeModel({
      model_ratio: 0,
      user_discount_ratios: { vip: { '*': 0.5 } },
    })
    expect(
      buildDiscountedPrices(free, ['input'], 'M', false, 1, 1, 'vip')
    ).toBeNull()
  })

  it('按次计费模型的标准价用 model_price × 1', () => {
    const model = makeModel({
      quota_type: 1,
      model_price: 0.02,
      user_discount_ratios: { vip: { 'gpt-4o': 0.5 } },
    })
    const prices = buildDiscountedPrices(
      model,
      ['input'],
      'M',
      false,
      1,
      1,
      'vip'
    )
    expect(prices?.[0].original).toBe(
      formatPriceAtRatio(model, 'input', 'M', 1, false, 1, 1)
    )
    expect(prices?.[0].offPercent).toBeCloseTo(0.5, 6)
  })
})

describe('getStandardOffer（以标准价为基准的综合折扣）', () => {
  /** jieapi.cn 2026-12-25 实测的 kimi-k3.2-flash 形状：五组 + 全部组活动 0.8 */
  const kimi = () =>
    makeModel({
      model_name: 'kimi-k3.2-flash',
      enable_groups: ['default', 'kimi', 'zhipu', 'cn', 'lite'],
      group_ratio: { default: 1, kimi: 0.65, zhipu: 0.6, cn: 0.5, lite: 0.4 },
      serverNow: 100,
      promo: {
        source: 'new_model',
        kind: 'discount',
        factor: 0.8,
        ends_at: 200,
      },
    })

  it('全部视图取最低价组并给出综合折扣（标准价基准）', () => {
    const offer = getStandardOffer(kimi())
    expect(offer.group).toBe('lite')
    expect(offer.baseRatio).toBe(0.4)
    expect(offer.ratio).toBeCloseTo(0.32, 9)
    expect(offer.source).toBe('promo')
    expect(offer.offPercent).toBeCloseTo(0.68, 9)
    expect(offer.hasDiscount).toBe(true)
    expect(offer.isIncrease).toBe(false)
    expect(offer.isFree).toBe(false)
  })

  it.each([
    ['default', 0.8, 20],
    ['kimi', 0.52, 48],
    ['zhipu', 0.48, 52],
    ['cn', 0.4, 60],
    ['lite', 0.32, 68],
  ] as const)(
    '选中 %s 只按该组计算（r=%s → -%s%%）',
    (group, ratio, percent) => {
      const offer = getStandardOffer(kimi(), group)
      expect(offer.group).toBe(group)
      expect(offer.ratio).toBeCloseTo(ratio, 9)
      expect(offer.offPercent * 100).toBeCloseTo(percent, 6)
    }
  )

  it('关闭活动后只剩分组倍率本身', () => {
    const offer = getStandardOffer({ ...kimi(), serverNow: 200 })
    expect(offer.group).toBe('lite')
    expect(offer.ratio).toBe(0.4)
    expect(offer.source).toBe('group')
    expect(offer.offPercent).toBeCloseTo(0.6, 9)
  })

  it('限组活动：未参与的组只按组倍率，并列时优先活动归属', () => {
    const model = {
      ...kimi(),
      promo: { ...kimi().promo!, groups: ['cn'] },
    }
    const all = getStandardOffer(model)
    // cn 0.5×0.8 = 0.4 与 lite 0.4 并列：同价优先有活动归属的组
    expect(all.group).toBe('cn')
    expect(all.source).toBe('promo')
    expect(all.ratio).toBeCloseTo(0.4, 9)
    const lite = getStandardOffer(model, 'lite')
    expect(lite.source).toBe('group')
    expect(lite.promo).toBeUndefined()
    expect(lite.offPercent).toBeCloseTo(0.6, 9)
    // 未参与活动的组只要更低，就取代活动组成为「全部」的归属
    const cheaper = getStandardOffer({
      ...model,
      group_ratio: { ...model.group_ratio, lite: 0.3 },
    })
    expect(cheaper.group).toBe('lite')
    expect(cheaper.source).toBe('group')
    expect(cheaper.promo).toBeUndefined()
  })

  it('个人折扣是绝对折：更低才胜出，不与活动叠乘', () => {
    const model: PricingModel = {
      ...makeModel(),
      user_discount_ratios: { vip: { 'gpt-4o': 0.5 } },
      serverNow: 100,
      promo: {
        source: 'campaign',
        kind: 'discount',
        factor: 0.8,
        ends_at: 200,
      },
    }
    // vip: min(0.9×0.8=0.72, 0.5)=0.5；default: 1×0.8=0.8 → 全部视图取 vip
    const offer = getStandardOffer(model)
    expect(offer.group).toBe('vip')
    expect(offer.source).toBe('personal')
    expect(offer.ratio).toBe(0.5)
    expect(offer.promo).toBeUndefined()
    expect(offer.personalRate).toBe(0.5)
    expect(offer.offPercent).toBeCloseTo(0.5, 9)
  })

  it('无活动时个人折扣直接生效，高于组价也要如实提示', () => {
    const model = {
      ...makeModel({ group_ratio: { vip: 0.5, default: 1 } }),
      user_discount_ratios: { vip: { 'gpt-4o': 0.9 } },
    }
    const vip = getStandardOffer(model, 'vip')
    expect(vip.source).toBe('personal')
    expect(vip.ratio).toBe(0.9)
    expect(vip.offPercent).toBeCloseTo(0.1, 9)
    expect(vip.aboveGroupPrice).toBe(true)
    expect(vip.hasDiscount).toBe(true)
    // 全部视图仍取实付最低的组：0.9 仍低于 default 组价 1，因此归属 vip 并保留警示
    const all = getStandardOffer(model)
    expect(all.group).toBe('vip')
    expect(all.ratio).toBe(0.9)
    expect(all.aboveGroupPrice).toBe(true)
    // 另一个组本身更便宜时，全部视图改选那个组，不带个人折扣
    const cheaper = getStandardOffer({
      ...model,
      group_ratio: { vip: 0.5, default: 0.8 },
    })
    expect(cheaper.group).toBe('default')
    expect(cheaper.source).toBe('group')
    expect(cheaper.ratio).toBe(0.8)
    expect(cheaper.aboveGroupPrice).toBe(false)
  })

  it('限免只标 FREE，不产生 0 折 / -100%', () => {
    const model = {
      ...kimi(),
      promo: { ...kimi().promo!, factor: 0, kind: 'free' as const },
    }
    const offer = getStandardOffer(model, 'cn')
    expect(offer.ratio).toBe(0)
    expect(offer.source).toBe('free')
    expect(offer.isFree).toBe(true)
    expect(offer.hasDiscount).toBe(false)
  })

  it('r ≥ 1 不叫折扣：加价与活动后回到标准价分别处理', () => {
    const increased = getStandardOffer(
      makeModel({ group_ratio: { vip: 3, default: 1 } }),
      'vip'
    )
    expect(increased.ratio).toBe(3)
    expect(increased.isIncrease).toBe(true)
    expect(increased.hasDiscount).toBe(false)
    expect(increased.offPercent).toBeCloseTo(-2, 9)

    // 加价组叠活动后仍高于标准价：1.5 × 0.8 = 1.2
    const stillHigher = getStandardOffer(
      makeModel({
        group_ratio: { vip: 1.5, default: 1 },
        serverNow: 100,
        promo: {
          source: 'campaign',
          kind: 'discount',
          factor: 0.8,
          ends_at: 200,
        },
      }),
      'vip'
    )
    expect(stillHigher.ratio).toBeCloseTo(1.2, 9)
    expect(stillHigher.isIncrease).toBe(true)
    expect(stillHigher.hasDiscount).toBe(false)

    // 活动后恰好等于标准价：既无折扣也不标加价
    const neutral = getStandardOffer(
      makeModel({
        group_ratio: { vip: 1.25, default: 1 },
        serverNow: 100,
        promo: {
          source: 'campaign',
          kind: 'discount',
          factor: 0.8,
          ends_at: 200,
        },
      }),
      'vip'
    )
    expect(neutral.ratio).toBeCloseTo(1, 9)
    expect(neutral.hasDiscount).toBe(false)
    expect(neutral.isIncrease).toBe(false)
  })
})

describe('formatFold / formatPercentMagnitude', () => {
  it('折 = 倍率 × 10，保留两位小数并去掉尾零', () => {
    expect(formatFold(0.2)).toBe('2')
    expect(formatFold(0.32)).toBe('3.2')
    expect(formatFold(0.4)).toBe('4')
    expect(formatFold(0.52)).toBe('5.2')
    expect(formatFold(0.655)).toBe('6.55')
  })

  it('极小正倍率不显示 0 折，接近 1 不溢出成 10 折', () => {
    expect(formatFold(0.0005)).toBe('<0.01')
    expect(formatFold(0)).toBe('0')
    expect(formatFold(0.9995)).toBe('9.99')
    expect(formatFold(0.99999)).toBe('9.99')
  })

  it('百分比沿用防舍入边界', () => {
    expect(formatPercentMagnitude(68, false)).toBe('68')
    expect(formatPercentMagnitude(0.05, false)).toBe('<0.1')
    expect(formatPercentMagnitude(99.95, false)).toBe('>99.9')
    expect(formatPercentMagnitude(200, true)).toBe('200')
  })

  it('只有中文语境使用「折」', () => {
    expect(usesFoldNotation('zh')).toBe(true)
    expect(usesFoldNotation('zh-CN')).toBe(true)
    expect(usesFoldNotation('zh-TW')).toBe(true)
    expect(usesFoldNotation('en')).toBe(false)
    expect(usesFoldNotation('ja')).toBe(false)
    expect(usesFoldNotation(undefined)).toBe(false)
  })
})
