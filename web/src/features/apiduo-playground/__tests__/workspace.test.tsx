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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { ApiduoPlayground } from '..'
import { clearPricingCache, loadPricing } from '../billing/pricing'
import { generateImages } from '../image/api'
import { filterModels } from '../lib/model-kind'
import { createVideoTask } from '../video/api'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/lib/api', () => ({
  api: { get },
  getFreshAuthHeaders: async () => ({}),
}))
vi.mock('../image/api', () => ({
  generateImages: vi.fn(),
  editImages: vi.fn(),
}))
vi.mock('../video/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../video/api')>()),
  createVideoTask: vi.fn(),
}))
vi.mock('../chat/chat-workspace', () => ({ ChatWorkspace: () => null }))
vi.mock('../components/request-drawer', () => ({ RequestDrawer: () => null }))

const groupModels = ['chat-model', 'flux-image', 'video-model']
const pricing = {
  data: {
    data: groupModels.map((model_name, i) => ({
      model_name,
      supported_endpoint_types: [
        ['openai'],
        ['image-generation'],
        ['openai-video'],
      ][i],
    })),
  },
}
const snapshot = {
  taskId: 'task-73',
  status: 'queued',
  progress: 0,
  url: '',
  error: '',
  requestId: '',
} as const
const fetchStatus = vi.fn<typeof fetch>()

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((finish) => {
    resolve = finish
  })
  return { promise, resolve }
}

