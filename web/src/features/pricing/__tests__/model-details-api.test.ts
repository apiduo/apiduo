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
import {
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createElement } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import type { OperationContractSummary } from '@/lib/operation-contracts'

import { ModelDetailsApi } from '../components/model-details-api'
import {
  modelDetailsSearchSchema,
  pricingSearchSchema,
} from '../lib/search-params'

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: null }),
}))

const chat: OperationContractSummary = {
  operation: 'chat.completions',
  template_id: 'chat.completions@1',
  title: 'Chat completion',
  path: '/v1/chat/completions',
  method: 'POST',
  endpoint_type: 'openai',
  source: 'template',
  evidence: 'inferred',
  async: false,
  params: {
    model: { type: 'string', required: true, source: 'template' },
    messages: {
      type: 'array',
      item_type: 'object',
      required: true,
      source: 'template',
    },
    stream: { type: 'boolean', required: false, source: 'template' },
  },
  required: ['model', 'messages'],
  example: { model: 'demo', messages: [{ role: 'user', content: 'Hello' }] },
}
const messages: OperationContractSummary = {
  ...chat,
  operation: 'messages.create',
  template_id: 'messages.create@1',
  title: 'Claude Messages',
  endpoint_type: 'anthropic',
  path: '/v1/messages',
  evidence: 'declared',
  params: {
    ...chat.params,
    max_tokens: {
      type: 'integer',
      required: true,
      source: 'override',
      max: 8192,
    },
  },
  required: [...chat.required, 'max_tokens'],
  example: { ...chat.example, max_tokens: 128 },
}
const gemini: OperationContractSummary = {
  ...chat,
  operation: 'gemini.generate',
  template_id: 'gemini.generate@1',
  title: 'Generate content',
  endpoint_type: 'gemini',
  path: '/v1beta/models/demo:generateContent',
  model_selector: 'path',
  stream_operation: {
    method: 'POST',
    path: '/v1beta/models/demo:streamGenerateContent?alt=sse',
  },
  params: {
    contents: {
      type: 'array',
      item_type: 'object',
      required: true,
      source: 'template',
    },
  },
  required: ['contents'],
  example: { contents: [{ parts: [{ text: 'Hello' }] }] },
}

const original = window.location.href
afterEach(() => window.history.replaceState(null, '', original))

function show(
  contracts?: OperationContractSummary[],
  operation = 'chat.completions',
  inDrawer = false
) {
  const user = userEvent.setup()
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  window.history.replaceState(
    null,
    '',
    inDrawer
      ? '/pricing?vendor=abc'
      : `/pricing/demo?tab=api&operation=${operation}&vendor=abc`
  )
  const root = createRootRoute()
  const route = createRoute({
    getParentRoute: () => root,
    path: '/pricing/$modelId',
    validateSearch: modelDetailsSearchSchema,
    component: () =>
      createElement(ModelDetailsApi, {
        model: {
          model_name: 'demo',
          quota_type: 0,
          model_ratio: 1,
          completion_ratio: 1,
          enable_groups: ['default'],
          supported_endpoint_types: ['openai'],
          operation_contracts: contracts,
        },
        endpointMap: { openai: { path: '/fallback' } },
      }),
  })
  const list = createRoute({
    getParentRoute: () => root,
    path: '/pricing',
    validateSearch: pricingSearchSchema,
    component: route.options.component,
  })
  const router = createRouter({ routeTree: root.addChildren([route, list]) })
  const view = render(createElement(RouterProvider, { router }))
  return {
    user,
    close: () => {
      view.unmount()
      router.history.destroy()
    },
  }
}

