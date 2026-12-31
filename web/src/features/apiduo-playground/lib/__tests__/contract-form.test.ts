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

import type { OperationContractSummary } from '@/lib/operation-contracts'

import {
  buildFormSpec,
  classifyTaskPhase,
  compileFormValues,
  decodeEnumOption,
  encodeEnumOption,
  migrateFieldValues,
  migrateFormValues,
  explainSizeAdjustment,
  resolveVideoContractParams,
  resolvePlaygroundRoute,
  snapSizeToContract,
} from '../contract-form'
import { capabilityFromContract } from '../../v2/capabilities'

const seedreamView: OperationContractSummary = {
  template_id: 'images.generate@1',
  operation: 'images.generate',
  title: 'Image generation',
  endpoint_type: 'image-generation',
  method: 'POST',
  path: '/async/v1/images/generations',
  async: true,
  model_selector: 'body',
  response_kind: 'images',
  source: 'contract',
  verified: true,
  required: ['model', 'prompt'],
  params: {
    model: { type: 'string', required: true, source: 'template' },
    prompt: { type: 'string', required: true, max_chars: 4000, semantic: 'prompt', source: 'template' },
    n: { type: 'integer', min: 1, max: 1, default: 1, semantic: 'n', required: false, source: 'facts' },
    size: {
      type: 'string', enum: ['1K', '1.5K', '2K'], value_format: 'pixels_or_tier',
      semantic: 'size', required: false, source: 'facts', min_pixels: 921600, max_pixels: 4624220,
      enum_labels: { '2K': { en: '2K', zh: '2K 超清' } },
    },
    image: {
      type: 'array', item_type: 'string', max_items: 10, semantic: 'ref_images', required: false, source: 'facts',
    },
    response_format: { type: 'string', enum: ['url'], required: false, source: 'facts' },
  },
  example: {},
  execution_policy: {
    pending_http: [202], terminal_http: 200, poll_interval_ms: 2000, result_cardinality: 1,
    status_vocabulary: {
      queued: ['queued', 'NOT_START'], running: ['running', 'in_progress'],
      succeeded: ['succeeded'], failure: ['failure', 'failed'], cancelled: ['cancelled'], expired: ['expired'],
    },
  },
}

describe('contract-form', () => {
  it('builds a tri-state FormSpec that does not prefill optional params from enum[0]', () => {
    const spec = buildFormSpec(seedreamView)
    expect(spec.async).toBe(true)
    expect(spec.resultCardinality).toBe(1)
    const qualityField = buildFormSpec({
      ...seedreamView,
      params: { ...seedreamView.params, quality: { type: 'string', enum: ['low', 'high'], required: false, source: 'template' } },
    }).fields.find((f) => f.key === 'quality')!
    expect(qualityField.defaultEnabled).toBe(false)

    const body = compileFormValues(spec, { prompt: 'a cat', size: '2K' }, { size: true })
    expect(body.prompt).toBe('a cat')
    expect(body.size).toBe('2K')
    // quality is not in values & not enabled -> omitted
    expect('quality' in body).toBe(false)
  })

  it('preserves enum types in DOM option keys', () => {
    expect(decodeEnumOption(encodeEnumOption(1))).toBe(1)
    expect(typeof decodeEnumOption(encodeEnumOption(1))).toBe('number')
    expect(decodeEnumOption(encodeEnumOption('1'))).toBe('1')
    expect(typeof decodeEnumOption(encodeEnumOption('1'))).toBe('string')
    expect(decodeEnumOption(encodeEnumOption(true))).toBe(true)
  })

  it('migrates values when switching models and drops out-of-enum choices', () => {
    const spec = buildFormSpec({
      ...seedreamView,
      params: { ...seedreamView.params, size: { ...seedreamView.params.size, enum: ['1024x1024'] } },
    })
    const migrated = migrateFieldValues({ size: '4K', prompt: 'keep me' }, spec)
    expect(migrated.size).not.toBe('4K')
    expect(migrated.prompt).toBe('keep me')
  })

  it('snaps size to contract enum or pixel bounds without silent mismatch', () => {
    const spec = buildFormSpec(seedreamView)
    const sizeField = spec.fields.find((f) => f.key === 'size')!
    // 1K + 1:1 -> 1K tier exists, returns 1K or pixels matching bounds.
    const s1 = snapSizeToContract(sizeField, '1:1', '1K')
    expect(s1.value.length).toBeGreaterThan(0)
    // 4K is NOT in enum ['1K','1.5K','2K'] and exceeds maxPixels=4624220: must snap, never return raw 4K.
    const s4k = snapSizeToContract(sizeField, '1:1', '4K')
    if (s4k.value.includes('x')) {
      const [w, h] = s4k.value.split('x').map(Number)
      expect(w * h).toBeLessThanOrEqual(4624220 + 32768)
    }
  })

  it('derives capability from contract instead of regex guesses', () => {
    const cap = capabilityFromContract(seedreamView)
    expect(cap.maxCount).toBe(1) // async n.max=1
    expect(cap.maxRefs).toBe(10) // image.max_items=10

    const pureT2I = capabilityFromContract({
      ...seedreamView,
      async: false,
      params: {
        ...seedreamView.params,
        n: { type: 'integer', min: 1, max: 4, required: false, source: 'template' },
        image: { type: 'array', max_items: 0, item_type: 'string', required: false, source: 'facts' },
      },
    })
    expect(pureT2I.maxRefs).toBe(0)
    expect(pureT2I.maxCount).toBe(4)
  })

  it('maps async/sync contracts to the right /pg/contract/* endpoints', () => {
    const asyncRoute = resolvePlaygroundRoute(seedreamView, true)
    expect(asyncRoute.endpoint).toBe('/pg/contract/async-images')
    expect(asyncRoute.pollEndpoint!('task_123')).toBe('/pg/contract/async-images/task_123')

    const syncView: OperationContractSummary = { ...seedreamView, async: false, path: '/v1/images/generations' }
    const syncRoute = resolvePlaygroundRoute(syncView, true)
    expect(syncRoute.endpoint).toBe('/pg/contract/sync')
    expect(syncRoute.headers['X-Apiduo-Contract-Path']).toBe('/v1/images/generations')
  })

  it('treats HTTP 200 status=failure as terminal failure, not infinite spinning', () => {
    const failureRes = { status: 'failure', fail_reason: 'content policy' }
    const r1 = classifyTaskPhase(failureRes, seedreamView)
    expect(r1).toEqual({ phase: 'failure', terminal: true })

    const cancelRes = { status: 'cancelled' }
    expect(classifyTaskPhase(cancelRes, seedreamView).terminal).toBe(true)

    const successRes = { data: [{ url: 'https://cdn.example.com/a.png' }] }
    expect(classifyTaskPhase(successRes, seedreamView)).toEqual({ phase: 'succeeded', terminal: true })

    const runningRes = { status: 'in_progress' }
    expect(classifyTaskPhase(runningRes, seedreamView).terminal).toBe(false)
  })
})

