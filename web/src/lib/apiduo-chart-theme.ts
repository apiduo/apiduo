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
import type { ITheme } from '@visactor/vchart'

import { isApiduoSiteTemplate } from '@/features/apiduo-appearance/template'
import type { ApiduoSiteTemplateId } from '@/features/apiduo-appearance/types'

type VChartThemeManager = (typeof import('@visactor/vchart'))['ThemeManager']

type TemplateChartId = Exclude<ApiduoSiteTemplateId, 'classic'>

/**
 * VChart palettes for the site templates.
 *
 * The colours live in `styles/apiduo-tech.css` as `--ap-chart-1..10`, so every
 * template keeps one source of truth: toggling templates or light/dark swaps
 * the CSS variables, and the chart reads them back on the next render. The
 * base maps below only fill in the parts VChart's `palette` object needs that
 * the stylesheet does not expose as a raw variable.
 *
 * Classic has no entry: it keeps VChart's own light/dark themes untouched.
 */
const BASE_DARK_PALETTE: Record<string, string> = {
  shadowColor: 'rgba(0, 0, 0, 0.35)',
  disableFontColor: '#4d5678',
  dataZoomChartColor: '#4d5678',
  scrollBarSliderColor: 'rgba(255, 255, 255, 0.3)',
}

const BASE_LIGHT_PALETTE: Record<string, string> = {
  shadowColor: 'rgba(17, 20, 43, 0.08)',
  disableFontColor: '#b4bad4',
  dataZoomChartColor: '#c3c8dd',
  scrollBarSliderColor: 'rgba(17, 20, 43, 0.25)',
}

const paletteCache = new Map<string, string[]>()

function activeTemplate(): TemplateChartId | null {
  if (typeof document === 'undefined') return null
  const value = document.body?.getAttribute('data-ap-template')
  if (!value || !isApiduoSiteTemplate(value)) return null
  if (value === 'classic') return null
  return value
}

function isDarkMode(): boolean {
  return (
    typeof document !== 'undefined' &&
    document.documentElement.classList.contains('dark')
  )
}

function readVar(name: string): string {
  if (typeof document === 'undefined') return ''
  return getComputedStyle(document.body).getPropertyValue(name).trim()
}

function templatePalette(
  template: TemplateChartId,
  dark: boolean
): string[] | null {
  const key = `${template}:${dark ? 'dark' : 'light'}`
  const cached = paletteCache.get(key)
  if (cached) return cached

  const colors: string[] = []
  for (let index = 1; index <= 10; index += 1) {
    const value = readVar(`--ap-chart-${index}`)
    if (value) colors.push(value)
  }
  if (colors.length === 0) return null
  paletteCache.set(key, colors)
  return colors
}

/** Test seam: drop cached readings between test cases. */
export function resetApiduoChartThemeCache() {
  paletteCache.clear()
}

/**
 * Series colours when a site template is active, or `null` for classic.
 *
 * `domainLength` decides the width of the palette: up to ten distinct hues,
 * then the same hues repeated at reduced alpha (VChart's alternating scheme
 * for packed legends).
 */
export function getApiduoChartPalette(domainLength: number): string[] | null {
  const template = activeTemplate()
  if (!template) return null
  const palette = templatePalette(template, isDarkMode())
  if (!palette) return null
  if (domainLength <= palette.length) return palette
  return palette.flatMap((color) => [color, `${color}99`])
}

function paletteOverrides(mode: 'dark' | 'light'): Record<string, string> {
  const base = mode === 'dark' ? BASE_DARK_PALETTE : BASE_LIGHT_PALETTE
  const card = readVar('--ap-card')
  const pop = readVar('--ap-pop')
  const fg = readVar('--ap-fg')
  const dim = readVar('--ap-dim')
  const line = readVar('--ap-line')
  const lineStrong = readVar('--ap-line-strong')
  const primary = readVar('--ap-primary')
  const danger = readVar('--ap-danger')
  const warning = readVar('--ap-warning')
  const success = readVar('--ap-success')
  const info = readVar('--ap-info')

  const explicit: Record<string, string> = {
    backgroundColor: card,
    popupBackgroundColor: pop,
    hoverBackgroundColor: pop,
    sliderRailColor: pop,
    sliderHandleColor: card,
    sliderTrackColor: primary,
    playerControllerColor: primary,
    primaryFontColor: fg,
    secondaryFontColor: dim,
    tertiaryFontColor: dim,
    axisLabelFontColor: dim,
    disableFontColor: dim,
    axisMarkerFontColor: fg,
    axisMarkerBackgroundColor: card,
    markLabelBackgroundColor: pop,
    markLineStrokeColor: dim,
    axisGridColor: line,
    axisDomainColor: lineStrong,
    dataZoomHandleStrokeColor: dim,
    dataZoomChartColor: lineStrong,
    dangerColor: danger,
    warningColor: warning,
    successColor: success,
    infoColor: info,
    emptyCircleColor: lineStrong,
    linearProgressTrackColor: pop,
    borderColor: lineStrong,
  }

  const result: Record<string, string> = { ...base }
  for (const [key, value] of Object.entries(explicit)) {
    if (value) result[key] = value
  }
  return result
}

/**
 * Applies the template's VChart theme (or delegates to the built-in theme for
 * classic). Registering is lazy: nothing from VChart is imported here except
 * types, so the main bundle stays small.
 */
export function applyApiduoChartTheme(
  ThemeManager: VChartThemeManager,
  mode: 'dark' | 'light'
) {
  const template = activeTemplate()
  const palette = template ? templatePalette(template, mode === 'dark') : null
  if (!template || !palette) {
    ThemeManager.setCurrentTheme(mode)
    return
  }

  const name = `apiduo-${template}-${mode}`
  if (!ThemeManager.themeExist(name)) {
    const base = ThemeManager.getTheme(mode) as ITheme | undefined
    const baseScheme = (base?.colorScheme?.default ?? {}) as Record<
      string,
      unknown
    >
    const basePalette = (baseScheme.palette ?? {}) as Record<string, string>
    const theme = {
      ...base,
      name,
      type: mode,
      colorScheme: {
        ...base?.colorScheme,
        default: {
          ...baseScheme,
          dataScheme: [
            { maxDomainLength: 10, scheme: palette },
            { scheme: palette.flatMap((color) => [color, `${color}99`]) },
          ],
          palette: {
            ...basePalette,
            ...paletteOverrides(mode),
          },
        },
      },
    } as Partial<ITheme>
    ThemeManager.registerTheme(name, theme)
  }
  ThemeManager.setCurrentTheme(name)
}
