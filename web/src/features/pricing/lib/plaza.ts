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
import type {
  Modality,
  ModelCapability,
  ModelLifecycleView,
  ModelPromo,
  PlazaSceneCondition,
  PlazaSceneConfig,
  PricingModel,
} from '../types'
import { BUILTIN_SCENE_ICONS } from './scene-icons'

// ----------------------------------------------------------------------------
// Model plaza facets
//
// The plaza answers "which model fits my job" before "how much does it cost".
// Scenes are the caller's vocabulary (write code, read images, generate video);
// facets are the stored fields that back them. Both are derived from the
// catalog, never stored, so a metadata edit moves the counts immediately.
// ----------------------------------------------------------------------------

export type PlazaSceneId =
  | 'all'
  | 'code'
  | 'chat'
  | 'long'
  | 'reason'
  | 'vision'
  | 'image'
  | 'video'
  | 'audio'
  | 'new'
  | 'tool'
  // 运营自定义场景的 id 是任意 slug（见 console_setting.plaza_scenes）。
  // 保留字面量是为了内置 id 仍有补全，开放 string 是为了不把它们挡在外面。
  | (string & {})

export type PlazaScene = {
  id: PlazaSceneId
  /** English source string, translated by the caller. */
  label: string
  /**
   * The label is already the final display text (an operator wrote it):
   * translating it again would either miss or, worse, turn "Open" into 打开.
   */
  translated?: boolean
  /** Icon name (see scene-icons.ts); absent renders no glyph. */
  icon?: string
  /** Rows that carry this scene's fields. Used to skip empty scenes. */
  matches: (model: PricingModel) => boolean
}

const hasCapability = (model: PricingModel, capability: ModelCapability) =>
  (model.capabilities ?? []).includes(capability)

const reads = (model: PricingModel, modality: Modality) =>
  (model.input_modalities ?? []).includes(modality)

const writes = (model: PricingModel, modality: Modality) =>
  (model.output_modalities ?? []).includes(modality)

/**
 * Tools are sold in the same list but they are not models: a search API has no
 * context window and no /v1/chat/completions. Every model scene therefore
 * requires the default kind, and the tools get their own scene.
 */
export const isModelKind = (model: PricingModel) =>
  (model.kind ?? 'model') === 'model'

/** A release counts as new for 45 days; long enough to survive a monthly visit. */
export const NEW_RELEASE_DAYS = 45

export function releasedWithinDays(
  model: PricingModel,
  days = NEW_RELEASE_DAYS
): boolean {
  if (!model.release_date) return false
  const released = Date.parse(model.release_date)
  if (Number.isNaN(released)) return false
  // ISO dates parse at UTC midnight, so DST and the browser timezone cannot shift the day.
  const today = Date.parse(model.catalogToday ?? '')
  const age = (Number.isFinite(today) ? today : Date.now()) - released
  return age >= 0 && age <= days * 24 * 60 * 60 * 1000
}

/** A sunset date inside this window puts a countdown badge on the card. */
export const SUNSET_WARN_DAYS = 30
/** Inside this many days the countdown switches to the urgent treatment. */
export const SUNSET_URGENT_DAYS = 7

export type SunsetInfo = { daysLeft: number; urgent: boolean }

/**
 * Retirement countdown for a model whose `sunset_date` is in the future and
 * within SUNSET_WARN_DAYS. Returns null while the model is safely on sale (or
 * when the recorded date has already passed — stale data must not keep
 * blinking), so callers only render the badge when there is a real deadline.
 */
export function sunsetInfo(
  model: PricingModel,
  todayOverride?: string
): SunsetInfo | null {
  const raw = model.sunset_date?.trim()
  if (!raw) return null
  const end = Date.parse(raw)
  if (Number.isNaN(end)) return null
  const today = Date.parse(
    todayOverride ?? model.catalogToday ?? new Date().toISOString().slice(0, 10)
  )
  if (Number.isNaN(today) || end < today) return null
  const daysLeft = Math.round((end - today) / (24 * 60 * 60 * 1000))
  if (daysLeft > SUNSET_WARN_DAYS) return null
  return { daysLeft, urgent: daysLeft <= SUNSET_URGENT_DAYS }
}

export function modelLifecycle(model: PricingModel): ModelLifecycleView {
  if (model.lifecycle) return model.lifecycle
  const sunset = sunsetInfo(model)
  if (sunset) {
    return {
      state: sunset.urgent ? 'urgent' : 'warn',
      days_left: sunset.daysLeft,
    }
  }
  return { state: releasedWithinDays(model) ? 'new' : 'sale', days_left: null }
}

export function promoTheme(promo: ModelPromo) {
  return promo.theme || (promo.source === 'new_model' ? '上新' : 'default')
}

