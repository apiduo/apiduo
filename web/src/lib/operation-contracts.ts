export type OperationParam = {
  type: 'string' | 'integer' | 'number' | 'boolean' | 'array' | 'object'
  item_type?: string
  required: boolean
  source: 'template' | 'override'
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
