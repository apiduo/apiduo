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

export type BootJson = {
  success?: boolean
  data?: unknown
  [key: string]: unknown
}

type BootPrefetchStore = Record<string, Promise<unknown> | undefined>

declare global {
  interface Window {
    __APIDUO_BOOT__?: BootPrefetchStore
  }
}

/**
 * Take one response started by the inline boot script in index.html.
 *
 * Each entry is consumed once: if the prefetched response is unusable the
 * caller falls back to the normal API client, and a retry never reuses a
 * stale promise.
 */
export function takeBootJson(
  key: string
): Promise<BootJson | null> | undefined {
  if (typeof window === 'undefined') return undefined
  const store = window.__APIDUO_BOOT__
  const promise = store?.[key]
  if (!store || !promise) return undefined
  delete store[key]
  return promise.then((payload) => {
    if (!payload || typeof payload !== 'object') return null
    const body = payload as BootJson
    return body.success === true ? body : null
  })
}
