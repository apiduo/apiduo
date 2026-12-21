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
import { defaultParseSearch } from '@tanstack/react-router'

export function parseAppSearch(search: string): Record<string, unknown> {
  const params: Record<string, unknown> = defaultParseSearch(search)
  // 路由已解码带引号的字符串，只有被转为数字等非字符串的 IP 才需要恢复原文。
  if (params.ip === undefined || typeof params.ip === 'string') return params

  const ip = new URLSearchParams(search).get('ip')
  if (ip === null || ip === 'null') delete params.ip
  else params.ip = ip
  return params
}