/** 活动显示名：上新特惠用统一文案，其余取运营配置的 label / name。 */
export function promoLabel(
  promo: ModelPromo,
  t: (key: string) => string
): string {
  if (promo.source === 'new_model') return t('New model offer')
  return promo.label || promo.name || t('Limited-time offer')
}

export function promoRemaining(endsAt: number, now = Date.now() / 1000) {
  const seconds = endsAt - now
  if (!Number.isFinite(seconds) || seconds <= 0) return null
  const unit = seconds > 86400 ? 'days' : 'hours'
  const interval = unit === 'days' ? 86400 : 3600
  const count = Math.ceil(seconds / interval)
  return { unit, count, nextChangeAt: endsAt - (count - 1) * interval }
}

export const PLAZA_SCENES: PlazaScene[] = [
  { id: 'all', label: 'All', matches: () => true },
  {
    id: 'code',
    label: 'Write code',
    matches: (model) =>
      isModelKind(model) &&
      writes(model, 'text') &&
      hasCapability(model, 'function_calling') &&
      hasCapability(model, 'json_mode'),
  },
  {
    id: 'chat',
    label: 'Chat',
    matches: (model) => isModelKind(model) && writes(model, 'text'),
  },
  {
    id: 'long',
    label: 'Long context',
    matches: (model) =>
      isModelKind(model) &&
      writes(model, 'text') &&
      (model.context_length ?? 0) >= 128000,
  },
  {
    id: 'reason',
    // 不叫「Reasoning」：能力分面里也有一个同名项，同一屏两个「推理」会让人点错。
    label: 'Reasoning tasks',
    matches: (model) => isModelKind(model) && hasCapability(model, 'reasoning'),
  },
  {
    id: 'vision',
    label: 'Read images',
    matches: (model) =>
      isModelKind(model) && reads(model, 'image') && writes(model, 'text'),
  },
  {
    id: 'image',
    label: 'Generate images',
    matches: (model) => isModelKind(model) && writes(model, 'image'),
  },
  {
    id: 'video',
    label: 'Generate video',
    matches: (model) => isModelKind(model) && writes(model, 'video'),
  },
  {
    id: 'audio',
    label: 'Audio',
    matches: (model) => isModelKind(model) && reads(model, 'audio'),
  },
  {
    id: 'new',
    label: 'New',
    matches: (model) =>
      isModelKind(model) && modelLifecycle(model).state === 'new',
  },
  // 搜索、去水印这类固定 API：有独立路由名和按次价格，但没有上下文，
  // 也不走 /v1/chat/completions。给它们单独一个场景，别混进模型场景里。
  {
    id: 'tool',
    label: 'Tools & APIs',
    matches: (model) => model.kind === 'tool',
  },
]

/**
 * The built-in scenes written in the same condition table operators edit.
 *
 * These are the defaults: the console seeds the editor from them and only
 * stores a row when something actually changed. Keep them in step with the
 * predicates above — the scene counts on the plaza are the check.
 */
export const BUILTIN_SCENE_CONDITIONS: Record<string, PlazaSceneCondition[]> = {
  code: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'output_modalities', op: 'has', value: 'text' },
    { field: 'capabilities', op: 'has', value: 'function_calling' },
    { field: 'capabilities', op: 'has', value: 'json_mode' },
  ],
  chat: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'output_modalities', op: 'has', value: 'text' },
  ],
  long: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'output_modalities', op: 'has', value: 'text' },
    { field: 'context_length', op: 'gte', value: 128000 },
  ],
  reason: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'capabilities', op: 'has', value: 'reasoning' },
  ],
  vision: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'input_modalities', op: 'has', value: 'image' },
    { field: 'output_modalities', op: 'has', value: 'text' },
  ],
  image: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'output_modalities', op: 'has', value: 'image' },
  ],
  video: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'output_modalities', op: 'has', value: 'video' },
  ],
  audio: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'input_modalities', op: 'has', value: 'audio' },
  ],
  new: [
    { field: 'kind', op: 'eq', value: 'model' },
    { field: 'release_days', op: 'lte', value: 45 },
  ],
  tool: [{ field: 'kind', op: 'eq', value: 'tool' }],
}

export function sceneCount(models: PricingModel[], scene: PlazaScene): number {
  return models.reduce(
    (total, model) => total + (scene.matches(model) ? 1 : 0),
    0
  )
}

/** The list-valued fields a condition can test with `has`. */
function listField(
  model: PricingModel,
  field: PlazaSceneCondition['field']
): string[] {
  switch (field) {
    case 'capabilities':
      return model.capabilities ?? []
    case 'input_modalities':
      return model.input_modalities ?? []
    case 'output_modalities':
      return model.output_modalities ?? []
    case 'tags':
      return (model.tags ?? '')
        .split(',')
        .map((tag) => tag.trim())
        .filter(Boolean)
    default:
      return []
  }
}

