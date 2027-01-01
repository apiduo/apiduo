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
import { AuthenticatedLayout } from '@/components/layout'
import { TrustStepUpBridge } from '@/components/trust-stepup-dialog'
import { AuthHandoffBridge } from '@/features/apiduo-auth/handoff-bridge'
import { PassportMigrationDialog } from '@/features/apiduo-auth/migration-dialog'

import { useCodingSurface } from '../lib/surface'
import { CodingStandaloneLayout } from './coding-shell'

/**
 * `_authenticated` 路由的门面分发：coding 用极简壳，full 维持原全站壳。
 */
export function AuthenticatedSurfaceLayout() {
  const surface = useCodingSurface()
  return (
    <>
      <AuthHandoffBridge />
      <PassportMigrationDialog />
      <TrustStepUpBridge />
      {surface === 'coding' ? (
        <CodingStandaloneLayout />
      ) : (
        <AuthenticatedLayout />
      )}
    </>
  )
}
