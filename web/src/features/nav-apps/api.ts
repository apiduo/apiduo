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
import { api } from '@/lib/api'

import type { NavAppListResponse, SaveNavAppsRequest } from './types'

/** Entries visible to the signed-in user. Backs the sidebar and header. */
export async function getNavApps(): Promise<NavAppListResponse> {
  const res = await api.get<NavAppListResponse>('/api/nav_apps')
  return res.data
}

/** Every entry, including disabled ones. Admin console only. */
export async function getAllNavApps(): Promise<NavAppListResponse> {
  const res = await api.get<NavAppListResponse>('/api/nav_apps/all')
  return res.data
}

/** Replaces the whole list in one write. */
export async function saveNavApps(
  request: SaveNavAppsRequest
): Promise<NavAppListResponse> {
  const res = await api.put<NavAppListResponse>('/api/nav_apps', request)
  return res.data
}
