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
import { createFileRoute } from '@tanstack/react-router'

import { NavAppFrame } from '@/features/nav-apps/iframe-view'

// APIDUO:dynamic-nav:BEGIN
// Container route for embedded navigation entries. Only iframe entries link
// here; external entries open directly, so no route is created for them.
export const Route = createFileRoute('/_authenticated/app/$appSlug')({
  component: AppFrameRoute,
})

function AppFrameRoute() {
  const { appSlug } = Route.useParams()
  return <NavAppFrame slug={appSlug} />
}
// APIDUO:dynamic-nav:END
