import type { QueryClient } from '@tanstack/react-query'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export const METADATA_HEALTH_BUCKETS = [
  'ready',
  'needs_facts',
  'needs_review',
  'misclassified',
] as const

export type MetadataHealthBucket = (typeof METADATA_HEALTH_BUCKETS)[number]
export type MetadataHealthFilter = MetadataHealthBucket | 'all'

export type MetadataHealthDiagnostic = {
  code?: string
  severity?: string
  field?: string
  operation?: string
  message?: string
  hint?: string
}

export type MetadataHealthItem = {
  model_id: number
  model_name: string
  kind: string
  bucket: MetadataHealthBucket
  reasons?: string[]
  operations?: string[]
  sources?: string[]
  template_id?: string
  contract_revision?: number
  endpoints?: string
  output_modalities?: string
  diagnostics?: MetadataHealthDiagnostic[]
}

export type MetadataHealthReport = {
  buckets: Record<MetadataHealthBucket, number>
  items: MetadataHealthItem[]
  total: number
  limit: number
  offset: number
}

export const metadataHealthKeys = {
  all: ['models', 'metadata-health'] as const,
  list: (filter: MetadataHealthFilter, search: string, page: number) =>
    [...metadataHealthKeys.all, filter, search, page] as const,
}

export const METADATA_HEALTH_PAGE_SIZE = 20

export async function fetchMetadataHealth(params: {
  bucket: MetadataHealthFilter
  search?: string
  page?: number
}): Promise<MetadataHealthReport> {
  const page = Math.max(1, params.page ?? 1)
  const res = await api.get<{
    success: boolean
    data: MetadataHealthReport
    message?: string
  }>('/api/apiduo/model-authoring/gaps', {
    params: {
      view: 'metadata-health',
      bucket: params.bucket === 'all' ? '' : params.bucket,
      search: (params.search ?? '').trim(),
      limit: METADATA_HEALTH_PAGE_SIZE,
      offset: (page - 1) * METADATA_HEALTH_PAGE_SIZE,
    },
  })
  return requireServerSuccess(res.data).data
}

export function refreshMetadataHealth(client: QueryClient) {
  return client.invalidateQueries({ queryKey: metadataHealthKeys.all })
}

export function normalizeBuckets(
  buckets: Partial<Record<MetadataHealthBucket, number>> | undefined
): Record<MetadataHealthBucket, number> {
  const out = {
    ready: 0,
    needs_facts: 0,
    needs_review: 0,
    misclassified: 0,
  }
  if (buckets) {
    for (const k of METADATA_HEALTH_BUCKETS) {
      const v = Number(buckets[k] ?? 0)
      out[k] = Number.isFinite(v) && v >= 0 ? v : 0
    }
  }
  return out
}

/**
 * Maps a backend reason code to an i18n key (all registered in web/src/i18n/apiduo/*.json).
 */
export function reasonTranslationKey(code: string): string {
  switch (code) {
    case 'contract_ready':
      return 'Contract is publishable with facts or explicit overrides and no warnings.'
    case 'no_publishable_contract':
      return 'No publishable contract; add facts or an explicit contract.'
    case 'missing_size_facts':
      return 'Missing size/aspect facts or override (currently template defaults only).'
    case 'missing_reference_limit_facts':
      return 'Missing reference image limit facts or override.'
    case 'missing_resolution_duration_facts':
      return 'Missing resolution or duration facts (currently template defaults only).'
    case 'missing_capability_facts':
      return 'Template-only contract lacks capability facts.'
    case 'template_only_defaults':
      return 'Only template defaults are used; no model-specific facts yet.'
    case 'contract_outdated':
      return 'Saved contract uses an older template version (Outdated).'
    case 'lifecycle_warn':
      return 'Lifecycle warning notice is active.'
    case 'lifecycle_urgent':
      return 'Lifecycle urgent notice is active.'
    case 'diagnostic_warning':
      return 'Contract resolution produced warnings or blockers.'
    case 'tool_with_generation_contract':
      return 'kind=tool model publishes a non-explicit generation/chat contract.'
    case 'image_contract_without_image_endpoint':
      return 'Publishes images.generate without an image-generation endpoint.'
    case 'non_image_modality_with_image_contract':
      return 'Publishes images.generate but output modality has no image.'
    case 'kind_or_endpoint_mismatch':
      return 'Model kind/endpoints/modalities conflict with published contracts.'
    case 'needs_manual_review':
      return 'Needs operator review.'
    default:
      if (code.startsWith('diag:')) return code.slice(5)
      return code
  }
}

export function isDiagnosticCodeReason(code: string): boolean {
  return code.startsWith('diag:')
}

export function totalPages(total: number): number {
  return Math.max(1, Math.ceil(total / METADATA_HEALTH_PAGE_SIZE))
}
