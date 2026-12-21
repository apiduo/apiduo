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
import { ROLE } from '@/lib/roles'

export const navAppDisplayExternal = 'external'
export const navAppDisplayIframe = 'iframe'

export const navAppPlacementSide = 'side'
export const navAppPlacementTop = 'top'
export const navAppPlacementBoth = 'both'

/** Mirrors the backend cap so the form can warn before the save round-trip. */
export const NAV_APP_MAX_COUNT = 50

export const NAV_APP_ROLE_OPTIONS = [
  { value: ROLE.USER, labelKey: 'Signed-in users' },
  { value: ROLE.ADMIN, labelKey: 'Admins and above' },
  { value: ROLE.SUPER_ADMIN, labelKey: 'Super admin only' },
] as const
