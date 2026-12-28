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

import type { AdvancedCustomRoute } from '@/features/channels/types'

import {
  AUTOFILL_ENDPOINT_PATHS,
  baseUrlHasApiPathSuffix,
  buildAutofillPlan,
  deriveNativeEndpoints,
  endpointKeyFromUpstreamPath,
  findProbeAuthFailure,
  type AutofillEndpointKey,
  type AutofillProbeData,
} from '../advanced-custom-autofill'

type ProbeEndpointResult = NonNullable<
  NonNullable<AutofillProbeData['endpoints']>[AutofillEndpointKey]
>

const chatRoute: AdvancedCustomRoute = {
  incoming_path: '/v1/chat/completions',
  upstream_path: '/v1/chat/completions',
  converter: 'none',
}

const responsesRoute: AdvancedCustomRoute = {
  incoming_path: '/v1/responses',
  upstream_path: '/v1/responses',
  converter: 'none',
}

const messagesRoute: AdvancedCustomRoute = {
  incoming_path: '/v1/messages',
  upstream_path: '/v1/messages',
  converter: 'none',
}

const probe = (
  states: Partial<Record<AutofillEndpointKey, ProbeEndpointResult>>
): AutofillProbeData => ({ endpoints: states })

describe('endpointKeyFromUpstreamPath', () => {
  it('matches the standard and prefixed upstream paths', () => {
    expect(endpointKeyFromUpstreamPath('/v1/chat/completions')).toBe('chat')
    expect(endpointKeyFromUpstreamPath('/api/v3/chat/completions/')).toBe(
      'chat'
    )
    expect(endpointKeyFromUpstreamPath('/v1/responses')).toBe('responses')
    expect(endpointKeyFromUpstreamPath('/openai/v1/responses')).toBe(
      'responses'
    )
    expect(endpointKeyFromUpstreamPath('/v1/messages')).toBe('messages')
    expect(endpointKeyFromUpstreamPath('/anthropic/v1/messages')).toBe(
      'messages'
    )
  })

  it('ignores non-text endpoints', () => {
    expect(endpointKeyFromUpstreamPath('/v1/responses/compact')).toBeNull()
    expect(
      endpointKeyFromUpstreamPath('/v1beta/models/{model}:generateContent')
    ).toBeNull()
    expect(endpointKeyFromUpstreamPath('/v1/embeddings')).toBeNull()
    expect(endpointKeyFromUpstreamPath('')).toBeNull()
  })
})

describe('deriveNativeEndpoints', () => {
  it('reads native endpoints from explicit upstream paths and converters', () => {
    const routes: AdvancedCustomRoute[] = [
      {
        incoming_path: '/v1/chat/completions',
        upstream_path: '/api/v3/chat/completions',
        converter: 'none',
      },
      {
        incoming_path: '/v1/responses',
        converter: 'openai_responses_to_openai_chat_completions',
      },
      {
        incoming_path: '/v1/models',
        upstream_path: '/v1/models',
        converter: 'none',
      },
    ]
    const native = deriveNativeEndpoints(routes)
    expect([...native.entries()]).toEqual([
      ['chat', '/api/v3/chat/completions'],
    ])
    expect(native.has('responses')).toBe(false)
    expect(native.has('messages')).toBe(false)
  })

  it('uses the converter target when upstream_path is empty', () => {
    const native = deriveNativeEndpoints([
      {
        incoming_path: '/v1/chat/completions',
        converter: 'openai_chat_completions_to_anthropic_messages',
      },
    ])
    expect(native.get('messages')).toBe('/v1/messages')
  })
})

