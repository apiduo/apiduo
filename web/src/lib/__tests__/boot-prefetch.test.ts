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
// APIDUO:plaza-prefetch:BEGIN
import { readFileSync } from 'node:fs'

import { afterEach, describe, expect, it } from 'vitest'

import { resolveInitialLanguage } from '@/i18n/load-locale'
// APIDUO:plaza-prefetch:END

import { takeBootJson } from '../boot-prefetch'

afterEach(() => {
  delete window.__APIDUO_BOOT__
})

// APIDUO:plaza-prefetch:BEGIN
describe('model detail locale preload', () => {
  const html = readFileSync('index.html', 'utf8')
  const script = html.match(
    /<!-- APIDUO:boot-prefetch:BEGIN -->\s*<script>([\s\S]*?)<\/script>/
  )?.[1]
  const files = {
    zh: ['/zhCN.js', '/zhCN-overlay.js'],
    'zh-tw': ['/zhTW.js', '/zhTW-overlay.js'],
    en: ['/en.js', '/en-overlay.js'],
    fr: ['/fr.js', '/fr-overlay.js'],
    ja: ['/ja.js', '/ja-overlay.js'],
    ru: ['/ru.js', '/ru-overlay.js'],
    vi: ['/vi.js', '/vi-overlay.js'],
  }
  const boot = new Function(
    'window',
    'document',
    'localStorage',
    'navigator',
    'fetch',
    script?.replace('/* locale-hints */ {}', JSON.stringify(files)) ?? ''
  )

  it.each([
    ['zhCN', 'en-US'],
    [null, 'zh-CN'],
    ['zhTW', 'zh-CN'],
    [null, 'zh-TW'],
    [null, 'en-US'],
    ['fr', 'en-US'],
    [null, 'ja-JP'],
    ['ru', 'en-US'],
    [null, 'vi-VN'],
  ])('hints only the initial language for %s and %s', (stored, browser) => {
    const doc = document.implementation.createHTMLDocument()
    boot(
      { location: { pathname: '/pricing/model%2Fname' } },
      doc,
      { getItem: () => stored },
      { languages: [browser] },
      async () => ({ ok: false })
    )
    const code = resolveInitialLanguage(stored, [browser])
    const links = doc.querySelectorAll<HTMLLinkElement>('link[rel="preload"]')
    expect(
      Array.from(links, (link) => [link.as, link.getAttribute('href')])
    ).toEqual([
      ['script', `/${code}.js`],
      ['script', `/${code}-overlay.js`],
    ])
  })

  it.each([
    ['/pricing', 'zhCN'],
    ['/pricing/one/two', 'en'],
    ['/pricing/model', 'https://example.invalid/remote.js'],
  ])('skips hints for %s with preference %s', (pathname, stored) => {
    const doc = document.implementation.createHTMLDocument()
    boot(
      { location: { pathname } },
      doc,
      { getItem: () => stored },
      { languages: ['zh-CN'] },
      async () => ({ ok: false })
    )
    expect(doc.querySelector('link')).toBeNull()
  })
})
// APIDUO:plaza-prefetch:END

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
