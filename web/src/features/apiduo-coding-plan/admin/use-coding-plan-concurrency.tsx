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
import { useTranslation } from 'react-i18next'

import { DropdownMenuItem } from '@/components/ui/dropdown-menu'
import type { UserSubscription } from '@/features/subscriptions/types'
import { useDialogState } from '@/hooks/use-dialog'

import {
  CodingPlanConcurrencyDialog,
  CodingPlanConcurrencyLimit,
} from './coding-plan-concurrency-dialog'

export function useCodingPlanConcurrency(
  manager: { open: boolean; user: { id: number; username?: string } | null },
  titles: ReadonlyMap<number, string>,
  refresh: () => Promise<void>
) {
  const { t } = useTranslation()
  const [selected, select, dialog] = useDialogState<UserSubscription>()
  return {
    renderLimit: (sub: UserSubscription) =>
      sub.coding_enabled && (
        <CodingPlanConcurrencyLimit limit={sub.coding_concurrency_limit} />
      ),
    renderAction: (sub: UserSubscription, active: boolean) =>
      sub.coding_enabled && (
        <DropdownMenuItem
          disabled={!active || sub.coding_concurrency_limit == null}
          onClick={() => select(sub)}
        >
          {t('Adjust concurrency limit')}
        </DropdownMenuItem>
      ),
    dialog: selected &&
      manager.open &&
      manager.user?.id === selected.user_id && (
        <CodingPlanConcurrencyDialog
          subscription={selected}
          username={manager.user.username}
          planTitle={titles.get(selected.plan_id) || `#${selected.plan_id}`}
          onClose={dialog.reset}
          onRefresh={refresh}
        />
      ),
  }
}
