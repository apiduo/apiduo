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

import {
  filterAndSortModels,
  filterByContextBand,
  filterByEndpointType,
  filterByKind,
  filterByPriceBand,
  filterByLicense,
  filterByQuotaType,
  filterByTag,
  filterByVendor,
  splitFilterValues,
} from '../lib/filters'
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
    completion_ratio: 1,
    enable_groups: ['default'],
    ...overrides,
  }
}

const models = [
  model('gpt-a', { vendor_name: 'OpenAI', license: 'closed' }),
  model('claude-b', { vendor_name: 'Anthropic', license: 'closed' }),
  model('llama-c', { vendor_name: 'Meta', license: 'open' }),
  model('search-tool', {
    vendor_name: 'DeepSeek',
    kind: 'tool',
    tags: '搜索,API',
    supported_endpoint_types: ['openai'],
    quota_type: 1,
  }),
  model('image-model', {
    vendor_name: 'Google',
    tags: 'image',
    supported_endpoint_types: ['image-generation'],
  }),
]

const names = (rows: PricingModel[]) => rows.map((row) => row.model_name)

describe('splitFilterValues', () => {
  test('accepts a single value (legacy link) and a comma list', () => {
    expect(splitFilterValues('OpenAI')).toEqual(['OpenAI'])
    expect(splitFilterValues('OpenAI, Anthropic')).toEqual([
      'OpenAI',
      'Anthropic',
    ])
    expect(splitFilterValues(undefined)).toEqual([])
    expect(splitFilterValues('all')).toEqual(['all'])
  })
})

describe('multi-select facets', () => {
  test('vendors are OR-ed inside the group', () => {
    expect(names(filterByVendor(models, 'OpenAI,Anthropic'))).toEqual([
      'gpt-a',
      'claude-b',
    ])
    // A single value keeps the old single-select behaviour.
    expect(names(filterByVendor(models, 'OpenAI'))).toEqual(['gpt-a'])
    expect(filterByVendor(models, 'all')).toHaveLength(models.length)
  })

  test('license filters open and closed together', () => {
    expect(names(filterByLicense(models, 'open'))).toEqual(['llama-c'])
    // Two rows have no license at all; "open or closed" is not "everything".
    expect(names(filterByLicense(models, 'open,closed'))).toEqual([
      'gpt-a',
      'claude-b',
      'llama-c',
    ])
    // Rows nobody classified are not "closed": they only match when asked.
    expect(filterByLicense(models, '')).toHaveLength(models.length)
  })

  test('kind treats an empty value as model', () => {
    expect(names(filterByKind(models, 'tool'))).toEqual(['search-tool'])
    expect(names(filterByKind(models, 'model'))).not.toContain('search-tool')
    expect(names(filterByKind(models, 'model,tool'))).toHaveLength(
      models.length
    )
  })

  test('tags match case-insensitively across several values', () => {
    expect(names(filterByTag(models, '搜索'))).toEqual(['search-tool'])
    expect(names(filterByTag(models, '搜索,IMAGE'))).toEqual([
      'search-tool',
      'image-model',
    ])
  })

  test('endpoint facets are OR-ed', () => {
    expect(
      names(filterByEndpointType(models, 'openai,image-generation'))
    ).toEqual(['search-tool', 'image-model'])
  })

  test('quota types can be combined', () => {
    expect(names(filterByQuotaType(models, 'request'))).toEqual(['search-tool'])
    expect(names(filterByQuotaType(models, 'token,request'))).toHaveLength(
      models.length
    )
  })
})

describe('price and context bands', () => {
  test('price bands use the same $/1M input price the card prints', () => {
    // calculateTokenPrice(input) = model_ratio * 2, so the band edges line up
    // with what a buyer reads on the card.
    const priced = [
      model('free', { model_ratio: 0 }),
      model('cheap', { model_ratio: 0.5 }), // $1/M
      model('mid', { model_ratio: 2 }), // $4/M
      model('pricey', { model_ratio: 10 }), // $20/M
      model('per-call', { quota_type: 1, model_price: 0.05 }),
    ]
    expect(names(filterByPriceBand(priced, 'free'))).toEqual(['free'])
    expect(names(filterByPriceBand(priced, 'low'))).toEqual(['cheap'])
    expect(names(filterByPriceBand(priced, 'medium'))).toEqual(['mid'])
    expect(names(filterByPriceBand(priced, 'high'))).toEqual(['pricey'])
    // A per-call model has no $/M, so it never claims to be cheap.
    expect(names(filterByPriceBand(priced, 'low'))).not.toContain('per-call')
    expect(filterByPriceBand(priced, 'all')).toHaveLength(priced.length)
  })

  test('context bands split at 8K / 32K / 128K', () => {
    const rows = [
      model('c-8k', { context_length: 8_000 }),
      model('c-8k1', { context_length: 8_001 }),
      model('c-32k', { context_length: 32_000 }),
      model('c-32k1', { context_length: 32_001 }),
      model('c-128k', { context_length: 128_000 }),
      model('no-context'),
    ]
    expect(names(filterByContextBand(rows, 'short'))).toEqual(['c-8k'])
    expect(names(filterByContextBand(rows, 'medium'))).toEqual([
      'c-8k1',
      'c-32k',
    ])
    expect(names(filterByContextBand(rows, 'long'))).toEqual(['c-32k1'])
    expect(names(filterByContextBand(rows, 'ultra'))).toEqual(['c-128k'])
    // No context window is not "short".
    expect(names(filterByContextBand(rows, 'short'))).not.toContain(
      'no-context'
    )
  })
})

test('bands use the selected group override, include $10 in high and exclude unpriced rows', () => {
  const rows = [
    model('personal', {
      enable_groups: ['default', 'vip'],
      group_ratio: { default: 1, vip: 3 },
      user_discount_ratios: { vip: { personal: 0.4 } },
    }),
    model('ten', { model_ratio: 5 }),
    model('missing', { price_missing: true, model_ratio: 37.5 }),
    model('dynamic', {
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("base", p * 2)',
      group_ratio: { default: 0.5 },
    }),
  ]
  expect(names(filterByPriceBand(rows, 'low'))).toEqual(['personal', 'dynamic'])
  expect(names(filterByPriceBand(rows, 'medium', 'default'))).toEqual([
    'personal',
  ])
  expect(names(filterByPriceBand(rows, 'high'))).toEqual(['ten'])
})
test('indexes original capability names, endpoint labels and paths, prioritizing exact names on default sort', () => {
  const rows = [
    model('a-gpt'),
    model('gpt', {
      supported_endpoint_types: ['embeddings'],
      capabilities: ['function_calling'],
    }),
  ]
  const search = (value: string) =>
    names(
      filterAndSortModels(rows, {
        search: value,
        vendor: 'all',
        group: 'all',
        quotaType: 'all',
        endpointType: 'all',
        tag: 'all',
        sortBy: 'name',
        capabilityLabels: { function_calling: '函数调用' },
        endpointLabels: { embeddings: '嵌入' },
        endpointMap: { embeddings: { path: '/v1/embeddings', method: 'POST' } },
      })
    )
  for (const q of [
    '函数调用',
    'function_calling',
    '嵌入',
    'embeddings',
    '/v1/embeddings',
  ]) {
    expect(search(q)).toEqual(['gpt'])
  }
  expect(search('GPT')).toEqual(['gpt', 'a-gpt'])
  expect(search('  GPT  ')).toEqual(['gpt', 'a-gpt'])
  expect(search('   ')).toEqual(['a-gpt', 'gpt'])
})
