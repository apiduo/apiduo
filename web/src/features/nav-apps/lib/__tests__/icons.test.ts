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
import { render } from '@testing-library/react'
import { createElement } from 'react'
import { describe, expect, it } from 'vitest'

import {
  NAV_APP_ICONS,
  NAV_APP_ICON_GROUPS,
  NAV_APP_ICON_OPTIONS,
  navAppIcon,
  navAppIconLabel,
} from '../icons'

describe('icon choices', () => {
  it('renders a non-empty GitHub path in the preset SVG viewport', () => {
    const { getByRole } = render(
      createElement(navAppIcon('github'), { className: 'size-4' })
    )
    const svg = getByRole('img')
    expect(svg).toHaveAttribute('viewBox', '0 0 24 24')
    expect(svg).toHaveClass('size-4')
    expect(svg.querySelector('path')?.getAttribute('d')).toBeTruthy()
  })

  it('resolves brand icons from the closed map', () => {
    expect(navAppIcon('github')).toBe(NAV_APP_ICONS.github)
    expect(navAppIcon('claude')).toBe(NAV_APP_ICONS.claude)
    expect(navAppIcon('clickhouse')).toBe(NAV_APP_ICONS.clickhouse)
  })

  it('falls back to the globe for a name that is not in the map', () => {
    // Simple Icons 5.7 dropped the OpenAI and Slack trademarks; those names
    // must degrade to the neutral icon, never render nothing.
    expect(navAppIcon('openai')).toBe(navAppIcon('definitely-not-an-icon'))
    expect(navAppIcon('slack')).toBe(navAppIcon('definitely-not-an-icon'))
  })

  it('groups cover every option exactly once', () => {
    const names = NAV_APP_ICON_GROUPS.flatMap((group) => [...group.names])
    expect(new Set(names).size).toBe(names.length)
    expect([...names].sort()).toEqual([...NAV_APP_ICON_OPTIONS].sort())
  })

  it('shows readable labels instead of raw slugs', () => {
    expect(navAppIconLabel('openrouter')).toBe('OpenRouter')
    expect(navAppIconLabel('book-open')).toBe('Book Open')
  })
})
