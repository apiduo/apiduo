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

const K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1,
  0x923f82a4, 0xab1c5ed5, 0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3,
  0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786,
  0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147,
  0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13,
  0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b,
  0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a,
  0x5b9cca4f, 0x682e6ff3, 0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208,
  0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
])

// Specialized single-block SHA-256 over `${raw}:${nonce}` for token prefixes <= 55 bytes.
// Avoids WebCrypto Promise overhead so 20–22 bit challenges solve in ~0.3–1.5s instead of 10–20s.
function solveSingleBlockSync(
  rawPrefix: string,
  bits: number,
  startNonce: number,
  count: number,
  deadline: number
): number | null {
  const len = rawPrefix.length
  const block = new Uint8Array(64)
  const w = new Uint32Array(64)
  const prefixBytes = new Uint8Array(len)
  for (let i = 0; i < len; i++) prefixBytes[i] = rawPrefix.charCodeAt(i) & 0xff
  const maxTop = bits >= 32 ? 0 : (0xffffffff >>> bits) >>> 0

  for (let n = startNonce; n < startNonce + count; n++) {
    if (n % 256 === 0 && Date.now() > deadline) return null
    const ns = String(n)
    const bitLen = (len + ns.length) * 8
    block.fill(0)
    block.set(prefixBytes, 0)
    for (let i = 0; i < ns.length; i++) block[len + i] = ns.charCodeAt(i)
    block[len + ns.length] = 0x80
    block[62] = (bitLen >>> 8) & 0xff
    block[63] = bitLen & 0xff

    for (let i = 0; i < 16; i++) {
      w[i] =
        ((block[i * 4] << 24) |
          (block[i * 4 + 1] << 16) |
          (block[i * 4 + 2] << 8) |
          block[i * 4 + 3]) >>>
        0
    }
    for (let i = 16; i < 64; i++) {
      const x = w[i - 15]
      const y = w[i - 2]
      const s0 = ((x >>> 7) | (x << 25)) ^ ((x >>> 18) | (x << 14)) ^ (x >>> 3)
      const s1 = ((y >>> 17) | (y << 15)) ^ ((y >>> 19) | (y << 13)) ^ (y >>> 10)
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0
    }
    let a = 0x6a09e667
    let b = 0xbb67ae85
    let c = 0x3c6ef372
    let d = 0xa54ff53a
    let e = 0x510e527f
    let f = 0x9b05688c
    let g = 0x1f83d9ab
    let h = 0x5be0cd19
    for (let i = 0; i < 64; i++) {
      const s1 =
        ((e >>> 6) | (e << 26)) ^
        ((e >>> 11) | (e << 21)) ^
        ((e >>> 25) | (e << 7))
      const ch = (e & f) ^ (~e & g)
      const t1 = (h + s1 + ch + K[i] + w[i]) | 0
      const s0 =
        ((a >>> 2) | (a << 30)) ^
        ((a >>> 13) | (a << 19)) ^
        ((a >>> 22) | (a << 10))
      const maj = (a & b) ^ (a & c) ^ (b & c)
      const t2 = (s0 + maj) | 0
      h = g
      g = f
      f = e
      e = (d + t1) | 0
      d = c
      c = b
      b = a
      a = (t1 + t2) | 0
    }
    const h0 = (a + 0x6a09e667) >>> 0
    if (h0 <= maxTop) return n
  }
  return null
}

const encoder = new TextEncoder()

async function sha256(input: string): Promise<Uint8Array> {
  const buf = await crypto.subtle.digest('SHA-256', encoder.encode(input))
  return new Uint8Array(buf)
}

/**
 * Solves the server's proof-of-work challenge.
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

  // Fast single-block path requires len(prefix)+len(nonce) <= 55 bytes (SHA-256 1-block limit).
  // prefix.length <= 46 and nonce < 100,000,000 guarantees <= 54 bytes (IPv4 tokens are ~44 bytes).
  if (prefix.length <= 46) {
    let nonce = 0
    while (Date.now() < deadline) {
      const chunk = Math.min(8192, 100000000 - nonce)
      const found = solveSingleBlockSync(prefix, difficulty, nonce, chunk, deadline)
      if (found !== null) {
        return { pow_token, pow_nonce: String(found) }
      }
      nonce += chunk
      if (nonce >= 100000000) break
      await new Promise((resolve) => setTimeout(resolve, 0))
    }
    throw new Error('Security proof-of-work timed out. Please try again.')
  }

  // Generic WebCrypto fallback for long IPv6 /64 token prefixes (>46 chars).
  let nonce = 0
  while (Date.now() < deadline) {
    const batch: Promise<Uint8Array>[] = []
    for (let i = 0; i < 128; i++) {
      batch.push(sha256(prefix + String(nonce + i)))
    }
    const digests = await Promise.all(batch)
    for (let i = 0; i < digests.length; i++) {
      if (hasLeadingZeroBits(digests[i], difficulty)) {
        return { pow_token, pow_nonce: String(nonce + i) }
      }
    }
    nonce += 128
  }
  throw new Error('Security proof-of-work timed out. Please try again.')
}
