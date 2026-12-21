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
  const tRef = useRef(t)

  useEffect(() => {
    onPaidRef.current = props.onPaid
  }, [props.onPaid])

  useEffect(() => {
    tRef.current = t
  }, [t])

  useEffect(() => {
    const current = props.payment
    if (!current) {
      return
    }
    const tradeNo = current.tradeNo
    const queryStatus = props.queryStatus ?? getPayOrderStatus
    let cancelled = false
    let timer: number | undefined
    paidNotifiedRef.current = false
    queueMicrotask(() => {
      if (!cancelled) {
        setState('pending')
      }
    })

    // 返回 true 表示还要继续轮询。终态（success/expired/failed）一律返回 false：
    // 之前固定 setInterval 在进入终态后仍每 3 秒查一次，弹窗开着就一直打接口，
    // 且语言切换会因为 effect 依赖 t 重置 paidNotifiedRef 重复弹成功提示。
    // 下一次调度放在本次请求结束后（串行），慢响应时不会叠请求。
    const poll = async (): Promise<boolean> => {
      try {
        const response = await queryStatus(tradeNo)
        if (cancelled || !response?.success || !response.data) {
          return true
        }
        const status = response.data.status
        if (status === 'success') {
          setState('success')
          if (!paidNotifiedRef.current) {
            paidNotifiedRef.current = true
            toast.success(tRef.current('Payment successful'))
            onPaidRef.current()
          }
          return false
        }
        if (status === 'expired') {
          setState('expired')
          return false
        }
        if (status === 'failed') {
          setState('failed')
          return false
        }
        return true
      } catch {
        // Transient polling errors are ignored; the next tick retries.
        return true
      }
    }

    const schedule = () => {
      if (cancelled) return
      timer = window.setTimeout(() => {
        if (cancelled) return
        void poll().then((keepGoing) => {
          if (!cancelled && keepGoing) schedule()
        })
      }, 3000)
    }
    void poll().then((keepGoing) => {
      if (!cancelled && keepGoing) schedule()
    })

    return () => {
      cancelled = true
      if (timer !== undefined) {
        window.clearTimeout(timer)
      }
    }
  }, [props.payment, props.queryStatus])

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
