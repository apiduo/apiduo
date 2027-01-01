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
import { skipToken, useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2 } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'
import {
  getSubscriptionPayOrderStatus,
  paySubscriptionBalance,
  paySubscriptionCreem,
  paySubscriptionEpay,
  paySubscriptionStripe,
  paySubscriptionWaffoPancake,
} from '@/features/subscriptions/api'
import { OfficialQrPaymentDialog } from '@/features/wallet/components/dialogs/official-qr-payment-dialog'
import { useTopupInfo } from '@/features/wallet/hooks/use-topup-info'
import { getPaymentIcon, parseOfficialPaymentData } from '@/features/wallet/lib'
import type { OfficialQrPayment, PaymentMethod } from '@/features/wallet/types'
import { useSystemConfig } from '@/hooks/use-system-config'
import { getSelf } from '@/lib/api'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { DEFAULT_CURRENCY_CONFIG } from '@/stores/system-config-store'

import {
  getInviteCoupons,
  paySubscriptionEpayWithCoupon,
  quoteInviteCoupon,
} from '../api'
import { useCodingPlanMoney } from '../lib/currency'
import {
  resolveSitePoolKind,
  sitePlanValidityLabel,
  sitePoolDeductionPriorityLabel,
  sitePoolHintText,
  sitePoolKindLabel,
} from '../lib/credit-pools'
import { useCodingPlanDisplayName } from '../lib/display-name'
import {
  formatCodingPlanDuration,
  formatCodingWindowDuration,
  formatCodingShortWindowExemption,
} from '../lib/format'
import {
  CODING_PLAN_INVITE_COUPONS_QUERY_KEY,
  CODING_PLAN_INVITE_QUOTE_QUERY_KEY,
  invalidateCodingPlanReaderQueries,
} from '../lib/invalidate-readers'
import {
  formatInviteFen,
  inviteQueryOptions,
  useInviteSelf,
} from '../lib/invite'
import type { CodingPlanRelation } from '../lib/plan-relation'
import {
  codingPlanPurchaseLimit,
  isCodingPlanPurchaseLimitReached,
} from '../lib/promo'
import { useCodingSurface } from '../lib/surface'
import { useCurrentSiteContext } from '../lib/site-context'
import type { CodingPlanPublicView } from '../types'

interface CodingPlanPurchaseDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  plan: CodingPlanPublicView | null
  /** 与当前生效订阅的关系；upgrade / renew / downgrade 时明示「新订阅立即生效、旧订阅保留至到期」。 */
  relation?: CodingPlanRelation
  currentPlanTitle?: string
  currentEndTime?: number
  /** Credit-site mode: expiry (seconds) of the existing pool of the SAME pool_kind, if any. */
  samePoolEndTime?: number
  samePoolTitle?: string
  onPurchased?: () => void | Promise<void>
}

function supportsInviteCoupon(method: string) {
  return method === 'alipay' || method === 'wxpay'
}

/**
 * Coding Plan 购买弹层：余额支付与已启用的在线支付渠道（Epay / Stripe / Creem / Waffo Pancake）。
 *
 * 支付方式直接以按钮平铺，点击即发起对应渠道的支付请求（不再有「下拉选择 + Pay」两步）。
 * 只展示后端声明的可用支付方式（计划支持且网关已配置），实际校验仍以后端为准。
 */
