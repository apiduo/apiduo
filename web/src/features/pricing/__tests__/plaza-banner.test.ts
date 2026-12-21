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
import { describe, expect, test } from 'vitest'

import {
  BUILTIN_PLAZA_BANNER,
  isValidPlazaBannerUrl,
  plazaBannerLayers,
  resolvePlazaBannerUrls,
  sanitizePlazaBannerUrl,
} from '../lib/plaza-banner'

describe('plaza banner urls', () => {
  test('accepts absolute http(s) URLs and trims whitespace', () => {
    expect(sanitizePlazaBannerUrl(' https://cdn.example.com/light.webp ')).toBe(
      'https://cdn.example.com/light.webp'
    )
    expect(sanitizePlazaBannerUrl('http://127.0.0.1:8080/dark.png')).toBe(
      'http://127.0.0.1:8080/dark.png'
    )
    expect(isValidPlazaBannerUrl('')).toBe(true)
    expect(isValidPlazaBannerUrl('  ')).toBe(true)
  })

  test.each([
    'javascript:alert(1)',
    'data:image/png;base64,AAAA',
    'ftp://cdn.example.com/hero.png',
    '//cdn.example.com/hero.png',
    'cdn.example.com/hero.png',
    'https://cdn.example.com/a b.png',
    'https://',
    `https://cdn.example.com/${'a'.repeat(2048)}`,
  ])('drops unsafe or malformed URL %s', (raw) => {
    expect(sanitizePlazaBannerUrl(raw)).toBeUndefined()
    expect(isValidPlazaBannerUrl(raw)).toBe(false)
  })

  test('renders separate light and dark layers when both are configured', () => {
    expect(
      plazaBannerLayers({
        light: 'https://cdn.example.com/light.webp',
        dark: 'https://cdn.example.com/dark.webp',
      })
    ).toEqual([
      { theme: 'light', src: 'https://cdn.example.com/light.webp' },
      { theme: 'dark', src: 'https://cdn.example.com/dark.webp' },
    ])
  })

  test('dark falls back to the light image when only light is set', () => {
    expect(
      plazaBannerLayers({ light: 'https://cdn.example.com/light.webp' })
    ).toEqual([{ theme: 'both', src: 'https://cdn.example.com/light.webp' }])
  })

  test('dark-only leaves the light theme on the default background', () => {
    expect(
      plazaBannerLayers({ dark: 'https://cdn.example.com/dark.webp' })
    ).toEqual([{ theme: 'dark', src: 'https://cdn.example.com/dark.webp' }])
  })

  test('returns no layers when both are empty or invalid', () => {
    expect(plazaBannerLayers(undefined)).toEqual([])
    expect(
      plazaBannerLayers({ light: '', dark: 'javascript:alert(1)' })
    ).toEqual([])
  })

  test('uses the bundled aurora artwork when nothing is configured', () => {
    expect(plazaBannerLayers(undefined, BUILTIN_PLAZA_BANNER)).toEqual([
      { theme: 'light', src: '/plaza/banner-light.webp' },
      { theme: 'dark', src: '/plaza/banner-dark.webp' },
    ])
    expect(resolvePlazaBannerUrls(undefined, BUILTIN_PLAZA_BANNER)).toEqual({
      light: '/plaza/banner-light.webp',
      dark: '/plaza/banner-dark.webp',
    })
  })

  test('a dark-only override keeps the built-in light artwork', () => {
    expect(
      plazaBannerLayers(
        { dark: 'https://cdn.example.com/dark.webp' },
        BUILTIN_PLAZA_BANNER
      )
    ).toEqual([
      { theme: 'light', src: '/plaza/banner-light.webp' },
      { theme: 'dark', src: 'https://cdn.example.com/dark.webp' },
    ])
  })

  test('a light override replaces both themes until dark overrides it', () => {
    expect(
      resolvePlazaBannerUrls(
        { light: 'https://cdn.example.com/light.webp' },
        BUILTIN_PLAZA_BANNER
      )
    ).toEqual({
      light: 'https://cdn.example.com/light.webp',
      dark: 'https://cdn.example.com/light.webp',
    })
    expect(
      plazaBannerLayers(
        {
          light: 'https://cdn.example.com/light.webp',
          dark: 'https://cdn.example.com/dark.webp',
        },
        BUILTIN_PLAZA_BANNER
      )
    ).toEqual([
      { theme: 'light', src: 'https://cdn.example.com/light.webp' },
      { theme: 'dark', src: 'https://cdn.example.com/dark.webp' },
    ])
  })
})
