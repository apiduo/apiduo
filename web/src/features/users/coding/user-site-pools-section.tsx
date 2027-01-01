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
import { Layers } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
} from '@/components/drawer-layout'
import {
  sitePoolKindLabel,
  type SiteCreditPoolKind,
} from '@/features/apiduo-coding-plan/lib/credit-pools'
import { formatTimestampToDate } from '@/lib/format'

import type { AdminUserSitePoolGroup } from './types'

export function UserSitePoolsSection(props: {
  sitePools: AdminUserSitePoolGroup[]
}) {
  const { t } = useTranslation()
  if (!props.sitePools || props.sitePools.length === 0) return null

  const fmtCredits = (raw: number, q: number) => {
    const safeQ = q > 0 ? q : 50000
    const val = Math.round((raw / safeQ) * 100) / 100
    return `${val.toLocaleString()} ${t('Credits')}`
  }

  return (
    <SideDrawerSection>
      <SideDrawerSectionHeader
        title={t('Independent site credit pool balances')}
        description={t(
          'Each site tracks monthly, annual and top-up pools separately; all pools on a site share the same API key.'
        )}
      />
      <div className='space-y-3' data-testid='admin-user-site-pools'>
        {props.sitePools.map((group) => (
          <div
            key={group.site_key}
            className='space-y-2.5 rounded-xl border p-3.5'
          >
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <div className='flex items-center gap-1.5 text-xs font-semibold'>
                <Layers className='size-3.5' />
                <span>{group.site_name || group.site_key}</span>
                <span className='text-muted-foreground font-normal'>
                  ({group.site_key})
                </span>
              </div>
              <span className='text-xs font-semibold tabular-nums'>
                {t('Total available')}:{' '}
                <span className='text-emerald-600'>
                  {fmtCredits(group.report.total_remaining, group.quota_per_credit)}
                </span>
              </span>
            </div>

            {group.report.expiring_soon_quota > 0 && (
              <div className='rounded-md bg-amber-50 px-2.5 py-1.5 text-[11px] text-amber-800 dark:bg-amber-950/30 dark:text-amber-300'>
                {t('{{count}} credits expire soon', {
                  count:
                    Math.round(
                      (group.report.expiring_soon_quota /
                        (group.quota_per_credit || 50000)) *
                        100
                    ) / 100,
                })}
              </div>
            )}

            <div className='grid gap-2 sm:grid-cols-3'>
              {group.report.pools.map((p) => (
                <div
                  key={p.subscription_id}
                  className='space-y-1 rounded-lg border bg-muted/20 p-2.5 text-[11px]'
                >
                  <div className='flex items-center justify-between gap-1'>
                    <StatusBadge
                      label={sitePoolKindLabel((p.pool_kind === 'subscription' || p.pool_kind === 'yearly' ? p.pool_kind : 'topup') as SiteCreditPoolKind, t)}
                      variant={p.pool_kind === 'topup' ? 'neutral' : 'info'}
                      copyable={false}
                    />
                    <span className='text-muted-foreground tabular-nums'>
                      #{p.subscription_id}
                    </span>
                  </div>
                  <div className='text-xs font-semibold tabular-nums'>
                    {fmtCredits(p.remaining, group.quota_per_credit)}
                  </div>
                  <div className='text-muted-foreground tabular-nums'>
                    {t('Total {{total}}', {
                      total: fmtCredits(p.amount_total, group.quota_per_credit),
                    })}
                  </div>
                  <div className='text-muted-foreground'>
                    {t('Expires on {{date}}', {
                      date: formatTimestampToDate(p.end_time).slice(0, 10),
                    })}
                  </div>
                </div>
              ))}
            </div>
          </div>
        ))}
      </div>
    </SideDrawerSection>
  )
}
