import { act, render } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { getPayOrderStatus } from '../../../api'
import { OfficialQrPaymentDialog } from '../official-qr-payment-dialog'

vi.mock('../../../api', () => ({
  getPayOrderStatus: vi.fn(),
}))

const payment = {
  tradeNo: 'USR1NOabc123',
  provider: 'alipay',
  amount: '9.90',
  qrCode: 'https://qr.alipay.com/example',
  paymentName: 'Alipay',
}

describe('OfficialQrPaymentDialog polling', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.mocked(getPayOrderStatus).mockReset()
  })

  it('stops polling once the order reaches a terminal state', async () => {
    vi.useFakeTimers()
    vi.mocked(getPayOrderStatus).mockResolvedValue({
      success: true,
      data: { trade_no: payment.tradeNo, status: 'success' },
    } as never)
    const onPaid = vi.fn()

    render(
      <OfficialQrPaymentDialog
        payment={payment}
        onClose={vi.fn()}
        onPaid={onPaid}
      />
    )
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(getPayOrderStatus).toHaveBeenCalledTimes(1)
    expect(onPaid).toHaveBeenCalledTimes(1)

    // 已终态：再推进多个轮询周期也不应继续请求或重复通知成功。
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15000)
    })
    expect(getPayOrderStatus).toHaveBeenCalledTimes(1)
    expect(onPaid).toHaveBeenCalledTimes(1)
  })

  it('keeps polling while pending and schedules the next check after each response', async () => {
    vi.useFakeTimers()
    vi.mocked(getPayOrderStatus)
      .mockResolvedValueOnce({
        success: true,
        data: { trade_no: payment.tradeNo, status: 'pending' },
      } as never)
      .mockResolvedValueOnce({
        success: true,
        data: { trade_no: payment.tradeNo, status: 'success' },
      } as never)

    const onPaid = vi.fn()
    render(
      <OfficialQrPaymentDialog
        payment={payment}
        onClose={vi.fn()}
        onPaid={onPaid}
      />
    )
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(getPayOrderStatus).toHaveBeenCalledTimes(1)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3000)
    })
    expect(getPayOrderStatus).toHaveBeenCalledTimes(2)
    expect(onPaid).toHaveBeenCalledTimes(1)
  })
})
