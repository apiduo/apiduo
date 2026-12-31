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
import type { OperationContractSummary } from '@/lib/operation-contracts'

import { getJson } from './request'
import {
  classifyTaskPhase,
  extractArtifactUrls,
  extractTaskId,
  resolvePlaygroundRoute,
  resolveVideoContractParams,
} from './contract-form'

export interface ContractImageItem {
  url: string
  revisedPrompt?: string
}

export interface ContractImageResult {
  items: ContractImageItem[]
  requestId: string
  error?: string
  taskId?: string
}

function fileToDataUrl(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result ?? ''))
    reader.onerror = () => reject(reader.error ?? new Error('read failed'))
    reader.readAsDataURL(file)
  })
}

export interface SubmitImageByContractInput {
  view: OperationContractSummary
  model: string
  group: string
  prompt: string
  n?: number
  size?: string
  quality?: string
  files: File[]
  extra?: Record<string, unknown>
  /** Max wait budget for async image polling (ms), default 180s. */
  timeoutMs?: number
  signal?: AbortSignal
}

/**
 * Contract-driven image execution:
 * - async=false: POST contract path via /pg/contract/sync (sync JSON, direct return or b64_json).
 * - async=true:  POST /pg/contract/async-images, extract task_id, poll /pg/contract/async-images/:id
 *                using contract execution_policy.status_vocabulary; HTTP 200 + status=failure is
 *                treated as a failed task, NOT "still spinning" and NOT a fake success.
 * - Reference images: sent inline in JSON `image` field (data URLs), per contract params.image
 *   (never forced onto /pg/images/edits multipart unless model has a dedicated images.edit contract).
 */