/**
 * Evaluate one operator-defined clause.
 *
 * Mirrors the server's whitelist (setting/console_setting/plaza_scenes.go).
 * An unknown field is a miss, never a throw: the catalog must render even when
 * the settings row was written by hand and the two tables drifted.
 */
function matchesCondition(
  model: PricingModel,
  condition: PlazaSceneCondition
): boolean {
  const text = (value: unknown) =>
    String(value ?? '')
      .trim()
      .toLowerCase()

  switch (condition.field) {
    case 'kind':
      return (model.kind ?? 'model') === text(condition.value)
    case 'license':
      return (model.license ?? '') === text(condition.value)
    case 'capabilities':
    case 'input_modalities':
    case 'output_modalities':
    case 'tags': {
      if (condition.op !== 'has') return false
      const target = text(condition.value)
      return listField(model, condition.field).some(
        (value) => value.toLowerCase() === target
      )
    }
    case 'context_length':
    case 'release_days': {
      const threshold = Number(condition.value)
      if (!Number.isFinite(threshold)) return false
      if (condition.field === 'release_days') {
        return condition.op === 'lte'
          ? releasedWithinDays(model, threshold)
          : false
      }
      const context = model.context_length ?? 0
      return condition.op === 'gte'
        ? context >= threshold
        : context <= threshold
    }
    default:
      return false
  }
}

/**
 * Merge operator-defined scenes into the built-in row.
 *
 * A config whose id matches a built-in scene may relabel it, hide it
 * (`enabled: false`), or replace its conditions — the built-in predicate is the
 * default, and BUILTIN_SCENE_CONDITIONS is the same thing written as data so
 * the console can edit it. Conditions are ANDed.
 */
export function buildPlazaScenes(
  custom?: PlazaSceneConfig[],
  order?: string[]
): PlazaScene[] {
  if ((!custom || custom.length === 0) && (!order || order.length === 0)) {
    return PLAZA_SCENES.map((scene) => ({
      ...scene,
      icon: BUILTIN_SCENE_ICONS[scene.id],
    }))
  }

  const byId = new Map((custom ?? []).map((scene) => [scene.id, scene]))
  const scenes: PlazaScene[] = []

  for (const builtIn of PLAZA_SCENES) {
    const override = byId.get(builtIn.id)
    if (!override) {
      scenes.push({ ...builtIn, icon: BUILTIN_SCENE_ICONS[builtIn.id] })
      continue
    }
    byId.delete(builtIn.id)
    if (override.enabled === false) continue
    const label = override.label?.trim()
    // 内置场景也能换条件：配置里带了 conditions 就用配置的，否则用代码里的判定。
    const conditions =
      builtIn.id !== 'all' && override.conditions?.length
        ? override.conditions
        : undefined
    scenes.push({
      ...builtIn,
      icon: override.icon?.trim() || BUILTIN_SCENE_ICONS[builtIn.id],
      ...(label && label !== builtIn.label ? { label, translated: true } : {}),
      ...(conditions
        ? {
            matches: (model: PricingModel) =>
              conditions.every((condition) =>
                matchesCondition(model, condition)
              ),
          }
        : {}),
    })
  }

  const additions = [...byId.values()]
    .filter((scene) => scene.enabled !== false && scene.conditions?.length)
    .sort((a, b) => (a.order ?? 0) - (b.order ?? 0))
    .map((scene) => ({
      id: scene.id,
      label: scene.label,
      translated: true,
      icon: scene.icon?.trim() || undefined,
      matches: (model: PricingModel) =>
        scene.conditions.every((condition) =>
          matchesCondition(model, condition)
        ),
    }))

  const merged = [...scenes, ...additions]
  if (!order || order.length === 0) return merged

  // 显式顺序只认已知 id；列表里没提到的场景保持在后，避免配置删漏一个就整片消失。
  const remaining = new Map(merged.map((scene) => [scene.id as string, scene]))
  const ordered: PlazaScene[] = []
  for (const id of order) {
    const scene = remaining.get(id)
    if (!scene) continue
    ordered.push(scene)
    remaining.delete(id)
  }
  return [...ordered, ...remaining.values()]
}

/**
 * Whether the catalog carries enough metadata to drive scenes and modality
 * facets.
 *
 * A deployment whose models table is empty answers every scene with zero and
 * every modality facet with nothing, which reads as broken rather than as
 * "not filled in yet". Half the rows is the threshold: a partially filled
 * table still makes the facets useful, an unplugged one does not.
 */
