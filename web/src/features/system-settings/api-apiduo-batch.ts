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

export type BatchOptionValues = Record<string, string | boolean | number>

export type BatchOptionUpdateRequest = {
  options: BatchOptionValues
}

export type BatchOptionUpdateResponse = {
  success: boolean
  message?: string
  data?: {
    saved?: string[]
    count?: number
    // Present when the server rejected the batch halfway through: values
    // written before the failure stay applied, so the caller learns which ones.
    applied?: string[]
    failed?: string
  }
}

export async function updateSystemOptionsBatch(
  request: BatchOptionUpdateRequest
) {
  const res = await api.put<BatchOptionUpdateResponse>(
    '/api/option/batch',
    request
  )
  return res.data
}
