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
  matchDomainRule,
  normalizeDomainHref,
  normalizeHostname,
  normalizeRuleHost,
  resolveDomainHref,
  resolveLoginSlogan,
  type LoginSloganDefaults,
} from '../slogan'

const defaults: LoginSloganDefaults = {
  slogan: 'All models, one direct API',
  subtitle: 'Multi-provider, multi-channel, multi-model aggregation',
  domainSlogan: "One API, that's AAPI",
  domain: 'aapi.cn',
}

describe('resolveLoginSlogan', () => {
  test('an older server / empty payload falls back to localized defaults', () => {
    expect(resolveLoginSlogan(undefined, defaults)).toEqual({
      slogan: 'All models, one direct API',
      subtitle: 'Multi-provider, multi-channel, multi-model aggregation',
      badge: {
        slogan: "One API, that's AAPI",
        label: 'aapi.cn',
        href: 'https://aapi.cn',
      },
    })
  })

  test('blank fields keep the default while filled fields override it', () => {
    const resolved = resolveLoginSlogan(
      {
        login_slogan: '  万模归一，API 直达  ',
        login_subtitle: '   ',
        login_domain_slogan: '',
        login_domain: ' api.example.com ',
        login_domain_url: '',
        login_domain_enabled: true,
      },
      defaults
    )
    expect(resolved.slogan).toBe('万模归一，API 直达')
    expect(resolved.subtitle).toBe(defaults.subtitle)
    expect(resolved.badge).toEqual({
      slogan: defaults.domainSlogan,
      label: 'api.example.com',
      href: 'https://api.example.com',
    })
  })

  test('turning the badge off hides both the slogan line and the domain', () => {
    const resolved = resolveLoginSlogan(
      {
        login_slogan: 'Custom',
        login_domain_enabled: false,
      },
      defaults
    )
    expect(resolved.slogan).toBe('Custom')
    expect(resolved.badge).toBeNull()
  })

  test('an explicit http(s) link wins over the derived one', () => {
    const resolved = resolveLoginSlogan(
      {
        login_domain_slogan: '一个 API，就是 AAPI',
        login_domain: 'aapi.cn',
        login_domain_url: 'https://docs.example.com/start',
        login_domain_enabled: true,
      },
      defaults
    )
    expect(resolved.badge?.href).toBe('https://docs.example.com/start')
  })

  test('a label that is not a domain renders as plain text without a link', () => {
    const resolved = resolveLoginSlogan(
      {
        login_domain_slogan: 'One key, every model',
        login_domain: 'AAPI',
        login_domain_url: '',
        login_domain_enabled: true,
      },
      defaults
    )
    expect(resolved.badge).toEqual({
      slogan: 'One key, every model',
      label: 'AAPI',
    })
  })

  test('an invalid configured link falls back to the derived link or none', () => {
    const resolved = resolveLoginSlogan(
      {
        login_domain: 'aapi.cn',
        login_domain_url: 'javascript:alert(1)',
        login_domain_enabled: true,
      },
      defaults
    )
    expect(resolved.badge?.href).toBe('https://aapi.cn')
  })
})

describe('domain link helpers', () => {
  test.each([
    ['https://aapi.cn', 'https://aapi.cn'],
    ['http://localhost:3000/x', 'http://localhost:3000/x'],
    ['javascript:alert(1)', ''],
    ['aapi.cn', ''],
    ['', ''],
    [undefined, ''],
  ])('normalizeDomainHref(%o) = %o', (input, expected) => {
    expect(normalizeDomainHref(input)).toBe(expected)
  })

  test.each([
    ['aapi.cn', '', 'https://aapi.cn'],
    ['api.example.com:8443', '', 'https://api.example.com:8443'],
    ['aapi.cn/docs', '', 'https://aapi.cn/docs'],
    ['aapi.cn', 'https://other.test', 'https://other.test'],
    ['not a domain', '', undefined],
    ['AAPI', '', undefined],
  ])('resolveDomainHref(%o, %o) = %o', (label, url, expected) => {
    expect(resolveDomainHref(label, url)).toBe(expected)
  })
})

