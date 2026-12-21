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
import { expect, it } from 'vitest'

import { buildSample } from '../lib/api-samples'

const base = {
  baseUrl: 'https://gateway.example',
  method: 'POST',
  endpointType: 'openai',
  path: '/v1/chat/completions',
}
const languages = ['curl', 'python', 'javascript', 'typescript'] as const

it.each(languages)(
  'preserves the projected chat, messages, image and tool requests in %s',
  (lang) => {
    const body = {
      model: 'demo',
      messages: [{ role: 'user', content: 'Hello' }],
    }
    const chat = buildSample(lang, { ...base, body })
    expect(chat).toContain('Bearer ')
    expect(chat).toContain('NEW_API_KEY')
    expect(chat).toContain('"messages"')
    expect(chat).not.toContain('max_tokens')
    const messages = buildSample(lang, {
      ...base,
      path: '/v1/messages',
      endpointType: 'anthropic',
      body: { ...body, max_tokens: 64 },
    })
    expect(messages).toContain('x-api-key')
    expect(messages).toContain('anthropic-version')
    expect(messages).toContain('"max_tokens": 64')
    const image = buildSample(lang, {
      ...base,
      path: '/async/v1/images/generations',
      endpointType: 'image-generation',
      body: { model: 'demo', prompt: 'Koi', size: '768x768' },
    })
    expect(image).toContain('/async/v1/images/generations')
    expect(image).toContain('768x768')
    expect(image).not.toContain('1024x1024')
    for (const [endpointType, path, data] of [
      [
        'deepseek-tools-fetch',
        '/v1/tools/fetch',
        { url: 'https://example.com/' },
      ],
      ['deepseek-tools-search', '/v1/tools/search', { query: 'koi' }],
      [
        'jina-rerank',
        '/v1/rerank',
        {
          model: 'demo',
          documents: ['a'],
          query: 'koi',
          return_documents: false,
        },
      ],
      ['embeddings', '/v1/embeddings', { model: 'demo', input: 'Hello' }],
    ] as const) {
      const code = buildSample(lang, {
        ...base,
        endpointType,
        path,
        body: data,
      })
      for (const key of Object.keys(data)) {
        expect(code).toContain(JSON.stringify(key))
      }
      if (!('model' in data)) expect(code).not.toContain('"model"')
      expect(code).not.toContain('messages')
    }
  }
)

it.each(languages)(
  'uses the already escaped path and no body selector for Gemini in %s',
  (lang) => {
    const path = '/v1beta/models/a%20b%27%23%3F:generateContent'
    const code = buildSample(lang, {
      ...base,
      path,
      endpointType: 'gemini',
      modelSelector: 'path',
      body: { contents: [{ parts: [{ text: 'Hello' }] }] },
    })
    expect(code).toContain(base.baseUrl + path)
    expect(code).toContain('x-goog-api-key')
    expect(code).not.toMatch(/"model"|\?key=|%2520/)
  }
)

it.each(languages)(
  'keeps custom GET body-free and uses binary audio handling in %s',
  (lang) => {
    const get = buildSample(lang, {
      ...base,
      method: 'GET',
      path: "/lookup/a'b",
      body: { model: 'demo' },
    })
    expect(get).toContain('/lookup/a%27b')
    expect(get).not.toMatch(/body:|data=|--data|messages/)
    const audio = buildSample(lang, {
      ...base,
      path: '/v1/audio/speech',
      responseKind: 'audio',
      body: { model: 'demo', input: 'Hello' },
    })
    expect(audio).not.toMatch(/\.text\(|\.decode\(/)
    if (lang === 'curl') expect(audio).toContain('--output')
    else if (lang === 'python') {
      expect(audio).toContain('output.write(response.read())')
    } else expect(audio).toContain('response.arrayBuffer()')
  }
)

it('quotes shell data and round-trips JSON with booleans, null, triple quotes and Unicode through raw Python text', () => {
  const body = {
    top_n: 1,
    return_documents: false,
    enabled: true,
    other: null,
    documents: [{ content: "x''' y\na\\b\"c 雪" }],
  }
  const shell = buildSample('curl', { ...base, body })
  expect(shell).toContain("x'\\''")
  const python = buildSample('python', { ...base, body })
  const raw = python.match(/body = r'''([^]+?)'''\.encode\("utf-8"\)/)?.[1]
  expect(raw).not.toContain("'''")
  expect(JSON.parse(raw ?? '')).toEqual(body)
  for (const lang of ['javascript', 'typescript'] as const) {
    expect(buildSample(lang, { ...base, body })).toContain(
      JSON.stringify(body.documents[0].content)
    )
  }
})

it('rejects invalid methods, unresolved paths and unsafe base URLs', () => {
  for (const props of [
    { method: 'GET; echo' },
    { baseUrl: 'file:///tmp' },
    { baseUrl: 'https://user@host.test' },
    { path: 'relative' },
    { path: '/lookup/{model}' },
  ]) {
    expect(buildSample('curl', { ...base, ...props })).toBe('')
  }
})
