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
import { APIDUO_SITE_TEMPLATES, type ApiduoSiteTemplateId } from './types'

/**
 * Attribute on `<body>` that selects a site-wide template stylesheet.
 *
 * `classic` removes the attribute instead of writing a value, so the absence
 * of the attribute is the upstream look and a stale stylesheet rule can never
 * match a site that chose classic.
 */
export const APIDUO_SITE_TEMPLATE_ATTR = 'data-ap-template'

export function isApiduoSiteTemplate(
  value: unknown
): value is ApiduoSiteTemplateId {
  return (
    typeof value === 'string' &&
    (APIDUO_SITE_TEMPLATES as readonly string[]).includes(value)
  )
}

export function applySiteTemplate(template: ApiduoSiteTemplateId) {
  if (typeof document === 'undefined') return
  const body = document.body
  if (!body) return
  if (template === 'classic') {
    body.removeAttribute(APIDUO_SITE_TEMPLATE_ATTR)
    return
  }
  body.setAttribute(APIDUO_SITE_TEMPLATE_ATTR, template)
}
