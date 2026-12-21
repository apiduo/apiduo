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
import { describe, expect, it, vi } from 'vitest'

// parseLogOther keeps a module-level cache. Every test reloads the module so
// cache state is freshly created and tests do not depend on execution order.
async function loadParseLogOther() {
  vi.resetModules()
  const module = await import('../format')
  return module.parseLogOther
}

describe('parseLogOther cache', () => {
  it('reuses the parsed object for the same raw string', async () => {
    const parseLogOther = await loadParseLogOther()
    const raw = JSON.stringify({
      admin_info: { upstream_model_name: 'cached-model' },
    })
    const first = parseLogOther(raw)
    expect(first?.upstream_model_name).toBe('cached-model')
    expect(parseLogOther(raw)).toBe(first)
    expect(parseLogOther(`${raw} `)).not.toBe(first)
  })

  it('keeps recently used entries when the cache is full', async () => {
    const parseLogOther = await loadParseLogOther()
    const raw = (n: number) => JSON.stringify({ n })
    const first = parseLogOther(raw(0))
    const second = parseLogOther(raw(1))
    for (let n = 2; n < 512; n++) parseLogOther(raw(n))
    expect(parseLogOther(raw(0))).toBe(first)
    parseLogOther(raw(512))
    expect(parseLogOther(raw(0))).toBe(first)
    expect(parseLogOther(raw(1))).not.toBe(second)
  })

  it('returns early for the empty string without caching', async () => {
    const parseLogOther = await loadParseLogOther()
    const spy = vi.spyOn(JSON, 'parse')
    expect(parseLogOther('')).toBeNull()
    expect(spy).not.toHaveBeenCalled()
  })

  it('passes valid non-object JSON through without throwing and caches it', async () => {
    const parseLogOther = await loadParseLogOther()
    expect(parseLogOther('null')).toBeNull()
    expect(parseLogOther('123')).toBe(123)
    expect(parseLogOther('"text"')).toBe('text')
    const firstArray = parseLogOther('[]')
    expect(firstArray).toEqual([])
    expect(parseLogOther('[]')).toBe(firstArray)
  })

  it('does not cache malformed payloads', async () => {
    const parseLogOther = await loadParseLogOther()
    const parseSpy = vi.spyOn(JSON, 'parse')
    const errorSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined)

    expect(parseLogOther('{bad')).toBeNull()
    expect(parseLogOther('{bad')).toBeNull()
    expect(parseSpy).toHaveBeenCalledTimes(2)

    errorSpy.mockRestore()
  })

  it('counts cached null results toward the 512 entry limit', async () => {
    const parseLogOther = await loadParseLogOther()
    // 512 distinct raw strings that all parse to null; the trailing spaces make
    // every key unique while JSON.parse still returns null.
    for (let n = 0; n < 512; n++) parseLogOther(`null${' '.repeat(n + 1)}`)

    const cached = parseLogOther('{"n":1}')
    expect(cached).toEqual({ n: 1 })

    // Inserting one more entry evicted the oldest null key ('null ').
    const parseSpy = vi.spyOn(JSON, 'parse')
    expect(parseLogOther('null ')).toBeNull()
    expect(parseSpy).toHaveBeenCalledTimes(1)
  })
})
