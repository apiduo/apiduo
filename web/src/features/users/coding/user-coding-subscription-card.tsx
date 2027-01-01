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
import dayjs from 'dayjs'
import { AlertTriangle, Coins, Gauge, Gift, RotateCcw, ShieldOff } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Progress } from '@/components/ui/progress'
import {
  adminResetCodingPlanSubscription,
  grantCodingPlanResets,
  updateCodingPlanConcurrency,
} from '@/features/apiduo-coding-plan/api'
import { useCodingPlanMoney } from '@/features/apiduo-coding-plan/lib/currency'
import {
  sitePoolKindLabel,
  type SiteCreditPoolKind,
} from '@/features/apiduo-coding-plan/lib/credit-pools'
import {
  adjustAdminSitePoolQuota,
  getAdminSitePoolSummary,
  type SitePoolAdjustSummary,
  type SitePoolRecentOrder,
} from '@/features/apiduo-coding-plan/api'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestampToDate, formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import { invalidateUserCodingSubscription } from './api'
import type { UserCodingSubscriptionDetail } from './types'
import {
  quotaPercent,
  shortWindowMode,
  sourceLabelKey,
  windowDurationText,
} from './view-utils'

interface Props {
  item: UserCodingSubscriptionDetail
  displayName: string
  targetUserRole?: number
  onChanged: () => Promise<void> | void
}

function StatusBadgeForItem(props: {
  effectiveStatus: string
  t: (key: string) => string
}) {
  if (props.effectiveStatus === 'active') {
    return (
      <StatusBadge
        label={props.t('Active')}
        variant='success'
        copyable={false}
      />
    )
  }
  if (props.effectiveStatus === 'cancelled') {
    return (
      <StatusBadge
        label={props.t('Invalidated')}
        variant='neutral'
        copyable={false}
      />
    )
  }
  return (
    <StatusBadge
      label={props.t('Expired')}
      variant='warning'
      copyable={false}
    />
  )
}

