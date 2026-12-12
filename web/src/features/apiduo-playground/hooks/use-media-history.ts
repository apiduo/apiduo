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
import { skipToken, useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback, useMemo } from 'react'

import { useAuthStore } from '@/stores/auth-store'

// Keep this tab's results across route changes. Signing out clears the query cache.
export function useMediaHistory<T>(mode: 'image' | 'video') {
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const client = useQueryClient()
  const queryKey = useMemo(
    () => ['apiduo-playground-history', sessionId, mode],
    [sessionId, mode]
  )
  const { data = [] } = useQuery<T[]>({
    queryKey,
    queryFn: skipToken,
    initialData: [],
    gcTime: Infinity,
  })
  const update = useCallback(
    (change: (records: T[]) => T[]) => {
      client.setQueryData<T[]>(
        queryKey,
        (records) => records && change(records)
      )
    },
    [client, queryKey]
  )
  return [data, update] as const
}
