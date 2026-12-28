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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test, vi } from 'vitest'

import { probeChannelEndpoints, probeDraftChannelEndpoints } from '../../api'
import { AdvancedCustomEditorDialog } from '../dialogs/advanced-custom-editor-dialog'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    probeChannelEndpoints: vi.fn(),
    probeDraftChannelEndpoints: vi.fn(),
  }
})

const bearerAuth = {
  type: 'header',
  name: 'Authorization',
  value: 'Bearer {api_key}',
}

const chatOnlyConfig = JSON.stringify({
  advanced_routes: [
    {
      incoming_path: '/v1/chat/completions',
      upstream_path: '/v1/chat/completions',
      converter: 'none',
      auth: bearerAuth,
    },
  ],
})

const nativeChatProbe = {
  success: true,
  data: {
    model: 'deepseek-v4.1-flash-1214',
    endpoints: {
      chat: {
        state: 'native' as const,
        status_code: 400,
        detail: 'POST {} → 400 · endpoint exists: Model name not specified',
        detail_code: 'endpoint_exists',
        detail_snippet: 'Model name not specified',
      },
      responses: {
        state: 'missing' as const,
        status_code: 404,
        detail: 'POST {} → 404 · not found: Invalid URL (POST /v1/responses)',
        detail_code: 'not_found',
        detail_snippet: 'Invalid URL (POST /v1/responses)',
      },
      messages: {
        state: 'missing' as const,
        status_code: 404,
        detail: 'POST {} → 404 · not found: Invalid URL (POST /v1/messages)',
        detail_code: 'not_found',
        detail_snippet: 'Invalid URL (POST /v1/messages)',
      },
    },
  },
}

beforeEach(() => {
  vi.mocked(probeChannelEndpoints).mockReset()
  vi.mocked(probeDraftChannelEndpoints).mockReset()
})

test('probes a saved channel, fills missing routes, undoes and saves the routes', async () => {
  const user = userEvent.setup()
  const onSave = vi.fn()
  vi.mocked(probeChannelEndpoints).mockResolvedValue(nativeChatProbe)

  render(
    <AdvancedCustomEditorDialog
      open
      value={chatOnlyConfig}
      onOpenChange={vi.fn()}
      onSave={onSave}
      channelId={42}
      channelModels='deepseek-v4.1-flash-1214'
      baseUrl='https://ai.rainyun.com'
      apiKey='sk-channel-key'
    />
  )

  expect(
    screen.getByRole('checkbox', { name: 'Endpoint autofill' })
  ).toBeChecked()
  expect(screen.getAllByText('Convert to Chat')).toHaveLength(3)
  expect(screen.queryByText(/already includes an API path/)).toBeNull()

  await user.click(
    screen.getByRole('button', { name: /Probe upstream endpoints/ })
  )
  await waitFor(() =>
    expect(probeChannelEndpoints).toHaveBeenCalledWith(
      42,
      expect.objectContaining({
        base_url: 'https://ai.rainyun.com',
        key: 'sk-channel-key',
        model: 'deepseek-v4.1-flash-1214',
      })
    )
  )
  expect(probeDraftChannelEndpoints).not.toHaveBeenCalled()
  expect(
    await screen.findByText(
      'POST {} → 400 · endpoint exists: Model name not specified'
    )
  ).toBeVisible()
  // A completed probe keeps the button usable as "Probe again".
  expect(screen.getByRole('button', { name: /Probe again/ })).toBeEnabled()
  expect(
    screen.queryByRole('button', { name: /Probed/ })
  ).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: /Fill missing routes/ }))
  expect(
    screen.getByText('Filled 3 routes into the form; not saved yet.')
  ).toBeVisible()
  expect(screen.getAllByText('Filled')).toHaveLength(3)

  await user.click(screen.getByRole('button', { name: 'Undo' }))
  expect(
    screen.queryByText('Filled 3 routes into the form; not saved yet.')
  ).toBeNull()
  expect(
    screen.getByRole('button', { name: /Fill missing routes/ })
  ).toBeEnabled()

  await user.click(screen.getByRole('button', { name: /Fill missing routes/ }))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(onSave).toHaveBeenCalledTimes(1)
  const saved = JSON.parse(onSave.mock.calls[0][0] as string)
  expect(saved.advanced_routes).toEqual([
    {
      incoming_path: '/v1/chat/completions',
      upstream_path: '/v1/chat/completions',
      converter: 'none',
      auth: bearerAuth,
    },
    {
      incoming_path: '/v1/responses',
      upstream_path: '/v1/chat/completions',
      converter: 'openai_responses_to_openai_chat_completions',
      auth: bearerAuth,
    },
    {
      incoming_path: '/v1/messages',
      upstream_path: '/v1/chat/completions',
      converter: 'anthropic_messages_to_openai_chat_completions',
      auth: bearerAuth,
    },
    {
      incoming_path: '/v1beta/models/{model}:generateContent',
      upstream_path: '/v1/chat/completions',
      converter: 'gemini_generate_content_to_openai_chat_completions',
      auth: bearerAuth,
    },
  ])
})