export function UserCodingSubscriptionCard(props: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const money = useCodingPlanMoney()
  const [concurrencyOpen, setConcurrencyOpen] = useState(false)
  const [concurrencyValue, setConcurrencyValue] = useState(
    String(props.item.subscription.coding_concurrency_limit)
  )
  const [concurrencyReason, setConcurrencyReason] = useState('')
  const [giftOpen, setGiftOpen] = useState(false)
  const [giftCount, setGiftCount] = useState('1')
  const [resetOpen, setResetOpen] = useState(false)
  const [grantIfEmpty, setGrantIfEmpty] = useState(true)
  const [resetReason, setResetReason] = useState('')
  const [invalidateOpen, setInvalidateOpen] = useState(false)
  const [confirmEntirePool, setConfirmEntirePool] = useState(false)
  const [invalidateReason, setInvalidateReason] = useState('')
  const [adjustOpen, setAdjustOpen] = useState(false)
  const [adjustSummary, setAdjustSummary] = useState<SitePoolAdjustSummary | null>(null)
  const [recentOrders, setRecentOrders] = useState<SitePoolRecentOrder[]>([])
  const [deductMode, setDeductMode] = useState<'credits' | 'order'>('credits')
  const [deductCredits, setDeductCredits] = useState('')
  const [selectedOrderId, setSelectedOrderId] = useState('')
  const [adjustReason, setAdjustReason] = useState('')
  const [busy, setBusy] = useState(false)

  const sub = props.item.subscription
  const isActive = props.item.effective_status === 'active'
  const currentUser = useAuthStore((s) => s.auth.user)
  // 服务端在 /reset、/resets、/concurrency、/cancel 四个接口均强制 canManageTargetRole；
  // 前端仅在已知操作者权限不足时隐藏按钮（currentUser 尚未加载时不隐藏，避免闪烁且由后端兜底拒绝）。
  const canManageTarget =
    currentUser == null ||
    currentUser.role === 100 ||
    currentUser.role > (props.targetUserRole ?? 0)
  // 使用订阅加载时刻对齐剩余天数，避免 render 内调用 Date.now() 的纯度问题；点刷新会更新。
  const [nowMs] = useState(() => Date.now())
  const remainDays = Math.max(
    0,
    Math.ceil((sub.end_time * 1000 - nowMs) / 86400000)
  )
  const siteKey = sub.site_key || ''
  const isSitePool = Boolean(siteKey)
  const poolQ =
    sub.quota_per_credit && sub.quota_per_credit > 0
      ? sub.quota_per_credit
      : 50000
  const poolKind = props.item.pool_kind || (siteKey ? 'topup' : '')
  const isCreditPool = isSitePool && Boolean(poolKind)
  const fmtCredits = (raw: number) => {
    const val = Math.round((raw / poolQ) * 100) / 100
    return `${val.toLocaleString(locale)} ${t('Credits')}`
  }
  const totalPct = quotaPercent(sub.amount_used, sub.amount_total)
  const shortPct = quotaPercent(
    props.item.short_window_used,
    sub.coding_window_5h_quota
  )
  const longPct = quotaPercent(
    props.item.long_window_used,
    sub.coding_window_week_quota
  )
  const shortMode = shortWindowMode(
    sub.coding_window_5h_quota,
    sub.coding_window_week_quota
  )
  const shortWindowText = windowDurationText(props.item.short_window_seconds, t)
  const longWindowText = windowDurationText(props.item.long_window_seconds, t)
  const resetRemaining = Math.max(
    0,
    sub.coding_reset_total - sub.coding_reset_used
  )

  const fmtClock = (sec: number) =>
    sec > 0 ? dayjs(sec * 1000).format('MM-DD HH:mm') : ''

  const handleConcurrency = async () => {
    const limit = Number(concurrencyValue)
    if (!Number.isInteger(limit) || limit < 1 || limit > 1000) {
      toast.error(t('Enter an integer from 1 to 1000.'))
      return
    }
    // 后端 AdminUpdateCodingPlanConcurrency 强制 reason 非空（1-200 字符），前端同步校验避免白跑一次请求。
    if (!concurrencyReason.trim()) {
      toast.error(t('Enter a reason between 1 and 200 characters.'))
      return
    }
    setBusy(true)
    try {
      await updateCodingPlanConcurrency(sub.id, {
        coding_concurrency_limit: limit,
        expected_concurrency_limit: sub.coding_concurrency_limit,
        reason: concurrencyReason.trim(),
      })
      toast.success(t('Concurrency limit updated'))
      setConcurrencyOpen(false)
      await props.onChanged()
    } catch (err) {
      handleServerError(err, t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const handleGift = async () => {
    const count = Number(giftCount)
    if (!Number.isInteger(count) || count < 1 || count > 100) {
      toast.error(t('Reset count must be between 1 and 100'))
      return
    }
    setBusy(true)
    try {
      await grantCodingPlanResets(sub.id, count)
      toast.success(t('Reset credits granted'))
      setGiftOpen(false)
      await props.onChanged()
    } catch (err) {
      handleServerError(err, t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const handleAdminReset = async () => {
    setBusy(true)
    try {
      await adminResetCodingPlanSubscription(sub.id, {
        grant_if_empty: grantIfEmpty,
        reason: resetReason.trim() || undefined,
      })
      toast.success(t('Window usage reset'))
      setResetOpen(false)
      await props.onChanged()
    } catch (err) {
      handleServerError(err, t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const handleInvalidate = async () => {
    setBusy(true)
    try {
      const msg = await invalidateUserCodingSubscription(
        sub.id,
        invalidateReason.trim() || undefined,
        isCreditPool ? 'entire_pool' : undefined
      )
      toast.success(msg || t('Has been invalidated'))
      setInvalidateOpen(false)
      setConfirmEntirePool(false)
      setInvalidateReason('')
      await props.onChanged()
    } catch (err) {
      handleServerError(err, t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const openAdjustDialog = async () => {
    setAdjustOpen(true)
    setDeductCredits('')
    setSelectedOrderId('')
    setAdjustReason('')
    setDeductMode('credits')
    try {
      const res = await getAdminSitePoolSummary(sub.id)
      setAdjustSummary(res.summary)
      setRecentOrders(res.recent_orders || [])
    } catch (err) {
      handleServerError(err, t('Operation failed'))
      setAdjustOpen(false)
    }
  }

  const handleAdjust = async () => {
    if (!adjustReason.trim()) {
      toast.error(t('Please enter a reason for audit log'))
      return
    }
    let creditsToDeduct = 0
    let orderId = ''
    if (deductMode === 'order') {
      const ord = recentOrders.find((o) => String(o.id) === selectedOrderId)
      if (!ord || ord.credits <= 0) {
        toast.error(t('Please select an order to deduct'))
        return
      }
      creditsToDeduct = ord.credits
      orderId = ord.trade_no
    } else {
      creditsToDeduct = Number(deductCredits)
    }
    if (!Number.isFinite(creditsToDeduct) || creditsToDeduct <= 0) {
      toast.error(t('Enter a positive credit amount'))
      return
    }
    const maxCredits = adjustSummary
      ? Math.floor((adjustSummary.max_deductible_quota / poolQ) * 100) / 100
      : creditsToDeduct
    if (creditsToDeduct > maxCredits + 1e-9) {
      toast.error(t('Cannot exceed safe deductible credits ({{count}})', { count: maxCredits }))
      return
    }
    setBusy(true)
    try {
      await adjustAdminSitePoolQuota(sub.id, {
        deduct_credits: creditsToDeduct,
        expected_total: adjustSummary?.amount_total,
        idempotency_key:
          typeof crypto !== 'undefined' && crypto.randomUUID
            ? crypto.randomUUID()
            : `adj-${sub.id}-${Date.now()}`,
        order_id: orderId || undefined,
        reason: adjustReason.trim(),
      })
      toast.success(t('Pool credits deducted successfully'))
      setAdjustOpen(false)
      await props.onChanged()
    } catch (err) {
      handleServerError(err, t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className='space-y-3.5 rounded-xl border p-4'>
      <div className='flex flex-wrap items-start justify-between gap-2'>
        <div className='space-y-1'>
          <div className='flex flex-wrap items-center gap-2'>
            <h4 className='text-sm font-semibold'>{props.item.plan_title}</h4>
            <span className='text-muted-foreground text-xs'>
              #{sub.id} · plan #{sub.plan_id}
            </span>
            <StatusBadgeForItem
              effectiveStatus={props.item.effective_status}
              t={t}
            />
            {isCreditPool && poolKind ? (
              <StatusBadge
                label={sitePoolKindLabel((poolKind === 'subscription' || poolKind === 'yearly' ? poolKind : 'topup') as SiteCreditPoolKind, t)}
                variant='info'
                copyable={false}
              />
            ) : null}
            {siteKey ? (
              <span className='text-muted-foreground text-[11px]'>site: {siteKey}</span>
            ) : null}
          </div>
          <div className='text-muted-foreground text-xs'>
            {t('Source')}: {t(sourceLabelKey(sub.source))} ·{' '}
            {formatTimestampToDate(sub.start_time).slice(0, 16)} →{' '}
            {formatTimestampToDate(sub.end_time).slice(0, 16)}
            {isActive
              ? ` · ${t('{{count}} days left', { count: remainDays })}`
              : ''}
          </div>
        </div>

        {isActive && canManageTarget && (
          <div className='flex flex-wrap items-center gap-1.5'>
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => {
                setConcurrencyValue(String(sub.coding_concurrency_limit))
                setConcurrencyReason('')
                setConcurrencyOpen(true)
              }}
            >
              <Gauge className='size-3.5' />
              {t('Adjust concurrency')}
            </Button>
{!isCreditPool && (<>            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={sub.coding_reset_pending || busy}
              onClick={() => {
                setGrantIfEmpty(resetRemaining === 0)
                setResetReason('')
                setResetOpen(true)
              }}
            >
              <RotateCcw className='size-3.5' />
              {t('Reset window usage')}
            </Button>
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => {
                setGiftCount('1')
                setGiftOpen(true)
              }}
            >
              <Gift className='size-3.5' />
              {t('Gift reset credits')}
            </Button>
</>)}            {isCreditPool ? (
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => void openAdjustDialog()}
                data-testid={`pool-deduct-btn-${sub.id}`}
              >
                <Coins className='size-3.5' />
                {t('Deduct pool credits')}
              </Button>
            ) : null}
            <Button
              type='button'
              size='sm'
              variant='ghost'
              className='text-destructive hover:text-destructive'
              onClick={() => {
                setInvalidateReason('')
                if (isCreditPool) {
                  setConfirmEntirePool(true)
                } else {
                  setInvalidateOpen(true)
                }
              }}
            >
              <ShieldOff className='size-3.5' />
              {isCreditPool ? t('Invalidate entire pool') : t('Invalidate')}
            </Button>
          </div>
        )}
      </div>

      {(sub.coding_gate_recovery || sub.coding_reset_pending) && (
        <div className='border-destructive/40 bg-destructive/5 text-destructive flex items-start gap-2 rounded-md border p-2.5 text-xs'>
          <AlertTriangle className='mt-0.5 size-3.5 shrink-0' />
          <span>
            {sub.coding_gate_recovery
              ? t(
                  'Gate recovery is in progress for this subscription. Requests may be temporarily rejected until recovery finishes.'
                )
              : t('A window reset is pending processing.')}
          </span>
        </div>
      )}

      {/* 总额度 */}
      <div className='bg-muted/40 space-y-2 rounded-lg p-3'>
        <div className='flex items-center justify-between text-xs'>
          <span className='font-medium'>{isCreditPool ? t('Pool credits (used / total)') : t('Plan period quota')}</span>
          <span className='font-medium tabular-nums'>
            {isCreditPool
              ? fmtCredits(sub.amount_used)
              : money.formatQuota(sub.amount_used)}{' '}/{' '}
            {sub.amount_total > 0
              ? isCreditPool
                ? fmtCredits(sub.amount_total)
                : money.formatQuota(sub.amount_total)
              : t('Unlimited')}{' '}
            ({formatNumber(totalPct, locale)}%)
          </span>
        </div>
        {sub.amount_total > 0 && (
          <Progress value={totalPct} aria-label={t('Plan total')} />
        )}
        <p className='text-muted-foreground text-[11px]'>
          {isCreditPool
            ? t('Pool credits only decrease by actual usage or admin deduction. Monthly pool expires by cycle; annual/top-up validity extends on recharge.')
            : sub.next_reset_time
              ? t('Next periodic reset: {{time}}', {
                  time: formatTimestampToDate(sub.next_reset_time),
                })
              : t(
                  'This cap applies to the whole subscription period and does not auto-reset monthly (only rolling windows release capacity).'
                )}
        </p>
      </div>

      {isCreditPool ? (
        <div className='rounded-lg border border-dashed p-3 text-xs text-muted-foreground'>
          {t('Credit pool has no 5-hour or weekly window caps; deduction follows monthly pool → annual pool → top-up pool priority and uses this pool balance only.')}
        </div>
      ) : (
      <div className='grid gap-3 sm:grid-cols-2'>
        <div className='space-y-1.5 rounded-lg border p-3'>
          <div className='flex items-center justify-between text-xs'>
            <span className='font-medium'>
              {t('Short window ({{window}})', { window: shortWindowText })}
            </span>
            {props.item.gate_available ? (
              <span className='font-medium tabular-nums'>
                {formatNumber(shortPct, locale)}%
              </span>
            ) : (
              <span className='text-muted-foreground'>{t('Unavailable')}</span>
            )}
          </div>
          {props.item.gate_available ? (
            <>
              <Progress value={shortPct} aria-label={shortWindowText} />
              <div className='text-xs tabular-nums'>
                {money.formatQuota(props.item.short_window_used)} /{' '}
                {money.formatQuota(sub.coding_window_5h_quota)}
              </div>
              <div className='text-muted-foreground text-[11px]'>
                {props.item.short_window_used > 0 &&
                props.item.short_window_release_at > 0
                  ? t('Starts releasing: {{time}}', {
                      time: fmtClock(props.item.short_window_release_at),
                    })
                  : t('Rolling window usage')}
              </div>
            </>
          ) : (
            <p className='text-muted-foreground text-xs'>
              {t('Gate status unavailable')}
            </p>
          )}
          {shortMode === 'equal_to_long' && (
            <p className='text-muted-foreground border-t pt-1.5 text-[11px] leading-relaxed'>
              {t(
                'Short window limit is waived when short window quota equals long window quota: usage is still tracked for reference and requests are bounded by the long window and total plan quota.'
              )}
            </p>
          )}
        </div>

        <div className='space-y-1.5 rounded-lg border p-3'>
          <div className='flex items-center justify-between text-xs'>
            <span className='font-medium'>
              {t('Long window ({{window}})', { window: longWindowText })}
            </span>
            {props.item.gate_available ? (
              <span className='font-medium tabular-nums'>
                {formatNumber(longPct, locale)}%
              </span>
            ) : (
              <span className='text-muted-foreground'>{t('Unavailable')}</span>
            )}
          </div>
          {props.item.gate_available ? (
            <>
              <Progress value={longPct} aria-label={longWindowText} />
              <div className='text-xs tabular-nums'>
                {money.formatQuota(props.item.long_window_used)} /{' '}
                {money.formatQuota(sub.coding_window_week_quota)}
              </div>
              <div className='text-muted-foreground text-[11px]'>
                {props.item.long_window_used > 0 &&
                props.item.long_window_release_at > 0
                  ? t('Starts releasing: {{time}}', {
                      time: fmtClock(props.item.long_window_release_at),
                    })
                  : t('Rolling window usage')}
              </div>
            </>
          ) : (
            <p className='text-muted-foreground text-xs'>
              {t('Gate status unavailable')}
            </p>
          )}
        </div>
      </div>
      )}
      {/* 并发 / 令牌 / 席位 / 清窗 */}
      <dl className='grid grid-cols-2 gap-x-4 gap-y-2 text-xs sm:grid-cols-4'>
        <div>
          <dt className='text-muted-foreground'>{t('Concurrency')}</dt>
          <dd className='font-medium tabular-nums'>
            {props.item.gate_available ? props.item.concurrency_active : '?'} /{' '}
            {sub.coding_concurrency_limit}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Dedicated keys')}</dt>
          <dd className='font-medium tabular-nums'>
            {props.item.active_token_count} /{' '}
            {sub.coding_token_limit || t('Unlimited')}
          </dd>
        </div>
        {!isCreditPool && (
          <div>
            <dt className='text-muted-foreground'>{t('Window reset credits')}</dt>
            <dd className='font-medium tabular-nums'>
              {resetRemaining} / {sub.coding_reset_total}
            </dd>
          </div>
        )}
        <div>
          <dt className='text-muted-foreground'>{t('7-day plan usage')}</dt>
          <dd className='font-medium tabular-nums'>
            {isCreditPool
              ? fmtCredits(props.item.usage_7d_quota)
              : money.formatQuota(props.item.usage_7d_quota)} ·{' '}
            {formatNumber(props.item.usage_7d_requests, locale)} {t('requests')}
          </dd>
        </div>
        {sub.coding_team_seats > 0 && (
          <>
            <div>
              <dt className='text-muted-foreground'>{t('Team seats')}</dt>
              <dd className='font-medium tabular-nums'>
                {props.item.used_seat_count} / {sub.coding_team_seats}
              </dd>
            </div>
            <div className='col-span-1 sm:col-span-3'>
              <dt className='text-muted-foreground'>{t('Per-seat limits')}</dt>
              <dd className='font-medium'>
                {t('Keys {{keys}} · Concurrency {{conc}}', {
                  keys: sub.coding_seat_token_limit || '∞',
                  conc:
                    sub.coding_seat_concurrency_limit ||
                    sub.coding_concurrency_limit,
                })}
              </dd>
            </div>
          </>
        )}
      </dl>

      {/* 调整并发 Dialog（open 时才挂载内部受控输入，保证每次打开都是最新初值） */}
      {concurrencyOpen && (
        <Dialog open={concurrencyOpen} onOpenChange={setConcurrencyOpen}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>
                {t('Adjust concurrency')} · {props.item.plan_title}
              </DialogTitle>
            </DialogHeader>
            <div className='space-y-3 py-2'>
              <div className='space-y-1.5'>
                <Label htmlFor={`conc-${sub.id}`}>
                  {t('Concurrency limit')}
                </Label>
                <Input
                  id={`conc-${sub.id}`}
                  type='number'
                  min={1}
                  max={1000}
                  value={concurrencyValue}
                  onChange={(e) => setConcurrencyValue(e.target.value)}
                />
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Allowed range 1-1000; applies immediately to new requests.'
                  )}
                </p>
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor={`conc-reason-${sub.id}`}>
                  {t('Reason (required)')}
                </Label>
                <Input
                  id={`conc-reason-${sub.id}`}
                  value={concurrencyReason}
                  onChange={(e) => setConcurrencyReason(e.target.value)}
                  maxLength={200}
                  placeholder={t('Recorded in audit log')}
                />
              </div>
            </div>
            <DialogFooter>
              <Button
                variant='outline'
                onClick={() => setConcurrencyOpen(false)}
                disabled={busy}
              >
                {t('Cancel')}
              </Button>
              <Button
                onClick={() => void handleConcurrency()}
                disabled={busy || !concurrencyReason.trim()}
              >
                {t('Save')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}

      {/* 赠送清窗 Dialog */}
      {giftOpen && (
        <Dialog open={giftOpen} onOpenChange={setGiftOpen}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t('Gift reset credits')}</DialogTitle>
            </DialogHeader>
            <div className='space-y-3 py-2 text-sm'>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t(
                  'Grants window reset credits (not plan quota). The user can redeem a credit in their console to immediately clear current rolling window usage.'
                )}
              </p>
              <div className='space-y-1.5'>
                <Label htmlFor={`gift-${sub.id}`}>{t('Count')}</Label>
                <Input
                  id={`gift-${sub.id}`}
                  type='number'
                  min={1}
                  max={100}
                  value={giftCount}
                  onChange={(e) => setGiftCount(e.target.value)}
                />
              </div>
            </div>
            <DialogFooter>
              <Button
                variant='outline'
                onClick={() => setGiftOpen(false)}
                disabled={busy}
              >
                {t('Cancel')}
              </Button>
              <Button onClick={() => void handleGift()} disabled={busy}>
                {t('Confirm')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}

      {resetOpen && (
        <ConfirmDialog
          open={resetOpen}
          onOpenChange={setResetOpen}
          title={`${t('Reset window usage')} · ${props.item.plan_title}`}
          desc={
            <div className='space-y-2 text-sm'>
              <p>
                {t(
                  'Resets both rolling windows to zero. Monthly quota is not restored.'
                )}
              </p>
              <p className='text-muted-foreground text-xs'>
                {t('Window reset credits')}: {resetRemaining} /{' '}
                {sub.coding_reset_total}
              </p>
            </div>
          }
          confirmText={t('Reset window usage')}
          isLoading={busy}
          disabled={
            sub.coding_reset_pending || (resetRemaining === 0 && !grantIfEmpty)
          }
          handleConfirm={() => void handleAdminReset()}
        >
          <div className='space-y-3 py-1'>
            {resetRemaining === 0 && (
              <label className='flex items-center gap-2 text-sm'>
                <Checkbox
                  checked={grantIfEmpty}
                  onCheckedChange={(checked) =>
                    setGrantIfEmpty(checked === true)
                  }
                />
                <span>
                  {t('Automatically grant 1 reset credit when none are left')}
                </span>
              </label>
            )}
            <div className='space-y-1.5'>
              <Label htmlFor={`reset-reason-${sub.id}`}>
                {t('Reason (optional)')}
              </Label>
              <Input
                id={`reset-reason-${sub.id}`}
                value={resetReason}
                onChange={(e) => setResetReason(e.target.value)}
                maxLength={200}
                placeholder={t('Recorded in audit log')}
              />
            </div>
          </div>
        </ConfirmDialog>
      )}

      {invalidateOpen && (
        <ConfirmDialog
          open={invalidateOpen}
          onOpenChange={setInvalidateOpen}
          title={t('Invalidate Token Plan subscription?')}
          desc={t(
            'This immediately cancels {{plan}}. All dedicated sk-coding keys bound to it will stop working. Historical usage records are kept.',
            {
              plan: props.item.plan_title,
            }
          )}
          confirmText={t('Invalidate')}
          destructive
          isLoading={busy}
          handleConfirm={() => void handleInvalidate()}
        />
      )}

      {/* Site credit pool: double-confirm wiping the ENTIRE merged pool */}
      <AlertDialog
        open={confirmEntirePool}
        onOpenChange={setConfirmEntirePool}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t('Invalidate ENTIRE merged credit pool?')}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                'This pool merges all recharges of the same pool type. Invalidating immediately deactivates the ENTIRE merged balance, not just one purchase. To refund or deduct a specific order, cancel and use "Deduct pool credits" instead.'
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <div className='space-y-1.5'>
            <Label>{t('Reason (required, recorded in audit log)')}</Label>
            <Input
              value={invalidateReason}
              onChange={(e) => setInvalidateReason(e.target.value)}
              maxLength={200}
              placeholder={t('e.g. full account refund approved by support lead')}
            />
          </div>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>{t('Cancel')}</AlertDialogCancel>
            <AlertDialogAction
              disabled={busy || !invalidateReason.trim()}
              onClick={(e) => {
                e.preventDefault()
                void handleInvalidate()
              }}
              className='bg-destructive text-destructive-foreground hover:bg-destructive/90'
            >
              {t('Confirm invalidate entire pool')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Deduct specific credits from merged pool */}
      {adjustOpen && (
        <Dialog open={adjustOpen} onOpenChange={setAdjustOpen}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>
                {t('Deduct pool credits')} · {props.item.plan_title}
              </DialogTitle>
            </DialogHeader>
            <div className='space-y-3 py-2 text-xs'>
              <div className='bg-muted/50 rounded-lg p-3 space-y-1 tabular-nums'>
                <div>
                  {t('Current pool total')}:{' '}
                  <b>{adjustSummary ? fmtCredits(adjustSummary.amount_total) : fmtCredits(sub.amount_total)}</b>
                </div>
                <div>
                  {t('Already used')}:{' '}
                  <b>{adjustSummary ? fmtCredits(adjustSummary.amount_used) : fmtCredits(sub.amount_used)}</b>
                </div>
                <div>
                  {t('Max safe deductible')}:{' '}
                  <b className='text-emerald-600'>
                    {adjustSummary
                      ? fmtCredits(adjustSummary.max_deductible_quota)
                      : '-'}
                  </b>
                </div>
              </div>
              <div className='flex gap-2'>
                <Button
                  type='button'
                  size='sm'
                  variant={deductMode === 'credits' ? 'default' : 'outline'}
                  onClick={() => setDeductMode('credits')}
                >
                  {t('By credits')}
                </Button>
                <Button
                  type='button'
                  size='sm'
                  variant={deductMode === 'order' ? 'default' : 'outline'}
                  onClick={() => setDeductMode('order')}
                >
                  {t('By recent order')}
                </Button>
              </div>
              {deductMode === 'credits' ? (
                <div className='space-y-1.5'>
                  <Label>{t('Credits to deduct')}</Label>
                  <Input
                    type='number'
                    min={1}
                    value={deductCredits}
                    onChange={(e) => setDeductCredits(e.target.value)}
                    placeholder='6000'
                  />
                  <p className='text-muted-foreground text-[11px]'>
                    {t('Only reduces total pool quota; remaining credits above used balance stay intact. Idempotent per submission.')}
                  </p>
                </div>
              ) : (
                <div className='space-y-1.5'>
                  <Label>{t('Select recent paid order')}</Label>
                  <Select value={selectedOrderId} onValueChange={(v) => setSelectedOrderId(v ?? '')}>
                    <SelectTrigger className='w-full'>
                      <SelectValue placeholder={t('Select an order')} />
                    </SelectTrigger>
                    <SelectContent>
                      {recentOrders.map((o) => (
                        <SelectItem key={o.id} value={String(o.id)}>
                          ¥{o.money} · {o.credits > 0 ? `${o.credits.toLocaleString()} ${t('Credits')}` : o.trade_no.slice(-8)} · {dayjs(o.complete_time * 1000).format('MM-DD HH:mm')}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              )}
              <div className='space-y-1.5'>
                <Label>{t('Reason (required, recorded in audit log)')}</Label>
                <Input
                  value={adjustReason}
                  onChange={(e) => setAdjustReason(e.target.value)}
                  maxLength={200}
                  placeholder={t('e.g. refund order TRADE_NO')}
                />
              </div>
            </div>
            <DialogFooter>
              <Button variant='outline' onClick={() => setAdjustOpen(false)} disabled={busy}>
                {t('Cancel')}
              </Button>
              <Button onClick={() => void handleAdjust()} disabled={busy || !adjustReason.trim()}>
                {t('Confirm deduction')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </section>
  )
}
