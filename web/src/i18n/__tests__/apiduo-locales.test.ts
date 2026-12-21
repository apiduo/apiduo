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
import { globSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

import i18n from 'i18next'
import {
  afterAll,
  afterEach,
  beforeAll,
  describe,
  expect,
  test,
  vi,
} from 'vitest'

import { loadLocaleResources, resolveInitialLanguage } from '../load-locale'

/**
 * The apiduo overlay only stays cheap if the upstream locale files stay clean.
 *
 * `load-locale.ts` merges `apiduo/<lang>.json` into `locales/<lang>.json` at load
 * time, and the overlay wins. That split stops paying the moment a phrase is
 * added to an upstream file again: the next rebase conflicts on that line, which
 * is exactly what the split exists to prevent. Both failure modes below are
 * silent at runtime, so they are pinned here.
 */
const ROOT = process.cwd()
const LANGS = ['en', 'zh', 'zh-TW', 'fr', 'ru', 'ja', 'vi']

function translation(rel: string): Record<string, string> {
  return JSON.parse(readFileSync(join(ROOT, rel), 'utf8')).translation
}

function mergedTranslation(lang: string): Record<string, string> {
  return {
    ...translation(`src/i18n/locales/${lang}.json`),
    ...translation(`src/i18n/apiduo/${lang}.json`),
  }
}

describe('apiduo locale overlays', () => {
  const english = mergedTranslation('en')

  test.each(LANGS)('%s contains every merged English key', (lang) => {
    const merged = mergedTranslation(lang)
    expect(
      Object.keys(english).filter((key) => !Object.hasOwn(merged, key))
    ).toEqual([])
  })

  // A key missing in every language is invisible when comparing dictionaries.
  test.each([
    ...[
      'appearance',
      'coding-plan',
      'discount',
      'login',
      'marks',
      'mcp',
      'playground',
    ].map((feature) => `src/features/apiduo-${feature}/**/*.{js,jsx,ts,tsx}`),
    // The personal discount editor is also used by the user management drawer.
    'src/features/users/components/users-mutate-drawer.tsx',
  ])('English covers the literal translation keys in %s', (pattern) => {
    const files = globSync(pattern, {
      cwd: ROOT,
      exclude: ['**/__tests__/**', '**/*.test.*'],
    })
    expect(files.length).toBeGreaterThan(0)
    const missing = new Set<string>()
    for (const file of files) {
      const source = readFileSync(join(ROOT, file), 'utf8')
      for (const [, literal] of source.matchAll(
        /\bt\(\s*'((?:[^'\\\n]|\\.)*)'\s*[,)]/g
      )) {
        const key = literal.replaceAll(/\\(['\\])/g, '$1')
        if (!Object.hasOwn(english, key)) missing.add(`${file}: ${key}`)
      }
    }
    expect([...missing]).toEqual([])
  })

  test('the english overlay is the source string, never a translation', () => {
    // A translated value in en.json renders Chinese on the English console.
    // That already happened once while this overlay was being assembled from
    // the working tree, so it is now a hard rule rather than a review note.
    //
    // `useMcpCopy()` looks up `mcp.<source>` and falls back to a Chinese
    // FALLBACK map, so an MCP entry must repeat the source string *without*
    // the prefix. Comparing against the raw key would force the console to
    // render "mcp.Default priority".
    const en = translation('src/i18n/apiduo/en.json')
    const translated = Object.entries(en).filter(
      ([key, value]) => value !== key.replace(/^mcp\./, '')
    )
    expect(translated).toEqual([])
  })

  test('an overlay repeats an upstream key only to change its wording', () => {
    // Same value as upstream means the overlay entry does nothing but create a
    // second place to edit the same phrase. Changing the wording is legitimate:
    // it covers upstream gaps such as an untranslated string.
    for (const lang of LANGS) {
      const overlay = translation(`src/i18n/apiduo/${lang}.json`)
      const upstream = translation(`src/i18n/locales/${lang}.json`)
      const redundant = Object.keys(overlay).filter(
        (key) => key in upstream && overlay[key] === upstream[key]
      )
      expect({ lang, redundant }).toEqual({ lang, redundant: [] })
    }
  })
})

describe('on-demand interface languages', () => {
  const previous = localStorage.getItem('i18nextLng')
  let initiallyLoaded: string[]

  beforeAll(async () => {
    localStorage.setItem('i18nextLng', 'zh-HK')
    const { i18nReady, resources } = await import('../config')
    await i18nReady
    initiallyLoaded = Object.keys(resources)
  })

  afterEach(async () => {
    vi.doUnmock('../locales/ru.json')
    await i18n.changeLanguage('zhTW')
  })

  afterAll(() => {
    if (previous === null) localStorage.removeItem('i18nextLng')
    else localStorage.setItem('i18nextLng', previous)
  })

  test('loads only the stored language at startup', () => {
    expect(initiallyLoaded).toEqual(['zhTW'])
    expect(i18n.resolvedLanguage).toBe('zhTW')
    expect(i18n.t('Token Sticky')).toBe('權杖黏性')
  })

  test('merges the overlay before completing a language switch', async () => {
    const translate = await i18n.changeLanguage('zh-CN')
    expect(translate('Token Sticky')).toBe('令牌粘性')
    const zh = await loadLocaleResources('zhCN')
    expect(zh.translation['Token Sticky']).toBe('令牌粘性')
    expect(i18n.resolvedLanguage).toBe('zhCN')
  })

  test('keeps the latest choice when switching back during a download', async () => {
    const pending = i18n.changeLanguage('fr-FR')
    await i18n.changeLanguage('zhTW')
    await pending
    expect(i18n.resolvedLanguage).toBe('zhTW')
    expect(i18n.t('Token Sticky')).toBe('權杖黏性')
  })

  test('falls back to English when a language chunk fails', async () => {
    vi.doMock('../locales/ru.json', () => {
      throw new Error('Chunk unavailable')
    })
    await i18n.changeLanguage('ru')
    expect(i18n.resolvedLanguage).toBe('en')
    expect(i18n.t('mcp.Default priority')).toBe('Default priority')
  })
})

describe('initial interface language', () => {
  test.each([
    ['fr-FR', ['en-US'], 'fr'],
    ['zhCN', ['zh-TW'], 'zhCN'],
    [null, ['zh-TW'], 'zhTW'],
    [null, ['zh-HK'], 'zhTW'],
    [null, ['zh-Hans'], 'zhCN'],
    [null, ['fr-FR'], 'fr'],
    [null, ['en-US', 'ja'], 'en'],
    [null, ['ru-RU'], 'ru'],
    [null, ['ja-JP'], 'ja'],
    ['unknown', ['de', 'vi-VN'], 'vi'],
    ['unknown', ['de-DE'], 'en'],
  ] as const)('resolves %s then %j to %s', (stored, languages, expected) => {
    expect(resolveInitialLanguage(stored, languages)).toBe(expected)
  })
})
