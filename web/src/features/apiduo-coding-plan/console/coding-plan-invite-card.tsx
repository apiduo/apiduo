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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Gift } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'

import { bindInvite, claimInviteQuota } from '../api'
import {
  CODING_PLAN_INVITE_QUERY_KEY,
  invalidateCodingPlanReaderQueries,
} from '../lib/invalidate-readers'
import {
  formatInviteFen,
  useInviteRewardLabels,
  useInviteSelf,
} from '../lib/invite'
import { codingPlanPath, useCodingSurface } from '../lib/surface'
import type {
  CodingPlanInviteCandidate,
  CodingPlanInviteReward,
} from '../types'

/** 被「Skip for now」跳过后本次会话不再自动弹；禁用存储时只在当前挂载期内记住。 */
function inviteDismissed(sessionKey: string): boolean {
  try {
    return !!sessionStorage.getItem(sessionKey)
  } catch {
    return false
  }
}

function InviteConfirmation(props: {
  candidate: CodingPlanInviteCandidate
  rules: string
  sessionKey: string
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const surface = useCodingSurface()
  const [open, setOpen] = useState(false)
  // 首次出现（或换了邀约 key）且没被跳过时自动打开；在渲染期归位，不等 effect。
  const [seenKey, setSeenKey] = useState<string | null>(null)
  if (seenKey !== props.sessionKey) {
    setSeenKey(props.sessionKey)
    if (!inviteDismissed(props.sessionKey)) setOpen(true)
  }

  const bind = useMutation({
    mutationFn: () => bindInvite(props.candidate.code),
    onSuccess: () => {
      setOpen(false)
      toast.success(t('Invitation confirmed'))
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_INVITE_QUERY_KEY,
      })
    },
    onError: (error) =>
      handleServerError(error, t('Could not confirm the invitation')),
  })
  if (bind.isSuccess) return null
  return (
    <>
      <Button
        type='button'
        size='sm'
        variant='outline'
        onClick={() => setOpen(true)}
      >
        {t('Review invitation')}
      </Button>
      <ConfirmDialog
        open={open}
        className={surface === 'coding' ? 'cs-surface cs-dialog' : undefined}
        onOpenChange={(next) => {
          if (bind.isPending) return
          setOpen(next)
          if (!next) {
            try {
              sessionStorage.setItem(props.sessionKey, '1')
            } catch {
              // 弹窗仍可正常关闭。
            }
          }
        }}
        title={t('Accept the invitation from {{name}}?', {
          name: props.candidate.inviter_name,
        })}
        desc={
          <div className='space-y-3'>
            <p>
              {props.candidate.asset === 'coupon'
                ? t(
                    'You both get a repeat purchase coupon after your first qualifying purchase.'
                  )
                : t(
                    'You both get quota credits after your first qualifying purchase.'
                  )}
            </p>
            <p>{props.rules}</p>
            <p className='text-foreground font-medium'>
              {t(
                'Confirm before your first purchase. You cannot change your inviter later.'
              )}
            </p>
          </div>
        }
        confirmText={t('Confirm invitation')}
        cancelBtnText={t('Skip for now')}
        handleConfirm={() => bind.mutate()}
        isLoading={bind.isPending}
      />
    </>
  )
}

function InviteRewards(props: { rewards: CodingPlanInviteReward[] }) {
  const { t } = useTranslation()
  const labels = useInviteRewardLabels()
  const queryClient = useQueryClient()
  const claim = useMutation({
    mutationFn: claimInviteQuota,
    onSuccess: ({ applied_count }) => {
      toast.success(
        applied_count > 0
          ? t('Credits added to your current subscription.')
          : t('Credits will be added automatically after your next purchase.')
      )
    },
    onError: (error) =>
      handleServerError(error, t('Could not claim quota credits')),
    onSettled: () => invalidateCodingPlanReaderQueries(queryClient),
  })
  const recent = [...props.rewards].sort((a, b) => b.id - a.id).slice(0, 20)
  // 是否过期按打开页面时的时间判断，渲染期不读时钟。
  const [now] = useState(() => Date.now() / 1000)
  if (!recent.length) {
    return <p className='cs-panel-desc'>{t('No invite rewards yet.')}</p>
  }
  return (
    <ul className='divide-y'>
      {recent.map((reward) => {
        const canClaim =
          reward.asset === 'coding_quota' &&
          reward.kind === 'grant' &&
          reward.status === 'vested' &&
          (reward.expires_at === 0 || reward.expires_at > now)
        return (
          <li
            key={reward.id}
            className='flex flex-wrap items-center justify-between gap-2 py-3 last:pb-0'
          >
            <div className='min-w-0 space-y-1.5'>
              <div className='flex flex-wrap items-center gap-2'>
                <Badge variant='outline'>{labels.asset[reward.asset]}</Badge>
                <strong
                  className={cn(
                    'text-sm tabular-nums',
                    reward.kind === 'clawback' && 'text-destructive'
                  )}
                >
                  {formatInviteFen(reward.face_fen)}
                </strong>
                <Badge variant='secondary'>
                  {labels.status[reward.status]}
                </Badge>
              </div>
              <div className='text-muted-foreground flex flex-wrap gap-x-3 text-xs wrap-anywhere'>
                <span>
                  {reward.party === 'inviter'
                    ? t('I invited a friend')
                    : t('I was invited')}{' '}
                  {reward.invitee_name}
                </span>
                {reward.expires_at > 0 && (
                  <span>
                    {t('Expires on {{date}}', {
                      date: formatTimestampToDate(reward.expires_at),
                    })}
                  </span>
                )}
                {reward.reason && <span>{reward.reason}</span>}
              </div>
            </div>
            {canClaim && (
              <Button
                type='button'
                size='sm'
                disabled={claim.isPending}
                onClick={() => claim.mutate()}
              >
                {t('Claim credits')}
              </Button>
            )}
            {reward.asset === 'coupon' && reward.status === 'available' && (
              <span className='cs-panel-desc'>
                {t('Use on your next Pro purchase')}
              </span>
            )}
          </li>
        )
      })}
    </ul>
  )
}

