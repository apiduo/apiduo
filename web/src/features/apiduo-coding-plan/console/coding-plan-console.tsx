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
import { useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { SectionPageLayout } from '@/components/layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Progress } from '@/components/ui/progress'
import { Skeleton } from '@/components/ui/skeleton'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { formatQuota, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  CODING_PLAN_CATALOG_QUERY_KEY,
  CODING_PLAN_STATUS_QUERY_KEY,
  getCodingPlanCatalog,
  getCodingPlanStatus,
  resetCodingPlanSubscription,
} from '../api'
import { useCodingPlanDisplayName } from '../lib/display-name'
import {
  formatCodingPlanDuration,
  formatCodingWindowDuration,
  formatPlanPrice,
} from '../lib/format'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanPublicView,
} from '../types'
import { CodingPlanPurchaseDialog } from './coding-plan-purchase-dialog'
import { CodingPlanTokensCard } from './coding-plan-tokens-card'

function LimitTile(props: { label: string; value: string }) {
  return (
    <div className='rounded-lg border px-3 py-2'>
      <div className='text-muted-foreground text-xs'>{props.label}</div>
      <div className='mt-0.5 font-mono text-sm font-medium'>{props.value}</div>
    </div>
  )
}

function TagList(props: { items: string[] }) {
  if (props.items.length === 0) {
    return <span className='text-muted-foreground text-xs'>—</span>
  }
  return (
    <div className='flex flex-wrap gap-1.5'>
      {props.items.map((item) => (
        <span
          key={item}
          className='bg-muted rounded px-1.5 py-0.5 font-mono text-xs'
        >
          {item}
        </span>
      ))}
    </div>
  )
}

function CurrentSubscriptionCard(props: {
  current: CodingPlanCurrentSubscription
  displayName: string
  onReset: (current: CodingPlanCurrentSubscription) => void
}) {
  const { t } = useTranslation()
  const { current, displayName } = props
  const shortWindow = formatCodingWindowDuration(
    current.coding_window_short_seconds,
    t
  )
  const longWindow = formatCodingWindowDuration(
    current.coding_window_long_seconds,
    t
  )
  const total = Math.max(current.amount_total, 0)
  const used = Math.max(current.amount_used, 0)
  const percent =
    total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0
  const remaining = Math.max(total - used, 0)

  return (
    <Card>
      <CardHeader>
        <div className='flex flex-wrap items-start justify-between gap-3'>
          <div className='space-y-1'>
            <CardTitle className='flex flex-wrap items-center gap-2'>
              {current.plan_title || displayName}
              <Badge variant='secondary'>{t('Active')}</Badge>
            </CardTitle>
            <CardDescription>
              {t(
                'Limits below were captured when the subscription was purchased.'
              )}
            </CardDescription>
          </div>
          <div className='text-muted-foreground text-xs'>
            {t('Valid')}: {formatTimestampToDate(current.start_time)} ~{' '}
            {formatTimestampToDate(current.end_time)}
          </div>
        </div>
      </CardHeader>
      <CardContent className='space-y-5'>
        <div>
          <div className='flex flex-wrap items-baseline justify-between gap-2 text-sm'>
            <span className='font-medium'>{t('Monthly quota')}</span>
            <span className='font-mono text-xs'>
              {formatQuota(used)} / {formatQuota(total)} ({percent}%)
            </span>
          </div>
          <Progress value={percent} className='mt-2 h-1.5' />
          <p className='text-muted-foreground mt-1.5 text-xs'>
            {t('Remaining')}: {formatQuota(remaining)}
          </p>
        </div>

        <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
          <LimitTile
            label={`${t('Short window quota')} (${shortWindow})`}
            value={`${formatQuota(current.window_5h_used)} / ${formatQuota(current.coding_window_5h_quota)}`}
          />
          <LimitTile
            label={`${t('Long window quota')} (${longWindow})`}
            value={`${formatQuota(current.window_week_used)} / ${formatQuota(current.coding_window_week_quota)}`}
          />
          <LimitTile
            label={t('Concurrency limit')}
            value={`${current.concurrency_active} / ${current.coding_concurrency_limit}`}
          />
          <LimitTile
            label={t('Token limit')}
            value={String(current.coding_token_limit)}
          />
        </div>

        {current.reset_total > 0 ? (
          <div className='flex flex-wrap items-center justify-between gap-3 rounded-lg border px-3 py-2'>
            <div>
              <div className='text-muted-foreground text-xs'>
                {t('Reset credits')}
              </div>
              <div className='mt-0.5 font-mono text-sm font-medium'>
                {current.reset_remaining} / {current.reset_total}
              </div>
            </div>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={current.reset_remaining <= 0}
              onClick={() => props.onReset(current)}
            >
              {t('Reset window usage')}
            </Button>
          </div>
        ) : null}

        <div className='grid gap-3 sm:grid-cols-2'>
          <div className='space-y-1.5'>
            <div className='text-xs font-medium'>{t('Protocols')}</div>
            <TagList items={current.coding_protocols} />
          </div>
          <div className='space-y-1.5'>
            <div className='text-xs font-medium'>{t('Models')}</div>
            <TagList items={current.coding_model_prefixes} />
          </div>
        </div>
      </CardContent>
    </Card>
  )
}

