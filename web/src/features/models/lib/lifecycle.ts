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
import { z } from 'zod'

import type { ModelLifecycleView } from '@/features/pricing/types'
import { formatTimestampToDate, parseTimestampFromInput } from '@/lib/format'

const days = z.number().int().min(1).max(3650)
export const settingsSchema = z
  .object({
    new_days: days,
    warn_days: days,
    urgent_days: days,
    unused_days: days,
    grace_days: days,
    auto_retire_mode: z.enum(['execute', 'recommend']),
  })
  .refine((options) => options.urgent_days <= options.warn_days, {
    path: ['urgent_days'],
  })

export type LifecycleOptions = z.infer<typeof settingsSchema>
export type LifecycleSettings = {
  options: LifecycleOptions
  defaults: LifecycleOptions
  idle_scan_at: number
  tracking_ready: boolean
}
export type ScanResult = {
  at: number
  total_calls: number
  active_models: number
  updated_models: number
  skipped?: string
  duration_ms: number
}
export type LifecycleModel = {
  model_name: string
  lifecycle: ModelLifecycleView
  listed_at: number
  last_used_at: number
  auto_retire_pinned: boolean
  release_date: string
  sunset_date: string
  protected: boolean
  recommend_retire: boolean
}
type State = ModelLifecycleView['state']
export type LifecycleData = {
  models: LifecycleModel[]
  summary: Record<State | 'protected' | 'recommend_retire', number>
  scan: { at: number; ready: boolean; status: ScanResult }
}
export type LifecycleFilter =
  | keyof LifecycleData['summary']
  | 'all'
  | 'attention'
  | 'warnings'

export function matchesLifecycle(
  row: LifecycleModel,
  filter: LifecycleFilter
): boolean {
  const state = row.lifecycle.state
  const warning = state === 'warn' || state === 'urgent' || state === 'auto'
  switch (filter) {
    case 'all':
      return true
    case 'attention':
      return row.recommend_retire || warning
    case 'warnings':
      return warning
    case 'protected':
      return row.protected
    case 'recommend_retire':
      return row.recommend_retire
    default:
      return state === filter
  }
}

export function lifecycleCounts(
  data: LifecycleData
): Record<LifecycleFilter, number> {
  const { summary, models } = data
  return {
    ...summary,
    all: models.length,
    attention: models.filter((row) => matchesLifecycle(row, 'attention'))
      .length,
    warnings: summary.warn + summary.urgent + summary.auto,
  }
}

export function splitScope(value: string): string[] {
  return [
    ...new Set(
      value
        .split(/[,，\r\n]/)
        .map((item) => item.trim())
        .filter(Boolean)
    ),
  ]
}

export function localDateTime(seconds: number): string {
  return seconds > 0 ? formatTimestampToDate(seconds).replace(' ', 'T') : ''
}

export function discountRate(factor: number, locale: string): string {
  // Shift the decimal point without introducing multiplication noise.
  const value = locale.startsWith('zh') ? Number(`${factor}e1`) : factor
  return new Intl.NumberFormat(locale, { maximumFractionDigits: 18 }).format(
    value
  )
}

export const promotionSchema = z
  .object({
    name: z.string().trim().min(1),
    theme: z.string().trim(),
    factor: z.number().min(0.01).max(1),
    scope_models: z.string(),
    groups: z.string(),
    start_at: z.string().refine((value) => parseTimestampFromInput(value) > 0),
    end_at: z.string(),
    enabled: z.boolean(),
    priority: z.number().int(),
    copy: z.string().trim(),
    per_user_day_quota: z.number().int().nonnegative(),
    total_budget: z.number().int().nonnegative(),
  })
  .refine(
    (row) =>
      parseTimestampFromInput(row.end_at) >
      parseTimestampFromInput(row.start_at),
    { path: ['end_at'] }
  )

export type PromotionForm = z.infer<typeof promotionSchema>
export type Promotion = Omit<PromotionForm, 'start_at' | 'end_at'> & {
  id: number
  kind: 'discount'
  start_at: number
  end_at: number
}
export type PromotionInput = Omit<
  Promotion,
  'id' | 'scope_models' | 'groups'
> & {
  scope_models: string[]
  groups: string[]
}

export function promotionInput(row: PromotionForm | Promotion): PromotionInput {
  return {
    name: row.name,
    theme: row.theme,
    kind: 'discount',
    factor: row.factor,
    scope_models: splitScope(row.scope_models),
    groups: splitScope(row.groups),
    start_at:
      typeof row.start_at === 'number'
        ? row.start_at
        : parseTimestampFromInput(row.start_at),
    end_at:
      typeof row.end_at === 'number'
        ? row.end_at
        : parseTimestampFromInput(row.end_at),
    enabled: row.enabled,
    priority: row.priority,
    copy: row.copy,
    per_user_day_quota: row.per_user_day_quota,
    total_budget: row.total_budget,
  }
}