describe('buildAutofillPlan', () => {
  it('fills responses and messages through chat when only chat exists', () => {
    const plan = buildAutofillPlan({ routes: [chatRoute] })
    expect(plan.rows.map((row) => [row.endpoint.key, row.kind])).toEqual([
      ['chat', 'existing'],
      ['responses', 'convert'],
      ['messages', 'convert'],
    ])
    expect(plan.rows[1]).toMatchObject({
      converter: 'openai_responses_to_openai_chat_completions',
      quality: 'good',
      target: 'chat',
      upstreamPath: '/v1/chat/completions',
    })
    expect(plan.rows[2]).toMatchObject({
      converter: 'anthropic_messages_to_openai_chat_completions',
      quality: 'fair',
      target: 'chat',
    })
    expect(plan.drafts).toEqual([
      {
        incoming_path: '/v1/responses',
        upstream_path: '/v1/chat/completions',
        converter: 'openai_responses_to_openai_chat_completions',
      },
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/chat/completions',
        converter: 'anthropic_messages_to_openai_chat_completions',
      },
    ])
  })

  it('keeps native messages and converts responses to chat', () => {
    const plan = buildAutofillPlan({ routes: [chatRoute, messagesRoute] })
    const responses = plan.rows.find((row) => row.endpoint.key === 'responses')
    const messages = plan.rows.find((row) => row.endpoint.key === 'messages')
    expect(responses).toMatchObject({
      kind: 'convert',
      target: 'chat',
      converter: 'openai_responses_to_openai_chat_completions',
    })
    expect(messages?.kind).toBe('existing')
    expect(plan.drafts).toHaveLength(1)
    expect(plan.drafts[0].incoming_path).toBe('/v1/responses')
  })

  it('converts messages to responses when chat and responses exist', () => {
    const plan = buildAutofillPlan({ routes: [chatRoute, responsesRoute] })
    const messages = plan.rows.find((row) => row.endpoint.key === 'messages')
    expect(messages).toMatchObject({
      kind: 'convert',
      target: 'responses',
      converter: 'claude_messages_to_openai_responses',
      quality: 'fair',
    })
    expect(plan.drafts).toEqual([
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/responses',
        converter: 'claude_messages_to_openai_responses',
      },
    ])
  })

  it('fills chat and messages through responses when only responses exists', () => {
    const plan = buildAutofillPlan({
      routes: [
        {
          incoming_path: '/v1/responses',
          upstream_path: '/v1/responses',
          converter: 'none',
        },
      ],
    })
    expect(plan.rows.map((row) => [row.endpoint.key, row.kind])).toEqual([
      ['chat', 'convert'],
      ['responses', 'existing'],
      ['messages', 'convert'],
    ])
    expect(plan.rows[0]).toMatchObject({
      target: 'responses',
      converter: 'openai_chat_completions_to_openai_responses',
      quality: 'good',
      upstreamPath: '/v1/responses',
    })
    expect(plan.rows[2]).toMatchObject({
      target: 'responses',
      converter: 'claude_messages_to_openai_responses',
      quality: 'fair',
      upstreamPath: '/v1/responses',
    })
    expect(plan.drafts).toEqual([
      {
        incoming_path: '/v1/chat/completions',
        upstream_path: '/v1/responses',
        converter: 'openai_chat_completions_to_openai_responses',
      },
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/responses',
        converter: 'claude_messages_to_openai_responses',
      },
    ])
  })

  it('fills chat and responses through messages when only messages exists', () => {
    const plan = buildAutofillPlan({
      routes: [
        {
          incoming_path: '/v1/messages',
          upstream_path: '/v1/messages',
          converter: 'none',
        },
      ],
    })
    expect(plan.rows.map((row) => [row.endpoint.key, row.kind])).toEqual([
      ['chat', 'convert'],
      ['responses', 'convert'],
      ['messages', 'existing'],
    ])
    expect(plan.rows[0]).toMatchObject({
      target: 'messages',
      converter: 'openai_chat_completions_to_anthropic_messages',
      quality: 'fair',
      upstreamPath: '/v1/messages',
    })
    expect(plan.rows[1]).toMatchObject({
      target: 'messages',
      converter: 'openai_responses_to_claude_messages',
      quality: 'fair',
      upstreamPath: '/v1/messages',
    })
    expect(plan.drafts).toEqual([
      {
        incoming_path: '/v1/chat/completions',
        upstream_path: '/v1/messages',
        converter: 'openai_chat_completions_to_anthropic_messages',
      },
      {
        incoming_path: '/v1/responses',
        upstream_path: '/v1/messages',
        converter: 'openai_responses_to_claude_messages',
      },
    ])
  })

  it('handles a prefixed responses-only upstream', () => {
    const plan = buildAutofillPlan({
      routes: [
        {
          incoming_path: '/v1/responses',
          upstream_path: '/openai/v1/responses',
          converter: 'none',
        },
      ],
    })
    expect(plan.drafts.map((route) => route.upstream_path)).toEqual([
      '/openai/v1/responses',
      '/openai/v1/responses',
    ])
  })

  it('waits for probing on a messages-only channel after a missing probe', () => {
    const plan = buildAutofillPlan({
      routes: [
        {
          incoming_path: '/v1/messages',
          upstream_path: '/v1/messages',
          converter: 'none',
        },
      ],
      probe: probe({
        chat: { state: 'missing' },
        responses: { state: 'missing' },
        messages: { state: 'native' },
      }),
    })
    expect(plan.rows.map((row) => row.kind)).toEqual([
      'convert',
      'convert',
      'existing',
    ])
    expect(
      plan.rows
        .filter((row) => row.kind === 'convert')
        .every((row) => row.target === 'messages')
    ).toBe(true)
  })

  it('converts chat to responses when responses and messages exist', () => {
    const plan = buildAutofillPlan({
      routes: [responsesRoute, messagesRoute],
    })
    expect(plan.rows.map((row) => [row.endpoint.key, row.kind])).toEqual([
      ['chat', 'convert'],
      ['responses', 'existing'],
      ['messages', 'existing'],
    ])
    expect(plan.rows[0]).toMatchObject({
      target: 'responses',
      converter: 'openai_chat_completions_to_openai_responses',
      quality: 'good',
      upstreamPath: '/v1/responses',
    })
    expect(plan.drafts).toEqual([
      {
        incoming_path: '/v1/chat/completions',
        upstream_path: '/v1/responses',
        converter: 'openai_chat_completions_to_openai_responses',
      },
    ])
  })

  it('adds nothing when all three endpoints already exist', () => {
    const plan = buildAutofillPlan({
      routes: [chatRoute, responsesRoute, messagesRoute],
    })
    expect(plan.rows.map((row) => row.kind)).toEqual([
      'existing',
      'existing',
      'existing',
    ])
    expect(plan.drafts).toEqual([])
  })

  it('turns probe-confirmed native endpoints into direct routes', () => {
    const plan = buildAutofillPlan({
      routes: [chatRoute],
      probe: probe({
        chat: { state: 'native' },
        responses: { state: 'native' },
        messages: { state: 'native' },
      }),
    })
    expect(plan.rows.map((row) => row.kind)).toEqual([
      'existing',
      'native',
      'native',
    ])
    expect(plan.drafts).toEqual([
      {
        incoming_path: '/v1/responses',
        upstream_path: '/v1/responses',
        converter: 'none',
      },
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/messages',
        converter: 'none',
      },
    ])
  })

  it('removes endpoints the probe reports as missing', () => {
    const plan = buildAutofillPlan({
      routes: [chatRoute, responsesRoute],
      probe: probe({
        chat: { state: 'native' },
        responses: { state: 'missing' },
        messages: { state: 'missing' },
      }),
    })
    const responses = plan.rows.find((row) => row.endpoint.key === 'responses')
    const messages = plan.rows.find((row) => row.endpoint.key === 'messages')
    expect(responses?.kind).toBe('existing')
    expect(messages).toMatchObject({ kind: 'convert', target: 'chat' })
  })

  it('leaves rows unknown for an empty channel until it is probed', () => {
    const plan = buildAutofillPlan({ routes: [] })
    expect(plan.rows.map((row) => row.kind)).toEqual([
      'unknown',
      'unknown',
      'unknown',
    ])
    expect(plan.drafts).toEqual([])
  })

  it('fills three routes for an empty channel after probing', () => {
    const plan = buildAutofillPlan({
      routes: [],
      probe: probe({
        chat: { state: 'native' },
        responses: { state: 'missing' },
        messages: { state: 'missing' },
      }),
    })
    expect(plan.rows.map((row) => row.kind)).toEqual([
      'native',
      'convert',
      'convert',
    ])
    expect(plan.drafts.map((route) => route.incoming_path)).toEqual([
      '/v1/chat/completions',
      '/v1/responses',
      '/v1/messages',
    ])
    expect(plan.drafts[0].auth).toEqual({
      type: 'header',
      name: 'Authorization',
      value: 'Bearer {api_key}',
    })
  })

  it('marks rows adding during a probe and exposes probed details', () => {
    const plan = buildAutofillPlan({
      routes: [chatRoute],
      probing: true,
      probe: null,
    })
    expect(plan.rows.map((row) => row.kind)).toEqual([
      'existing',
      'probing',
      'probing',
    ])
    expect(plan.drafts).toEqual([])
  })

  it('keeps the scheme of prefixed upstream paths for generated routes', () => {
    const prefixedChat: AdvancedCustomRoute = {
      incoming_path: '/v1/chat/completions',
      upstream_path: '/api/v3/chat/completions',
      converter: 'none',
    }
    const plan = buildAutofillPlan({ routes: [prefixedChat] })
    expect(plan.drafts.map((route) => route.upstream_path)).toEqual([
      '/api/v3/chat/completions',
      '/api/v3/chat/completions',
    ])
  })

  it('inherits the auth of existing routes and marks autofilled rows', () => {
    const auth = {
      type: 'header' as const,
      name: 'x-api-key',
      value: '{api_key}',
    }
    const existing: AdvancedCustomRoute = { ...chatRoute, auth }
    const plan = buildAutofillPlan({ routes: [existing] })
    expect(plan.drafts.every((route) => route.auth?.name === 'x-api-key')).toBe(
      true
    )

    const afterFill = buildAutofillPlan({
      routes: [existing, ...plan.drafts],
      autofilledPaths: new Set(['/v1/responses', '/v1/messages']),
    })
    expect(afterFill.rows.map((row) => row.kind)).toEqual([
      'existing',
      'added',
      'added',
    ])
    expect(afterFill.drafts).toEqual([])
  })

  it('uses x-api-key for a refilled native messages route on a mixed-auth channel', () => {
    const bearer = {
      type: 'header' as const,
      name: 'Authorization',
      value: 'Bearer {api_key}',
    }
    const plan = buildAutofillPlan({
      routes: [
        { ...chatRoute, auth: bearer },
        { ...responsesRoute, auth: bearer },
      ],
      probe: probe({
        chat: { state: 'native' },
        responses: { state: 'native' },
        messages: { state: 'native' },
      }),
    })
    expect(plan.drafts).toEqual([
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/messages',
        converter: 'none',
        auth: { type: 'header', name: 'x-api-key', value: '{api_key}' },
      },
    ])
  })

  it('defaults a filled native chat route to Bearer on a messages-only channel', () => {
    const apiKeyAuth = {
      type: 'header' as const,
      name: 'x-api-key',
      value: '{api_key}',
    }
    const plan = buildAutofillPlan({
      routes: [{ ...messagesRoute, auth: apiKeyAuth }],
      probe: probe({
        chat: { state: 'native' },
        responses: { state: 'native' },
        messages: { state: 'native' },
      }),
    })
    expect(plan.drafts).toEqual([
      {
        incoming_path: '/v1/chat/completions',
        upstream_path: '/v1/chat/completions',
        converter: 'none',
        auth: {
          type: 'header',
          name: 'Authorization',
          value: 'Bearer {api_key}',
        },
      },
      {
        incoming_path: '/v1/responses',
        upstream_path: '/v1/responses',
        converter: 'none',
        auth: {
          type: 'header',
          name: 'Authorization',
          value: 'Bearer {api_key}',
        },
      },
    ])
  })

  it('inherits a shared custom auth across every endpoint', () => {
    const customAuth = {
      type: 'header' as const,
      name: 'x-custom-key',
      value: '{api_key}',
    }
    const withProbe = buildAutofillPlan({
      routes: [
        { ...chatRoute, auth: customAuth },
        { ...responsesRoute, auth: customAuth },
      ],
      probe: probe({
        chat: { state: 'native' },
        responses: { state: 'native' },
        messages: { state: 'native' },
      }),
    })
    expect(withProbe.drafts).toEqual([
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/messages',
        converter: 'none',
        auth: customAuth,
      },
    ])

    const converted = buildAutofillPlan({
      routes: [
        { ...chatRoute, auth: customAuth },
        { ...responsesRoute, auth: customAuth },
      ],
    })
    expect(converted.drafts).toEqual([
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/responses',
        converter: 'claude_messages_to_openai_responses',
        auth: customAuth,
      },
    ])
  })

  it('inherits the auth of routes for the same upstream endpoint', () => {
    const queryAuth = {
      type: 'query' as const,
      name: 'api-key',
      value: '{api_key}',
    }
    const plan = buildAutofillPlan({
      routes: [{ ...chatRoute, auth: queryAuth }],
    })
    expect(plan.drafts).toHaveLength(2)
    expect(
      plan.drafts.every(
        (route) =>
          route.auth?.type === 'query' && route.auth?.name === 'api-key'
      )
    ).toBe(true)
  })

  it('treats skipped rows as unknown and auth failures as skip-worthy', () => {
    const data = probe({
      chat: { state: 'auth_failed', status_code: 401, detail: 'POST {} → 401' },
      responses: { state: 'skipped', detail: 'skipped' },
      messages: { state: 'unknown' },
    })
    const failure = findProbeAuthFailure(data)
    expect(failure).toEqual({
      endpoint: 'chat',
      detail: 'POST {} → 401',
      statusCode: 401,
    })
    const plan = buildAutofillPlan({ routes: [chatRoute], probe: data })
    expect(plan.rows.map((row) => row.kind)).toEqual([
      'existing',
      'convert',
      'convert',
    ])
    expect(plan.drafts).toHaveLength(2)
  })
})

