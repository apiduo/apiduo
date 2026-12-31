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
  OperationContractSummary,
  OperationParam,
} from '@/lib/operation-contracts'

/**
 * FormSpec — UI projection of a contract operation (纯函数, zero React).
 * Follows apiduo-studio formSchema spec + apiduo unified metadata plan §4.2 A.
 */
export type FormControlKind =
  | 'textarea'
  | 'text'
  | 'select'
  | 'segmented'
  | 'switch'
  | 'number'
  | 'image_upload'
  | 'size_picker'
  | 'ratio_picker'
  | 'json'

export interface FormFieldSpec {
  key: string
  type: OperationParam['type']
  control: FormControlKind
  label: string
  required: boolean
  conditional: boolean
  /** Tri-state: unset (follow upstream default) | enabled. Never pre-filled from enum[0]. */
  defaultEnabled: boolean
  defaultValue?: unknown
  enum?: unknown[]
  enumLabels?: Record<string, Record<string, string>>
  min?: number
  max?: number
  minChars?: number
  maxChars?: number
  minItems?: number
  maxItems?: number
  minPixels?: number
  maxPixels?: number
  pattern?: string
  valueFormat?: string
  enumOpen?: boolean
  semantic?: string
  source: string
  note?: string
}

export interface ContractFormSpec {
  operation: string
  templateId: string
  modelSelector: 'body' | 'path' | 'none'
  async: boolean
  path: string
  method: string
  pollPath?: string
  pollMethod?: string
  pollIntervalMs: number
  resultCardinality: number
  responseKind: string
  fields: FormFieldSpec[]
  verified: boolean
  provenance: string[]
}

export function selectDefaultContract(
  contracts: readonly OperationContractSummary[] | undefined,
  preferredOperations: readonly string[]
): OperationContractSummary | undefined {
  if (!contracts || contracts.length === 0) return undefined
  for (const op of preferredOperations) {
    const found = contracts.find((c) => c.operation === op)
    if (found) return found
  }
  return contracts[0]
}

export function buildFormSpec(view: OperationContractSummary): ContractFormSpec {
  const conditionalSet = new Set(view.conditional ?? [])
  const fields: FormFieldSpec[] = []
  const names = Object.keys(view.params || {}).sort((a, b) => {
    // prompt first, then ref_images/size/n, then alphabetical
    const rank = (name: string, p: OperationParam) => {
      if (p.semantic === 'prompt' || name === 'prompt' || name === 'input') return 0
      if (p.semantic === 'ref_images' || name === 'image') return 1
      if (name === 'size' || name === 'aspect_ratio') return 2
      return 3
    }
    const ra = rank(a, view.params[a])
    const rb = rank(b, view.params[b])
    return ra !== rb ? ra - rb : a.localeCompare(b)
  })

  for (const key of names) {
    const p = view.params[key]
    if (key === 'model') continue
    fields.push({
      key,
      type: p.type,
      control: resolveControlKind(key, p),
      label: key,
      required: p.required || view.required?.includes(key) || false,
      conditional: conditionalSet.has(key),
      defaultEnabled: Boolean(p.default !== undefined) || Boolean(p.required),
      defaultValue: p.default,
      enum: p.enum,
      enumLabels: p.enum_labels,
      min: p.min,
      max: p.max,
      minChars: p.min_chars,
      maxChars: p.max_chars,
      minItems: p.min_items,
      maxItems: p.max_items,
      minPixels: p.min_pixels,
      maxPixels: p.max_pixels,
      pattern: p.pattern,
      valueFormat: p.value_format,
      enumOpen: p.enum_open,
      semantic: p.semantic,
      source: p.source,
      note: p.note,
    })
  }

  const pollPath =
    view.async_operation?.poll?.path && view.async
      ? replacePollPlaceholder(view.async_operation.poll.path, '{task_id}')
      : undefined

  return {
    operation: view.operation,
    templateId: view.template_id,
    modelSelector: view.model_selector ?? 'body',
    async: Boolean(view.async),
    path: view.path,
    method: view.method,
    pollPath,
    pollMethod: view.async_operation?.poll?.method ?? 'GET',
    pollIntervalMs: view.execution_policy?.poll_interval_ms ?? 2000,
    resultCardinality: view.execution_policy?.result_cardinality ?? (view.async ? 1 : 1),
    responseKind: view.response_kind ?? '',
    fields,
    verified: Boolean(view.verified),
    provenance: view.provenance ?? [],
  }
}

