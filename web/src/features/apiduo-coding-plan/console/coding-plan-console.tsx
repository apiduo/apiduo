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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ArrowUpRight,
  ChartColumn,
  CreditCard,
  KeyRound,
  LayoutDashboard,
  Terminal,
  Users,
  type LucideIcon,
} from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'

import {
  CODING_PLAN_SCOPED_USAGE_QUERY_KEY,
  CODING_PLAN_CATALOG_QUERY_KEY,
  CODING_PLAN_STATUS_QUERY_KEY,
  getCodingPlanCatalog,
  getCodingPlanStatus,
  resetCodingPlanSubscription,
} from '../api'
import {
  CODING_PLAN_TABS,
  setCodingPlanTab,
  useCodingPlanTab,
  type CodingPlanTab,
} from '../lib/console-tab'
import {
  findActivePoolOfKind,
  resolveSitePoolKind,
  sitePoolKindLabel,
} from '../lib/credit-pools'
import { useCodingPlanDisplayName } from '../lib/display-name'
import { invalidateCodingPlanReaderQueries } from '../lib/invalidate-readers'
import { useInviteCapture } from '../lib/invite-capture'
import { resolveCodingPlanPurchaseContext } from '../lib/plan-relation'
import { useCurrentSiteContext } from '../lib/site-context'
import { useCodingSurface } from '../lib/surface'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanPublicView,
} from '../types'

import '../standalone/coding-surface.css'
import { CodingPlanIntegrationCard } from './coding-plan-integration-guide'
import { CodingPlanInviteCard } from './coding-plan-invite-card'
import {
  CodingPlanEmptyState,
  CodingPlanOverview,
  CodingPlanShowcase,
} from './coding-plan-overview'
import { CodingPlanPlansSection } from './coding-plan-plans'
import { CodingPlanPurchaseDialog } from './coding-plan-purchase-dialog'
import { CodingPlanTeamPage } from './coding-plan-team-page'
import { CodingPlanTokensCard } from './coding-plan-tokens-card'
import { CodingPlanUsagePage } from './coding-plan-usage-page'
import { CreditsWorkBuddyImport } from './credits-workbuddy-import'
import { SitePoolBalanceOverview } from './site-pool-balance-overview'
import { TokenPlanRemindSwitchCard } from './token-plan-remind-switch-card'

const TAB_ICONS: Record<CodingPlanTab, LucideIcon> = {
  overview: LayoutDashboard,
  usage: ChartColumn,
  team: Users,
  tokens: KeyRound,
  guide: Terminal,
  plans: CreditCard,
}

function CodingPlanPayNotice(props: { status: string; displayName: string }) {
  const { t } = useTranslation()
  let message: string
  if (props.status === 'success') {
    message = t(
      'Payment completed. Your {{name}} subscription will appear here shortly.',
      { name: props.displayName }
    )
  } else if (props.status === 'pending') {
    message = t('Payment is pending confirmation.')
  } else {
    message = t('Payment was not completed. You can try again.')
  }
  const isError = props.status !== 'success' && props.status !== 'pending'
  return (
    <div
      role='status'
      className={cn('cs-notice', isError && 'cs-notice--error')}
    >
      {message}
    </div>
  )
}

