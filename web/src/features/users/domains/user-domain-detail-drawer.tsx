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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ExternalLink, Layers, Wallet } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useCodingPlanMoney } from '@/features/apiduo-coding-plan/lib/currency'
import { useAuthStore } from '@/stores/auth-store'

import { getUserCodingDetail } from '../coding/api'
import { splitWalletUsage } from '../coding/format'
import { TokenPlanDetailContent } from '../coding/token-plan-detail-content'
import { DomainActionDialog } from './domain-action-dialog'
import { DomainGenericPanel } from './domain-generic-panel'
import { DomainIcon } from './domain-icon'
import type {
  UserDomainActionDescriptor,
  UserDomainDescriptor,
  UserDomainRow,
} from './types'

const OVERVIEW_TAB = '__overview__'
const WALLET_TAB = '__wallet__'

function tabValueForDomainId(domainId: string): string {
  if (domainId === 'wallet') return WALLET_TAB
  return domainId
}

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  user: UserDomainRow | null
  domains: UserDomainDescriptor[]
  initialDomainId?: string | null
}

export function UserDomainDetailDrawer({
  open,
  onOpenChange,
  user,
  domains,
  initialDomainId,
}: Props) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [pendingAction, setPendingAction] = useState<{
    domainId: string
    action: UserDomainActionDescriptor
  } | null>(null)

  const enabledDomains = domains.filter((d) => d.enabled)

  const refreshAll = () => {
    void queryClient.invalidateQueries({ queryKey: ['users-with-domains'] })
    void queryClient.invalidateQueries({ queryKey: ['users-with-coding'] })
    void queryClient.invalidateQueries({ queryKey: ['user-domain-detail'] })
  }

  return (
    <>
      <Sheet open={open} onOpenChange={onOpenChange}>
        <SheetContent className={sideDrawerContentClassName('sm:max-w-4xl')}>
          <SheetHeader className={sideDrawerHeaderClassName()}>
            <SheetTitle>
              {t('User Asset & Entitlement Overview')}
              <span className='text-muted-foreground ml-2 text-xs font-normal'>
                {enabledDomains.length} {t('active business domains')}
              </span>
            </SheetTitle>
            <SheetDescription>
              {user?.display_name || user?.username || ''} · {user?.username}{' '}
              (ID: {user?.id})
            </SheetDescription>
          </SheetHeader>

          {open && user && (
            <UserDomainDrawerBody
              key={`${user.id}:${initialDomainId ?? ''}`}
              user={user}
              enabledDomains={enabledDomains}
              initialDomainId={initialDomainId}
              onTriggerAction={(domainId, action) =>
                setPendingAction({ domainId, action })
              }
              onDataChanged={refreshAll}
            />
          )}
        </SheetContent>
      </Sheet>

      <DomainActionDialog
        open={pendingAction !== null}
        onOpenChange={(o) => {
          if (!o) setPendingAction(null)
        }}
        domainId={pendingAction?.domainId ?? ''}
        action={pendingAction?.action ?? null}
        user={user}
        onDone={refreshAll}
      />
    </>
  )
}

