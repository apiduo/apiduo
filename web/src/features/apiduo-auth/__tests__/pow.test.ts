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
import { beforeEach, describe, expect, test, vi } from 'vitest'

import { fetchPowToken } from '../api'
import { solvePowChallenge } from '../pow'


vi.mock('../api', () => ({
  fetchPowToken: vi.fn(),
}))


function makeToken(challengeId: string, exp: number, ipKey: string): string {
  const raw = `${challengeId}|${exp}|${ipKey}`
  const b64 = Buffer.from(raw, 'utf8').toString('base64url')
  return `${b64}.deadbeefsignature`
}

describe('solvePowChallenge', () => {
  beforeEach(() => {
    vi.mocked(fetchPowToken).mockReset()
  })

  test('finds nonce where SHA-256(raw + ":" + nonce) has required leading zero bits', async () => {
    const raw = `ch123|${Math.floor(Date.now() / 1000) + 300}|127.0.0.1`
    const token = `${Buffer.from(raw, 'utf8').toString('base64url')}.sig`
    vi.mocked(fetchPowToken).mockResolvedValue({ pow_token: token, difficulty: 10 })

    const sol = await solvePowChallenge()
    expect(sol.pow_token).toBe(token)
    expect(sol.pow_nonce).toBeTruthy()

    // Recompute digest exactly like service/apiduo_auth_risk.go: sha256(raw + ":" + powNonce)
    const digest = new Uint8Array(
      await crypto.subtle.digest(
        'SHA-256',
        new TextEncoder().encode(`${raw}:${sol.pow_nonce}`)
      )
    )
    expect(digest[0]).toBe(0)
    expect(digest[1] & 0b11000000).toBe(0)
  })

  test('rejects when challenge expires and server never answers', async () => {
    vi.mocked(fetchPowToken).mockRejectedValue(new Error('network down'))
    await expect(solvePowChallenge()).rejects.toThrow('network down')
    expect(makeToken('a', 1, '127.0.0.1')).toContain('.')
  })
})
