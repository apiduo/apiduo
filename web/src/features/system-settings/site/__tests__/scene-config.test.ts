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
  BUILTIN_SCENE_CONDITIONS,
  PLAZA_SCENES,
} from '@/features/pricing/lib/plaza'

import {
  loadSceneRows,
  serializeSceneRows,
  validateSceneRows,
  type CustomSceneRow,
} from '../scene-config'

const customRow = (
  overrides: Partial<CustomSceneRow> = {}
): CustomSceneRow => ({
  kind: 'custom',
  id: 'open-weight',
  label: '开源权重',
  enabled: true,
  conditions: [{ field: 'license', op: 'eq', value: 'open' }],
  icon: 'sparkles',
  ...overrides,
})

describe('loadSceneRows', () => {
  test('shows every built-in even when nothing is configured', () => {
    const rows = loadSceneRows('[]')
    expect(rows).toHaveLength(PLAZA_SCENES.length)
    expect(rows.every((row) => row.kind === 'builtin')).toBe(true)
    expect(rows.every((row) => row.kind === 'builtin' && row.enabled)).toBe(
      true
    )
  })

  test('treats the English source label as unchanged', () => {
    // 后端要求 label 非空，agent 改内置场景时会把 "Audio" 落库。控制台要
    // 把它当成「没改名」，否则中文界面会显示英文源串。
    const rows = loadSceneRows(
      JSON.stringify([{ id: 'audio', label: 'Audio', enabled: false }])
    )
    const audio = rows.find((row) => row.id === 'audio')
    expect(audio?.kind).toBe('builtin')
    if (audio?.kind === 'builtin') {
      expect(audio.label).toBe('')
      expect(audio.enabled).toBe(false)
    }
  })

  test('applies hidden and renamed overrides to built-ins', () => {
    const rows = loadSceneRows(
      JSON.stringify([
        { id: 'audio', label: '音频', enabled: false },
        { id: 'chat', label: '对话' },
      ])
    )
    const audio = rows.find((row) => row.id === 'audio')
    const chat = rows.find((row) => row.id === 'chat')
    expect(audio).toMatchObject({ kind: 'builtin', enabled: false })
    expect(chat).toMatchObject({
      kind: 'builtin',
      label: '对话',
      enabled: true,
    })
  })

  test('orders custom scenes by order and keeps malformed json usable', () => {
    const rows = loadSceneRows(
      JSON.stringify([
        { id: 'second', label: 'B', order: 2, conditions: [] },
        { id: 'first', label: 'A', order: 1, conditions: [] },
      ])
    )
    const customs = rows
      .filter((row) => row.kind === 'custom')
      .map((row) => row.id)
    expect(customs).toEqual(['first', 'second'])

    // 直写数据库写坏了：内置场景照常显示，编辑界面不能白屏。
    expect(loadSceneRows('not json')).toHaveLength(PLAZA_SCENES.length)
    expect(loadSceneRows('')).toHaveLength(PLAZA_SCENES.length)
  })
})

describe('built-in conditions', () => {
  test('seeds from the shipped defaults and can be replaced', () => {
    const rows = loadSceneRows('[]')
    const long = rows.find((row) => row.id === 'long')
    expect(long?.kind).toBe('builtin')
    expect(long?.kind === 'builtin' && long.conditions.length).toBeGreaterThan(
      0
    )

    const edited = rows.map((row) =>
      row.id === 'long' && row.kind === 'builtin'
        ? {
            ...row,
            conditions: [
              {
                field: 'context_length' as const,
                op: 'gte' as const,
                value: 64000,
              },
            ],
          }
        : row
    )
    const saved = JSON.parse(serializeSceneRows(edited))
    expect(saved.scenes).toEqual([
      {
        id: 'long',
        label: expect.any(String),
        enabled: true,
        conditions: [{ field: 'context_length', op: 'gte', value: 64000 }],
      },
    ])
  })

  test('restoring the defaults drops the override from the config', () => {
    const rows = loadSceneRows(
      JSON.stringify([
        {
          id: 'long',
          label: 'Long context',
          conditions: [{ field: 'context_length', op: 'gte', value: 64000 }],
        },
      ])
    )
    const restored = rows.map((row) =>
      row.id === 'long' && row.kind === 'builtin'
        ? { ...row, label: '', conditions: BUILTIN_SCENE_CONDITIONS.long }
        : row
    )
    expect(JSON.parse(serializeSceneRows(restored)).scenes).toEqual([])
  })

  test('rejects a built-in scene with every condition removed', () => {
    const rows = loadSceneRows('[]').map((row) =>
      row.id === 'code' && row.kind === 'builtin'
        ? { ...row, conditions: [] }
        : row
    )
    const keys = validateSceneRows(rows).map((error) => error.key)
    expect(keys).toContain('Scene "{{id}}" needs at least one condition')
  })
})

