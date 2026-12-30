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
import { useQuery } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  SideDrawerSection,
  SideDrawerSectionHeader,
} from '@/components/drawer-layout'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { formatTimestampToDate } from '@/lib/format'

import { getUserDomainDetail } from './api'
import { DomainIcon } from './domain-icon'
import type {
  UserDomainActionDescriptor,
  UserDomainDescriptor,
  UserDomainRow,
} from './types'
import { itemStatusVariant } from './view-helpers'

interface Props {
  domain: UserDomainDescriptor
  user: UserDomainRow
  onTriggerAction: (action: UserDomainActionDescriptor) => void
}

export function DomainGenericPanel({ domain, user, onTriggerAction }: Props) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: ['user-domain-detail', domain.id, user.id],
    queryFn: () => getUserDomainDetail(domain.id, user.id),
    enabled: Boolean(domain.id && user.id),
    staleTime: 15_000,
  })

  const detail = query.data

  return (
    <div className='space-y-5'>
      <div className='flex flex-wrap items-center justify-between gap-2 rounded-xl border p-3.5'>
        <div className='space-y-1'>
          <div className='flex items-center gap-1.5 text-sm font-semibold'>
            <DomainIcon icon={domain.icon} className='text-primary size-4' />
            {domain.name}
          </div>
          <p className='text-muted-foreground text-xs'>
            {domain.kind === 'ledger'
              ? t(
                  'Independent ledger isolated by site, native unit and pool tier. Assets are not mixed across sites.'
                )
              : t('Business domain assets for this account.')}
          </p>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          {domain.actions?.map((action) => (
            <Button
              key={action.action_key}
              size='sm'
              variant={
                action.style === 'destructive' ? 'destructive' : 'outline'
              }
              onClick={() => onTriggerAction(action)}
            >
              {t(action.label)}
            </Button>
          ))}
          <Button
            type='button'
            size='sm'
            variant='ghost'
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            <RefreshCw className='size-3.5' />
            {t('Refresh')}
          </Button>
        </div>
      </div>

      {query.isPending && <LoadingState className='min-h-40' />}
      {query.isError && (
        <ErrorState
          title={t('Failed to load business domain details')}
          onRetry={() => void query.refetch()}
        />
      )}

      {detail && (
        <>
          {detail.stats && detail.stats.length > 0 && (
            <div className='grid grid-cols-2 gap-3 sm:grid-cols-3'>
              {detail.stats.map((stat) => (
                <div
                  key={stat.label + String(stat.unit || '')}
                  className='space-y-1 rounded-lg border p-3'
                >
                  <div className='text-muted-foreground text-xs'>
                    {t(stat.label)}
                  </div>
                  <div className='text-base font-semibold tabular-nums'>
                    {stat.display_text ||
                      (stat.value != null ? stat.value.toLocaleString() : '-')}
                  </div>
                </div>
              ))}
            </div>
          )}

          {detail.sections?.map((section) => (
            <SideDrawerSection key={section.title}>
              <SideDrawerSectionHeader
                title={section.title}
                description={section.note}
              />
              {section.kind === 'pools' ? (
                <div className='grid gap-3 sm:grid-cols-2'>
                  {section.pools?.map((pool) => (
                    <div
                      key={`${pool.unit_code}-${pool.pool_tier}`}
                      className='space-y-2 rounded-xl border p-3.5'
                    >
                      <div className='flex items-center justify-between gap-2'>
                        <span className='text-xs font-semibold'>
                          {pool.title}
                        </span>
                        <StatusBadge
                          label={t(
                            pool.status === 'active' ? 'Active' : pool.status
                          )}
                          variant={itemStatusVariant(pool.status)}
                          copyable={false}
                          className='text-[10px]'
                        />
                      </div>
                      <div className='flex items-center justify-between text-xs tabular-nums'>
                        <span className='text-muted-foreground'>
                          {t('Used')}
                        </span>
                        <span className='font-medium'>{pool.percent}%</span>
                      </div>
                      <Progress
                        value={pool.percent}
                        className='gap-0 [&_[data-slot=progress-track]]:h-1.5'
                      />
                      <div className='text-muted-foreground space-y-0.5 text-[11px] tabular-nums'>
                        <div>
                          {t('Plan total')}: {pool.total.toLocaleString()} ·{' '}
                          {t('Used')}: {pool.used.toLocaleString()}
                        </div>
                        {pool.held > 0 && (
                          <div className='text-amber-600 dark:text-amber-400'>
                            {t('Frozen (hold)')}: {pool.held.toLocaleString()}
                          </div>
                        )}
                        <div>
                          {pool.expires_at
                            ? t('Expires {{date}}', {
                                date: formatTimestampToDate(pool.expires_at),
                              })
                            : t('Never expires')}
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              ) : (
                <div className='space-y-2'>
                  {section.items?.map((item) => (
                    <div
                      key={`${item.title}-${item.subtitle ?? ''}`}
                      className='rounded-lg border p-3'
                    >
                      <div className='flex items-center justify-between gap-2'>
                        <span className='text-xs font-medium'>
                          {item.title}
                        </span>
                        <StatusBadge
                          label={item.status}
                          variant={itemStatusVariant(item.status)}
                          copyable={false}
                          className='text-[10px]'
                        />
                      </div>
                      {item.subtitle && (
                        <p className='text-muted-foreground mt-0.5 text-[11px]'>
                          {item.subtitle}
                        </p>
                      )}
                      {item.percent != null && (
                        <Progress
                          value={item.percent}
                          className='mt-2 gap-0 [&_[data-slot=progress-track]]:h-1'
                        />
                      )}
                      {item.fields && Object.keys(item.fields).length > 0 && (
                        <div className='mt-2 grid grid-cols-2 gap-x-3 gap-y-1 text-[11px] sm:grid-cols-4'>
                          {Object.entries(item.fields).map(([k, v]) => (
                            <div key={k}>
                              <span className='text-muted-foreground'>
                                {k}：
                              </span>
                              <span className='font-medium'>{v}</span>
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </SideDrawerSection>
          ))}

          {(!detail.sections || detail.sections.length === 0) && (
            <EmptyState
              title={t('No records yet')}
              description={
                detail.notes?.[0] ||
                t('This account has no records in this business domain.')
              }
              className='min-h-28'
            />
          )}

          {detail.notes &&
            detail.notes.length > 0 &&
            detail.sections &&
            detail.sections.length > 0 && (
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {detail.notes.join(' ')}
              </p>
            )}
        </>
      )}
    </div>
  )
}