function resolveControlKind(key: string, p: OperationParam): FormControlKind {
  if (p.ui_control && isControlKind(p.ui_control)) return p.ui_control
  if (p.semantic === 'prompt' || (p.max_chars !== undefined && p.max_chars >= 200)) {
    return 'textarea'
  }
  if (
    p.semantic === 'ref_images' ||
    (p.type === 'array' && p.item_type === 'string' && key === 'image')
  ) {
    return 'image_upload'
  }
  if (p.value_format === 'ratio' || key === 'aspect_ratio' || key === 'ratio') {
    return 'ratio_picker'
  }
  if (p.value_format || key === 'size') return 'size_picker'
  if (p.enum && p.enum.length > 0) {
    return p.enum.length <= 6 ? 'segmented' : 'select'
  }
  if (p.type === 'boolean') return 'switch'
  if (p.type === 'integer' || p.type === 'number') return 'number'
  if (p.type === 'object' || p.type === 'array') return 'json'
  return 'text'
}

function isControlKind(value: string): value is FormControlKind {
  return [
    'textarea', 'text', 'select', 'segmented', 'switch', 'number',
    'image_upload', 'size_picker', 'ratio_picker', 'json',
  ].includes(value)
}

/**
 * Type-preserving DOM enum keys: DOM option values are always strings, so
 * `1` (number) and `"1"` (string) would collapse without explicit type tags.
 */
export function encodeEnumOption(value: unknown): string {
  if (typeof value === 'number') return `n:${value}`
  if (typeof value === 'boolean') return `b:${value ? 1 : 0}`
  if (typeof value === 'string') return `s:${value}`
  return `j:${JSON.stringify(value)}`
}

export function decodeEnumOption(encoded: string): unknown {
  const tag = encoded.slice(0, 2)
  const rest = encoded.slice(2)
  switch (tag) {
    case 'n:':
      return Number(rest)
    case 'b:':
      return rest === '1'
    case 's:':
      return rest
    case 'j:':
      try {
        return JSON.parse(rest)
      } catch {
        return rest
      }
    default:
      return encoded
  }
}

/**
 * Migrate field values when switching models on the same operation:
 * keep prompt & valid reference images, drop values outside new enum / bounds.
 */
export function migrateFieldValues(
  prev: Record<string, unknown>,
  nextSpec: ContractFormSpec
): Record<string, unknown> {
  const next: Record<string, unknown> = {}
  const byKey = new Map(nextSpec.fields.map((f) => [f.key, f]))
  // Also remap prompt / ref_images across differing parameter names (e.g. prompt vs input).
  for (const sem of ['prompt', 'ref_images']) {
    const srcKey = Object.keys(prev).find((k) => byKey.get(k)?.semantic === sem)
    const dstField = nextSpec.fields.find((f) => f.semantic === sem)
    if (srcKey && dstField && dstField.key !== srcKey && prev[srcKey] !== undefined) {
      prev = { ...prev, [dstField.key]: prev[srcKey] }
    }
  }
  for (const [key, value] of Object.entries(prev)) {
    const field = byKey.get(key)
    if (!field) continue
    if (field.control === 'image_upload') {
      const rawArr = Array.isArray(value) ? value : value ? [value] : []
      const arr = field.maxItems !== undefined ? rawArr.slice(0, field.maxItems) : rawArr
      if (arr.length === 0) continue
      // Never preserve an array shorter than minItems (it will fail validation); fall back to default.
      if (field.minItems !== undefined && arr.length < field.minItems) {
        if (field.defaultValue !== undefined) next[key] = field.defaultValue
        continue
      }
      next[key] = Array.isArray(value) ? arr : arr[0]
      continue
    }
    if (typeof value === 'number' && ((field.min !== undefined && value < field.min) || (field.max !== undefined && value > field.max))) {
      if (field.defaultValue !== undefined && (field.defaultValue as number) >= (field.min ?? -Infinity) && (field.defaultValue as number) <= (field.max ?? Infinity)) {
        next[key] = field.defaultValue
      }
      continue
    }
    if (field.enum && field.enum.length > 0 && !field.enum.some((e) => enumEquals(e, value))) {
      // enum_open: values outside enum may still be valid when matching pattern (e.g. WxH pixels).
      if (!(field as FormFieldSpec & { enumOpen?: boolean }).enumOpen) {
        if (field.defaultValue !== undefined) next[key] = field.defaultValue
        continue
      }
    }
    next[key] = value
  }
  for (const field of nextSpec.fields) {
    if (field.defaultValue !== undefined && next[field.key] === undefined) {
      next[field.key] = field.defaultValue
    }
  }
  return next
}

