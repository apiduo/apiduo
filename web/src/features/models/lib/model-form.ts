/* APIDUO:legacy-unmarked:BEGIN */
import { z } from 'zod'

import type { Model } from '../types'
import { parseModelTags as parseTagsFromUtils } from './model-utils'

// ============================================================================
// Model Form Schema
// ============================================================================

/**
 * Model form validation schema
 */
export const modelFormSchema = z.object({
  id: z.number().optional(),
  // APIDUO:model-meta-aliases:BEGIN
  alias_of: z.string().default(''),
  // APIDUO:model-meta-aliases:END
  model_name: z.string().min(1, 'Model name is required'),
  description: z.string().default(''),
  icon: z.string().default(''),
  tags: z.array(z.string()).default([]),
  vendor_id: z.number(),
  endpoints: z.string().default(''),
  name_rule: z.number().min(0).max(3).default(0),
  status: z.boolean().default(true),
  sync_official: z.boolean().default(true),
  enable_groups: z.array(z.string()).default([]),
  quota_types: z.array(z.number()).default([]),
  // APIDUO:catalog-fields:BEGIN
  // Selection fields the public catalog exposes. Stored comma-separated, like
  // tags; the catalog endpoint turns them into arrays.
  context_length: z.number().int().min(0).default(0),
  max_output_tokens: z.number().int().min(0).default(0),
  input_modalities: z.array(z.string()).default([]),
  output_modalities: z.array(z.string()).default([]),
  capabilities: z.array(z.string()).default([]),
  release_date: z.string().default(''),
  sunset_date: z.string().default(''),
  sort_order: z.number().int().min(0).max(999999).default(0),
  // model 走模型调用；tool 是固定 API（搜索/去水印）；file 是上传用途。
  kind: z.enum(['model', 'tool', 'file']).default('model'),
  // 开源 = 权重可下载自托管；空 = 没人标过，广场不显示徽章。
  license: z.enum(['', 'open', 'closed']).default(''),
  // APIDUO:catalog-fields:END
})

export type ModelFormValues = z.infer<typeof modelFormSchema>
// APIDUO:catalog-fields:BEGIN
export type ModelFormInput = z.input<typeof modelFormSchema>
// APIDUO:catalog-fields:END

export const MODEL_FORM_DEFAULT_VALUES: ModelFormValues = {
  model_name: '',
  // APIDUO:model-meta-aliases:BEGIN
  alias_of: '',
  // APIDUO:model-meta-aliases:END
  description: '',
  icon: '',
  tags: [],
  vendor_id: 0,
  endpoints: '',
  name_rule: 0,
  status: true,
  sync_official: true,
  enable_groups: [],
  quota_types: [],
  context_length: 0,
  max_output_tokens: 0,
  input_modalities: [],
  output_modalities: [],
  // APIDUO:catalog-fields:BEGIN
  capabilities: [],
  release_date: '',
  sunset_date: '',
  sort_order: 0,
  kind: 'model',
  license: '',
  // APIDUO:catalog-fields:END
}

// ============================================================================
// Vendor Form Schema
// ============================================================================

/**
 * Vendor form validation schema
 */
export const vendorFormSchema = z.object({
  id: z.number().optional(),
  name: z.string().min(1, 'Vendor name is required'),
  description: z.string().default(''),
  icon: z.string().default(''),
  status: z.number().default(1),
})

export type VendorFormValues = z.infer<typeof vendorFormSchema>

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Transform model to form default values
 */
