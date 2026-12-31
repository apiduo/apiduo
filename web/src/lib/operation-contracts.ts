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
export type OperationParam = {
  type: 'string' | 'integer' | 'number' | 'boolean' | 'array' | 'object'
  item_type?: string
  required: boolean
  source: 'template' | 'override' | 'facts'
  example?: unknown
  enum_labels?: Record<string, Record<string, string>>
  value_format?: string
  pattern?: string
  ui_control?: string
  semantic?: string
  min_pixels?: number
  max_pixels?: number
  enum_open?: boolean
  min?: number
  max?: number
  min_chars?: number
  max_chars?: number
  min_items?: number
  max_items?: number
  enum?: unknown[]
  default?: unknown
  note?: string
  properties?: Record<string, OperationParam>
}

export type OperationRoute = { method: string; path: string }

export type OperationRequestExample = OperationRoute & {
  body: Record<string, unknown>
}

export type OperationContractSummary = OperationRoute & {
  template_id: string
  operation: string
  title: string
  endpoint_type: string
  async: boolean
  model_selector?: 'body' | 'path' | 'none'
  response_kind?: string
  source: 'template' | 'contract' | 'alias'
  evidence?: 'explicit' | 'declared' | 'configured' | 'inferred'
  protocol_mode?: 'native' | 'converted' | 'mixed' | 'unknown'
  conditional?: string[]
  required: string[]
  params: Record<string, OperationParam>
  example: Record<string, unknown>
  stream_operation?: OperationRoute
  async_operation?: OperationRoute & { poll: OperationRoute }
  schema_version?: string
  verified?: boolean
  provenance?: string[]
  channel_variance?: boolean
  execution_policy?: {
    pending_http: number[]
    terminal_http: number
    status_vocabulary?: Record<string, string[]>
    poll_interval_ms: number
    result_cardinality?: number
  }
  response?: {
    sync_image_fields?: string[]
    task_id_paths?: string[]
    artifact_paths?: string[]
  }
  task_usage_billing?: boolean
}

export type ModelCatalogPricing = {
  quota_type: number
  model_price?: number
  model_ratio?: number
  completion_ratio?: number
  price_missing?: boolean
  billing_mode?: string
  billing_expr?: string
  billing_usage_schema?: Record<string, unknown>
  billing_usage_examples?: Array<{ label: string; facts: Record<string, unknown> }>
  task_price_preview?: Array<{ label: string; facts: Record<string, unknown>; cost: number }>
  task_usage_billing?: boolean
}

export type ModelCatalogItem = {
  model_name: string
  description?: string
  vendor_id?: number
  vendor?: string
  vendor_icon?: string
  icon?: string
  kind: string
  tags?: string[]
  input_modalities?: string[]
  output_modalities?: string[]
  enable_groups?: string[]
  lifecycle?: { state?: string; [key: string]: unknown } | null
  pricing: ModelCatalogPricing
  operations: OperationContractSummary[]
}

export type ModelCatalogResponse = {
  success: boolean
  schema_version: string
  catalog_revision: string
  fetched_at: number
  items: ModelCatalogItem[]
}

export type ContractCandidateView = {
  operation: string
  template_id?: string
  endpoint_type?: string
  evidence: 'declared' | 'configured' | 'inferred' | 'unknown' | 'conflict'
  protocol_mode?: string
  publishable: boolean
  reason?: string
}

export type Diagnostic = {
  code: string
  severity: 'blocker' | 'warn' | 'info'
  field?: string
  operation?: string
  message: string
  hint?: string
  value?: unknown
}
