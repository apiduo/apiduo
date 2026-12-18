import { AxiosError, type AxiosAdapter } from 'axios'
import { toast } from 'sonner'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/http-client'
import { createAppQueryClient } from '@/lib/query-client'

const originalAdapter = api.defaults.adapter

afterEach(() => {
  api.defaults.adapter = originalAdapter
  vi.unstubAllEnvs()
  vi.restoreAllMocks()
})

function httpError(status: number): AxiosAdapter {
  return async (config) => {
    throw new AxiosError(
      `Request failed with status code ${status}`,
      'ERR_BAD_RESPONSE',
      config,
      undefined,
      {
        data: { success: false, message: 'boom' },
        status,
        statusText: 'Error',
        headers: {},
        config,
      }
    )
  }
}

function networkError(): AxiosAdapter {
  return async (config) => {
    throw new AxiosError('Network Error', 'ERR_NETWORK', config)
  }
}

function counting(adapter: AxiosAdapter): {
  adapter: AxiosAdapter
  attempts: () => number
} {
  let attempts = 0
  return {
    adapter: async (config) => {
      attempts++
      return adapter(config)
    },
    attempts: () => attempts,
  }
}

// These tests exercise the client's *default* query retry policy: none of them
// pass a per-query `retry` option. Only `retryDelay: 0` is set so the backoff
// does not slow the suite down.

describe('createAppQueryClient default query retry', () => {
  it('retries a failing query exactly once in production (2 attempts total)', async () => {
    vi.stubEnv('DEV', false)
    vi.spyOn(toast, 'error').mockReturnValue('error')
    const { adapter, attempts } = counting(httpError(500))
    api.defaults.adapter = adapter
    const onInternalServerError = vi.fn()
    const client = createAppQueryClient(onInternalServerError)

    await expect(
      client.fetchQuery({
        queryKey: ['default-retry', 'prod-500'],
        queryFn: () => api.get('/retry'),
        retryDelay: 0,
      })
    ).rejects.toBeTruthy()

    expect(attempts()).toBe(2)
    expect(onInternalServerError).toHaveBeenCalledTimes(1)
    client.clear()
  })

  it('retries a network failure once in production as well', async () => {
    vi.stubEnv('DEV', false)
    vi.spyOn(toast, 'error').mockReturnValue('error')
    const { adapter, attempts } = counting(networkError())
    api.defaults.adapter = adapter
    const client = createAppQueryClient()

    await expect(
      client.fetchQuery({
        queryKey: ['default-retry', 'prod-network'],
        queryFn: () => api.get('/retry'),
        retryDelay: 0,
      })
    ).rejects.toBeTruthy()

    expect(attempts()).toBe(2)
    client.clear()
  })

  it('does not retry in development', async () => {
    vi.stubEnv('DEV', true)
    vi.spyOn(toast, 'error').mockReturnValue('error')
    const { adapter, attempts } = counting(httpError(500))
    api.defaults.adapter = adapter
    const client = createAppQueryClient()

    await expect(
      client.fetchQuery({
        queryKey: ['default-retry', 'dev-500'],
        queryFn: () => api.get('/retry'),
        retryDelay: 0,
      })
    ).rejects.toBeTruthy()

    expect(attempts()).toBe(1)
    client.clear()
  })

  it('does not retry 401 or 403 even in production', async () => {
    vi.stubEnv('DEV', false)
    vi.spyOn(toast, 'error').mockReturnValue('error')
    for (const status of [401, 403]) {
      const { adapter, attempts } = counting(httpError(status))
      api.defaults.adapter = adapter
      const client = createAppQueryClient()

      await expect(
        client.fetchQuery({
          queryKey: ['default-retry', `prod-${status}`],
          queryFn: () => api.get('/retry'),
          retryDelay: 0,
        })
      ).rejects.toBeTruthy()

      expect(attempts(), `status ${status}`).toBe(1)
      client.clear()
    }
  })

  it('lets a per-query retry option override the default', async () => {
    vi.stubEnv('DEV', false)
    vi.spyOn(toast, 'error').mockReturnValue('error')
    const { adapter, attempts } = counting(httpError(500))
    api.defaults.adapter = adapter
    const client = createAppQueryClient()

    await expect(
      client.fetchQuery({
        queryKey: ['default-retry', 'explicit-false'],
        queryFn: () => api.get('/retry'),
        retry: false,
        retryDelay: 0,
      })
    ).rejects.toBeTruthy()
    expect(attempts()).toBe(1)

    const second = counting(httpError(500))
    api.defaults.adapter = second.adapter
    await expect(
      client.fetchQuery({
        queryKey: ['default-retry', 'explicit-2'],
        queryFn: () => api.get('/retry'),
        retry: 2,
        retryDelay: 0,
      })
    ).rejects.toBeTruthy()
    expect(second.attempts()).toBe(3)
    client.clear()
  })

  it('leaves mutation retry untouched (default: a single attempt)', async () => {
    vi.stubEnv('DEV', false)
    vi.spyOn(toast, 'error').mockReturnValue('error')
    const client = createAppQueryClient()
    const mutationFn = vi.fn(async () => {
      throw new Error('mutation failed')
    })
    const mutation = client.getMutationCache().build(client, { mutationFn })

    await expect(mutation.execute(undefined)).rejects.toThrow('mutation failed')
    expect(mutationFn).toHaveBeenCalledTimes(1)
    client.clear()
  })
})
