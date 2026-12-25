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

import {
  MAX_MODEL_ORDER_LENGTH,
  effectiveModelOrder,
  parseModelOrder,
  validateModelOrder,
} from '../model-order'

describe('parseModelOrder', () => {
  it('trims, lowercases, dedupes and keeps the first occurrence order', () => {
    expect(
      parseModelOrder(' Qwen4-Max \n\n kimi-k3.2-flash\r\nqwen4-max\n')
    ).toEqual(['qwen4-max', 'kimi-k3.2-flash'])
  })

  it('returns an empty list for blank input', () => {
    expect(parseModelOrder('  \n ')).toEqual([])
  })
})

describe('validateModelOrder', () => {
  it('accepts model names and an empty list', () => {
    expect(validateModelOrder([])).toBeNull()
    expect(
      validateModelOrder(['qwen4-max', 'deepseek-v4.1-flash-1214'])
    ).toBeNull()
  })

  it('rejects wildcards, spaces, overlong names and too many entries', () => {
    expect(validateModelOrder(['qwen*'])).toBe(
      'Model name cannot contain "*" or spaces'
    )
    expect(validateModelOrder(['has space'])).toBe(
      'Model name cannot contain "*" or spaces'
    )
    expect(validateModelOrder(['a'.repeat(MAX_MODEL_ORDER_LENGTH + 1)])).toBe(
      'Model name must be 128 characters or fewer'
    )
    const many = Array.from({ length: 201 }, (_, i) => `model-${i}`)
    expect(validateModelOrder(many)).toBe('At most 200 models can be ordered')
  })
})

describe('effectiveModelOrder', () => {
  it('moves listed models to the front in custom order and keeps the rest', () => {
    expect(
      effectiveModelOrder(
        ['glm-5-4', 'kimi-k3.2-flash', 'qwen4-max'],
        ['qwen4-max', 'kimi-k3.2-flash']
      )
    ).toEqual(['qwen4-max', 'kimi-k3.2-flash', 'glm-5-4'])
  })

  it('ignores unknown names and case differences in the custom list', () => {
    expect(
      effectiveModelOrder(
        ['glm-5-4', 'kimi-k3.2-flash', 'qwen4-max'],
        ['Qwen4-Max', 'missing-model', 'qwen4-max']
      )
    ).toEqual(['qwen4-max', 'glm-5-4', 'kimi-k3.2-flash'])
  })

  it('keeps the catalog order when the custom list is empty', () => {
    const catalog = ['b', 'a']
    expect(effectiveModelOrder(catalog, [])).toEqual(catalog)
  })
})
