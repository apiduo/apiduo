import { render, screen } from '@testing-library/react'
import { createElement } from 'react'
import { describe, expect, it, vi } from 'vitest'

import { ModelDetailsApi } from '../components/model-details-api'
import { buildSample } from '../lib/api-samples'

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: null }),
}))

it('explains gateway rate limits without showing sample limits for enabled groups', () => {
  render(
    createElement(ModelDetailsApi, {
      model: {
        model_name: 'demo',
        quota_type: 0,
        model_ratio: 1,
        completion_ratio: 1,
        enable_groups: ['default', 'premium'],
      },
      endpointMap: {},
    })
  )

  expect(
    screen.queryAllByRole('columnheader', { name: /^(RPM|TPM|RPD)$/ })
  ).toHaveLength(0)
  expect(screen.getByRole('heading', { name: 'Rate limits' })).toBeVisible()
  expect(screen.getByText(/group and token policy/i)).toBeVisible()
})

const base = {
  baseUrl: 'https://gateway.example',
  modelName: 'demo',
  method: 'POST',
}
const languages = ['curl', 'javascript', 'typescript', 'python'] as const

describe('gateway code samples', () => {
  it.each(languages)(
    'uses the actual Gemini gateway URL and the environment key in %s',
    (lang) => {
      const sample = buildSample(lang, {
        ...base,
        type: 'gemini',
        path: '/v1beta/models/{model}:generateContent',
        modelName: "a/b'#?",
      })
      expect(sample).toContain(
        'https://gateway.example/v1beta/models/a%2Fb%27%23%3F:generateContent'
      )
      expect(sample).toContain('x-goog-api-key')
      expect(sample).toContain('contents')
      expect(sample).not.toContain('?key=')
      if (lang === 'curl') {
        expect(sample).toContain('"x-goog-api-key: $NEW_API_KEY"')
      } else if (lang === 'python') {
        expect(sample).toContain('os.environ["NEW_API_KEY"]')
      } else expect(sample).toContain('process.env.NEW_API_KEY')
    }
  )
  it.each(languages)(
    'uses GET without a fake chat body and honors custom PUT in %s',
    (lang) => {
      const ctx = {
        ...base,
        path: "/custom/a'b/lookup/{model}",
        type: 'custom',
        method: 'GET',
      }
      const sample = buildSample(lang, ctx)
      expect(sample).toContain('GET')
      expect(sample).toContain(
        'https://gateway.example/custom/a%27b/lookup/demo'
      )
      expect(sample).not.toMatch(/messages|body:|data=|--data/)
      const put = buildSample(lang, { ...ctx, method: 'PUT' })
      expect(put).toContain('PUT')
      expect(put).not.toContain('messages')
    }
  )
  it('keeps reranking, embeddings and response compaction distinct', () => {
    const rerank = buildSample('curl', {
      ...base,
      type: 'jina-rerank',
      path: '/v1/rerank',
    })
    expect(rerank).toContain('/v1/rerank')
    expect(rerank).toContain('"query"')
    expect(rerank).toContain('"documents"')
    expect(rerank).not.toContain('"input"')
    for (const [type, path] of [
      ['openai-response-compact', '/v1/responses/compact'],
      ['embeddings', '/v1/embeddings'],
    ]) {
      const sample = buildSample('typescript', { ...base, type, path })
      expect(sample).toContain(base.baseUrl + path)
      expect(sample).toContain('"input"')
      expect(sample).not.toContain('messages')
    }
  })
  it('uses model-free tool bodies and includes a model for alpha search', () => {
    for (const [type, path, field] of [
      ['deepseek-tools-search', '/v1/tools/search', 'query'],
      ['deepseek-tools-fetch', '/v1/tools/fetch', 'url'],
    ]) {
      const sample = buildSample('javascript', { ...base, type, path })
      expect(sample).toContain(`"${field}"`)
      expect(sample).not.toContain('"model"')
    }
    const alpha = buildSample('curl', {
      ...base,
      type: 'openai-alpha-search',
      path: '/v1/alpha/search',
    })
    expect(alpha).toContain('"model"')
    expect(alpha).toContain('"query"')
  })
  it('quotes shell arguments and preserves JSON literals in generated source', () => {
    const modelName = 'x\' y\na\\b"c'
    const ctx = {
      ...base,
      type: 'openai',
      path: '/v1/chat/completions',
      modelName,
    }
    const shell = buildSample('curl', ctx)
    expect(shell).toContain("'https://gateway.example/v1/chat/completions'")
    expect(shell).toContain("x'\\'' y")
    for (const lang of ['javascript', 'typescript', 'python'] as const) {
      expect(buildSample(lang, ctx)).toContain(JSON.stringify(modelName))
    }
  })
})

it('rejects invalid methods and non-HTTP base URLs before generating executable samples', () => {
  const ctx = { ...base, type: 'custom', path: '/lookup' }
  expect(buildSample('curl', { ...ctx, method: 'GET; echo' })).toBe('')
  expect(buildSample('javascript', { ...ctx, baseUrl: 'file:///tmp' })).toBe('')
})
