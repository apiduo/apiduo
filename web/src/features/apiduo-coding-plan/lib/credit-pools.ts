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
import type { TFunction } from 'i18next'

import type {
  CodingPlanCurrentSubscription,
  CodingPlanPublicView,
} from '../types'

export type SiteCreditPoolKind = 'subscription' | 'yearly' | 'topup'

/** Resolve pool kind for plans/subs; falls back by duration hints when pool_kind omitted. */
export function resolveSitePoolKind(input: {
  pool_kind?: string
  duration_unit?: string
}): SiteCreditPoolKind {
  if (input.pool_kind === 'subscription') return 'subscription'
  if (input.pool_kind === 'yearly') return 'yearly'
  if (input.pool_kind === 'topup') return 'topup'
  if (input.duration_unit === 'month') return 'subscription'
  if (input.duration_unit === 'year') return 'yearly'
  return 'topup'
}

/** Pool-type priority for deduction: monthly subscription (0) -> yearly (1) -> topup credit pack pool (2). */
export function sitePoolKindPriority(kind: SiteCreditPoolKind): number {
  switch (kind) {
    case 'subscription':
      return 0
    case 'yearly':
      return 1
    default:
      return 2
  }
}

export function compareSitePoolKind(
  a: { pool_kind?: string; end_time?: number },
  b: { pool_kind?: string; end_time?: number }
): number {
  const pa = sitePoolKindPriority(resolveSitePoolKind(a))
  const pb = sitePoolKindPriority(resolveSitePoolKind(b))
  if (pa !== pb) return pa - pb
  return (a.end_time ?? 0) - (b.end_time ?? 0)
}

/** Order active subscriptions by deduction priority (subscription -> yearly -> topup, then end_time). */
export function sortSitePoolsByDeductionOrder<
  T extends { pool_kind?: string; end_time: number },
>(subs: T[]): T[] {
  return [...subs].sort(compareSitePoolKind)
}

export function sitePoolKindLabel(kind: SiteCreditPoolKind, t: TFunction): string {
  switch (kind) {
    case 'subscription':
      return t('Monthly subscription pool')
    case 'yearly':
      return t('Annual subscription pool')
    default:
      return t('Credit top-up pool')
  }
}

export function sitePoolKindShortTag(
  kind: SiteCreditPoolKind,
  t: TFunction
): string {
  switch (kind) {
    case 'subscription':
      return t('Monthly pool')
    case 'yearly':
      return t('Annual pool')
    default:
      return t('Top-up pool')
  }
}

/** Validity text for a plan based on its pool_kind. */
export function sitePlanValidityLabel(
  plan: CodingPlanPublicView,
  t: TFunction
): string {
  switch (resolveSitePoolKind(plan)) {
    case 'subscription':
      return t('1 month (renews extend & carry over)')
    case 'yearly':
      return t('1 year upfront (renews extend & carry over)')
    default:
      return t('1 year (extends on recharge)')
  }
}

export function sitePoolPriorityBadgeLabel(
  kind: SiteCreditPoolKind,
  t: TFunction
): string {
  switch (kind) {
    case 'subscription':
      return t('Priority 1 · Spent first')
    case 'yearly':
      return t('Priority 2 · After monthly')
    default:
      return t('Priority 3 · Backup credits')
  }
}

export function sitePoolHintText(
  kind: SiteCreditPoolKind,
  t: TFunction
): string {
  switch (kind) {
    case 'subscription':
      return t(
        'Subscription credits go into your monthly pool: unused balance carries over and validity extends on each renewal. Automatically spent first on requests.'
      )
    case 'yearly':
      return t(
        'Annual plan credits arrive all at once and are valid for 12 months. Renewing extends your existing annual pool and carries over unused credits. Spent after monthly pool and before top-up packs.'
      )
    default:
      return t(
        'Top-up credits go into an independent 1-year credit pack pool and merge with existing top-up credits. They coexist with your subscription pool and are only deducted after subscription credits run out or expire.'
      )
  }
}

export function sitePoolFootnote(
  kind: SiteCreditPoolKind,
  t: TFunction
): string {
  switch (kind) {
    case 'subscription':
      return t(
        'Renews monthly; unused credits carry over. Consumed first, before annual and top-up pools.'
      )
    case 'yearly':
      return t(
        '12 months of credits upfront. Consumed after monthly pool and before top-up credit packs.'
      )
    default:
      return t(
        'Independent credit pool, valid 1 year. Automatically used after subscription pools are exhausted or expired.'
      )
  }
}

export function sitePoolDeductionPriorityLabel(
  kind: SiteCreditPoolKind,
  t: TFunction
): string {
  switch (kind) {
    case 'subscription':
      return t('Deducted first (monthly pool)')
    case 'yearly':
      return t('Deducted second (after monthly pool)')
    default:
      return t('Deducted last (after subscription pools)')
  }
}

/** Return the active pool of the same kind (if any) for purchase relation hint. */
export function findActivePoolOfKind(
  kind: SiteCreditPoolKind,
  subscriptions: CodingPlanCurrentSubscription[]
): CodingPlanCurrentSubscription | undefined {
  return subscriptions.find((s) => resolveSitePoolKind(s) === kind)
}
