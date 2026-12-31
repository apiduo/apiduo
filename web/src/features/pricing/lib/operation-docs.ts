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
import type { TFunction } from 'i18next'

import { formatNumber } from '@/lib/format'
import { evidenceLabel } from '@/lib/operation-contract-labels'
import type {
  OperationContractSummary,
  OperationParam,
  OperationRequestExample,
} from '@/lib/operation-contracts'
import { translateServerText } from '@/lib/server-error-message'

import type { PricingModel } from '../types'
import {
  buildSample,
  validSampleRoute,
  type SampleLanguage,
} from './api-samples'

export type OperationView = OperationContractSummary & { canStream: boolean }

function supportsBodyStream(view: OperationContractSummary) {
  const stream = view.params?.stream
  return (
    (view.model_selector ?? 'body') === 'body' &&
    stream?.type === 'boolean' &&
    (!stream.enum || stream.enum.includes(true))
  )
}

export function operationViews(
  model: Pick<PricingModel, 'operation_contracts'>
): OperationView[] {
  // The registry orders specialized operations before generic ones.
  return (model.operation_contracts ?? []).map((contract) => ({
    ...contract,
    canStream: Boolean(
      contract.stream_operation || supportsBodyStream(contract)
    ),
  }))
}

export function operationBadge(
  view: OperationContractSummary,
  t: TFunction
): string {
  if (view.source === 'alias') return evidenceLabel('alias', t)
  if (view.source === 'contract') return evidenceLabel('explicit', t)
  return evidenceLabel(view.evidence ?? 'inferred', t)
}

export function operationNotices(
  view: Pick<
    OperationContractSummary,
    'operation' | 'model_selector' | 'protocol_mode' | 'example'
  >,
  t: TFunction
): string[] {
  const notices: string[] = []
  if (view.model_selector === 'path') {
    notices.push(t('The model name is in the URL.'))
  }
  if (view.protocol_mode === 'converted' || view.protocol_mode === 'mixed') {
    notices.push(t('Protocol conversion may limit some advanced fields.'))
  }
  const content = view.example?.content
  if (
    view.operation === 'video.ark.create' &&
    Array.isArray(content) &&
    !content.length
  ) {
    notices.push(
      t('Fill in the content array before submitting this video request.')
    )
  }
  return notices
}

export function requestExample(
  view: OperationContractSummary,
  stream: boolean
): OperationRequestExample | undefined {
  const route = stream && view.stream_operation ? view.stream_operation : view
  if (
    !validSampleRoute(route) ||
    !view.example ||
    !Object.keys(view.params ?? {}).length
  ) {
    return
  }
  const body = { ...view.example }
  if (view.model_selector === 'path' || view.model_selector === 'none') {
    delete body.model
  }
  if (
    !view.stream_operation &&
    supportsBodyStream(view) &&
    (stream || body.stream === true)
  ) {
    body.stream = stream
  }
  return { method: route.method, path: route.path, body }
}

export function operationSample(
  language: SampleLanguage,
  {
    baseUrl,
    view,
    stream = false,
  }: {
    baseUrl: string
    view?: OperationContractSummary
    stream?: boolean
  }
): string {
  if (!view) return ''
  const example = requestExample(view, stream)
  if (!example) return ''
  return buildSample(language, {
    baseUrl,
    ...example,
    endpointType: view.endpoint_type,
    modelSelector: view.model_selector,
    responseKind: view.response_kind,
    stream,
  })
}

export type OperationParameterRow = {
  name: string
  group: 'required' | 'optional' | 'conditional'
  type: string
  constraints: string[]
  note: string
  source: OperationParam['source']
  enumValues?: unknown[]
  enumLabels?: Record<string, Record<string, string>>
}

function constraints(
  param: OperationParam,
  t: TFunction,
  locale?: string
): string[] {
  const parts: string[] = []
  if (param.default !== undefined) {
    parts.push(`= ${JSON.stringify(param.default)}`)
  }
  // Fractional protocol bounds may need more than two decimal places.
  const bound = (n: number) =>
    Number.isInteger(n) ? formatNumber(n, locale) : String(n)
  for (const [min, max, unit] of [
    [param.min, param.max, ''],
    [param.min_items, param.max_items, t('Items')],
    [param.min_chars, param.max_chars, t('Characters')],
  ] as const) {
    let range: string
    if (min == null) {
      if (max == null) continue
      range = `≤ ${bound(max)}`
    } else if (max == null) range = `≥ ${bound(min)}`
    else range = `${bound(min)}–${bound(max)}`
    parts.push(unit ? `${unit} ${range}` : range)
  }
  if (param.enum?.length) {
    parts.push(param.enum.map((value) => JSON.stringify(value)).join(', '))
  }
  return parts
}

export function parameterRows(
  view: Pick<
    OperationContractSummary,
    'params' | 'required' | 'conditional' | 'model_selector'
  >,
  t: TFunction,
  locale?: string
): OperationParameterRow[] {
  const rows: OperationParameterRow[] = []
  const required = view.required ?? []
  const params = view.params ?? {}
  const names = new Set([...required, ...Object.keys(params).sort()])
  for (const name of names) {
    if (
      name === 'model' &&
      (view.model_selector === 'none' || view.model_selector === 'path')
    ) {
      continue
    }
    const param = params[name]
    if (!param) continue
    const children = Object.entries(param.properties ?? {}).map(
      ([key, child]) => [`${name}.${key}`, child] as const
    )
    for (const [field, spec] of [[name, param] as const, ...children]) {
      let group: OperationParameterRow['group'] = 'optional'
      if (spec.required || required.includes(field)) group = 'required'
      else if (
        view.conditional?.includes(field) ||
        view.conditional?.includes(name)
      ) {
        group = 'conditional'
      }
      const values = constraints(spec, t, locale)
      if (field === 'model') values.unshift(t('Current model'))
      rows.push({
        name: field,
        group,
        type:
          spec.type === 'array' && spec.item_type
            ? `${spec.item_type}[]`
            : spec.type,
        constraints: values,
        note: spec.note ? translateServerText(t, spec.note) : '',
        source: spec.source,
        enumValues: spec.enum,
        enumLabels: spec.enum_labels,
      })
    }
  }
  const order = { required: 0, optional: 1, conditional: 2 }
  return rows.sort((a, b) => order[a.group] - order[b.group])
}
