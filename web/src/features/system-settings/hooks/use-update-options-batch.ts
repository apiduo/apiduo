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
import i18next from 'i18next'
import { toast } from 'sonner'

import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  updateSystemOptionsBatch,
  type BatchOptionUpdateRequest,
} from '../api-apiduo-batch'

/**
 * Saves a settings form's dirty fields in one request.
 *
 * The per-key hook writes one audit event per field, so a ten-field form left
 * ten audit rows, ten success toasts and ten full /api/option/ refetches behind
 * a single click. One save is one action: this keeps it to one request, one
 * toast and one refresh.
 */
export function useUpdateOptionsBatch() {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: async (request: BatchOptionUpdateRequest) =>
      requireServerSuccess(await updateSystemOptionsBatch(request)),
    onSuccess: (data) => {
      if (!data.success) return
      queryClient.invalidateQueries({ queryKey: ['system-options'] })
      // Appearance and storage keys both feed the public status payload. The
      // other settings pages do the same for their display keys, and refreshing
      // one extra cached query is cheaper than a stale header.
      queryClient.invalidateQueries({ queryKey: ['status'] })
      queryClient.invalidateQueries({ queryKey: ['apiduo-appearance'] })
      try {
        window.localStorage.removeItem('status')
      } catch {
        /* Storage may be disabled. */
      }
      toast.success(i18next.t('Setting updated successfully'))
    },
    onError: (error: Error) =>
      handleServerError(error, i18next.t('Failed to update setting')),
  })
}
