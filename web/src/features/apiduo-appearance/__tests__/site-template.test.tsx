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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { getApiduoAppearance } from '../api'
import { ApiduoSiteTemplate } from '../components/site-template'
import {
  APIDUO_SITE_TEMPLATE_ATTR,
  applySiteTemplate,
  isApiduoSiteTemplate,
} from '../template'

vi.mock('../api', () => ({
  getApiduoAppearance: vi.fn(),
}))

const mockGetApiduoAppearance = vi.mocked(getApiduoAppearance)

afterEach(() => {
  cleanup()
  document.body.removeAttribute(APIDUO_SITE_TEMPLATE_ATTR)
  vi.clearAllMocks()
})

test('isApiduoSiteTemplate accepts only the closed set', () => {
  expect(isApiduoSiteTemplate('tech-aurora')).toBe(true)
  expect(isApiduoSiteTemplate('classic')).toBe(true)
  expect(isApiduoSiteTemplate('neon')).toBe(true)
  expect(isApiduoSiteTemplate('glass')).toBe(true)
  expect(isApiduoSiteTemplate('swiss')).toBe(true)
  expect(isApiduoSiteTemplate('hud')).toBe(true)
  expect(isApiduoSiteTemplate('terminal')).toBe(true)
  expect(isApiduoSiteTemplate('bento')).toBe(true)
  expect(isApiduoSiteTemplate('brutal')).toBe(true)
  expect(isApiduoSiteTemplate('y2k')).toBe(true)
  expect(isApiduoSiteTemplate('enterprise')).toBe(true)
  expect(isApiduoSiteTemplate('christmas')).toBe(true)
  expect(isApiduoSiteTemplate('new-year')).toBe(true)
  expect(isApiduoSiteTemplate('neon-unknown')).toBe(false)
  expect(isApiduoSiteTemplate(undefined)).toBe(false)
})

test('applySiteTemplate writes the template attribute and clears it for classic', () => {
  applySiteTemplate('tech-aurora')
  expect(document.body.getAttribute(APIDUO_SITE_TEMPLATE_ATTR)).toBe(
    'tech-aurora'
  )

  applySiteTemplate('brutal')
  expect(document.body.getAttribute(APIDUO_SITE_TEMPLATE_ATTR)).toBe('brutal')

  applySiteTemplate('classic')
  expect(document.body.hasAttribute(APIDUO_SITE_TEMPLATE_ATTR)).toBe(false)
})

test('ApiduoSiteTemplate publishes the site template on body', async () => {
  mockGetApiduoAppearance.mockResolvedValue({
    success: true,
    message: '',
    data: {
      template: 'tech-aurora',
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
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })

  render(
    <QueryClientProvider client={client}>
      <ApiduoSiteTemplate />
    </QueryClientProvider>
  )

  await waitFor(() => {
    expect(document.body.getAttribute(APIDUO_SITE_TEMPLATE_ATTR)).toBe(
      'tech-aurora'
    )
  })
})
