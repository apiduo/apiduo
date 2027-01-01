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
import { ExternalLink, Plus, RefreshCw, Wallet } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetDescription,
} from '@/components/ui/sheet'
import { getCodingPlanAdminConfig } from '@/features/apiduo-coding-plan/api'
import { useCodingPlanMoney } from '@/features/apiduo-coding-plan/lib/currency'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestampToDate, formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import { getUserCodingDetail, grantUserCodingPlan } from './api'
import { splitWalletUsage } from './format'
import type { UserCodingTokenDetail } from './types'
import { UserCodingSubscriptionCard } from './user-coding-subscription-card'
import { UserSitePoolsSection } from './user-site-pools-section'

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  user: {
    id: number
    username: string
    display_name?: string
    role?: number
    status?: number
  } | null
  onDataChanged?: () => void
  /** 嵌入到多业务域抽屉 Tab 时隐藏顶部大钱包卡（抽屉已提供独立钱包 Tab）。 */
  embedded?: boolean
}

function tokenStatusMeta(status: string): {
  labelKey: string
  variant: 'success' | 'warning' | 'neutral' | 'info'
} {
  switch (status) {
    case 'active':
      return { labelKey: 'Enabled', variant: 'success' }
    case 'suspended':
      return { labelKey: 'Suspended', variant: 'warning' }
    case 'revoked':
      return { labelKey: 'Revoked', variant: 'neutral' }
    case 'expired':
      return { labelKey: 'Expired', variant: 'neutral' }
    default:
      return { labelKey: status || '-', variant: 'neutral' }
  }
}

function TokenRow(props: { token: UserCodingTokenDetail }) {
  const { t } = useTranslation()
  const meta = tokenStatusMeta(props.token.status)
  const tok = props.token
  return (
    <div className='flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs'>
      <div className='min-w-0 space-y-0.5'>
        <div className='flex flex-wrap items-center gap-2'>
          <span className='font-medium'>{tok.name || `#${tok.id}`}</span>
          <code className='text-muted-foreground font-mono text-[11px]'>
            {tok.token_prefix}…
          </code>
          <StatusBadge
            label={t(meta.labelKey)}
            variant={meta.variant}
            copyable={false}
            className='text-[10px]'
          />
        </div>
        <div className='text-muted-foreground'>
          {tok.plan_title}
          {tok.seat_id > 0
            ? ` · ${t('Seat')}: ${tok.seat_name || `#${tok.seat_id}`}`
            : ''}
          {' · '}
          {t('Last used')}:{' '}
          {tok.last_used_at > 0
            ? formatTimestampToDate(tok.last_used_at).slice(0, 16)
            : t('Never')}
        </div>
      </div>
      <div className='text-muted-foreground text-right text-[11px] tabular-nums'>
        {tok.expires_at > 0
          ? t('Expires {{date}}', {
              date: formatTimestampToDate(tok.expires_at).slice(0, 10),
            })
          : t('Never expires')}
      </div>
    </div>
  )
}