export function CodingPlanInviteCard() {
  const { t, i18n } = useTranslation()
  const surface = useCodingSurface()
  const self = useInviteSelf()
  if (
    !self ||
    !self.config ||
    !self.stats ||
    (!self.enabled &&
      !self.shadow &&
      !self.rewards.length &&
      !self.linked &&
      !self.candidate)
  ) {
    return null
  }

  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const link = `${window.location.origin}${codingPlanPath(surface, 'landing')}?invite=${encodeURIComponent(self.code)}`
  const rules = t(
    'Use your plan within {{window}} days of the first eligible payment. Rewards are held for {{hold}} days.',
    {
      window: self.config.activation_window_days,
      hold: self.config.hold_days,
    }
  )
  const stats = [
    [t('Confirmed invites'), self.stats.confirmed],
    [t('On hold'), self.stats.pending],
    [t('Ready to claim or use'), self.stats.available],
    [t('Credited'), self.stats.applied],
  ] as const
  return (
    <Card data-card-hover='false' className='cs-panel gap-0 py-0 ring-0'>
      <div className='cs-panel-head'>
        <div className='min-w-0 space-y-1'>
          <h3 className='cs-panel-title'>
            <span className='cs-panel-title-icon'>
              <Gift className='size-4' aria-hidden />
            </span>
            {t('Invite & earn')}
          </h3>
          {self.shadow && (
            <Badge
              variant='warning'
              className='h-auto max-w-full whitespace-normal'
            >
              {t('Shadow mode · rewards are recorded but not issued')}
            </Badge>
          )}
          {!self.enabled && (
            <Badge variant='secondary'>{t('Invitations are closed')}</Badge>
          )}
          {self.enabled && !self.shadow && (
            <p className='cs-panel-desc'>
              {self.asset === 'coupon'
                ? t(
                    'When a friend makes a qualifying first purchase, you both get a coupon for your next Pro purchase.'
                  )
                : t(
                    'Once a friend buys and uses their first plan, you both get subscription quota credits. Credits cannot be withdrawn.'
                  )}
            </p>
          )}
          {self.linked && self.inviter && (
            <p className='cs-panel-desc'>
              {t('Referred by {{name}}', { name: self.inviter.name })}
            </p>
          )}
        </div>
        {self.enabled &&
          self.candidate &&
          !self.linked &&
          self.eligible_to_be_invited && (
            <InviteConfirmation
              key={self.candidate.code}
              candidate={self.candidate}
              rules={rules}
              sessionKey={`coding-invite-skipped:${self.code}:${self.candidate.code}`}
            />
          )}
      </div>
      <div className='cs-panel-body space-y-4'>
        {self.enabled && (
          <div className='space-y-2'>
            {self.code && (
              <div className='bg-muted/40 flex flex-wrap items-center gap-3 rounded-lg border p-3'>
                <strong className='font-mono tracking-wider'>
                  {self.code}
                </strong>
                <span className='text-muted-foreground min-w-0 flex-auto text-xs wrap-anywhere sm:flex-1'>
                  {link}
                </span>
                <CopyButton
                  value={link}
                  variant='outline'
                  size='sm'
                  disabled={!self.eligible_to_invite || self.shadow}
                  aria-label={t('Copy invite link')}
                >
                  {t('Copy invite link')}
                </CopyButton>
              </div>
            )}
            {!self.eligible_to_invite && (
              <p className='cs-panel-desc'>
                {t('Buy any Token Plan to start inviting friends.')}
              </p>
            )}
          </div>
        )}
        <dl className='grid grid-cols-2 gap-3 sm:grid-cols-4'>
          {stats.map(([label, value]) => (
            <div key={label} className='border-l-2 pl-3'>
              <dt className='cs-panel-desc'>{label}</dt>
              <dd className='mt-1 text-lg font-semibold tabular-nums'>
                {formatNumber(value, locale)}
              </dd>
            </div>
          ))}
        </dl>
        <div className='space-y-2 border-t pt-4'>
          <h4 className='font-medium'>{t('Invite reward history')}</h4>
          <InviteRewards rewards={self.rewards} />
        </div>
        {self.enabled && <p className='cs-panel-desc'>{rules}</p>}
      </div>
    </Card>
  )
}
