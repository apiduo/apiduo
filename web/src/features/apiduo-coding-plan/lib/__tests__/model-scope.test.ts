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
import { expect, it } from 'vitest'

import {
  addModelToPrefixes,
  isExactPrefixModel,
  mergeModelPrefixes,
  modelSelections,
  removeModelFromPrefixes,
  resolveModelScope,
} from '../model-scope'

const catalog = ['A2', 'B', 'a1', 'C']
it('preserves catalog order and normalizes common before extra', () => {
  const prefixes = mergeModelPrefixes([' A* ', 'a*'], ['c', 'A*'])
  expect(resolveModelScope(catalog, prefixes)).toEqual({
    prefixes: ['a*', 'c'],
    matched: ['A2', 'a1', 'C'],
    addable: ['B'],
  })
  expect(modelSelections(catalog, ['A*'], ['A2', 'c'])).toEqual([
    { name: 'A2', selection: 'common' },
    { name: 'B', selection: 'none' },
    { name: 'a1', selection: 'common' },
    { name: 'C', selection: 'extra' },
  ])
})
it('adds uncovered names and deletes exact names only', () => {
  expect(addModelToPrefixes('A*,a*; B', 'a1')).toBe('a*\nb')
  expect(addModelToPrefixes('B', 'A1')).toBe('b\na1')
  expect(removeModelFromPrefixes('B,A1; b c*', catalog, 'a1')).toBe('b\nc*')
})
it('expands every matching wildcard without duplicates or redundant exact names', () => {
  expect(
    removeModelFromPrefixes(
      'B;A* a1* A1 c* A2',
      [...catalog, 'a12', 'A12'],
      'A1'
    )
  ).toBe('b\nc*\na2\na12')
})

it('never splits or widens names that cannot be an exact prefix', () => {
  // 含空格的模型名解析后会被拆成多条规则（a、pro），可能意外放行未选中的模型。
  expect(isExactPrefixModel('a pro')).toBe(false)
  expect(isExactPrefixModel('a,pro')).toBe(false)
  expect(isExactPrefixModel('pro*')).toBe(false)
  expect(isExactPrefixModel('A Pro')).toBe(false)
  expect(isExactPrefixModel('qwen4-max')).toBe(true)
  expect(addModelToPrefixes('b', 'A Pro')).toBe('b')
  expect(removeModelFromPrefixes('a*', ['a1', 'a pro', 'pro'], 'a1')).toBe('a*')
})

it('skips expansion when a kept wildcard already covers the remaining models', () => {
  const many = ['ab1', 'ab2', 'ab3']
  // a* 与 ab* 重叠：移除 ax 只需保留 ab*，不应展开成大量精确名。
  expect(removeModelFromPrefixes('a*,ab*', ['ax', ...many], 'ax')).toBe('ab*')
})
