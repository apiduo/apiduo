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
import {
  CAPABILITY_LABEL,
  MODALITY_LABEL,
} from '@/features/pricing/lib/catalog'
import {
  BUILTIN_SCENE_CONDITIONS,
  PLAZA_SCENES,
} from '@/features/pricing/lib/plaza'
import {
  BUILTIN_SCENE_ICONS,
  SCENE_ICON_NAMES,
} from '@/features/pricing/lib/scene-icons'
import type {
  PlazaSceneConfig,
  PlazaSceneCondition,
} from '@/features/pricing/types'

/**
 * Editor model for `console_setting.plaza_scenes`.
 *
 * The setting stores overrides and additions only. The editor shows the full
 * row (built-ins included) because "hide this one" is a decision an operator
 * makes while looking at it, not by typing its id into a JSON box.
 */

export type SceneFieldKind = 'select' | 'text' | 'number'

export type SceneFieldSpec = {
  value: PlazaSceneCondition['field']
  ops: PlazaSceneCondition['op'][]
  kind: SceneFieldKind
  options?: string[]
  /** i18n key for the field name. */
  label: string
}

const MODALITIES = Object.keys(MODALITY_LABEL)
const CAPABILITIES = Object.keys(CAPABILITY_LABEL)

/** Mirrors plazaSceneFieldOps in setting/console_setting/plaza_scenes.go. */
export const SCENE_FIELDS: SceneFieldSpec[] = [
  {
    value: 'kind',
    ops: ['eq'],
    kind: 'select',
    options: ['model', 'tool', 'file'],
    label: 'Kind',
  },
  {
    value: 'license',
    ops: ['eq'],
    kind: 'select',
    options: ['open', 'closed'],
    label: 'License',
  },
  {
    value: 'capabilities',
    ops: ['has'],
    kind: 'select',
    options: CAPABILITIES,
    label: 'Capabilities',
  },
  {
    value: 'input_modalities',
    ops: ['has'],
    kind: 'select',
    options: MODALITIES,
    label: 'Input modality',
  },
  {
    value: 'output_modalities',
    ops: ['has'],
    kind: 'select',
    options: MODALITIES,
    label: 'Output modality',
  },
  { value: 'tags', ops: ['has'], kind: 'text', label: 'Tags' },
  {
    value: 'context_length',
    ops: ['gte', 'lte'],
    kind: 'number',
    label: 'Context length',
  },
  {
    value: 'release_days',
    ops: ['lte'],
    kind: 'number',
    label: 'Released within days',
  },
]

export const SCENE_OPS: Record<PlazaSceneCondition['op'], string> = {
  eq: 'equals',
  has: 'contains',
  gte: 'at least',
  lte: 'at most',
}

export const BUILTIN_SCENE_IDS = PLAZA_SCENES.map(
  (scene) => scene.id
) as string[]

export type BuiltinSceneRow = {
  kind: 'builtin'
  id: string
  /** The shipped label, used to tell "renamed" from "untouched". */
  builtinLabel: string
  label: string
  enabled: boolean
  /** Seeded from BUILTIN_SCENE_CONDITIONS; editable like a custom scene. */
  conditions: PlazaSceneCondition[]
  /** Effective icon name (default filled in); only changes are stored. */
  icon: string
}

export type CustomSceneRow = {
  kind: 'custom'
  id: string
  label: string
  enabled: boolean
  conditions: PlazaSceneCondition[]
  icon: string
}

export type SceneRow = BuiltinSceneRow | CustomSceneRow

export type SceneRowError = {
  /** i18n key; the section translates it. */
  key: string
  params?: Record<string, string | number>
}

const SCENE_ID_PATTERN = /^[a-z0-9][a-z0-9-]{1,31}$/

function isCondition(value: unknown): value is PlazaSceneCondition {
  if (!value || typeof value !== 'object') return false
  const candidate = value as Partial<PlazaSceneCondition>
  return typeof candidate.field === 'string' && typeof candidate.op === 'string'
}

