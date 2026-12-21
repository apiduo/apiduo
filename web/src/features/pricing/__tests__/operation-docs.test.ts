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
import { t } from 'i18next'
import { expect, it } from 'vitest'

import { toIntlLocale } from '@/i18n/languages'
import type {
  OperationContractSummary,
  OperationParam,
} from '@/lib/operation-contracts'

import {
  operationBadge,
  operationNotices,
  operationViews,
  parameterRows,
  requestExample,
} from '../lib/operation-docs'

const param: OperationParam = {
  type: 'string',
  required: false,
  source: 'template',
}
const chat: OperationContractSummary = {
  template_id: 'chat.completions@1',
  operation: 'chat.completions',
  title: 'Chat',
  endpoint_type: 'openai',
  method: 'POST',
  path: '/v1/chat/completions',
  async: false,
  model_selector: 'body',
  source: 'template',
  evidence: 'inferred',
  required: ['model', 'messages'],
  params: {
    messages: { ...param, type: 'array', item_type: 'object', min_items: 1 },
    model: { ...param, required: true },
    stream: { ...param, type: 'boolean', default: false },
    temperature: {
      ...param,
      type: 'number',
      min: 0,
      max: 2,
      enum: [0, 1, 2],
      default: 0,
    },
    stop: { ...param, type: 'array', item_type: 'string', default: ['a'] },
    prefix: { ...param, default: '', note: '<tag> {{unchanged}} $t(Chat)' },
  },
  conditional: ['temperature'],
  example: { model: 'demo', messages: [{ role: 'user', content: 'hello' }] },
}

it('keeps the registry order and no fallback on absent or empty contracts', () => {
  const images = {
    ...chat,
    operation: 'images.generate',
    source: 'contract' as const,
  }
  const views = operationViews({ operation_contracts: [images, chat] })
  expect(views.map((v) => v.operation)).toEqual([
    'images.generate',
    'chat.completions',
  ])
  expect(views.map((v) => operationBadge(v, t))).toEqual([
    'Configured',
    'Example',
  ])
  expect(operationBadge({ ...chat, source: 'alias' }, t)).toBe('Inherited')
  expect(operationBadge({ ...chat, evidence: 'configured' }, t)).toBe(
    'Configured route'
  )
  expect(operationViews({})).toEqual([])
  expect(operationViews({ operation_contracts: [] })).toEqual([])
  expect(requestExample({ ...chat, params: {} }, false)).toBeUndefined()
})

it('orders required, optional and conditional groups while preserving falsy defaults and concurrent constraints', () => {
  const rows = parameterRows(chat, t)
  expect(rows.map((row) => row.group)).toEqual([
    'required',
    'required',
    'optional',
    'optional',
    'optional',
    'conditional',
  ])
  expect(rows[0]).toMatchObject({
    name: 'model',
    constraints: ['Current model'],
  })
  expect(rows[1]).toMatchObject({
    name: 'messages',
    type: 'object[]',
    constraints: ['Items ≥ 1'],
  })
  expect(rows[2]).toMatchObject({
    name: 'prefix',
    constraints: ['= ""'],
    note: chat.params.prefix.note,
  })
  expect(rows[3]).toMatchObject({ type: 'string[]', constraints: ['= ["a"]'] })
  expect(rows[4].constraints).toEqual(['= false'])
  expect(rows[5].constraints).toEqual(['= 0', '0–2', '0, 1, 2'])
})

it.each(['en', 'zhCN', 'zhTW', 'fr', 'ru', 'ja', 'vi', 'invalid'])(
  'shows nested object constraints in %s and no path model field',
  (language) => {
    const locale = toIntlLocale(language)
    const rows = parameterRows(
      {
        ...chat,
        model_selector: 'path',
        required: [],
        params: {
          model: param,
          generationConfig: {
            ...param,
            type: 'object',
            properties: {
              maxOutputTokens: { ...param, type: 'integer', max: 8192 },
            },
          },
        },
      },
      t,
      locale
    )
    expect(rows.map((row) => row.name)).toEqual([
      'generationConfig',
      'generationConfig.maxOutputTokens',
    ])
    expect(rows[1].constraints).toEqual([
      `≤ ${new Intl.NumberFormat(locale).format(8192)}`,
    ])
  }
)

it('uses a stream route or a stream field without mutating the stored example', () => {
  expect(requestExample(chat, true)?.body).toEqual({
    ...chat.example,
    stream: true,
  })
  expect(requestExample(chat, false)?.body).not.toHaveProperty('stream')
  const stream_operation = {
    method: 'PUT',
    path: '/models/a%20b:streamGenerateContent?alt=sse',
  }
  const example = { contents: [{ parts: [{ text: 'hello' }] }] }
  expect(
    requestExample(
      { ...chat, model_selector: 'path', stream_operation, example },
      true
    )
  ).toEqual({ ...stream_operation, body: example })
  expect(
    parameterRows({ ...chat, model_selector: 'none' }, t).map((row) => row.name)
  ).not.toContain('model')
  expect(
    operationNotices(
      { ...chat, operation: 'video.ark.create', example: { content: [] } },
      t
    )
  ).toEqual([expect.stringContaining('content array')])
})

it('does not offer a streaming request when a narrowed boolean excludes true', () => {
  const limited = {
    ...chat,
    params: {
      ...chat.params,
      stream: { ...chat.params.stream, enum: [false] },
    },
  }
  expect(operationViews({ operation_contracts: [limited] })[0].canStream).toBe(
    false
  )
  expect(requestExample(limited, true)?.body).not.toHaveProperty('stream')
})
