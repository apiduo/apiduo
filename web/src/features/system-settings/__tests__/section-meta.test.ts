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
import type { TFunction } from 'i18next'
import { describe, expect, test } from 'vitest'

import { SYSTEM_SETTINGS_VIEW } from '@/components/layout/config/system-settings.config'
import { Route as PolicyIndexRoute } from '@/routes/_authenticated/system-settings/request-policies/index'

import * as auth from '../auth/section-registry'
import * as billing from '../billing/section-registry'
import * as content from '../content/section-registry'
import * as models from '../models/section-registry'
import * as operations from '../operations/section-registry'
import * as policy from '../request-policies/section-registry'
import * as meta from '../section-meta'
import * as security from '../security/section-registry'
import * as site from '../site/section-registry'

const t = ((key: string) => key) as TFunction

describe('system settings navigation matches the page registries', () => {
  test('auth preserves IDs, default and navigation', () => {
    expect(meta.AUTH_SECTION_IDS).toEqual(auth.AUTH_SECTION_IDS)
    expect(meta.AUTH_DEFAULT_SECTION).toBe(auth.AUTH_DEFAULT_SECTION)
    expect(meta.getAuthSectionNavItems(t)).toEqual(
      auth.getAuthSectionNavItems(t)
    )
  })

  test('billing preserves IDs, default and navigation', () => {
    const badges = { 'model-pricing': '3' }
    expect(meta.BILLING_SECTION_IDS).toEqual(billing.BILLING_SECTION_IDS)
    expect(meta.BILLING_DEFAULT_SECTION).toBe(billing.BILLING_DEFAULT_SECTION)
    expect(meta.getBillingSectionNavItems(t, badges)).toEqual(
      billing.getBillingSectionNavItems(t, badges)
    )
  })

  test('content preserves IDs, default and navigation', () => {
    expect(meta.CONTENT_SECTION_IDS).toEqual(content.CONTENT_SECTION_IDS)
    expect(meta.CONTENT_DEFAULT_SECTION).toBe(content.CONTENT_DEFAULT_SECTION)
    expect(meta.getContentSectionNavItems(t)).toEqual(
      content.getContentSectionNavItems(t)
    )
  })

  test('models preserves IDs, default and navigation', () => {
    expect(meta.MODELS_SECTION_IDS).toEqual(models.MODELS_SECTION_IDS)
    expect(meta.MODELS_DEFAULT_SECTION).toBe(models.MODELS_DEFAULT_SECTION)
    expect(meta.getModelsSectionNavItems(t)).toEqual(
      models.getModelsSectionNavItems(t)
    )
  })

  test('operations preserves IDs, default and navigation', () => {
    expect(meta.OPERATIONS_SECTION_IDS).toEqual(
      operations.OPERATIONS_SECTION_IDS
    )
    expect(meta.OPERATIONS_DEFAULT_SECTION).toBe(
      operations.OPERATIONS_DEFAULT_SECTION
    )
    expect(meta.getOperationsSectionNavItems(t)).toEqual(
      operations.getOperationsSectionNavItems(t)
    )
  })

  test('request-policies preserves IDs, default and navigation', () => {
    expect(meta.POLICY_SECTION_IDS).toEqual(policy.POLICY_SECTION_IDS)
    // The policy registry does not export its default. Its index route redirects there.
    expect(PolicyIndexRoute.options.beforeLoad).toThrow(
      expect.objectContaining({
        options: expect.objectContaining({
          params: { section: meta.POLICY_DEFAULT_SECTION },
        }),
      })
    )
    expect(meta.getPolicySectionNavItems(t)).toEqual(
      policy.getPolicySectionNavItems(t)
    )
  })

  test('security preserves IDs, default and navigation', () => {
    expect(meta.SECURITY_SECTION_IDS).toEqual(security.SECURITY_SECTION_IDS)
    expect(meta.SECURITY_DEFAULT_SECTION).toBe(
      security.SECURITY_DEFAULT_SECTION
    )
    expect(meta.getSecuritySectionNavItems(t)).toEqual(
      security.getSecuritySectionNavItems(t)
    )
  })

  test('site preserves IDs, default and navigation', () => {
    expect(meta.SITE_SECTION_IDS).toEqual(site.SITE_SECTION_IDS)
    expect(meta.SITE_DEFAULT_SECTION).toBe(site.SITE_DEFAULT_SECTION)
    expect(meta.getSiteSectionNavItems(t)).toEqual(
      site.getSiteSectionNavItems(t)
    )
  })

  test('splits site sections between Site & Branding and Extensions', () => {
    const [group] = SYSTEM_SETTINGS_VIEW.getNavGroups(t, {})
    const siteUrls = group.items
      .find((item) => item.title === 'Site & Branding')
      ?.items?.map((item) => item.url)
    const extensionUrls = group.items
      .find((item) => item.title === 'Extensions')
      ?.items?.map((item) => item.url)
    expect(siteUrls).toEqual([
      '/system-settings/site/system-info',
      '/system-settings/site/header-navigation',
      '/system-settings/site/sidebar-modules',
    ])
    expect(extensionUrls).toEqual(
      site
        .getSiteSectionNavItems(t)
        .map((item) => item.url)
        .filter((url) => !siteUrls?.includes(url))
    )
  })
})
