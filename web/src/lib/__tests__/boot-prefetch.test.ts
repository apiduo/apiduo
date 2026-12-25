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
import { afterEach, describe, expect, it } from 'vitest'

import { takeBootJson } from '../boot-prefetch'

afterEach(() => {
  delete window.__APIDUO_BOOT__
})

describe('takeBootJson', () => {
  it('consumes a successful prefetched payload exactly once', async () => {
    window.__APIDUO_BOOT__ = {
      pricing: Promise.resolve({ success: true, data: [1] }),
    }

    const prefetched = takeBootJson('pricing')
    expect(window.__APIDUO_BOOT__?.pricing).toBeUndefined()
    await expect(prefetched).resolves.toEqual({ success: true, data: [1] })
    expect(takeBootJson('pricing')).toBeUndefined()
  })

  it('resolves null for unsuccessful or malformed prefetched payloads', async () => {
    window.__APIDUO_BOOT__ = {
      status: Promise.resolve({ success: false, message: 'nope' }),
      setup: Promise.resolve('not-an-object'),
    }

    await expect(takeBootJson('status')).resolves.toBeNull()
    await expect(takeBootJson('setup')).resolves.toBeNull()
  })

  it('returns undefined when no prefetch was started', () => {
    expect(takeBootJson('status')).toBeUndefined()
  })
})