export async function submitImageByContract(
  input: SubmitImageByContractInput
): Promise<ContractImageResult> {
  const { view } = input
  const route = resolvePlaygroundRoute(view, true, input.model)
  const params = view.params || {}
  const body: Record<string, unknown> = {}

  const semanticKey = (sem: string, fallback: string): string | undefined => {
    for (const [k, v] of Object.entries(params)) {
      if (v.semantic === sem) return k
    }
    return params[fallback] ? fallback : undefined
  }

  if ((view.model_selector ?? 'body') === 'body') {
    body.model = input.model
  } else if (view.model_selector === 'path') {
    body.model = input.model // Gemini handler checks body model == URL model when present (safe consistency)
  }
  // Playground group is consumed by session/Distribute middleware and stripped before upstream.
  if (input.group) body.group = input.group

  // Merge user-supplied custom fields ONLY when declared by the contract (never leak arbitrary keys upstream).
  if (input.extra) {
    for (const [k, v] of Object.entries(input.extra)) {
      if (params[k] && k !== 'model' && k !== 'group') body[k] = v
    }
  }

  const promptKey = semanticKey('prompt', 'prompt') ?? (params.input ? 'input' : undefined)
  if (promptKey && input.prompt) {
    body[promptKey] = input.prompt
  }
  if (params.n && input.n !== undefined) {
    const nKey = semanticKey('n', 'n') ?? 'n'
    body[nKey] = view.async ? 1 : input.n
  }
  if (params.size && input.size) {
    const sizeKey = semanticKey('size', 'size') ?? 'size'
    body[sizeKey] = input.size
  }
  if (params.quality && input.quality) {
    const qualityKey = semanticKey('quality', 'quality') ?? 'quality'
    body[qualityKey] = input.quality
  }

  // Reference images: find the contract param with semantic === 'ref_images' or name 'image'.
  const imageParamKey = semanticKey('ref_images', 'image') ?? (params.image ? 'image' : undefined)
  const imageParam = imageParamKey ? params[imageParamKey] : undefined
  if (input.files.length > 0) {
    if (!imageParam || !imageParamKey) {
      return {
        items: [],
        requestId: '',
        error: 'This model contract does not declare reference image (image) support.',
      }
    }
    if (imageParam.max_items !== undefined && input.files.length > imageParam.max_items) {
      return {
        items: [],
        requestId: '',
        error: `This model accepts at most ${imageParam.max_items} reference images (got ${input.files.length}).`,
      }
    }
    const encoded = await Promise.all(input.files.map((f) => fileToDataUrl(f)))
    if (imageParam.type === 'string') {
      body[imageParamKey] = encoded[0]
    } else {
      body[imageParamKey] = encoded
    }
  }

  // response_format: send 'url' when allowed by enum (never override a stricter contract enum like b64_json).
  const rf = params.response_format
  if (rf && (!rf.enum || rf.enum.includes('url'))) {
    body.response_format = 'url'
  }

  if (!view.async) {
    const { data, requestId, error } = await postWithHeaders<Record<string, unknown>>(
      route.endpoint,
      body,
      route.headers
    )
    if (error || !data) {
      return { items: [], requestId, error: error ?? 'Request failed' }
    }
    const urls = extractArtifactUrls(data)
    return {
      items: urls.map((url) => ({ url })),
      requestId,
      error: urls.length === 0 ? extractErrorMessage(data) ?? 'Upstream returned no image' : undefined,
    }
  }

  // Async submit.
  const submitRes = await postWithHeaders<Record<string, unknown>>(
    route.endpoint,
    body,
    route.headers
  )
  if (submitRes.error || !submitRes.data) {
    return {
      items: [],
      requestId: submitRes.requestId,
      error: submitRes.error ?? 'Async image submission failed',
    }
  }
  // Immediate failure even on HTTP 200/202 (some pipelines emit status=failure).
  const immediate = classifyTaskPhase(submitRes.data, view)
  if (immediate.phase === 'failure' || immediate.phase === 'cancelled' || immediate.phase === 'expired') {
    return {
      items: [],
      requestId: submitRes.requestId,
      error: extractErrorMessage(submitRes.data) ?? `Task ${immediate.phase}`,
    }
  }

  const taskId = extractTaskId(submitRes.data, view)
  if (!taskId) {
    // Some channels return inline images directly.
    const urls = extractArtifactUrls(submitRes.data)
    if (urls.length > 0) return { items: urls.map((url) => ({ url })), requestId: submitRes.requestId }
    return { items: [], requestId: submitRes.requestId, error: 'Async task response did not include a task_id.' }
  }

  const pollFn = route.pollEndpoint
  if (!pollFn) {
    return { items: [], requestId: submitRes.requestId, error: 'Missing poll endpoint for async task.' }
  }

  const deadline = Date.now() + (input.timeoutMs ?? 180_000)
  const intervalMs = Math.max(1000, view.execution_policy?.poll_interval_ms ?? 2000)
  let lastRequestId = submitRes.requestId

  while (Date.now() < deadline) {
    if (input.signal?.aborted) {
      return { items: [], requestId: lastRequestId, taskId, error: 'Cancelled' }
    }
    await sleep(intervalMs, input.signal)
    const res = await getJson<Record<string, unknown>>(pollFn(taskId))
    lastRequestId = res.requestId || lastRequestId
    if (res.status === 404 || res.status === 410) {
      return { items: [], requestId: lastRequestId, taskId, error: 'Task not found' }
    }
    if (res.error || !res.data) {
      // Transient poll error: keep polling until deadline.
      continue
    }
    const { phase, terminal } = classifyTaskPhase(res.data, view)
    const urls = extractArtifactUrls(res.data)
    if (phase === 'succeeded' || (urls.length > 0 && phase === 'unknown')) {
      if (urls.length === 0) {
        // 200 with succeeded status but zero URLs: terminal failure rather than infinite spin.
        return {
          items: [],
          requestId: lastRequestId,
          taskId,
          error: extractErrorMessage(res.data) ?? 'Task succeeded without deliverable image URL',
        }
      }
      return { items: urls.map((url) => ({ url })), requestId: lastRequestId, taskId }
    }
    if (terminal) {
      return {
        items: [],
        requestId: lastRequestId,
        taskId,
        error: extractErrorMessage(res.data) ?? `Task ended with status: ${phase}`,
      }
    }
  }
  return {
    items: [],
    requestId: lastRequestId,
    taskId,
    error: 'Async image task timed out while polling; check Task Logs for final status.',
  }
}

export interface ContractVideoResult {
  taskId: string
  status: 'queued' | 'running' | 'succeeded' | 'failed'
  progress: number
  url: string
  error?: string
  requestId: string
  /** Carry which poll route to use (ark vs legacy). */
  pollKind?: 'contract-ark' | 'legacy-video'
}

