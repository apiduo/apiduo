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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { getCurrencyLabel } from '@/lib/currency'
import {
  formatNumber,
  quotaUnitsToDollars,
  parseQuotaFromDollars,
} from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'

import { createCodingPlanSeat, updateCodingPlanSeat } from '../api'
import { useCodingPlanMoney } from '../lib/currency'
import { invalidateCodingPlanGroupQueries } from '../lib/invalidate-readers'
import { seatFormSchema, type SeatFormValues } from '../lib/seat-form'
import type {
  CodingPlanSeat,
  CodingPlanSeatCreatePayload,
  CodingPlanSeatUpdatePayload,
} from '../types'

export function CodingPlanSeatDialog(props: {
  subscriptionId: number
  seat?: CodingPlanSeat
  inheritedConcurrencyLimit?: number
  dialogClass?: string
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const formId = useId()
  const { seat, subscriptionId } = props
  const inheritedLimit = props.inheritedConcurrencyLimit ?? 0
  const { displaySpec, quotaPerUnit, creditMode, unitLabel } = useCodingPlanMoney()
  let currency = getCurrencyLabel()
  if (creditMode) {
    currency = unitLabel
  } else if (displaySpec) {
    currency = displaySpec.kind === 'currency' ? displaySpec.currencyCode : displaySpec.symbol
  }
  const quota = seat?.budget_quota ?? 0
  let initialAmount = quotaUnitsToDollars(quota)
  if (creditMode) {
    initialAmount = quota / quotaPerUnit
  } else if (displaySpec) {
    initialAmount = (quota / quotaPerUnit) * displaySpec.rate
  }
  const form = useForm<SeatFormValues>({
    resolver: zodResolver(seatFormSchema),
    defaultValues: {
      name: seat?.name ?? '',
      note: seat?.note ?? '',
      kind: 'personal',
      budget_mode: seat?.budget_mode ?? 'shared',
      amount: quota ? String(initialAmount) : '',
      concurrency_limit: String(seat?.concurrency_limit ?? 0),
    },
  })
  const { errors } = form.formState
  const mode = useWatch({ control: form.control, name: 'budget_mode' })
  const save = useMutation({
    mutationFn: (payload: CodingPlanSeatCreatePayload) => {
      if (!seat) return createCodingPlanSeat(subscriptionId, payload)
      const patch: CodingPlanSeatUpdatePayload = {}
      if (payload.name !== seat.name) patch.name = payload.name
      if (payload.note !== seat.note) patch.note = payload.note
      if (payload.budget_mode !== seat.budget_mode) {
        patch.budget_mode = payload.budget_mode
      }
      if (payload.budget_quota !== seat.budget_quota) {
        patch.budget_quota = payload.budget_quota
      }
      if (payload.concurrency_limit !== (seat.concurrency_limit ?? 0)) {
        patch.concurrency_limit = payload.concurrency_limit
      }
      if (!Object.keys(patch).length) return Promise.resolve(seat)
      return updateCodingPlanSeat(subscriptionId, seat.id, {
        ...patch,
        expected_version: seat.version,
      })
    },
    onSuccess: (saved) => {
      invalidateCodingPlanGroupQueries(client, saved)
      toast.success(seat ? t('Group updated') : t('Group created'))
      props.onClose()
    },
    onError: (error) => {
      handleServerError(
        error,
        seat ? t('Failed to update group') : t('Failed to create group')
      )
      if (seat) invalidateCodingPlanGroupQueries(client)
    },
  })
  const onSubmit = form.handleSubmit(({ amount, ...values }) => {
    if (save.isPending) return
    let budget_quota = 0
    if (values.budget_mode !== 'shared') {
      if (creditMode) {
        budget_quota = Math.round(Number(amount) * quotaPerUnit)
      } else if (displaySpec) {
        budget_quota = Math.round((Number(amount) / displaySpec.rate) * quotaPerUnit)
      } else {
        budget_quota = parseQuotaFromDollars(Number(amount))
      }
      if (!(budget_quota > 0) || !Number.isSafeInteger(budget_quota)) {
        form.setError(
          'amount',
          {
            message:
              budget_quota > 0
                ? t('Budget target is too large')
                : t('Budget target must be greater than 0'),
          },
          { shouldFocus: true }
        )
        return
      }
    }
    save.mutate({
      ...values,
      budget_quota,
      concurrency_limit: Number(values.concurrency_limit || 0),
    })
  })
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.onClose()
      }}
      title={seat ? t('Edit group') : t('Create group')}
      contentClassName={cn('sm:max-w-md', props.dialogClass)}
      footer={
        <>
          <Button
            variant='outline'
            disabled={save.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form={formId} disabled={save.isPending}>
            {save.isPending ? t('Saving...') : t('Save')}
          </Button>
        </>
      }
    >
      <form id={formId} onSubmit={onSubmit} noValidate>
        <FieldGroup className='gap-4'>
          <Field data-invalid={!!errors.name}>
            <FieldLabel htmlFor={`${formId}-name`}>
              {t('Group name')}
            </FieldLabel>
            <Input
              id={`${formId}-name`}
              required
              aria-invalid={!!errors.name}
              {...form.register('name')}
            />
            {errors.name && (
              <FieldError>
                {t('Enter a group name of 1 to 64 characters.')}
              </FieldError>
            )}
          </Field>
          {!seat && (
            <Field>
              <FieldLabel htmlFor={`${formId}-kind`}>{t('Purpose')}</FieldLabel>
              <NativeSelect id={`${formId}-kind`} {...form.register('kind')}>
                <NativeSelectOption value='personal'>
                  {t('Personal')}
                </NativeSelectOption>
                <NativeSelectOption value='project'>
                  {t('Project')}
                </NativeSelectOption>
                <NativeSelectOption value='service'>
                  {t('Service')}
                </NativeSelectOption>
              </NativeSelect>
            </Field>
          )}
          <Field data-invalid={!!errors.note}>
            <FieldLabel htmlFor={`${formId}-note`}>{t('Note')}</FieldLabel>
            <Textarea
              id={`${formId}-note`}
              rows={2}
              aria-invalid={!!errors.note}
              aria-describedby={
                errors.note ? `${formId}-note-error` : undefined
              }
              {...form.register('note')}
            />
            {errors.note && (
              <FieldError id={`${formId}-note-error`}>
                {t('Note must be 255 characters or fewer')}
              </FieldError>
            )}
          </Field>
          <Field>
            <FieldLabel htmlFor={`${formId}-mode`}>
              {t('Budget mode')}
            </FieldLabel>
            <NativeSelect
              id={`${formId}-mode`}
              {...form.register('budget_mode')}
            >
              <NativeSelectOption value='shared'>
                {t('Shared quota')}
              </NativeSelectOption>
              <NativeSelectOption value='soft'>
                {t('Set a reminder target')}
              </NativeSelectOption>
              <NativeSelectOption value='enforced'>
                {t('Enforced budget')}
              </NativeSelectOption>
            </NativeSelect>
          </Field>
          {mode !== 'shared' && (
            <Field data-invalid={!!errors.amount}>
              <FieldLabel htmlFor={`${formId}-amount`}>
                {mode === 'enforced'
                  ? t('Enforced budget')
                  : t('Cycle budget target')}{' '}
                ({currency})
              </FieldLabel>
              <Input
                type='number'
                step='any'
                inputMode='decimal'
                id={`${formId}-amount`}
                required
                aria-invalid={!!errors.amount}
                {...form.register('amount')}
              />
              {errors.amount && (
                <FieldError>{errors.amount.message}</FieldError>
              )}
            </Field>
          )}
          <p className='text-muted-foreground text-xs'>
            {mode === 'enforced'
              ? t(
                  'New requests that would exceed the budget are rejected. Requests in progress are billed at actual usage and may temporarily exceed the budget.'
                )
              : t(
                  'Targets are reminders only. All groups share one quota pool and calls are never blocked by a target.'
                )}
          </p>
          <Field data-invalid={!!errors.concurrency_limit}>
            <FieldLabel htmlFor={`${formId}-concurrency`}>
              {t('Concurrency limit')}
            </FieldLabel>
            <Input
              id={`${formId}-concurrency`}
              inputMode='numeric'
              aria-invalid={!!errors.concurrency_limit}
              aria-describedby={
                errors.concurrency_limit
                  ? `${formId}-concurrency-error`
                  : `${formId}-concurrency-hint`
              }
              {...form.register('concurrency_limit')}
            />
            <FieldDescription
              id={`${formId}-concurrency-hint`}
              className='text-xs'
            >
              {inheritedLimit > 0 ? (
                <>
                  {t('0 = inherit the subscription limit')} ·{' '}
                  {t('Inherited limit: {{limit}}', {
                    limit: formatNumber(
                      inheritedLimit,
                      toIntlLocale(i18n.resolvedLanguage || i18n.language)
                    ),
                  })}
                </>
              ) : (
                t('0 = no separate limit')
              )}
            </FieldDescription>
            {errors.concurrency_limit?.message && (
              <FieldError id={`${formId}-concurrency-error`}>
                {t(errors.concurrency_limit.message)}
              </FieldError>
            )}
          </Field>
          {save.isError && seat && (
            <FieldError>
              {t(
                'If the group changed, close and reopen the editor to refresh.'
              )}
            </FieldError>
          )}
        </FieldGroup>
      </form>
    </Dialog>
  )
}