describe('serializeSceneRows', () => {
  test('omits untouched built-ins so the setting only carries decisions', () => {
    const saved = JSON.parse(serializeSceneRows(loadSceneRows('[]')))
    expect(saved.scenes).toEqual([])
    // 顺序仍然写全：它是展示顺序，和「改没改过场景」是两件事。
    expect(saved.order).toHaveLength(PLAZA_SCENES.length)
  })

  test('writes hidden and renamed built-ins', () => {
    const rows = loadSceneRows('[]').map((row) => {
      if (row.id === 'audio') return { ...row, enabled: false }
      if (row.id === 'chat') return { ...row, label: '对话' }
      return row
    })
    const saved = JSON.parse(serializeSceneRows(rows))
    // 输出顺序跟着行顺序走（内置场景的固定次序），不是配置里谁先写。
    expect(saved.scenes).toEqual([
      { id: 'chat', label: '对话', enabled: true, conditions: [] },
      {
        id: 'audio',
        label: expect.any(String),
        enabled: false,
        conditions: [],
      },
    ])
  })

  test('round-trips custom scenes with their order', () => {
    const rows = [
      ...loadSceneRows('[]'),
      customRow({ id: 'a-scene', label: 'A' }),
      customRow({ id: 'b-scene', label: 'B' }),
    ]
    const saved = JSON.parse(serializeSceneRows(rows))
    expect(saved.order.slice(-2)).toEqual(['a-scene', 'b-scene'])
    expect(serializeSceneRows(loadSceneRows(JSON.stringify(saved)))).toBe(
      serializeSceneRows(rows)
    )
  })
})

describe('validateSceneRows', () => {
  test('accepts a well-formed custom scene', () => {
    expect(validateSceneRows([...loadSceneRows('[]'), customRow()])).toEqual([])
  })

  test('rejects bad ids, duplicates and empty labels', () => {
    const rows = [
      ...loadSceneRows('[]'),
      customRow({ id: 'Bad ID' }),
      customRow({ id: 'dup', label: '' }),
      customRow({ id: 'dup' }),
    ]
    const keys = validateSceneRows(rows).map((error) => error.key)
    expect(keys).toContain(
      'Scene id must be 2-32 lowercase letters, digits or dashes'
    )
    expect(keys).toContain('Scene id "{{id}}" is used twice')
    expect(keys).toContain('Scene label must not be empty')
  })

  test('rejects a custom scene with no conditions', () => {
    const keys = validateSceneRows([
      ...loadSceneRows('[]'),
      customRow({ conditions: [] }),
    ]).map((error) => error.key)
    expect(keys).toContain('Custom scene "{{id}}" needs at least one condition')
  })

  test('rejects numeric conditions without a number or with a negative one', () => {
    const missing = validateSceneRows([
      ...loadSceneRows('[]'),
      customRow({
        conditions: [{ field: 'context_length', op: 'gte', value: '' }],
      }),
    ]).map((error) => error.key)
    expect(missing).toContain('Scene "{{id}}" has a condition without a number')

    const negative = validateSceneRows([
      ...loadSceneRows('[]'),
      customRow({
        conditions: [{ field: 'context_length', op: 'gte', value: -1 }],
      }),
    ]).map((error) => error.key)
    expect(negative).toContain('Scene "{{id}}" has a negative threshold')
  })

  test('rejects an empty value on a text condition', () => {
    const keys = validateSceneRows([
      ...loadSceneRows('[]'),
      customRow({ conditions: [{ field: 'tags', op: 'has', value: '  ' }] }),
    ]).map((error) => error.key)
    expect(keys).toContain('Scene "{{id}}" has a condition without a value')
  })
})

test('drops historical all conditions before replacing the scene configuration', () => {
  const rows = loadSceneRows(
    JSON.stringify([
      {
        id: 'all',
        label: 'All',
        enabled: false,
        conditions: [{ field: 'kind', op: 'eq', value: 'tool' }],
      },
    ])
  )
  expect(JSON.parse(serializeSceneRows(rows)).scenes).toEqual([
    expect.objectContaining({ id: 'all', conditions: [] }),
  ])
})