function UserDomainDrawerBody(props: {
  user: UserDomainRow
  enabledDomains: UserDomainDescriptor[]
  initialDomainId?: string | null
  onTriggerAction: (
    domainId: string,
    action: UserDomainActionDescriptor
  ) => void
  onDataChanged: () => void
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const { user, enabledDomains, onTriggerAction } = props
  const currentUser = useAuthStore((s) => s.auth.user)
  const canManageTarget =
    currentUser == null ||
    currentUser.role === 100 ||
    currentUser.role > (user.role ?? 0)
  const [activeTab, setActiveTab] = useState<string>(() => {
    if (!props.initialDomainId) return OVERVIEW_TAB
    return tabValueForDomainId(props.initialDomainId)
  })

  const hasTokenPlan = enabledDomains.some((d) => d.id === 'token_plan')
  // 目标用户为同级/更高角色时，服务端会拒绝详情与动作，提前给出明确提示并禁用业务动作按钮。
  if (!canManageTarget) {
    return (
      <div className='px-4 pt-4'>
        <EmptyState
          title={t(
            'You cannot manage users of the same or higher permission level'
          )}
          className='min-h-32'
        />
      </div>
    )
  }

  return (
    <div className='space-y-4 px-4 pb-6'>
      <Tabs value={activeTab} onValueChange={setActiveTab}>
        <TabsList
          variant='line'
          className='h-auto w-full flex-wrap justify-start gap-1'
        >
          <TabsTrigger value={OVERVIEW_TAB} className='flex-none gap-1'>
            <Layers className='size-3.5' />
            {t('Overview')}
          </TabsTrigger>
          {enabledDomains.map((d) => (
            <TabsTrigger
              key={d.id}
              value={tabValueForDomainId(d.id)}
              className='flex-none gap-1'
            >
              <DomainIcon icon={d.icon} className='size-3.5' />
              {t(d.name)}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>

      {activeTab === OVERVIEW_TAB && (
        <div className='space-y-4'>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {t(
              'Accounts are unified while balances and entitlements stay isolated per site and unit. Select a business domain tab to manage details.'
            )}
          </p>
          <div className='grid gap-3 sm:grid-cols-2'>
            {enabledDomains.map((d) => (
              <OverviewDomainCard
                key={d.id}
                domain={d}
                user={user}
                onOpen={() => setActiveTab(tabValueForDomainId(d.id))}
                onAction={(action) => onTriggerAction(d.id, action)}
                moneyFormatQuota={money.formatQuota}
              />
            ))}
          </div>
        </div>
      )}

      {activeTab === WALLET_TAB && <WalletPanelContent userId={user.id} />}

      {activeTab === 'token_plan' && hasTokenPlan && (
        <TokenPlanDetailContent
          embedded
          open
          onOpenChange={(o) => {
            if (!o) setActiveTab(OVERVIEW_TAB)
          }}
          user={user}
          onDataChanged={props.onDataChanged}
        />
      )}

      {enabledDomains
        .filter(
          (d) =>
            d.id !== 'token_plan' && d.kind !== 'wallet' && activeTab === d.id
        )
        .map((d) => (
          <DomainGenericPanel
            key={d.id}
            domain={d}
            user={user}
            onTriggerAction={(action) => onTriggerAction(d.id, action)}
          />
        ))}
    </div>
  )
}

function OverviewDomainCard(props: {
  domain: UserDomainDescriptor
  user: UserDomainRow
  onOpen: () => void
  onAction: (action: UserDomainActionDescriptor) => void
  moneyFormatQuota: (q: number | null | undefined) => string
}) {
  const { t } = useTranslation()
  const { domain: d, user } = props
  const summary = user.domain_summaries?.[d.id]
  const firstAction = d.actions?.[0]

  let mainText = ''
  let subText = ''
  if (d.id === 'wallet') {
    const { walletUsed } = splitWalletUsage(
      user.used_quota,
      user.coding?.all_time_used_quota ?? 0
    )
    mainText = props.moneyFormatQuota(user.quota)
    subText = `${t('Available Balance')} · ${t('Wallet usage')} ${props.moneyFormatQuota(walletUsed)}`
  } else if (d.id === 'token_plan') {
    const coding = user.coding
    if (coding && coding.active_count > 0) {
      mainText = coding.plan_titles || 'Token Plan'
      subText =
        coding.peak_window_pct != null
          ? `${coding.peak_plan_title} · ${coding.peak_window_pct}%`
          : `${coding.active_count} ${t('Active subscriptions')}`
    } else {
      mainText = t('Pay-as-you-go only')
      subText = t('Token Plan')
    }
  } else if (summary) {
    mainText = summary.primary_text || summary.headline
    subText = summary.sub_text || summary.headline
  } else {
    mainText = t('No data')
  }

  return (
    <div className='hover:border-primary/50 flex flex-col justify-between space-y-3 rounded-xl border p-3.5 transition-colors'>
      <div>
        <div className='flex items-center justify-between gap-2'>
          <span className='inline-flex items-center gap-1.5 text-xs font-semibold'>
            <DomainIcon
              icon={d.icon}
              className='text-muted-foreground size-3.5'
            />
            {t(d.name)}
          </span>
          {firstAction && (
            <Button
              size='sm'
              variant='ghost'
              className='h-6 px-2 text-[11px]'
              onClick={() => props.onAction(firstAction)}
            >
              {t(firstAction.label)}
            </Button>
          )}
        </div>
        <div className='mt-2.5 space-y-1'>
          <div className='text-base font-semibold tabular-nums'>{mainText}</div>
          {subText && (
            <div className='text-muted-foreground text-xs'>{subText}</div>
          )}
        </div>
      </div>
      <Button
        size='sm'
        variant='outline'
        className='w-full'
        onClick={props.onOpen}
      >
        <ExternalLink className='size-3' />
        {t('Open business domain')}
      </Button>
    </div>
  )
}

function WalletPanelContent(props: { userId: number }) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const query = useQuery({
    queryKey: ['wallet-coding-overview', props.userId],
    queryFn: () => getUserCodingDetail(props.userId),
    staleTime: 30_000,
  })
  const { data } = query

  if (query.isPending) {
    return <LoadingState className='min-h-40' />
  }
  if (query.isError || !data) {
    return (
      <ErrorState
        title={t('Failed to load business domain details')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  const split = splitWalletUsage(
    data.wallet.used_quota,
    data.wallet.all_coding_used_quota
  )
  return (
    <div className='grid gap-3 sm:grid-cols-2'>
      <div className='space-y-2 rounded-xl border p-4'>
        <div className='flex items-center gap-1.5 text-xs font-medium'>
          <Wallet className='size-3.5' />
          {t('Wallet (pay-as-you-go)')}
        </div>
        <div className='text-xl font-semibold tabular-nums'>
          {money.formatQuota(data.wallet.quota)}
          <span className='text-muted-foreground ml-2 text-xs font-normal'>
            {t('Available Balance')}
          </span>
        </div>
        <div className='text-muted-foreground space-y-1 text-xs tabular-nums'>
          <div>
            {t('Wallet usage')}:{' '}
            <span className='text-foreground font-medium'>
              {money.formatQuota(split.walletUsed)}
            </span>
          </div>
          <div>
            {t('Standard sk- keys')}: {data.wallet.regular_tokens_active} /{' '}
            {data.wallet.regular_tokens_total}
          </div>
        </div>
      </div>
      <div className='space-y-2 rounded-xl border p-4'>
        <div className='flex items-center justify-between'>
          <span className='text-xs font-medium'>
            {t('Total Token Plan quota consumed')}
          </span>
          <StatusBadge label={t('Info')} variant='neutral' copyable={false} />
        </div>
        <div className='text-xl font-semibold tabular-nums'>
          {money.formatQuota(data.wallet.all_coding_used_quota)}
        </div>
        <p className='text-muted-foreground text-xs leading-relaxed'>
          {t(
            'users.used_quota and users.request_count in the database include Token Plan consumption. Standard sk- keys bill the wallet; sk-coding keys bill only the bound subscription.'
          )}
        </p>
      </div>
    </div>
  )
}