export function CodingPlanConsole() {
  const { capturing } = useInviteCapture()
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  // 视觉按门面分流：coding 门面用独立霓虹皮肤（.cs-surface），
  // full 门面嵌在 apiduo 外壳里，改用跟随主站主题的中性样式（.cs-plain）。
  const neon = useCodingSurface() === 'coding'
  const siteContext = useCurrentSiteContext()
  const fallbackDisplayName = useCodingPlanDisplayName()
  const contentRef = useRef<HTMLDivElement | null>(null)
  const tab = useCodingPlanTab()
  const [purchasePlan, setPurchasePlan] = useState<CodingPlanPublicView | null>(
    null
  )
  // 支付回跳带 ?pay=success|...：首次渲染直接读地址栏作为提示来源，
  // 不在 effect 里再写一次 state（地址栏清理与补刷仍由 effect 完成）。
  const [payNotice] = useState<string | null>(() =>
    new URLSearchParams(window.location.search).get('pay')
  )
  const [resetTarget, setResetTarget] =
    useState<CodingPlanCurrentSubscription | null>(null)

  const catalogQuery = useQuery({
    queryKey: CODING_PLAN_CATALOG_QUERY_KEY,
    queryFn: getCodingPlanCatalog,
  })
  const statusQuery = useQuery({
    queryKey: CODING_PLAN_STATUS_QUERY_KEY,
    queryFn: getCodingPlanStatus,
  })

  useEffect(() => {
    if (!payNotice) return undefined
    const params = new URLSearchParams(window.location.search)
    if (!params.has('pay')) return undefined
    params.delete('pay')
    const query = params.toString()
    window.history.replaceState(
      {},
      '',
      `${window.location.pathname}${query ? `?${query}` : ''}${window.location.hash}`
    )
    if (payNotice !== 'success') return undefined
    // 支付成功回跳：直接切到概览展示新订阅；渠道回调可能晚于浏览器回跳，
    // 立即刷新一次并在 1.5s / 4s 各补刷一次，避免停在旧的状态查询结果上。
    setCodingPlanTab('overview')
    const refresh = () => {
      invalidateCodingPlanReaderQueries(queryClient)
    }
    refresh()
    const timers = [1500, 4000].map((delay) =>
      window.setTimeout(refresh, delay)
    )
    return () => {
      timers.forEach((timer) => window.clearTimeout(timer))
    }
  }, [payNotice, queryClient])

  const selectTab = (next: CodingPlanTab) => {
    setCodingPlanTab(next)
    const scroller = contentRef.current?.closest('.overflow-auto')
    if (scroller) scroller.scrollTop = 0
  }

  const refreshAfterPurchase = () => {
    // 余额购买成功后余额（purchase-self）与用量/令牌也可能变化，统一失效全部读者查询。
    invalidateCodingPlanReaderQueries(queryClient)
  }

  // 落地页直达购买：?plan=<id> 自动打开对应套餐购买弹窗；?import=workbuddy 高亮并滚动到一键导入卡片。
  // 安全约束：import 参数只定位高亮卡片，不自动调用 handleImport（创建专属 Key 必须由用户点击按钮确认）。
  const [importHighlight, setImportHighlight] = useState(false)
  const handledDeepLinkRef = useRef<string | null>(null)
  useEffect(() => {
    if (typeof window === 'undefined') return
    const params = new URLSearchParams(window.location.search)
    const planParam = params.get('plan')
    const importParam = params.get('import')
    if (!planParam && !importParam) return
    const deeplinkKey = `${window.location.pathname}?${params.toString()}`
    if (handledDeepLinkRef.current === deeplinkKey) return
    if (planParam && catalogQuery.isLoading && !catalogQuery.data) return
    handledDeepLinkRef.current = deeplinkKey

    const timers: number[] = []
    if (importParam === 'workbuddy') {
      timers.push(window.setTimeout(() => setImportHighlight(true), 0))
      timers.push(
        window.setTimeout(() => {
          document
            .querySelector('[data-testid="credits-wb-import-card"]')
            ?.scrollIntoView({ behavior: 'smooth', block: 'center' })
        }, 320)
      )
    }
    if (planParam) {
      const targetPlan = (catalogQuery.data?.plans ?? []).find(
        (p) => String(p.id) === planParam
      )
      timers.push(
        window.setTimeout(() => {
          if (targetPlan) setPurchasePlan(targetPlan)
        }, 0)
      )
    }

    params.delete('import')
    params.delete('plan')
    const q = params.toString()
    window.history.replaceState(
      {},
      '',
      `${window.location.pathname}${q ? `?${q}` : ''}`
    )
    return () => timers.forEach((id) => window.clearTimeout(id))
  }, [catalogQuery.data, catalogQuery.isLoading])

  useEffect(() => {
    if (!importHighlight) return
    const timer = window.setTimeout(() => setImportHighlight(false), 3200)
    return () => window.clearTimeout(timer)
  }, [importHighlight])

  const resetMutation = useMutation({
    mutationFn: (subscriptionId: number) =>
      resetCodingPlanSubscription(subscriptionId),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_STATUS_QUERY_KEY,
      })
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_CATALOG_QUERY_KEY,
      })
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_SCOPED_USAGE_QUERY_KEY,
      })
      setResetTarget(null)
      toast.success(t('Window usage reset'))
    },
    onError: (error) => {
      setResetTarget(null)
      handleServerError(error, t('Failed to reset window usage'))
    },
  })

  const loading = catalogQuery.isLoading || statusQuery.isLoading
  const failed =
    (catalogQuery.isError && !catalogQuery.data) ||
    (statusQuery.isError && !statusQuery.data)
  const displayName =
    statusQuery.data?.display_name ||
    catalogQuery.data?.display_name ||
    fallbackDisplayName
  const enabled =
    statusQuery.data?.enabled ?? catalogQuery.data?.enabled ?? false
  const current = statusQuery.data?.current ?? null
  const subscriptions =
    statusQuery.data?.subscriptions ?? (current ? [current] : [])
  const plans = catalogQuery.data?.plans ?? []
  const isCreditsSite =
    siteContext?.template_key === 'credits-v1' ||
    siteContext?.unit?.kind === 'credits'
  // 购买弹层按「当前生效订阅 × 在售目录」判定续费 / 升级 / 降级，用于明示两条订阅并存。
  const purchaseContext = purchasePlan
    ? resolveCodingPlanPurchaseContext(purchasePlan, plans, subscriptions)
    : null

  const retry = () => {
    void catalogQuery.refetch()
    void statusQuery.refetch()
  }

  let body: ReactNode
  if (loading) {
    body = (
      <div className='space-y-3'>
        <Skeleton className='h-[72px] w-full rounded-2xl' />
        <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
          <Skeleton className='h-[136px] rounded-2xl' />
          <Skeleton className='h-[136px] rounded-2xl' />
          <Skeleton className='h-[136px] rounded-2xl' />
          <Skeleton className='h-[136px] rounded-2xl' />
        </div>
        <Skeleton className='h-12 w-full rounded-2xl' />
        <Skeleton className='h-[320px] w-full rounded-2xl' />
      </div>
    )
  } else if (failed) {
    body = (
      <div className='cs-empty'>
        <span className='text-muted-foreground text-sm'>
          {t('Failed to load coding plan')}
        </span>
        <div className='mt-3'>
          <Button type='button' size='sm' variant='outline' onClick={retry}>
            {t('Retry')}
          </Button>
        </div>
      </div>
    )
  } else {
    let tabBody: ReactNode
    if (tab === 'usage') {
      tabBody = subscriptions.length ? (
        <div className='flex flex-col gap-5'>
          {isCreditsSite ? (
            <SitePoolBalanceOverview
              siteKey={siteContext?.site_key}
              onOpenTab={selectTab}
            />
          ) : null}
          <CodingPlanUsagePage subscriptions={subscriptions} />
        </div>
      ) : isCreditsSite ? (
        <SitePoolBalanceOverview
          siteKey={siteContext?.site_key}
          onOpenTab={selectTab}
        />
      ) : (
        <CodingPlanEmptyState displayName={displayName} />
      )
    } else if (tab === 'team') {
      tabBody = (
        <CodingPlanTeamPage
          subscriptions={subscriptions}
          onOpenTab={selectTab}
        />
      )
    } else if (tab === 'tokens') {
      tabBody = (
        <CodingPlanTokensCard
          subscriptions={subscriptions}
          onOpenTab={selectTab}
        />
      )
    } else if (tab === 'guide') {
      tabBody = <CodingPlanIntegrationCard displayName={displayName} />
    } else if (tab === 'plans') {
      tabBody = (
        <div className='flex flex-col gap-5'>
          {!isCreditsSite && !siteContext && subscriptions.length > 0 ? (
            <TokenPlanRemindSwitchCard />
          ) : null}
          <CodingPlanPlansSection
            displayName={displayName}
            plans={plans}
            subscriptions={subscriptions}
            onPurchase={setPurchasePlan}
          />
        </div>
      )
    } else if (subscriptions.length > 0) {
      tabBody = (
        <div className='flex flex-col gap-5'>
          {!isCreditsSite && !siteContext ? (
            <TokenPlanRemindSwitchCard />
          ) : null}
          <CodingPlanOverview
            displayName={displayName}
            siteKey={siteContext?.site_key}
            subscriptions={subscriptions}
            onReset={setResetTarget}
            onOpenTab={selectTab}
          />
        </div>
      )
    } else {
      tabBody = (
        <>
          <CodingPlanEmptyState displayName={displayName} />
          {enabled ? (
            <CodingPlanPlansSection
              displayName={displayName}
              plans={plans}
              subscriptions={subscriptions}
              onPurchase={setPurchasePlan}
            />
          ) : null}
          <CodingPlanShowcase displayName={displayName} onOpenTab={selectTab} />
        </>
      )
    }

    body = (
      <>
        {siteContext?.template_key === 'credits-v1' &&
        subscriptions.length > 0 ? (
          <div
            data-testid='workbuddy-import-anchor'
            style={
              importHighlight
                ? {
                    outline: '3px solid var(--primary, #00b578)',
                    outlineOffset: 4,
                    borderRadius: 14,
                    transition: 'outline-color 0.3s ease',
                  }
                : undefined
            }
          >
            <CreditsWorkBuddyImport subscriptions={subscriptions} neon={neon} />
          </div>
        ) : null}
        {payNotice && (
          <CodingPlanPayNotice status={payNotice} displayName={displayName} />
        )}

        {!enabled && (
          <div className='cs-banner'>
            <p className='font-medium'>
              {t('{{name}} is not on sale right now.', {
                name: displayName,
              })}
            </p>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'Existing subscriptions stay visible here. Sales reopen when {{name}} is enabled.',
                { name: displayName }
              )}
            </p>
          </div>
        )}

        {tabBody}
        {/* 等 touch 写入候选 Cookie 后再挂载邀请卡，不延迟套餐或购买入口。 */}
        {tab === 'overview' && !capturing && <CodingPlanInviteCard />}
      </>
    )
  }

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>
          {neon ? <span className='cs-title'>{displayName}</span> : displayName}
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          {current && enabled && plans.length > 0 && tab !== 'plans' ? (
            <Button
              type='button'
              size='sm'
              className={neon ? 'cs-btn-glow' : undefined}
              onClick={() => selectTab('plans')}
            >
              <ArrowUpRight className='size-3.5' aria-hidden />
              {siteContext?.template_key === 'credits-v1'
                ? t('Top up credits')
                : t('Renew or upgrade')}
            </Button>
          ) : null}
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div
            className={cn('cs-console-root', neon ? 'cs-surface' : 'cs-plain')}
          >
            <div ref={contentRef} className='cs-page'>
              {/* 窄屏兜底：桌面端分栏标签在顶部栏（AppHeader / 独立门面顶栏）里。 */}
              <nav
                aria-label={t('Console')}
                className='cs-tabsbar cs-fallback-tabs'
              >
                <div className='cs-tabs'>
                  {CODING_PLAN_TABS.map((item) => {
                    const Icon = TAB_ICONS[item.id]
                    const active = tab === item.id
                    return (
                      <button
                        key={item.id}
                        type='button'
                        onClick={() => selectTab(item.id)}
                        aria-current={active ? 'page' : undefined}
                        className={cn('cs-tab', active && 'is-active')}
                      >
                        <Icon className='size-4' aria-hidden />
                        {t(item.labelKey)}
                      </button>
                    )
                  })}
                </div>
              </nav>
              <div className='cs-content flex flex-col gap-5'>{body}</div>
            </div>
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <CodingPlanPurchaseDialog
        open={!!purchasePlan}
        onOpenChange={(open) => {
          if (!open) setPurchasePlan(null)
        }}
        plan={purchasePlan}
        relation={purchaseContext?.relation}
        currentPlanTitle={purchaseContext?.currentPlanTitle}
        currentEndTime={purchaseContext?.currentEndTime}
        samePoolEndTime={
          purchasePlan
            ? findActivePoolOfKind(
                resolveSitePoolKind(purchasePlan),
                subscriptions
              )?.end_time
            : undefined
        }
        samePoolTitle={
          purchasePlan
            ? (() => {
                const hit = findActivePoolOfKind(
                  resolveSitePoolKind(purchasePlan),
                  subscriptions
                )
                return hit
                  ? `${sitePoolKindLabel(resolveSitePoolKind(hit), t)} (${hit.plan_title || hit.user_subscription_id})`
                  : undefined
              })()
            : undefined
        }
        onPurchased={refreshAfterPurchase}
      />
      {resetTarget && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !resetMutation.isPending) setResetTarget(null)
          }}
          className={neon ? 'cs-surface cs-dialog' : undefined}
          title={t('Reset window usage')}
          desc={t(
            'This consumes 1 reset credit and clears the used quota in both rolling windows. Monthly quota is not restored. Continue?'
          )}
          confirmText={t('Reset window usage')}
          handleConfirm={() =>
            resetMutation.mutate(resetTarget.user_subscription_id)
          }
          isLoading={resetMutation.isPending}
        />
      )}
    </>
  )
}
