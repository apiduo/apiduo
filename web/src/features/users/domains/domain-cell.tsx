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
import { Progress } from '@/components/ui/progress'

import {
  UserCodingCell,
  UserWalletCodingCell,
} from '../coding/user-coding-cell'
import { DomainIcon } from './domain-icon'
import type { UserDomainDescriptor, UserDomainRow } from './types'
import { domainStatusVariant } from './view-helpers'

interface Props {
  domain: UserDomainDescriptor
  user: UserDomainRow
  onOpen: (user: UserDomainRow, domainId: string) => void
}

function GenericDomainSummaryButton(props: {
  domain: UserDomainDescriptor
  user: UserDomainRow
  onOpen: (user: UserDomainRow, domainId: string) => void
}) {
  const { t } = useTranslation()
  const { domain, user } = props
  const summary = user.domain_summaries?.[domain.id]

  if (!summary) {
    return (
      <button
        type='button'
        onClick={() => props.onOpen(user, domain.id)}
        className='text-muted-foreground hover:bg-muted/60 w-full rounded-md p-1.5 text-left text-xs transition-colors'
      >
        {t('No data')}
      </button>
    )
  }

  let barClass = 'gap-0 [&_[data-slot=progress-track]]:h-1'
  if (summary.status === 'exhausted') {
    barClass += ' [&_[data-slot=progress-indicator]]:bg-destructive'
  } else if (summary.percent != null && summary.percent >= 85) {
    barClass += ' [&_[data-slot=progress-indicator]]:bg-amber-500'
  }

  let badgeLabel = summary.badge || ''
  if (!badgeLabel && summary.status === 'expired') {
    badgeLabel = t('Expired')
  }
  if (summary.status === 'error') {
    badgeLabel = t('Unavailable')
  }
  const badgeVariant = summary.badge
    ? domainStatusVariant(summary.status)
    : 'warning'

  let primaryClass = 'truncate text-xs font-medium tabular-nums'
  if (summary.status === 'error') {
    primaryClass = 'text-destructive text-xs font-medium'
  }
  if (summary.status === 'idle') {
    primaryClass = 'text-muted-foreground truncate text-xs'
  }

  const pctClass =
    (summary.percent ?? 0) >= 90
      ? 'text-destructive font-medium'
      : 'font-medium'

  return (
    <button
      type='button'
      onClick={() => props.onOpen(user, domain.id)}
      aria-label={`${domain.name} · ${summary.headline}`}
      className='hover:bg-muted/60 focus-visible:ring-ring flex w-full min-w-[200px] flex-col gap-1.5 rounded-md p-1.5 text-left transition-colors focus-visible:ring-2 focus-visible:outline-none'
    >
      <div className='flex w-full items-center justify-between gap-2'>
        <span className='inline-flex min-w-0 items-center gap-1 text-xs font-semibold'>
          <DomainIcon
            icon={domain.icon}
            className='text-muted-foreground size-3.5 shrink-0'
          />
          <span className='truncate' title={summary.headline}>
            {summary.headline}
          </span>
        </span>
        {badgeLabel && (
          <StatusBadge
            label={summary.badge ? t(summary.badge) : badgeLabel}
            variant={badgeVariant}
            copyable={false}
            className='shrink-0 text-[10px]'
          />
        )}
      </div>

      {summary.primary_text && (
        <div className='w-full space-y-0.5'>
          {summary.percent != null && (
            <div className='flex items-center justify-between text-[11px] tabular-nums'>
              <span className='text-muted-foreground'>{t('Usage')}</span>
              <span className={pctClass}>{summary.percent}%</span>
            </div>
          )}
          {summary.percent != null && (
            <Progress value={summary.percent} className={barClass} />
          )}
          <div className={primaryClass}>{summary.primary_text}</div>
        </div>
      )}

      {summary.sub_text && summary.status !== 'idle' && (
        <div
          className='text-muted-foreground truncate text-[11px]'
          title={summary.sub_text}
        >
          {summary.sub_text}
        </div>
      )}

      {summary.metrics && summary.metrics.length > 0 && (
        <div className='text-muted-foreground flex flex-wrap items-center gap-x-2.5 text-[11px] tabular-nums'>
          {summary.metrics.slice(0, 3).map((m) => (
            <span
              key={`${m.label}-${m.unit ?? ''}`}
              className='inline-flex items-center gap-0.5'
            >
              <Layers className='size-3' aria-hidden />
              {m.display_text || m.value || 0}
              {t(m.label)}
            </span>
          ))}
        </div>
      )}
    </button>
  )
}

export function UserDomainCell({ domain, user, onOpen }: Props) {
  const { t } = useTranslation()

  if (domain.id === 'wallet' && domain.kind === 'wallet') {
    // 钱包余额点击弹出明细 Popover，下方「查看详情」链接打开钱包 Tab（不嵌套 button，不冒泡误开）。
    return (
      <UserWalletCodingCell
        user={user as never}
        openLabel={t('Open business domain')}
        onOpen={() => onOpen(user, domain.id)}
      />
    )
  }

  if (domain.has_custom_panel && domain.id === 'token_plan') {
    return (
      <UserCodingCell
        user={user as never}
        onOpen={() => onOpen(user, domain.id)}
      />
    )
  }

  return (
    <GenericDomainSummaryButton domain={domain} user={user} onOpen={onOpen} />
  )
}