it('opens a standalone operation link from the drawer with the selected language and filters', async () => {
  const { user, close } = show([chat, messages], undefined, true)
  try {
    await user.click(await screen.findByRole('tab', { name: 'TypeScript' }))
    expect(window.location.pathname).toBe('/pricing')
    await user.click(screen.getByRole('tab', { name: 'Messages' }))
    expect(await screen.findByText('/v1/messages')).toBeVisible()
    expect(window.location.pathname).toBe('/pricing/demo')
    expect(window.location.search).toContain('vendor=abc')
    expect(screen.getByRole('tab', { name: 'TypeScript' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
  } finally {
    close()
  }
})

it('keeps authentication and rate limits but never invents a request for a legacy model', async () => {
  const { close } = show()
  try {
    expect(
      await screen.findByText('The endpoint has not been confirmed.')
    ).toBeVisible()
    expect(
      screen.getByText('This model has no declared request parameters yet.')
    ).toBeVisible()
    expect(screen.getByText('No example is available to copy.')).toBeVisible()
    expect(
      screen.getByRole('heading', { name: 'Authentication' })
    ).toBeVisible()
    expect(screen.getByRole('heading', { name: 'Rate limits' })).toBeVisible()
    expect(screen.getByText(/group and token policy/i)).toBeVisible()
    expect(screen.queryByRole('table')).toBeNull()
    expect(screen.queryByText('/fallback')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Copy code' })).toBeNull()
  } finally {
    close()
  }
})

it('keeps language, filters and share URL synchronized with the selected operation and stream', async () => {
  const { user, close } = show([chat, messages, gemini])
  try {
    expect(await screen.findByRole('tab', { name: 'Chat' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    const copy = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined)
    await user.click(screen.getByRole('tab', { name: 'Python' }))
    await user.click(screen.getByRole('tab', { name: 'Messages' }))
    expect(await screen.findByText('/v1/messages')).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Python' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    expect(
      within(
        screen.getByRole('table', { name: 'Required parameters' })
      ).getByText('max_tokens')
    ).toBeVisible()
    expect(screen.getByText('Declared')).toBeVisible()
    expect(window.location.search).toContain('operation=messages.create')
    await user.click(
      screen.getByRole('button', { name: 'Copy operation link' })
    )
    const url = new URL(copy.mock.calls.at(-1)?.[0] ?? '')
    expect(url.searchParams.get('operation')).toBe('messages.create')
    expect(url.searchParams.get('tab')).toBe('api')
    expect(url.searchParams.get('vendor')).toBe('abc')
    await user.click(screen.getByRole('switch'))
    await user.click(screen.getByRole('button', { name: 'Copy code' }))
    const code = copy.mock.calls.at(-1)?.[0] ?? ''
    expect(code).toContain('x-api-key')
    expect(code).toContain('"stream": true')
    expect(code).toContain('"max_tokens": 128')
    await user.click(screen.getByRole('tab', { name: 'Gemini' }))
    expect(
      await screen.findByText('The model name is in the URL.')
    ).toBeVisible()
    expect(screen.queryByText('max_tokens')).toBeNull()
    expect(screen.getByRole('switch')).not.toBeChecked()
    await user.click(screen.getByRole('switch'))
    expect(screen.getByText(gemini.stream_operation?.path ?? '')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Copy code' }))
    const stream = copy.mock.calls.at(-1)?.[0] ?? ''
    expect(stream).toContain(gemini.stream_operation?.path ?? '')
    expect(stream).toContain('x-goog-api-key')
    expect(stream).not.toMatch(/"model"|"stream"/)
  } finally {
    close()
  }
})

it('falls back to the first published operation and shows async submission and polling paths', async () => {
  const path = '/async/v1/images/generations'
  const poll = '/async/v1/images/generations/{id}'
  const { close } = show(
    [
      {
        ...chat,
        operation: 'images.generate',
        async: true,
        path,
        async_operation: {
          method: 'POST',
          path,
          poll: { method: 'GET', path: poll },
        },
        params: {
          prompt: { type: 'string', required: true, source: 'template' },
        },
        required: ['prompt'],
        example: { prompt: 'Koi' },
      },
    ],
    'unavailable'
  )
  try {
    expect(await screen.findByText(path)).toBeVisible()
    expect(screen.getByText(`GET ${poll}`)).toBeVisible()
    expect(screen.queryByRole('switch')).toBeNull()
    await waitFor(() =>
      expect(window.location.search).toContain('operation=images.generate')
    )
  } finally {
    close()
  }
})

it('does not allow copying an unresolved model placeholder', async () => {
  const { close } = show(
    [{ ...gemini, path: '/models/{model}:generateContent' }],
    gemini.operation
  )
  try {
    expect(
      await screen.findByRole('button', { name: 'Copy path' })
    ).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Copy code' })).toBeNull()
  } finally {
    close()
  }
})

it('parses an operation as tolerant text', () => {
  expect(modelDetailsSearchSchema.parse({ operation: 1 }).operation).toBe('1')
  expect(
    modelDetailsSearchSchema.parse({ operation: ['a'] }).operation
  ).toBeUndefined()
})