test('re-probes with unsaved form edits and drops stale results when inputs change', async () => {
  const user = userEvent.setup()
  vi.mocked(probeChannelEndpoints).mockResolvedValue(nativeChatProbe)

  const baseProps = {
    open: true,
    value: chatOnlyConfig,
    onOpenChange: vi.fn(),
    onSave: vi.fn(),
    channelId: 42,
    channelModels: 'model-a,model-b',
  }
  const { rerender } = render(
    <AdvancedCustomEditorDialog
      {...baseProps}
      baseUrl='https://edited.example'
      apiKey='sk-typed'
      proxy='http://127.0.0.1:3128'
      headerOverride='{"X-Test":"1"}'
    />
  )

  await user.click(
    screen.getByRole('button', { name: /Probe upstream endpoints/ })
  )
  await waitFor(() =>
    expect(probeChannelEndpoints).toHaveBeenCalledWith(
      42,
      expect.objectContaining({
        base_url: 'https://edited.example',
        key: 'sk-typed',
        model: 'model-a',
        proxy: 'http://127.0.0.1:3128',
        header_override: '{"X-Test":"1"}',
        advanced_custom: {
          advanced_routes: [
            expect.objectContaining({
              incoming_path: '/v1/chat/completions',
            }),
          ],
        },
      })
    )
  )
  expect(
    await screen.findByText(
      'POST {} → 400 · endpoint exists: Model name not specified'
    )
  ).toBeVisible()

  // Re-probe from the completed state keeps sending the form values.
  await user.click(screen.getByRole('button', { name: /Probe again/ }))
  await waitFor(() => expect(probeChannelEndpoints).toHaveBeenCalledTimes(2))

  // Editing a probed input invalidates the previous verdict and asks to probe again.
  rerender(
    <AdvancedCustomEditorDialog
      {...baseProps}
      baseUrl='https://other.example'
      apiKey='sk-typed'
      proxy='http://127.0.0.1:3128'
      headerOverride='{"X-Test":"1"}'
    />
  )
  await waitFor(() =>
    expect(
      screen.queryByText(
        'POST {} → 400 · endpoint exists: Model name not specified'
      )
    ).toBeNull()
  )
  expect(
    screen.getByRole('button', { name: /Probe upstream endpoints/ })
  ).toBeEnabled()

  await user.click(
    screen.getByRole('button', { name: /Probe upstream endpoints/ })
  )
  await waitFor(() => expect(probeChannelEndpoints).toHaveBeenCalledTimes(3))
  expect(probeChannelEndpoints).toHaveBeenLastCalledWith(
    42,
    expect.objectContaining({ base_url: 'https://other.example' })
  )
})

test('probes a draft form and reports authentication failures without touching routes', async () => {
  const user = userEvent.setup()
  vi.mocked(probeDraftChannelEndpoints).mockResolvedValue({
    success: true,
    data: {
      model: 'deepseek-v4.1-flash-1214',
      endpoints: {
        chat: {
          state: 'auth_failed',
          status_code: 401,
          detail: 'POST {} → 401 · Invalid token',
        },
        responses: { state: 'skipped' },
        messages: { state: 'skipped' },
      },
    },
  })

  render(
    <AdvancedCustomEditorDialog
      open
      value={chatOnlyConfig}
      onOpenChange={vi.fn()}
      onSave={vi.fn()}
      channelModels='deepseek-v4.1-flash-1214'
      baseUrl='https://ai.rainyun.com'
      apiKey='sk-bad-key'
    />
  )

  await user.click(
    screen.getByRole('button', { name: /Probe upstream endpoints/ })
  )
  await waitFor(() =>
    expect(probeDraftChannelEndpoints).toHaveBeenCalledWith(
      expect.objectContaining({
        base_url: 'https://ai.rainyun.com',
        key: 'sk-bad-key',
        model: 'deepseek-v4.1-flash-1214',
      })
    )
  )
  expect(probeChannelEndpoints).not.toHaveBeenCalled()
  expect(
    await screen.findByText(
      'Authentication failed. Fix the channel key and probe again; no routes were changed.'
    )
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: /Fill missing routes/ })
  ).toBeDisabled()
})

test('warns when base_url already includes an API path suffix', () => {
  render(
    <AdvancedCustomEditorDialog
      open
      value={chatOnlyConfig}
      onOpenChange={vi.fn()}
      onSave={vi.fn()}
      channelModels='deepseek-v4.1-flash-1214'
      baseUrl='https://ai.rainyun.com/v1/chat'
      apiKey='sk-test'
    />
  )

  expect(
    screen.getByText(/base_url already includes an API path/)
  ).toBeVisible()
})

test('marks the discouraged messages-and-gemini conversions with a warning badge', () => {
  const messagesOnly = JSON.stringify({
    advanced_routes: [
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/messages',
        converter: 'none',
        auth: { type: 'header', name: 'x-api-key', value: '{api_key}' },
      },
    ],
  })
  const { unmount } = render(
    <AdvancedCustomEditorDialog
      open
      value={messagesOnly}
      onOpenChange={vi.fn()}
      onSave={vi.fn()}
      channelModels='claude-test'
      baseUrl='https://ai.example'
      apiKey='sk-test'
    />
  )
  expect(screen.getAllByText('discouraged')).toHaveLength(1)
  expect(
    screen.getByText('gemini_generate_content_to_claude_messages')
  ).toBeVisible()
  unmount()

  const geminiOnly = JSON.stringify({
    advanced_routes: [
      {
        incoming_path: '/v1beta/models/{model}:generateContent',
        upstream_path: '/v1beta/models/{model}:generateContent',
        converter: 'none',
        auth: { type: 'query', name: 'key', value: '{api_key}' },
      },
    ],
  })
  render(
    <AdvancedCustomEditorDialog
      open
      value={geminiOnly}
      onOpenChange={vi.fn()}
      onSave={vi.fn()}
      channelModels='gemini-2.5-flash'
      baseUrl='https://gemini.example'
      apiKey='sk-test'
    />
  )
  expect(screen.getAllByText('discouraged')).toHaveLength(1)
  expect(
    screen.getByText('claude_messages_to_gemini_generate_content')
  ).toBeVisible()
})
