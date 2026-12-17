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
import { CalendarClock, Package } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Separator } from '@/components/ui/separator'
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
import {
  isMobileBrowser,
  parseOfficialPaymentData,
} from '@/features/wallet/lib'
import type { OfficialQrPayment, PaymentMethod } from '@/features/wallet/types'
import { useSystemConfig } from '@/hooks/use-system-config'
import { getSelf } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { DEFAULT_CURRENCY_CONFIG } from '@/stores/system-config-store'

import { useCodingPlanMoney } from '../lib/currency'
import { useCodingPlanDisplayName } from '../lib/display-name'
import { formatCodingPlanDuration } from '../lib/format'
import { useCodingSurface } from '../lib/surface'
import type { CodingPlanPublicView } from '../types'

interface CodingPlanPurchaseDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  plan: CodingPlanPublicView | null
  onPurchased?: () => void | Promise<void>
}

/**
 * Coding Plan 购买弹层：余额支付与已启用的在线支付渠道（Epay / Stripe / Creem / Waffo Pancake）。
 *
 * 只展示后端声明的可用支付方式（计划支持且网关已配置），实际校验仍以后端为准。
 */
export function CodingPlanPurchaseDialog(props: CodingPlanPurchaseDialogProps) {
  const { t } = useTranslation()
  const displayName = useCodingPlanDisplayName()
  const neon = useCodingSurface() === 'coding'
  const money = useCodingPlanMoney()
  const { currency } = useSystemConfig()
  const { topupInfo } = useTopupInfo()
  const [paying, setPaying] = useState(false)
  const [selectedEpayMethod, setSelectedEpayMethod] = useState('')
  const [qrPayment, setQrPayment] = useState<OfficialQrPayment | null>(null)

  const plan = props.plan
  const selfQuery = useQuery({
    queryKey: ['coding-plan-purchase-self'],
    queryFn: getSelf,
    enabled: props.open,
  })
  const selfPayload = selfQuery.data as
    | { success?: boolean; data?: { quota?: number } }
    | undefined
  const userQuota = Math.max(0, Number(selfPayload?.data?.quota || 0))

  const epayMethods = useMemo<PaymentMethod[]>(
    () =>
      (topupInfo?.pay_methods ?? []).filter(
        (method) =>
          !!method?.type && method.type !== 'stripe' && method.type !== 'creem'
      ),
    [topupInfo?.pay_methods]
  )

  const open = props.open
  useEffect(() => {
    if (!open) {
      setSelectedEpayMethod('')
      setQrPayment(null)
      return
    }
    if (epayMethods.length > 0) {
      setSelectedEpayMethod((current) => current || epayMethods[0].type)
    }
  }, [open, epayMethods])

  if (!plan) return null

  const hasStripe = !!topupInfo?.enable_stripe_topup && plan.supports_stripe
  const hasCreem = !!topupInfo?.enable_creem_topup && plan.supports_creem
  const hasWaffoPancake =
    !!topupInfo?.enable_waffo_pancake_topup && plan.supports_waffo_pancake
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
  const allowBalancePay = plan.allow_balance_pay !== false
  const insufficientBalance = userQuota < balanceCost
  const limitReached =
    plan.max_purchase_per_user > 0 &&
    plan.purchased_count >= plan.max_purchase_per_user

  const isSafari =
    typeof navigator !== 'undefined' &&
    /^((?!chrome|android).)*safari/i.test(navigator.userAgent)

  const handlePayBalance = async () => {
    if (!allowBalancePay) {
      toast.error(t('This plan does not allow balance redemption'))
      return
    }
    setPaying(true)
    try {
      const res = await paySubscriptionBalance({ plan_id: plan.id })
      if (res.success) {
        toast.success(t('Subscription purchased successfully'))
        await props.onPurchased?.()
        props.onOpenChange(false)
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      handleServerError(error, t('Payment request failed'))
    } finally {
      setPaying(false)
    }
  }

  const handlePayStripe = async () => {
    setPaying(true)
    try {
      const res = await paySubscriptionStripe({ plan_id: plan.id })
      if (res.message === 'success' && res.data?.pay_link) {
        window.open(res.data.pay_link, '_blank')
        toast.success(t('Payment page opened'))
        props.onOpenChange(false)
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      handleServerError(error, t('Payment request failed'))
    } finally {
      setPaying(false)
    }
  }

  const handlePayCreem = async () => {
    setPaying(true)
    try {
      const res = await paySubscriptionCreem({ plan_id: plan.id })
      if (res.message === 'success' && res.data?.checkout_url) {
        window.open(res.data.checkout_url, '_blank')
        toast.success(t('Payment page opened'))
        props.onOpenChange(false)
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      handleServerError(error, t('Payment request failed'))
    } finally {
      setPaying(false)
    }
  }

  const handlePayWaffoPancake = async () => {
    setPaying(true)
    try {
      const res = await paySubscriptionWaffoPancake({ plan_id: plan.id })
      if (res.message === 'success' && res.data?.checkout_url) {
        toast.success(t('Redirecting to payment page...'))
        window.location.href = res.data.checkout_url
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      handleServerError(error, t('Payment request failed'))
    } finally {
      setPaying(false)
    }
  }

  const handlePayEpay = async () => {
    if (!selectedEpayMethod) {
      toast.error(t('Please select a payment method'))
      return
    }
    setPaying(true)
    try {
      const res = await paySubscriptionEpay({
        plan_id: plan.id,
        payment_method: selectedEpayMethod,
      })
      const official = parseOfficialPaymentData(res.data)
      if (res.message === 'success' && official) {
        if (official.pay_type === 'qr' && official.qr_code) {
          let paymentName = selectedEpayMethod
          if (selectedEpayMethod === 'alipay') {
            paymentName = 'Alipay'
          } else if (selectedEpayMethod === 'wxpay') {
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
          if (isMobileBrowser()) {
            window.location.href = official.pay_url
          } else {
            const opened = window.open(
              official.pay_url,
              '_blank',
              'noopener,noreferrer'
            )
            if (!opened) {
              window.location.href = official.pay_url
            }
          }
          props.onOpenChange(false)
          return
        }
      }
      if (res.message === 'success' && res.url) {
        const form = document.createElement('form')
        form.action = res.url
        form.method = 'POST'
        if (!isSafari) {
          form.target = '_blank'
        }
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
        props.onOpenChange(false)
      } else {
        handleServerError(res, t('Payment request failed'))
      }
    } catch (error) {
      handleServerError(error, t('Payment request failed'))
    } finally {
      setPaying(false)
    }
  }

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
      <div className='space-y-4'>
        <div className='bg-muted/50 space-y-2.5 rounded-lg border p-3 sm:p-4'>
          <div className='flex justify-between gap-3'>
            <span className='text-muted-foreground text-sm'>
              {t('Plan Name')}
            </span>
            <span className='max-w-[200px] truncate text-sm font-medium'>
              {plan.title}
            </span>
          </div>
          <div className='flex items-center justify-between'>
            <span className='text-muted-foreground text-sm'>
              {t('Monthly quota')}
            </span>
            <span className='flex items-center gap-1 text-sm'>
              <Package className='h-3.5 w-3.5' />
              {money.formatQuota(plan.total_amount)}
            </span>
          </div>
          <div className='flex items-center justify-between'>
            <span className='text-muted-foreground text-sm'>
              {t('Validity Period')}
            </span>
            <span className='flex items-center gap-1 text-sm'>
              <CalendarClock className='h-3.5 w-3.5' />
              {formatCodingPlanDuration(plan, t)}
            </span>
          </div>
          <div className='flex items-center justify-between'>
            <span className='text-muted-foreground text-sm'>
              {t('Concurrency limit')}
            </span>
            <span className='text-sm'>{plan.coding_concurrency_limit}</span>
          </div>
          {plan.coding_rpm_limit > 0 ? (
            <div className='flex items-center justify-between'>
              <span className='text-muted-foreground text-sm'>
                {t('Requests per minute')}
              </span>
              <span className='text-sm'>{plan.coding_rpm_limit}</span>
            </div>
          ) : null}
          <div className='flex items-center justify-between'>
            <span className='text-muted-foreground text-sm'>
              {t('Token limit')}
            </span>
            <span className='text-sm'>{plan.coding_token_limit}</span>
          </div>
          <Separator />
          <div className='flex items-center justify-between'>
            <span className='text-sm font-medium'>{t('Amount Due')}</span>
            <span className='text-primary text-lg font-bold'>
              {money.formatPrice(plan.price_amount)}
            </span>
          </div>
        </div>

        {limitReached && (
          <Alert variant='destructive'>
            <AlertDescription>
              {t('Purchase limit reached')} ({plan.purchased_count}/
              {plan.max_purchase_per_user})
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
              {t('Pay with Balance')}
            </Button>
          </div>
        )}

        {hasAnyPayment && (
          <div className='space-y-3'>
            <p className='text-muted-foreground text-xs'>
              {t('Select payment method')}
            </p>
            {(hasStripe || hasCreem || hasWaffoPancake) && (
              <div className='grid grid-cols-2 gap-2 sm:flex'>
                {hasStripe && (
                  <Button
                    variant='outline'
                    className='flex-1'
                    onClick={handlePayStripe}
                    disabled={paying || limitReached}
                  >
                    Stripe
                  </Button>
                )}
                {hasCreem && (
                  <Button
                    variant='outline'
                    className='flex-1'
                    onClick={handlePayCreem}
                    disabled={paying || limitReached}
                  >
                    Creem
                  </Button>
                )}
                {hasWaffoPancake && (
                  <Button
                    variant='outline'
                    className='flex-1'
                    onClick={handlePayWaffoPancake}
                    disabled={paying || limitReached}
                  >
                    Waffo Pancake
                  </Button>
                )}
              </div>
            )}
            {hasEpay && (
              <div className='grid grid-cols-[minmax(0,1fr)_auto] gap-2'>
                <Combobox
                  options={epayMethods.map((m) => ({
                    value: m.type,
                    label: m.name || m.type,
                  }))}
                  value={selectedEpayMethod}
                  onValueChange={(v) => v !== null && setSelectedEpayMethod(v)}
                  disabled={limitReached}
                  className='flex-1'
                />
                <Button
                  onClick={handlePayEpay}
                  disabled={paying || !selectedEpayMethod || limitReached}
                >
                  {t('Pay')}
                </Button>
              </div>
            )}
          </div>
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