export function transformModelToFormDefaults(model: Model): ModelFormValues {
  return {
    id: model.id,
    // APIDUO:model-meta-aliases:BEGIN
    alias_of: model.alias_of ?? '',
    // APIDUO:model-meta-aliases:END
    model_name: model.model_name,
    description: model.description || '',
    icon: model.icon || '',
    tags: parseTagsFromUtils(model.tags),
    vendor_id: model.vendor_id ?? 0,
    endpoints: model.endpoints || '',
    name_rule: model.name_rule || 0,
    status: model.status === 1,
    sync_official: model.sync_official === 1,
    enable_groups: model.enable_groups || [],
    quota_types: model.quota_types || [],
    context_length: model.context_length ?? 0,
    max_output_tokens: model.max_output_tokens ?? 0,
    input_modalities: parseTagsFromUtils(model.input_modalities),
    output_modalities: parseTagsFromUtils(model.output_modalities),
    // APIDUO:catalog-fields:BEGIN
    capabilities: parseTagsFromUtils(model.capabilities),
    release_date: model.release_date || '',
    sunset_date: model.sunset_date || '',
    sort_order: model.sort_order ?? 0,
    kind: model.kind === 'tool' || model.kind === 'file' ? model.kind : 'model',
    license:
      model.license === 'open' || model.license === 'closed'
        ? model.license
        : '',
    // APIDUO:catalog-fields:END
  }
}

/**
 * Transform form data to model create/update payload
 */
export function transformFormDataToModelPayload(
  formData: ModelFormValues
): Partial<Model> {
  return {
    id: formData.id,
    // APIDUO:model-meta-aliases:BEGIN
    alias_of: formData.alias_of,
    // APIDUO:model-meta-aliases:END
    model_name: formData.model_name,
    description: formData.description || '',
    icon: formData.icon || '',
    tags: formatTagsArray(formData.tags),
    vendor_id: formData.vendor_id,
    endpoints: formData.endpoints || '',
    name_rule: formData.name_rule,
    status: formData.status ? 1 : 0,
    sync_official: formData.sync_official ? 1 : 0,
    enable_groups: formData.enable_groups,
    quota_types: formData.quota_types,
    context_length: formData.context_length,
    max_output_tokens: formData.max_output_tokens,
    input_modalities: formatTagsArray(formData.input_modalities),
    output_modalities: formatTagsArray(formData.output_modalities),
    // APIDUO:catalog-fields:BEGIN
    capabilities: formatTagsArray(formData.capabilities),
    release_date: formData.release_date,
    sunset_date: formData.sunset_date,
    sort_order: formData.sort_order,
    kind: formData.kind,
    license: formData.license,
    // APIDUO:catalog-fields:END
  }
}

// APIDUO:model-meta-patch:BEGIN
/** Fields the admin PATCH endpoint accepts; model_name renames stay on PUT. */
const MODEL_PATCH_KEYS = [
  'description',
  'icon',
  'tags',
  'vendor_id',
  'endpoints',
  'status',
  'sync_official',
  'name_rule',
  'context_length',
  'max_output_tokens',
  'input_modalities',
  'output_modalities',
  'capabilities',
  'release_date',
  'sunset_date',
  'sort_order',
  'alias_of',
  'kind',
  'license',
] as const

/**
 * Build a PATCH payload containing only fields whose transformed value differs
 * from the loaded row. Keeps concurrent edits to other fields intact.
 */
export function buildModelPatch(
  values: ModelFormValues,
  saved: Model | null | undefined
): Partial<Model> {
  const next = transformFormDataToModelPayload(values)
  if (!saved) return next
  const baseline = transformFormDataToModelPayload(
    transformModelToFormDefaults(saved)
  )
  const nextRecord = next as Record<string, unknown>
  const baselineRecord = baseline as Record<string, unknown>
  const patch: Record<string, unknown> = {}
  for (const key of MODEL_PATCH_KEYS) {
    if (
      JSON.stringify(nextRecord[key]) !== JSON.stringify(baselineRecord[key])
    ) {
      patch[key] = nextRecord[key]
    }
  }
  return patch as Partial<Model>
}
// APIDUO:model-meta-patch:END

// ============================================================================
// Parsing and Formatting Helpers
// ============================================================================

/**
 * Format tags array to string
 */
export function formatTagsArray(tags: string[]): string {
  return tags.filter(Boolean).join(',')
}

/**
 * Validate JSON string
 */
export function validateJSON(value: string): boolean {
  if (!value || value.trim() === '') return true

  try {
    JSON.parse(value)
    return true
  } catch {
    return false
  }
}

/**
 * Validate endpoints JSON
 */
export function validateEndpoints(endpoints: string): boolean {
  return validateJSON(endpoints)
}
/* APIDUO:legacy-unmarked:END */
