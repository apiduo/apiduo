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
import type {
  ApiduoAppearance,
  ApiduoLoginDomainRule,
} from '@/features/apiduo-appearance'

/**
 * Shipped sign-in copy. The two slogan strings are i18n keys resolved with
 * `t()`; the domain is a literal because a hostname is not translated.
 *
 * Admins can override any of them per site under 系统设置 → 扩展 → 界面模板
 * (`apiduo_appearance_setting.login_*`). Empty fields fall back to these
 * defaults, so an untouched install keeps the localized slogan.
 */
export const APIDUO_LOGIN_SLOGAN = {
  sloganKey: 'All models, one direct API',
  subtitleKey: 'Multi-provider, multi-channel, multi-model aggregation',
  domainSloganKey: "One API, that's AAPI",
  domain: 'aapi.cn',
} as const

/** Localized fallbacks handed to {@link resolveLoginSlogan}. */
export type LoginSloganDefaults = {
  slogan: string
  subtitle: string
  domainSlogan: string
  domain: string
}

export type ResolvedLoginSlogan = {
  slogan: string
  subtitle: string
  /** `null` hides the badge entirely (operator turned it off). */
  badge: {
    slogan: string
    label: string
    /** Missing when the label is not linkable and no link was configured. */
    href?: string
  } | null
}

/** Hostname (optionally with port and path), e.g. `aapi.cn` or `aapi.cn/console`. */
const LINKABLE_DOMAIN =
  /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}(?::\d{1,5})?(?:\/[^\s]*)?$/i

function trimmed(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

/**
 * Accepts only absolute http(s) links. Anything else (javascript:, mailto:,
 * relative paths) is rejected instead of being rendered into an anchor.
 */
export function normalizeDomainHref(value: unknown): string {
  const raw = trimmed(value)
  if (!raw) return ''
  try {
    const parsed = new URL(raw)
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') return raw
  } catch {
    // Fall through: not an absolute URL.
  }
  return ''
}

/**
 * The click-through target for the domain badge:
 *   1. an explicit `login_domain_url` when it is a valid http(s) URL;
 *   2. otherwise `https://<label>` when the label itself looks like a domain;
 *   3. otherwise no link (rendered as plain text).
 */
export function resolveDomainHref(
  label: string,
  url: unknown
): string | undefined {
  const explicit = normalizeDomainHref(url)
  if (explicit) return explicit
  const candidate = trimmed(label)
  if (LINKABLE_DOMAIN.test(candidate)) return `https://${candidate}`
  return undefined
}

const HOST_LABEL = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/

/** Lowercase hostname without scheme, port, path or trailing dot. */
export function normalizeHostname(value: unknown): string {
  let host = trimmed(value).toLowerCase()
  if (!host) return ''
  if (host.includes('://')) {
    try {
      host = new URL(host).hostname.toLowerCase()
    } catch {
      return ''
    }
  } else {
    const slash = host.indexOf('/')
    if (slash >= 0) host = host.slice(0, slash)
    const colon = host.indexOf(':')
    if (colon >= 0) host = host.slice(0, colon)
  }
  return host.replace(/\.$/, '')
}

function isValidHostname(host: string): boolean {
  if (!host || host.length > 253) return false
  return host.split('.').every((label) => HOST_LABEL.test(label))
}

/**
 * Canonical rule host: a bare hostname or a `*.subdomain` wildcard, lowercase.
 * Returns `''` for anything unusable so a malformed rule never matches.
 */
export function normalizeRuleHost(value: unknown): string {
  const host = normalizeHostname(value)
  if (!host) return ''
  if (host.startsWith('*.')) {
    const base = host.slice(2)
    return isValidHostname(base) ? `*.${base}` : ''
  }
  return isValidHostname(host) ? host : ''
}

/**
 * Picks the override rule for a visitor's hostname.
 *
 * Precedence: an exact hostname beats any wildcard; among wildcards the
 * longest suffix wins. `*.example.com` matches subdomains only — never the
 * apex `example.com` — which keeps the rule's meaning unambiguous.
 */
export function matchDomainRule(
  hostname: unknown,
  rules: unknown
): ApiduoLoginDomainRule | undefined {
  const host = normalizeHostname(hostname)
  if (!host || !Array.isArray(rules)) return undefined
  let wildcard: { rule: ApiduoLoginDomainRule; suffix: string } | undefined
  for (const raw of rules) {
    if (!raw || typeof raw !== 'object') continue
    const rule = raw as ApiduoLoginDomainRule
    const ruleHost = normalizeRuleHost(rule.host)
    if (!ruleHost) continue
    if (ruleHost === host) return rule
    if (ruleHost.startsWith('*.')) {
      const suffix = ruleHost.slice(1)
      if (
        host.endsWith(suffix) &&
        host.length > suffix.length &&
        (!wildcard || suffix.length > wildcard.suffix.length)
      ) {
        wildcard = { rule, suffix }
      }
    }
  }
  return wildcard?.rule
}

/**
 * Resolves what the sign-in hero renders from the public appearance payload.
 *
 * Precedence per field: matched domain rule → site-wide `login_*` → localized
 * built-in default. Every value is trimmed here again so a value written
 * straight into the option table cannot paint whitespace into the headline.
 */
export function resolveLoginSlogan(
  appearance: Partial<ApiduoAppearance> | undefined,
  defaults: LoginSloganDefaults,
  hostname?: string
): ResolvedLoginSlogan {
  const rule = matchDomainRule(hostname, appearance?.login_domain_rules)
  const pick = (
    ruleValue: unknown,
    globalValue: unknown,
    fallback: string
  ): string => trimmed(ruleValue) || trimmed(globalValue) || fallback

  const slogan = pick(rule?.slogan, appearance?.login_slogan, defaults.slogan)
  const subtitle = pick(
    rule?.subtitle,
    appearance?.login_subtitle,
    defaults.subtitle
  )

  // An explicit boolean on the rule overrides the site switch for this host;
  // an omitted one inherits it.
  const enabled =
    typeof rule?.domain_enabled === 'boolean'
      ? rule.domain_enabled
      : appearance?.login_domain_enabled !== false
  if (!enabled) {
    return { slogan, subtitle, badge: null }
  }

  const badgeSlogan = pick(
    rule?.domain_slogan,
    appearance?.login_domain_slogan,
    defaults.domainSlogan
  )
  const ruleLabel = trimmed(rule?.domain_label)
  const label =
    ruleLabel || trimmed(appearance?.login_domain) || defaults.domain
  // The site-wide link belongs to the site-wide label: once a rule supplies
  // its own label without its own link, derive from that label instead of
  // pointing the new label at the old site's URL.
  const rawUrl =
    trimmed(rule?.domain_url) ||
    (ruleLabel ? '' : trimmed(appearance?.login_domain_url))
  const href = resolveDomainHref(label, rawUrl)
  return {
    slogan,
    subtitle,
    badge: { slogan: badgeSlogan, label, ...(href ? { href } : {}) },
  }
}
