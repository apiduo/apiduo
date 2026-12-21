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
export type PlazaBanner = {
  light?: string
  dark?: string
}

export type PlazaBannerLayer = {
  theme: 'light' | 'dark' | 'both'
  src: string
}

/**
 * Bundled artwork used when the operator leaves both URLs empty. WebP keeps
 * both variants under ~35 KB each (2172×724, 3:1) so shipping the default as
 * real art costs less than one uncompressed screenshot.
 */
export const BUILTIN_PLAZA_BANNER: PlazaBanner = {
  light: '/plaza/banner-light.webp',
  dark: '/plaza/banner-dark.webp',
}

const MAX_BANNER_URL_LENGTH = 2048

/**
 * Trims and checks an operator-configured banner URL.
 *
 * Mirrors NormalizePlazaBannerURL in setting/console_setting/plaza_banner.go:
 * the value is rendered into an `<img src>` on the public page, so anything
 * that is not an absolute http(s) URL is dropped instead of being trusted.
 */
export function sanitizePlazaBannerUrl(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined
  const trimmed = value.trim()
  if (trimmed === '' || trimmed.length > MAX_BANNER_URL_LENGTH) return undefined
  if (/\s/.test(trimmed)) return undefined
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return undefined
    }
    if (!parsed.hostname) return undefined
    return trimmed
  } catch {
    return undefined
  }
}

/** True when the field is empty or a valid absolute http(s) URL. */
export function isValidPlazaBannerUrl(value: string): boolean {
  return value.trim() === '' || sanitizePlazaBannerUrl(value) !== undefined
}

/**
 * Effective light/dark URLs for the banner.
 *
 * - a custom light image applies to both themes unless a dark image overrides it
 * - a custom dark image only replaces the dark theme; light falls back
 * - both empty use the supplied built-in fallback (the bundled aurora artwork)
 */
export function resolvePlazaBannerUrls(
  banner: PlazaBanner | null | undefined,
  fallback: PlazaBanner = {}
): PlazaBanner {
  const light = sanitizePlazaBannerUrl(banner?.light)
  const dark = sanitizePlazaBannerUrl(banner?.dark)
  if (light) {
    return { light, dark: dark ?? light }
  }
  if (dark) {
    return { light: fallback.light, dark }
  }
  return { light: fallback.light, dark: fallback.dark }
}

/**
 * Layers the hero should paint for the current configuration.
 *
 * Both distinct images become a light layer hidden under `.dark` plus a dark
 * layer only shown under `.dark`; a single effective image is shown in both.
 */
export function plazaBannerLayers(
  banner: PlazaBanner | null | undefined,
  fallback: PlazaBanner = {}
): PlazaBannerLayer[] {
  const { light, dark } = resolvePlazaBannerUrls(banner, fallback)
  if (light && dark) {
    if (light === dark) return [{ theme: 'both', src: light }]
    return [
      { theme: 'light', src: light },
      { theme: 'dark', src: dark },
    ]
  }
  if (light) return [{ theme: 'both', src: light }]
  if (dark) return [{ theme: 'dark', src: dark }]
  return []
}
