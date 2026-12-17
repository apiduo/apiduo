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
import { afterEach, describe, expect, it } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import {
  codingPlanPath,
  currentCodingSurface,
  defaultAuthenticatedPath,
  isCodingSurfacePathAllowed,
  resolveCodingSurface,
} from '../surface'

afterEach(() => {
  useSystemConfigStore.getState().setConfig({
    surface: 'full',
    codingPublicOrigin: '',
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
})

describe('coding surface helpers', () => {
  it('defaults unknown values to full', () => {
    expect(resolveCodingSurface(undefined)).toBe('full')
    expect(resolveCodingSurface(null)).toBe('full')
    expect(resolveCodingSurface('full')).toBe('full')
    expect(resolveCodingSurface('standalone')).toBe('full')
    expect(resolveCodingSurface('coding')).toBe('coding')
  })

  it('maps landing, console and admin paths per surface', () => {
    expect(codingPlanPath('full', 'landing')).toBe('/coding-plan')
    expect(codingPlanPath('full', 'console')).toBe('/coding-plan/console')
    expect(codingPlanPath('coding', 'landing')).toBe('/')
    expect(codingPlanPath('coding', 'console')).toBe('/console')
    expect(codingPlanPath('full', 'admin')).toBe(
      '/system-settings/site/coding-plan'
    )
    expect(codingPlanPath('coding', 'admin')).toBe(
      '/system-settings/site/coding-plan'
    )
  })

  it('changes the default landing after login only for coding surface', () => {
    expect(currentCodingSurface()).toBe('full')
    expect(defaultAuthenticatedPath()).toBe('/dashboard')

    useSystemConfigStore.getState().setConfig({ surface: 'coding' })
    expect(currentCodingSurface()).toBe('coding')
    expect(defaultAuthenticatedPath()).toBe('/console')
  })

  it('allows the coding facade whitelist and normalizes trailing slashes', () => {
    for (const path of [
      '/',
      '/console',
      '/console/',
      '/sign-in',
      '/sign-up',
      '/register',
      '/forgot-password',
      '/reset',
      '/oauth',
      '/oauth/github',
      '/otp',
      '/user/reset',
      '/security',
      '/security/',
      '/privacy-policy',
      '/user-agreement',
      '/setup',
      '/setup/',
      '/401',
      '/403',
      '/404',
      '/500',
      '/503',
      '/errors/not-found',
      '/system-settings/site/coding-plan',
      '/coding-plan',
      '/coding-plan/console',
    ]) {
      expect(isCodingSurfacePathAllowed(path), path).toBe(true)
    }
  })

  it('blocks the rest of the full console under coding surface', () => {
    for (const path of [
      '/wallet',
      '/playground',
      '/pricing',
      '/dashboard',
      '/dashboard/overview',
      '/usage-logs/common',
      '/keys',
      '/billing',
      '/channels',
      '/users',
      '/models/metadata',
      '/system-settings/site/plaza',
      '/system-settings/billing/payment',
      '/subscriptions',
      '/rankings',
      '/about',
      '/announcements',
    ]) {
      expect(isCodingSurfacePathAllowed(path), path).toBe(false)
    }
  })
})
