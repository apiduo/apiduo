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
import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  getInviteAdminRewards,
  getInviteAdminSettings,
  updateInviteAdminSettings,
  voidInviteReward,
} from '../api'
import type { CodingPlanCurrencySetting } from '../lib/currency'
import { invalidateCodingPlanReaderQueries } from '../lib/invalidate-readers'
import {
  formatInviteFen,
  inviteQueryOptions,
  useInviteRewardLabels,
} from '../lib/invite'
import type { CodingPlanInviteAdminSettings, CodingPlanView } from '../types'

const settingsKey = ['coding-plan-invite-admin-settings']
const rewardsKey = ['coding-plan-invite-admin-rewards']

function InviteRewardLedger() {
  const { t } = useTranslation()
  const labels = useInviteRewardLabels()
  const queryClient = useQueryClient()
  const [page, setPage] = useState(1)
  const [voidId, setVoidId] = useState<number | null>(null)
  const rewards = useQuery({
    ...inviteQueryOptions,
    queryKey: [...rewardsKey, page],
    queryFn: () => getInviteAdminRewards({ page, page_size: 20 }),
  })
  const cancelReward = useMutation({
    mutationFn: (id: number) => voidInviteReward(id),
    onSuccess: () => {
      setVoidId(null)
      toast.success(t('Reward voided'))
      void queryClient.invalidateQueries({ queryKey: rewardsKey })
      void queryClient.invalidateQueries({ queryKey: settingsKey })
      invalidateCodingPlanReaderQueries(queryClient)
    },
    onError: (error) =>
      handleServerError(error, t('Could not void the reward')),
  })
  return (
    <div className='min-w-0 space-y-3 border-t pt-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h4 className='text-sm font-semibold'>{t('Invite reward ledger')}</h4>
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={rewards.isFetching}
          onClick={() => void rewards.refetch()}
        >
          {t('Refresh rewards')}
        </Button>
      </div>
      {rewards.isError && (
        <p className='text-destructive text-sm' role='alert'>
          {t('Could not load invite rewards.')}
        </p>
      )}
      {rewards.data && (
        <StaticDataTable
          data={rewards.data.items ?? []}
          getRowKey={(row) => row.id}
          emptyContent={t('No invite rewards yet.')}
          columns={[
            { id: 'id', header: t('Reward ID'), cell: (row) => row.id },
            {
              id: 'asset',
              header: t('Reward type'),
              cell: (row) => labels.asset[row.asset],
            },
            {
              id: 'party',
              header: t('Reward recipient'),
              cell: (row) =>
                row.party === 'inviter' ? t('Referrer') : t('Invited friend'),
            },
            {
              id: 'status',
              header: t('Reward status'),
              cell: (row) => (
                <Badge variant='secondary'>{labels.status[row.status]}</Badge>
              ),
            },
            {
              id: 'face',
              header: t('Face value'),
              cell: (row) => (
                <span
                  className={
                    row.kind === 'clawback' ? 'text-destructive' : undefined
                  }
                >
                  {formatInviteFen(row.face_fen)}
                </span>
              ),
            },
            {
              id: 'plan',
              header: t('Token Plan ID'),
              cell: (row) => row.plan_id,
            },
            {
              id: 'users',
              header: t('Referrer ID / friend ID'),
              cell: (row) => `${row.inviter_user_id} / ${row.invitee_user_id}`,
            },
            {
              id: 'created',
              header: t('Reward created'),
              cell: (row) => formatTimestampToDate(row.created_at),
            },
            {
              id: 'reason',
              header: t('Reward reason'),
              cell: (row) => row.reason || '—',
            },
            {
              id: 'action',
              header: '',
              cell: (row) =>
                row.kind === 'grant' &&
                ['pending', 'vested', 'available'].includes(row.status) && (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    className='text-destructive'
                    onClick={() => setVoidId(row.id)}
                  >
                    {t('Void reward')}
                  </Button>
                ),
            },
          ]}
        />
      )}
      {(page > 1 || (rewards.data?.total ?? 0) > 20) && (
        <div className='flex justify-end gap-2'>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={page === 1}
            onClick={() => setPage(page - 1)}
          >
            {t('Previous rewards')}
          </Button>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={page * 20 >= (rewards.data?.total ?? 0)}
            onClick={() => setPage(page + 1)}
          >
            {t('Next rewards')}
          </Button>
        </div>
      )}
      {voidId !== null && (
        <ConfirmDialog
          open
          destructive
          title={t('Void reward #{{id}}?', { id: voidId })}
          desc={t('The recipient will no longer be able to use this reward.')}
          confirmText={t('Void reward')}
          handleConfirm={() => cancelReward.mutate(voidId)}
          onOpenChange={(open) => {
            if (!open && !cancelReward.isPending) setVoidId(null)
          }}
          isLoading={cancelReward.isPending}
        />
      )}
    </div>
  )
}

