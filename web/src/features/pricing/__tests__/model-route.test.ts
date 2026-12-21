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
import { describe, expect, test } from 'vitest'

import { resolveModelRoute, suggestModels } from '../lib/model-route'
import type { PricingModel } from '../types'

function pricingModel(
  modelName: string,
  overrides: Partial<PricingModel> = {}
): PricingModel {
  return {
    id: 1,
    model_name: modelName,
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 1,
    enable_groups: ['default'],
    ...overrides,
  }
}

const models = [
  pricingModel('midjourney-v7', { aliases: ['mj-v7', 'mj_v7'] }),
  pricingModel('HappyHorse'),
  pricingModel('deepseek-chat'),
  pricingModel('deepseek-search', { kind: 'tool' }),
  pricingModel('midjourney-niji7', { aliases: ['mj-niji7'] }),
]

describe('resolveModelRoute', () => {
  test('exact name wins and needs no rewrite', () => {
    expect(resolveModelRoute(models, 'deepseek-chat')).toMatchObject({
      kind: 'exact',
      model: { model_name: 'deepseek-chat' },
    })
  })

  test('resolves case-insensitively', () => {
    // 上游名字是 HappyHorse，手打只会是小写。
    expect(resolveModelRoute(models, 'happyhorse')).toMatchObject({
      kind: 'case',
      model: { model_name: 'HappyHorse' },
    })
  })

  test('resolves folded aliases to the main model', () => {
    // 别名行被折叠出列表，但调用方手里往往是上游别名。
    expect(resolveModelRoute(models, 'MJ-V7')).toMatchObject({
      kind: 'alias',
      model: { model_name: 'midjourney-v7' },
    })
  })

  test('resolves a prefix only when it is unique', () => {
    expect(resolveModelRoute(models, 'midjourney-niji')).toMatchObject({
      kind: 'prefix',
      model: { model_name: 'midjourney-niji7' },
    })
    // deepseek 命中两个模型：不猜，返回空，由候选列表接手。
    expect(resolveModelRoute(models, 'deepseek')).toBeNull()
  })

  test('returns null for empty and unknown segments', () => {
    expect(resolveModelRoute(models, '')).toBeNull()
    expect(resolveModelRoute(models, '   ')).toBeNull()
    expect(resolveModelRoute(models, 'no-such-model')).toBeNull()
    expect(resolveModelRoute([], 'deepseek-chat')).toBeNull()
  })
})

describe('suggestModels', () => {
  test('prefix matches rank above substring matches', () => {
    const names = suggestModels(models, 'deepseek').map((m) => m.model_name)
    expect(names).toEqual(['deepseek-chat', 'deepseek-search'])
  })

  test('finds a model through its alias', () => {
    const names = suggestModels(models, 'mj-niji').map((m) => m.model_name)
    expect(names).toEqual(['midjourney-niji7'])
  })

  test('falls back to vendor text and caps the list', () => {
    const vendorModels = Array.from({ length: 8 }, (_, index) =>
      pricingModel(`acme-${index}`, { vendor_name: 'Acme Labs' })
    )
    expect(suggestModels(vendorModels, 'acme', 3)).toHaveLength(3)
    expect(suggestModels(models, 'zzz')).toEqual([])
  })
})
