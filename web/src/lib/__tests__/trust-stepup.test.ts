import axios from 'axios'
import { describe, it, expect, vi, afterEach } from 'vitest'

import { api } from '@/lib/api'

import {
  isTrustStepUpRequiredError,
  setTrustStepUpPromptListener,
  settleTrustStepUpPrompt,
  retryWithTrustStepUp,
  installTrustStepUpAxiosInterceptor,
} from '../trust-stepup'

function make403(context: unknown, code = 'TRUST_STEPUP_REQUIRED') {
  const err = new axios.AxiosError('Forbidden')
  err.config = { headers: {} } as never
  err.response = {
    status: 403,
    statusText: 'Forbidden',
    headers: {},
    config: err.config,
    data: {
      success: false,
      code,
      message: 'Additional verification required',
      context,
    },
  }
  return err
}

describe('P0-f trust-stepup frontend interceptor', () => {
  afterEach(() => {
    setTrustStepUpPromptListener(null)
    vi.restoreAllMocks()
  })

  it('detects TRUST_STEPUP_REQUIRED only (ignores ordinary 403)', () => {
    expect(
      isTrustStepUpRequiredError(
        make403({ kind: 'options', payload_hash: 'abc' })
      )
    ).not.toBeNull()
    expect(
      isTrustStepUpRequiredError(
        make403(
          { kind: 'options', payload_hash: 'abc' },
          'AUTH_INSUFFICIENT_PRIVILEGE'
        )
      )
    ).toBeNull()
    expect(isTrustStepUpRequiredError(new Error('network'))).toBeNull()
  })

  it('prompts user and retries exact original request with X-Trust-StepUp-Token header', async () => {
    const context = {
      kind: 'options',
      payload_hash: 'hash-1',
      summary: ['ServerAddress'],
      methods: ['2fa'],
    }
    const listener = vi.fn((payload) => {
      // Simulate user entering 2FA code
      settleTrustStepUpPrompt('signed-stepup-token-123')
      void payload
    })
    setTrustStepUpPromptListener(listener)

    const retrySpy = vi.fn(async (cfg) => ({ status: 200, config: cfg }))
    const original = {
      method: 'put',
      url: '/api/option/',
      data: { key: 'ServerAddress', value: 'https://new.example' },
      headers: { Authorization: 'Bearer jwt' },
    }

    const res = await retryWithTrustStepUp(original, context, retrySpy)
    expect(res).toMatchObject({ status: 200 })
    expect(listener).toHaveBeenCalledTimes(1)
    expect(retrySpy).toHaveBeenCalledTimes(1)
    const sentConfig = retrySpy.mock.calls[0][0] as Record<string, unknown>
    expect(sentConfig.headers).toMatchObject({
      'X-Trust-StepUp-Token': 'signed-stepup-token-123',
      Authorization: 'Bearer jwt',
    })
    expect(sentConfig.data).toEqual(original.data)
  })

  it('rejects without retrying when user cancels verification', async () => {
    setTrustStepUpPromptListener(() => {
      settleTrustStepUpPrompt(null)
    })
    const retrySpy = vi.fn()
    await expect(
      retryWithTrustStepUp(
        { url: '/api/option/' },
        { kind: 'options', payload_hash: 'h2' },
        retrySpy
      )
    ).rejects.toMatchObject({ code: 'TRUST_STEPUP_REQUIRED' })
    expect(retrySpy).not.toHaveBeenCalled()
  })

  it('full axios interceptor integration: 403 -> prompt -> retry succeeds; never loops infinitely', async () => {
    setTrustStepUpPromptListener(() => {
      settleTrustStepUpPrompt('tok-from-dialog')
    })

    const uninstall = installTrustStepUpAxiosInterceptor()
    try {
      // Stub api.request on the shared axios instance's adapter
      const originalAdapter = api.defaults.adapter
      const calls: string[] = []
      api.defaults.adapter = async (cfg) => {
        calls.push(String(cfg.headers?.['X-Trust-StepUp-Token'] ?? 'none'))
        if (cfg.headers?.['X-Trust-StepUp-Token'] === 'tok-from-dialog') {
          return {
            status: 200,
            statusText: 'OK',
            headers: {},
            config: cfg,
            data: { success: true },
          }
        }
        const err = make403({
          kind: 'options',
          payload_hash: 'h-int',
          methods: ['2fa'],
        })
        err.config = cfg as never
        throw err
      }
      try {
        const res = await api.put('/api/option/', {
          key: 'ServerAddress',
          value: 'https://new.example',
        })
        expect(res.status).toBe(200)
        expect(calls).toEqual(['none', 'tok-from-dialog'])
      } finally {
        api.defaults.adapter = originalAdapter
      }
    } finally {
      uninstall()
    }
  })
})
