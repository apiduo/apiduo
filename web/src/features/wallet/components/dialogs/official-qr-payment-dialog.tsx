import { CheckCircle2, Loader2, QrCode, RefreshCw } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'

import { getPayOrderStatus } from '../../api'
import { formatCurrency } from '../../lib'
import type { OfficialQrPayment, PayOrderStatusResponse } from '../../types'

interface OfficialQrPaymentDialogProps {
  payment: OfficialQrPayment | null
  onClose: () => void
  onPaid: () => void
  /** Status query used while polling; defaults to the wallet top-up order endpoint. */
  queryStatus?: (tradeNo: string) => Promise<PayOrderStatusResponse>
}

type PaymentState = 'pending' | 'success' | 'expired' | 'failed'

export function OfficialQrPaymentDialog(props: OfficialQrPaymentDialogProps) {
  const { t } = useTranslation()
  const [state, setState] = useState<PaymentState>('pending')
  const paidNotifiedRef = useRef(false)
  const onPaidRef = useRef(props.onPaid)

  useEffect(() => {
    onPaidRef.current = props.onPaid
  }, [props.onPaid])

  useEffect(() => {
    const current = props.payment
    if (!current) {
      return
    }
    const tradeNo = current.tradeNo
    const queryStatus = props.queryStatus ?? getPayOrderStatus
    let cancelled = false
    paidNotifiedRef.current = false
    queueMicrotask(() => {
      if (!cancelled) {
        setState('pending')
      }
    })

    const poll = async () => {
      try {
        const response = await queryStatus(tradeNo)
        if (cancelled || !response?.success || !response.data) {
          return
        }
        const status = response.data.status
        if (status === 'success') {
          setState('success')
          if (!paidNotifiedRef.current) {
            paidNotifiedRef.current = true
            toast.success(t('Payment successful'))
            onPaidRef.current()
          }
          return
        }
        if (status === 'expired') {
          setState('expired')
          return
        }
        if (status === 'failed') {
          setState('failed')
        }
      } catch {
        // Transient polling errors are ignored; the next tick retries.
      }
    }

    void poll()
    const timer = window.setInterval(() => {
      void poll()
    }, 3000)

    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [props.payment, props.queryStatus, t])

  if (!props.payment) {
    return null
  }

  const appName = t(props.payment.paymentName)
  const isPending = state === 'pending'

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Scan to Pay')}
      description={t('Scan the QR code with {{app}} to complete payment.', {
        app: appName,
      })}
      contentClassName='max-sm:w-[calc(100vw-1.5rem)] sm:max-w-sm'
      contentHeight='auto'
      bodyClassName='flex flex-col items-center gap-4 py-2'
      footer={
        <Button
          variant='outline'
          onClick={props.onClose}
          className='w-full sm:w-auto'
        >
          {isPending ? t('Cancel') : t('Done')}
        </Button>
      }
    >
      <div className='flex w-full items-center justify-between gap-3 text-sm'>
        <span className='text-muted-foreground'>{t('Amount to pay:')}</span>
        <span className='font-semibold'>
          {formatCurrency(props.payment.amount)}
        </span>
      </div>

      {state === 'pending' && (
        <>
          <div className='flex justify-center rounded-lg bg-white p-4'>
            <QRCodeSVG value={props.payment.qrCode} size={208} />
          </div>
          <div className='text-muted-foreground flex items-center gap-2 text-sm'>
            <Loader2 className='h-4 w-4 animate-spin' />
            {t('Waiting for payment...')}
          </div>
        </>
      )}

      {state === 'success' && (
        <div className='flex flex-col items-center gap-2 py-6 text-center'>
          <CheckCircle2 className='h-12 w-12 text-green-600' />
          <p className='text-base font-medium'>{t('Payment successful')}</p>
        </div>
      )}

      {state === 'expired' && (
        <div className='flex flex-col items-center gap-2 py-6 text-center'>
          <QrCode className='text-muted-foreground h-12 w-12' />
          <p className='text-muted-foreground text-sm'>
            {t('The order has expired. Please create a new order.')}
          </p>
        </div>
      )}

      {state === 'failed' && (
        <div className='flex flex-col items-center gap-2 py-6 text-center'>
          <RefreshCw className='text-muted-foreground h-12 w-12' />
          <p className='text-muted-foreground text-sm'>
            {t('Payment failed. Please try again.')}
          </p>
        </div>
      )}
    </Dialog>
  )
}
