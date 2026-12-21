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
  ContractDelta,
  ContractParamSpec,
  ContractTemplate,
} from '../../api-contracts'

const bounds = ['min', 'max', 'max_chars', 'max_items'] as const
type ParamDelta = NonNullable<ContractDelta['params']>[string]

export type ParamDraft = Partial<
  Record<(typeof bounds)[number] | 'enum' | 'note' | 'default', string>
> & { required?: boolean }

export interface ContractDraft {
  saved: ContractDelta
  savedExtra: { text: string; params: Record<string, ParamDelta> }
  params: Record<string, ParamDraft>
  extra: string
  promptLimit: string
  async?: boolean
}

export function paramDraft(param: ParamDelta): ParamDraft {
  const row: ParamDraft = {}
  for (const key of bounds) {
    if (param[key] != null) row[key] = String(param[key])
  }
  if (param.enum) {
    const simple = param.enum.every(
      (item) =>
        typeof item === 'string' &&
        item !== '' &&
        item === item.trim() &&
        !item.includes(',') &&
        !item.startsWith('[') &&
        !/[\r\n]/.test(item)
    )
    row.enum =
      simple && param.enum.length
        ? param.enum.join(', ')
        : JSON.stringify(param.enum)
  }
  if (param.required != null) row.required = param.required
  if (param.note != null) row.note = param.note
  if (param.default != null) {
    row.default =
      typeof param.default === 'object'
        ? JSON.stringify(param.default)
        : String(param.default)
  }
  return row
}

export function contractDraft(
  template: ContractTemplate,
  delta?: ContractDelta | null
): ContractDraft {
  const params: ContractDraft['params'] = {}
  const extra: Record<string, ParamDelta> = Object.create(null)
  for (const [name, saved] of Object.entries(delta?.params ?? {})) {
    if (name === 'model') continue
    if (Object.hasOwn(template.params, name)) params[name] = paramDraft(saved)
    else extra[name] = saved
  }
  const text = Object.keys(extra).length ? JSON.stringify(extra, null, 2) : ''
  return {
    saved: delta ?? {},
    savedExtra: { text, params: extra },
    params,
    extra: text,
    promptLimit: String(delta?.limits?.max_prompt_chars ?? ''),
    async: delta?.async,
  }
}

type DraftError = {
  error: 'extra' | 'model' | 'boolean' | 'number' | 'array'
  field: string
  delta?: never
}

type DraftResult = { delta: ContractDelta; error?: never } | DraftError

function parseArray(text: string): unknown[] | undefined {
  try {
    const values: unknown = JSON.parse(text)
    return Array.isArray(values) ? values : undefined
  } catch {
    return undefined
  }
}

function paramDelta(
  name: string,
  spec: ContractParamSpec,
  row: ParamDraft,
  saved: ParamDelta = {}
): { patch: ParamDelta } | DraftError {
  // Compare each input with its original display text before parsing any edits.
  const initial = paramDraft(saved)
  const patch = { ...saved }
  for (const key of bounds) {
    if (row[key] === initial[key]) continue
    const text = row[key]?.trim()
    if (!text) {
      delete patch[key]
      continue
    }
    const value = Number(text)
    if (!Number.isFinite(value)) {
      return { error: 'number', field: `${name}.${key}` }
    }
    patch[key] = value
  }

  if (row.enum !== initial.enum) {
    const text = row.enum?.trim() ?? ''
    const isJson = text.startsWith('[')
    const values = isJson
      ? parseArray(text)
      : text
          .split(',')
          .map((item) => item.trim())
          .filter(Boolean)
    if (!values) return { error: 'array', field: `${name}.enum` }
    if (!isJson && !values.length) delete patch.enum
    else {
      patch.enum = values.map((value) => {
        if (typeof value !== 'string') return value
        return spec.enum?.find((item) => String(item) === value) ?? value
      })
    }
  }

  if (row.required === undefined) delete patch.required
  else patch.required = row.required
  if (row.note === undefined) delete patch.note
  else patch.note = row.note

  const value = row.default
  if (value === initial.default) return { patch }
  const field = `${name}.default`
  if (value === undefined) {
    delete patch.default
  } else if (spec.type === 'array') {
    const items = parseArray(value)
    if (!items) return { error: 'array', field }
    patch.default = items
  } else if (spec.type === 'integer' || spec.type === 'number') {
    const text = value.trim()
    if (!text || !Number.isFinite(Number(text))) {
      return { error: 'number', field }
    }
    patch.default = Number(text)
  } else if (spec.type === 'boolean') {
    if (value !== 'true' && value !== 'false') {
      return { error: 'boolean', field }
    }
    patch.default = value === 'true'
  } else {
    patch.default = value
  }
  return { patch }
}

export function contractDelta(
  template: ContractTemplate,
  draft: ContractDraft
): DraftResult {
  const params: Record<string, ParamDelta> = {}
  const { saved } = draft
  for (const [name, spec] of Object.entries(template.params)) {
    if (name === 'model' || !Object.hasOwn(draft.params, name)) continue
    const original = saved.params?.[name]
    const result = paramDelta(name, spec, draft.params[name], original)
    if ('error' in result) return result
    const { patch } = result
    if (template.required?.includes(name) && original?.required === undefined) {
      delete patch.required
    }
    if (
      Object.keys(patch).length ||
      (original && !Object.keys(original).length)
    ) {
      params[name] = patch
    }
  }

  let extra: unknown = {}
  if (draft.extra === draft.savedExtra.text) {
    extra = draft.savedExtra.params
  } else if (draft.extra.trim()) {
    try {
      extra = JSON.parse(draft.extra)
    } catch {
      return { error: 'extra', field: 'params' }
    }
    if (
      !extra ||
      typeof extra !== 'object' ||
      Array.isArray(extra) ||
      Object.values(extra).some(
        (value) => !value || typeof value !== 'object' || Array.isArray(value)
      )
    ) {
      return { error: 'extra', field: 'params' }
    }
    if (Object.hasOwn(extra, 'model')) return { error: 'model', field: 'model' }
  }
  const delta: ContractDelta = {}
  const merged = { ...params, ...(extra as ContractDelta['params']) }
  if (
    Object.keys(merged).length ||
    (saved.params && !Object.keys(saved.params).length)
  ) {
    delta.params = merged
  }
  const promptLimit = draft.promptLimit.trim()
  if (
    saved.limits &&
    promptLimit === String(saved.limits.max_prompt_chars ?? '')
  ) {
    delta.limits = saved.limits
  } else if (promptLimit) {
    const limit = Number(promptLimit)
    if (!Number.isFinite(limit)) {
      return { error: 'number', field: 'limits.max_prompt_chars' }
    }
    delta.limits = { max_prompt_chars: limit }
  }
  if (template.execution === 'sync_or_async' && draft.async !== undefined) {
    delta.async = draft.async
  }
  return { delta }
}