/**
 * Submit a video generation using the model's contract route (Ark tasks) when declared;
 * otherwise fall back to legacy /pg/video/generations.
 */
export async function submitVideoByContract(input: {
  view?: OperationContractSummary
  model: string
  group: string
  prompt: string
  duration?: number
  resolution?: string
  ratio?: string
  firstFrame?: string
  lastFrame?: string
}): Promise<ContractVideoResult> {
  const content: Array<Record<string, unknown>> = [{ type: 'text', text: input.prompt }]
  if (input.firstFrame) {
    content.push({ type: 'image_url', image_url: { url: input.firstFrame }, role: 'first_frame' })
  }
  if (input.lastFrame) {
    content.push({ type: 'image_url', image_url: { url: input.lastFrame }, role: 'last_frame' })
  }

  if (!input.view) {
    const { createVideoTask } = await import('../video/api')
    const legacy = await createVideoTask({
      model: input.model,
      group: input.group,
      prompt: input.prompt,
      duration: input.duration ?? 6,
      resolution: input.resolution ?? '1280x720',
      firstFrame: input.firstFrame,
      lastFrame: input.lastFrame,
    })
    if (legacy.error || !legacy.snapshot) {
      return {
        taskId: '', status: 'failed', progress: 0, url: '',
        error: legacy.error ?? 'Request failed', requestId: '', pollKind: 'legacy-video',
      }
    }
    return {
      taskId: legacy.snapshot.taskId,
      status: mapLegacyVideoStatus(legacy.snapshot.status),
      progress: legacy.snapshot.progress,
      url: legacy.snapshot.url,
      error: legacy.snapshot.error || undefined,
      requestId: legacy.snapshot.requestId,
      pollKind: 'legacy-video',
    }
  }

  const view = input.view
  const params = view.params || {}
  const aligned = resolveVideoContractParams(view, {
    duration: input.duration ?? 5,
    resolution: input.resolution,
    ratio: input.ratio,
  })
  const body: Record<string, unknown> = {}
  if ((view.model_selector ?? 'body') === 'body') body.model = input.model
  if (input.group) body.group = input.group
  if (params.content || view.required?.includes('content')) {
    body.content = content
  } else if (params.prompt) {
    body.prompt = input.prompt
  }
  if (params.duration) {
    body.duration = aligned.duration
  }
  if (aligned.resolution && params.resolution) {
    body.resolution = aligned.resolution
  }
  if (aligned.ratio && params.ratio) {
    body.ratio = aligned.ratio
  }

  const route = resolvePlaygroundRoute(view, true)
  const res = await postWithHeaders<Record<string, unknown>>(route.endpoint, body, route.headers)
  if (res.error || !res.data) {
    return {
      taskId: '', status: 'failed', progress: 0, url: '',
      error: res.error ?? 'Video submission failed', requestId: res.requestId,
      pollKind: 'contract-ark',
    }
  }
  const taskId = extractTaskId(res.data, view)
  const { phase } = classifyTaskPhase(res.data, view)
  const urls = extractArtifactUrls(res.data)
  return {
    taskId,
    status: phaseToLegacyStatus(phase),
    progress: phase === 'succeeded' ? 100 : 0,
    url: urls[0] ?? '',
    error: phase === 'failure' ? extractErrorMessage(res.data) : undefined,
    requestId: res.requestId,
    pollKind: 'contract-ark',
  }
}

