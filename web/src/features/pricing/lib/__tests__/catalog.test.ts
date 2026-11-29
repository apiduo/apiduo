import { describe, expect, it } from 'vitest'

import { FILTER_ALL, SORT_OPTIONS } from '../../constants'
import type { PricingModel } from '../../types'
import { formatContext } from '../catalog'
import { filterAndSortModels } from '../filters'

const baseModel: PricingModel = {
  id: 1,
  model_name: 'catalog-model',
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 1,
  enable_groups: ['default'],
}

const defaultFilters = {
  search: '',
  vendor: FILTER_ALL,
  group: FILTER_ALL,
  quotaType: FILTER_ALL,
  endpointType: FILTER_ALL,
  tag: FILTER_ALL,
  sortBy: SORT_OPTIONS.NAME,
}

describe('formatContext', () => {
  it('renders large windows in K', () => {
    expect(formatContext(131072)).toBe('131K')
    expect(formatContext(1000)).toBe('1K')
  })

  it('keeps small windows as a plain number', () => {
    expect(formatContext(512)).toBe('512')
  })
})

describe('catalog search', () => {
  it('finds a model by its localized capability name', () => {
    const model: PricingModel = {
      ...baseModel,
      capabilities: ['function_calling'],
    }

    const result = filterAndSortModels([model], {
      ...defaultFilters,
      search: '函数调用',
      capabilityLabels: { function_calling: '函数调用' },
    })

    expect(result).toHaveLength(1)
  })

  it('finds a model by context window, exact or abbreviated', () => {
    const model: PricingModel = { ...baseModel, context_length: 131072 }

    expect(
      filterAndSortModels([model], { ...defaultFilters, search: '131072' })
    ).toHaveLength(1)
    expect(
      filterAndSortModels([model], { ...defaultFilters, search: '131k' })
    ).toHaveLength(1)
  })

  it('keeps the old fields searchable without labels', () => {
    const model: PricingModel = {
      ...baseModel,
      description: 'a reasoning model',
    }

    expect(
      filterAndSortModels([model], { ...defaultFilters, search: 'reasoning' })
    ).toHaveLength(1)
  })
})
