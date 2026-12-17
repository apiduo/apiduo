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
import { useQuery } from '@tanstack/react-query'
import { useEffect } from 'react'

import { apiduoAppearanceQueryOptions } from '../hooks'
import { applySiteTemplate, isApiduoSiteTemplate } from '../template'

/**
 * Applies the site-wide template on `<body>` for every route.
 *
 * Mounted at the root (above the public pages, sign-in, and the console)
 * because a site template is not console-only: an anonymous visitor opening
 * the landing page should see the same look as a signed-in user. It shares the
 * `['apiduo-appearance']` query key with ApiduoAppearanceProvider, so React
 * Query issues a single request and an admin save invalidates both at once.
 */
export function ApiduoSiteTemplate() {
  const { data } = useQuery(apiduoAppearanceQueryOptions)

  const template = data?.data?.template

  useEffect(() => {
    // An older server omits the field; leaving the attribute untouched keeps
    // the classic look rather than guessing at a template.
    if (isApiduoSiteTemplate(template)) applySiteTemplate(template)
  }, [template])

  return null
}
