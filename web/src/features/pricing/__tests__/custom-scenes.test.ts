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
import { describe, expect, test, vi } from 'vitest'

import { PLAZA_SCENES, buildPlazaScenes, sceneCount } from '../lib/plaza'
import type { PlazaSceneConfig, PricingModel } from '../types'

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

const today = new Date().toISOString().slice(0, 10)

const models = [
  pricingModel('coder', {
    capabilities: ['function_calling', 'json_mode'],
    output_modalities: ['text'],
    context_length: 200000,
    tags: '热门, 编程',
  }),
  pricingModel('chatty', {
    capabilities: ['vision'],
    output_modalities: ['text'],
    context_length: 8000,
    release_date: today,
  }),
  pricingModel('drawer', {
    output_modalities: ['image'],
    kind: 'model',
  }),
  pricingModel('old-tool', {
    kind: 'tool',
    license: 'closed',
  }),
]

type SceneList = ReturnType<typeof buildPlazaScenes>

const findScene = (scenes: SceneList, id: string) =>
  scenes.find((scene) => scene.id === id)

/** Lint 禁止 `!`；这里显式抛，缺场景时测试直接失败而不是静默变成 0。 */
const requireScene = (scenes: SceneList, id: string) => {
  const scene = findScene(scenes, id)
  if (!scene) throw new Error(`scene ${id} is missing`)
  return scene
}

describe('buildPlazaScenes', () => {
  test('returns the built-ins when nothing is configured', () => {
    const scenes = buildPlazaScenes()
    expect(scenes.map((scene) => scene.id)).toEqual(
      PLAZA_SCENES.map((scene) => scene.id)
    )
    // 内置场景也带默认图标，卡片和编辑器看到的是同一套。
    expect(scenes.every((scene) => Boolean(scene.icon))).toBe(true)
    expect(buildPlazaScenes([]).map((scene) => scene.id)).toEqual(
      PLAZA_SCENES.map((scene) => scene.id)
    )
  })

  test('applies an explicit order that includes built-in scenes', () => {
    const scenes = buildPlazaScenes(undefined, ['tool', 'new', 'code'])
    expect(scenes.slice(0, 3).map((scene) => scene.id)).toEqual([
      'tool',
      'new',
      'code',
    ])
    // 顺序表里没提到的场景保持在后面，不会丢。
    expect(scenes.map((scene) => scene.id)).toContain('all')
    expect(scenes).toHaveLength(PLAZA_SCENES.length)
  })

  test('lets an operator replace a built-in scene condition', () => {
    // 内置「长文档」原本是 128K，这里改成 100K：条件变成数据，内置不再是黑盒。
    const scenes = buildPlazaScenes([
      {
        id: 'long',
        label: '长文档',
        conditions: [
          { field: 'kind', op: 'eq', value: 'model' },
          { field: 'context_length', op: 'gte', value: 100000 },
        ],
      },
    ])
    const long = requireScene(scenes, 'long')
    expect(long.label).toBe('长文档')
    expect(sceneCount(models, long)).toBe(1)
  })

  test('hides and relabels built-in scenes without touching their predicate', () => {
    const config: PlazaSceneConfig[] = [
      { id: 'audio', label: 'Audio', enabled: false, conditions: [] },
      { id: 'chat', label: '对话', conditions: [] },
    ]
    const scenes = buildPlazaScenes(config)
    expect(findScene(scenes, 'audio')).toBeUndefined()
    const chat = requireScene(scenes, 'chat')
    expect(chat?.label).toBe('对话')
    // 条件不能覆盖内置判定：仍然按「输出含 text」算。
    expect(sceneCount(models, chat)).toBe(2)
  })

  test('appends custom scenes in configured order and ANDs their conditions', () => {
    const scenes = buildPlazaScenes([
      {
        id: 'cheap-long',
        label: '长上下文',
        order: 2,
        conditions: [
          { field: 'context_length', op: 'gte', value: 100000 },
          { field: 'output_modalities', op: 'has', value: 'text' },
        ],
      },
      {
        id: 'fresh',
        label: '本周上新',
        order: 1,
        conditions: [{ field: 'release_days', op: 'lte', value: 7 }],
      },
    ])

    const custom = scenes.slice(PLAZA_SCENES.length).map((scene) => scene.id)
    expect(custom).toEqual(['fresh', 'cheap-long'])
    expect(sceneCount(models, requireScene(scenes, 'cheap-long'))).toBe(1)
    expect(sceneCount(models, requireScene(scenes, 'fresh'))).toBe(1)
  })

  test('skips custom scenes with no conditions instead of matching everything', () => {
    const scenes = buildPlazaScenes([
      { id: 'empty-one', label: '空', conditions: [] },
    ])
    expect(findScene(scenes, 'empty-one')).toBeUndefined()
  })

  test('matches kind, license, tags and capabilities case-insensitively', () => {
    const scenes = buildPlazaScenes([
      {
        id: 'tools-only',
        label: '工具',
        conditions: [{ field: 'kind', op: 'eq', value: 'tool' }],
      },
      {
        id: 'closed',
        label: '闭源',
        conditions: [{ field: 'license', op: 'eq', value: 'closed' }],
      },
      {
        id: 'hot',
        label: '热门',
        conditions: [{ field: 'tags', op: 'has', value: '热门' }],
      },
      {
        // 不能叫 'vision'：那是内置场景的 id，会被当成「改内置」而不是新增。
        id: 'sees-images',
        label: '视觉',
        conditions: [{ field: 'capabilities', op: 'has', value: 'VISION' }],
      },
    ])
    expect(sceneCount(models, requireScene(scenes, 'tools-only'))).toBe(1)
    expect(sceneCount(models, requireScene(scenes, 'closed'))).toBe(1)
    expect(sceneCount(models, requireScene(scenes, 'hot'))).toBe(1)
    expect(sceneCount(models, requireScene(scenes, 'sees-images'))).toBe(1)
  })

  test('operator-written labels are not translated a second time', () => {
    const scenes = buildPlazaScenes([
      { id: 'audio', label: '音频', conditions: [] },
      {
        id: 'open-weight',
        label: 'Open',
        conditions: [{ field: 'license', op: 'eq', value: 'open' }],
      },
    ])
    // 内置改名：中文标签原样输出，不允许 t('音频') 再去查一次。
    expect(requireScene(scenes, 'audio').translated).toBe(true)
    // 自定义标签同理：运营写 "Open" 就是 "Open"，不能变成「打开」。
    expect(requireScene(scenes, 'open-weight').translated).toBe(true)
    // 没改名的内置仍是英文源串，交给调用方翻译。
    expect(requireScene(scenes, 'chat').translated).toBeUndefined()
  })

  test('an unknown field is a miss, not a crash', () => {
    const scenes = buildPlazaScenes([
      {
        id: 'typo',
        label: '手写错了',
        // 后端保存时会拒掉，但直写数据库的配置可能带着它进来。
        conditions: [{ field: 'price' as never, op: 'eq', value: '1' }],
      },
    ])
    expect(sceneCount(models, requireScene(scenes, 'typo'))).toBe(0)
  })
})

