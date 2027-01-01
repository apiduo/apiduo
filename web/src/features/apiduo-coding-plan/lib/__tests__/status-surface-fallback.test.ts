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
import { QueryClient } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import {
  primeStatusFromLocalSnapshot,
  resolveSurfaceForGuard,
} from '@/features/apiduo-coding-plan/lib/status-surface-fallback'
import { currentCodingSurface } from '@/features/apiduo-coding-plan/lib/surface'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY, STATUS_STORAGE_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

type ApiMethod = (url: string) => Promise<{ data: unknown }>
type MockableApi = { get: ApiMethod }
const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get

function makeClient(): QueryClient {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
}

beforeEach(() => {
  window.localStorage.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ surface: 'full', systemName: 'Apiduo' })
})

afterEach(() => {
  apiClient.get = originalGet
  vi.useRealTimers()
  window.localStorage.clear()
})

describe('resolveSurfaceForGuard', () => {
  test('keeps coding surface from localStorage when /api/status fails (5xx)', async () => {
    window.localStorage.setItem(
      STATUS_STORAGE_KEY,
      JSON.stringify({ surface: 'coding', system_name: 'Token多多' })
    )
    apiClient.get = async () => {
      throw new Error('502 Bad Gateway')
    }
    const client = makeClient()
    const result = await resolveSurfaceForGuard(client)
    expect(result).toEqual({ surface: 'coding', source: 'local-storage' })
    expect(currentCodingSurface()).toBe('coding')
    expect(useSystemConfigStore.getState().config.systemName).toBe('Token多多')
  })

  test('keeps coding surface when /api/status is slow beyond timeout', async () => {
    vi.useFakeTimers()
    window.localStorage.setItem(
      STATUS_STORAGE_KEY,
      JSON.stringify({ surface: 'coding', system_name: 'Token多多' })
    )
    apiClient.get = () =>
      new Promise(() => {
        // never resolves within guard timeout
      })
    const client = makeClient()
    const pending = resolveSurfaceForGuard(client, 500)
    await vi.advanceTimersByTimeAsync(600)
    const result = await pending
    expect(result.surface).toBe('coding')
    expect(result.source).toBe('local-storage')
  })

  test('prefers network status over stale local snapshot when network succeeds', async () => {
    window.localStorage.setItem(
      STATUS_STORAGE_KEY,
      JSON.stringify({ surface: 'coding' })
    )
    apiClient.get = async () => ({
      data: {
        success: true,
        data: { surface: 'full', system_name: 'FullSite' },
      },
    })
    const client = makeClient()
    const result = await resolveSurfaceForGuard(client)
    expect(result).toEqual({ surface: 'full', source: 'network' })
    expect(client.getQueryData(STATUS_QUERY_KEY)).toMatchObject({
      surface: 'full',
    })
  })

  test('defaults to full on fresh browser with network failure (no local snapshot)', async () => {
    apiClient.get = async () => {
      throw new Error('network down')
    }
    const client = makeClient()
    const result = await resolveSurfaceForGuard(client)
    expect(result.surface).toBe('full')
  })

  test('primeStatusFromLocalSnapshot seeds store synchronously before fetch', () => {
    window.localStorage.setItem(
      STATUS_STORAGE_KEY,
      JSON.stringify({ surface: 'coding', system_name: 'Token多多' })
    )
    const client = makeClient()
    expect(primeStatusFromLocalSnapshot(client)?.surface).toBe('coding')
    expect(currentCodingSurface()).toBe('coding')
  })

  test('currentCodingSurface falls back to localStorage when store still defaults to full', () => {
    window.localStorage.setItem(
      STATUS_STORAGE_KEY,
      JSON.stringify({ surface: 'coding' })
    )
    useSystemConfigStore.getState().setConfig({ surface: 'full' })
    expect(currentCodingSurface()).toBe('coding')
  })
})
