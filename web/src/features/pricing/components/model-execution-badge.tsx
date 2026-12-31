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

import type { PricingModel } from '../types'

// Execution-mode chip projected from the model's operation_contracts:
// tells users at selection time whether they get an immediate result or a task ID to poll.
export function ModelExecutionBadge(props: { model: PricingModel }) {
  const { t } = useTranslation()
  const ops = props.model.operation_contracts
  if (!ops || ops.length === 0 || (props.model.kind ?? 'model') === 'tool') {
    return null
  }
  const hasAsync = ops.some((op) => op.async)
  const allAsync = ops.every((op) => op.async)
  const hasMediaOrChat = ops.some((op) =>
    ['images.generate', 'video.ark.create', 'chat.completions'].includes(op.operation)
  )
  if (hasAsync) {
    return (
      <span
        className='shrink-0 rounded border border-amber-500/30 bg-amber-500/10 px-1 py-px text-[10px] font-medium text-amber-700 dark:text-amber-300'
        title={t(
          'Returns a task ID to poll; delivers one result URL per async task'
        )}
      >
        {allAsync ? t('Async task') : t('Sync / async')}
      </span>
    )
  }
  if (!hasMediaOrChat) return null
  return (
    <span
      className='text-muted-foreground shrink-0 rounded border px-1 py-px text-[10px] font-medium'
      title={t('Returns the result directly in the response')}
    >
      {t('Sync direct')}
    </span>
  )
}