function enumEquals(a: unknown, b: unknown): boolean {
  if (typeof a === 'number' && typeof b === 'number') return a === b
  if (typeof a !== typeof b) return false
  return JSON.stringify(a) === JSON.stringify(b)
}

/**
 * Compile a FormSpec-driven body. Optional fields not in `enabled` are omitted
 * ("跟随上游默认"); explicit false / 0 are sent verbatim.
 */
export function compileFormValues(
  spec: ContractFormSpec,
  values: Record<string, unknown>,
  enabled: Record<string, boolean>
): Record<string, unknown> {
  const body: Record<string, unknown> = {}
  for (const field of spec.fields) {
    const active = field.required || enabled[field.key] === true || field.defaultValue !== undefined
    const raw = values[field.key] !== undefined ? values[field.key] : field.defaultValue
    if (raw === undefined || raw === '') {
      if (field.required && field.defaultValue !== undefined) {
        body[field.key] = field.defaultValue
      }
      continue
    }
    if (!active) continue
    body[field.key] = coerceTypedValue(field, raw)
  }
  return body
}

function coerceTypedValue(field: FormFieldSpec, raw: unknown): unknown {
  if (typeof raw !== 'string') return raw
  switch (field.type) {
    case 'integer': {
      const n = Number(raw)
      return Number.isInteger(n) ? n : raw
    }
    case 'number': {
      const n = Number(raw)
      return Number.isFinite(n) ? n : raw
    }
    case 'boolean':
      return raw === 'true' || raw === '1'
    case 'array':
    case 'object':
      try {
        return JSON.parse(raw)
      } catch {
        return raw
      }
    default:
      return raw
  }
}

/**
 * Size snapping: map logical (ratio, tier) onto a value that is guaranteed to
 * be supported by the model's contract (enum / minPixels / maxPixels).
 * Never "UI shows 4K, wire sends 2K silently": returns { value, snapped, note }.
 */
export interface SizeSelection {
  value: string
  snapped: boolean
  note?: string
}

const RATIO_AR: Record<string, number> = {
  '1:1': 1, '16:9': 16 / 9, '9:16': 9 / 16, '4:3': 4 / 3, '3:4': 3 / 4,
  '3:2': 3 / 2, '2:3': 2 / 3, '21:9': 21 / 9, 'adaptive': 1,
}
const TIER_AREA: Record<string, number> = {
  '1K': 1024 * 1024, '1.5K': 1536 * 1536, '2K': 2048 * 2048, '3K': 3072 * 3072, '4K': 4096 * 4096,
}

