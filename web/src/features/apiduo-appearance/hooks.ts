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

import { getApiduoAppearance } from './api'
import { isApiduoSiteTemplate } from './template'
import type { ApiduoSiteTemplateId } from './types'

/**
 * One query definition shared by every reader of `/api/appearance`.
 *
 * The site template, the console decoration and the settings console all read
 * the same payload; sharing the options keeps them on one cache entry so a
 * save invalidates every reader at once.
 */
export const apiduoAppearanceQueryOptions = {
  queryKey: ['apiduo-appearance'] as const,
  queryFn: getApiduoAppearance,
  staleTime: 5 * 60 * 1000,
  retry: 1,
  // 外观接口是辅助数据（失败回落 classic），不应把 500 升级成全局错误页把登录页/控制台整页拦住。
  meta: { errorPage: false, errorToast: false },
}

/**
 * The site-wide template currently in force.
 *
 * Falls back to `classic` while loading, on an older server that does not send
 * the field yet, or when the request fails, so callers never paint a template
 * that the operator did not choose.
 */
export function useApiduoSiteTemplate(): ApiduoSiteTemplateId {
  const { data } = useQuery(apiduoAppearanceQueryOptions)
  const template = data?.data?.template
  return isApiduoSiteTemplate(template) ? template : 'classic'
}

/** True when a template other than `classic` controls the site look. */
export function useApiduoTemplateActive(): boolean {
  return useApiduoSiteTemplate() !== 'classic'
}
