import type { ContractDelta, ContractTemplate } from '../../api-contracts'

const bounds = ['min', 'max', 'max_chars', 'max_items'] as const

export type ParamDraft = Partial<
  Record<(typeof bounds)[number] | 'enum' | 'note', string>
> & {
  default?: string | unknown[]
  required?: boolean
}

export interface ContractDraft {
  params: Record<string, ParamDraft>
  extra: string
  promptLimit: string
  async?: boolean
}

export function contractDraft(
  template: ContractTemplate,
  delta?: ContractDelta | null
): ContractDraft {
  const params: ContractDraft['params'] = {}
  const extra: ContractDelta['params'] = {}
  for (const [name, saved] of Object.entries(delta?.params ?? {})) {
    if (name === 'model') continue
    if (!Object.hasOwn(template.params, name)) {
      extra[name] = saved
      continue
    }
    const param: ParamDraft = {}
    for (const key of bounds) {
      if (saved[key] != null) param[key] = String(saved[key])
    }
    if (saved.enum) param.enum = saved.enum.join(', ')
    if (saved.required) param.required = true
    if (saved.note) param.note = saved.note
    if (saved.default != null) {
      param.default = Array.isArray(saved.default)
        ? saved.default
        : String(saved.default)
    }
    params[name] = param
  }
  return {
    params,
    extra: Object.keys(extra).length ? JSON.stringify(extra, null, 2) : '',
    promptLimit: String(delta?.limits?.max_prompt_chars ?? ''),
    async: delta?.async,
  }
}

type DraftResult =
  | { delta: ContractDelta; error?: never }
  | {
      error: 'extra' | 'model' | 'boolean' | 'number'
      field: string
      delta?: never
    }

export function contractDelta(
  template: ContractTemplate,
  draft: ContractDraft
): DraftResult {
  const params: NonNullable<ContractDelta['params']> = {}
  for (const [name, spec] of Object.entries(template.params)) {
    if (name === 'model' || !Object.hasOwn(draft.params, name)) continue
    const row = draft.params[name]
    const patch: Partial<typeof spec> = {}
    for (const key of bounds) {
      if (!row[key]) continue
      const value = Number(row[key])
      if (!Number.isFinite(value)) {
        return { error: 'number', field: `${name}.${key}` }
      }
      patch[key] = value
    }
    const values = row.enum
      ?.split(',')
      .map((value) => value.trim())
      .filter(Boolean)
    if (values?.length) {
      patch.enum = values.map(
        (value) => spec.enum?.find((item) => String(item) === value) ?? value
      )
    }
    if (row.required && !template.required.includes(name)) patch.required = true
    if (row.note) patch.note = row.note
    const value = row.default
    if (value != null && value !== '') {
      const field = `${name}.default`
      if (spec.type === 'integer' || spec.type === 'number') {
        if (!String(value).trim() || !Number.isFinite(Number(value))) {
          return { error: 'number', field }
        }
        patch.default = Number(value)
      } else if (spec.type === 'boolean') {
        if (value !== 'true' && value !== 'false') {
          return { error: 'boolean', field }
        }
        patch.default = value === 'true'
      } else {
        patch.default = value
      }
    }
    if (Object.keys(patch).length) params[name] = patch
  }

  let extra: unknown = {}
  if (draft.extra.trim()) {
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
  if (Object.keys(merged).length) delta.params = merged
  if (draft.promptLimit) {
    const limit = Number(draft.promptLimit)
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
