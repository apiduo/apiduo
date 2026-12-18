import i18next from 'i18next'
import { useState, useCallback } from 'react'
import { toast } from 'sonner'

import { handleServerError } from '@/lib/handle-server-error'

import {
  calculateAmount,
  calculateStripeAmount,
  calculateWaffoAmount,
  calculateWaffoPancakeAmount,
  requestPayment,
  requestStripePayment,
  isApiSuccess,
} from '../api'
import {
  /* APIDUO:official-payment:BEGIN */
  isMobileBrowser,
  /* APIDUO:official-payment:END */
  isStripePayment,
  isWaffoPayment,
  isWaffoPancakePayment,
  /* APIDUO:official-payment:BEGIN */
  parseOfficialPaymentData,
  /* APIDUO:official-payment:END */
  submitPaymentForm,
} from '../lib'
/* APIDUO:official-payment:BEGIN */
import type { AmountRequest, AmountResponse, OfficialQrPayment } from '../types'
/* APIDUO:official-payment:END */

// ============================================================================
// Payment Hook
// ============================================================================

type AmountCalculator = (request: AmountRequest) => Promise<AmountResponse>

export interface PaymentAmountCalculators {
  regular: AmountCalculator
  stripe: AmountCalculator
  waffo: AmountCalculator
  waffoPancake: AmountCalculator
}

/* APIDUO:official-payment:BEGIN */
const paymentMethodNames: Record<string, string> = {
  alipay: 'Alipay',
  wxpay: 'WeChat Pay',
}
/* APIDUO:official-payment:END */

const defaultPaymentAmountCalculators: PaymentAmountCalculators = {
  regular: calculateAmount,
  stripe: calculateStripeAmount,
  waffo: calculateWaffoAmount,
  waffoPancake: calculateWaffoPancakeAmount,
}

export async function requestPaymentAmount(
  topupAmount: number,
  paymentType: string,
  calculators: PaymentAmountCalculators = defaultPaymentAmountCalculators
): Promise<number> {
  let calculator = calculators.regular
  if (isStripePayment(paymentType)) {
    calculator = calculators.stripe
  } else if (isWaffoPayment(paymentType)) {
    calculator = calculators.waffo
  } else if (isWaffoPancakePayment(paymentType)) {
    calculator = calculators.waffoPancake
  }

  const response = await calculator({ amount: topupAmount })
  if (!isApiSuccess(response) || !response.data) {
    return 0
  }

  return Number.parseFloat(response.data)
}

export function usePayment() {
  const [amount, setAmount] = useState<number>(0)
  const [calculating, setCalculating] = useState(false)
  const [processing, setProcessing] = useState(false)
  /* APIDUO:official-payment:BEGIN */
  const [qrPayment, setQrPayment] = useState<OfficialQrPayment | null>(null)

  const clearQrPayment = useCallback(() => setQrPayment(null), [])
  /* APIDUO:official-payment:END */

  // Calculate payment amount
  const calculatePaymentAmount = useCallback(
    async (topupAmount: number, paymentType: string) => {
      try {
        setCalculating(true)
        const calculatedAmount = await requestPaymentAmount(
          topupAmount,
          paymentType
        )
        setAmount(calculatedAmount)
        return calculatedAmount
      } catch {
        setAmount(0)
        return 0
      } finally {
        setCalculating(false)
      }
    },
    []
  )

  // Process payment
  const processPayment = useCallback(
    async (topupAmount: number, paymentType: string) => {
      try {
        setProcessing(true)

        const isStripe = isStripePayment(paymentType)
        const amount = Math.floor(topupAmount)

        const response = isStripe
          ? await requestStripePayment({
              amount,
              payment_method: 'stripe',
            })
          : await requestPayment({
              amount,
              payment_method: paymentType,
            })

        if (!isApiSuccess(response)) {
          handleServerError(response, i18next.t('Payment request failed'))
          return false
        }

        // Handle Stripe payment
        if (isStripe && response.data?.pay_link) {
          window.open(response.data.pay_link as string, '_blank')
          toast.success(i18next.t('Redirecting to payment page...'))
          return true
        }

        /* APIDUO:official-payment:BEGIN */
        // Handle official Alipay / WeChat Pay (QR code or redirect)
        if (!isStripe && response.data) {
          const official = parseOfficialPaymentData(response.data)
          if (official?.pay_type === 'qr' && official.qr_code) {
            const methodName =
              paymentMethodNames[paymentType] ?? official.provider
            setQrPayment({
              tradeNo: official.trade_no,
              provider: official.provider,
              amount: official.amount,
              qrCode: official.qr_code,
              paymentName: methodName,
            })
            return true
          }
          if (official?.pay_type === 'redirect' && official.pay_url) {
            toast.success(i18next.t('Redirecting to payment page...'))
            if (isMobileBrowser()) {
              window.location.href = official.pay_url
            } else {
              const opened = window.open(
                official.pay_url,
                '_blank',
                'noopener,noreferrer'
              )
              // The await above can lose the user gesture, letting popup
              // blockers drop the tab; fall back to a same-tab navigation.
              if (!opened) {
                window.location.href = official.pay_url
              }
            }
            return true
          }
          // Handle non-Stripe payment (Epay form submission)
          const url = (response as unknown as { url?: string }).url
          if (url) {
            submitPaymentForm(url, response.data)
            toast.success(i18next.t('Redirecting to payment page...'))
            return true
          }
        }
        /* APIDUO:official-payment:END */

        return false
      } catch (error) {
        handleServerError(error, i18next.t('Payment request failed'))
        return false
      } finally {
        setProcessing(false)
      }
    },
    []
  )

  return {
    amount,
    calculating,
    processing,
    /* APIDUO:official-payment:BEGIN */
    qrPayment,
    clearQrPayment,
    /* APIDUO:official-payment:END */
    calculatePaymentAmount,
    processPayment,
    setAmount,
  }
}
