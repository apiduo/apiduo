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
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import {
  applyApiduoChartTheme,
  getApiduoChartPalette,
  resetApiduoChartThemeCache,
} from '../apiduo-chart-theme'

type ChartThemeManager = Parameters<typeof applyApiduoChartTheme>[0]

const NEON = ['#22d3ee', '#ff2d95', '#a78bfa', '#a3e635', '#fbbf24']

function createThemeManager() {
  const registered = new Map<string, unknown>()
  const themeManager = {
    themeExist: vi.fn((name: string) => registered.has(name)),
    getTheme: vi.fn(() => ({
      name: 'dark',
      colorScheme: {
        default: {
          dataScheme: [{ scheme: ['#000000'] }],
          palette: { backgroundColor: '#202226' },
        },
      },
    })),
    registerTheme: vi.fn((name: string, theme: unknown) => {
      registered.set(name, theme)
    }),
    setCurrentTheme: vi.fn(),
  }
  return { themeManager, registered }
}

const VARS = [
  '--ap-chart-1',
  '--ap-chart-2',
  '--ap-chart-3',
  '--ap-chart-4',
  '--ap-chart-5',
  '--ap-card',
  '--ap-pop',
  '--ap-fg',
  '--ap-dim',
  '--ap-line',
  '--ap-line-strong',
  '--ap-primary',
]

function setNeonVars() {
  document.body.style.setProperty('--ap-chart-1', '#22d3ee')
  document.body.style.setProperty('--ap-chart-2', '#ff2d95')
  document.body.style.setProperty('--ap-chart-3', '#a78bfa')
  document.body.style.setProperty('--ap-chart-4', '#a3e635')
  document.body.style.setProperty('--ap-chart-5', '#fbbf24')
  document.body.style.setProperty('--ap-card', '#0a0d1a')
  document.body.style.setProperty('--ap-pop', '#0f1326')
  document.body.style.setProperty('--ap-fg', '#eafcff')
  document.body.style.setProperty('--ap-dim', '#7f99b5')
  document.body.style.setProperty('--ap-line', 'rgba(34,211,238,0.16)')
  document.body.style.setProperty('--ap-line-strong', 'rgba(34,211,238,0.42)')
  document.body.style.setProperty('--ap-primary', '#22d3ee')
}

function clearVars() {
  for (const name of VARS) document.body.style.removeProperty(name)
}

beforeEach(() => {
  document.body.removeAttribute('data-ap-template')
  document.documentElement.classList.remove('dark')
  clearVars()
  resetApiduoChartThemeCache()
})

afterEach(() => {
  document.body.removeAttribute('data-ap-template')
  document.documentElement.classList.remove('dark')
  clearVars()
  resetApiduoChartThemeCache()
})

describe('site template chart theme', () => {
  test('classic delegates to the built-in VChart theme', () => {
    const { themeManager } = createThemeManager()
    applyApiduoChartTheme(themeManager as unknown as ChartThemeManager, 'dark')

    expect(themeManager.setCurrentTheme).toHaveBeenCalledWith('dark')
    expect(themeManager.registerTheme).not.toHaveBeenCalled()
    expect(getApiduoChartPalette(10)).toBeNull()
  })

  test('template reads its palette from the CSS variables and registers once', () => {
    document.body.setAttribute('data-ap-template', 'neon')
    document.documentElement.classList.add('dark')
    setNeonVars()
    const { themeManager, registered } = createThemeManager()

    applyApiduoChartTheme(themeManager as unknown as ChartThemeManager, 'dark')
    applyApiduoChartTheme(themeManager as unknown as ChartThemeManager, 'dark')

    expect(themeManager.registerTheme).toHaveBeenCalledTimes(1)
    expect(themeManager.setCurrentTheme).toHaveBeenCalledWith(
      'apiduo-neon-dark'
    )
    const theme = registered.get('apiduo-neon-dark') as {
      colorScheme: { default: { palette: Record<string, string> } }
    }
    expect(theme.colorScheme.default.palette.backgroundColor).toBe('#0a0d1a')
    expect(getApiduoChartPalette(5)).toEqual(NEON)
    expect(getApiduoChartPalette(10)).toHaveLength(10)
  })

  test('falls back to the built-in theme when the stylesheet vars are absent', () => {
    document.body.setAttribute('data-ap-template', 'glass')
    const { themeManager } = createThemeManager()

    applyApiduoChartTheme(themeManager as unknown as ChartThemeManager, 'light')

    expect(themeManager.setCurrentTheme).toHaveBeenCalledWith('light')
    expect(themeManager.registerTheme).not.toHaveBeenCalled()
    expect(getApiduoChartPalette(5)).toBeNull()
  })
})
