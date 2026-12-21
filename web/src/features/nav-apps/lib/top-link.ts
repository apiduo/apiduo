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
import type { TopNavLink } from '@/components/layout/types'

import type { NavApp } from '../types'
import { isClientLink } from './href'

/**
 * Expands one language code into the spellings an operator might reasonably use
 * as a key in `name_i18n`.
 *
 * The console does not use BCP-47 codes: `supportedLngs` declares `zhCN` and
 * `zhTW`, so splitting on "-" yields the code unchanged and a `zh` key would
 * never match. Enumerating the equivalents keeps the field usable regardless of
 * which spelling the operator picked.
 */
function languageCandidates(tag: string): string[] {
  const out = new Set<string>([tag])
  const camel = /^([a-zA-Z]{2})([A-Z]{2})$/.exec(tag)
  if (camel) {
    const [, language, region] = camel
    out.add(`${language}-${region}`)
    out.add(`${language}_${region}`)
    out.add(language.toLowerCase())
    return [...out]
  }
  const parts = tag.split(/[-_]/)
  if (parts.length > 1 && parts[0]) {
    out.add(parts[0])
    out.add(`${parts[0]}-${(parts[1] ?? '').toUpperCase()}`)
  }
  out.add(tag.toLowerCase())
  return [...out]
}

/**
 * Resolves the display name, preferring a localized value when one exists.
 *
 * Administrator-entered text is data, not a translation key: it cannot be
 * added to the shipped locale files, so localization is stored alongside the
 * entry instead.
 */
export function localizedName(
  name: string,
  nameI18n: string,
  languages: readonly string[]
): string {
  if (!nameI18n) return name

  let table: Record<string, string>
  try {
    const parsed = JSON.parse(nameI18n) as unknown
    if (!parsed || typeof parsed !== 'object') return name
    table = parsed as Record<string, string>
  } catch {
    return name
  }

  // Walk the same chain i18next uses to render the surrounding UI. Using only
  // `i18n.language` is not enough: when the configured language has no bundle
  // for a key, the visible text falls back to the fallback language, so a name
  // localised for that fallback would never be picked while the UI still reads
  // Chinese. Matching the whole chain keeps the label consistent with the page.
  for (const tag of languages) {
    if (!tag) continue
    for (const candidate of languageCandidates(tag)) {
      const value = table[candidate]
      if (value) return value
    }
  }
  return name
}

export function navAppTitle(app: NavApp, languages: readonly string[]): string {
  return localizedName(app.name, app.name_i18n, languages)
}

export function navAppToTopLink(
  app: NavApp,
  languages: readonly string[]
): TopNavLink {
  const title = navAppTitle(app, languages)
  if (app.display_type === 'iframe') {
    return { title, href: `/app/${app.slug}`, external: false }
  }
  return {
    title,
    href: app.href,
    external: true,
    appLink: isClientLink(app.href),
  }
}