export function snapSizeToContract(
  field: FormFieldSpec | undefined,
  ratio: string,
  tier: string
): SizeSelection {
  if (!field) {
    return { value: computePixels(ratio, tier), snapped: false }
  }
  const requestedPixel = computePixels(ratio, tier)
  const format = field.valueFormat ?? 'pixels'

  // Tier-native format without pixels.
  if (format === 'tier') {
    const allowed = field.enum ?? []
    if (allowed.includes(tier)) return { value: tier, snapped: false }
    const closest = closestTier(allowed, tier)
    if (closest) return { value: closest, snapped: true, note: `Adjusted to supported tier ${closest}` }
  }

  const tiers = (field.enum ?? []).filter((v): v is string => typeof v === 'string' && !v.includes('x'))
  const pixelsInEnum = (field.enum ?? []).filter((v): v is string => typeof v === 'string' && v.includes('x'))

  // Direct tier match when format allows tier.
  if (format !== 'pixels' && tiers.includes(tier)) {
    return { value: tier, snapped: false }
  }

  // Direct pixel match.
  if (pixelsInEnum.length > 0 && pixelsInEnum.includes(requestedPixel)) {
    return { value: requestedPixel, snapped: false }
  }

  // Snap pixel to bounds (minPixels/maxPixels and 16-px grid).
  let px = computePixelsWithBounds(ratio, tier, field.minPixels, field.maxPixels)

  if (pixelsInEnum.length > 0) {
    // Choose nearest enum pixel within distance, snapping bounds to closest allowed size.
    const requestedArea = areaOfPixels(px)
    const best = pixelsInEnum
      .map((p) => ({ p, area: areaOfPixels(p) }))
      .sort((a, b) => Math.abs(a.area - requestedArea) - Math.abs(b.area - requestedArea))[0]
    if (best) {
      return {
        value: best.p,
        snapped: best.p !== requestedPixel,
        note: best.p !== requestedPixel ? `Adjusted to ${best.p} supported by this model` : undefined,
      }
    }
  }

  return {
    value: px,
    snapped: px !== requestedPixel,
    note: px !== requestedPixel ? `Adjusted to ${px} supported by this model` : undefined,
  }
}

function computePixels(ratio: string, tier: string): string {
  const ar = RATIO_AR[ratio] ?? 1
  const area = TIER_AREA[tier] ?? TIER_AREA['1K']
  const snap16 = (v: number) => Math.max(64, Math.round(v / 16) * 16)
  const w = snap16(Math.sqrt(area * ar))
  const h = snap16(Math.sqrt(area / ar))
  return `${w}x${h}`
}

function computePixelsWithBounds(
  ratio: string,
  tier: string,
  minPixels?: number,
  maxPixels?: number
): string {
  const ar = RATIO_AR[ratio] ?? 1
  let area = TIER_AREA[tier] ?? TIER_AREA['1K']
  if (minPixels && area < minPixels) area = minPixels
  if (maxPixels && area > maxPixels) area = maxPixels
  const snap16 = (v: number) => Math.max(64, Math.round(v / 16) * 16)
  let w = snap16(Math.sqrt(area * ar))
  let h = snap16(Math.sqrt(area / ar))
  // Verify pixels after snapping stay within [minPixels, maxPixels].
  if (minPixels && w * h < minPixels) {
    const factor = Math.sqrt(minPixels / (w * h))
    w = Math.ceil((w * factor) / 16) * 16
    h = Math.ceil((h * factor) / 16) * 16
  }
  if (maxPixels && w * h > maxPixels) {
    const factor = Math.sqrt(maxPixels / (w * h))
    w = Math.floor((w * factor) / 16) * 16
    h = Math.floor((h * factor) / 16) * 16
  }
  return `${w}x${h}`
}

function areaOfPixels(size: string): number {
  const [w, h] = size.split('x').map(Number)
  return (w || 0) * (h || 0)
}

function closestTier(allowed: unknown[], target: string): string | undefined {
  const targetArea = TIER_AREA[target] ?? TIER_AREA['1K']
  const tiers = allowed.filter((t): t is string => typeof t === 'string' && TIER_AREA[t] !== undefined)
  if (tiers.length === 0) return undefined
  return tiers.sort(
    (a, b) => Math.abs(TIER_AREA[a] - targetArea) - Math.abs(TIER_AREA[b] - targetArea)
  )[0]
}

function replacePollPlaceholder(template: string, value: string): string {
  const encoded = encodeURIComponent(value)
  return template.replace('{id}', encoded).replace('{task_id}', encoded)
}

