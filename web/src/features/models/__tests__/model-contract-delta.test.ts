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
    n: { type: 'integer', min: 1 },
    speed: { type: 'number' },
    format: { type: 'string', enum: ['url', 'b64_json'] },
    watermark: { type: 'boolean' },
    image: { type: 'array' },
  },
}

describe('contract delta', () => {
  it('omits blank fields, read-only model and template requirements even when the draft has been edited', () => {
    const draft = contractDraft(template)
    draft.params = {
      model: { default: 'other' },
      prompt: { required: true, note: '' },
      format: { enum: '  , , ', default: '' },
      image: { default: '' },
      n: { max: '', required: false },
    }
    expect(contractDelta(template, draft)).toStrictEqual({ delta: {} })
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
  it.each(['{', '[]', 'null', '{"seed":3}', '{"seed":null}'])(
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
    ['speed', 'fast', 'number'],
    ['watermark', 'yes', 'boolean'],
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