export function hasCatalogFacets(models: PricingModel[]): boolean {
  if (models.length === 0) return false
  const described = models.filter(
    (model) =>
      (model.input_modalities?.length ?? 0) > 0 ||
      (model.output_modalities?.length ?? 0) > 0 ||
      (model.capabilities?.length ?? 0) > 0
  ).length
  return described * 2 >= models.length
}

export type FacetCount = { value: string; count: number }

/** The three metadata facets the rail can filter on. */
export type ModalityFacetKind = 'output' | 'input' | 'capabilities'

export type ModalityFacetSelection = Record<ModalityFacetKind, string[]>

export const EMPTY_MODALITY_SELECTION: ModalityFacetSelection = {
  output: [],
  input: [],
  capabilities: [],
}

/** Count how many models carry each value, highest count first. */
export function countFacet(
  models: PricingModel[],
  values: (model: PricingModel) => string[] | undefined
): FacetCount[] {
  const counts = new Map<string, number>()
  for (const model of models) {
    for (const value of values(model) ?? []) {
      counts.set(value, (counts.get(value) ?? 0) + 1)
    }
  }
  return [...counts.entries()]
    .map(([value, count]) => ({ value, count }))
    .sort((a, b) => b.count - a.count || a.value.localeCompare(b.value))
}

export type PlazaStats = {
  models: number
  endpoints: number
  vendors: number
  capabilities: number
}

/**
 * Headline numbers under the title. Every one is countable from the payload
 * the page already holds, so nothing here is invented:
 *   models  — sellable rows
 *   endpoints — distinct request paths the gateway exposes
 *   vendors — distinct vendors with at least one sellable model
 *   capabilities — distinct capabilities declared across the catalog
 */
export function plazaStats(
  models: PricingModel[],
  endpointCount: number
): PlazaStats {
  const vendors = new Set(
    models
      .map((model) => model.vendor_name)
      .filter((name): name is string => Boolean(name))
  )
  const capabilities = new Set(
    models.flatMap((model) => model.capabilities ?? [])
  )
  return {
    models: models.length,
    endpoints: endpointCount,
    vendors: vendors.size,
    capabilities: capabilities.size,
  }
}

export type PlazaSort =
  | 'recommended'
  | 'price-low'
  | 'price-high'
  | 'context'
  | 'new'
  | 'name'

export const PLAZA_SORTS: PlazaSort[] = [
  'recommended',
  'price-low',
  'price-high',
  'context',
  'new',
  'name',
]

export const PLAZA_SORT_LABEL: Record<PlazaSort, string> = {
  recommended: 'Recommended',
  'price-low': 'Price: low to high',
  'price-high': 'Price: high to low',
  context: 'Largest context',
  new: 'Newest',
  name: 'Name A–Z',
}

export function isPlazaSort(value: unknown): value is PlazaSort {
  return typeof value === 'string' && PLAZA_SORTS.includes(value as PlazaSort)
}

/**
 * Sort order key for the price columns.
 *
 * Reading a price can parse a billing expression, so the caller computes this
 * once per model instead of inside the comparator. Models without a price of
 * that kind sort last in both directions.
 */
export function sortPlazaModels(
  models: PricingModel[],
  sort: PlazaSort,
  priceOf?: (model: PricingModel) => number | undefined
): PricingModel[] {
  const sorted = [...models]

  switch (sort) {
    case 'price-low':
    case 'price-high': {
      if (!priceOf) return sorted
      const prices = new Map(sorted.map((model) => [model, priceOf(model)]))
      const direction = sort === 'price-low' ? 1 : -1
      sorted.sort((a, b) => {
        const left = prices.get(a)
        const right = prices.get(b)
        if (left === undefined || right === undefined) {
          return Number(left === undefined) - Number(right === undefined)
        }
        return direction * (left - right)
      })
      return sorted
    }
    case 'context':
      sorted.sort((a, b) => (b.context_length ?? 0) - (a.context_length ?? 0))
      return sorted
    case 'new':
      sorted.sort((a, b) => {
        const left = Date.parse(a.release_date ?? '')
        const right = Date.parse(b.release_date ?? '')
        if (Number.isNaN(left) || Number.isNaN(right)) {
          return Number(Number.isNaN(left)) - Number(Number.isNaN(right))
        }
        return right - left
      })
      return sorted
    case 'name':
      sorted.sort((a, b) =>
        (a.model_name || '').localeCompare(b.model_name || '')
      )
      return sorted
    default:
      // Recommended keeps the operator's ordering: the pricing snapshot already
      // arrives sorted, and re-sorting by metadata richness would make the
      // default view jump whenever someone fills in a description.
      return sorted
  }
}
