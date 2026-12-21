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
import { describe, expect, it } from 'vitest'

import type { ContractDelta, ContractTemplate } from '../api-contracts'
import {
  contractDelta,
  contractDraft,
} from '../components/drawers/model-contract-delta'

const template: ContractTemplate = {
  id: 'example@1',
  version: 1,
  title: 'Example',
  description: '',
  operation: 'example',
  endpoint_types: [],
  method: 'POST',
  path: '/example',
  model_selector: 'body',
  response_kind: 'images',
  execution: 'sync_or_async',
  async_operation: {
    method: 'POST',
    path: '/async/example',
    poll: { method: 'GET', path: '/async/example/{id}' },
  },
  required: ['model', 'prompt'],
  params: {
    model: { type: 'string' },
    prompt: { type: 'string', max_chars: 4000 },
    n: { type: 'integer', min: 1, note: 'Image count' },
    speed: { type: 'number' },
    size: { type: 'string' },
    quality: { type: 'string' },
    format: { type: 'string', enum: ['url', 'b64_json'] },
    watermark: { type: 'boolean' },
    image: { type: 'array', item_type: 'string' },
    content: { type: 'array', item_type: 'object' },
  },
}

describe('contract delta', () => {
  it('omits blank bounds and enums, read-only model and template requirements', () => {
    const draft = contractDraft(template)
    draft.params = {
      model: { default: 'other' },
      prompt: { required: true },
      format: { enum: '  , , ' },
      n: { max: '' },
    }
    expect(contractDelta(template, draft)).toStrictEqual({ delta: {} })
  })
  it.each<NonNullable<ContractDelta['params']>>([
    { n: { note: '' } },
    { size: { default: '' } },
    { quality: { enum: ['a,b', ' c ', ''] } },
    { n: { enum: [1, 2] } },
    { watermark: { enum: [true, false] } },
    { content: { default: [{ type: 'text', text: '1' }] } },
    { size: { enum: ['small', 'large'] } },
    { n: { required: false } },
    { prompt: { required: true } },
    { speed: { type: 'number', default: 0 } },
  ])('round-trips the saved parameter %j without normalization', (params) => {
    const delta = { params }
    expect(
      contractDelta(template, contractDraft(template, delta))
    ).toStrictEqual({ delta })
  })
  it('keeps unedited values in the same row and other rows when changing one bound', () => {
    const delta: ContractDelta = {
      params: {
        n: { type: 'integer', max: 2, note: '', enum: [1, 2], required: false },
        size: { default: '' },
        seed: { type: 'integer', enum: [0, 1], default: 0 },
      },
      limits: { max_prompt_chars: 500 },
      async: false,
    }
    const draft = contractDraft(template, delta)
    draft.params.n.max = ' 4 '
    expect(contractDelta(template, draft)).toStrictEqual({
      delta: {
        ...delta,
        params: { ...delta.params, n: { ...delta.params?.n, max: 4 } },
      },
    })
    expect(delta.params?.n.max).toBe(2)
  })
  it('distinguishes explicit empty strings and false from removing the override', () => {
    const draft = contractDraft(template, {
      params: { size: { note: 'Size', default: 'large' } },
    })
    draft.params.size = { note: '', default: '', required: false }
    expect(contractDelta(template, draft)).toStrictEqual({
      delta: { params: { size: { note: '', default: '', required: false } } },
    })
    draft.params.size = {}
    expect(contractDelta(template, draft)).toStrictEqual({ delta: {} })
  })
  it('renders structured values as JSON and parses edits without losing item types or spaces', () => {
    const draft = contractDraft(template, {
      params: {
        n: { enum: [1, 2] },
        watermark: { enum: [true, false] },
        quality: { enum: ['a,b', ' c ', ''] },
        content: { default: [{ type: 'text', text: '1' }] },
      },
    })
    expect(draft.params.n.enum).toBe('[1,2]')
    expect(draft.params.watermark.enum).toBe('[true,false]')
    expect(draft.params.quality.enum).toBe('["a,b"," c ",""]')
    expect(draft.params.content.default).toBe('[{"type":"text","text":"1"}]')
    draft.params.n.enum = ' [2,3] '
    draft.params.watermark.enum = '[false]'
    draft.params.quality.enum = '["x,y"," z ",""]'
    draft.params.content.default = '[{"type":"text","text":"2"}]'
    draft.params.image = { default: '["one", "two"]' }
    expect(contractDelta(template, draft)).toStrictEqual({
      delta: {
        params: {
          n: { enum: [2, 3] },
          watermark: { enum: [false] },
          quality: { enum: ['x,y', ' z ', ''] },
          content: { default: [{ type: 'text', text: '2' }] },
          image: { default: ['one', 'two'] },
        },
      },
    })
  })
  it('maps comma-separated entries to typed template members only when declared', () => {
    const typed: ContractTemplate = {
      ...template,
      params: {
        ...template.params,
        n: { type: 'integer', enum: [1, 2] },
        watermark: { type: 'boolean', enum: [true, false] },
      },
    }
    const draft = contractDraft(typed)
    draft.params = {
      n: { enum: ' 2, 1, ' },
      watermark: { enum: 'false' },
      size: { enum: ' 1, ,true, ' },
    }
    expect(contractDelta(typed, draft)).toStrictEqual({
      delta: {
        params: {
          n: { enum: [2, 1] },
          watermark: { enum: [false] },
          size: { enum: ['1', 'true'] },
        },
      },
    })
  })
  it.each(['', '  \t '])(
    'removes saved bounds, enum and prompt limit edited to %j',
    (blank) => {
      const draft = contractDraft(template, {
        params: {
          n: { min: 1, max: 4, enum: [1, 2] },
          prompt: { max_chars: 12 },
          image: { max_items: 2 },
        },
        limits: { max_prompt_chars: 12 },
      })
      draft.params.n = { min: blank, max: blank, enum: blank }
      draft.params.prompt.max_chars = blank
      draft.params.image.max_items = blank
      draft.promptLimit = blank
      expect(contractDelta(template, draft)).toStrictEqual({ delta: {} })
    }
  )
  it.each(['oops', 'Infinity', '1e999'])(
    'rejects invalid bounds and prompt limits (%s)',
    (value) => {
      const draft = contractDraft(template)
      draft.params.n = { max: value }
      expect(contractDelta(template, draft)).toStrictEqual({
        error: 'number',
        field: 'n.max',
      })
      draft.params.n = {}
      draft.promptLimit = value
      expect(contractDelta(template, draft)).toStrictEqual({
        error: 'number',
        field: 'limits.max_prompt_chars',
      })
    }
  )
  it('rejects malformed JSON enums instead of splitting them into strings', () => {
    const draft = contractDraft(template)
    draft.params.format = { enum: '  ["url",' }
    expect(contractDelta(template, draft)).toStrictEqual({
      error: 'array',
      field: 'format.enum',
    })
  })
  it('keeps an explicitly entered JSON array for server validation instead of clearing the enum', () => {
    const draft = contractDraft(template, { params: { n: { enum: [1, 2] } } })
    draft.params.n.enum = '[]'
    expect(contractDelta(template, draft)).toStrictEqual({
      delta: { params: { n: { enum: [] } } },
    })
  })
  it('converts numeric bounds and typed defaults, preserves zeros and trims comma-separated enums', () => {
    const draft = contractDraft(template)
    draft.promptLimit = '2000'
    draft.async = true
    draft.params = {
      prompt: { max_chars: '900', default: ' 001 ' },
      n: { min: '1', max: '4', default: '2', required: true },
      speed: { min: '0', max: '2.5', default: '0' },
      watermark: { default: 'false' },
      image: { max_items: '3', note: 'First image only' },
      format: { enum: ' url, , b64_json, ', default: 'url' },
    }
    expect(contractDelta(template, draft)).toStrictEqual({
      delta: {
        params: {
          prompt: { max_chars: 900, default: ' 001 ' },
          n: { min: 1, max: 4, default: 2, required: true },
          speed: { min: 0, max: 2.5, default: 0 },
          watermark: { default: false },
          image: { max_items: 3, note: 'First image only' },
          format: { enum: ['url', 'b64_json'], default: 'url' },
        },
        limits: { max_prompt_chars: 2000 },
        async: true,
      },
    })
  })
  it('round-trips saved constraints, structured array defaults, extra parameters and explicit false', () => {
    const delta: ContractDelta = {
      async: false,
      limits: { max_prompt_chars: 1024 },
      params: {
        n: { max: 4, required: true },
        image: { default: ['url'] },
        watermark: { default: true },
        format: { enum: ['url'] },
        seed: { type: 'integer', min: 0, default: 0 },
      },
    }
    const draft = contractDraft(template, delta)
    expect(JSON.parse(draft.extra)).toEqual({ seed: delta.params?.seed })
    expect(draft.params.watermark.default).toBe('true')
    expect(contractDelta(template, draft)).toStrictEqual({ delta })
  })
  it('retains the original extra values until the JSON editor is changed or cleared', () => {
    const delta: ContractDelta = {
      params: { scale: { type: 'number', default: -0 } },
    }
    const draft = contractDraft(template, delta)
    draft.async = true
    expect(contractDelta(template, draft)).toStrictEqual({
      delta: { ...delta, async: true },
    })
    draft.extra = ''
    expect(contractDelta(template, draft)).toStrictEqual({
      delta: { async: true },
    })
  })
  it('lets JSON replace a matching parameter and never sends async for fixed execution', () => {
    const draft = contractDraft(template, {
      params: { n: { max: 4 } },
      async: true,
    })
    draft.extra = '{"n":{"max":2},"seed":{"type":"integer","min":0}}'
    expect(
      contractDelta({ ...template, execution: 'sync' }, draft)
    ).toStrictEqual({
      delta: { params: { n: { max: 2 }, seed: { type: 'integer', min: 0 } } },
    })
  })
  it.each(['{', '[]', 'null', '{"seed":3}', '{"seed":null}', '{"seed":[]}'])(
    'rejects malformed parameter objects (%s)',
    (extra) => {
      const draft = contractDraft(template)
      expect(contractDelta(template, { ...draft, extra }).error).toBe('extra')
    }
  )
  it('rejects a model override in extra JSON', () => {
    const draft = contractDraft(template)
    draft.extra = '{"model":{"default":"other"}}'
    expect(contractDelta(template, draft).error).toBe('model')
  })
  it.each([
    ['n', 'Infinity', 'number'],
    ['n', '', 'number'],
    ['speed', '  ', 'number'],
    ['speed', 'fast', 'number'],
    ['watermark', 'yes', 'boolean'],
    ['watermark', '', 'boolean'],
    ['content', '[', 'array'],
    ['image', '{}', 'array'],
    ['image', '', 'array'],
  ])(
    'rejects a nonrepresentable %s default instead of coercing it',
    (name, value, error) => {
      const draft = contractDraft(template)
      draft.params[name] = { default: value }
      expect(contractDelta(template, draft)).toEqual({
        error,
        field: `${name}.default`,
      })
    }
  )
})
