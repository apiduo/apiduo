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
import type { QueryClient } from '@tanstack/react-query'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  LifecycleData,
  LifecycleOptions,
  LifecycleSettings,
  Promotion,
  PromotionInput,
  ScanResult,
} from './lib/lifecycle'
import { modelsQueryKeys } from './lib/query-keys'

const base = '/api/apiduo/admin/model-lifecycle'
type Response<T> = { success: boolean; data: T; message?: string }
export const lifecycleKeys = {
  settings: ['model-lifecycle', 'settings'],
  models: ['model-lifecycle', 'models'],
  promotions: ['model-lifecycle', 'promotions'],
}

export async function getLifecycleSettings() {
  const res = await api.get<Response<LifecycleSettings>>(`${base}/settings`)
  return requireServerSuccess(res.data).data
}

export async function saveLifecycleSettings(options: LifecycleOptions) {
  const res = await api.put<Response<LifecycleSettings>>(
    `${base}/settings`,
    options
  )
  return requireServerSuccess(res.data).data
}

export async function getLifecycleModels() {
  const res = await api.get<Response<LifecycleData>>(`${base}/models`)
  return requireServerSuccess(res.data).data
}

export async function scanLifecycle() {
  const res = await api.post<Response<ScanResult>>(`${base}/scan`)
  return requireServerSuccess(res.data).data
}

export type LifecycleAction = {
  action: 'retire' | 'restore' | 'pin' | 'unpin'
  model_name: string
}
export async function updateLifecycle(input: LifecycleAction) {
  const res = await api.post(`${base}/actions`, input)
  requireServerSuccess(res.data)
}

export async function getPromotions() {
  const res = await api.get<Response<{ promotions: Promotion[] }>>(
    `${base}/promotions`
  )
  return requireServerSuccess(res.data).data.promotions ?? []
}

export async function savePromotion(input: {
  id?: number
  body: PromotionInput
}) {
  const res = input.id
    ? await api.put(`${base}/promotions/${input.id}`, input.body)
    : await api.post(`${base}/promotions`, input.body)
  requireServerSuccess(res.data)
}

export async function deletePromotion(id: number) {
  const res = await api.delete(`${base}/promotions/${id}`)
  requireServerSuccess(res.data)
}

export async function refreshLifecycle(client: QueryClient) {
  await Promise.all(
    [
      lifecycleKeys.models,
      modelsQueryKeys.all,
      ['model-catalog'],
      ['pricing'],
    ].map((queryKey) => client.invalidateQueries({ queryKey }))
  )
}