export function TokenPlanDetailContent(props: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const money = useCodingPlanMoney()
  const queryClient = useQueryClient()
  const userId = props.user?.id ?? 0

  const detailQuery = useQuery({
    queryKey: ['admin-user-coding-detail', userId],
    enabled: props.open && userId > 0,
    queryFn: () => getUserCodingDetail(userId),
    staleTime: 15_000,
  })

  const plansQuery = useQuery({
    queryKey: ['coding-plan-admin-plans-brief'],
    enabled: props.open,
    queryFn: getCodingPlanAdminConfig,
    staleTime: 5 * 60_000,
  })

  const [grantOpen, setGrantOpen] = useState(false)
  const [grantPlanId, setGrantPlanId] = useState('')
  const [granting, setGranting] = useState(false)
  const currentUser = useAuthStore((s) => s.auth.user)
  const targetRole = props.user?.role ?? 0
  const canManageTarget =
    Boolean(userId) &&
    (currentUser == null ||
      currentUser.role === 100 ||
      currentUser.role > targetRole)

  const refreshAll = async () => {
    await detailQuery.refetch()
    props.onDataChanged?.()
  }

  const handleGrant = async () => {
    const planId = Number(grantPlanId)
    if (!userId || !Number.isInteger(planId) || planId <= 0) {
      toast.error(t('Please select a subscription plan'))
      return
    }
    if (!canManageTarget) {
      toast.error(
        t('You cannot manage users of the same or higher permission level')
      )
      return
    }
    setGranting(true)
    try {
      await grantUserCodingPlan(userId, planId)
      toast.success(t('Plan granted successfully'))
      setGrantOpen(false)
      setGrantPlanId('')
      await refreshAll()
      await queryClient.invalidateQueries({ queryKey: ['users'] })
      await queryClient.invalidateQueries({ queryKey: ['users-with-domains'] })
    } catch (err) {
      handleServerError(err, t('Operation failed'))
    } finally {
      setGranting(false)
    }
  }

  const detail = detailQuery.data
  // 只展示可开通的 Coding 套餐（后端 validateSubscriptionBindablePlan 会拒绝普通历史套餐）。
  const grantablePlans = (plansQuery.data?.plans ?? []).filter(
    (p) => p.coding_enabled
  )
  const walletSplit = detail
    ? splitWalletUsage(
        detail.wallet.used_quota,
        detail.wallet.all_coding_used_quota
      )
    : { walletUsed: 0 }

  return (
    <>
      <div className={sideDrawerFormClassName()}>
        {detailQuery.isPending && <LoadingState className='min-h-40' />}
        {detailQuery.isError && (
          <ErrorState
            title={t('Failed to load Token Plan details')}
            onRetry={() => void detailQuery.refetch()}
          />
        )}

        {detail && (
          <>
            {/* 账户双轨概览 */}
            <div
              className={
                props.embedded
                  ? 'grid gap-3 sm:grid-cols-1'
                  : 'grid gap-3 sm:grid-cols-2'
              }
            >
              {!props.embedded && (
                <div className='space-y-2 rounded-xl border p-3.5'>
                  <div className='flex items-center justify-between'>
                    <span className='flex items-center gap-1.5 text-xs font-medium'>
                      <Wallet className='size-3.5' />
                      {t('Wallet (pay-as-you-go)')}
                    </span>
                    <span className='text-muted-foreground text-[11px]'>
                      {t('Standard sk- keys')}
                    </span>
                  </div>
                  <div className='text-lg font-semibold tabular-nums'>
                    {money.formatQuota(detail.wallet.quota)}
                    <span className='text-muted-foreground ml-2 text-xs font-normal'>
                      {t('Available Balance')}
                    </span>
                  </div>
                  <div className='text-muted-foreground space-y-0.5 text-xs tabular-nums'>
                    <div>
                      {t('Wallet usage')}:{' '}
                      <span className='text-foreground font-medium'>
                        {money.formatQuota(walletSplit.walletUsed)}
                      </span>
                    </div>
                    <div>
                      {t('Standard keys active / total')}:{' '}
                      {detail.wallet.regular_tokens_active} /{' '}
                      {detail.wallet.regular_tokens_total}
                    </div>
                  </div>
                  <p className='text-muted-foreground border-t pt-2 text-[11px] leading-relaxed'>
                    {t(
                      'users.used_quota and users.request_count in the database include Token Plan consumption. Standard sk- keys bill the wallet; sk-coding keys bill only the bound subscription.'
                    )}
                  </p>
                </div>
              )}
              <div className='space-y-2 rounded-xl border p-3.5'>
                <div className='flex items-center justify-between'>
                  <span className='text-xs font-medium'>
                    {detail.display_name || 'Token Plan'}
                  </span>
                  {detail.enabled ? (
                    <StatusBadge
                      label={t('On sale')}
                      variant='success'
                      copyable={false}
                    />
                  ) : (
                    <StatusBadge
                      label={t('Sales paused')}
                      variant='warning'
                      copyable={false}
                    />
                  )}
                </div>
                <div className='text-lg font-semibold tabular-nums'>
                  {detail.active_count}
                  <span className='text-muted-foreground ml-2 text-xs font-normal'>
                    {t('Active subscriptions')}
                  </span>
                </div>
                <div className='text-muted-foreground space-y-0.5 text-xs tabular-nums'>
                  <div>
                    {t('Last 7 days Token Plan usage')}:{' '}
                    <span className='text-foreground font-medium'>
                      {detail.usage_7d_available
                        ? money.formatQuota(detail.usage_7d_quota)
                        : '-'}
                    </span>
                    {detail.usage_7d_available
                      ? ` (${formatNumber(detail.usage_7d_requests, locale)} ${t('requests')})`
                      : ''}
                  </div>
                  <div>
                    {t('Dedicated sk-coding keys')}:{' '}
                    {
                      detail.tokens.filter((tk) => tk.status === 'active')
                        .length
                    }{' '}
                    / {detail.tokens.length}
                  </div>
                </div>
                <div className='flex items-center gap-2 border-t pt-2'>
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    className='h-7 text-xs'
                    disabled={!canManageTarget}
                    title={
                      !canManageTarget
                        ? t(
                            'You cannot manage users of the same or higher permission level'
                          )
                        : undefined
                    }
                    onClick={() => {
                      setGrantOpen(true)
                    }}
                  >
                    <Plus className='size-3.5' />
                    {t('Grant plan')}
                  </Button>
                  <Button
                    type='button'
                    size='sm'
                    variant='ghost'
                    className='h-7 text-xs'
                    disabled={detailQuery.isFetching}
                    onClick={() => void detailQuery.refetch()}
                  >
                    <RefreshCw className='size-3.5' />
                    {t('Refresh')}
                  </Button>
                  <a
                    href='/system-settings/site/coding-plan'
                    target='_blank'
                    rel='noreferrer'
                    className='text-primary ml-auto inline-flex items-center gap-1 text-xs hover:underline'
                  >
                    {t('Plan settings')}
                    <ExternalLink className='size-3' />
                  </a>
                </div>
              </div>
            </div>

            {detail.subscriptions.length > 1 && (
              <p className='text-muted-foreground text-[11px] leading-relaxed'>
                {t(
                  'Overview 7-day usage sums all Token Plan logs for this user; per-plan figures below are grouped by bound subscription and may differ for historical unbound logs.'
                )}
              </p>
            )}

            {detail.site_pools && detail.site_pools.length > 0 && (
              <UserSitePoolsSection sitePools={detail.site_pools} />
            )}

            {/* 订阅列表 */}
            <SideDrawerSection>
              <SideDrawerSectionHeader
                title={t('Token Plan subscriptions')}
                description={t(
                  'A user can hold multiple active subscriptions at once. Dedicated tokens are bound to a specific subscription.'
                )}
              />
              {detail.subscriptions.length === 0 ? (
                <EmptyState
                  title={t('No Token Plan subscriptions yet')}
                  description={t(
                    'This account only uses pay-as-you-go wallet billing, or has never been granted a Token Plan.'
                  )}
                  action={
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={!canManageTarget}
                      onClick={() => setGrantOpen(true)}
                    >
                      <Plus className='size-3.5' />
                      {t('Grant plan')}
                    </Button>
                  }
                  className='min-h-28'
                />
              ) : (
                <div className='space-y-3'>
                  {detail.subscriptions.map((item) => (
                    <UserCodingSubscriptionCard
                      key={item.subscription.id}
                      item={item}
                      displayName={detail.display_name}
                      targetUserRole={props.user?.role ?? 0}
                      onChanged={refreshAll}
                    />
                  ))}
                </div>
              )}
            </SideDrawerSection>

            {/* 专用令牌 */}
            <SideDrawerSection>
              <SideDrawerSectionHeader
                title={t('Dedicated Token Plan keys (sk-coding-)')}
                description={t(
                  'These keys live in coding_plan_tokens and do not appear in the normal API Keys page. Only the user themselves can create or reveal them.'
                )}
              />
              {detail.tokens.length === 0 ? (
                <p className='text-muted-foreground rounded-md border border-dashed p-4 text-center text-xs'>
                  {t('No dedicated keys created for this account yet.')}
                </p>
              ) : (
                <div className='space-y-2'>
                  {detail.tokens.map((tok) => (
                    <TokenRow key={tok.id} token={tok} />
                  ))}
                </div>
              )}
            </SideDrawerSection>
          </>
        )}
      </div>

      <Dialog open={grantOpen} onOpenChange={setGrantOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t('Grant Token Plan')} · {props.user?.username}
            </DialogTitle>
          </DialogHeader>
          <div className='space-y-3 py-2 text-sm'>
            <p className='text-muted-foreground text-xs leading-relaxed'>
              {t(
                'Manually granting creates a new subscription immediately without charging the wallet. If the user already has active subscriptions, this adds an additional subscription rather than extending the existing one.'
              )}
            </p>
            <div className='space-y-1.5'>
              <Label>{t('Select subscription plan')}</Label>
              <Select
                value={grantPlanId}
                onValueChange={(v) => setGrantPlanId(v ?? '')}
              >
                <SelectTrigger className='w-full'>
                  <SelectValue placeholder={t('Select subscription plan')}>
                    {grantPlanId
                      ? (grantablePlans.find(
                          (p) => String(p.id) === grantPlanId
                        )?.title ?? t('Select subscription plan'))
                      : t('Select subscription plan')}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {grantablePlans.map((p) => (
                    <SelectItem key={p.id} value={String(p.id)}>
                      {p.title} ({money.formatPrice(p.price_amount)}) ·{' '}
                      {p.enabled ? t('Enabled') : t('Disabled / draft')}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <DialogFooter>
            <Button
              variant='outline'
              onClick={() => setGrantOpen(false)}
              disabled={granting}
            >
              {t('Cancel')}
            </Button>
            <Button onClick={handleGrant} disabled={granting || !grantPlanId}>
              {t('Confirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}

export function UserCodingDetailDrawer(props: Props) {
  const { t } = useTranslation()
  return (
    <Sheet open={props.open} onOpenChange={props.onOpenChange}>
      <SheetContent className={sideDrawerContentClassName('sm:max-w-3xl')}>
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>{t('Token Plan & Wallet Overview')}</SheetTitle>
          <SheetDescription>
            {props.user?.display_name || props.user?.username || ''} ·{' '}
            {props.user?.username} (ID: {props.user?.id})
          </SheetDescription>
        </SheetHeader>
        {props.open && (
          <TokenPlanDetailContent
            open={props.open}
            onOpenChange={props.onOpenChange}
            user={props.user}
            onDataChanged={props.onDataChanged}
          />
        )}
      </SheetContent>
    </Sheet>
  )
}
