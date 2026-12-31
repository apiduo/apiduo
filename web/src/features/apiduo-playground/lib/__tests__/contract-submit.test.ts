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
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { OperationContractSummary } from '@/lib/operation-contracts'

import { submitImageByContract } from '../contract-submit'

vi.mock('@/lib/api', () => ({ getFreshAuthHeaders: async () => ({}) }))

const asyncContract: OperationContractSummary = {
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
  required: ['model', 'prompt'],
  params: {
    model: { type: 'string', required: true, source: 'template' },
    prompt: { type: 'string', required: true, source: 'template' },
    n: { type: 'integer', max: 1, min: 1, required: false, source: 'facts' },
    image: { type: 'array', item_type: 'string', max_items: 10, required: false, source: 'facts' },
  },
  example: {},
  execution_policy: {
    pending_http: [202], terminal_http: 200, poll_interval_ms: 1, result_cardinality: 1,
    status_vocabulary: { succeeded: ['succeeded'], failure: ['failure'], running: ['in_progress'], queued: ['queued'] },
  },
}

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('submitImageByContract async image flow', () => {
  it('submits to async endpoint, polls, and returns URL when task succeeds', async () => {
    const calls: string[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input)
        calls.push(url)
        if (url === '/pg/contract/async-images') {
          return Response.json({ task_id: 'task_async_1', status: 'queued' }, { status: 202 })
        }
        if (url === '/pg/contract/async-images/task_async_1') {
          if (calls.filter((c) => c.endsWith('task_async_1')).length < 2) {
            return Response.json({ task_id: 'task_async_1', status: 'in_progress' })
          }
          return Response.json({ task_id: 'task_async_1', status: 'succeeded', data: [{ url: 'https://cdn.example.com/out.png' }] })
        }
        throw new Error('unexpected fetch ' + url)
      })
    )

    const result = await submitImageByContract({
      view: asyncContract,
      model: 'seedream-test',
      group: 'default',
      prompt: 'a mountain',
      n: 4, // must be clamped to 1 for async contracts
      files: [],
    })
    expect(result.error).toBeUndefined()
    expect(result.items).toEqual([{ url: 'https://cdn.example.com/out.png' }])
    expect(calls[0]).toBe('/pg/contract/async-images')
  })

  it('reports failure when async poll returns HTTP 200 with status=failure (does not spin forever)', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input)
        if (url === '/pg/contract/async-images') {
          return Response.json({ task_id: 'task_fail_1', status: 'queued' }, { status: 202 })
        }
        return Response.json({ task_id: 'task_fail_1', status: 'failure', fail_reason: 'Upstream rejected prompt' })
      })
    )

    const result = await submitImageByContract({
      view: asyncContract,
      model: 'seedream-test',
      group: 'default',
      prompt: 'bad prompt',
      files: [],
    })
    expect(result.items).toEqual([])
    expect(result.error).toBe('Upstream rejected prompt')
  })

  it('rejects reference images above contract max_items before sending any request', async () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    const smallRefContract: OperationContractSummary = {
      ...asyncContract,
      async: false,
      path: '/v1/images/generations',
      params: { ...asyncContract.params, image: { type: 'array', max_items: 1, required: false, source: 'facts' } },
    }
    const files = [new File(['a'], 'a.png'), new File(['b'], 'b.png')]
    const result = await submitImageByContract({
      view: smallRefContract,
      model: 'm',
      group: 'default',
      prompt: 'cat',
      files,
    })
    expect(result.error).toContain('at most 1 reference images')
    expect(fetchSpy).not.toHaveBeenCalled()
  })
})

describe('contract submit hardening', () => {
  it('routes model_selector=path contracts to dedicated Gemini route, never /sync', async () => {
    const { resolvePlaygroundRoute } = await import('../contract-form')
    const geminiView: OperationContractSummary = {
      ...asyncContract,
      operation: 'gemini.generate',
      path: '/v1beta/models/gemini-2.5-pro:generateContent',
      model_selector: 'path',
      async: false,
    }
    const r = resolvePlaygroundRoute(geminiView, true, 'gemini-2.5-pro')
    expect(r.endpoint).toBe('/pg/contract/gemini/gemini-2.5-pro/generateContent')
    expect(r.endpoint).not.toBe('/pg/contract/sync')
  })

  it('never sends size when contract omits size, and only forwards declared extra params', async () => {
    let sentBody: Record<string, unknown> | undefined
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        sentBody = JSON.parse(String(init?.body))
        return Response.json({ data: [{ url: 'https://cdn.example.com/x.png' }] }, { status: 200 })
      })
    )
    const noSizeView: OperationContractSummary = {
      ...asyncContract,
      async: false,
      path: '/v1/images/generations',
      params: {
        model: { type: 'string', required: true, source: 'template' },
        prompt: { type: 'string', required: true, source: 'template' },
        watermark: { type: 'boolean', required: false, source: 'override' },
      },
    }
    const res = await submitImageByContract({
      view: noSizeView,
      model: 'no-size-model',
      group: 'default',
      prompt: 'cat',
      size: '1024x1024', // must NOT be sent because size not declared
      extra: { watermark: true, undeclared_field: 'bad' },
      files: [],
    })
    expect(res.error).toBeUndefined()
    expect(sentBody).toBeDefined()
    expect(sentBody!.size).toBeUndefined()
    expect(sentBody!.watermark).toBe(true)
    expect(sentBody!.undeclared_field).toBeUndefined()
  })

  it('submits declared reference images for models whose ref param has semantic=ref_images (custom name)', async () => {
    let sentBody: Record<string, unknown> | undefined
    const { submitImageByContract: submitFn } = await import('../contract-submit')
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        sentBody = JSON.parse(String(init?.body))
        return Response.json({ data: [{ url: 'https://cdn.example.com/ref.png' }] }, { status: 200 })
      })
    )
    // jsdom FileReader works on File
    const view: OperationContractSummary = {
      ...asyncContract,
      async: false,
      path: '/v1/images/generations',
      params: {
        ...asyncContract.params,
        image: undefined as never,
        ref_images_custom: { type: 'array', item_type: 'string', semantic: 'ref_images', max_items: 2, required: false, source: 'facts' },
      },
    }
    delete view.params.image
    const f = new File(['hello'], 'a.png', { type: 'image/png' })
    const r = await submitFn({ view, model: 'm', group: 'default', prompt: 'cat', files: [f] })
    expect(r.error).toBeUndefined()
    expect(Array.isArray(sentBody?.ref_images_custom)).toBe(true)
    expect(sentBody?.image).toBeUndefined()
  })
})