function CodingPlanIntegrationCard(props: { displayName: string }) {
  const { t } = useTranslation()
  const baseUrl = `${window.location.origin}/v1`
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          {t('{{name}} integration guide', { name: props.displayName })}
        </CardTitle>
        <CardDescription>
          {t('Use the {{name}} token to connect your client.', {
            name: props.displayName,
          })}
        </CardDescription>
      </CardHeader>
      <CardContent className='space-y-3 text-sm'>
        <div className='flex items-center gap-2'>
          <span className='font-mono text-xs'>{baseUrl}</span>
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={() => void copyToClipboard(baseUrl)}
          >
            {t('Copy Base URL')}
          </Button>
        </div>
        <div className='space-y-1 text-xs'>
          <div>
            {t('Claude Code')}: <code>ANTHROPIC_BASE_URL={baseUrl}</code>{' '}
            {t('Example; follow your client version documentation.')}
          </div>
          <div>
            {t('Codex CLI')}: <code>OPENAI_BASE_URL={baseUrl}</code>{' '}
            {t('Example; follow your client version documentation.')}
          </div>
          <div>
            {t('Supported paths')}: <code>/v1/messages</code>,{' '}
            <code>/v1/responses</code>, <code>/v1/chat/completions</code>
          </div>
        </div>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Use a {{name}} token with the sk-coding- prefix. The plaintext token is shown only once when created; see the token card below.',
            { name: props.displayName }
          )}
        </p>
      </CardContent>
    </Card>
  )
}

function CodingPlanCard(props: {
  plan: CodingPlanPublicView
  onPurchase: () => void
}) {
  const { t } = useTranslation()
  const { plan } = props
  const limitReached =
    plan.max_purchase_per_user > 0 &&
    plan.purchased_count >= plan.max_purchase_per_user

  return (
    <Card className='flex flex-col'>
      <CardHeader>
        <CardTitle>{plan.title}</CardTitle>
        {plan.subtitle ? (
          <CardDescription>{plan.subtitle}</CardDescription>
        ) : null}
        <div className='flex items-baseline gap-1 pt-1'>
          <span className='text-2xl font-semibold'>
            {formatPlanPrice(plan.price_amount)}
          </span>
          <span className='text-muted-foreground text-xs'>
            {formatCodingPlanDuration(plan, t)}
          </span>
        </div>
      </CardHeader>
      <CardContent className='flex flex-1 flex-col gap-4'>
        <div className='grid grid-cols-2 gap-x-3 gap-y-2 text-xs'>
          <div>
            {t('Monthly quota')}:{' '}
            <span className='font-mono'>{formatQuota(plan.total_amount)}</span>
          </div>
          <div>
            {t('Short window quota')} (
            {formatCodingWindowDuration(plan.coding_window_short_seconds, t)}):{' '}
            <span className='font-mono'>
              {formatQuota(plan.coding_window_5h_quota)}
            </span>
          </div>
          <div>
            {t('Long window quota')} (
            {formatCodingWindowDuration(plan.coding_window_long_seconds, t)}):{' '}
            <span className='font-mono'>
              {formatQuota(plan.coding_window_week_quota)}
            </span>
          </div>
          <div>
            {t('Concurrency limit')}:{' '}
            <span className='font-mono'>{plan.coding_concurrency_limit}</span>
          </div>
          <div>
            {t('Token limit')}:{' '}
            <span className='font-mono'>{plan.coding_token_limit}</span>
          </div>
          {plan.coding_reset_limit > 0 ? (
            <div>
              {t('Included resets')}:{' '}
              <span className='font-mono'>{plan.coding_reset_limit}</span>
            </div>
          ) : null}
        </div>

        <div className='space-y-1.5'>
          <div className='text-xs font-medium'>{t('Protocols')}</div>
          <TagList items={plan.coding_protocols} />
        </div>
        <div className='space-y-1.5'>
          <div className='text-xs font-medium'>{t('Models')}</div>
          <TagList items={plan.coding_model_prefixes} />
        </div>

        <div className='mt-auto space-y-1.5 border-t pt-4'>
          <Button
            type='button'
            className='w-full'
            disabled={limitReached}
            onClick={props.onPurchase}
          >
            {limitReached ? t('Purchase limit reached') : t('Subscribe Now')}
          </Button>
          {limitReached && (
            <p className='text-muted-foreground text-center text-[11px]'>
              {plan.purchased_count}/{plan.max_purchase_per_user}
            </p>
          )}
        </div>
      </CardContent>
    </Card>
  )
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
    <Card className={isError ? 'border-destructive/50' : undefined}>
      <CardContent className='py-3 text-sm'>{message}</CardContent>
    </Card>
  )
}