function mockOptions(
  models = groupModels,
  prices: Promise<unknown> = Promise.resolve(pricing)
) {
  get.mockImplementation(async (url: string) => {
    if (url === '/api/pricing') return prices
    if (url === '/api/user/models') {
      return { data: { success: true, data: models } }
    }
    if (url === '/api/user/self/groups') {
      return { data: { success: true, data: { default: { ratio: 1 } } } }
    }
    throw new Error(`Unexpected request ${url}`)
  })
}
function openPage(
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
) {
  return render(
    <QueryClientProvider client={client}>
      <ApiduoPlayground />
    </QueryClientProvider>
  )
}
async function generate(prompt: string) {
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Generate' })).toBeEnabled()
  )
  fireEvent.change(screen.getByRole('textbox'), { target: { value: prompt } })
  fireEvent.click(screen.getByRole('button', { name: 'Generate' }))
}
function switchTo(name: string) {
  fireEvent.click(screen.getByRole('tab', { name }))
}
beforeEach(() => {
  localStorage.clear()
  clearPricingCache()
  mockOptions()
  vi.mocked(createVideoTask).mockResolvedValue({ snapshot })
  fetchStatus
    .mockReset()
    .mockImplementation(async () => Response.json(snapshot))
  vi.stubGlobal('fetch', fetchStatus)
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

async function advance(ms: number) {
  await act(() => vi.advanceTimersByTimeAsync(ms))
}

async function submitPolledVideo() {
  localStorage.setItem('apiduo_playground_mode', 'video')
  const submission = deferred<Awaited<ReturnType<typeof createVideoTask>>>()
  vi.mocked(createVideoTask).mockReturnValue(submission.promise)
  openPage()
  await generate('long video')
  await screen.findByText('long video')
  vi.useFakeTimers()
  await act(async () => submission.resolve({ snapshot }))
  await advance(1)
}

it.each([404, 410])(
  'marks an HTTP %i video as failed after one query',
  async (status) => {
    fetchStatus.mockImplementation(async () => new Response(null, { status }))
    await submitPolledVideo()
    await advance(2000)
    await advance(60_000)
    expect(fetchStatus).toHaveBeenCalledTimes(1)
    expect(screen.getByText('Failed')).toBeInTheDocument()
    expect(screen.getByText('Upstream task not found')).toBeInTheDocument()
    expect(screen.getByText('0/2')).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Retry' })
    ).not.toBeInTheDocument()
  }
)

it('backs off across mode changes, pauses after five HTTP 500s and retries the same video on demand', async () => {
  const attempts: number[] = []
  fetchStatus.mockImplementation(async () => {
    attempts.push(Date.now())
    return new Response(null, { status: 500 })
  })
  await submitPolledVideo()
  switchTo('Image')
  await advance(120_000)
  switchTo('Video')
  expect(fetchStatus).toHaveBeenCalledTimes(5)
  expect(attempts.slice(1).map((time, i) => time - attempts[i])).toEqual([
    2000, 4000, 8000, 16_000,
  ])
  expect(screen.getByText('Status checks paused')).toBeInTheDocument()
  expect(screen.getByText('0/2')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await advance(1)
  expect(screen.getByText('1/2')).toBeInTheDocument()
  await advance(2000)
  expect(fetchStatus).toHaveBeenCalledTimes(6)
  fetchStatus.mockImplementation(async () =>
    Response.json({ status: 'succeeded', url: '/finished.mp4' })
  )
  await advance(2000)
  await advance(60_000)
  expect(fetchStatus).toHaveBeenCalledTimes(7)
  expect(
    fetchStatus.mock.calls.every(
      ([url]) => url === '/pg/video/generations/task-73'
    )
  ).toBe(true)
  expect(screen.getByText('succeeded')).toBeInTheDocument()
  expect(createVideoTask).toHaveBeenCalledTimes(1)
})

it('resets the failure count and delay after a successful progress query', async () => {
  const offline = new TypeError('Failed to fetch')
  fetchStatus
    .mockRejectedValueOnce(offline)
    .mockRejectedValueOnce(offline)
    .mockRejectedValueOnce(offline)
    .mockResolvedValueOnce(Response.json({ status: 'running', progress: 50 }))
    .mockRejectedValueOnce(offline)
    .mockRejectedValueOnce(offline)
    .mockResolvedValueOnce(Response.json({ status: 'succeeded' }))
  await submitPolledVideo()
  await advance(16_000)
  expect(screen.getByText('50%')).toBeInTheDocument()
  await advance(8000)
  await advance(1)
  expect(fetchStatus).toHaveBeenCalledTimes(7)
  expect(screen.getByText('succeeded')).toBeInTheDocument()
})

it('makes a paused task wait for a free slot before resuming', async () => {
  fetchStatus.mockImplementation(
    async () => new Response(null, { status: 500 })
  )
  await submitPolledVideo()
  await advance(60_000)
  const retry = screen.getByRole('button', { name: 'Retry' })
  for (const taskId of ['second', 'third']) {
    vi.mocked(createVideoTask).mockResolvedValueOnce({
      snapshot: { ...snapshot, taskId },
    })
    fireEvent.change(screen.getByRole('textbox'), { target: { value: taskId } })
    fireEvent.click(screen.getByRole('button', { name: 'Generate' }))
    await advance(1)
  }
  expect(screen.getByText('2/2')).toBeInTheDocument()
  expect(retry).toBeDisabled()
  fetchStatus.mockImplementation(async (url) =>
    Response.json({
      status: url === '/pg/video/generations/second' ? 'succeeded' : 'running',
    })
  )
  await advance(2100)
  expect(screen.getByText('1/2')).toBeInTheDocument()
  expect(retry).toBeEnabled()
})

it('retains the image result and video task across mode changes', async () => {
  localStorage.setItem('apiduo_playground_mode', 'image')
  const image = deferred<Awaited<ReturnType<typeof generateImages>>>()
  vi.mocked(generateImages).mockReturnValue(image.promise)
  openPage()
  await generate('sunrise image')
  switchTo('Video')
  await generate('sunrise video')
  await act(async () =>
    image.resolve({ items: [{ url: '/sunrise.png' }], requestId: '' })
  )
  switchTo('Image')
  expect(await screen.findByAltText('sunrise image')).toHaveAttribute(
    'src',
    '/sunrise.png'
  )
  switchTo('Video')
  expect(screen.getByText('sunrise video')).toBeInTheDocument()
})

it('resumes polling a pending video after leaving the page and stops at its terminal status', async () => {
  localStorage.setItem('apiduo_playground_mode', 'video')
  const client = new QueryClient()
  const submission = deferred<Awaited<ReturnType<typeof createVideoTask>>>()
  vi.mocked(createVideoTask).mockReturnValue(submission.promise)
  const page = openPage(client)
  await generate('long video')
  await screen.findByText('long video')
  page.unmount()
  await act(async () => submission.resolve({ snapshot }))
  vi.useFakeTimers()
  await vi.advanceTimersByTimeAsync(11 * 60_000)
  fetchStatus.mockImplementation(async () =>
    Response.json({ status: 'succeeded', url: '/finished.mp4' })
  )
  openPage(client)
  switchTo('Image')
  expect(screen.getByRole('tab', { name: 'Image' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2100)
  })
  expect(fetchStatus).toHaveBeenCalledWith(
    '/pg/video/generations/task-73',
    expect.objectContaining({ method: 'GET' })
  )
  await act(async () => {
    await vi.advanceTimersByTimeAsync(6000)
  })
  expect(fetchStatus).toHaveBeenCalledTimes(1)
  switchTo('Video')
  expect(screen.getByText('succeeded')).toBeInTheDocument()
})

it('keeps a cleared image result out of history when its request finishes later', async () => {
  localStorage.setItem('apiduo_playground_mode', 'image')
  const image = deferred<Awaited<ReturnType<typeof generateImages>>>()
  vi.mocked(generateImages).mockReturnValue(image.promise)
  openPage()
  await generate('discarded image')
  const clear = screen.getByRole('button', { name: 'Clear results' })
  await waitFor(() => expect(clear).toBeEnabled())
  fireEvent.click(clear)
  switchTo('Video')
  await act(async () =>
    image.resolve({ items: [{ url: '/discarded.png' }], requestId: '' })
  )
  switchTo('Image')
  expect(screen.getByRole('button', { name: 'Clear results' })).toBeDisabled()
  expect(screen.queryByAltText('discarded image')).not.toBeInTheDocument()
})

it('returns no video models for a loaded group with only chat models', async () => {
  const prices = await loadPricing()
  expect(
    filterModels([{ value: 'chat-model', label: 'Chat' }], prices, 'video')
  ).toEqual([])
})

it('blocks video submission while pricing loads and when the group has zero video models', async () => {
  const prices = deferred<typeof pricing>()
  mockOptions(['chat-model'], prices.promise)
  localStorage.setItem('apiduo_playground_mode', 'video')
  openPage()
  expect(await screen.findByText('Loading...')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Generate' })).toBeDisabled()
  expect(screen.queryByText('chat-model')).not.toBeInTheDocument()
  await act(async () => prices.resolve(pricing))
  expect(
    await screen.findByText('No video models are available in this group.')
  ).toBeVisible()
  const send = screen.getByRole('button', { name: 'Generate' })
  fireEvent.change(screen.getByRole('textbox'), {
    target: { value: 'Unavailable' },
  })
  expect(send).toBeDisabled()
  fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Enter' })
  expect(createVideoTask).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Model' }))
  expect(screen.getByRole('tab', { name: /^Video\s*0$/ })).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Billing group' })).toBeEnabled()
})
