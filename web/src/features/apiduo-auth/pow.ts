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
import { fetchPowToken } from './api'

export interface PowSolution {
  pow_token: string
  pow_nonce: string
}

function base64UrlDecode(str: string): string {
  const pad = str.length % 4 === 0 ? '' : '='.repeat(4 - (str.length % 4))
  const b64 = str.replaceAll('-', '+').replaceAll('_', '/') + pad
  const bin = atob(b64)
  const bytes = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
  return new TextDecoder().decode(bytes)
}

function hasLeadingZeroBits(bytes: Uint8Array, bits: number): boolean {
  let remaining = bits
  for (let i = 0; i < bytes.length && remaining > 0; i++) {
    const b = bytes[i]
    if (remaining >= 8) {
      if (b !== 0) return false
      remaining -= 8
    } else {
      const mask = (0xff << (8 - remaining)) & 0xff
      return (b & mask) === 0
    }
  }
  return remaining <= 0
}

const encoder = new TextEncoder()

async function sha256(input: string): Promise<Uint8Array> {
  const buf = await crypto.subtle.digest('SHA-256', encoder.encode(input))
  return new Uint8Array(buf)
}

/**
 * Solves the server's proof-of-work challenge using Web Crypto.
 * Must hash `${base64Decode(tokenPart0)}:${nonce}` with >= difficulty leading zero bits,
 * matching verifyPoWFallback in service/apiduo_auth_risk.go.
 */
export async function solvePowChallenge(maxMs = 25000): Promise<PowSolution> {
  const { pow_token, difficulty } = await fetchPowToken()
  const tokenPart0 = pow_token.split('.')[0]
  if (!tokenPart0) throw new Error('Invalid PoW challenge')
  const raw = base64UrlDecode(tokenPart0)
  const prefix = `${raw}:`
  const deadline = Date.now() + maxMs
  let nonce = 0
  const batchSize = 128
  while (Date.now() < deadline) {
    const batch: Promise<Uint8Array>[] = []
    for (let i = 0; i < batchSize; i++) {
      batch.push(sha256(prefix + String(nonce + i)))
    }
    const digests = await Promise.all(batch)
    for (let i = 0; i < digests.length; i++) {
      if (hasLeadingZeroBits(digests[i], difficulty)) {
        return { pow_token, pow_nonce: String(nonce + i) }
      }
    }
    nonce += batchSize
  }
  throw new Error('Security proof-of-work timed out. Please try again.')
}