test('keeps built-in source labels translatable and ignores historical conditions on all', () => {
  const builtIn = requireScene(buildPlazaScenes(), 'all')
  const scenes = buildPlazaScenes([
    {
      id: 'all',
      label: ` ${builtIn.label} `,
      conditions: [{ field: 'kind', op: 'eq', value: 'tool' }],
      icon: 'star',
    },
  ])
  const all = requireScene(scenes, 'all')
  expect(all.label).toBe(builtIn.label)
  expect(all.translated).toBeFalsy()
  expect(sceneCount(models, all)).toBe(models.length)
})

test('uses the server calendar for day zero and the inclusive 45-day boundary', () => {
  const now = vi
    .spyOn(Date, 'now')
    .mockReturnValue(Date.parse('2026-03-10T16:30:00Z'))
  try {
    const scenes = buildPlazaScenes([
      {
        id: 'same-day',
        label: 'Today',
        conditions: [{ field: 'release_days', op: 'lte', value: 0 }],
      },
    ])
    const row = (release_date: string) =>
      pricingModel('demo', { catalogToday: '2026-03-11', release_date })
    expect(requireScene(scenes, 'same-day').matches(row('2026-03-11'))).toBe(
      true
    )
    expect(requireScene(scenes, 'same-day').matches(row('2026-03-10'))).toBe(
      false
    )
    now.mockReturnValue(Date.parse('2026-03-11T15:59:00Z'))
    const recent = requireScene(scenes, 'new')
    expect(recent.matches(row('2026-01-25'))).toBe(true)
    expect(recent.matches(row('2026-01-24'))).toBe(false)
    expect(recent.matches(row('2026-03-12'))).toBe(false)
    expect(
      recent.matches(pricingModel('legacy', { release_date: '2026-01-25' }))
    ).toBe(false)
  } finally {
    now.mockRestore()
  }
})
