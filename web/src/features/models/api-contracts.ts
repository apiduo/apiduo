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
import { api } from '@/lib/api'
import type {
  ContractCandidateView,
  Diagnostic,
  OperationContractSummary,
  OperationParam,
  OperationRequestExample,
  OperationRoute,
} from '@/lib/operation-contracts'
import { requireServerSuccess } from '@/lib/server-error-message'

export interface ContractParamSpec extends Omit<
  OperationParam,
  'required' | 'source' | 'properties'
> {
  required?: boolean
  properties?: Record<string, ContractParamSpec>
  example?: unknown
}

export interface ContractTemplate {
  id: string
  operation: string
  version: number
  title: string
  description: string
  endpoint_types: string[]
  method: string
  path: string
  execution: 'sync' | 'async' | 'sync_or_async'
  async_operation?: OperationContractSummary['async_operation']
  stream_operation?: OperationRoute
  model_selector: NonNullable<OperationContractSummary['model_selector']>
  response_kind: string
  required: string[]
  params: Record<string, ContractParamSpec>
}

export interface ContractDelta {
  params?: Record<
    string,
    Partial<
      Omit<
        ContractParamSpec,
        'example' | 'item_type' | 'properties' | 'min_items' | 'min_chars'
      >
    >
  >
  limits?: { max_prompt_chars?: number }
  async?: boolean
}

export interface ContractIssue {
  code: string
  field: string
  message: string
  hint: string
}

export interface ContractError {
  success: false
  code: string
  message: string
  current_revision?: number
  errors?: ContractIssue[]
}

type EffectiveContract = Omit<
  ContractTemplate,
  'id' | 'version' | 'description' | 'model_selector' | 'params'
> & {
  template_id: string
  async: boolean
  model_selector?: OperationContractSummary['model_selector']
  conditional?: string[]
  params: Record<string, OperationParam>
}

interface ContractProjections {
  request_example?: OperationRequestExample
  json_schema: Record<string, unknown>
  example: Record<string, unknown>
  mcp_parameters: Record<
    string,
    Pick<ContractParamSpec, 'enum' | 'min' | 'max' | 'default' | 'note'> & {
      required: boolean
    }
  >
}

interface ContractViewData<Delta> extends Partial<ContractProjections> {
  model_id: number
  model_name: string
  alias_of?: string
  endpoint_types: string[]
  template_id?: string
  template_source?: 'contract' | 'alias' | 'template'
  inherited_from?: string
  outdated: boolean
  contract: {
    id: number
    model_id: number
    model_name: string
    template: string
    delta: Delta | null
    revision: number
    created_at: number
    updated_at: number
  } | null
  operations?: OperationContractSummary[]
  candidates?: ContractCandidateView[]
  diagnostics?: Diagnostic[]
  selected_operation?: string
  override_operation?: string
  can_save_independently: boolean
  projections?: Partial<ContractProjections>
  effective?: EffectiveContract
}

export type ContractView = ContractViewData<ContractDelta>

export type ContractPreviewResult =
  | { valid: false; errors: ContractIssue[] }
  | {
      valid: true
      errors: ContractIssue[]
      template_id: string
      effective: EffectiveContract
      projections: ContractProjections
    }

type ResponseBody<T> = { success: boolean; message: string; data: T }
const base = '/api/apiduo/model-contracts'

function contractView(
  body: ResponseBody<ContractViewData<ContractDelta | string>>
): ContractView {
  const { contract, ...detail } = requireServerSuccess(body).data
  if (!contract) return { ...detail, contract: null }
  // The storage row can expose delta as serialized JSON.
  const delta =
    typeof contract.delta === 'string'
      ? JSON.parse(contract.delta)
      : contract.delta
  return { ...detail, contract: { ...contract, delta } }
}

export async function listContractTemplates(): Promise<ContractTemplate[]> {
  const res = await api.get<ResponseBody<{ templates: ContractTemplate[] }>>(
    `${base}/templates`
  )
  return requireServerSuccess(res.data).data.templates ?? []
}

export async function getModelContract(
  modelId: number,
  operation?: string
): Promise<ContractView> {
  const res = await api.get<
    ResponseBody<ContractViewData<ContractDelta | string>>
  >(base, {
    params: { model_id: modelId, ...(operation && { operation }) },
  })
  return contractView(res.data)
}

export async function previewModelContract(body: {
  model_id: number
  template: string
  delta: ContractDelta
}): Promise<ContractPreviewResult> {
  const res = await api.post<ResponseBody<ContractPreviewResult>>(
    `${base}/preview`,
    body
  )
  return requireServerSuccess(res.data).data
}

export async function saveModelContract(
  modelId: number,
  body: {
    expected_revision: number
    template: string
    delta: ContractDelta
  }
): Promise<ContractView> {
  const res = await api.put<
    ResponseBody<ContractViewData<ContractDelta | string>>
  >(`${base}/${modelId}`, body)
  return contractView(res.data)
}

export async function deleteModelContract(
  modelId: number,
  expectedRevision?: number
): Promise<{ deleted: boolean }> {
  const res = await api.delete<ResponseBody<{ deleted: boolean }>>(
    `${base}/${modelId}`,
    { params: { expected_revision: expectedRevision } }
  )
  return requireServerSuccess(res.data).data
}