export async function fetchVideoTaskByContract(
  taskId: string,
  view?: OperationContractSummary,
  pollKind: 'contract-ark' | 'legacy-video' = 'contract-ark'
): Promise<ContractVideoResult> {
  if (pollKind === 'legacy-video' || !view) {
    const { fetchVideoTask } = await import('../video/api')
    const result = await fetchVideoTask(taskId)
    if (result.kind === 'not-found') {
      return {
        taskId, status: 'failed', progress: 0, url: '',
        error: 'Task not found', requestId: '', pollKind: 'legacy-video',
      }
    }
    if (result.kind !== 'success') {
      return {
        taskId, status: 'running', progress: 0, url: '',
        error: '', requestId: '', pollKind: 'legacy-video',
      }
    }
    return {
      taskId: result.snapshot.taskId,
      status: mapLegacyVideoStatus(result.snapshot.status),
      progress: result.snapshot.progress,
      url: result.snapshot.url,
      error: result.snapshot.error || undefined,
      requestId: result.snapshot.requestId,
      pollKind: 'legacy-video',
    }
  }

  const route = resolvePlaygroundRoute(view, true)
  const url = route.pollEndpoint
    ? route.pollEndpoint(taskId)
    : `/pg/contract/ark-tasks/${encodeURIComponent(taskId)}`
  const res = await getJson<Record<string, unknown>>(url)
  if (res.status === 404 || res.status === 410) {
    return {
      taskId, status: 'failed', progress: 0, url: '',
      error: 'Task not found', requestId: res.requestId, pollKind: 'contract-ark',
    }
  }
  if (res.error || !res.data) {
    return {
      taskId, status: 'running', progress: 0, url: '',
      requestId: res.requestId, pollKind: 'contract-ark',
    }
  }
  const { phase } = classifyTaskPhase(res.data, view)
  const urls = extractArtifactUrls(res.data)
  return {
    taskId,
    status: phaseToLegacyStatus(phase),
    progress: phase === 'succeeded' ? 100 : phase === 'running' ? 50 : 10,
    url: urls[0] ?? '',
    error: phase === 'failure' || phase === 'cancelled' || phase === 'expired'
      ? extractErrorMessage(res.data) ?? `Task ${phase}`
      : undefined,
    requestId: res.requestId,
    pollKind: 'contract-ark',
  }
}

async function postWithHeaders<T>(
  path: string,
  body: unknown,
  extraHeaders: Record<string, string>
): Promise<{ data: T | null; requestId: string; error?: string; status: number }> {
  const { getFreshAuthHeaders } = await import('@/lib/api')
  let headers: Record<string, string>
  try {
    headers = await getFreshAuthHeaders()
  } catch (error) {
    return {
      data: null, requestId: '', status: 0,
      error: error instanceof Error ? error.message : 'Request failed',
    }
  }
  const response = await fetch(path, {
    method: 'POST',
    headers: { ...headers, 'Content-Type': 'application/json', ...extraHeaders },
    credentials: 'include',
    body: JSON.stringify(body),
  })
  const { readRequestId } = await import('../billing/usage')
  const requestId = readRequestId(response.headers)
  if (!response.ok) {
    const text = await response.text()
    let msg = `HTTP ${response.status}`
    try {
      const parsed = JSON.parse(text) as Record<string, unknown>
      const errObj = parsed.error
      if (errObj && typeof errObj === 'object' && typeof (errObj as Record<string, unknown>).message === 'string') {
        msg = (errObj as Record<string, unknown>).message as string
      } else if (typeof parsed.message === 'string') {
        msg = parsed.message
      }
    } catch {
      if (text) msg = text.slice(0, 300)
    }
    return { data: null, requestId, status: response.status, error: msg }
  }
  try {
    return { data: (await response.json()) as T, requestId, status: response.status }
  } catch {
    return { data: null, requestId, status: response.status, error: 'Invalid JSON response' }
  }
}

function extractErrorMessage(data: unknown): string | undefined {
  if (!data || typeof data !== 'object') return undefined
  const rec = data as Record<string, unknown>
  const err = rec.error
  if (typeof err === 'string' && err) return err
  if (err && typeof err === 'object' && typeof (err as Record<string, unknown>).message === 'string') {
    return (err as Record<string, unknown>).message as string
  }
  if (typeof rec.fail_reason === 'string' && rec.fail_reason) return rec.fail_reason
  if (typeof rec.message === 'string' && rec.message) return rec.message
  return undefined
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const timer = setTimeout(done, ms)
    function done() {
      clearTimeout(timer)
      resolve()
    }
    signal?.addEventListener('abort', done, { once: true })
  })
}

function phaseToLegacyStatus(phase: string): 'queued' | 'running' | 'succeeded' | 'failed' {
  switch (phase) {
    case 'succeeded':
      return 'succeeded'
    case 'running':
      return 'running'
    case 'queued':
      return 'queued'
    default:
      return 'failed'
  }
}

function mapLegacyVideoStatus(status: 'queued' | 'running' | 'succeeded' | 'failed'): 'queued' | 'running' | 'succeeded' | 'failed' {
  return status
}
