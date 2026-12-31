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
import { useMemo } from 'react'

import { useSystemConfigStore } from '@/stores/system-config-store'

/** 与后端 SiteProfileDoc 对应的公开站点上下文（由 /api/status 按 Host 下发）。 */
export type SiteContextBrand = {
  site_name: string
  logo?: string
  primary_color?: string
  icp_number?: string
  brand_short?: string
}

export type SiteContextUnit = {
  kind: 'credits' | 'currency'
  unit_label: string
  quota_per_unit: number
}

export type SiteContextModel = {
  public_id: string
  target_id: string
  pin_credits: number
  pout_credits: number
  pcr_credits: number
  multiple: number
  credits_label: string
}

export type SiteContextOnboarding = {
  kind: string
  target: string
  title: string
  summary: string
}

export type SiteContext = {
  site_key: string
  ecosystem: 'workbuddy' | 'doubao_work' | 'qwenwork' | 'generic_openai'
  template_key: string
  surface: 'coding' | 'full'
  public_origin: string
  brand: SiteContextBrand
  unit: SiteContextUnit
  settlement: {
    methods: string[]
    allow_balance_pay: boolean
  }
  hero?: {
    badge?: string
    title_a?: string
    title_hl?: string
    title_b?: string
    lead?: string
  }
  plan_ids: number[]
  models: SiteContextModel[]
  onboarding: SiteContextOnboarding[]
}

export function parseSiteContext(value: unknown): SiteContext | null {
  if (!value || typeof value !== 'object') return null
  const r = value as Record<string, unknown>
  if (typeof r.site_key !== 'string' || !r.site_key) return null
  const brand = (r.brand ?? {}) as SiteContextBrand
  const unit = (r.unit ?? {}) as SiteContextUnit
  return {
    site_key: r.site_key,
    ecosystem:
      (typeof r.ecosystem === 'string'
        ? r.ecosystem
        : 'workbuddy') as SiteContext['ecosystem'],
    template_key:
      typeof r.template_key === 'string' ? r.template_key : 'credits-v1',
    surface: r.surface === 'coding' ? 'coding' : 'full',
    public_origin: typeof r.public_origin === 'string' ? r.public_origin : '',
    brand: {
      site_name:
        typeof brand.site_name === 'string' && brand.site_name
          ? brand.site_name
          : 'Token Plan',
      logo: typeof brand.logo === 'string' ? brand.logo : '',
      primary_color:
        typeof brand.primary_color === 'string' ? brand.primary_color : '#00B578',
      icp_number: typeof brand.icp_number === 'string' ? brand.icp_number : '',
      brand_short: typeof brand.brand_short === 'string' ? brand.brand_short : '',
    },
    unit: {
      kind: unit.kind === 'currency' ? 'currency' : 'credits',
      unit_label:
        typeof unit.unit_label === 'string' && unit.unit_label
          ? unit.unit_label
          : '积分',
      quota_per_unit:
        typeof unit.quota_per_unit === 'number' && unit.quota_per_unit > 0
          ? unit.quota_per_unit
          : 500000,
    },
    settlement: {
      methods: Array.isArray((r.settlement as { methods?: unknown })?.methods)
        ? (r.settlement as { methods: string[] }).methods || []
        : ['alipay', 'wechat'],
      allow_balance_pay: Boolean(
        (r.settlement as { allow_balance_pay?: boolean })?.allow_balance_pay
      ),
    },
    hero: (r.hero as SiteContext['hero']) ?? undefined,
    plan_ids: Array.isArray(r.plan_ids) ? (r.plan_ids as number[]) : [],
    models: Array.isArray(r.models) ? (r.models as SiteContextModel[]) : [],
    onboarding: Array.isArray(r.onboarding)
      ? (r.onboarding as SiteContextOnboarding[])
      : [],
  }
}

/**
 * Hook reading site context from SystemConfigStore (no QueryClientProvider needed).
 * Validates that stored siteContext actually belongs to current browser host so
 * persisted localStorage from another subdomain never bleeds into this host.
 */
export function useCurrentSiteContext(): SiteContext | null {
  const raw = useSystemConfigStore((s) => s.config.siteContext)
  return useMemo(() => {
    const ctx = parseSiteContext(raw)
    if (!ctx) return null
    if (typeof window !== 'undefined' && window.location?.hostname) {
      const host = window.location.hostname.toLowerCase()
      const pubHost = ctx.public_origin.replace(/^https?:\/\//, '').split('/')[0]?.split(':')[0]?.toLowerCase()
      const hosts = Array.isArray((raw as { hosts?: unknown })?.hosts)
        ? (raw as { hosts: string[] }).hosts.map((h) => String(h).toLowerCase())
        : []
      if (pubHost && pubHost !== host && !hosts.includes(host)) {
        return null
      }
    }
    return ctx
  }, [raw])
}

/** True when the current Host renders a credits-denominated independent site. */
export function isCreditsSiteContext(ctx: SiteContext | null): boolean {
  return Boolean(ctx && ctx.unit.kind === 'credits')
}