/** Parse the stored string into editor rows, built-ins first. */
export function loadSceneRows(raw: string): SceneRow[] {
  let configs: PlazaSceneConfig[] = []
  let order: string[] = []
  try {
    const parsed = JSON.parse(raw || '[]')
    if (Array.isArray(parsed)) {
      // 老形态：纯数组，没有显式顺序。
      configs = parsed as PlazaSceneConfig[]
    } else if (parsed && typeof parsed === 'object') {
      const file = parsed as { scenes?: unknown; order?: unknown }
      configs = Array.isArray(file.scenes)
        ? (file.scenes as PlazaSceneConfig[])
        : []
      order = Array.isArray(file.order)
        ? file.order.filter((id): id is string => typeof id === 'string')
        : []
    }
  } catch {
    configs = []
  }

  const byId = new Map(
    configs.filter((item) => item?.id).map((item) => [item.id, item])
  )
  const rows: SceneRow[] = []

  for (const scene of PLAZA_SCENES) {
    const override = byId.get(scene.id)
    byId.delete(scene.id)
    const overrideLabel = override?.label?.trim() ?? ''
    rows.push({
      kind: 'builtin',
      id: scene.id,
      builtinLabel: scene.label,
      // 空 = 没改过名。界面用 placeholder 显示翻译后的默认名，输入框里
      // 不出现英文源串；保存时也只写真正的覆盖值。
      // agent 通过 API 写内置场景时会把英文源串（例如 "Audio"）当 label
      // 落库（后端要求 label 非空），这里把它归一化成「未改名」，否则中文
      // 控制台会把那行显示成英文。
      label: overrideLabel === scene.label ? '' : overrideLabel,
      enabled: override?.enabled !== false,
      conditions:
        scene.id !== 'all' && override?.conditions?.length
          ? override.conditions
          : (BUILTIN_SCENE_CONDITIONS[scene.id] ?? []),
      icon: override?.icon?.trim() || (BUILTIN_SCENE_ICONS[scene.id] ?? 'grid'),
    })
  }

  const customs = [...byId.values()].sort(
    (a, b) => (a.order ?? 0) - (b.order ?? 0)
  )
  for (const scene of customs) {
    rows.push({
      kind: 'custom',
      id: scene.id,
      label: scene.label ?? '',
      enabled: scene.enabled !== false,
      conditions: (scene.conditions ?? []).filter(isCondition),
      icon: scene.icon?.trim() || 'sparkles',
    })
  }

  // 显式顺序决定编辑器的行序（隐藏的场景不在 order 里，统一沉到最后）。
  if (order.length > 0) {
    const rank = new Map(order.map((id, index) => [id, index]))
    rows.sort((a, b) => {
      const left = rank.get(a.id) ?? Number.MAX_SAFE_INTEGER
      const right = rank.get(b.id) ?? Number.MAX_SAFE_INTEGER
      return left - right
    })
  }

  return rows
}

/**
 * Serialize back to the setting. Untouched built-ins are omitted so the stored
 * JSON only carries decisions, and a future change to a built-in label is not
 * silently pinned by an old save.
 */
export function serializeSceneRows(rows: SceneRow[]): string {
  const configs: PlazaSceneConfig[] = []

  for (const row of rows) {
    if (row.kind === 'builtin') {
      const defaults = BUILTIN_SCENE_CONDITIONS[row.id] ?? []
      const conditionsChanged =
        JSON.stringify(row.conditions) !== JSON.stringify(defaults)
      const defaultIcon = BUILTIN_SCENE_ICONS[row.id] ?? 'grid'
      const iconChanged = row.icon.trim() !== defaultIcon
      if (
        row.enabled &&
        !row.label.trim() &&
        !conditionsChanged &&
        !iconChanged
      ) {
        continue
      }
      configs.push({
        id: row.id,
        label: row.label.trim() || row.builtinLabel,
        enabled: row.enabled,
        // 没改条件就写空，别把默认判定复制进配置（以后改默认它不跟着变）。
        conditions: conditionsChanged ? row.conditions : [],
        ...(iconChanged ? { icon: row.icon.trim() } : {}),
      })
      continue
    }
    configs.push({
      id: row.id.trim(),
      label: row.label.trim(),
      enabled: row.enabled,
      conditions: row.conditions.map((condition) => ({
        field: condition.field,
        op: condition.op,
        value:
          typeof condition.value === 'number'
            ? condition.value
            : String(condition.value ?? ''),
      })),
      ...(row.icon.trim() ? { icon: row.icon.trim() } : {}),
    })
  }

  // order 记录的是「所有场景」的展示顺序，含内置场景 —— 这正是内置不能排序时缺的那块。
  return JSON.stringify(
    { scenes: configs, order: rows.map((row) => row.id.trim()) },
    null,
    2
  )
}

