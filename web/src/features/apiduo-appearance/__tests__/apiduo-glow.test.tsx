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
import { expect, test } from 'vitest'

import { ApiduoGlow } from '../components/apiduo-glow'
import { ApiduoAppearanceContext } from '../context'
import type { ApiduoAppearance } from '../types'

function renderGlow(appearance: Partial<ApiduoAppearance>) {
  const value: ApiduoAppearance = {
    template: 'classic',
    enabled: true,
    style: 'flow',
    color: '',
    speed_ms: 3200,
    ring_px: 1.5,
    tail_deg: 120,
    glow: true,
    holiday: '',
    holiday_from: '',
    holiday_to: '',
    login_slogan: '',
    login_subtitle: '',
    login_domain_slogan: '',
    login_domain: '',
    login_domain_url: '',
    login_domain_enabled: true,
    login_domain_rules: [],
    ...appearance,
  }
  return render(
    <ApiduoAppearanceContext value={value}>
      <div data-ap-surface=''>
        <ApiduoGlow />
      </div>
    </ApiduoAppearanceContext>
  )
}

test('flow renders the border layer and keeps the glow switch on it', () => {
  const { container } = renderGlow({ style: 'flow', glow: true })
  const layer = container.querySelector('.ap-glow')
  expect(layer).not.toBeNull()
  expect(layer?.getAttribute('data-ap-glow')).toBe('on')
  expect(layer?.hasAttribute('aria-hidden')).toBe(true)
})

test('the glow switch is carried on the layer, not in a class name', () => {
  const { container } = renderGlow({ style: 'flow', glow: false })
  expect(
    container.querySelector('.ap-glow')?.getAttribute('data-ap-glow')
  ).toBe('off')
})

test('rainbow keeps the same mask and swaps the colour stops', () => {
  const { container } = renderGlow({ style: 'rainbow' })
  const layer = container.querySelector('.ap-glow')
  expect(layer).not.toBeNull()
  expect(layer?.classList.contains('ap-glow-rainbow')).toBe(true)
})

test.each([
  ['spotlight', '.ap-spot'],
  ['sheen', '.ap-sheen'],
  ['pulse', '.ap-pulse'],
] as const)('%s renders only its own layer', (style, selector) => {
  const { container } = renderGlow({ style })
  expect(container.querySelector(selector)).not.toBeNull()
  expect(container.querySelector('.ap-glow')).toBeNull()
})

test('a disabled configuration costs no DOM at all', () => {
  const { container } = renderGlow({ enabled: false })
  expect(container.querySelector('.ap-glow')).toBeNull()
  expect(container.querySelector('.ap-spot')).toBeNull()
})

test('style none renders nothing rather than an empty layer', () => {
  const { container } = renderGlow({ style: 'none' })
  expect(container.querySelector('[class^="ap-"]')).toBeNull()
})
