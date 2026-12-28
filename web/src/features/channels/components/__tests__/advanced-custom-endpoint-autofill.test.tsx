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
        detail: 'POST {} → 400 · Model name not specified',
      },
      responses: {
        state: 'missing' as const,
        status_code: 404,
        detail: 'POST {} → 404 · Invalid URL (POST /v1/responses)',
      },
      messages: {
        state: 'missing' as const,
        status_code: 404,
        detail: 'POST {} → 404 · Invalid URL (POST /v1/messages)',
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
  expect(screen.getAllByText('Convert to Chat')).toHaveLength(2)
  expect(screen.queryByText(/already includes an API path/)).toBeNull()

  await user.click(
    screen.getByRole('button', { name: /Probe upstream endpoints/ })
  )
  await waitFor(() =>
    expect(probeChannelEndpoints).toHaveBeenCalledWith(42, {
      model: 'deepseek-v4.1-flash-1214',
    })
  )
  expect(probeDraftChannelEndpoints).not.toHaveBeenCalled()
  expect(
    await screen.findByText('POST {} → 400 · Model name not specified')
  ).toBeVisible()
  expect(screen.getByRole('button', { name: /Probed/ })).toBeDisabled()

  await user.click(screen.getByRole('button', { name: /Fill missing routes/ }))
  expect(
    screen.getByText('Filled 2 routes into the form; not saved yet.')
  ).toBeVisible()
  expect(screen.getAllByText('Filled')).toHaveLength(2)

  await user.click(screen.getByRole('button', { name: 'Undo' }))
  expect(
    screen.queryByText('Filled 2 routes into the form; not saved yet.')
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
  ])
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
    expect(probeDraftChannelEndpoints).toHaveBeenCalledWith({
      base_url: 'https://ai.rainyun.com',
      key: 'sk-bad-key',
      model: 'deepseek-v4.1-flash-1214',
    })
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