describe('per-hostname rules', () => {
  test('an exact host overrides copy and leaves empty fields inheriting', () => {
    const resolved = resolveLoginSlogan(
      {
        login_slogan: '',
        login_subtitle: 'Global subtitle',
        login_domain_rules: [
          {
            host: 'aapi.cn',
            slogan: '万模归一，API 直达',
            domain_slogan: '一个 API，就是 AAPI',
            domain_label: 'aapi.cn',
          },
        ],
      },
      defaults,
      'aapi.cn'
    )
    expect(resolved.slogan).toBe('万模归一，API 直达')
    expect(resolved.subtitle).toBe('Global subtitle')
    expect(resolved.badge).toEqual({
      slogan: '一个 API，就是 AAPI',
      label: 'aapi.cn',
      href: 'https://aapi.cn',
    })
  })

  test('a viewer on another host keeps the site-wide copy', () => {
    const resolved = resolveLoginSlogan(
      {
        login_slogan: 'Site slogan',
        login_domain_rules: [{ host: 'aapi.cn', slogan: 'AAPI slogan' }],
      },
      defaults,
      'www.example.com'
    )
    expect(resolved.slogan).toBe('Site slogan')
    expect(resolved.badge?.label).toBe('aapi.cn')
  })

  test('case, port and trailing dot on the visitor host still match', () => {
    const resolved = resolveLoginSlogan(
      { login_domain_rules: [{ host: 'aapi.cn', slogan: 'Matched' }] },
      defaults,
      'AAPI.CN:8443'
    )
    expect(resolved.slogan).toBe('Matched')
  })

  test('an exact host wins over a wildcard; the longest wildcard wins', () => {
    const rules = [
      { host: '*.example.com', slogan: 'broad' },
      { host: '*.api.example.com', slogan: 'narrow' },
      { host: 'v2.api.example.com', slogan: 'exact' },
    ]
    const at = (hostname: string) =>
      resolveLoginSlogan({ login_domain_rules: rules }, defaults, hostname)
        .slogan
    expect(at('v2.api.example.com')).toBe('exact')
    expect(at('x.api.example.com')).toBe('narrow')
    expect(at('www.example.com')).toBe('broad')
    // Wildcards match subdomains only, never the apex itself.
    expect(at('example.com')).toBe(defaults.slogan)
  })

  test('rule badge switch overrides the site switch in both directions', () => {
    const hide = resolveLoginSlogan(
      {
        login_domain_enabled: true,
        login_domain_rules: [
          { host: 'aapi.cn', domain_enabled: false, slogan: 'x' },
        ],
      },
      defaults,
      'aapi.cn'
    )
    expect(hide.badge).toBeNull()

    const show = resolveLoginSlogan(
      {
        login_domain_enabled: false,
        login_domain_rules: [
          { host: 'aapi.cn', domain_enabled: true, domain_label: 'aapi.cn' },
        ],
      },
      defaults,
      'aapi.cn'
    )
    expect(show.badge?.label).toBe('aapi.cn')

    const inherit = resolveLoginSlogan(
      {
        login_domain_enabled: false,
        login_domain_rules: [{ host: 'aapi.cn', slogan: 'x' }],
      },
      defaults,
      'aapi.cn'
    )
    expect(inherit.badge).toBeNull()
  })

  test('a rule label without a link never borrows the site-wide link', () => {
    const resolved = resolveLoginSlogan(
      {
        login_domain: 'aapi.cn',
        login_domain_url: 'https://aapi.cn',
        login_domain_rules: [
          { host: 'aapi.cn', domain_label: 'api.example.com' },
        ],
      },
      defaults,
      'aapi.cn'
    )
    expect(resolved.badge).toEqual({
      slogan: defaults.domainSlogan,
      label: 'api.example.com',
      href: 'https://api.example.com',
    })
  })

  test('a rule can set its own explicit link', () => {
    const resolved = resolveLoginSlogan(
      {
        login_domain_rules: [
          {
            host: 'aapi.cn',
            domain_label: 'aapi.cn',
            domain_url: 'https://docs.aapi.cn/start',
          },
        ],
      },
      defaults,
      'aapi.cn'
    )
    expect(resolved.badge?.href).toBe('https://docs.aapi.cn/start')
  })

  test('malformed or non-array rules never match', () => {
    expect(matchDomainRule('aapi.cn', undefined)).toBeUndefined()
    expect(matchDomainRule('aapi.cn', 'nope')).toBeUndefined()
    expect(
      matchDomainRule('aapi.cn', [null, { host: 'bad host' }, 42])
    ).toBeUndefined()
    const resolved = resolveLoginSlogan(
      { login_domain_rules: 'broken' as never, login_slogan: 'Global' },
      defaults,
      'aapi.cn'
    )
    expect(resolved.slogan).toBe('Global')
  })

  test.each([
    ['AAPI.CN', 'aapi.cn'],
    ['https://aapi.cn/x', 'aapi.cn'],
    ['aapi.cn:8443', 'aapi.cn'],
    ['aapi.cn.', 'aapi.cn'],
    ['*.AAPI.cn', '*.aapi.cn'],
    ['*.aapi.cn.', '*.aapi.cn'],
    ['*', ''],
    ['', ''],
  ])('normalizeHostname / normalizeRuleHost handle %o', (input, expected) => {
    expect(normalizeRuleHost(input)).toBe(expected)
    if (!input.startsWith('*')) expect(normalizeHostname(input)).toBe(expected)
  })
})
