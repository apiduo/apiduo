import { describe, expect, it } from 'vitest'

import { api } from '@/lib/http-client'

describe('P0-d Turnstile token transport', () => {
  it('moves params.turnstile into X-Turnstile-Token header and strips it from URL params', async () => {
    let seenConfig: any = null
    await api.get('/api/verification', {
      params: { email: 'user@example.org', turnstile: 'secret-cf-token' },
      // Custom adapter inspects the final merged config after request interceptors.
      adapter: async (config) => {
        seenConfig = config
        return { data: { success: true }, status: 200, statusText: 'OK', headers: {}, config }
      },
    })

    expect(seenConfig).not.toBeNull()
    expect(seenConfig.headers.get('X-Turnstile-Token')).toBe('secret-cf-token')
    expect(seenConfig.params).toEqual({ email: 'user@example.org' })
  })

  it('rewrites inline ?turnstile=... URLs into header without touching URL path', async () => {
    let seenConfig: any = null
    await api.post(
      '/api/user/login?turnstile=inline-token-123',
      { username: 'u1', password: 'p1' },
      {
        adapter: async (config) => {
          seenConfig = config
          return { data: { success: true }, status: 200, statusText: 'OK', headers: {}, config }
        },
      }
    )

    expect(seenConfig.headers.get('X-Turnstile-Token')).toBe('inline-token-123')
    expect(seenConfig.url).toBe('/api/user/login')
    expect(String(seenConfig.url)).not.toContain('turnstile')
  })
})