describe('AUTOFILL_ENDPOINT_PATHS', () => {
  it('lists only the three text endpoints', () => {
    expect(AUTOFILL_ENDPOINT_PATHS).toEqual({
      chat: '/v1/chat/completions',
      responses: '/v1/responses',
      messages: '/v1/messages',
    })
  })
})

describe('baseUrlHasApiPathSuffix', () => {
  it('flags base URLs that already carry /v1 or a known endpoint path', () => {
    expect(baseUrlHasApiPathSuffix('https://ai.rainyun.com/v1')).toBe(true)
    expect(baseUrlHasApiPathSuffix('https://ai.rainyun.com/v1/')).toBe(true)
    expect(
      baseUrlHasApiPathSuffix('https://ai.rainyun.com/v1/chat/completions')
    ).toBe(true)
    expect(baseUrlHasApiPathSuffix('https://ai.rainyun.com/V1/Messages/')).toBe(
      true
    )
  })

  it('leaves host-only and vendor-prefixed base URLs alone', () => {
    expect(baseUrlHasApiPathSuffix('https://ai.rainyun.com')).toBe(false)
    expect(baseUrlHasApiPathSuffix('https://ai.rainyun.com/')).toBe(false)
    expect(baseUrlHasApiPathSuffix('https://ai.rainyun.com/openai')).toBe(false)
    expect(baseUrlHasApiPathSuffix('https://api.example.com/v1beta')).toBe(
      false
    )
    expect(baseUrlHasApiPathSuffix('')).toBe(false)
    expect(baseUrlHasApiPathSuffix(undefined)).toBe(false)
    expect(baseUrlHasApiPathSuffix('not a url')).toBe(false)
  })
})