export function CodingPlanConsole() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const fallbackDisplayName = useCodingPlanDisplayName()
  const [purchasePlan, setPurchasePlan] = useState<CodingPlanPublicView | null>(
    null
  )
  const [payNotice, setPayNotice] = useState<string | null>(null)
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
    const params = new URLSearchParams(window.location.search)
    const status = params.get('pay')
    if (!status) return
    setPayNotice(status)
    params.delete('pay')
    const query = params.toString()
    window.history.replaceState(
      {},
      '',
      `${window.location.pathname}${query ? `?${query}` : ''}${window.location.hash}`
    )
    if (status === 'success') {
      // 在线支付的回调可能晚于浏览器回跳，先刷新一次，再补一次延迟刷新。
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_STATUS_QUERY_KEY,
      })
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_CATALOG_QUERY_KEY,
      })
      const timer = window.setTimeout(() => {
        void queryClient.invalidateQueries({
          queryKey: CODING_PLAN_STATUS_QUERY_KEY,
        })
        void queryClient.invalidateQueries({
          queryKey: CODING_PLAN_CATALOG_QUERY_KEY,
        })
      }, 3000)
      return () => window.clearTimeout(timer)
    }
    return undefined
  }, [queryClient])

  const refreshAfterPurchase = () => {
    void queryClient.invalidateQueries({
      queryKey: CODING_PLAN_STATUS_QUERY_KEY,
    })
    void queryClient.invalidateQueries({
      queryKey: CODING_PLAN_CATALOG_QUERY_KEY,
    })
  }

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

  const retry = () => {
    void catalogQuery.refetch()
    void statusQuery.refetch()
  }

  let body: ReactNode
  if (loading) {
    body = (
      <div className='space-y-4'>
        <Skeleton className='h-56 w-full' />
        <Skeleton className='h-64 w-full' />
      </div>
    )
  } else if (failed) {
    body = (
      <div className='flex min-h-40 flex-col items-center justify-center gap-3 text-sm'>
        <span className='text-muted-foreground'>
          {t('Failed to load coding plan')}
        </span>
        <Button type='button' size='sm' variant='outline' onClick={retry}>
          {t('Retry')}
        </Button>
      </div>
    )
  } else {
    body = (
      <>
        {payNotice && (
          <CodingPlanPayNotice status={payNotice} displayName={displayName} />
        )}

        {!enabled && (
          <Card className='border-dashed'>
            <CardContent className='py-4 text-sm'>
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
            </CardContent>
          </Card>
        )}

        {subscriptions.length > 0 ? (
          <>
            {subscriptions.length > 1 && (
              <div className='flex items-baseline justify-between'>
                <h3 className='text-sm font-semibold'>
                  {t('Active subscriptions')} ({subscriptions.length})
                </h3>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Each subscription has its own quotas, windows and concurrency.'
                  )}
                </p>
              </div>
            )}
            {subscriptions.map((subscription) => (
              <CurrentSubscriptionCard
                key={subscription.user_subscription_id}
                current={subscription}
                displayName={displayName}
                onReset={setResetTarget}
              />
            ))}
          </>
        ) : (
          <Card>
            <CardHeader>
              <CardTitle>
                {t('No active {{name}} subscription', { name: displayName })}
              </CardTitle>
              <CardDescription>
                {t(
                  '{{name}} quotas, windows and concurrency appear here after purchase.',
                  { name: displayName }
                )}
              </CardDescription>
            </CardHeader>
          </Card>
        )}

        <CodingPlanIntegrationCard displayName={displayName} />

        <CodingPlanTokensCard subscriptions={subscriptions} />

        <section className='space-y-3'>
          <div>
            <h3 className='text-sm font-semibold'>{t('Plans')}</h3>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Each plan is limited by monthly quota, rolling windows, concurrency slots and token count.'
              )}
            </p>
          </div>
          {plans.length === 0 ? (
            <p className='text-muted-foreground text-sm'>
              {t('No {{name}} plans are on sale yet.', { name: displayName })}
            </p>
          ) : (
            <div className='grid gap-4 md:grid-cols-2 xl:grid-cols-3'>
              {plans.map((plan) => (
                <CodingPlanCard
                  key={plan.id}
                  plan={plan}
                  onPurchase={() => setPurchasePlan(plan)}
                />
              ))}
            </div>
          )}
        </section>
      </>
    )
  }

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>{displayName}</SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <div className='mx-auto flex w-full max-w-7xl flex-col gap-5'>
            {body}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <CodingPlanPurchaseDialog
        open={!!purchasePlan}
        onOpenChange={(open) => {
          if (!open) setPurchasePlan(null)
        }}
        plan={purchasePlan}
        onPurchased={refreshAfterPurchase}
      />
      {resetTarget && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !resetMutation.isPending) setResetTarget(null)
          }}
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
