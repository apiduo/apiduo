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
import { useMutation } from '@tanstack/react-query'
import { useId } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorSources,
  getServerErrorStatus,
} from '@/lib/server-error-message'

import { resolveCodingPlanUncertainReservation } from '../api'
import {
  resolutionSchema,
  type ResolutionValues,
} from '../lib/subscription-ops'
import type { CodingPlanUncertainReservation } from '../types'

interface Props {
  subscriptionId: number
  reservation: CodingPlanUncertainReservation
  onClose: () => void
  onRefresh: () => Promise<void>
}

export function CodingPlanResolutionDialog(props: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const id = useId()
  const row = props.reservation
  const form = useForm<ResolutionValues>({
    resolver: zodResolver(resolutionSchema),
    defaultValues: {
      actual_quota: String(row.reserved_quota),
      expected_revision: String(row.revision),
      reason: '',
      evidence: '',
    },
  })
  const { errors } = form.formState
  const resolve = useMutation({
    gcTime: 0,
    mutationFn: (values: ResolutionValues) =>
      resolveCodingPlanUncertainReservation(
        props.subscriptionId,
        row.request_id,
        {
          actual_quota: Number(values.actual_quota),
          expected_revision: row.revision,
          reason: values.reason,
          evidence: values.evidence,
        }
      ),
    onSuccess: () => {
      toast.success(t('Reservation resolved'))
      props.onClose()
      return props.onRefresh()
    },
    onError: (error) => {
      const conflict =
        getServerErrorStatus(error) === 409 ||
        getServerErrorSources(error).some(
          (source) =>
            source.code === 'coding_uncertain_conflict' ||
            source.message_key === 'coding_uncertain_conflict'
        )
      if (!conflict) {
        handleServerError(error, t('Operation failed'))
        return
      }
      toast.error(
        t(
          'Reservation conflict. Refreshing the list. Check the latest status before retrying.'
        )
      )
      props.onClose()
      return props.onRefresh()
    },
  })
  const onSubmit = form.handleSubmit((values) => {
    if (!resolve.isPending) resolve.mutate(values)
  })

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !resolve.isPending) props.onClose()
      }}
      showCloseButton={!resolve.isPending}
      title={t('Resolve reservation')}
      description={t(
        'Enter the actual charge in internal quota units. Use 0 to release the entire reservation.'
      )}
      contentClassName='sm:max-w-lg'
      footer={
        <>
          <Button
            variant='outline'
            disabled={resolve.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form={id} disabled={resolve.isPending}>
            {resolve.isPending ? t('Processing...') : t('Confirm settlement')}
          </Button>
        </>
      }
    >
      <form id={id} onSubmit={onSubmit} noValidate>
        <FieldGroup className='gap-4'>
          <div className='bg-muted/50 space-y-1 rounded-lg p-3 text-sm wrap-anywhere'>
            <p>
              {t('Subscription #{{id}}', { id: props.subscriptionId })} ·{' '}
              {row.model_name}
            </p>
            <p>
              {t('Request ID')} · {row.request_id}
            </p>
            <p>
              {t('Reserved quota')} · {formatNumber(row.reserved_quota, locale)}
            </p>
          </div>
          <div className='grid gap-3 sm:grid-cols-2'>
            <Field data-invalid={!!errors.actual_quota}>
              <FieldLabel htmlFor={`${id}-actual`}>
                {t('Actual quota')}
              </FieldLabel>
              <Input
                id={`${id}-actual`}
                inputMode='numeric'
                required
                disabled={resolve.isPending}
                aria-invalid={!!errors.actual_quota}
                aria-describedby={
                  errors.actual_quota ? `${id}-actual-error` : undefined
                }
                {...form.register('actual_quota')}
              />
              {errors.actual_quota && (
                <FieldError id={`${id}-actual-error`}>
                  {t('Enter an integer from 0 to 2147483647.')}
                </FieldError>
              )}
            </Field>
            <Field data-invalid={!!errors.expected_revision}>
              <FieldLabel htmlFor={`${id}-revision`}>
                {t('Expected revision')}
              </FieldLabel>
              <Input
                id={`${id}-revision`}
                readOnly
                required
                aria-invalid={!!errors.expected_revision}
                aria-describedby={
                  errors.expected_revision ? `${id}-revision-error` : undefined
                }
                {...form.register('expected_revision')}
              />
              {errors.expected_revision && (
                <FieldError id={`${id}-revision-error`}>
                  {t('Invalid revision. Reload the reservations.')}
                </FieldError>
              )}
            </Field>
          </div>
          <Field data-invalid={!!errors.reason}>
            <FieldLabel htmlFor={`${id}-reason`}>
              {t('Reason')} (1–200)
            </FieldLabel>
            <Textarea
              id={`${id}-reason`}
              rows={2}
              required
              disabled={resolve.isPending}
              aria-invalid={!!errors.reason}
              aria-describedby={
                errors.reason ? `${id}-reason-error` : undefined
              }
              {...form.register('reason')}
            />
            {errors.reason && (
              <FieldError id={`${id}-reason-error`}>
                {t('Enter a reason between 1 and 200 characters.')}
              </FieldError>
            )}
          </Field>
          <Field data-invalid={!!errors.evidence}>
            <FieldLabel htmlFor={`${id}-evidence`}>
              {t('Evidence')} (1–500)
            </FieldLabel>
            <Textarea
              id={`${id}-evidence`}
              rows={3}
              required
              disabled={resolve.isPending}
              aria-invalid={!!errors.evidence}
              aria-describedby={
                errors.evidence ? `${id}-evidence-error` : undefined
              }
              {...form.register('evidence')}
            />
            {errors.evidence && (
              <FieldError id={`${id}-evidence-error`}>
                {t('Enter evidence between 1 and 500 characters.')}
              </FieldError>
            )}
          </Field>
        </FieldGroup>
      </form>
    </Dialog>
  )
}