/**
 * Maps an official Playground browser session to the /pg/contract/* session
 * route group (cookie-authenticated); external sk- clients use the contract path directly.
 */
export interface PlaygroundSubmitRoute {
  endpoint: string
  method: string
  headers: Record<string, string>
  pollEndpoint?: (taskId: string) => string
}

export function resolvePlaygroundRoute(
  view: OperationContractSummary,
  sessionAuth = true,
  modelName?: string
): PlaygroundSubmitRoute {
  if (!sessionAuth) {
    // External sk- caller: use northbound path directly.
    // view.path already has {model} substituted and escaped by BuildSummary.
    return {
      endpoint: view.path,
      method: view.method || 'POST',
      headers: {},
      pollEndpoint: view.async && view.async_operation?.poll?.path
        ? (taskId) => replacePollPlaceholder(view.async_operation!.poll.path, taskId)
        : undefined,
    }
  }

  // Model-selector path (Gemini native): dedicated /pg/contract/gemini/:model/:verb route.
  // /pg/contract/sync rejects path-selector models with contract_path_not_allowed.
  if ((view.model_selector ?? 'body') === 'path') {
    const safeModel = encodeURIComponent(modelName ?? '')
    const verb = view.path.endsWith(':streamGenerateContent') ? 'streamGenerateContent' : 'generateContent'
    return {
      endpoint: `/pg/contract/gemini/${safeModel}/${verb}`,
      method: 'POST',
      headers: {},
    }
  }

  // Async image contract (path starts with /async/v1/images/generations or async true on images.generate).
  if (view.operation === 'images.generate' && view.async) {
    return {
      endpoint: '/pg/contract/async-images',
      method: 'POST',
      headers: { 'X-Apiduo-Contract-Path': view.path },
      pollEndpoint: (taskId) => `/pg/contract/async-images/${encodeURIComponent(taskId)}`,
    }
  }
  if (view.operation === 'video.ark.create' || view.path === '/v1/contents/generations/tasks') {
    return {
      endpoint: '/pg/contract/ark-tasks',
      method: 'POST',
      headers: {},
      pollEndpoint: (taskId) => `/pg/contract/ark-tasks/${encodeURIComponent(taskId)}`,
    }
  }
  return {
    endpoint: '/pg/contract/sync',
    method: view.method || 'POST',
    headers: {
      'X-Apiduo-Contract-Path': view.path,
      'X-Apiduo-Contract-Method': view.method || 'POST',
    },
  }
}

/**
 * Contract-driven task state classification.
 * Handles HTTP 200 with status="failure" (async image tasks) and cancelled/expired terminal states.
 */
export type TaskPhase = 'queued' | 'running' | 'succeeded' | 'failure' | 'cancelled' | 'expired' | 'unknown'

export function classifyTaskPhase(
  raw: unknown,
  view?: OperationContractSummary
): { phase: TaskPhase; terminal: boolean } {
  const vocab = view?.execution_policy?.status_vocabulary
  const root = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  const dataNode =
    root.data && typeof root.data === 'object' && !Array.isArray(root.data)
      ? (root.data as Record<string, unknown>)
      : undefined

  // Images protocol terminal success is signaled by non-empty data[].url / b64_json without status.
  if (Array.isArray(root.data) && root.data.length > 0) {
    const first = root.data[0]
    if (first && typeof first === 'object') {
      const f = first as Record<string, unknown>
      if ((typeof f.url === 'string' && f.url) || (typeof f.b64_json === 'string' && f.b64_json)) {
        return { phase: 'succeeded', terminal: true }
      }
    }
  }

  const rawStatus = String(
    root.status ?? root.state ?? dataNode?.status ?? dataNode?.state ?? ''
  )
  const status = rawStatus.trim()

  if (vocab) {
    for (const [phaseKey, list] of Object.entries(vocab)) {
      if (Array.isArray(list) && list.some((v) => v.toLowerCase() === status.toLowerCase())) {
        const mapped: TaskPhase =
          phaseKey === 'succeeded' ? 'succeeded'
          : phaseKey === 'failure' ? 'failure'
          : phaseKey === 'cancelled' ? 'cancelled'
          : phaseKey === 'expired' ? 'expired'
          : phaseKey === 'running' ? 'running'
          : phaseKey === 'queued' ? 'queued'
          : 'unknown'
        return { phase: mapped, terminal: ['succeeded', 'failure', 'cancelled', 'expired'].includes(mapped) }
      }
    }
  }

  // Built-in fallback vocabulary.
  const lower = status.toLowerCase()
  if (!lower) {
    return { phase: 'unknown', terminal: false }
  }
  if (['succeeded', 'success', 'completed'].includes(lower)) return { phase: 'succeeded', terminal: true }
  if (['failure', 'failed', 'error'].some((k) => lower.includes(k))) return { phase: 'failure', terminal: true }
  if (lower.includes('cancel')) return { phase: 'cancelled', terminal: true }
  if (lower.includes('expired') || lower.includes('timeout')) return { phase: 'expired', terminal: true }
  if (['running', 'in_progress', 'processing', 'inprogress'].includes(lower)) return { phase: 'running', terminal: false }
  if (['queued', 'not_start', 'submitted', 'pending'].includes(lower)) return { phase: 'queued', terminal: false }
  return { phase: 'unknown', terminal: false }
}