function InviteSettingsForm(props: {
  settings: CodingPlanInviteAdminSettings
  plans: CodingPlanView[]
  displayCurrency?: CodingPlanCurrencySetting
}) {
  const { t } = useTranslation()
  const labels = useInviteRewardLabels()
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState<CodingPlanInviteAdminSettings | null>(null)
  const [ids, setIds] = useState<string | null>(null)
  const [manualId, setManualId] = useState('')
  const [addedPlans, setAddedPlans] = useState<number[]>([])
  const config = draft ?? props.settings
  const isCoupon = config.reward_asset === 'coupon'
  const providers = (config.providers ?? ['alipay', 'wxpay', 'epay']).filter(
    (value) => !isCoupon || value !== 'epay'
  )
  const eligible = config.coupon_eligible_plan_ids ?? []
  const allowList = ids ?? (config.allow_inviter_ids ?? []).join(', ')
  const entries = allowList.trim()
    ? allowList.split(',').map((item) => item.trim())
    : []
  const invalidIds = entries.some(
    (item) => !/^[1-9]\d*$/.test(item) || !Number.isSafeInteger(Number(item))
  )
  const planFields = [
    ['rate_bp_by_plan', t('Reward rate (bp)')],
    ['cap_fen_by_plan', t('Plan cap (fen)')],
    ['coupon_face_fen_by_plan', t('Coupon value (fen)')],
  ] as const
  const globalFields = [
    ['cap_fen_per_order', t('Cap per person per order (fen)')],
    ['hold_days', t('Hold period (days)')],
    ['activation_window_days', t('Activation window (days)')],
    ['coupon_valid_days', t('Coupon validity (days)')],
    ['credit_valid_days', t('Credit validity (days)')],
    ['inviter_30d_max_grants', t('Rewards per referrer in 30 days')],
    ['inviter_30d_max_face_fen', t('30-day cap per referrer (fen)')],
    ['daily_global_face_cap_fen', t('Daily site cap (fen)')],
    ['monthly_budget_bp', t('Monthly budget (bp)')],
  ] as const
  const planIds = [
    ...new Set([
      ...props.plans.map((plan) => plan.id),
      ...planFields.flatMap(([key]) =>
        Object.keys(config[key] ?? {}).map(Number)
      ),
      ...eligible,
      ...addedPlans,
    ]),
  ]
  const save = useMutation({
    mutationFn: (data: CodingPlanInviteAdminSettings) =>
      updateInviteAdminSettings(data),
    onSuccess: (saved) => {
      queryClient.setQueryData(settingsKey, saved)
      setDraft(null)
      setIds(null)
      toast.success(t('Invite settings saved'))
      void queryClient.invalidateQueries({ queryKey: settingsKey })
      invalidateCodingPlanReaderQueries(queryClient)
    },
    meta: { errorToast: false },
  })
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (invalidIds || save.isPending) return
    save.mutate({
      ...config,
      rate_bp_by_plan: config.rate_bp_by_plan ?? {},
      cap_fen_by_plan: config.cap_fen_by_plan ?? {},
      coupon_face_fen_by_plan: config.coupon_face_fen_by_plan ?? {},
      coupon_eligible_plan_ids: eligible,
      providers,
      allow_inviter_ids: entries.map(Number),
    })
  }

  return (
    <form onSubmit={submit}>
      <fieldset disabled={save.isPending} className='min-w-0 space-y-4'>
        {save.isError && (
          <p role='alert' className='text-destructive text-sm'>
            {getServerErrorMessage(
              save.error,
              t('Could not save invite settings')
            )}
          </p>
        )}
        <div className='flex flex-wrap items-center gap-4'>
          <Label className='leading-snug'>
            <Switch
              checked={config.enabled}
              onCheckedChange={(enabled) => setDraft({ ...config, enabled })}
            />
            {t('Enable invite rewards')}
          </Label>
          <Label className='leading-snug'>
            <Switch
              checked={config.shadow}
              onCheckedChange={(shadow) => setDraft({ ...config, shadow })}
            />
            {t('Shadow mode · rewards are recorded but not issued')}
          </Label>
          <div className='flex flex-wrap items-center gap-2'>
            <Label htmlFor='invite-asset'>{t('Reward type')}</Label>
            <NativeSelect
              id='invite-asset'
              value={config.reward_asset}
              onChange={(event) => {
                const reward_asset =
                  event.target.value === 'coupon' ? 'coupon' : 'coding_quota'
                setDraft({
                  ...config,
                  reward_asset,
                  providers:
                    reward_asset === 'coupon'
                      ? providers.filter((value) => value !== 'epay')
                      : providers,
                })
              }}
            >
              <NativeSelectOption value='coding_quota'>
                {labels.asset.coding_quota}
              </NativeSelectOption>
              <NativeSelectOption value='coupon'>
                {labels.asset.coupon}
              </NativeSelectOption>
            </NativeSelect>
          </div>
        </div>
        {config.enabled &&
          props.displayCurrency &&
          (props.displayCurrency.mode !== 'CNY' ||
            props.displayCurrency.rate !== 1) && (
            <p role='alert' className='text-warning text-sm'>
              {t(
                'Set the display currency to CNY and the exchange rate to 1 before enabling invite rewards.'
              )}
            </p>
          )}
        <p className='text-muted-foreground text-xs'>
          {t(
            '1,000 basis points (bp) = 10%. 100 fen = ¥1. Leave unused plan fields blank.'
          )}
        </p>
        <StaticDataTable
          data={planIds}
          getRowKey={(id) => id}
          columns={[
            {
              id: 'plan',
              header: t('Token Plan ID'),
              cell: (id) =>
                `#${id} ${props.plans.find((plan) => plan.id === id)?.title ?? ''}`,
            },
            ...planFields.map(([key, label]) => ({
              id: key,
              header: label,
              cell: (id: number) => (
                <Input
                  type='number'
                  min={0}
                  step={1}
                  max={Number.MAX_SAFE_INTEGER}
                  className='min-w-24'
                  aria-label={`${label} #${id}`}
                  value={config[key]?.[id] ?? ''}
                  onChange={(event) => {
                    const values = { ...config[key] }
                    if (event.target.value === '') delete values[id]
                    else values[id] = event.target.valueAsNumber
                    setDraft({ ...config, [key]: values })
                  }}
                />
              ),
            })),
            {
              id: 'eligible',
              header: t('Accepts coupons'),
              cell: (id) => (
                <Checkbox
                  aria-label={`${t('Accepts coupons')} #${id}`}
                  checked={eligible.includes(id)}
                  onCheckedChange={(checked) =>
                    setDraft({
                      ...config,
                      coupon_eligible_plan_ids: checked
                        ? [...eligible, id]
                        : eligible.filter((value) => value !== id),
                    })
                  }
                />
              ),
            },
          ]}
        />
        {!props.plans.length && (
          <div className='flex flex-wrap items-center gap-2'>
            <Input
              aria-label={t('Token Plan ID')}
              className='w-36'
              inputMode='numeric'
              value={manualId}
              onChange={(event) => setManualId(event.target.value)}
            />
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={
                !/^[1-9]\d*$/.test(manualId) ||
                !Number.isSafeInteger(Number(manualId)) ||
                planIds.includes(Number(manualId))
              }
              onClick={() => {
                setAddedPlans([...addedPlans, Number(manualId)])
                setManualId('')
              }}
            >
              {t('Add plan ID')}
            </Button>
          </div>
        )}
        <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-3'>
          {globalFields.map(([key, label]) => (
            <div key={key} className='flex flex-col justify-end gap-1.5'>
              <Label className='leading-snug' htmlFor={`invite-${key}`}>
                {label}
              </Label>
              <Input
                id={`invite-${key}`}
                type='number'
                min={0}
                max={Number.MAX_SAFE_INTEGER}
                step={1}
                required
                value={Number.isFinite(config[key]) ? config[key] : ''}
                onChange={(event) =>
                  setDraft({ ...config, [key]: event.target.valueAsNumber })
                }
              />
            </div>
          ))}
        </div>
        <div className='flex flex-wrap items-center gap-4'>
          {(
            [
              ['alipay', t('Alipay payments')],
              ['wxpay', t('WeChat Pay payments')],
              ['epay', t('Epay payments')],
            ] as const
          ).map(([provider, label]) => (
            <Label key={provider}>
              <Checkbox
                checked={providers.includes(provider)}
                disabled={provider === 'epay' && isCoupon}
                onCheckedChange={(checked) =>
                  setDraft({
                    ...config,
                    providers: checked
                      ? [...providers, provider]
                      : providers.filter((value) => value !== provider),
                  })
                }
              />
              {label}
            </Label>
          ))}
        </div>
        {isCoupon && (
          <p className='text-muted-foreground text-xs'>
            {t(
              'Coupons can only be earned with Alipay or WeChat Pay payments.'
            )}
          </p>
        )}
        <div className='space-y-1.5'>
          <Label htmlFor='invite-allow-list'>
            {t('Allowed referrer IDs (comma-separated)')}
          </Label>
          <Input
            id='invite-allow-list'
            aria-invalid={invalidIds}
            aria-describedby={invalidIds ? 'invite-id-error' : undefined}
            value={allowList}
            onChange={(event) => setIds(event.target.value)}
          />
          {invalidIds && (
            <p
              id='invite-id-error'
              role='alert'
              className='text-destructive text-xs'
            >
              {t('Enter positive integer IDs separated by commas.')}
            </p>
          )}
        </div>
        <Button type='submit' size='sm' disabled={invalidIds || save.isPending}>
          {t('Save invite settings')}
        </Button>
      </fieldset>
    </form>
  )
}

export function CodingPlanInviteSettingsSection(props: {
  plans?: CodingPlanView[]
  displayCurrency?: CodingPlanCurrencySetting
}) {
  const { t } = useTranslation()
  const settings = useQuery({
    ...inviteQueryOptions,
    queryKey: settingsKey,
    queryFn: getInviteAdminSettings,
  })
  return (
    <section className='min-w-0 space-y-4 rounded-xl border p-4'>
      <h3 className='text-sm font-semibold'>
        {t('Token Plan invite rewards')}
      </h3>
      {settings.isError && (
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() => void settings.refetch()}
        >
          {t('Retry loading invite settings')}
        </Button>
      )}
      {settings.data && (
        <InviteSettingsForm
          settings={settings.data}
          plans={props.plans ?? []}
          displayCurrency={props.displayCurrency}
        />
      )}
      <InviteRewardLedger />
    </section>
  )
}