export function CodingPlanPurchaseDialog(props: CodingPlanPurchaseDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const displayName = useCodingPlanDisplayName()
  const neon = useCodingSurface() === 'coding'
  const money = useCodingPlanMoney()
  const { currency } = useSystemConfig()
  const { topupInfo } = useTopupInfo()
  const [payingMethod, setPayingMethod] = useState<string | null>(null)
  const [qrPayment, setQrPayment] = useState<OfficialQrPayment | null>(null)
  const paying = payingMethod !== null

  const plan = props.plan
  const planId = plan?.id ?? null
  const invite = useInviteSelf(props.open)
  // 已发放的券不随活动资产模式切换作废：只要本人名下有可用券就查询，具体适用套餐由后端按券快照过滤。
  const hasAvailableCoupons = !!invite?.rewards?.some(
    (reward) =>
      reward.asset === 'coupon' &&
      reward.kind === 'grant' &&
      reward.status === 'available'
  )
  const couponEligible = !!(
    props.open &&
    plan &&
    invite &&
    (invite.asset === 'coupon' || hasAvailableCoupons)
  )
  const couponQuery = useQuery({
    ...inviteQueryOptions,
    queryKey: [...CODING_PLAN_INVITE_COUPONS_QUERY_KEY, planId],
    queryFn: () => getInviteCoupons(planId ?? undefined),
    enabled: couponEligible,
  })
  const coupons =
    couponEligible && couponQuery.isSuccess
      ? (couponQuery.data.coupons ?? [])
      : []
  // 用户主动取消或报价失败后，本次结算不再自动选券。
  const [couponChoice, setCouponChoice] = useState<
    number | null | 'auto' | 'failed'
  >('auto')
  const selectedCouponId =
    couponChoice === 'auto'
      ? (coupons.reduce(
          (best, item) => (item.face_fen > best.face_fen ? item : best),
          coupons[0]
        )?.id ?? null)
      : (coupons.find((item) => item.id === couponChoice)?.id ?? null)
  const quote = useQuery({
    ...inviteQueryOptions,
    queryKey: [...CODING_PLAN_INVITE_QUOTE_QUERY_KEY, planId, selectedCouponId],
    queryFn:
      planId !== null && selectedCouponId !== null
        ? () =>
            quoteInviteCoupon({ plan_id: planId, coupon_id: selectedCouponId })
        : skipToken,
    enabled: couponEligible && selectedCouponId !== null,
  })
  // 报价失败后本次结算不再自动选券：在渲染期直接归位，不等 effect 再跑一轮。
  if (selectedCouponId !== null && quote.isError) setCouponChoice('failed')
  // 弹窗保持挂载、只切换 plan：请求在途时关闭/改选其它套餐后，迟到的响应不能写进新套餐的
  // 弹窗（此前会显示 A 套餐的二维码/跳转到 A 的支付页）。
  const requestSeqRef = useRef(0)
  // 打开/换套餐时把支付态与选券重新归位（渲染期，避免先画一帧上一个套餐的支付态）。
  const [source, setSource] = useState({ open: props.open, planId })
  if (source.open !== props.open || source.planId !== planId) {
    setSource({ open: props.open, planId })
    setPayingMethod(null)
    setQrPayment(null)
    setCouponChoice('auto')
  }
  useEffect(() => {
    requestSeqRef.current += 1
    return () => {
      requestSeqRef.current += 1
    }
  }, [props.open, planId])
  const selfQuery = useQuery({
    queryKey: ['coding-plan-purchase-self'],
    queryFn: getSelf,
    enabled: props.open,
  })
  const selfPayload = selfQuery.data as
    | { success?: boolean; data?: { quota?: number } }
    | undefined
  const userQuota = Math.max(0, Number(selfPayload?.data?.quota || 0))

  const siteContext = useCurrentSiteContext()
  const siteAllowedMethods = siteContext?.settlement?.methods ?? null
  const epayMethods = useMemo<PaymentMethod[]>(
    () =>
      (topupInfo?.pay_methods ?? []).filter(
        (method) =>
          !!method?.type &&
          (!siteAllowedMethods ||
            siteAllowedMethods.length === 0 ||
            siteAllowedMethods.includes('epay') ||
            siteAllowedMethods.includes(method.type) ||
            (method.type === 'wxpay' && siteAllowedMethods.includes('wechat'))) &&
          method.type !== 'stripe' &&
          method.type !== 'creem' &&
          // Waffo / Waffo Pancake 有各自独立的按钮与下单接口（后端会把 waffo_pancake
          // 追加进 pay_methods）；留在 Epay 列表会重复展示且误走 Epay 下单接口。
          method.type !== 'waffo_pancake' &&
          method.type !== 'waffo'
      ),
    [topupInfo?.pay_methods, siteAllowedMethods]
  )

  if (!plan) return null

  const isSitePlanFlag = Boolean((plan as { site_key?: string }).site_key)
  const hasStripe = !isSitePlanFlag && !!topupInfo?.enable_stripe_topup && plan.supports_stripe
  const hasCreem = !isSitePlanFlag && !!topupInfo?.enable_creem_topup && plan.supports_creem
  const hasWaffoPancake =
    !isSitePlanFlag && !!topupInfo?.enable_waffo_pancake_topup && plan.supports_waffo_pancake
  const hasEpay = !!topupInfo?.enable_online_topup && epayMethods.length > 0
  const hasAnyPayment = hasStripe || hasCreem || hasWaffoPancake || hasEpay

  const quotaPerUnit =
    currency?.quotaPerUnit && currency.quotaPerUnit > 0
      ? currency.quotaPerUnit
      : DEFAULT_CURRENCY_CONFIG.quotaPerUnit
  const balanceCost = Math.max(
    0,
    Math.ceil(Number(plan.price_amount || 0) * quotaPerUnit)
  )
  const isSiteBoundPlan = Boolean((plan as { site_key?: string }).site_key) || Boolean(siteContext?.site_key)
  const allowBalancePay = !isSiteBoundPlan && plan.allow_balance_pay !== false
  const insufficientBalance = userQuota < balanceCost
  const limitReached = isCodingPlanPurchaseLimitReached(plan)

  const handlePayBalance = async () => {
    const token = ++requestSeqRef.current
    if (!allowBalancePay) {
      toast.error(t('This plan does not allow balance redemption'))
      return
    }
    setPayingMethod('balance')
    try {
      const res = await paySubscriptionBalance({
        plan_id: plan.id,
        expected_price: plan.price_amount,
      })
      if (token !== requestSeqRef.current) return
      if (res.success) {
        toast.success(t('Subscription purchased successfully'))
        await props.onPurchased?.()
        props.onOpenChange(false)
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      if (token === requestSeqRef.current) {
        handleServerError(error, t('Payment request failed'))
      }
    } finally {
      if (token === requestSeqRef.current) setPayingMethod(null)
    }
  }

  const handlePayStripe = async () => {
    const token = ++requestSeqRef.current
    setPayingMethod('stripe')
    try {
      const res = await paySubscriptionStripe({ plan_id: plan.id })
      if (token !== requestSeqRef.current) return
      if (res.message === 'success' && res.data?.pay_link) {
        window.open(res.data.pay_link, '_blank')
        toast.success(t('Payment page opened'))
        props.onOpenChange(false)
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      if (token === requestSeqRef.current) {
        handleServerError(error, t('Payment request failed'))
      }
    } finally {
      if (token === requestSeqRef.current) setPayingMethod(null)
    }
  }

  const handlePayCreem = async () => {
    const token = ++requestSeqRef.current
    setPayingMethod('creem')
    try {
      const res = await paySubscriptionCreem({ plan_id: plan.id })
      if (token !== requestSeqRef.current) return
      if (res.message === 'success' && res.data?.checkout_url) {
        window.open(res.data.checkout_url, '_blank')
        toast.success(t('Payment page opened'))
        props.onOpenChange(false)
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      if (token === requestSeqRef.current) {
        handleServerError(error, t('Payment request failed'))
      }
    } finally {
      if (token === requestSeqRef.current) setPayingMethod(null)
    }
  }

  const handlePayWaffoPancake = async () => {
    const token = ++requestSeqRef.current
    setPayingMethod('waffo_pancake')
    try {
      const res = await paySubscriptionWaffoPancake({ plan_id: plan.id })
      if (token !== requestSeqRef.current) return
      if (res.message === 'success' && res.data?.checkout_url) {
        toast.success(t('Redirecting to payment page...'))
        window.location.href = res.data.checkout_url
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      if (token === requestSeqRef.current) {
        handleServerError(error, t('Payment request failed'))
      }
    } finally {
      if (token === requestSeqRef.current) setPayingMethod(null)
    }
  }

  const handlePayEpay = async (paymentMethod: string) => {
    const token = ++requestSeqRef.current
    if (!paymentMethod) {
      toast.error(t('Please select a payment method'))
      return
    }
    setPayingMethod(`epay:${paymentMethod}`)
    try {
      const request = { plan_id: plan.id, payment_method: paymentMethod }
      const res =
        selectedCouponId !== null && supportsInviteCoupon(paymentMethod)
          ? await paySubscriptionEpayWithCoupon({
              ...request,
              coupon_id: selectedCouponId,
            })
          : await paySubscriptionEpay(request)
      if (token !== requestSeqRef.current) return
      const official = parseOfficialPaymentData(res.data)
      if (res.message === 'success' && (official || res.url)) {
        invalidateCodingPlanReaderQueries(queryClient)
      }
      if (res.message === 'success' && official) {
        if (official.pay_type === 'qr' && official.qr_code) {
          let paymentName = paymentMethod
          if (paymentMethod === 'alipay') {
            paymentName = 'Alipay'
          } else if (paymentMethod === 'wxpay') {
            paymentName = 'WeChat Pay'
          }
          setQrPayment({
            tradeNo: official.trade_no,
            provider: official.provider,
            amount: official.amount,
            qrCode: official.qr_code,
            paymentName,
          })
          return
        }
        if (official.pay_type === 'redirect' && official.pay_url) {
          toast.success(t('Redirecting to payment page...'))
          // 同标签跳转：支付完成回跳到本页并自动刷新订阅（新标签回跳会让原页无感知）。
          window.location.href = official.pay_url
          return
        }
      }
      if (res.message === 'success' && res.url) {
        // 同标签 POST 表单跳转到收银台：支付完成回跳到控制台，由 ?pay=success 接管刷新。
        const form = document.createElement('form')
        form.action = res.url
        form.method = 'POST'
        Object.entries(res.data || {}).forEach(([key, value]) => {
          const input = document.createElement('input')
          input.type = 'hidden'
          input.name = key
          input.value = String(value)
          form.appendChild(input)
        })
        document.body.appendChild(form)
        form.submit()
        document.body.removeChild(form)
        toast.success(t('Payment initiated'))
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      if (token === requestSeqRef.current) {
        handleServerError(error, t('Payment request failed'))
      }
    } finally {
      if (token === requestSeqRef.current) setPayingMethod(null)
    }
  }

  const shortWindow = formatCodingWindowDuration(
    plan.coding_window_short_seconds,
    t
  )
  const longWindow = formatCodingWindowDuration(
    plan.coding_window_long_seconds,
    t
  )
  const shortWindowExemption = formatCodingShortWindowExemption(plan, t)
  const poolKind = resolveSitePoolKind(plan)
  const poolHintText = sitePoolHintText(poolKind, t)
  const siteFacts: { label: string; value: string }[] = [
    { label: t('Pool type'), value: sitePoolKindLabel(poolKind, t) },
    { label: t('Credits added'), value: money.formatQuota(plan.total_amount) },
    { label: t('Credit validity'), value: sitePlanValidityLabel(plan, t) },
    {
      label: t('Deduction priority'),
      value: sitePoolDeductionPriorityLabel(poolKind, t),
    },
    { label: t('Concurrency limit'), value: String(plan.coding_concurrency_limit) },
  ]
  const facts: { label: string; value: string }[] = money.creditMode ? siteFacts : [
    { label: t('Monthly quota'), value: money.formatQuota(plan.total_amount) },
    shortWindowExemption === null
      ? {
          label: `${t('Short window quota')} (${shortWindow})`,
          value: money.formatQuota(plan.coding_window_5h_quota),
        }
      : { label: t('Short window quota'), value: shortWindowExemption },
    {
      label: `${t('Long window quota')} (${longWindow})`,
      value: money.formatQuota(plan.coding_window_week_quota),
    },
    {
      label: t('Concurrency limit'),
      value: String(plan.coding_concurrency_limit),
    },
  ]
  if (plan.coding_rpm_limit > 0) {
    facts.push({
      label: t('Requests per minute'),
      value: String(plan.coding_rpm_limit),
    })
  }
  const showCarryNotice =
    (money.creditMode || props.relation !== undefined) &&
    props.relation !== undefined &&
    props.relation !== 'new' &&
    !!props.currentPlanTitle &&
    (props.currentEndTime ?? 0) > 0
  const currentEndDate = showCarryNotice
    ? formatTimestampToDate(props.currentEndTime ?? 0).slice(0, 10)
    : ''

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Purchase {{name}}', { name: displayName })}
      contentClassName={
        neon
          ? 'cs-surface cs-dialog max-sm:w-[calc(100vw-1.5rem)] sm:max-w-md'
          : 'max-sm:w-[calc(100vw-1.5rem)] sm:max-w-md'
      }
      contentHeight='auto'
      bodyClassName='space-y-4'
    >
      <div className='space-y-3'>
        <div className='bg-muted/50 space-y-3 rounded-lg border p-3 sm:p-4'>
          <div className='flex items-start justify-between gap-3'>
            <div className='min-w-0'>
              <div className='truncate text-base font-semibold'>
                {plan.title}
              </div>
              {plan.subtitle ? (
                <div className='text-muted-foreground mt-0.5 text-xs'>
                  {plan.subtitle}
                </div>
              ) : null}
            </div>
            <div className='shrink-0 text-right'>
              <div className='text-primary text-2xl leading-none font-bold'>
                {money.formatPrice(plan.price_amount)}
              </div>
              {!money.creditMode && (
                <div className='text-muted-foreground mt-1 text-xs'>
                  / {formatCodingPlanDuration(plan, t)}
                </div>
              )}
            </div>
          </div>
          <dl className='grid grid-cols-2 gap-x-4 gap-y-1.5 text-xs'>
            {facts.map((fact) => (
              <div
                key={fact.label}
                className='flex items-baseline justify-between gap-2'
              >
                <dt className='text-muted-foreground truncate'>{fact.label}</dt>
                <dd className='font-medium whitespace-nowrap'>{fact.value}</dd>
              </div>
            ))}
          </dl>
        </div>

        {money.creditMode && (
          <Alert data-testid='pool-hint-alert'>
            <AlertDescription>{poolHintText}</AlertDescription>
          </Alert>
        )}
        {money.creditMode &&
        (props.samePoolEndTime ?? 0) > 0 &&
        props.samePoolTitle ? (
          <Alert data-testid='pool-merge-notice'>
            <AlertDescription>
              {t(
                'This merges into your existing {{pool}} (expiring {{date}}): credits add up, validity extends from current expiry and unused balance carries over. Your other pools stay unchanged.',
                {
                  pool: props.samePoolTitle,
                  date: formatTimestampToDate(
                    props.samePoolEndTime ?? 0
                  ).slice(0, 10),
                }
              )}
            </AlertDescription>
          </Alert>
        ) : null}
        {!money.creditMode && showCarryNotice ? (
          <Alert>
            <AlertDescription>
              {t(
                'New subscription starts immediately. Your current {{current}} subscription stays active until {{date}}; both keep their own quota.',
                { current: props.currentPlanTitle, date: currentEndDate }
              )}
            </AlertDescription>
          </Alert>
        ) : null}

        {limitReached && (
          <Alert variant='destructive'>
            <AlertDescription>
              {t('Purchase limit reached')} ({plan.purchased_count}/
              {codingPlanPurchaseLimit(plan)})
            </AlertDescription>
          </Alert>
        )}

        {allowBalancePay && (
          <div className='flex flex-col gap-2 rounded-md border p-3'>
            <div className='flex items-center justify-between gap-2 text-xs'>
              <span className='text-muted-foreground'>{t('Required')}</span>
              <span>{money.formatQuota(balanceCost)}</span>
            </div>
            <div className='flex items-center justify-between gap-2 text-xs'>
              <span className='text-muted-foreground'>{t('Available')}</span>
              <span>{money.formatQuota(userQuota)}</span>
            </div>
            {insufficientBalance && (
              <Alert variant='destructive'>
                <AlertDescription>{t('Insufficient balance')}</AlertDescription>
              </Alert>
            )}
            <Button
              variant='outline'
              onClick={handlePayBalance}
              disabled={paying || limitReached || insufficientBalance}
            >
              {payingMethod === 'balance' ? (
                <Loader2 className='h-4 w-4 animate-spin' aria-hidden />
              ) : null}
              {t('Pay with Balance')}
            </Button>
          </div>
        )}

        {coupons.length > 0 && (
          <div className='space-y-2 rounded-lg border p-3 text-sm'>
            <p className='font-medium'>{t('Use a repeat purchase coupon')}</p>
            {coupons.map((coupon) => (
              <Label
                key={coupon.id}
                className='flex flex-wrap items-center gap-2 py-1'
              >
                <Checkbox
                  checked={coupon.id === selectedCouponId}
                  disabled={paying}
                  onCheckedChange={(checked) =>
                    setCouponChoice(checked ? coupon.id : null)
                  }
                />
                <span className='tabular-nums'>
                  {formatInviteFen(-coupon.face_fen)}
                </span>
                {coupon.expires_at > 0 && (
                  <span className='text-muted-foreground text-xs'>
                    {t('Expires on {{date}}', {
                      date: formatTimestampToDate(coupon.expires_at),
                    })}
                  </span>
                )}
              </Label>
            ))}
            <p className='text-muted-foreground text-xs'>
              {t(
                'One coupon per order with Alipay or WeChat Pay only. Balance payments use the full price.'
              )}
            </p>
            {couponChoice === 'failed' && (
              <p role='status' className='text-destructive text-xs'>
                {t('The coupon could not be applied. The full price is shown.')}
              </p>
            )}
            {selectedCouponId !== null && quote.isPending && (
              <p role='status' className='text-muted-foreground text-xs'>
                {t('Checking the coupon discount…')}
              </p>
            )}
            {selectedCouponId !== null && quote.isSuccess && (
              <p
                role='status'
                className='text-primary flex flex-wrap items-baseline justify-between gap-2 border-t pt-2 font-medium'
              >
                {t('Total after coupon')}
                <strong className='text-lg tabular-nums'>
                  {formatInviteFen(quote.data.payable_fen)}
                </strong>
              </p>
            )}
          </div>
        )}

        {hasAnyPayment && (
          <div className='space-y-2'>
            <p className='text-muted-foreground text-xs'>
              {t('Select payment method')}
            </p>
            <div className='grid grid-cols-2 gap-2'>
              {hasEpay &&
                epayMethods.map((method) => (
                  <Button
                    key={method.type}
                    variant='outline'
                    className='min-w-0 justify-start gap-2'
                    aria-label={method.name || method.type}
                    onClick={() => void handlePayEpay(method.type)}
                    disabled={
                      paying ||
                      limitReached ||
                      (supportsInviteCoupon(method.type) &&
                        selectedCouponId !== null &&
                        !quote.isSuccess)
                    }
                  >
                    {payingMethod === `epay:${method.type}` ? (
                      <Loader2
                        className='h-4 w-4 shrink-0 animate-spin'
                        aria-hidden
                      />
                    ) : (
                      getPaymentIcon(
                        method.type,
                        'h-4 w-4 shrink-0',
                        method.icon,
                        method.name
                      )
                    )}
                    <span className='truncate'>
                      {method.name || method.type}
                    </span>
                  </Button>
                ))}
              {hasStripe && (
                <Button
                  variant='outline'
                  className='min-w-0 justify-start gap-2'
                  onClick={handlePayStripe}
                  disabled={paying || limitReached}
                >
                  {payingMethod === 'stripe' ? (
                    <Loader2
                      className='h-4 w-4 shrink-0 animate-spin'
                      aria-hidden
                    />
                  ) : null}
                  <span className='truncate'>Stripe</span>
                </Button>
              )}
              {hasCreem && (
                <Button
                  variant='outline'
                  className='min-w-0 justify-start gap-2'
                  onClick={handlePayCreem}
                  disabled={paying || limitReached}
                >
                  {payingMethod === 'creem' ? (
                    <Loader2
                      className='h-4 w-4 shrink-0 animate-spin'
                      aria-hidden
                    />
                  ) : null}
                  <span className='truncate'>Creem</span>
                </Button>
              )}
              {hasWaffoPancake && (
                <Button
                  variant='outline'
                  className='min-w-0 justify-start gap-2'
                  onClick={handlePayWaffoPancake}
                  disabled={paying || limitReached}
                >
                  {payingMethod === 'waffo_pancake' ? (
                    <Loader2
                      className='h-4 w-4 shrink-0 animate-spin'
                      aria-hidden
                    />
                  ) : null}
                  <span className='truncate'>Waffo Pancake</span>
                </Button>
              )}
            </div>
          </div>
        )}
        {invite?.enabled &&
          invite.asset === 'coding_quota' &&
          invite.config && (
            <Alert>
              <AlertDescription>
                {t(
                  'Invite credits arrive {{days}} days after a qualifying payment. Balance payments and redemption codes do not qualify.',
                  { days: invite.config.hold_days }
                )}
              </AlertDescription>
            </Alert>
          )}
        {invite?.linked && invite.inviter && (
          <p className='text-muted-foreground text-xs'>
            {t('Referred by {{name}}', { name: invite.inviter.name })}
          </p>
        )}
      </div>

      <OfficialQrPaymentDialog
        payment={qrPayment}
        queryStatus={getSubscriptionPayOrderStatus}
        onClose={() => {
          setQrPayment(null)
          props.onOpenChange(false)
        }}
        onPaid={() => {
          void props.onPurchased?.()
        }}
      />
    </Dialog>
  )
}