/**
 * Extract task_id and artifact URLs from async submit / poll payloads.
 */
export function extractTaskId(raw: unknown, view?: OperationContractSummary): string {
  const root = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  const paths = view?.response?.task_id_paths ?? ['task_id', 'id', 'data.task_id']
  for (const path of paths) {
    const parts = path.split('.')
    let cur: unknown = root
    for (const part of parts) {
      if (!cur || typeof cur !== 'object') {
        cur = undefined
        break
      }
      cur = (cur as Record<string, unknown>)[part]
    }
    if (typeof cur === 'string' && cur.trim()) return cur.trim()
  }
  return ''
}

export function extractArtifactUrls(raw: unknown): string[] {
  const urls: string[] = []
  const root = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  const visit = (node: unknown) => {
    if (!node || typeof node !== 'object') return
    const rec = node as Record<string, unknown>
    if (typeof rec.url === 'string' && rec.url && !urls.includes(rec.url)) urls.push(rec.url)
    if (typeof rec.b64_json === 'string' && rec.b64_json) {
      const b64 = rec.b64_json
      const dataUrl = b64.startsWith('data:') ? b64 : `data:image/png;base64,${b64}`
      if (!urls.includes(dataUrl)) urls.push(dataUrl)
    }
    if (rec.content && typeof rec.content === 'object') {
      const v = (rec.content as Record<string, unknown>).video_url
      if (typeof v === 'string' && v && !urls.includes(v)) urls.push(v)
    }
  }
  if (Array.isArray(root.data)) {
    root.data.forEach(visit)
  } else {
    visit(root.data)
  }
  visit(root)
  return urls
}

/** Result of migrating user form values when switching models on the same operation. */
export interface MigratedFormValues {
  values: Record<string, unknown>
  /** Fields whose previous value was incompatible with the new model and got reset. */
  resetFields: string[]
  /** Preserved keys carried across models. */
  keptFields: string[]
}

export function migrateFormValues(
  prev: Record<string, unknown>,
  nextSpec: ContractFormSpec
): MigratedFormValues {
  const values = migrateFieldValues(prev, nextSpec)
  const resetFields: string[] = []
  const keptFields: string[] = []
  const byKey = new Map(nextSpec.fields.map((f) => [f.key, f]))
  for (const [key, prevVal] of Object.entries(prev)) {
    if (prevVal === undefined) continue
    if (values[key] !== undefined) {
      keptFields.push(key)
    } else {
      const f = byKey.get(key)
      // Only report user-meaningful fields, not internal defaults they never touched.
      if (f && !f.defaultEnabled) resetFields.push(key)
    }
  }
  return { values, resetFields, keptFields }
}