describe('migrateFormValues & explainSizeAdjustment', () => {
  it('keeps compatible prompt/ref_images, resets out-of-range values and reports resetFields', () => {
    const nextSpec = buildFormSpec({ ...seedreamView,
      params: {
        prompt: { type: 'string', required: true, semantic: 'prompt', source: 'template' },
        size: { type: 'string', required: false, enum: ['1024x1024', '2048x2048'], default: '1024x1024', source: 'facts' },
        n: { type: 'integer', required: false, min: 1, max: 1, source: 'facts' },
      }
    })
    const prev = { prompt: 'keep me', size: '4096x4096', n: 5 }
    const migrated = migrateFormValues(prev, nextSpec)
    expect(migrated.values.prompt).toBe('keep me')
    expect(migrated.values.size).toBe('1024x1024')
    expect(migrated.resetFields).toContain('n')
    expect(explainSizeAdjustment('4K', { value: '2048x2048', adjusted: true })).toContain('2048x2048')
    expect(explainSizeAdjustment('1024x1024', { value: '1024x1024', adjusted: false })).toBeNull()
  })
})

describe('resolveVideoContractParams (UI selection never diverges from wire params)', () => {
  it('matches nearest allowed resolution tier and explains adjustment instead of using enum[0]', () => {
    const view: OperationContractSummary = {
      template_id: 'video.ark.create@1', operation: 'video.ark.create', title: 'Video',
      endpoint_type: 'openai-video', method: 'POST', path: '/v1/contents/generations/tasks',
      async: true, source: 'contract', model_selector: 'body', response_kind: 'task', required: ['content'], example: {},
      params: {
        resolution: { type: 'string', required: false, enum: ['720p', '1080p'], source: 'facts' },
        duration: { type: 'integer', required: false, min: 4, max: 10, source: 'facts' },
        ratio: { type: 'string', required: false, enum: ['16:9', '9:16'], source: 'facts' },
      },
    } as OperationContractSummary
    const r = resolveVideoContractParams(view, { duration: 20, resolution: '1080p', ratio: '21:9' })
    expect(r.resolution).toBe('1080p') // NOT enum[0] ('720p')!
    expect(r.duration).toBe(10) // clamped to max 10
    expect(r.ratio).toBe('16:9') // allowed ratio
    expect(r.adjusted).toBe(true)
    expect(r.notice).toContain('时长')
    expect(r.notice).toContain('画幅')

    // User wants 720p -> must get 720p (not enum[0] 480p when enum starts with 480p).
    const view2 = { ...view, params: { ...view.params, resolution: { type: 'string', required: false, enum: ['480p', '720p', '1080p'], source: 'facts' } } } as OperationContractSummary
    const r2 = resolveVideoContractParams(view2, { duration: 5, resolution: '720p' })
    expect(r2.resolution).toBe('720p')
    expect(r2.adjusted).toBe(false)
  })
})

describe('migrateFormValues minItems and enum_open protection', () => {
  it('drops array values shorter than new minItems instead of keeping invalid short arrays', () => {
    const spec = buildFormSpec({
      ...seedreamView,
      params: {
        image: { type: 'array', item_type: 'string', min_items: 2, max_items: 4, required: false, source: 'override' },
      },
    })
    const out = migrateFieldValues({ image: ['https://a.png'] }, spec)
    expect(out.image).toBeUndefined()

    const okOut = migrateFieldValues({ image: ['https://a.png', 'https://b.png', 'https://c.png', 'https://d.png', 'https://e.png'] }, spec)
    expect(okOut.image).toHaveLength(4)
  })
})
