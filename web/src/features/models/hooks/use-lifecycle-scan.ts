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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import type { ScanResult } from '../lib/lifecycle'
import {
  lifecycleKeys,
  refreshLifecycle,
  scanLifecycle,
} from '../lifecycle-api'

export function useLifecycleScan() {
  const client = useQueryClient()
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  function describe(result: ScanResult): string {
    const totals = t(
      'Calls {{calls}} · Active models {{active}} · Updated {{updated}}',
      {
        calls: formatNumber(result.total_calls, locale),
        active: formatNumber(result.active_models, locale),
        updated: formatNumber(result.updated_models, locale),
      }
    )
    if (!result.skipped) return totals
    let reason = result.skipped
    if (reason === 'locked') reason = t('A scan is already running')
    if (reason === 'no_traffic') reason = t('No usage in the last 30 days')
    return [t('Scan skipped'), reason, totals].join(' · ')
  }
  const scan = useMutation({
    mutationFn: scanLifecycle,
    onError: (error) => handleServerError(error),
    onSuccess: async (result) => {
      if (result.skipped) toast.info(describe(result))
      else toast.success(describe(result))
      await Promise.all([
        client.invalidateQueries({ queryKey: lifecycleKeys.settings }),
        refreshLifecycle(client),
      ])
    },
  })
  return {
    run: () => scan.mutate(),
    pending: scan.isPending,
    result: scan.data && describe(scan.data),
  }
}