/** Human-readable notice when snapSizeToContract adjusted a requested size. */
export function explainSizeAdjustment(
  desiredSize: string,
  snapped: { value: string; adjusted: boolean }
): string | null {
  if (!snapped.adjusted || snapped.value === desiredSize) return null
  return `已调整为该模型支持的 ${snapped.value}（原选择 ${desiredSize}）`
}

/** Result of aligning video UI selections onto a contract's duration/resolution/ratio domains. */
export interface ResolvedVideoParams {
  duration: number
  resolution?: string
  ratio?: string
  adjusted: boolean
  notice?: string
}

function tierNumberFromResolution(r: string): number | null {
  const s = r.trim().toLowerCase()
  const m = /^(\d+)p$/.exec(s)
  if (m) return Number(m[1])
  const km = /^(\d+(?:\.\d+)?)k$/.exec(s)
  if (km) return Number(km[1]) * 1024
  return null
}

/** Pick the allowed enum value that best matches a desired value (exact, case-insensitive, then nearest numeric tier, then first). */
export function pickBestAllowedValue(want: string | number, allowed: unknown[]): unknown {
  if (!allowed || allowed.length === 0) return want
  for (const v of allowed) {
    if (typeof want === 'string' && typeof v === 'string' && v === want) return v
    if (v === want) return v
  }
  if (typeof want === 'string') {
    const lower = want.toLowerCase()
    for (const v of allowed) {
      if (typeof v === 'string' && v.toLowerCase() === lower) return v
    }
    const wantTier = tierNumberFromResolution(want)
    if (wantTier !== null) {
      let best: string | null = null
      let bestDiff = Infinity
      for (const v of allowed) {
        if (typeof v !== 'string') continue
        const t = tierNumberFromResolution(v)
        if (t === null) continue
        const d = Math.abs(t - wantTier)
        if (d < bestDiff) {
          best = v
          bestDiff = d
        }
      }
      if (best !== null) return best
    }
  }
  return allowed[0]
}

export function resolveVideoContractParams(
  view: OperationContractSummary,
  want: { duration?: number; resolution?: string; ratio?: string }
): ResolvedVideoParams {
  const params = view.params || {}
  let duration = want.duration ?? 5
  let resolution: string | undefined = want.resolution
  let ratio: string | undefined = want.ratio
  const changes: string[] = []

  const dp = params.duration
  if (dp) {
    if (Array.isArray(dp.enum) && dp.enum.length > 0) {
      const picked = pickBestAllowedValue(duration, dp.enum)
      if (typeof picked === 'number') {
        if (picked !== duration) changes.push(`时长 ${duration}s → ${picked}s`)
        duration = picked
      }
    } else {
      const clamped = clampNumberValue(duration, dp.min, dp.max)
      if (clamped !== duration) {
        changes.push(`时长 ${duration}s → ${clamped}s`)
        duration = clamped
      }
    }
  }

  const rp = params.resolution
  if (rp && resolution) {
    if (Array.isArray(rp.enum) && rp.enum.length > 0) {
      const picked = pickBestAllowedValue(resolution, rp.enum)
      if (typeof picked === 'string') {
        if (picked !== resolution) changes.push(`清晰度 ${resolution} → ${picked}`)
        resolution = picked
      }
    }
  } else if (!rp) {
    resolution = undefined
  }

  const ratioP = params.ratio
  if (ratioP && ratio) {
    if (Array.isArray(ratioP.enum) && ratioP.enum.length > 0) {
      const picked = pickBestAllowedValue(ratio, ratioP.enum)
      if (typeof picked === 'string') {
        if (picked !== ratio) changes.push(`画幅 ${ratio} → ${picked}`)
        ratio = picked
      }
    }
  } else if (!ratioP) {
    ratio = undefined
  }

  return {
    duration,
    resolution,
    ratio,
    adjusted: changes.length > 0,
    notice: changes.length > 0 ? `已按该模型契约调整：${changes.join('，')}` : undefined,
  }
}

function clampNumberValue(v: number, min?: number, max?: number): number {
  let x = v
  if (min !== undefined && x < min) x = min
  if (max !== undefined && x > max) x = max
  return x
}