/** Client-side mirror of the server rules, so a bad row fails before the save. */
export function validateSceneRows(rows: SceneRow[]): SceneRowError[] {
  const errors: SceneRowError[] = []
  const seen = new Set<string>()

  for (const row of rows) {
    const id = row.id.trim()
    if (!SCENE_ID_PATTERN.test(id)) {
      errors.push({
        key: 'Scene id must be 2-32 lowercase letters, digits or dashes',
      })
    } else if (seen.has(id)) {
      errors.push({ key: 'Scene id "{{id}}" is used twice', params: { id } })
    }
    seen.add(id)

    if (row.kind === 'builtin') {
      // 「全部」是恒真场景，本来就没有条件，不是漏配。
      if (row.id !== 'all' && row.conditions.length === 0) {
        errors.push({
          key: 'Scene "{{id}}" needs at least one condition',
          params: { id: id || '?' },
        })
      }
      for (const condition of row.conditions) {
        validateConditionValue(condition, id, errors)
      }
      continue
    }

    if (!row.label.trim()) {
      errors.push({ key: 'Scene label must not be empty' })
    }
    if (row.icon.trim() && !SCENE_ICON_NAMES.includes(row.icon.trim())) {
      errors.push({
        key: 'Scene icon "{{icon}}" is not one of the built-in icons',
        params: { icon: row.icon.trim() },
      })
    }

    if (row.conditions.length === 0) {
      errors.push({
        key: 'Custom scene "{{id}}" needs at least one condition',
        params: { id: id || '?' },
      })
    }
    for (const condition of row.conditions) {
      validateConditionValue(condition, id, errors)
    }
  }

  return errors
}

function validateConditionValue(
  condition: PlazaSceneCondition,
  id: string,
  errors: SceneRowError[]
) {
  const spec = SCENE_FIELDS.find((field) => field.value === condition.field)
  if (!spec) return
  const value = condition.value
  if (spec.kind === 'number') {
    const parsed = Number(value)
    if (value === '' || value === null || Number.isNaN(parsed)) {
      errors.push({
        key: 'Scene "{{id}}" has a condition without a number',
        params: { id: id || '?' },
      })
    } else if (parsed < 0) {
      errors.push({
        key: 'Scene "{{id}}" has a negative threshold',
        params: { id: id || '?' },
      })
    }
    return
  }
  if (!String(value ?? '').trim()) {
    errors.push({
      key: 'Scene "{{id}}" has a condition without a value',
      params: { id: id || '?' },
    })
  }
}

/** Default value when the operator picks a field. */
export function defaultValueFor(field: PlazaSceneCondition['field']): string {
  const spec = SCENE_FIELDS.find((item) => item.value === field)
  if (!spec) return ''
  if (spec.kind === 'select' && spec.options?.length) return spec.options[0]
  return ''
}

export function opsFor(
  field: PlazaSceneCondition['field']
): PlazaSceneCondition['op'][] {
  return SCENE_FIELDS.find((item) => item.value === field)?.ops ?? ['eq']
}

export function specFor(field: PlazaSceneCondition['field']): SceneFieldSpec {
  return SCENE_FIELDS.find((item) => item.value === field) ?? SCENE_FIELDS[0]
}
